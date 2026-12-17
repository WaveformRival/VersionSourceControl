//go:build windows

package workspace_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

func newStore(t testing.TB, path string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), path, clock.Real{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	require.NoError(t, st.EnsureServer(context.Background(), serverURL))
	return st
}

// add makes a working copy and records it in agent.db.
func add(t testing.TB, st *store.Store, name string) (store.Workspace, *workspace.Workspace) {
	t.Helper()
	row := store.Workspace{ID: uuid.NewString(), RootPath: filepath.Join(t.TempDir(), name), ServerURL: serverURL, Repo: "villa", Name: name}
	w, err := workspace.Create(context.Background(), row.RootPath, workspace.Meta{WorkspaceID: row.ID, ServerURL: serverURL, Repo: "villa", Branch: "main"}, workspace.Options{})
	require.NoError(t, err)
	require.NoError(t, st.AddWorkspace(context.Background(), row))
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

type events struct {
	mu   sync.Mutex
	list []rpcproto.WorkspaceChanged
}

func (e *events) Publish(_, _ string, data any) {
	if c, ok := data.(rpcproto.WorkspaceChanged); ok {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.list = append(e.list, c)
	}
}

func (e *events) last() (rpcproto.WorkspaceChanged, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.list) == 0 {
		return rpcproto.WorkspaceChanged{}, 0
	}
	return e.list[len(e.list)-1], len(e.list)
}

func TestScansAtStartPeriodicallyAndOnRefresh(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Scan")
	require.NoError(t, w.Close(t.Context()))
	require.NoError(t, os.WriteFile(filepath.Join(row.RootPath, "a.txt"), []byte("a"), 0o600))

	ev := &events{}
	r := workspace.NewRegistry(workspace.RegistryOptions{Store: e.st, Events: ev, RescanEvery: 20 * time.Millisecond})
	require.NoError(t, r.Open(t.Context()))
	t.Cleanup(func() { r.Close(context.Background()) })
	r.Start(t.Context())
	ws, err := r.Get(row.ID)
	require.NoError(t, err)
	has := func(p string) func() bool {
		return func() bool { _, ok := ws.File(p); return ok }
	}
	require.Eventually(t, has("a.txt"), 10*time.Second, 10*time.Millisecond, "scanned at the start")
	require.NoError(t, os.WriteFile(filepath.Join(row.RootPath, "b.txt"), []byte("b"), 0o600))
	require.Eventually(t, has("b.txt"), 10*time.Second, 10*time.Millisecond, "scanned again later")

	require.Eventually(t, func() bool { _, n := ev.last(); return n >= 2 }, 10*time.Second, 10*time.Millisecond)
	change, _ := ev.last()
	require.Equal(t, rpcproto.WorkspaceChanged{WorkspaceID: row.ID, Reason: rpcproto.ReasonScan}, change)
	info, err := r.Info(t.Context(), row.ID)
	require.NoError(t, err)
	require.NotNil(t, info.LastScanAt)

	// The background scans end with the removal.
	require.NoError(t, r.Remove(t.Context(), row.ID, false))
	_, n := ev.last()
	require.Never(t, func() bool { _, now := ev.last(); return now != n }, 200*time.Millisecond, 20*time.Millisecond)
}

// A26 (08): a content changed under the same size and mtime is found only by a rehash.
func TestRefreshRehash(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Rehash")
	require.NoError(t, w.Close(t.Context()))
	r := workspace.NewRegistry(workspace.RegistryOptions{Store: e.st, Events: &events{}})
	require.NoError(t, r.Open(t.Context()))
	t.Cleanup(func() { r.Close(context.Background()) })
	ws, err := r.Get(row.ID)
	require.NoError(t, err)
	abs := filepath.Join(row.RootPath, "Content", "a.uasset")
	old := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	put := func(content string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o700))
		require.NoError(t, os.WriteFile(abs, []byte(content), 0o600))
		require.NoError(t, os.Chtimes(abs, old, old))
	}
	disk := func() hash.Hash {
		f, ok := ws.File("Content/a.uasset")
		require.True(t, ok)
		require.NotNil(t, f.DiskBlob)
		return *f.DiskBlob
	}

	put("data")
	require.NoError(t, r.Refresh(t.Context(), row.ID, nil, false, nil))
	require.Equal(t, hash.Sum([]byte("data")), disk())

	put("\x00\x00\x00\x00") // what a loss of power may leave under the old size and mtime
	require.NoError(t, r.Refresh(t.Context(), row.ID, nil, false, nil))
	require.Equal(t, hash.Sum([]byte("data")), disk(), "a refresh trusts the size and the mtime")
	require.NoError(t, r.Refresh(t.Context(), row.ID, []string{"Content"}, true, nil))
	require.Equal(t, hash.Sum([]byte("\x00\x00\x00\x00")), disk(), "a rehash reads the file")
}

func TestRefreshPaths(t *testing.T) {
	e := newEnv(t)
	row, w := add(t, e.st, "Refresh")
	require.NoError(t, w.Close(t.Context()))
	ev := &events{}
	r := workspace.NewRegistry(workspace.RegistryOptions{Store: e.st, Events: ev})
	require.NoError(t, r.Open(t.Context()))
	t.Cleanup(func() { r.Close(context.Background()) })
	ws, err := r.Get(row.ID)
	require.NoError(t, err)
	for _, p := range []string{"Content/a.txt", "Content/b.txt", "c.txt"} {
		abs := filepath.Join(row.RootPath, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o700))
		require.NoError(t, os.WriteFile(abs, []byte("x"), 0o600))
	}

	// an absolute path with forward slashes, as UE sends it, and a repository path
	abs := filepath.ToSlash(row.RootPath) + "/Content/a.txt"
	require.NoError(t, r.Refresh(t.Context(), row.ID, []string{abs, `Content\b.txt`}, false, nil))
	require.Len(t, ws.Files(), 2)
	change, _ := ev.last()
	require.Equal(t, []string{"Content/a.txt", "Content/b.txt"}, change.Paths)

	require.NoError(t, r.Refresh(t.Context(), row.ID, []string{row.RootPath}, false, nil), "the root is everything")
	require.Len(t, ws.Files(), 3)

	err = r.Refresh(t.Context(), row.ID, []string{filepath.Dir(row.RootPath)}, false, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodePathOutsideWorkspace), err)
	err = r.Refresh(t.Context(), row.ID, []string{"../x"}, false, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams), err)
	err = r.Refresh(t.Context(), "nope", nil, false, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceNotFound), err)
}
