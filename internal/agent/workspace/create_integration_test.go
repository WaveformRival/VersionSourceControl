//go:build windows && integration

package workspace_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"avcs/internal/agent/creds"
	"avcs/internal/testutil"
	"avcs/pkg/api"
	"avcs/pkg/core/ignore"
	"avcs/pkg/rpcproto"
)

// loggedIn is an agent without working copies, logged in to srv.
func loggedIn(t *testing.T, srv *testutil.TestServer) synced {
	t.Helper()
	c, _, _ := startAgent(t, t.TempDir(), creds.NewMemory())
	s := synced{t: t, c: c, srv: srv}
	s.call(rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: srv.URL, Fingerprint: srv.Pin}, nil)
	s.call(rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: srv.URL, Login: "admin", Password: testutil.TestPassword}, nil)
	return s
}

func (s synced) params(mode rpcproto.WorkspaceMode, repo, root string) rpcproto.WorkspaceCreateParams {
	return rpcproto.WorkspaceCreateParams{
		ServerURL: s.srv.URL, Repo: repo, Branch: "main", RootPath: root, Mode: mode, OpID: uuid.NewString(),
	}
}

// create runs workspace.create and binds s to the new working copy.
func (s synced) create(p rpcproto.WorkspaceCreateParams) (synced, rpcproto.WorkspaceCreateResult) {
	s.t.Helper()
	var res rpcproto.WorkspaceCreateResult
	s.call(rpcproto.MethodWorkspaceCreate, p, &res)
	s.id, s.root = res.ID, res.RootPath
	return s, res
}

func (s synced) changes() rpcproto.ChangesResult {
	s.t.Helper()
	var res rpcproto.ChangesResult
	s.call(rpcproto.MethodChangesList, rpcproto.WorkspaceIDParams{WorkspaceID: s.id}, &res)
	return res
}

func (s synced) registered(repo string) []api.Workspace {
	s.t.Helper()
	var raw rpcproto.ServerCallResult
	s.call(rpcproto.MethodServerCall, rpcproto.ServerCallParams{
		ServerURL: s.srv.URL, Method: "GET", Path: "/api/v1/repos/" + repo + "/workspaces",
	}, &raw)
	var res api.WorkspacesResponse
	require.NoError(s.t, json.Unmarshal(raw.Body, &res))
	return res.Workspaces
}

// A1 (08): the clone of an empty repository.
func TestA1CloneOfAnEmptyRepository(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	root := filepath.Join(t.TempDir(), "Villa")
	s := loggedIn(t, srv)
	s, res := s.create(s.params(rpcproto.ModeClone, "villa", root))

	require.Equal(t, "Villa", res.Name)
	require.Equal(t, root, res.RootPath)
	require.Equal(t, srv.URL, res.ServerURL)
	require.Equal(t, "villa", res.Repo)
	require.Equal(t, "main", res.Branch)
	require.Equal(t, "admin", res.UserLogin)
	require.Equal(t, int64(0), *res.HeadCommit)
	require.Zero(t, res.IncomingCount)
	require.Zero(t, res.ChangeCount)
	require.Nil(t, res.BusyOp)
	require.Equal(t, rpcproto.ConnOnline, res.Connection)
	require.True(t, res.EnforceReadonly)
	require.NotEmpty(t, res.LockablePatterns)
	require.Empty(t, res.Warnings)

	name, err := windows.UTF16PtrFromString(filepath.Join(root, ".avcs"))
	require.NoError(t, err)
	attrs, err := windows.GetFileAttributes(name)
	require.NoError(t, err)
	require.NotZero(t, attrs&windows.FILE_ATTRIBUTE_HIDDEN, ".avcs is hidden")
	require.NoFileExists(t, filepath.Join(root, ".avcsignore"), "only adopt writes the template")
	changes := s.changes()
	require.Empty(t, changes.Changes)
	require.Empty(t, changes.Conflicts)

	list := s.registered("villa")
	require.Len(t, list, 1)
	require.Equal(t, res.ID, list[0].ID)
	require.Equal(t, "main", list[0].Branch)
	require.Equal(t, root, list[0].RootPath)
}

// T3.9: adopt_preview on a generated project with prepared differences gives
// the exact numbers, adopt leaves the files alone, and a clone gets everything.
func TestAdoptAndCloneAProject(t *testing.T) {
	const matching, differing, localOnly, serverOnly = 60, 7, 5, 4
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	root := filepath.Join(t.TempDir(), "Project")

	const rules = "/Saved/\n"
	changes := []testutil.Change{added(".avcsignore", rules)}
	write(t, filepath.Join(root, ".avcsignore"), rules)
	asset := func(kind string, i int) string { return "Content/" + kind + "/f" + strconv.Itoa(i) + ".uasset" }
	for i := range matching - 1 { // .avcsignore matches too
		changes = append(changes, added(asset("same", i), "same "+strconv.Itoa(i)))
		write(t, filepath.Join(root, asset("same", i)), "same "+strconv.Itoa(i))
	}
	var upload int64
	for i := range differing {
		changes = append(changes, added(asset("diff", i), "server "+strconv.Itoa(i)))
		local := "mine, longer " + strconv.Itoa(i)
		write(t, filepath.Join(root, asset("diff", i)), local)
		upload += int64(len(local))
	}
	for i := range localOnly {
		write(t, filepath.Join(root, asset("new", i)), "new")
		upload += 3
	}
	for i := range serverOnly {
		changes = append(changes, added(asset("missing", i), "there "+strconv.Itoa(i)))
	}
	write(t, filepath.Join(root, "Saved", "Logs", "editor.log"), "ignored")
	head := srv.Commit(t, "villa", "initial", changes...)

	s := loggedIn(t, srv)
	var preview rpcproto.AdoptPreviewResult
	s.call(rpcproto.MethodWorkspaceAdoptPrev, s.params(rpcproto.ModeAdopt, "villa", root), &preview)
	require.Equal(t, rpcproto.AdoptPreviewResult{
		Matching: matching, Differing: differing, LocalOnly: localOnly, ServerOnly: serverOnly, UploadBytesEstimate: upload,
	}, preview)
	require.NoDirExists(t, filepath.Join(root, ".avcs"), "a preview changes nothing")
	for _, w := range s.registered("villa") { // testutil has one of its own
		require.NotEqual(t, root, w.RootPath, "a preview registers nothing")
	}

	a, res := s.create(s.params(rpcproto.ModeAdopt, "villa", root))
	require.Equal(t, head, *res.HeadCommit)
	require.Equal(t, differing+localOnly, res.ChangeCount)
	require.Equal(t, serverOnly, res.IncomingCount)
	count := map[rpcproto.LocalState]int{}
	for _, f := range a.changes().Changes {
		count[f.Local]++
	}
	require.Equal(t, map[rpcproto.LocalState]int{rpcproto.LocalModified: differing, rpcproto.LocalAdded: localOnly}, count)
	require.Equal(t, rpcproto.LocalUnchanged, a.status(asset("same", 0)).Local)
	require.Equal(t, rpcproto.RemoteNewOnServer, a.status(asset("missing", 0)).Remote)
	require.True(t, a.readOnly(asset("same", 0)), "the read-only rule holds for an adopted folder")

	got := a.sync()
	require.Empty(t, got.Failed)
	require.Empty(t, got.Conflicts)
	require.Equal(t, serverOnly, got.Downloaded)
	require.Equal(t, "mine, longer 0", a.content(asset("diff", 0)), "adopt and sync keep what differs")

	// Another computer clones: the files of the head, byte for byte.
	other := loggedIn(t, srv)
	b, clone := other.create(other.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "Clone")))
	require.Zero(t, clone.IncomingCount)
	require.Zero(t, clone.ChangeCount)
	for _, c := range changes {
		require.Equal(t, *c.New, b.content(c.Path), c.Path)
	}
	require.True(t, b.readOnly(asset("same", 0)))

	// Refusals of the folder.
	for code, p := range map[string]rpcproto.WorkspaceCreateParams{
		rpcproto.CodeRootOverlaps: s.params(rpcproto.ModeAdopt, "villa", filepath.Join(root, "Content")),
		rpcproto.CodeRootNotEmpty: s.params(rpcproto.ModeClone, "villa", notEmpty(t)),
	} {
		err := s.c.Call(t.Context(), rpcproto.MethodWorkspaceCreate, p, nil, nil)
		require.True(t, rpcproto.IsCode(err, code), "%s: %v", code, err)
	}
}

// Adopting a project into an empty repository writes the .avcsignore of Unreal
// Engine, and every file that it does not exclude is new.
func TestAdoptIntoAnEmptyRepository(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	root := filepath.Join(t.TempDir(), "Project")
	write(t, filepath.Join(root, "Villa.uproject"), "{}")
	write(t, filepath.Join(root, "Content", "Villa.umap"), "map")
	write(t, filepath.Join(root, "Intermediate", "cache.bin"), "cache")
	write(t, filepath.Join(root, "Saved", "editor.log"), "log")

	s := loggedIn(t, srv)
	var preview rpcproto.AdoptPreviewResult
	s.call(rpcproto.MethodWorkspaceAdoptPrev, s.params(rpcproto.ModeAdopt, "villa", root), &preview)
	require.Equal(t, rpcproto.AdoptPreviewResult{LocalOnly: 2, UploadBytesEstimate: 5}, preview)
	require.NoFileExists(t, filepath.Join(root, ".avcsignore"))

	p := s.params(rpcproto.ModeAdopt, "villa", root)
	p.Name = "Вилла"
	a, res := s.create(p)
	require.Equal(t, "Вилла", res.Name)
	require.Equal(t, ignore.DefaultUETemplate, a.content(".avcsignore"))
	var added []string
	for _, f := range a.changes().Changes {
		require.Equal(t, rpcproto.LocalAdded, f.Local, f.Path)
		added = append(added, f.Path)
	}
	require.ElementsMatch(t, []string{".avcsignore", "Content/Villa.umap", "Villa.uproject"}, added)
}

func notEmpty(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "x"), nil, 0o600))
	return dir
}
