//go:build windows && integration

package workspace_test

import (
	"bytes"
	"context"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"avcs/internal/agent/creds"
	"avcs/internal/testutil"
	"avcs/pkg/agentclient"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

// noise is content that does not compress, the same for the same seed.
func noise(seed uint64, size int) string {
	b := make([]byte, size)
	r := rand.NewChaCha8([32]byte{byte(seed), byte(seed >> 8)})
	_, _ = r.Read(b) // never fails
	return string(b)
}

type synced struct {
	t    *testing.T
	c    *agentclient.Client
	id   string
	root string
	srv  *testutil.TestServer
}

func (s synced) call(method string, params, out any) {
	s.t.Helper()
	require.NoError(s.t, s.c.Call(s.t.Context(), method, params, out, nil))
}

func (s synced) info() rpcproto.WorkspaceInfo {
	s.t.Helper()
	var info rpcproto.WorkspaceInfo
	s.call(rpcproto.MethodWorkspaceInfo, rpcproto.WorkspaceIDParams{WorkspaceID: s.id}, &info)
	return info
}

func (s synced) sync() rpcproto.SyncResult {
	s.t.Helper()
	var res rpcproto.SyncResult
	s.call(rpcproto.MethodSyncRun, rpcproto.SyncParams{WorkspaceID: s.id, OpID: uuid.NewString()}, &res)
	return res
}

func (s synced) status(path string) rpcproto.FileStatus {
	s.t.Helper()
	var res rpcproto.StatusResult
	s.call(rpcproto.MethodStatusGet, rpcproto.StatusParams{WorkspaceID: s.id, Paths: []string{path}}, &res)
	require.Len(s.t, res.Files, 1, path)
	return res.Files[0]
}

func (s synced) abs(path string) string { return filepath.Join(s.root, filepath.FromSlash(path)) }

func (s synced) content(path string) string {
	s.t.Helper()
	b, err := os.ReadFile(s.abs(path))
	require.NoError(s.t, err)
	return string(b)
}

func (s synced) readOnly(path string) bool {
	s.t.Helper()
	info, err := os.Stat(s.abs(path))
	require.NoError(s.t, err)
	return info.Mode().Perm()&0o200 == 0
}

// waitFor waits until the agent knows the commit.
func (s synced) waitFor(commit int64) {
	s.t.Helper()
	require.Eventually(s.t, func() bool {
		h := s.info().HeadCommit
		return h != nil && *h == commit
	}, 20*time.Second, 20*time.Millisecond)
}

// emptyCopy is an agent with a working copy of "villa" that has nothing yet,
// as workspace.create (T3.9) will leave it.
func emptyCopy(t *testing.T, srv *testutil.TestServer) synced {
	t.Helper()
	home, tokens := t.TempDir(), creds.NewMemory()
	c, cfg, stop := startAgent(t, home, tokens)
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: srv.URL, Fingerprint: srv.Pin}, nil, nil))
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAuthLogin,
		rpcproto.AuthLoginParams{ServerURL: srv.URL, Login: "admin", Password: testutil.TestPassword}, nil, nil))
	stop()
	st := newStore(t, cfg.DBPath())
	row, w := add(t, st, "Copy")
	require.NoError(t, w.Close(t.Context()))
	setServerURL(t, row.RootPath, srv.URL)
	_, err := st.DB().ExecContext(t.Context(), `UPDATE workspaces SET server_url = ?`, srv.URL)
	require.NoError(t, err)
	c, _, _ = startAgent(t, home, tokens)
	s := synced{t: t, c: c, id: row.ID, root: row.RootPath, srv: srv}
	require.Eventually(t, func() bool { return s.info().HeadCommit != nil }, 20*time.Second, 50*time.Millisecond)
	return s
}

func added(path, content string) testutil.Change { return testutil.Change{Path: path, New: &content} }

func edit(path, old, new string) testutil.Change {
	return testutil.Change{Path: path, Old: &old, New: &new}
}

func remove(path, old string) testutil.Change { return testutil.Change{Path: path, Old: &old} }

// T3.8: A3, A4, A11 and A13 (08) against a real server.
func TestSyncAgainstTheServer(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	large := noise(1, 20<<20) // several chunks, each fetched by itself
	const map1, text1 = "map version 1", "[Settings]\nA=1\n"
	changes := []testutil.Change{
		added("Content/Maps/Villa.umap", map1),
		added("Content/Big/scan.uasset", large),
		added("Config/Default.ini", text1),
		added("Content/Old/Sub/gone.uasset", "soon deleted"),
		added("Content/empty.txt", ""),
	}
	for i := range 40 {
		changes = append(changes, added("Content/Many/a"+strconv.Itoa(i)+".uasset", "asset "+strconv.Itoa(i)))
	}
	first := srv.Commit(t, "villa", "initial", changes...)

	// A3: another computer takes everything.
	s := emptyCopy(t, srv)
	s.waitFor(first)
	require.Equal(t, len(changes), s.info().IncomingCount)
	res := s.sync()
	require.Empty(t, res.Failed)
	require.Empty(t, res.Conflicts)
	require.Equal(t, len(changes), res.Downloaded)
	require.True(t, res.UpToDate)
	require.Equal(t, first, *res.HeadCommit)
	for _, c := range changes {
		require.Equal(t, hash.Sum([]byte(*c.New)), hash.Sum([]byte(s.content(c.Path))), c.Path)
	}
	require.True(t, s.readOnly("Content/Maps/Villa.umap"), "a lockable file is read-only")
	require.False(t, s.readOnly("Config/Default.ini"), "a text file is not")
	info := s.info()
	require.Zero(t, info.IncomingCount)
	require.Zero(t, info.ChangeCount)
	require.Equal(t, rpcproto.SyncResult{Conflicts: []string{}, Failed: []rpcproto.Failure{}, HeadCommit: &first, UpToDate: true}, s.sync())

	// A4: a commit of somebody else is seen at once and taken by sync.
	const text2 = "[Settings]\nA=2\n"
	second := srv.Commit(t, "villa", "settings", edit("Config/Default.ini", text1, text2))
	require.Eventually(t, func() bool { return s.info().IncomingCount == 1 }, 2*time.Second, 20*time.Millisecond)
	res = s.sync()
	require.Equal(t, 1, res.Downloaded)
	require.Equal(t, text2, s.content("Config/Default.ini"))
	require.Equal(t, second, *s.status("Config/Default.ini").HaveCommit)

	// A11: a deleted file goes, with the folders that became empty.
	third := srv.Commit(t, "villa", "remove", remove("Content/Old/Sub/gone.uasset", "soon deleted"))
	s.waitFor(third)
	res = s.sync()
	require.Equal(t, 1, res.Deleted)
	require.NoDirExists(t, s.abs("Content/Old"))
	require.DirExists(t, s.abs("Content"))

	// A13: a file held without FILE_SHARE_DELETE fails; the others are updated.
	const map2 = "map version 2"
	const many = "asset 0 again"
	fourth := srv.Commit(t, "villa", "map",
		edit("Content/Maps/Villa.umap", map1, map2), edit("Content/Many/a0.uasset", "asset 0", many))
	s.waitFor(fourth)
	name, err := windows.UTF16PtrFromString(s.abs("Content/Maps/Villa.umap"))
	require.NoError(t, err)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	require.NoError(t, err)
	res = s.sync()
	require.Len(t, res.Failed, 1, "%+v", res)
	require.Equal(t, rpcproto.CodeFileInUse, res.Failed[0].Code)
	require.Equal(t, "Content/Maps/Villa.umap", res.Failed[0].Path)
	require.False(t, res.UpToDate)
	require.Equal(t, many, s.content("Content/Many/a0.uasset"))
	require.NoError(t, windows.CloseHandle(h))
	require.Equal(t, map1, s.content("Content/Maps/Villa.umap"))
	res = s.sync()
	require.Empty(t, res.Failed)
	require.Equal(t, map2, s.content("Content/Maps/Villa.umap"))
	require.True(t, res.UpToDate)
	require.True(t, s.readOnly("Content/Maps/Villa.umap"))

	// An older state on request.
	var old rpcproto.SyncResult
	s.call(rpcproto.MethodSyncRun, rpcproto.SyncParams{WorkspaceID: s.id, ToCommit: &first, Paths: []string{"Content"}, OpID: uuid.NewString()}, &old)
	require.Empty(t, old.Failed)
	require.Equal(t, map1, s.content("Content/Maps/Villa.umap"))
	require.Equal(t, "soon deleted", s.content("Content/Old/Sub/gone.uasset"))
	require.Equal(t, text2, s.content("Config/Default.ini"), "outside the scope")
	require.False(t, old.UpToDate)
	require.Equal(t, rpcproto.RemoteOutdated, s.status("Content/Maps/Villa.umap").Remote)

	// A local change meets a new version: a conflict, the file is not touched.
	require.Empty(t, s.sync().Failed)
	require.NoError(t, os.Chmod(s.abs("Content/Many/a1.uasset"), 0o600))
	require.NoError(t, os.WriteFile(s.abs("Content/Many/a1.uasset"), []byte("mine"), 0o600))
	fifth := srv.Commit(t, "villa", "theirs", edit("Content/Many/a1.uasset", "asset 1", "theirs"))
	s.waitFor(fifth)
	res = s.sync()
	require.Equal(t, []string{"Content/Many/a1.uasset"}, []string(res.Conflicts))
	require.Equal(t, "mine", s.content("Content/Many/a1.uasset"))
	got := s.status("Content/Many/a1.uasset")
	require.Equal(t, rpcproto.LocalConflicted, got.Local)
	require.Equal(t, rpcproto.ConflictBothModified, got.Conflict.Kind)
	require.Equal(t, fifth, *got.Conflict.ServerCommit)
}

// A14 (08): the agent is killed in the middle of a sync; after a restart
// nothing looks changed and the next sync finishes the work.
func TestA14AgentKilledDuringSync(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	var changes []testutil.Change
	for i := range 200 {
		changes = append(changes, added("Content/f"+strconv.Itoa(i)+".uasset", noise(uint64(i), 300<<10)))
	}
	head := srv.Commit(t, "villa", "initial", changes...)

	home, tokens := t.TempDir(), creds.NewMemory()
	_, cfg, stop := startAgent(t, home, tokens) // creates agent.db
	stop()
	st := newStore(t, cfg.DBPath())
	require.NoError(t, st.EnsureServer(t.Context(), srv.URL))
	row, w := add(t, st, "Killed")
	require.NoError(t, w.Close(t.Context()))
	setServerURL(t, row.RootPath, srv.URL)
	_, err := st.DB().ExecContext(t.Context(), `UPDATE workspaces SET server_url = ?`, srv.URL)
	require.NoError(t, err)

	exe := filepath.Join(t.TempDir(), "avcs-agent.exe")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-ldflags", "-X avcs/pkg/brand.Version=1.0.0", "-o", exe, "avcs/cmd/avcs-agent").CombinedOutput() //nolint:gosec // G204: fixed arguments
	require.NoError(t, err, string(out))
	run := func() (*exec.Cmd, synced) {
		pipe := `\\.\pipe\avcs-test-` + uuid.NewString()
		cmd := exec.CommandContext(context.Background(), exe) //nolint:gosec // G204: the binary built above
		cmd.Env = append(os.Environ(), rpcproto.EnvAgentHome+"="+home, rpcproto.EnvPipeName+"="+pipe,
			rpcproto.EnvCredsStorage+"=memory", rpcproto.EnvNoAutostart+"=1")
		cmd.Stdout, cmd.Stderr = io.Discard, &bytes.Buffer{}
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }) // may be dead already
		var c *agentclient.Client
		require.Eventually(t, func() bool {
			c, err = agentclient.Dial(t.Context(), pipe)
			return err == nil
		}, 20*time.Second, 50*time.Millisecond)
		t.Cleanup(func() { _ = c.Close() }) // the agent is gone by then
		s := synced{t: t, c: c, id: row.ID, root: row.RootPath, srv: srv}
		s.call(rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: rpcproto.ClientDesktop}, nil)
		s.call(rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: srv.URL, Fingerprint: srv.Pin}, nil)
		s.call(rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: srv.URL, Login: "admin", Password: testutil.TestPassword}, nil)
		s.waitFor(head)
		return cmd, s
	}

	cmd, s := run()
	finished := make(chan error, 1)
	go func() {
		finished <- s.c.Call(context.Background(), rpcproto.MethodSyncRun,
			rpcproto.SyncParams{WorkspaceID: s.id, OpID: uuid.NewString()}, nil, nil)
	}()
	require.Eventually(t, func() bool {
		entries, err := os.ReadDir(filepath.Join(s.root, "Content"))
		return err == nil && len(entries) >= 40
	}, 60*time.Second, time.Millisecond)
	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait() // killed
	require.Error(t, <-finished, "the sync did not end")
	entries, err := os.ReadDir(filepath.Join(s.root, "Content"))
	require.NoError(t, err)
	require.Less(t, len(entries), len(changes), "killed in the middle")

	_, s = run()
	require.Eventually(t, func() bool { return s.info().LastScanAt != nil }, 30*time.Second, 50*time.Millisecond)
	info := s.info()
	require.Zero(t, info.ChangeCount, "nothing looks changed")
	require.Zero(t, info.ConflictCount)
	require.Equal(t, len(changes)-len(entries), info.IncomingCount, "what is missing stays incoming")
	res := s.sync()
	require.Empty(t, res.Failed)
	require.Empty(t, res.Conflicts)
	require.True(t, res.UpToDate)
	for _, c := range changes {
		require.Equal(t, hash.Sum([]byte(*c.New)), hash.Sum([]byte(s.content(c.Path))), c.Path)
	}
	left, err := os.ReadDir(filepath.Join(s.root, ".avcs", "tmp"))
	require.NoError(t, err)
	require.Empty(t, left)
}
