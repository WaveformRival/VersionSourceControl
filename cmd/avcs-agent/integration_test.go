//go:build windows && integration

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/app"
	"avcs/pkg/rpcproto"
)

// agentExe builds the real avcs-agent.exe once per test.
func agentExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "avcs-agent.exe")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, ".").CombinedOutput() //nolint:gosec // G204: fixed arguments
	require.NoError(t, err, string(out))
	return exe
}

func newEnv(t *testing.T) (env []string, home string) {
	t.Helper()
	home = t.TempDir()
	return append(os.Environ(),
		rpcproto.EnvAgentHome+"="+home,
		rpcproto.EnvPipeName+`=\\.\pipe\avcs-it-`+uuid.NewString(),
		rpcproto.EnvCredsStorage+"=memory",
		rpcproto.EnvNoAutostart+"=1",
	), home
}

func runExe(t *testing.T, exe string, env []string, timeout time.Duration, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...) //nolint:gosec // G204: the binary built by the test
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("%v did not end in %s: %s", args, timeout, out)
	}
	if err != nil {
		var ee *exec.ExitError
		require.ErrorAs(t, err, &ee)
		return ee.ExitCode(), string(out)
	}
	return 0, string(out)
}

func TestAgentProcess(t *testing.T) {
	exe := agentExe(t)
	env, home := newEnv(t)

	first := exec.CommandContext(context.Background(), exe) //nolint:gosec // G204: the binary built by the test
	first.Env = env
	require.NoError(t, first.Start())
	exited := make(chan error, 1)
	go func() { exited <- first.Wait() }()
	t.Cleanup(func() {
		_ = first.Process.Kill() // the process of this test, if it is still there
	})

	endpoint := filepath.Join(home, rpcproto.EndpointFileName)
	require.Eventually(t, func() bool { _, err := os.Stat(endpoint); return err == nil }, 15*time.Second, 50*time.Millisecond)
	ep, err := app.ReadEndpoint(endpoint)
	require.NoError(t, err)
	require.Equal(t, first.Process.Pid, ep.PID)

	// 04 §1 and T3.1: the second instance ends at once with code 0
	code, out := runExe(t, exe, env, 10*time.Second)
	require.Zero(t, code, out)
	select {
	case err := <-exited:
		t.Fatalf("the first agent ended with the second one: %v", err)
	default:
	}

	// --shutdown stops the agent and waits until it is gone
	code, out = runExe(t, exe, env, 30*time.Second, "--shutdown")
	require.Zero(t, code, out)
	require.Contains(t, out, "Агент остановлен")
	select {
	case err := <-exited:
		require.NoError(t, err, "the agent ends with code 0")
	case <-time.After(5 * time.Second):
		t.Fatal("the process is still there after --shutdown")
	}
	require.NoFileExists(t, endpoint)

	// nothing runs now: --shutdown is not an error (the installer calls it always)
	code, out = runExe(t, exe, env, 10*time.Second, "--shutdown")
	require.Zero(t, code, out)
	require.Contains(t, out, "не запущен")
}
