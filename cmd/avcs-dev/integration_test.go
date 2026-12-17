//go:build windows && integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/app"
	"avcs/internal/agent/config"
	"avcs/internal/agent/creds"
	"avcs/internal/genproject"
	"avcs/internal/testutil"
	"avcs/pkg/rpcproto"
)

// dev runs a command and decodes its JSON answer into out.
func dev(t *testing.T, out any, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code := run(ctx, args, env{in: strings.NewReader(""), out: &stdout, errOut: &stderr, getenv: func(k string) string {
		if k == envPassword {
			return testutil.TestPassword
		}
		return ""
	}})
	require.Zero(t, code, "%v: %s %s", args, stderr.String(), stdout.String())
	if out != nil {
		require.NoError(t, json.Unmarshal(stdout.Bytes(), out), stdout.String())
	}
}

// startAgent runs an agent in this process on the pipe that AVCS_PIPE_NAME names.
func startAgent(t *testing.T) {
	t.Helper()
	t.Setenv(rpcproto.EnvPipeName, `\\.\pipe\avcs-dev-`+uuid.NewString())
	t.Setenv(rpcproto.EnvAgentHome, t.TempDir())
	t.Setenv(rpcproto.EnvCredsStorage, "memory")
	t.Setenv(rpcproto.EnvNoAutostart, "1")
	cfg, err := config.Load(config.Env{})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- app.Run(ctx, app.Options{Config: cfg, Version: "1.0.0", Creds: creds.NewMemory(),
			Ready: func(rpcproto.Endpoint) { close(ready) }})
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("the agent did not start: %v", err)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// T3.15: the commands of avcs-dev against a real server and a real agent; every
// bench prints JSON with its metrics.
func TestCallAndBench(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	url := "https://" + srv.Addr
	startAgent(t)

	dev(t, nil, "call", rpcproto.MethodAuthTrustCert, asJSON(t, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: srv.Pin}))
	dev(t, nil, "call", rpcproto.MethodAuthLogin, asJSON(t, rpcproto.AuthLoginParams{ServerURL: url, Login: "admin", Password: testutil.TestPassword}))

	// adopt of a generated project, then the first commit
	project := filepath.Join(t.TempDir(), "project")
	small := genproject.Small()
	spec := genproject.Spec{Groups: []genproject.Group{small.Groups[0]}, Ini: small.Ini}
	spec.Groups[0].Count = 50
	testutil.GenProject(t, project, spec, 42)
	var ws rpcproto.WorkspaceCreateResult
	dev(t, &ws, "call", rpcproto.MethodWorkspaceCreate, asJSON(t, rpcproto.WorkspaceCreateParams{
		ServerURL: url, Repo: "villa", Branch: "main", RootPath: project, Name: "author", Mode: rpcproto.ModeAdopt, OpID: uuid.NewString(),
	}))

	bench := func(args ...string) report {
		var r report
		dev(t, &r, append([]string{"bench"}, args...)...)
		require.Equal(t, args[0], r.Bench)
		return r
	}
	first := bench("commit", "--ws", ws.ID)
	require.EqualValues(t, 55, first.Metrics["files"]) // and the .avcsignore that adopt made
	require.Positive(t, first.Metrics["uploaded_bytes"])

	clone := bench("clone", "--server", url, "--repo", "villa", "--dir", filepath.Join(t.TempDir(), "copy"))
	require.EqualValues(t, 55, clone.Metrics["files"])

	mutated := bench("commit", "--ws", ws.ID, "--mutate", "10", "--percent", "10")
	require.EqualValues(t, 10, mutated.Metrics["files"])

	var list struct {
		Workspaces []rpcproto.WorkspaceInfo `json:"workspaces"`
	}
	dev(t, &list, "call", rpcproto.MethodWorkspaceList)
	require.Len(t, list.Workspaces, 2)
	var copyID string
	for _, w := range list.Workspaces {
		if w.ID != ws.ID {
			copyID = w.ID
		}
	}
	require.EqualValues(t, 10, bench("sync", "--ws", copyID).Metrics["downloaded"])

	status := bench("status", "--ws", ws.ID, "--runs", "3")
	for _, m := range []string{"rescan_seconds", "status_paths_p95_ms", "status_interesting_p95_ms", "agent_working_set_mb"} {
		require.Contains(t, status.Metrics, m)
	}
	require.Contains(t, bench("lock", "--ws", ws.ID, "--runs", "3").Metrics, "acquire_p95_ms")
}

// T3.15: soak runs agents of its own against one repository without INTERNAL errors.
func TestSoak(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	exe := filepath.Join(t.TempDir(), "avcs-agent.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-ldflags", "-X avcs/pkg/brand.Version=1.0.0", "-o", exe, "avcs/cmd/avcs-agent") //nolint:gosec // G204: fixed arguments
	build.Env = os.Environ()
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))

	var rep soakReport
	dir := filepath.Join(t.TempDir(), "soak")
	dev(t, &rep, "soak", "--server", "https://"+srv.Addr, "--repo", "villa", "--logins", "admin", "--pin", srv.Pin,
		"--agent", exe, "--dir", dir, "--clients", "2", "--duration", "8s", "--files", "45")
	require.Equal(t, 2, rep.Clients)
	require.Zero(t, rep.Errors["INTERNAL"], rep.Errors)
	require.Zero(t, rep.Errors["TRANSPORT"], rep.Errors)
	require.Positive(t, rep.Operations["sync"]+rep.Operations["edit"]+rep.Operations["add"])
	t.Logf("operations %v, errors %v", rep.Operations, rep.Errors)
	// The repository stops growing at the limit, give or take the clients that
	// added at the same moment.
	require.Greater(t, rep.Operations["add"], 10, "the run is too short to reach the limit")
	left, err := genproject.Assets(filepath.Join(dir, "client00", "ws"), 0)
	require.NoError(t, err)
	require.LessOrEqual(t, len(left), 50)
}
