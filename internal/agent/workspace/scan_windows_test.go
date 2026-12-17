//go:build windows

package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"avcs/internal/clock"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

var past = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

// write puts a file into the working copy with an old mtime, so that it is not racy.
func write(t *testing.T, w *Workspace, rel, content string) string {
	t.Helper()
	abs := filepath.Join(w.Root(), filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o700))
	require.NoError(t, os.WriteFile(abs, []byte(content), 0o600))
	require.NoError(t, os.Chtimes(abs, past, past))
	return abs
}

func sum(s string) *hash.Hash { h := hash.Sum([]byte(s)); return &h }

func scanAll(t *testing.T, w *Workspace) {
	t.Helper()
	require.NoError(t, w.Scan(t.Context(), nil, nil))
}

func recorded(w *Workspace) []string {
	var out []string
	for _, f := range w.Files() {
		out = append(out, f.Path)
	}
	return out
}

func rec(t *testing.T, w *Workspace, rel string) FileRec {
	t.Helper()
	f, ok := w.File(rel)
	require.True(t, ok, rel)
	return f
}

func TestScanRecordsTheDisk(t *testing.T) {
	w := create(t, Options{})
	write(t, w, "Content/Maps/Вилла.umap", "map")
	write(t, w, "Config/DefaultGame.ini", "ini")
	write(t, w, "empty.txt", "")
	scanAll(t, w)

	require.ElementsMatch(t, []string{"Content/Maps/Вилла.umap", "Config/DefaultGame.ini", "empty.txt"}, recorded(w))
	f := rec(t, w, "Content/Maps/Вилла.umap")
	require.EqualValues(t, 3, *f.DiskSize)
	require.Equal(t, past.UnixNano(), f.DiskMtime)
	require.Equal(t, sum("map"), f.DiskBlob)
	require.False(t, f.DiskRacy)
	require.Nil(t, f.HaveBlob)

	s := w.Summary(0)
	require.False(t, s.Scanning)
	require.NotNil(t, s.LastScanAt)
	require.Empty(t, s.Problems)
	require.Equal(t, 3, rows(t, w, "files"), "the scan saves")
}

// 04 §4.1 step 4: a file written less than 2 s before it was hashed is hashed again.
func TestRacyFiles(t *testing.T) {
	clk := clock.NewFake(past.Add(time.Second))
	w := create(t, Options{Clock: clk})
	abs := write(t, w, "a.txt", "one")
	scanAll(t, w)
	require.True(t, rec(t, w, "a.txt").DiskRacy)

	// Same size and mtime, other content: only a racy record notices.
	require.NoError(t, os.WriteFile(abs, []byte("two"), 0o600))
	require.NoError(t, os.Chtimes(abs, past, past))
	clk.Advance(time.Hour)
	scanAll(t, w)
	f := rec(t, w, "a.txt")
	require.Equal(t, sum("two"), f.DiskBlob)
	require.False(t, f.DiskRacy)

	// Now it is trusted: the same size and mtime are not hashed again.
	require.NoError(t, os.WriteFile(abs, []byte("six"), 0o600))
	require.NoError(t, os.Chtimes(abs, past, past))
	scanAll(t, w)
	require.Equal(t, sum("two"), rec(t, w, "a.txt").DiskBlob)
}

// 04 §4.1 step 3: a rehash does not trust the size and the mtime.
func TestRehashHashesEveryFile(t *testing.T) {
	w := create(t, Options{})
	abs := write(t, w, "Content/a.uasset", "data")
	write(t, w, "Content/b.uasset", "same")
	scanAll(t, w)
	require.NoError(t, os.WriteFile(abs, []byte("zero"), 0o600))
	require.NoError(t, os.Chtimes(abs, past, past))
	scanAll(t, w)
	require.Equal(t, sum("data"), rec(t, w, "Content/a.uasset").DiskBlob)

	total := 0
	require.NoError(t, w.scanPaths(t.Context(), nil, func(p rpcproto.Progress) { total = p.FilesTotal }, scanRehash))
	require.Equal(t, sum("zero"), rec(t, w, "Content/a.uasset").DiskBlob)
	require.Equal(t, sum("same"), rec(t, w, "Content/b.uasset").DiskBlob)
	require.Equal(t, 2, total, "both files are hashed again")
}

func TestScanMarksWhatIsGone(t *testing.T) {
	w := create(t, Options{})
	a, b := write(t, w, "dir/a.txt", "a"), write(t, w, "b.txt", "b")
	w.Update(func(tx *Tx) { tx.PutFile(FileRec{Path: "dir/a.txt", HaveBlob: sum("a"), HaveCommit: 1}) })
	scanAll(t, w)
	require.NoError(t, os.Remove(a))
	require.NoError(t, os.Remove(b))
	scanAll(t, w)

	f := rec(t, w, "dir/a.txt")
	require.Nil(t, f.DiskSize)
	require.Nil(t, f.DiskBlob)
	require.NotNil(t, f.HaveBlob, "a deleted tracked file keeps what was received")
	_, ok := w.File("b.txt")
	require.False(t, ok, "an untracked file that is gone leaves no row")
}

// 04 §4.1 step 6 and §5.2: the head is taken as received when the disk already has it.
func TestSelfHealing(t *testing.T) {
	w := create(t, Options{})
	write(t, w, "synced.txt", "new")
	write(t, w, "Added.txt", "same")
	write(t, w, "conflicted.txt", "new")
	write(t, w, "other.txt", "mine")
	w.Update(func(tx *Tx) {
		for _, p := range []string{"synced.txt", "conflicted.txt", "other.txt"} {
			tx.PutHead(HeadRec{Path: p, Blob: *sum("new"), Size: 3, Commit: 9})
		}
		tx.PutHead(HeadRec{Path: "added.txt", Blob: *sum("same"), Size: 4, Commit: 9})
		tx.PutFile(FileRec{Path: "synced.txt", HaveBlob: sum("old"), HaveCommit: 1})
		tx.PutFile(FileRec{Path: "conflicted.txt", HaveBlob: sum("old"), HaveCommit: 1, Conflict: &rpcproto.ConflictInfo{}})
		tx.PutFile(FileRec{Path: "other.txt", HaveBlob: sum("old"), HaveCommit: 1})
	})
	scanAll(t, w)

	f := rec(t, w, "synced.txt")
	require.Equal(t, sum("new"), f.HaveBlob)
	require.EqualValues(t, 9, f.HaveCommit)
	require.EqualValues(t, 3, f.HaveSize)
	f = rec(t, w, "added.txt")
	require.Equal(t, sum("same"), f.HaveBlob, "the same file added here and on the server")
	require.Equal(t, "added.txt", f.Path, "a tracked file has the spelling of the server")
	require.Equal(t, sum("old"), rec(t, w, "conflicted.txt").HaveBlob)
	require.Equal(t, sum("old"), rec(t, w, "other.txt").HaveBlob)
}

// A19: ignored folders are not looked into, but what is tracked there stays tracked.
func TestIgnoredFolders(t *testing.T) {
	w := create(t, Options{})
	write(t, w, ".avcsignore", "/Saved/\n/Intermediate/\n*.log\n")
	write(t, w, "Saved/autosave.umap", "x")
	write(t, w, "Saved/Config/kept.ini", "kept")
	write(t, w, "Intermediate/obj.bin", "x")
	write(t, w, "Content/a.uasset", "a")
	write(t, w, "Content/noise.log", "x")
	write(t, w, "head.log", "x")
	w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: "Saved/Config/kept.ini", HaveBlob: sum("kept"), HaveCommit: 1})
		tx.PutHead(HeadRec{Path: "head.log", Blob: *sum("y"), Commit: 1})
	})
	scanAll(t, w)

	require.ElementsMatch(t, []string{".avcsignore", "Saved/Config/kept.ini", "Content/a.uasset", "head.log"}, recorded(w))
	require.Equal(t, sum("kept"), rec(t, w, "Saved/Config/kept.ini").DiskBlob)

	// A file that becomes ignored leaves the model.
	write(t, w, ".avcsignore", "/Saved/\n/Intermediate/\n*.log\nContent/\n")
	scanAll(t, w)
	require.NotContains(t, recorded(w), "Content/a.uasset")
}

func TestProblems(t *testing.T) {
	w := create(t, Options{})
	// Windows refuses these names without the \\?\ form.
	require.NoError(t, os.MkdirAll(filepath.Join(w.Root(), "Content"), 0o700))
	for _, name := range []string{`Content\aux.uasset`, `Content\dot.`} {
		p := `\\?\` + filepath.Join(w.Root(), "Content") + `\` + filepath.Base(name)
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
		t.Cleanup(func() { require.NoError(t, os.Remove(p)) })
	}
	target := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(target, "inside.txt"), []byte("x"), 0o600))
	link := filepath.Join(w.Root(), "link")
	out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, target).CombinedOutput() //nolint:gosec // G204: paths of the test
	require.NoError(t, err, string(out))
	t.Cleanup(func() { require.NoError(t, os.Remove(link)) })

	scanAll(t, w)
	got := map[string]rpcproto.ProblemKind{}
	for _, p := range w.Summary(0).Problems {
		require.NotEmpty(t, p.Message)
		got[p.Path] = p.Kind
	}
	require.Equal(t, map[string]rpcproto.ProblemKind{
		"Content/aux.uasset": rpcproto.ProblemInvalidPath,
		"Content/dot.":       rpcproto.ProblemInvalidPath,
		"link":               rpcproto.ProblemSymlink,
	}, got)
	require.Empty(t, w.Files(), "none of them is tracked, nor what is behind a link")

	// a scan of one folder keeps the problems of the others
	require.NoError(t, w.Scan(t.Context(), []string{"link"}, nil))
	require.Len(t, w.Summary(0).Problems, 3)
}

func TestScanOfAPartOfTheTree(t *testing.T) {
	w := create(t, Options{})
	a, b := write(t, w, "Content/Maps/a.umap", "a"), write(t, w, "Other/b.txt", "b")
	scanAll(t, w)
	require.NoError(t, os.Remove(a))
	require.NoError(t, os.Remove(b))
	write(t, w, "Content/new.uasset", "n")
	write(t, w, "Other/new.txt", "n")

	require.NoError(t, w.Scan(t.Context(), []string{"content"}, nil))
	require.ElementsMatch(t, []string{"Content/new.uasset", "Other/b.txt"}, recorded(w), "only the scope is looked at")

	require.NoError(t, w.Scan(t.Context(), []string{"Other/b.txt", "Other/new.txt", "no/such/file"}, nil))
	require.ElementsMatch(t, []string{"Content/new.uasset", "Other/new.txt"}, recorded(w))
}

func TestMissingRootDeletesNothing(t *testing.T) {
	w := create(t, Options{})
	write(t, w, "a.txt", "a")
	scanAll(t, w)
	w.root = filepath.Join(t.TempDir(), "unplugged")
	require.Error(t, w.Scan(t.Context(), nil, nil))
	require.NotNil(t, rec(t, w, "a.txt").DiskSize)
}

func TestCanceledScanDeletesNothing(t *testing.T) {
	w := create(t, Options{})
	a := write(t, w, "a.txt", "a")
	scanAll(t, w)
	require.NoError(t, os.Remove(a))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, w.Scan(ctx, nil, nil), context.Canceled)
	require.NotNil(t, rec(t, w, "a.txt").DiskSize)
}

func TestFileHeldByAnotherProgram(t *testing.T) {
	w := create(t, Options{})
	abs := write(t, w, "a.txt", "one")
	scanAll(t, w)
	require.NoError(t, os.WriteFile(abs, []byte("longer"), 0o600))

	p, err := windows.UTF16PtrFromString(abs)
	require.NoError(t, err)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0) // nobody else may read
	require.NoError(t, err)
	scanErr := w.Scan(t.Context(), nil, nil)
	require.NoError(t, windows.CloseHandle(h))
	require.NoError(t, scanErr)
	f := rec(t, w, "a.txt")
	require.EqualValues(t, 6, *f.DiskSize)
	require.Equal(t, sum("one"), f.DiskBlob, "the old hash stays")
	require.True(t, f.DiskRacy)

	scanAll(t, w)
	require.Equal(t, sum("longer"), rec(t, w, "a.txt").DiskBlob)
}

func TestScanReportsProgress(t *testing.T) {
	w := create(t, Options{})
	write(t, w, "a", "12")
	write(t, w, "b", "345")
	var last rpcproto.Progress
	require.NoError(t, w.Scan(t.Context(), nil, func(p rpcproto.Progress) { last = p }))
	require.Equal(t, rpcproto.Progress{Stage: "scan", FilesDone: 2, FilesTotal: 2, BytesDone: 5, BytesTotal: 5}, last)
}
