package agentclient

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/rpcproto"
)

// fakeSystem is a pretend Windows for Ensure.
type fakeSystem struct {
	vars     map[string]string
	files    map[string]string
	live     atomic.Value // the pipe name that can be dialed, as a string
	started  atomic.Int32
	startErr error
	instDir  string
	instErr  error
	dials    atomic.Int32
	// liveAfterDials makes the pipe appear at this dial, if the agent was started by then.
	liveAfterDials int32
}

func newFakeSystem() *fakeSystem {
	s := &fakeSystem{vars: map[string]string{}, files: map[string]string{}, instDir: `C:\Program Files\AVCS`}
	s.live.Store("")
	return s
}

func (s *fakeSystem) env() env {
	return env{
		getenv: func(k string) string { return s.vars[k] },
		readFile: func(p string) ([]byte, error) {
			if v, ok := s.files[p]; ok {
				return []byte(v), nil
			}
			return nil, os.ErrNotExist
		},
		dial: func(_ context.Context, pipe string) (net.Conn, error) {
			n := s.dials.Add(1)
			if s.liveAfterDials > 0 && s.started.Load() > 0 && n >= s.liveAfterDials {
				s.live.Store(rpcproto.PipeName("S-1-5-21-1"))
			}
			if pipe != "" && pipe == s.live.Load().(string) {
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			}
			return nil, errors.New("pipe not found")
		},
		installDir:   func() (string, error) { return s.instDir, s.instErr },
		start:        func(exe string) error { s.started.Add(1); s.vars["started_exe"] = exe; return s.startErr },
		defaultPipe:  func() (string, error) { return rpcproto.PipeName("S-1-5-21-1"), nil },
		localAppData: func() string { return `C:\Users\u\AppData\Local` },
		pollInterval: time.Millisecond,
		timeout:      2 * time.Second,
	}
}

func TestEnsureReturnsTheRunningAgent(t *testing.T) {
	s := newFakeSystem()
	s.live.Store(rpcproto.PipeName("S-1-5-21-1"))
	pipe, err := ensure(context.Background(), s.env())
	require.NoError(t, err)
	require.Equal(t, rpcproto.PipeName("S-1-5-21-1"), pipe)
	require.Zero(t, s.started.Load(), "a running agent is not started again")
}

func TestEnsurePipeNamePriority(t *testing.T) {
	endpoint := `{"pipe":"\\\\.\\pipe\\from-file","pid":1,"version":"1","protocol":1,"started_at":"2026-12-15T10:00:00Z"}`

	t.Run("environment wins", func(t *testing.T) {
		s := newFakeSystem()
		s.vars[rpcproto.EnvPipeName] = "env-pipe"
		s.vars[rpcproto.EnvAgentHome] = `D:\home`
		s.files[filepath.Join(`D:\home`, rpcproto.EndpointFileName)] = endpoint
		s.live.Store("env-pipe")
		pipe, err := ensure(context.Background(), s.env())
		require.NoError(t, err)
		require.Equal(t, "env-pipe", pipe)
	})
	t.Run("endpoint file of AVCS_AGENT_HOME", func(t *testing.T) {
		s := newFakeSystem()
		s.vars[rpcproto.EnvAgentHome] = `D:\home`
		s.files[filepath.Join(`D:\home`, rpcproto.EndpointFileName)] = endpoint
		s.live.Store(`\\.\pipe\from-file`)
		pipe, err := ensure(context.Background(), s.env())
		require.NoError(t, err)
		require.Equal(t, `\\.\pipe\from-file`, pipe)
	})
	t.Run("endpoint file in LOCALAPPDATA", func(t *testing.T) {
		s := newFakeSystem()
		s.files[filepath.Join(`C:\Users\u\AppData\Local`, "AVCS", rpcproto.EndpointFileName)] = endpoint
		s.live.Store(`\\.\pipe\from-file`)
		pipe, err := ensure(context.Background(), s.env())
		require.NoError(t, err)
		require.Equal(t, `\\.\pipe\from-file`, pipe)
	})
	t.Run("broken endpoint file falls back to the SID name", func(t *testing.T) {
		s := newFakeSystem()
		s.files[filepath.Join(`C:\Users\u\AppData\Local`, "AVCS", rpcproto.EndpointFileName)] = `{not json`
		s.live.Store(rpcproto.PipeName("S-1-5-21-1"))
		pipe, err := ensure(context.Background(), s.env())
		require.NoError(t, err)
		require.Equal(t, rpcproto.PipeName("S-1-5-21-1"), pipe)
	})
}

func TestEnsureStartsTheAgentAndWaitsForThePipe(t *testing.T) {
	s := newFakeSystem()
	// The pipe appears only after the agent is started and has been polled a few times.
	s.liveAfterDials = 4
	pipe, err := ensure(context.Background(), s.env())
	require.NoError(t, err)
	require.Equal(t, rpcproto.PipeName("S-1-5-21-1"), pipe)
	require.EqualValues(t, 1, s.started.Load())
	require.Equal(t, filepath.Join(`C:\Program Files\AVCS`, "avcs-agent.exe"), s.vars["started_exe"])
}

func TestEnsureHonorsNoAutostart(t *testing.T) {
	s := newFakeSystem()
	s.vars[rpcproto.EnvNoAutostart] = "1"
	_, err := ensure(context.Background(), s.env())
	require.ErrorIs(t, err, ErrAgentNotRunning)
	require.Zero(t, s.started.Load())

	// Any other value does not switch it off.
	s.vars[rpcproto.EnvNoAutostart] = "0"
	s.instErr = ErrNotInstalled
	_, err = ensure(context.Background(), s.env())
	require.ErrorIs(t, err, ErrNotInstalled)
}

func TestEnsureReportsAMissingInstallation(t *testing.T) {
	s := newFakeSystem()
	s.instErr = ErrNotInstalled
	_, err := ensure(context.Background(), s.env())
	require.ErrorIs(t, err, ErrNotInstalled)
	require.Zero(t, s.started.Load())
}

func TestEnsureReportsAFailedStart(t *testing.T) {
	s := newFakeSystem()
	s.startErr = errors.New("access denied")
	_, err := ensure(context.Background(), s.env())
	require.ErrorContains(t, err, "access denied")
	require.ErrorContains(t, err, "avcs-agent.exe")
}

func TestEnsureTimesOut(t *testing.T) {
	s := newFakeSystem()
	e := s.env()
	e.timeout = 30 * time.Millisecond
	_, err := ensure(context.Background(), e)
	require.ErrorIs(t, err, ErrStartTimeout)
	require.EqualValues(t, 1, s.started.Load())
}

func TestEnsureStopsWhenTheContextEnds(t *testing.T) {
	s := newFakeSystem()
	ctx, cancel := context.WithCancel(context.Background())
	e := s.env()
	e.start = func(string) error { cancel(); return nil }
	_, err := ensure(ctx, e)
	require.ErrorIs(t, err, context.Canceled)
}
