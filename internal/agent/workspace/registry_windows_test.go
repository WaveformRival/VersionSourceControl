//go:build windows

package workspace_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"avcs/internal/agent/store"
	"avcs/internal/agent/workspace"
	"avcs/internal/clock"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

const serverURL = "https://vcs:7443"

type env struct {
	st *store.Store
}

func newStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), path, clock.Real{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	require.NoError(t, st.EnsureServer(t.Context(), serverURL))
	return st
}

// add makes a working copy and records it in agent.db.
func add(t *testing.T, st *store.Store, name string) (store.Workspace, *workspace.Workspace) {
	t.Helper()
	row := store.Workspace{ID: uuid.NewString(), RootPath: filepath.Join(t.TempDir(), name), ServerURL: serverURL, Repo: "villa", Name: name}
	w, err := workspace.Create(t.Context(), row.RootPath, workspace.Meta{WorkspaceID: row.ID, ServerURL: serverURL, Repo: "villa", Branch: "main"}, workspace.Options{})
	require.NoError(t, err)
	require.NoError(t, st.AddWorkspace(t.Context(), row))
	return row, w
}

func open(t *testing.T, st *store.Store) *workspace.Registry {
	t.Helper()
	r := workspace.NewRegistry(workspace.RegistryOptions{Store: st})
	require.NoError(t, r.Open(t.Context()))
	t.Cleanup(func() { r.Close(context.Background()) })
	return r
}

func newEnv(t *testing.T) env {
	t.Helper()
	return env{st: newStore(t, filepath.Join(t.TempDir(), "agent.db"))}
}

func TestListInfoFind(t *testing.T) {
	e := newEnv(t)
	villa, w := add(t, e.st, "Villa")
	require.NoError(t, w.Close(t.Context()))
	hotel, w := add(t, e.st, "Hotel")
	require.NoError(t, w.Close(t.Context()))
	require.NoError(t, e.st.SetServerUser(t.Context(), serverURL, "ivan", nil))
	r := open(t, e.st)

	list, err := r.List(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.ElementsMatch(t, []string{villa.ID, hotel.ID}, []string{list[0].ID, list[1].ID})

	info, err := r.Info(t.Context(), villa.ID)
	require.NoError(t, err)
	require.Equal(t, "Villa", info.Name)
	require.Equal(t, villa.RootPath, info.RootPath)
	require.Equal(t, serverURL, info.ServerURL)
	require.Equal(t, "villa", info.Repo)
	require.Equal(t, "main", info.Branch)
	require.Equal(t, "ivan", info.UserLogin)
	require.Nil(t, info.HeadCommit)
	require.Equal(t, rpcproto.ScanIdle, info.ScanState)
	require.Nil(t, info.BusyOp)
	require.NotEmpty(t, info.LockablePatterns)

	_, err = r.Info(t.Context(), "nope")
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceNotFound), err)

	for _, p := range []string{
		villa.RootPath,
		villa.RootPath + `\`,
		strings.ToUpper(villa.RootPath) + `\Content\a.uasset`,
		filepath.ToSlash(villa.RootPath) + "/Content/a.uasset",
		villa.RootPath + `\aux.txt`, // inside, though not a versionable name
	} {
		got, err := r.Find(t.Context(), p)
		require.NoError(t, err, p)
		require.Equal(t, villa.ID, got.ID, p)
	}
	for _, p := range []string{villa.RootPath + "2", filepath.Dir(villa.RootPath), villa.RootPath + `\..\elsewhere`} {
		_, err := r.Find(t.Context(), p)
		require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceNotFound), "%s: %v", p, err)
	}
	_, err = r.Find(t.Context(), `Content\a.uasset`)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams), err)
}

func TestUnopenableWorkspaceStaysListedAndRemovable(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Gone")
	require.NoError(t, w.Close(t.Context()))
	require.NoError(t, os.RemoveAll(row.RootPath))
	r := open(t, e.st)

	info, err := r.Info(t.Context(), row.ID)
	require.NoError(t, err)
	require.Empty(t, info.Branch)
	require.NoDirExists(t, row.RootPath, "opening creates nothing")
	_, err = r.Get(row.ID)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceNotFound), err)

	require.True(t, rpcproto.IsCode(r.Remove(t.Context(), row.ID, true), rpcproto.CodeInvalidParams))
	require.NoError(t, r.Remove(t.Context(), row.ID, false))
	left, err := e.st.Workspaces(t.Context())
	require.NoError(t, err)
	require.Empty(t, left)
}

func put(t *testing.T, w *workspace.Workspace, path, content string, tracked bool) string {
	t.Helper()
	abs := filepath.Join(w.Root(), filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o700))
	require.NoError(t, os.WriteFile(abs, []byte(content), 0o600))
	if tracked {
		h := hash.Sum([]byte("received"))
		w.Update(func(tx *workspace.Tx) { tx.PutFile(workspace.FileRec{Path: path, HaveBlob: &h}) })
	}
	return abs
}

func setReadOnly(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.Chmod(path, 0o400))
}

func TestRemoveKeepsTheFiles(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Keep")
	f := put(t, w, "Content/a.uasset", "received", true)
	require.NoError(t, w.Close(t.Context()))
	r := open(t, e.st)

	require.NoError(t, r.Remove(t.Context(), row.ID, false))
	require.FileExists(t, f)
	require.NoDirExists(t, workspace.ServiceDir(row.RootPath))
	_, err := r.Info(t.Context(), row.ID)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceNotFound), err)
}

// workspace.remove with delete_files deletes only what is unchanged since it was received.
func TestRemoveDeletesOnlyUnchangedFiles(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Del")
	same := put(t, w, "Content/Maps/same.umap", "received", true)
	readonly := put(t, w, "Content/ro/ro.uasset", "received", true)
	setReadOnly(t, readonly)
	changed := put(t, w, "Content/changed.uasset", "changed by me", true)
	added := put(t, w, "Content/added.uasset", "received", false)
	ignored := put(t, w, "Saved/log.txt", "received", false)
	outside := filepath.Join(filepath.Dir(row.RootPath), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("received"), 0o600))
	h := hash.Sum([]byte("received"))
	w.Update(func(tx *workspace.Tx) { // a row that would lead outside must do nothing
		tx.PutFile(workspace.FileRec{Path: "../outside.txt", HaveBlob: &h})
		tx.PutFile(workspace.FileRec{Path: "Content/missing.uasset", HaveBlob: &h})
	})
	require.NoError(t, w.Close(t.Context()))
	r := open(t, e.st)

	require.NoError(t, r.Remove(t.Context(), row.ID, true))
	require.NoFileExists(t, same)
	require.NoFileExists(t, readonly)
	require.NoDirExists(t, filepath.Dir(same), "a folder left empty goes")
	require.FileExists(t, changed)
	require.FileExists(t, added)
	require.FileExists(t, ignored)
	require.FileExists(t, outside)
	require.NoDirExists(t, workspace.ServiceDir(row.RootPath))
	require.DirExists(t, row.RootPath)
}

func TestRemoveWithAFileInUseKeepsTheWorkspace(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Busy")
	f := put(t, w, "a.uasset", "received", true)
	require.NoError(t, w.Close(t.Context()))
	r := open(t, e.st)

	p, err := windows.UTF16PtrFromString(f)
	require.NoError(t, err)
	handle, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0) // no delete sharing
	require.NoError(t, err)
	err = r.Remove(t.Context(), row.ID, true)
	require.NoError(t, windows.CloseHandle(handle))
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeFileInUse), err)
	require.DirExists(t, workspace.ServiceDir(row.RootPath))

	require.NoError(t, r.Remove(t.Context(), row.ID, true), "it can be repeated")
	require.NoFileExists(t, f)
}

func TestRemoveWhileBusy(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Op")
	require.NoError(t, w.Close(t.Context()))
	r := open(t, e.st)
	ws, err := r.Get(row.ID)
	require.NoError(t, err)
	release, err := ws.Begin("sync.run", "op-1")
	require.NoError(t, err)
	defer release()
	require.True(t, rpcproto.IsCode(r.Remove(t.Context(), row.ID, false), rpcproto.CodeWorkspaceBusy))
	info, err := r.Info(t.Context(), row.ID)
	require.NoError(t, err)
	require.Equal(t, "op-1", info.BusyOp.OpID)
}

func TestRemoveLeavesAForeignServiceFolder(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Foreign")
	require.NoError(t, w.Close(t.Context()))
	marker := filepath.Join(workspace.ServiceDir(row.RootPath), "workspace.json")
	require.NoError(t, os.WriteFile(marker, []byte(`{"workspace_id":"other"}`), 0o600))
	r := open(t, e.st)
	require.NoError(t, r.Remove(t.Context(), row.ID, false))
	require.FileExists(t, marker)
}
