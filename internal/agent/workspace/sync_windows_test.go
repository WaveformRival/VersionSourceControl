package workspace_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/pkg/rpcproto"
)

func (tr tracked) sync(ctx context.Context, progress func(rpcproto.Progress)) (rpcproto.SyncResult, error) {
	return tr.r.Sync(ctx, rpcproto.SyncParams{WorkspaceID: tr.id}, uuid.NewString(), progress)
}

func (tr tracked) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(tr.w.Root(), name))
	require.NoError(t, err)
	return string(b)
}

// What the server sends is checked: a damaged file is fetched once more.
func TestSyncDamagedContent(t *testing.T) {
	tr := track(t)
	tr.srv.set(func() { tr.srv.corrupt = 1 })
	res, err := tr.sync(t.Context(), nil)
	require.NoError(t, err)
	require.Empty(t, res.Failed)
	require.Equal(t, "a", tr.read(t, "a.uasset"))

	tr = track(t)
	tr.srv.set(func() { tr.srv.corrupt = 2 })
	res, err = tr.sync(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, res.Failed, 1)
	require.Equal(t, "HASH_MISMATCH", res.Failed[0].Code)
	require.False(t, res.UpToDate)
	require.NoFileExists(t, filepath.Join(tr.w.Root(), "a.uasset"))
	notifications, _ := tr.out.take()
	require.Equal(t, []string{rpcproto.NotifySyncFailed}, notifications)
}

// A file that appears or changes while the data is on its way is not overwritten.
func TestSyncKeepsWhatTheUserChangedMeanwhile(t *testing.T) {
	tr := track(t)
	path := filepath.Join(tr.w.Root(), "a.uasset")
	tr.srv.set(func() {
		tr.srv.onDownload = func() { require.NoError(t, os.WriteFile(path, []byte("mine"), 0o600)) }
	})
	res, err := tr.sync(t.Context(), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"a.uasset"}, []string(res.Conflicts))
	require.Zero(t, res.Downloaded)
	require.Equal(t, "mine", tr.read(t, "a.uasset"))
	f, ok := tr.w.File("a.uasset")
	require.True(t, ok)
	require.Equal(t, rpcproto.ConflictBothAdded, f.Conflict.Kind)
}

func TestSyncCanceled(t *testing.T) {
	tr := track(t)
	ctx, cancel := context.WithCancel(t.Context())
	tr.srv.set(func() { tr.srv.onDownload = cancel })
	_, err := tr.sync(ctx, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.NoFileExists(t, filepath.Join(tr.w.Root(), "a.uasset"))
	require.Nil(t, tr.w.Busy(), "the working copy is free again")
}

func TestSyncWhileAnotherOperationRuns(t *testing.T) {
	tr := track(t)
	release, err := tr.w.Begin("commit.create", "op-1")
	require.NoError(t, err)
	defer release()
	_, err = tr.sync(t.Context(), nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceBusy), "%v", err)
}

// A23 in part: the attribute follows the settings of the repository.
func TestReadOnlyFollowsTheSettings(t *testing.T) {
	tr := track(t)
	readOnly := func() bool {
		info, err := os.Stat(filepath.Join(tr.w.Root(), "a.uasset"))
		require.NoError(t, err)
		return info.Mode().Perm()&0o200 == 0
	}
	tr.srv.set(func() { tr.srv.settings.EnforceReadonly = true })
	tr.r.ServerResync(t.Context(), serverURL)
	_, err := tr.sync(t.Context(), nil)
	require.NoError(t, err)
	require.True(t, readOnly())
	tr.srv.set(func() { tr.srv.settings.EnforceReadonly = false })
	tr.r.ServerResync(t.Context(), serverURL)
	require.False(t, readOnly())
}
