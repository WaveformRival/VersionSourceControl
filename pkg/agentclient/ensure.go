package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"time"

	"avcs/pkg/rpcproto"
)

var (
	// ErrAgentNotRunning is returned by Ensure when the agent is not running and starting it is switched off (AVCS_NO_AUTOSTART=1).
	ErrAgentNotRunning = errors.New("agentclient: the agent is not running")
	// ErrNotInstalled is returned by Ensure when HKCU\Software\AVCS\InstallDir is missing.
	ErrNotInstalled = errors.New("agentclient: AVCS is not installed on this computer")
	// ErrStartTimeout is returned by Ensure when the agent was started but its pipe did not appear in time.
	ErrStartTimeout = errors.New("agentclient: the agent did not start in time")
	// ErrUnsupported is returned on systems other than Windows.
	ErrUnsupported = errors.New("agentclient: named pipes of the agent need Windows")
)

const (
	// startTimeout is how long Ensure waits for the pipe of a started agent (05 §29).
	startTimeout = 10 * time.Second
	// pollInterval is the pause between the checks of the pipe.
	pollInterval = 200 * time.Millisecond
	// probeTimeout bounds one connection attempt of a check.
	probeTimeout = 2 * time.Second
)

// env is everything Ensure takes from the system. Tests replace it.
type env struct {
	getenv       func(string) string
	readFile     func(string) ([]byte, error)
	dial         func(ctx context.Context, pipe string) (net.Conn, error)
	installDir   func() (string, error)
	start        func(exe string) error
	defaultPipe  func() (string, error) // pipe name from the SID of the user
	localAppData func() string
	pollInterval time.Duration
	timeout      time.Duration
}

// Ensure makes sure that the agent of the current user is running and returns
// the name of its pipe, ready for Dial. If the pipe cannot be opened it
// starts <InstallDir>\avcs-agent.exe (InstallDir is in HKCU\Software\AVCS)
// without a window, detached from the caller, and waits up to 10 seconds for
// the pipe. With AVCS_NO_AUTOSTART=1 it never starts anything.
func Ensure(ctx context.Context) (string, error) {
	return ensure(ctx, systemEnv())
}

func ensure(ctx context.Context, e env) (string, error) {
	if e.pollInterval == 0 {
		e.pollInterval = pollInterval
	}
	if e.timeout == 0 {
		e.timeout = startTimeout
	}

	if pipe, ok := e.reachable(ctx); ok {
		return pipe, nil
	}
	if e.getenv(rpcproto.EnvNoAutostart) == "1" {
		return "", ErrAgentNotRunning
	}
	dir, err := e.installDir()
	if err != nil {
		return "", err
	}
	exe := filepath.Join(dir, rpcproto.AgentExeName)
	if err := e.start(exe); err != nil {
		return "", fmt.Errorf("start %s: %w", exe, err)
	}

	deadline := time.NewTimer(e.timeout)
	defer deadline.Stop()
	tick := time.NewTicker(e.pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", ErrStartTimeout
		case <-tick.C:
			if pipe, ok := e.reachable(ctx); ok {
				return pipe, nil
			}
		}
	}
}

// pipeName resolves the name of the pipe: AVCS_PIPE_NAME, else the pipe from
// agent-endpoint.json, else the name made from the SID.
func (e env) pipeName() (string, error) {
	if name := e.getenv(rpcproto.EnvPipeName); name != "" {
		return name, nil
	}
	if raw, err := e.readFile(filepath.Join(e.home(), rpcproto.EndpointFileName)); err == nil {
		var ep rpcproto.Endpoint
		if json.Unmarshal(raw, &ep) == nil && ep.Pipe != "" {
			return ep.Pipe, nil
		}
	}
	return e.defaultPipe()
}

// home is the data folder of the agent: AVCS_AGENT_HOME or %LOCALAPPDATA%\AVCS.
func (e env) home() string {
	if h := e.getenv(rpcproto.EnvAgentHome); h != "" {
		return h
	}
	return filepath.Join(e.localAppData(), "AVCS")
}

// reachable reports whether the pipe can be opened, and returns its name.
func (e env) reachable(ctx context.Context) (string, bool) {
	pipe, err := e.pipeName()
	if err != nil {
		return "", false
	}
	probe, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	conn, err := e.dial(probe, pipe)
	if err != nil {
		return "", false
	}
	_ = conn.Close() // only a probe: the connection carried nothing
	return pipe, true
}
