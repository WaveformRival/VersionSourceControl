//go:build windows

package app_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"avcs/internal/agent/app"
	"avcs/internal/agent/config"
	"avcs/internal/agent/rpc"
	"avcs/internal/clock"
	"avcs/pkg/agentclient"
	"avcs/pkg/rpcproto"
)

// agent is a running agent of a test.
type agent struct {
	cfg   *config.Config
	stop  context.CancelFunc
	done  chan error
	ready rpcproto.Endpoint
}

func testConfig(t *testing.T, home string) *config.Config {
	t.Helper()
	pipe := `\\.\pipe\avcs-test-` + uuid.NewString()
	cfg, err := config.Load(config.Env{Getenv: func(k string) string {
		return map[string]string{rpcproto.EnvAgentHome: home, rpcproto.EnvPipeName: pipe, rpcproto.EnvCredsStorage: "memory"}[k]
	}})
	require.NoError(t, err)
	return cfg
}

func start(t *testing.T, cfg *config.Config, extra func(*rpc.Server)) *agent {
	t.Helper()
	a := &agent{cfg: cfg, done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	a.stop = cancel
	ready := make(chan rpcproto.Endpoint, 1)
	go func() {
		a.done <- app.Run(ctx, app.Options{Config: cfg, Clock: clock.Real{}, Version: "9.9.9", Extra: extra,
			Ready: func(ep rpcproto.Endpoint) { ready <- ep }})
	}()
	select {
	case a.ready = <-ready:
	case err := <-a.done:
		t.Fatalf("the agent ended before it was ready: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("the agent did not start")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-a.done:
			require.NoError(t, err)
		case <-time.After(15 * time.Second):
			t.Error("the agent did not stop")
		}
	})
	return a
}

func (a *agent) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-a.done:
		a.done <- err // for the cleanup
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("the agent did not stop")
		return nil
	}
}

func (a *agent) client(t *testing.T, kind rpcproto.Client) *agentclient.Client {
	t.Helper()
	c, err := agentclient.Dial(t.Context(), a.cfg.PipeName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() }) // the agent may have closed it
	var res rpcproto.HelloResult
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: kind, ClientVersion: "1"}, &res, nil))
	return c
}

func TestStartWritesEndpointAndFiles(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	a := start(t, cfg, nil)

	ep, err := app.ReadEndpoint(cfg.EndpointPath())
	require.NoError(t, err)
	require.Equal(t, a.ready, ep)
	require.Equal(t, cfg.PipeName, ep.Pipe)
	require.Equal(t, os.Getpid(), ep.PID)
	require.Equal(t, "9.9.9", ep.Version)
	require.Equal(t, 1, ep.Protocol)
	require.WithinDuration(t, time.Now(), ep.StartedAt, time.Minute)

	require.FileExists(t, cfg.DBPath())
	require.DirExists(t, cfg.RevisionsPath())
	require.FileExists(t, cfg.LogPath())

	var hello rpcproto.HelloResult
	c, err := agentclient.Dial(t.Context(), cfg.PipeName)
	require.NoError(t, err)
	defer func() { _ = c.Close() }() // the test is over
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: rpcproto.ClientDesktop}, &hello, nil))
	require.Equal(t, "9.9.9", hello.AgentVersion)
}

// 04 §1: the mutex lets one agent run; the second ends at once.
func TestSecondInstanceIsRefused(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	start(t, cfg, nil)

	done := make(chan error, 1)
	go func() { done <- app.Run(t.Context(), app.Options{Config: cfg, Version: "9.9.9"}) }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, app.ErrAlreadyRunning)
	case <-time.After(5 * time.Second):
		t.Fatal("the second instance did not end")
	}
}

func TestShutdownMethodStopsTheAgentAndCleansUp(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	a := start(t, cfg, nil)
	c := a.client(t, rpcproto.ClientDev)
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentShutdown, nil, nil, nil))
	require.NoError(t, a.wait(t))
	require.NoFileExists(t, cfg.EndpointPath(), "the endpoint file goes with the agent")

	// the mutex and the pipe are free: the agent can start again
	b := start(t, cfg, nil)
	require.NotZero(t, b.ready.PID)
}

func TestContextEndStopsTheAgent(t *testing.T) { // SIGTERM in the tests (04 §1)
	cfg := testConfig(t, t.TempDir())
	a := start(t, cfg, nil)
	a.stop()
	require.NoError(t, a.wait(t))
	require.NoFileExists(t, cfg.EndpointPath())
}

func TestShutdownCancelsRunningOperations(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	started := make(chan struct{})
	canceled := make(chan struct{})
	a := start(t, cfg, func(s *rpc.Server) {
		s.Handle(rpcproto.MethodSyncRun, func(c *rpc.Call) (any, error) {
			close(started)
			<-c.Context.Done()
			close(canceled)
			return nil, c.Context.Err()
		})
	})
	caller := a.client(t, rpcproto.ClientDesktop)
	callErr := make(chan error, 1)
	go func() { callErr <- caller.Call(context.Background(), rpcproto.MethodSyncRun, nil, nil, nil) }()
	<-started

	require.NoError(t, a.client(t, rpcproto.ClientDev).Call(t.Context(), rpcproto.MethodAgentShutdown, nil, nil, nil))
	require.NoError(t, a.wait(t))
	<-canceled
	require.Error(t, <-callErr)
}

func TestSettingsSurviveARestart(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	a := start(t, cfg, nil)
	n := 3
	require.NoError(t, a.client(t, rpcproto.ClientDesktop).Call(t.Context(), rpcproto.MethodAgentSettingsSet, rpcproto.SettingsPatch{TransferParallel: &n}, nil, nil))
	a.stop()
	require.NoError(t, a.wait(t))

	b := start(t, cfg, nil)
	var s rpcproto.Settings
	require.NoError(t, b.client(t, rpcproto.ClientDesktop).Call(t.Context(), rpcproto.MethodAgentSettingsGet, nil, &s, nil))
	require.Equal(t, 3, s.TransferParallel)
}

func TestFailedStartLeavesNothingBehind(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	listenErr := errors.New("pipe is taken")
	err := app.Run(t.Context(), app.Options{
		Config: cfg, Version: "1",
		Platform: app.Platform{
			Acquire: app.DefaultPlatform().Acquire,
			Listen:  func(string, string) (net.Listener, error) { return nil, listenErr },
		},
	})
	require.ErrorIs(t, err, listenErr)
	require.NoFileExists(t, cfg.EndpointPath())
	// the mutex was released: a normal start works
	start(t, cfg, nil)
}

// 04 §11.1: only the current user may open the pipe: the DACL has one entry, for its SID.
func TestPipeIsClosedToOtherUsers(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	start(t, cfg, nil)

	// Reading the descriptor opens the pipe like a client; while the server makes its next
	// instance the pipe is busy for a moment, so the read is retried as the clients do.
	var sd *windows.SECURITY_DESCRIPTOR
	require.Eventually(t, func() bool {
		var err error
		sd, err = windows.GetNamedSecurityInfo(cfg.PipeName, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	control, _, err := sd.Control()
	require.NoError(t, err)
	require.NotZero(t, control&windows.SE_DACL_PROTECTED, "the DACL does not inherit anything")

	dacl, _, err := sd.DACL()
	require.NoError(t, err)
	require.NotNil(t, dacl)
	require.EqualValues(t, 1, dacl.AceCount, "one entry only")
	var ace *windows.ACCESS_ALLOWED_ACE
	require.NoError(t, windows.GetAce(dacl, 0, &ace))
	require.EqualValues(t, windows.ACCESS_ALLOWED_ACE_TYPE, ace.Header.AceType)
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // G103: the SID follows the header of the ACE
	require.Equal(t, cfg.SID, sid.String())
}

func TestCleanRevisions(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(rel string, age time.Duration) string {
		p := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
		require.NoError(t, os.Chtimes(p, now.Add(-age), now.Add(-age)))
		return p
	}
	oldA := write("blob1/Villa.umap", 8*24*time.Hour)
	oldB := write("blob2/sub/Chair.uasset", 30*24*time.Hour)
	fresh := write("blob3/Door.uasset", 24*time.Hour)
	mixed := write("blob4/new.txt", time.Hour)
	oldMixed := write("blob4/old.txt", 9*24*time.Hour)

	n, err := app.CleanRevisions(dir, now.Add(-app.RevisionsMaxAge))
	require.NoError(t, err)
	require.Equal(t, 3, n)
	require.NoFileExists(t, oldA)
	require.NoFileExists(t, oldB)
	require.NoFileExists(t, oldMixed)
	require.FileExists(t, fresh)
	require.FileExists(t, mixed)
	require.NoDirExists(t, filepath.Join(dir, "blob1"), "an empty directory goes")
	require.NoDirExists(t, filepath.Join(dir, "blob2", "sub"))
	require.DirExists(t, filepath.Join(dir, "blob4"))
	require.DirExists(t, dir, "the root stays")

	n, err = app.CleanRevisions(filepath.Join(dir, "no-such-dir"), now)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestStartCleansOldRevisions(t *testing.T) {
	home := t.TempDir()
	rev := filepath.Join(home, "revisions", "blob1")
	require.NoError(t, os.MkdirAll(rev, 0o700))
	old := filepath.Join(rev, "old.bin")
	require.NoError(t, os.WriteFile(old, []byte("x"), 0o600))
	past := time.Now().Add(-10 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(old, past, past))

	start(t, testConfig(t, home), nil)
	require.NoFileExists(t, old)
}

func TestEndpointFileIsWrittenWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), rpcproto.EndpointFileName)
	ep := rpcproto.Endpoint{Pipe: `\\.\pipe\x`, PID: 7, Version: "1", Protocol: 1, StartedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	require.NoError(t, app.WriteEndpoint(path, ep))
	require.NoError(t, app.WriteEndpoint(path, ep), "it replaces the old file")
	got, err := app.ReadEndpoint(path)
	require.NoError(t, err)
	require.Equal(t, ep, got)
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary file stays")
	_, err = app.ReadEndpoint(filepath.Join(t.TempDir(), "missing.json"))
	require.ErrorIs(t, err, os.ErrNotExist)
}
