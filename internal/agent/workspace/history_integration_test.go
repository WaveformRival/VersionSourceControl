//go:build windows && integration

package workspace_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

func (s synced) export(commit int64, path, dest string) (string, error) {
	var res rpcproto.WrittenPathResult
	err := s.c.Call(s.t.Context(), rpcproto.MethodFilesExportRevision, rpcproto.ExportRevisionParams{
		WorkspaceID: s.id, Path: path, CommitID: commit, DestPath: dest, OpID: uuid.NewString(),
	}, &res, nil)
	return res.WrittenPath, err
}

func (s synced) switchTo(branch string) rpcproto.SyncResult {
	s.t.Helper()
	var res rpcproto.SyncResult
	s.call(rpcproto.MethodBranchesSwitch, rpcproto.BranchesSwitchParams{WorkspaceID: s.id, Name: branch, OpID: uuid.NewString()}, &res)
	require.Empty(s.t, res.Failed)
	require.Empty(s.t, res.Conflicts)
	return res
}

// A18 (08): a branch is made and switched to; the files follow its snapshot,
// and local changes stop the switch.
func TestA18Branches(t *testing.T) {
	srv := lockServer(t)
	s := cloneAs(t, srv, "bob", srv.URL, srv.Pin)
	base := *s.info().HeadCommit

	write(t, s.abs("Content/new.uasset"), "new")
	s.refresh()
	create := rpcproto.BranchesCreateParams{WorkspaceID: s.id, Name: "dev", Switch: true}
	err := s.c.Call(t.Context(), rpcproto.MethodBranchesCreate, create, nil, nil)
	requireCode(t, err, rpcproto.CodeLocalChangesPresent)
	var list rpcproto.BranchesResult
	s.call(rpcproto.MethodBranchesList, rpcproto.WorkspaceIDParams{WorkspaceID: s.id}, &list)
	require.Len(t, list.Branches, 1, "nothing was made")
	require.Equal(t, "main", list.Current)

	// An excluded file does not stop the switch.
	s.call(rpcproto.MethodChangesExclude, rpcproto.PathsParams{WorkspaceID: s.id, Paths: api.List[string]{"Content/new.uasset"}}, nil)
	var made api.Branch
	s.call(rpcproto.MethodBranchesCreate, create, &made)
	require.Equal(t, base, made.HeadCommitID)
	require.Equal(t, "dev", s.info().Branch)

	s.overwrite(villa, "dev map")
	write(t, s.abs("Content/dev/only.uasset"), "only")
	s.refresh()
	require.NoError(t, s.removeFile("Content/a.uasset"))
	devHead := s.commit("on dev", villa, "Content/dev", "Content/a.uasset").Commit.ID
	s.waitFor(devHead)

	s.switchTo("main")
	require.Equal(t, "main", s.info().Branch)
	require.Equal(t, base, *s.info().HeadCommit)
	require.Equal(t, "map", s.content(villa))
	require.Equal(t, "a", s.content("Content/a.uasset"))
	require.NoDirExists(t, s.abs("Content/dev"))
	require.Equal(t, "new", s.content("Content/new.uasset"))
	require.Empty(t, s.changes().Changes)
	require.Zero(t, s.info().IncomingCount)

	s.switchTo("dev")
	require.Equal(t, "dev map", s.content(villa))
	require.Equal(t, "only", s.content("Content/dev/only.uasset"))
	require.NoFileExists(t, s.abs("Content/a.uasset"))
	require.Empty(t, s.changes().Changes)

	s.overwrite(villa, "local")
	err = s.c.Call(t.Context(), rpcproto.MethodBranchesSwitch,
		rpcproto.BranchesSwitchParams{WorkspaceID: s.id, Name: "main", OpID: uuid.NewString()}, nil, nil)
	requireCode(t, err, rpcproto.CodeLocalChangesPresent)
	require.Equal(t, "local", s.content(villa))
	require.Equal(t, "dev", s.info().Branch)
}

// History, the history of status.get, and old versions byte for byte.
func TestHistoryAndRevisions(t *testing.T) {
	srv := lockServer(t)
	old := noise(9, 3<<20) // several chunks
	first := srv.Commit(t, "villa", "big", added("Content/big.uasset", old))
	second := srv.Commit(t, "villa", "bigger", edit("Content/big.uasset", old, "small"))
	s := cloneAs(t, srv, "bob", srv.URL, srv.Pin)

	var history rpcproto.HistoryListResult
	s.call(rpcproto.MethodHistoryList, rpcproto.HistoryListParams{WorkspaceID: s.id, Path: s.abs("content/BIG.uasset")}, &history)
	require.Len(t, history.Commits, 2)
	require.Equal(t, second, history.Commits[0].ID)
	require.Equal(t, second, *history.HaveCommit)
	s.call(rpcproto.MethodHistoryList, rpcproto.HistoryListParams{WorkspaceID: s.id, Limit: 1}, &history)
	require.Len(t, history.Commits, 1)
	require.NotNil(t, history.NextBefore)

	var commit rpcproto.HistoryCommitResult
	s.call(rpcproto.MethodHistoryCommit, rpcproto.HistoryCommitParams{WorkspaceID: s.id, CommitID: first}, &commit)
	require.Equal(t, "big", commit.Commit.Message)
	require.Equal(t, int64(1), commit.Total)
	require.Equal(t, "Content/big.uasset", commit.Changes[0].Path)

	var status rpcproto.StatusResult
	s.call(rpcproto.MethodStatusGet, rpcproto.StatusParams{
		WorkspaceID: s.id, Paths: []string{"Content/big.uasset"}, IncludeHistory: true,
	}, &status)
	revisions := status.History["Content/big.uasset"]
	require.Len(t, revisions, 2)
	require.Equal(t, api.ActionAdd, revisions[1].Action)
	require.Equal(t, int64(len(old)), revisions[1].Size)

	// The default folder, and a file of the user.
	written, err := s.export(first, "Content/big.uasset", "")
	require.NoError(t, err)
	got, err := os.ReadFile(written)
	require.NoError(t, err)
	require.Equal(t, old, string(got))
	require.Equal(t, "big.uasset", filepath.Base(written))
	info, err := os.Stat(written)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o200, "read-only")
	again, err := s.export(first, "Content/big.uasset", "")
	require.NoError(t, err)
	require.Equal(t, written, again)

	outside := filepath.Join(t.TempDir(), "copy.uasset")
	_, err = s.export(first, "Content/big.uasset", outside)
	require.NoError(t, err)
	got, err = os.ReadFile(outside)
	require.NoError(t, err)
	require.Equal(t, old, string(got))
	require.NoError(t, os.Chmod(outside, 0o600))

	// Back to an old version in the working copy (05 §7): a writable change.
	_, err = s.export(first, "Content/big.uasset", s.abs("Content/big.uasset"))
	require.NoError(t, err)
	require.Equal(t, old, s.content("Content/big.uasset"))
	require.False(t, s.readOnly("Content/big.uasset"))
	require.Equal(t, rpcproto.LocalModified, s.status("Content/big.uasset").Local)

	_, err = s.export(first, "Content/none.uasset", "")
	requireCode(t, err, "NOT_FOUND")
	_, err = s.export(first, "Content/big.uasset", s.abs(".avcs/x"))
	requireCode(t, err, rpcproto.CodeInvalidParams)
}
