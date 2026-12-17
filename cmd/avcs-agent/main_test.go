//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"avcs/internal/agent/app"
	"avcs/internal/agent/config"
	"avcs/pkg/brand"
	"avcs/pkg/rpcproto"
)

func testDeps(t *testing.T, agent func(ctx context.Context, cfg *config.Config) error) deps {
	t.Helper()
	return deps{
		env: config.Env{
			Getenv: func(k string) string {
				return map[string]string{rpcproto.EnvAgentHome: t.TempDir(), rpcproto.EnvPipeName: `\\.\pipe\avcs-main-test-` + t.Name()}[k]
			},
			SID: func() (string, error) { return "S-1-5-21-1", nil },
		},
		runAgent: agent,
		waitExit: func(int, time.Duration) (bool, error) { return true, nil },
	}
}

func TestRun(t *testing.T) {
	started := 0
	d := testDeps(t, func(context.Context, *config.Config) error { started++; return nil })
	tests := []struct {
		name        string
		args        []string
		wantCode    int
		wantOut     string
		wantStarted int
	}{
		{"version subcommand", []string{"version"}, 0, brand.AgentName + " " + brand.Version + "\n", 0},
		{"version flag", []string{"--version"}, 0, brand.AgentName + " " + brand.Version + "\n", 0},
		{"no args starts the agent", nil, 0, "", 1},
		{"unknown", []string{"bogus"}, 2, "", 0},
		{"two arguments", []string{"--version", "--shutdown"}, 2, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			started = 0
			var stdout, stderr bytes.Buffer
			if code := runWith(d, tt.args, &stdout, &stderr); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if stdout.String() != tt.wantOut {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.wantOut)
			}
			if tt.wantCode == 2 && stderr.Len() == 0 {
				t.Error("expected usage on stderr")
			}
			if started != tt.wantStarted {
				t.Errorf("agent started %d times, want %d", started, tt.wantStarted)
			}
		})
	}
}

// 04 §1: the second instance ends at once with code 0; a real failure is 1.
func TestAgentExitCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		code int
	}{
		"second instance": {app.ErrAlreadyRunning, 0},
		"clean stop":      {nil, 0},
		"failure":         {errors.New("cannot open agent.db"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			d := testDeps(t, func(context.Context, *config.Config) error { return tc.err })
			var stdout, stderr bytes.Buffer
			if code := runWith(d, nil, &stdout, &stderr); code != tc.code {
				t.Errorf("exit code = %d, want %d (%s)", code, tc.code, stderr.String())
			}
			if tc.code == 1 && !bytes.Contains(stderr.Bytes(), []byte("cannot open agent.db")) {
				t.Errorf("the error is not reported: %q", stderr.String())
			}
		})
	}
}

func TestShutdownWithoutAgent(t *testing.T) {
	d := testDeps(t, nil)
	var stdout, stderr bytes.Buffer
	if code := runWith(d, []string{"--shutdown"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d: %s", code, stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte("не запущен")) {
		t.Errorf("stdout = %q", stdout.String())
	}
}

// closed is the output of a windowsgui program that was started without one.
type closed struct{}

func (closed) Write([]byte) (int, error) { return 0, errors.New("the handle is invalid") }

// T7.1: the installer starts --shutdown without an output and takes any other
// code than 0 for an agent that did not stop.
func TestShutdownWithoutOutput(t *testing.T) {
	d := testDeps(t, nil)
	if code := runWith(d, []string{"--shutdown"}, closed{}, closed{}); code != 0 {
		t.Fatalf("exit code = %d", code)
	}
}
