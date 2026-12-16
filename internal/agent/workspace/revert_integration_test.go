//go:build windows && integration

package workspace_test

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

func (s synced) revert(releaseLocks *bool, deleteAdded bool, paths ...string) rpcproto.RevertResult {
	s.t.Helper()
	var res rpcproto.RevertResult
	s.call(rpcproto.MethodChangesRevert, rpcproto.RevertParams{
		WorkspaceID: s.id, Paths: paths, DeleteAdded: deleteAdded, ReleaseLocks: releaseLocks, OpID: uuid.NewString(),
	}, &res)
	require.Empty(s.t, res.Failed)
	return res
}

func (s synced) resolve(resolution rpcproto.Resolution, paths ...string) {
	s.t.Helper()
	var res rpcproto.ResolveResult
	s.call(rpcproto.MethodConflictsResolve, rpcproto.ResolveParams{
		WorkspaceID: s.id, Paths: paths, Resolution: resolution, OpID: uuid.NewString(),
	}, &res)
	require.Empty(s.t, res.Failed)
	require.Len(s.t, res.Resolved, len(paths))
}

func (s synced) refresh() {
	s.t.Helper()
	s.call(rpcproto.MethodWorkspaceRefresh, rpcproto.WorkspaceRefreshParams{WorkspaceID: s.id}, nil)
}

// A10 (08): revert of a changed locked file, of a new one, and of a new one
// with delete_added.
func TestA10Revert(t *testing.T) {
	srv := lockServer(t)
	s := cloneAs(t, srv, "bob", srv.URL, srv.Pin)

	_, err := s.acquire(villa, "Content/a.uasset")
	require.NoError(t, err)
	s.overwrite(villa, "changed")
	write(t, s.abs("Content/New/one.uasset"), "one")
	res := s.revert(nil, false, villa, "Content/New/one.uasset")
	require.Equal(t, api.List[string]{villa, "Content/New/one.uasset"}, res.Reverted)
	require.Equal(t, "map", s.content(villa))
	require.True(t, s.readOnly(villa))
	require.Equal(t, rpcproto.LocalExcluded, s.status("Content/New/one.uasset").Local)
	require.Equal(t, "one", s.content("Content/New/one.uasset"))
	left := s.locks(true, "")
	require.Len(t, left, 1, "the lock of a file that was not reverted stays")
	require.Equal(t, "Content/a.uasset", left[0].Path)

	// A deleted file, and a new one that is removed: a folder is reverted.
	require.NoError(t, s.removeFile(villa))
	write(t, s.abs("Content/Other/two.uasset"), "two")
	keep := false
	res = s.revert(&keep, true, "Content")
	require.Equal(t, api.List[string]{villa, "Content/Other/two.uasset"}, res.Reverted)
	require.Equal(t, "map", s.content(villa))
	require.NoDirExists(t, s.abs("Content/Other"))
	require.FileExists(t, s.abs("Content/New/one.uasset"), "an excluded file is not a change")
	require.Len(t, s.locks(true, ""), 1, "release_locks: false")
	require.Empty(t, s.changes().Changes)

	// exclude and include.
	paths := rpcproto.PathsParams{WorkspaceID: s.id, Paths: api.List[string]{"Content/New"}}
	s.call(rpcproto.MethodChangesInclude, paths, nil)
	require.Equal(t, rpcproto.LocalAdded, s.status("Content/New/one.uasset").Local)
	s.call(rpcproto.MethodChangesExclude, paths, nil)
	require.Equal(t, rpcproto.LocalExcluded, s.status("Content/New/one.uasset").Local)
	err = s.c.Call(t.Context(), rpcproto.MethodChangesExclude,
		rpcproto.PathsParams{WorkspaceID: s.id, Paths: api.List[string]{villa}}, nil, nil)
	requireCode(t, err, rpcproto.CodeInvalidParams)
}

// A5 (08): both change one text file; B resolves with its own version.
func TestA5ResolveMine(t *testing.T) {
	srv := lockServer(t)
	srv.Commit(t, "villa", "a config", added("Config/x.ini", "base"))
	a := cloneAs(t, srv, "admin", srv.URL, srv.Pin)
	b := cloneAs(t, srv, "bob", srv.URL, srv.Pin)

	a.overwrite("Config/x.ini", "from A")
	b.overwrite("Config/x.ini", "from B")
	commit := a.commit("A").Commit.ID
	b.waitFor(commit)
	_, err := b.tryCommit("B")
	requireCode(t, err, "OUT_OF_DATE")

	require.Equal(t, api.List[string]{"Config/x.ini"}, b.sync().Conflicts)
	require.Equal(t, "from B", b.content("Config/x.ini"))
	require.Equal(t, rpcproto.ConflictBothModified, b.status("Config/x.ini").Conflict.Kind)
	_, err = b.tryCommit("still")
	requireCode(t, err, rpcproto.CodeConflictsPresent)

	b.resolve(rpcproto.ResolveMine, "Config/x.ini")
	require.Equal(t, rpcproto.LocalModified, b.status("Config/x.ini").Local)
	res := b.commit("B")
	require.Equal(t, a.serverChanges(res.Commit.ID)["Config/x.ini"].Action, api.ActionModify)
	a.waitFor(res.Commit.ID)
	require.Empty(t, a.sync().Failed)
	require.Equal(t, "from B", a.content("Config/x.ini"))
}

// A12 (08): modified_vs_deleted resolved with theirs; and theirs of a file that
// both changed.
func TestA12ResolveTheirs(t *testing.T) {
	srv := lockServer(t)
	b := cloneAs(t, srv, "bob", srv.URL, srv.Pin)

	b.overwrite(villa, "mine")
	b.overwrite("Content/a.uasset", "mine too")
	b.refresh()
	b.waitFor(srv.Commit(t, "villa", "theirs", remove(villa, "map"), edit("Content/a.uasset", "a", "theirs")))
	require.Len(t, b.sync().Conflicts, 2)
	require.Equal(t, rpcproto.ConflictModifiedVsDelete, b.status(villa).Conflict.Kind)

	b.resolve(rpcproto.ResolveTheirs, villa, "Content/a.uasset")
	require.NoFileExists(t, b.abs(villa))
	require.Equal(t, "theirs", b.content("Content/a.uasset"))
	require.True(t, b.readOnly("Content/a.uasset"))
	require.Empty(t, b.changes().Changes)
	require.Empty(t, b.changes().Conflicts)
	var res rpcproto.StatusResult
	b.call(rpcproto.MethodStatusGet, rpcproto.StatusParams{WorkspaceID: b.id, Paths: []string{villa}}, &res)
	require.Empty(t, res.Files, "have is empty and the server has no file")
	require.Eventually(t, func() bool { return b.info().IncomingCount == 0 }, 10*time.Second, 20*time.Millisecond)
}

// removeFile deletes a file the way a user does who removed the attribute.
func (s synced) removeFile(path string) error {
	if err := os.Chmod(s.abs(path), 0o600); err != nil {
		return err
	}
	return os.Remove(s.abs(path))
}
