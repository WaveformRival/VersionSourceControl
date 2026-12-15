package agentclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"github.com/stretchr/testify/require"

	"avcs/pkg/rpcproto"
)

// startPipeAgent listens on a unique pipe and serves every connection with
// handler, in the way the agent does: one goroutine per connection.
func startPipeAgent(t *testing.T, handler func(a *agentSide)) string {
	t.Helper()
	var b [8]byte
	_, err := rand.Read(b[:])
	require.NoError(t, err)
	name := `\\.\pipe\avcs-test-` + hex.EncodeToString(b[:])

	l, err := winio.ListenPipe(name, &winio.PipeConfig{InputBufferSize: 65536, OutputBufferSize: 65536})
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				handler(newAgentSide(t, conn))
			}()
		}
	}()
	return name
}

// serveBasics answers agent.hello and echoes server.call bodies.
func serveBasics(a *agentSide) {
	for {
		req, err := a.rpc.Recv()
		if err != nil {
			return
		}
		switch req.Method {
		case rpcproto.MethodAgentHello:
			a.reply(req.ID, rpcproto.HelloResult{AgentVersion: "test", Protocol: rpcproto.Protocol, PID: 1})
		case rpcproto.MethodServerCall:
			var p rpcproto.ServerCallParams
			if err := req.DecodeParams(&p); err != nil {
				return
			}
			a.send(rpcproto.NewProgressMessage(req.ID, rpcproto.Progress{Stage: rpcproto.StageApply}), nil)
			a.reply(req.ID, rpcproto.ServerCallResult{Status: 200, Body: p.Body})
		case rpcproto.MethodEventsSubscribe:
			a.reply(req.ID, nil)
			a.send(rpcproto.NewEventMessage(rpcproto.EventConnection,
				rpcproto.ConnectionChanged{ServerURL: "https://vcs:7443", State: rpcproto.ConnOnline}))
			// The stream goes on until the client closes it.
			_, _ = a.rpc.Recv()
			return
		}
	}
}

func TestDialCallAndLargeFramesOverARealPipe(t *testing.T) {
	name := startPipeAgent(t, serveBasics)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := Dial(ctx, name)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	var hello rpcproto.HelloResult
	require.NoError(t, client.Call(ctx, rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: rpcproto.ClientDev, ClientVersion: "1"}, &hello, nil))
	require.Equal(t, "test", hello.AgentVersion)

	// A body of 20 MiB goes there and back through the 64 KiB buffers of the pipe.
	body := `"` + strings.Repeat("x", 20<<20) + `"`
	var res rpcproto.ServerCallResult
	progress := 0
	require.NoError(t, client.Call(ctx, rpcproto.MethodServerCall,
		rpcproto.ServerCallParams{ServerURL: "https://vcs:7443", Method: "POST", Path: "/api/v1/x", Body: []byte(body)},
		&res, func(rpcproto.Progress) { progress++ }))
	require.Equal(t, 1, progress)
	require.Len(t, res.Body, len(body))
}

func TestSeveralConnectionsRunInParallel(t *testing.T) {
	name := startPipeAgent(t, serveBasics)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			client, err := Dial(ctx, name)
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = client.Close() }()
			errs <- client.Call(ctx, rpcproto.MethodAgentHello, nil, nil, nil)
		}()
	}
	for i := 0; i < 8; i++ {
		require.NoError(t, <-errs)
	}
}

func TestSubscribeOverARealPipe(t *testing.T) {
	name := startPipeAgent(t, serveBasics)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := Dial(ctx, name)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	events, err := client.Subscribe(ctx, []string{"w1"})
	require.NoError(t, err)
	ev := <-events
	require.Equal(t, rpcproto.EventConnection, ev.Name)
	var c rpcproto.ConnectionChanged
	require.NoError(t, ev.Decode(&c))
	require.Equal(t, rpcproto.ConnOnline, c.State)

	cancel()
	require.Eventually(t, func() bool {
		select {
		case _, ok := <-events:
			return !ok
		default:
			return false
		}
	}, 5*time.Second, time.Millisecond)
}

func TestCancelOverARealPipeClosesTheConnection(t *testing.T) {
	received := make(chan struct{}, 1)
	name := startPipeAgent(t, func(a *agentSide) {
		if _, err := a.rpc.Recv(); err == nil {
			received <- struct{}{}
		}
		_, _ = a.rpc.Recv() // blocks until the client disconnects
	})
	client, err := Dial(context.Background(), name)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- client.Call(ctx, rpcproto.MethodSyncRun, nil, nil, nil) }()
	<-received
	cancel()
	require.ErrorIs(t, <-errc, context.Canceled)
	require.ErrorIs(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil), ErrClosed)
}

func TestDialOfAMissingPipeFailsFast(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := Dial(ctx, `\\.\pipe\avcs-test-does-not-exist`)
	require.Error(t, err)
	require.Less(t, time.Since(start), 3*time.Second)
}

func TestDefaultPipeNameUsesTheSID(t *testing.T) {
	name, err := DefaultPipeName()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(name, `\\.\pipe\avcs-agent-S-1-5-`), name)
	sid := strings.TrimPrefix(name, rpcproto.PipePrefix)
	require.Regexp(t, `^S-1-\d+(-\d+)+$`, sid)
}

func TestEnsureWithTheRealSystem(t *testing.T) {
	name := startPipeAgent(t, serveBasics)
	home := t.TempDir()

	t.Run("running agent by AVCS_PIPE_NAME", func(t *testing.T) {
		t.Setenv(rpcproto.EnvPipeName, name)
		t.Setenv(rpcproto.EnvAgentHome, home)
		got, err := Ensure(context.Background())
		require.NoError(t, err)
		require.Equal(t, name, got)

		client, err := Dial(context.Background(), got)
		require.NoError(t, err)
		require.NoError(t, client.Call(context.Background(), rpcproto.MethodAgentHello, nil, nil, nil))
		require.NoError(t, client.Close())
	})

	t.Run("no agent and no autostart", func(t *testing.T) {
		t.Setenv(rpcproto.EnvPipeName, `\\.\pipe\avcs-test-nobody-listens`)
		t.Setenv(rpcproto.EnvNoAutostart, "1")
		_, err := Ensure(context.Background())
		require.ErrorIs(t, err, ErrAgentNotRunning)
	})
}

// TestStartDetachedReportsAMissingExecutable makes sure that a wrong
// InstallDir is an error and nothing is started.
func TestStartDetachedReportsAMissingExecutable(t *testing.T) {
	require.Error(t, startDetached(t.TempDir()+`\avcs-agent.exe`))
}
