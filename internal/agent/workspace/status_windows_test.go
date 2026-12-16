package workspace_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/workspace"
	"avcs/pkg/api"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

type statusEnv struct {
	r    *workspace.Registry
	w    *workspace.Workspace
	id   string
	root string
}

// statusTree is a scanned working copy with a file in every state.
func statusTree(t *testing.T) statusEnv {
	t.Helper()
	e := newEnv(t)
	require.NoError(t, e.st.SetServerUser(t.Context(), serverURL, "me", &api.User{ID: me}))
	row, w := add(t, e.st, "Status")
	root := row.RootPath
	save(t, root, ".avcsignore", "/Saved/\n*.log\n")
	for _, f := range []string{
		"Content/same.uasset", "Content/edited.uasset", "Content/old.uasset", "Content/gone.uasset",
		"Content/local.uasset", "Content/later.uasset", "Content/Maps/Villa.umap", "Content/clash.uasset",
		"Saved/tracked.uasset", "Saved/cache.bin", "run.log",
	} {
		save(t, root, f, "v1")
	}
	save(t, root, "Content/edited.uasset", "mine")
	save(t, root, "Content/clash.uasset", "mine")
	v1, v2 := hash.Sum([]byte("v1")), hash.Sum([]byte("v2"))
	w.Update(func(tx *workspace.Tx) {
		have := func(path string) {
			tx.PutFile(workspace.FileRec{Path: path, HaveBlob: &v1, HaveSize: 2, HaveCommit: 1})
		}
		head := func(path string, blob hash.Hash, commit int64) {
			tx.PutHead(workspace.HeadRec{Path: path, Blob: blob, Size: 2, Commit: commit})
		}
		for _, p := range []string{"Content/same.uasset", "Content/edited.uasset", "Content/Maps/Villa.umap", "Saved/tracked.uasset"} {
			have(p)
			head(p, v1, 1)
		}
		have("Content/old.uasset") // outdated
		head("Content/old.uasset", v2, 2)
		have("Content/clash.uasset") // outdated and edited here
		head("Content/clash.uasset", v2, 2)
		have("Content/gone.uasset") // deleted on the server
		have("Content/removed.uasset")
		head("Content/removed.uasset", v1, 1)
		head("Content/Server/new.uasset", v2, 2)
		tx.SetHeadCommit(ptrTo(int64(2)))
	})
	w.SetLocks([]api.Lock{{Path: "content/maps/villa.umap", Owner: api.UserShort{ID: me, Login: "me", DisplayName: "Me"}, HostName: "PC", WorkspaceID: "other"}})
	w.SetRepo(api.Repo{Settings: api.RepoSettings{LockablePatterns: []string{"*.uasset", "*.umap"}, EnforceReadonly: true}})
	require.NoError(t, w.Scan(t.Context(), nil, nil))
	w.Update(func(tx *workspace.Tx) { // only a file that is on disk can be excluded
		f, _ := tx.File("Content/later.uasset")
		f.Excluded = true
		tx.PutFile(f)
	})
	require.NoError(t, w.Close(t.Context()))

	r := open(t, e.st)
	ws, err := r.Get(row.ID)
	require.NoError(t, err)
	// The settings and the locks are not stored in state.db.
	ws.SetRepo(api.Repo{Settings: api.RepoSettings{LockablePatterns: []string{"*.uasset", "*.umap"}, EnforceReadonly: true}})
	ws.SetLocks([]api.Lock{{Path: "content/maps/villa.umap", Owner: api.UserShort{ID: me, Login: "me", DisplayName: "Me"}, HostName: "PC", WorkspaceID: "other"}})
	ws.SetIgnore("/Saved/\n*.log\n")
	return statusEnv{r: r, w: ws, id: row.ID, root: root}
}

func ptrTo[T any](v T) *T { return &v }

func (s statusEnv) get(t *testing.T, p rpcproto.StatusParams) rpcproto.StatusResult {
	t.Helper()
	p.WorkspaceID = s.id
	res, err := s.r.Status(t.Context(), p)
	require.NoError(t, err)
	return res
}

// states maps the path of every file to "local/remote".
func states(files []rpcproto.FileStatus) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		out[f.Path] = string(f.Local) + "/" + string(f.Remote)
	}
	return out
}

func TestStatusGet(t *testing.T) {
	s := statusTree(t)
	all := s.get(t, rpcproto.StatusParams{Paths: []string{s.root}})
	require.Equal(t, map[string]string{
		".avcsignore":               "added/none",
		"Content/same.uasset":       "unchanged/current",
		"Content/edited.uasset":     "modified/current",
		"Content/old.uasset":        "unchanged/outdated",
		"Content/clash.uasset":      "modified/outdated",
		"Content/gone.uasset":       "unchanged/deleted_on_server",
		"Content/removed.uasset":    "deleted/current",
		"Content/Server/new.uasset": "absent/new_on_server",
		"Content/local.uasset":      "added/none",
		"Content/later.uasset":      "excluded/none",
		"Content/Maps/Villa.umap":   "unchanged/current",
		"Saved/tracked.uasset":      "unchanged/current",
	}, states(all.Files))
	require.Nil(t, all.Dirs)

	interesting := s.get(t, rpcproto.StatusParams{OnlyInteresting: true})
	require.NotContains(t, states(interesting.Files), "Content/same.uasset")
	require.Contains(t, states(interesting.Files), "Content/Maps/Villa.umap", "locked")
	require.Len(t, interesting.Files, 10)

	// Fields of one file; the path of the client may differ in case and slashes.
	one := s.get(t, rpcproto.StatusParams{Paths: []string{filepath.ToSlash(s.root) + "/content/MAPS/villa.umap"}})
	require.Len(t, one.Files, 1)
	f := one.Files[0]
	require.Equal(t, "Content/Maps/Villa.umap", f.Path)
	require.Equal(t, filepath.Join(s.root, "Content", "Maps", "Villa.umap"), f.AbsPath)
	require.True(t, f.Tracked && f.Lockable)
	require.False(t, f.Text)
	require.Equal(t, int64(2), f.Size)
	require.Equal(t, int64(1), *f.HaveCommit)
	require.Equal(t, int64(1), *f.HeadCommit)
	require.Equal(t, &rpcproto.FileLock{OwnerLogin: "me", OwnerName: "Me", IsMine: true, WorkspaceID: "other", HostName: "PC"}, f.Lock)
	require.False(t, f.Readonly, "locked by me")
	same := s.get(t, rpcproto.StatusParams{Paths: []string{"Content/same.uasset"}}).Files[0]
	require.True(t, same.Readonly)
	require.Nil(t, same.Lock)

	// An ignored file is told about only when it is asked for by name.
	asked := s.get(t, rpcproto.StatusParams{Paths: []string{"run.log", "Saved/cache.bin", "nothing.txt"}})
	require.Equal(t, map[string]string{"run.log": "ignored/none", "Saved/cache.bin": "ignored/none"}, states(asked.Files))
	// A file that no scan has met yet.
	save(t, s.root, "Content/Fresh.uasset", "new")
	fresh := s.get(t, rpcproto.StatusParams{Paths: []string{"content/fresh.uasset"}})
	require.Equal(t, map[string]string{"Content/Fresh.uasset": "added/none"}, states(fresh.Files))

	_, err := s.r.Status(t.Context(), rpcproto.StatusParams{WorkspaceID: s.id, Paths: []string{t.TempDir()}})
	require.True(t, rpcproto.IsCode(err, rpcproto.CodePathOutsideWorkspace), "%v", err)
}

func TestStatusGetOfAFolder(t *testing.T) {
	s := statusTree(t)
	no := false
	save(t, s.root, "Intermediate/x.bin", "x") // on disk, not ignored by these rules
	save(t, s.root, "Content/Empty/y.log", "y")

	root := s.get(t, rpcproto.StatusParams{Paths: []string{s.root}, Recursive: &no})
	require.Equal(t, map[string]string{".avcsignore": "added/none"}, states(root.Files))
	require.Equal(t, api.List[rpcproto.Dir]{
		{Path: "Content", Name: "Content"},
		{Path: "Intermediate", Name: "Intermediate"},
		{Path: "Saved", Name: "Saved"}, // ignored, but holds a versioned file
	}, root.Dirs)

	content := s.get(t, rpcproto.StatusParams{Paths: []string{"content"}, Recursive: &no})
	require.Len(t, content.Files, 8)
	require.Equal(t, api.List[rpcproto.Dir]{
		{Path: "Content/Empty", Name: "Empty"},
		{Path: "Content/Maps", Name: "Maps"},
		{Path: "Content/Server", Name: "Server"}, // only the head has it
	}, content.Dirs)

	file := s.get(t, rpcproto.StatusParams{Paths: []string{"Content/same.uasset"}, Recursive: &no})
	require.Len(t, file.Files, 1)
	require.Nil(t, file.Dirs)
}

func TestChangesList(t *testing.T) {
	s := statusTree(t)
	res, err := s.r.Changes(t.Context(), s.id)
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		".avcsignore":            "added/none",
		"Content/edited.uasset":  "modified/current",
		"Content/clash.uasset":   "modified/outdated",
		"Content/removed.uasset": "deleted/current",
		"Content/local.uasset":   "added/none",
	}, states(res.Changes), "nothing of Saved (A19)")
	require.Equal(t, map[string]string{"Content/later.uasset": "excluded/none"}, states(res.Excluded))
	require.Empty(t, res.Conflicts)
	info, err := s.r.Info(t.Context(), s.id)
	require.NoError(t, err)
	require.Equal(t, 5, info.ChangeCount)
	require.Equal(t, 1, info.ExcludedCount)

	s.w.Update(func(tx *workspace.Tx) {
		f, _ := tx.File("Content/clash.uasset")
		f.Conflict = &rpcproto.ConflictInfo{Kind: rpcproto.ConflictBothModified}
		tx.PutFile(f)
	})
	res, err = s.r.Changes(t.Context(), s.id)
	require.NoError(t, err)
	require.Len(t, res.Changes, 4)
	require.Equal(t, map[string]string{"Content/clash.uasset": "conflicted/outdated"}, states(res.Conflicts))
}

func TestIncomingList(t *testing.T) {
	s := statusTree(t)
	res, err := s.r.Incoming(s.id)
	require.NoError(t, err)
	require.Equal(t, int64(2), *res.HeadCommit)
	require.Equal(t, api.List[rpcproto.IncomingItem]{
		{Path: "Content/clash.uasset", Action: api.ActionModify, Size: 2, CommitID: 2, Conflict: true},
		{Path: "Content/gone.uasset", Action: api.ActionDelete, CommitID: 2},
		{Path: "Content/old.uasset", Action: api.ActionModify, Size: 2, CommitID: 2},
		{Path: "Content/Server/new.uasset", Action: api.ActionAdd, Size: 2, CommitID: 2},
	}, res.Items)
	info, err := s.r.Info(t.Context(), s.id)
	require.NoError(t, err)
	require.Equal(t, len(res.Items), info.IncomingCount)

	s.w.Update(func(tx *workspace.Tx) { tx.SetHeadCommit(nil) })
	res, err = s.r.Incoming(s.id)
	require.NoError(t, err)
	require.Nil(t, res.HeadCommit)
	require.Empty(t, res.Items)
}

const (
	modelFiles = 100000
	askedPaths = 1000
)

// bigModel is a registry whose working copy has modelFiles tracked files in
// memory, and the parameters of a status.get of askedPaths of them.
func bigModel(tb testing.TB) (*workspace.Registry, rpcproto.StatusParams) {
	tb.Helper()
	dir := tb.TempDir()
	st := newStore(tb, filepath.Join(dir, "agent.db"))
	require.NoError(tb, st.SetServerUser(context.Background(), serverURL, "me", &api.User{ID: me}))
	row, w := add(tb, st, "Big")
	path := func(i int) string {
		return fmt.Sprintf("Content/__ExternalActors__/Maps/L%d/%X/%02X/%032x.uasset", i%8, i%16, i/16%64, i)
	}
	blob := hash.Sum([]byte("v1"))
	w.Update(func(tx *workspace.Tx) {
		for i := range modelFiles {
			p := path(i)
			tx.PutFile(workspace.FileRec{Path: p, HaveBlob: &blob, HaveSize: 2, HaveCommit: 1, DiskSize: ptrTo(int64(2)), DiskBlob: &blob})
			tx.PutHead(workspace.HeadRec{Path: p, Blob: blob, Size: 2, Commit: 1})
		}
		tx.SetHeadCommit(ptrTo(int64(1)))
	})
	require.NoError(tb, w.Close(context.Background()))
	r := workspace.NewRegistry(workspace.RegistryOptions{Store: st})
	require.NoError(tb, r.Open(context.Background()))
	tb.Cleanup(func() { r.Close(context.Background()) })
	ws, err := r.Get(row.ID)
	require.NoError(tb, err)
	ws.SetRepo(api.Repo{Settings: api.RepoSettings{LockablePatterns: []string{"*.uasset", "*.umap"}, EnforceReadonly: true}})

	p := rpcproto.StatusParams{WorkspaceID: row.ID}
	for i := range askedPaths {
		p.Paths = append(p.Paths, filepath.Join(row.RootPath, filepath.FromSlash(path(i*(modelFiles/askedPaths)))))
	}
	return r, p
}

// statusOnce is status.get with the encoding of its answer.
func statusOnce(tb testing.TB, r *workspace.Registry, p rpcproto.StatusParams) time.Duration {
	tb.Helper()
	start := time.Now()
	res, err := r.Status(context.Background(), p)
	require.NoError(tb, err)
	_, err = json.Marshal(res)
	require.NoError(tb, err)
	took := time.Since(start)
	require.Len(tb, res.Files, askedPaths)
	return took
}

// 08 §6.3: status.get of 1000 paths takes at most 50 ms.
func BenchmarkStatus1000(b *testing.B) {
	r, p := bigModel(b)
	for b.Loop() {
		statusOnce(b, r, p)
	}
}
