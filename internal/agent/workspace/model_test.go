package workspace

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

func ptr[T any](v T) *T { return &v }

func testMeta() Meta {
	return Meta{WorkspaceID: "w1", ServerURL: "https://a:7443", Repo: "villa", Branch: "main"}
}

func create(t *testing.T, o Options) *Workspace {
	t.Helper()
	w, err := Create(t.Context(), filepath.Join(t.TempDir(), "Villa"), testMeta(), o)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, w.Close(context.Background())) })
	return w
}

func reopen(t *testing.T, w *Workspace) *Workspace {
	t.Helper()
	require.NoError(t, w.Close(t.Context()))
	n, err := Open(t.Context(), w.Root(), Options{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, n.Close(context.Background())) })
	return n
}

// rows counts the rows of a table through a connection of its own.
func rows(t *testing.T, w *Workspace, table string) int {
	t.Helper()
	conn, err := sql.Open("sqlite", StatePath(w.Root()))
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	var n int
	require.NoError(t, conn.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n)) //nolint:gosec // G202: a name of the test
	return n
}

func TestCreateMakesTheServiceFolder(t *testing.T) {
	w := create(t, Options{})
	require.DirExists(t, TmpDir(w.Root()))
	require.FileExists(t, StatePath(w.Root()))
	m, err := ReadMarker(w.Root())
	require.NoError(t, err)
	require.Equal(t, Marker{WorkspaceID: "w1", ServerURL: "https://a:7443", Repo: "villa"}, m)
	require.Equal(t, testMeta(), w.Meta())

	_, err = Create(t.Context(), w.Root(), testMeta(), Options{})
	require.Error(t, err, "a folder holds one working copy")
}

func TestOpenCreatesNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "gone")
	_, err := Open(t.Context(), root, Options{})
	require.ErrorIs(t, err, ErrNoState)
	require.NoDirExists(t, root)
}

func TestSaveAndLoad(t *testing.T) {
	w := create(t, Options{})
	a, b := hash.Sum([]byte("a")), hash.Sum([]byte("b"))
	full := FileRec{
		Path: "Content/Maps/Вилла.umap", HaveBlob: &a, HaveSize: 10, HaveCommit: 3,
		DiskSize: ptr(int64(11)), DiskMtime: 123456789, DiskBlob: &b, Excluded: true,
		Conflict: &rpcproto.ConflictInfo{Kind: rpcproto.ConflictKind("both_modified"), ServerBlob: &b, ServerCommit: ptr(int64(4)), BaseBlob: &a},
	}
	added := FileRec{Path: "Content/new.uasset", DiskSize: ptr(int64(0)), DiskMtime: 5}
	deleted := FileRec{Path: "Content/old.uasset", HaveBlob: &a, HaveSize: 1, HaveCommit: 1}
	head := HeadRec{Path: "Content/Maps/Вилла.umap", Blob: b, Size: 12, Commit: 4}
	w.Update(func(tx *Tx) {
		tx.PutFile(full)
		tx.PutFile(added)
		tx.PutFile(deleted)
		tx.PutHead(head)
		tx.SetHeadCommit(ptr(int64(4)))
		tx.SetBranch("lighting")
	})

	n := reopen(t, w)
	for _, want := range []FileRec{full, added, deleted} {
		got, ok := n.File(want.Path)
		require.True(t, ok, want.Path)
		require.Equal(t, want, got)
	}
	got, ok := n.File("content/maps/вилла.umap")
	require.True(t, ok, "the key ignores the case")
	require.Equal(t, full.Path, got.Path)
	h, ok := n.Head(head.Path)
	require.True(t, ok)
	require.Equal(t, head, h)
	require.EqualValues(t, 4, *n.Meta().HeadCommit)
	require.Equal(t, "lighting", n.Meta().Branch)

	n.Update(func(tx *Tx) {
		tx.DeleteHead(head.Path)
		tx.SetHeadCommit(nil)
	})
	n = reopen(t, n)
	require.Zero(t, n.HeadLen())
	require.Nil(t, n.Meta().HeadCommit)
}

// A racy hash must not be trusted after a restart: the next scan sees another mtime.
func TestRacyFileIsHashedAgain(t *testing.T) {
	w := create(t, Options{})
	h := hash.Sum([]byte("x"))
	w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: "a.txt", DiskSize: ptr(int64(1)), DiskMtime: 99, DiskBlob: &h, DiskRacy: true})
	})
	got, ok := reopen(t, w).File("a.txt")
	require.True(t, ok)
	require.EqualValues(t, -1, got.DiskMtime)
	require.Equal(t, &h, got.DiskBlob)
}

// 04 §2.2: a row with no have, no file on disk and no conflict is removed.
func TestEmptyRowsAreRemoved(t *testing.T) {
	w := create(t, Options{})
	h := hash.Sum([]byte("x"))
	w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: "a.txt", DiskSize: ptr(int64(1))})
		tx.PutFile(FileRec{Path: "b.txt", HaveBlob: &h})
		tx.PutFile(FileRec{Path: "c.txt", Conflict: &rpcproto.ConflictInfo{}})
	})
	require.NoError(t, w.Flush(t.Context()))
	require.Equal(t, 3, rows(t, w, "files"))

	w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: "A.txt", Excluded: true}) // gone from the disk, never received
		tx.PutFile(FileRec{Path: "b.txt"})
		tx.PutFile(FileRec{Path: "c.txt"})
	})
	require.Empty(t, w.Files())
	require.NoError(t, w.Flush(t.Context()))
	require.Zero(t, rows(t, w, "files"))
}

func TestWritesAreDelayedAndBatched(t *testing.T) {
	w := create(t, Options{FlushDelay: time.Hour})
	for _, p := range []string{"a", "b", "c"} {
		w.Update(func(tx *Tx) { tx.PutFile(FileRec{Path: p, DiskSize: ptr(int64(1))}) })
	}
	require.Len(t, w.Files(), 3, "reads see the memory at once")
	require.Zero(t, rows(t, w, "files"), "nothing is written before the delay")
	require.NoError(t, w.Flush(t.Context()))
	require.Equal(t, 3, rows(t, w, "files"))

	f := create(t, Options{FlushDelay: 10 * time.Millisecond})
	f.Update(func(tx *Tx) { tx.PutFile(FileRec{Path: "a", DiskSize: ptr(int64(1))}) })
	require.Eventually(t, func() bool { return rows(t, f, "files") == 1 }, 10*time.Second, 20*time.Millisecond)
}

func TestFailedWriteStaysPending(t *testing.T) {
	w := create(t, Options{FlushDelay: time.Hour})
	_, err := w.db.ExecContext(t.Context(), `ALTER TABLE files RENAME TO files_away`)
	require.NoError(t, err)
	w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: "a", DiskSize: ptr(int64(1))})
		tx.SetHeadCommit(ptr(int64(7)))
	})
	require.Error(t, w.Flush(t.Context()))
	_, err = w.db.ExecContext(t.Context(), `ALTER TABLE files_away RENAME TO files`)
	require.NoError(t, err)

	n := reopen(t, w)
	require.Len(t, n.Files(), 1)
	require.EqualValues(t, 7, *n.Meta().HeadCommit)
}

func TestResetHeadReplacesTheHead(t *testing.T) {
	w := create(t, Options{})
	h := hash.Sum([]byte("x"))
	w.Update(func(tx *Tx) {
		tx.PutHead(HeadRec{Path: "old-1", Blob: h, Commit: 1})
		tx.PutHead(HeadRec{Path: "old-2", Blob: h, Commit: 1})
	})
	require.NoError(t, w.Flush(t.Context()))
	w.Update(func(tx *Tx) {
		tx.ResetHead()
		tx.PutHead(HeadRec{Path: "new", Blob: h, Commit: 2})
	})
	n := reopen(t, w)
	require.Equal(t, 1, n.HeadLen())
	_, ok := n.Head("new")
	require.True(t, ok)
}

func TestOneHeavyOperationAtATime(t *testing.T) {
	w := create(t, Options{})
	require.Nil(t, w.Busy())
	release, err := w.Begin("sync.run", "op-1")
	require.NoError(t, err)
	require.Equal(t, &rpcproto.BusyOp{OpID: "op-1", Kind: "sync.run"}, w.Busy())

	_, err = w.Begin("commit.create", "op-2")
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceBusy), err)
	var e *rpcproto.Error
	require.ErrorAs(t, err, &e)
	var d rpcproto.BusyDetails
	require.NoError(t, e.DecodeDetails(&d))
	require.Equal(t, rpcproto.BusyDetails{OpID: "op-1", Kind: "sync.run"}, d)

	release()
	release() // once is enough
	require.Nil(t, w.Busy())
	again, err := w.Begin("commit.create", "op-2")
	require.NoError(t, err)
	again()
}

func TestSettingsAndIgnore(t *testing.T) {
	w := create(t, Options{})
	require.True(t, w.Lockable("Content/A.uasset"), "the default patterns until the server tells")
	require.True(t, w.Text("Config/DefaultEngine.ini"))
	require.True(t, w.Ignored(".avcs/state.db", false))
	require.False(t, w.Ignored("Saved/log.txt", false))

	require.NoError(t, os.WriteFile(filepath.Join(w.Root(), ".avcsignore"), []byte("Saved/\n"), 0o600))
	n := reopen(t, w)
	require.True(t, n.Ignored("Saved", true))

	n.SetRepo(api.Repo{Settings: api.RepoSettings{LockablePatterns: []string{"*.psd"}, TextPatterns: []string{"*.md"}, EnforceReadonly: true}})
	require.True(t, n.Lockable("a.psd"))
	require.False(t, n.Lockable("a.uasset"))
	require.True(t, n.Text("readme.md"))
}

func TestSummary(t *testing.T) {
	w := create(t, Options{})
	h := hash.Sum([]byte("x"))
	w.SetRepo(api.Repo{Settings: api.RepoSettings{LockablePatterns: []string{"*.uasset"}, EnforceReadonly: true}})
	w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: "a", DiskSize: ptr(int64(1)), Excluded: true})
		tx.PutFile(FileRec{Path: "b", HaveBlob: &h, Conflict: &rpcproto.ConflictInfo{}})
	})
	w.SetLocks([]api.Lock{{Path: "x", Owner: api.UserShort{ID: 3}}, {Path: "y", Owner: api.UserShort{ID: 4}}})
	s := w.Summary(3)
	require.Equal(t, 1, s.ConflictCount)
	require.Equal(t, 1, s.ExcludedCount)
	require.Equal(t, 1, s.MyLocksCount)
	require.True(t, s.EnforceReadonly)
	require.Equal(t, []string{"*.uasset"}, s.Lockable)
	require.Zero(t, w.Summary(0).MyLocksCount, "nobody is logged in")
}

func TestLoadRefusesBrokenRows(t *testing.T) {
	w := create(t, Options{})
	_, err := w.db.ExecContext(t.Context(), `INSERT INTO files(path_key, path, have_blob) VALUES('a', 'a', x'00')`)
	require.NoError(t, err)
	require.NoError(t, w.Close(t.Context()))
	_, err = Open(t.Context(), w.Root(), Options{})
	require.ErrorContains(t, err, "have_blob")
}
