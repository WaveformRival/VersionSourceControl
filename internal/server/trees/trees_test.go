package trees_test

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/db"
	"avcs/internal/server/trees"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

const repoID = 1

type env struct {
	t     *testing.T
	d     *db.DB
	store *trees.Store
}

func newEnv(t *testing.T, cacheBytes int64) *env {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName), db.Options{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	return &env{t: t, d: d, store: trees.New(d, cacheBytes)}
}

func blob(s string) hash.Hash { return hash.Sum([]byte(s)) }

func add(path, content string) trees.Change {
	return trees.Change{Path: path, Action: api.ActionAdd, NewBlob: blob(content), Size: int64(len(content))}
}
func modify(path, base, content string) trees.Change {
	return trees.Change{Path: path, Action: api.ActionModify, BaseBlob: blob(base), NewBlob: blob(content), Size: int64(len(content))}
}
func remove(path, base string) trees.Change {
	return trees.Change{Path: path, Action: api.ActionDelete, BaseBlob: blob(base)}
}

// apply runs Apply in a transaction that is committed even with conflicts
// (Apply must have written nothing then).
func (e *env) apply(root hash.Hash, commit int64, changes ...trees.Change) *trees.Result {
	e.t.Helper()
	var res *trees.Result
	err := e.d.WriteTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		res, err = e.store.Apply(context.Background(), tx, repoID, root, commit, changes)
		return err
	})
	require.NoError(e.t, err)
	return res
}

// ok applies and requires success; it returns the new root.
func (e *env) ok(root hash.Hash, commit int64, changes ...trees.Change) hash.Hash {
	e.t.Helper()
	res := e.apply(root, commit, changes...)
	require.Empty(e.t, res.Conflicts)
	require.False(e.t, res.Root.IsZero())
	return res.Root
}

// snapshot lists the files of a tree as path → "content@commit".
func (e *env) snapshot(root hash.Hash) map[string]string {
	e.t.Helper()
	out := map[string]string{}
	require.NoError(e.t, e.store.Diff(context.Background(), nil, repoID, hash.Hash{}, root, func(d trees.DiffEntry) error {
		require.Equal(e.t, api.ActionAdd, d.Action)
		out[d.Path] = fmt.Sprintf("%s@%d", d.NewBlob.String()[:6], d.Commit)
		return nil
	}))
	return out
}

func tag(content string, commit int) string {
	return fmt.Sprintf("%s@%d", blob(content).String()[:6], commit)
}

func (e *env) diff(a, b hash.Hash) []trees.DiffEntry {
	e.t.Helper()
	var out []trees.DiffEntry
	require.NoError(e.t, e.store.Diff(context.Background(), nil, repoID, a, b, func(d trees.DiffEntry) error {
		out = append(out, d)
		return nil
	}))
	return out
}

func kinds(res *trees.Result) map[string]api.ConflictKind {
	m := map[string]api.ConflictKind{}
	for _, c := range res.Conflicts {
		m[c.Path] = c.Kind
	}
	return m
}

func TestEncodeCanonical(t *testing.T) {
	data, h, err := trees.Encode(nil)
	require.NoError(t, err)
	require.Equal(t, "[]", string(data))
	require.Equal(t, trees.EmptyHash(), h)

	entries := []trees.Entry{
		{Name: "b", Type: "f", Hash: "00", Size: 2, Commit: 3},
		{Name: "B", Type: "d", Hash: "11"},
		{Name: "a", Type: "f", Hash: "22", Size: 1, Commit: 1},
	}
	data, h, err = trees.Encode(entries)
	require.NoError(t, err)
	require.Equal(t, `[{"n":"B","t":"d","h":"11","s":0,"c":0},{"n":"a","t":"f","h":"22","s":1,"c":1},{"n":"b","t":"f","h":"00","s":2,"c":3}]`, string(data))
	require.Equal(t, hash.Sum(data), h)
}

func TestApplyFilesAndFolders(t *testing.T) {
	e := newEnv(t, 0)
	root := e.ok(hash.Hash{}, 1, add("Content/Maps/Villa.umap", "map1"), add("Content/Mat/M1.uasset", "m1"), add("readme.txt", "r1"))
	require.Equal(t, map[string]string{
		"Content/Maps/Villa.umap": tag("map1", 1), "Content/Mat/M1.uasset": tag("m1", 1), "readme.txt": tag("r1", 1),
	}, e.snapshot(root))

	// Sizes of the folders are the sums of the files below.
	top, err := e.store.Load(context.Background(), nil, repoID, root)
	require.NoError(t, err)
	require.Len(t, top, 2)
	require.Equal(t, "Content", top[0].Name)
	require.Equal(t, int64(len("map1")+len("m1")), top[0].Size)
	require.Zero(t, top[0].Commit)

	// modify keeps the case of the stored name and sets the commit
	root2 := e.ok(root, 2, modify("content/maps/villa.umap", "map1", "map2"))
	snap := e.snapshot(root2)
	require.Equal(t, tag("map2", 2), snap["Content/Maps/Villa.umap"])
	require.Equal(t, tag("m1", 1), snap["Content/Mat/M1.uasset"])

	// delete empties folders and removes them
	root3 := e.ok(root2, 3, remove("Content/Maps/Villa.umap", "map2"))
	require.NotContains(t, e.snapshot(root3), "Content/Maps/Villa.umap")
	top, err = e.store.Load(context.Background(), nil, repoID, root3)
	require.NoError(t, err)
	content, err := e.store.Load(context.Background(), nil, repoID, mustParse(t, top[0].Hash))
	require.NoError(t, err)
	require.Len(t, content, 1)
	require.Equal(t, "Mat", content[0].Name)

	// deleting everything gives the empty tree, which is stored
	root4 := e.ok(root3, 4, remove("Content/Mat/M1.uasset", "m1"), remove("readme.txt", "r1"))
	require.Equal(t, trees.EmptyHash(), root4)
	got, err := e.store.Load(context.Background(), nil, repoID, root4)
	require.NoError(t, err)
	require.Empty(t, got)
}

// Every branch of the pseudocode of 02 §6.
func TestApplyBranches(t *testing.T) {
	type tc struct {
		name    string
		changes []trees.Change
		want    map[string]api.ConflictKind // nil: success
		check   func(t *testing.T, e *env, root hash.Hash)
	}
	cases := []tc{
		{name: "delete of a file that is gone is skipped", changes: []trees.Change{remove("gone.txt", "x")}},
		{name: "delete of a folder path", changes: []trees.Change{remove("dir", "x")}, want: map[string]api.ConflictKind{"dir": api.ConflictTypeConflict}},
		{name: "delete with an old base", changes: []trees.Change{remove("a.txt", "old")}, want: map[string]api.ConflictKind{"a.txt": api.ConflictOutOfDate}},
		{name: "delete", changes: []trees.Change{remove("a.txt", "a1")}},
		{name: "modify of a missing file", changes: []trees.Change{modify("nope.txt", "x", "y")}, want: map[string]api.ConflictKind{"nope.txt": api.ConflictDeletedOnServer}},
		{name: "modify of a folder", changes: []trees.Change{modify("dir", "x", "y")}, want: map[string]api.ConflictKind{"dir": api.ConflictTypeConflict}},
		{name: "modify with an old base", changes: []trees.Change{modify("a.txt", "old", "new")}, want: map[string]api.ConflictKind{"a.txt": api.ConflictOutOfDate}},
		{name: "modify", changes: []trees.Change{modify("a.txt", "a1", "a2")}},
		{name: "add", changes: []trees.Change{add("new.txt", "n")}},
		{name: "add of the same file again", changes: []trees.Change{add("a.txt", "a1")}},
		{name: "add of another content", changes: []trees.Change{add("a.txt", "other")}, want: map[string]api.ConflictKind{"a.txt": api.ConflictAlreadyExists}},
		{name: "add with another case", changes: []trees.Change{add("A.TXT", "a1")}, want: map[string]api.ConflictKind{"A.TXT": api.ConflictPathCaseConflict}},
		{name: "add over a folder", changes: []trees.Change{add("dir", "x")}, want: map[string]api.ConflictKind{"dir": api.ConflictTypeConflict}},
		{name: "add below a file", changes: []trees.Change{add("a.txt/x", "x"), add("a.txt/y/z", "z")},
			want: map[string]api.ConflictKind{"a.txt/x": api.ConflictTypeConflict, "a.txt/y/z": api.ConflictTypeConflict}},
		{name: "file replaced by a folder in one commit", changes: []trees.Change{remove("a.txt", "a1"), add("a.txt/x", "x")}},
		{name: "folder replaced by a file in one commit is a conflict", changes: []trees.Change{remove("dir/f.txt", "f1"), add("dir", "x")},
			want: map[string]api.ConflictKind{"dir": api.ConflictTypeConflict}},
		{name: "a new folder takes the name of an existing one", changes: []trees.Change{add("DIR/new.txt", "n")},
			check: func(t *testing.T, e *env, root hash.Hash) {
				require.Contains(t, e.snapshot(root), "dir/new.txt")
				require.NotContains(t, e.snapshot(root), "DIR/new.txt")
			}},
		{name: "several conflicts are all reported", changes: []trees.Change{modify("nope.txt", "x", "y"), add("a.txt", "z"), remove("a.txt/q", "q")},
			want: map[string]api.ConflictKind{"nope.txt": api.ConflictDeletedOnServer, "a.txt": api.ConflictAlreadyExists, "a.txt/q": api.ConflictTypeConflict}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, 0)
			base := e.ok(hash.Hash{}, 1, add("a.txt", "a1"), add("dir/f.txt", "f1"))
			var before int
			require.NoError(t, e.d.Read(t.Context()).QueryRowContext(t.Context(), `SELECT COUNT(*) FROM trees`).Scan(&before))

			res := e.apply(base, 2, c.changes...)
			if c.want != nil {
				require.Equal(t, c.want, kinds(res))
				require.True(t, res.Root.IsZero())
				var after int
				require.NoError(t, e.d.Read(t.Context()).QueryRowContext(t.Context(), `SELECT COUNT(*) FROM trees`).Scan(&after))
				require.Equal(t, before, after, "a conflict writes nothing")
				return
			}
			require.Empty(t, res.Conflicts)
			if c.check != nil {
				c.check(t, e, res.Root)
			}
		})
	}
}

func TestConflictDetails(t *testing.T) {
	e := newEnv(t, 0)
	base := e.ok(hash.Hash{}, 7, add("a.txt", "a1"))
	res := e.apply(base, 8, modify("a.txt", "old", "new"), modify("none.txt", "x", "y"))
	require.Len(t, res.Conflicts, 2)
	byPath := map[string]api.Conflict{}
	for _, c := range res.Conflicts {
		byPath[c.Path] = c
	}
	c := byPath["a.txt"]
	require.NotNil(t, c.HeadBlob)
	require.Equal(t, blob("a1"), *c.HeadBlob)
	require.NotNil(t, c.HeadCommit)
	require.Equal(t, int64(7), *c.HeadCommit)
	c = byPath["none.txt"]
	require.Nil(t, c.HeadBlob)
	require.Nil(t, c.HeadCommit)
}

func TestApplyValidation(t *testing.T) {
	e := newEnv(t, 0)
	apply := func(changes ...trees.Change) error {
		return e.d.WriteTx(context.Background(), func(tx *sql.Tx) error {
			_, err := e.store.Apply(context.Background(), tx, repoID, hash.Hash{}, 1, changes)
			return err
		})
	}
	code := func(err error) apierr.Code {
		var ae *apierr.Error
		require.ErrorAs(t, err, &ae)
		return ae.Code
	}
	require.Equal(t, apierr.InvalidPath, code(apply(add("bad/../path", "x"))))
	require.Equal(t, apierr.InvalidPath, code(apply(add("con.txt", "x"))))
	require.Equal(t, apierr.ValidationFailed, code(apply(add("a.txt", "x"), add("A.TXT", "y"))))
	require.Equal(t, apierr.ValidationFailed, code(apply(trees.Change{Path: "a.txt", Action: "rename"})))
	require.Equal(t, apierr.ValidationFailed, code(apply(trees.Change{Path: "a.txt", Action: api.ActionAdd})))
	require.Equal(t, apierr.ValidationFailed, code(apply(trees.Change{Path: "a.txt", Action: api.ActionModify, NewBlob: blob("x")})))
	require.Equal(t, apierr.ValidationFailed, code(apply(trees.Change{Path: "a.txt", Action: api.ActionDelete})))
}

// The same content in another order of changes gives the same root.
func TestApplyDeterministic(t *testing.T) {
	changes := []trees.Change{
		add("Content/A/x.uasset", "1"), add("content/a/y.uasset", "2"), add("Content/B/z.umap", "3"),
		add("top.txt", "4"), add("Other/deep/er/f.bin", "5"),
	}
	roots := map[hash.Hash]bool{}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		e := newEnv(t, 0)
		shuffled := append([]trees.Change(nil), changes...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		roots[e.ok(hash.Hash{}, 1, shuffled...)] = true
	}
	require.Len(t, roots, 1)

	// Building in two commits or in one gives different commit numbers but the
	// same shape; with the same numbers it is the same root.
	e := newEnv(t, 0)
	one := e.ok(hash.Hash{}, 1, changes...)
	two := e.ok(e.ok(hash.Hash{}, 1, changes[:2]...), 1, changes[2:]...)
	require.Equal(t, one, two)
}

func TestDiff(t *testing.T) {
	e := newEnv(t, 0)
	a := e.ok(hash.Hash{}, 1, add("keep.txt", "k"), add("mod.txt", "m1"), add("gone.txt", "g"), add("dir/in.txt", "i"), add("sub/old.txt", "o"))
	b := e.ok(a, 2, modify("mod.txt", "m1", "m2"), remove("gone.txt", "g"), add("new.txt", "n"), add("sub/new.txt", "sn"), remove("sub/old.txt", "o"))

	var got []string
	for _, d := range e.diff(a, b) {
		got = append(got, fmt.Sprintf("%s %s", d.Action, d.Path))
	}
	require.Equal(t, []string{"delete gone.txt", "modify mod.txt", "add new.txt", "add sub/new.txt", "delete sub/old.txt"}, got)
	require.Empty(t, e.diff(a, a))

	mod := e.diff(a, b)[1]
	require.Equal(t, blob("m1"), mod.OldBlob)
	require.Equal(t, blob("m2"), mod.NewBlob)
	require.Equal(t, int64(2), mod.Commit)

	// a whole folder appears and disappears
	c := e.ok(b, 3, add("big/x/1.txt", "1"), add("big/x/2.txt", "2"))
	require.Equal(t, []string{"add big/x/1.txt", "add big/x/2.txt"}, paths(e.diff(b, c)))
	require.Equal(t, []string{"delete big/x/1.txt", "delete big/x/2.txt"}, paths(e.diff(c, b)))

	// emit can stop the walk
	stop := fmt.Errorf("stop")
	n := 0
	err := e.store.Diff(context.Background(), nil, repoID, hash.Hash{}, c, func(trees.DiffEntry) error { n++; return stop })
	require.ErrorIs(t, err, stop)
	require.Equal(t, 1, n)
}

func paths(ds []trees.DiffEntry) []string {
	var out []string
	for _, d := range ds {
		out = append(out, fmt.Sprintf("%s %s", d.Action, d.Path))
	}
	return out
}

func TestDiffFileFolderSwitch(t *testing.T) {
	e := newEnv(t, 0)
	file := e.ok(hash.Hash{}, 1, add("x", "f"), add("other.txt", "o"))
	folder := e.ok(file, 2, remove("x", "f"), add("x/a.txt", "a"), add("x/b.txt", "b"))
	require.Equal(t, []string{"delete x", "add x/a.txt", "add x/b.txt"}, paths(e.diff(file, folder)))
	require.Equal(t, []string{"delete x/a.txt", "delete x/b.txt", "add x"}, paths(e.diff(folder, file)))
}

func TestDiffCaseOfNames(t *testing.T) {
	e := newEnv(t, 0)
	a := e.ok(hash.Hash{}, 1, add("Readme.txt", "r"))
	// The same blob under another spelling is a delete and an add.
	// (one request cannot do both: the paths are equal by PathKey.)
	b := e.ok(e.ok(a, 2, remove("Readme.txt", "r")), 3, add("README.txt", "r"))
	require.Equal(t, []string{"delete Readme.txt", "add README.txt"}, paths(e.diff(a, b)))
	// Another blob under another spelling is a modify.
	c := e.ok(e.ok(a, 2, remove("Readme.txt", "r")), 3, add("README.txt", "r2"))
	d := e.diff(a, c)
	require.Len(t, d, 1)
	require.Equal(t, api.ActionModify, d[0].Action)
	require.Equal(t, "README.txt", d[0].Path)
}

// The cache stays within its limit and still gives right trees.
func TestCacheBounded(t *testing.T) {
	const limit = 20_000
	e := newEnv(t, limit)
	var roots []hash.Hash
	root := hash.Hash{}
	for i := range 60 {
		root = e.ok(root, int64(i+1), add(fmt.Sprintf("dir%d/file%d.uasset", i, i), fmt.Sprintf("c%d", i)),
			add(fmt.Sprintf("big/%d.txt", i), fmt.Sprintf("b%d", i)))
		roots = append(roots, root)
		require.LessOrEqual(t, e.store.CacheBytes(), int64(limit))
	}
	for i, r := range roots {
		_, err := e.store.Load(context.Background(), nil, repoID, r)
		require.NoError(t, err, i)
		require.LessOrEqual(t, e.store.CacheBytes(), int64(limit))
	}
	require.Positive(t, e.store.CacheBytes())
	require.Len(t, e.snapshot(root), 120)

	// A tree larger than the whole cache is not kept.
	tiny := newEnv(t, 100)
	r := tiny.ok(hash.Hash{}, 1, add("a.txt", "a"))
	_, err := tiny.store.Load(context.Background(), nil, repoID, r)
	require.NoError(t, err)
	require.Zero(t, tiny.store.CacheBytes())
}

func TestLoadMissingAndCorrupt(t *testing.T) {
	e := newEnv(t, 0)
	_, err := e.store.Load(context.Background(), nil, repoID, blob("nothing"))
	require.ErrorIs(t, err, trees.ErrTreeMissing)

	bad := blob("bad")
	require.NoError(t, e.d.WriteTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO trees (repo_id, hash, data) VALUES (?, ?, ?)`, repoID, bad[:], []byte("not zstd"))
		return err
	}))
	_, err = e.store.Load(context.Background(), nil, repoID, bad)
	require.Error(t, err)

	notJSON := blob("notjson")
	packed, err := compress.EncodeZstd([]byte(`{"x":1}`))
	require.NoError(t, err)
	require.NoError(t, e.d.WriteTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO trees (repo_id, hash, data) VALUES (?, ?, ?)`, repoID, notJSON[:], packed)
		return err
	}))
	_, err = e.store.Load(context.Background(), nil, repoID, notJSON)
	require.Error(t, err)
}

func TestTreesStoredAsZstd(t *testing.T) {
	e := newEnv(t, 0)
	root := e.ok(hash.Hash{}, 1, add("a.txt", "a"))
	var data []byte
	require.NoError(t, e.d.Read(t.Context()).QueryRowContext(t.Context(), `SELECT data FROM trees WHERE hash = ?`, root[:]).Scan(&data))
	raw, err := compress.DecodeFrame(data)
	require.NoError(t, err)
	require.Equal(t, root, hash.Sum(raw))
}

func mustParse(t *testing.T, s string) hash.Hash {
	t.Helper()
	h, err := hash.Parse(s)
	require.NoError(t, err)
	return h
}
