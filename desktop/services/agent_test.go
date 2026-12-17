package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/agentclient"
	"avcs/pkg/rpcproto"
)

// fakeAgent answers over in-memory pipes. Every subscription gets one event
// and is then closed by the test through drop.
type fakeAgent struct {
	t *testing.T

	mu      sync.Mutex
	hellos  []rpcproto.HelloParams
	dialErr error
	drop    chan struct{} // one value closes one subscription
}

func newFake(t *testing.T) *fakeAgent { return &fakeAgent{t: t, drop: make(chan struct{})} }

func (f *fakeAgent) dial(context.Context, string) (*agentclient.Client, error) {
	f.mu.Lock()
	err := f.dialErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	open := func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go f.serve(server)
		return client, nil
	}
	conn, err := open(context.Background())
	if err != nil {
		return nil, err
	}
	return agentclient.NewClient(conn, open), nil
}

func (f *fakeAgent) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }() // a test connection
	rc := rpcproto.NewConn(conn)
	for {
		req, err := rc.Recv()
		if err != nil {
			return
		}
		var msg *rpcproto.Message
		switch req.Method {
		case rpcproto.MethodAgentHello:
			var p rpcproto.HelloParams
			if err := req.DecodeParams(&p); err == nil {
				f.mu.Lock()
				f.hellos = append(f.hellos, p)
				f.mu.Unlock()
			}
			msg, err = rpcproto.NewResult(req.ID, rpcproto.HelloResult{AgentVersion: "9.9.9", Protocol: rpcproto.Protocol})
		case rpcproto.MethodEventsSubscribe:
			msg, err = rpcproto.NewResult(req.ID, rpcproto.Empty{})
			if err == nil && rc.Send(msg) == nil {
				msg, err = rpcproto.NewEventMessage(rpcproto.EventConnection, rpcproto.ConnectionChanged{State: rpcproto.ConnOnline})
				if err == nil && rc.Send(msg) == nil {
					<-f.drop
				}
			}
			return
		case rpcproto.MethodSyncRun:
			msg = rpcproto.NewErrorMessage(req.ID, rpcproto.NewError(rpcproto.CodeWorkspaceBusy, "занято").
				WithDetails(map[string]any{"op_id": "op-1"}))
		default:
			msg, err = rpcproto.NewResult(req.ID, map[string]json.RawMessage{"got": req.Params})
		}
		if err != nil || rc.Send(msg) != nil {
			return
		}
	}
}

type emitted struct {
	name string
	data any
}

func newService(t *testing.T, f *fakeAgent, ensure func(context.Context) (string, error)) (*AgentService, chan emitted) {
	t.Helper()
	if ensure == nil {
		ensure = func(context.Context) (string, error) { return "pipe", nil }
	}
	events := make(chan emitted, 16)
	s := NewAgentService(AgentDeps{
		Ensure: ensure, Dial: f.dial,
		Emit:           func(name string, data any) { events <- emitted{name, data} },
		Log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		ReconnectDelay: time.Millisecond,
	})
	return s, events
}

func TestCall(t *testing.T) {
	f := newFake(t)
	s, _ := newService(t, f, nil)

	res, err := s.Call(t.Context(), rpcproto.MethodWorkspaceInfo, `{"workspace_id":"w1"}`)
	require.NoError(t, err)
	require.JSONEq(t, `{"got":{"workspace_id":"w1"}}`, res)
	require.Equal(t, rpcproto.ClientDesktop, f.hellos[0].Client)

	res, err = s.Call(t.Context(), rpcproto.MethodWorkspaceList, "")
	require.NoError(t, err)
	require.JSONEq(t, `{"got":{}}`, res)

	_, err = s.Call(t.Context(), rpcproto.MethodSyncRun, `{}`)
	require.Error(t, err)
	require.JSONEq(t, `{"code":"WORKSPACE_BUSY","message":"занято","details":{"op_id":"op-1"}}`, err.Error())

	_, err = s.Call(t.Context(), rpcproto.MethodSyncRun, `{`)
	require.ErrorContains(t, err, rpcproto.CodeInvalidParams)
}

func TestConnectFails(t *testing.T) {
	f := newFake(t)
	s, _ := newService(t, f, func(context.Context) (string, error) { return "", agentclient.ErrStartTimeout })
	require.Error(t, s.Connect(t.Context()))
	_, err := s.Call(t.Context(), rpcproto.MethodWorkspaceList, "")
	require.ErrorContains(t, err, rpcproto.CodeInternal)
}

// An agent that stopped is started again by the next call.
func TestCallStartsTheAgentAgain(t *testing.T) {
	f := newFake(t)
	starts := 0
	s, _ := newService(t, f, func(context.Context) (string, error) {
		starts++
		f.mu.Lock()
		f.dialErr = nil
		f.mu.Unlock()
		return "pipe", nil
	})
	require.NoError(t, s.Connect(t.Context()))
	f.mu.Lock()
	f.dialErr = errors.New("no pipe")
	f.mu.Unlock()
	_, err := s.Call(t.Context(), rpcproto.MethodWorkspaceList, "")
	require.NoError(t, err)
	require.Equal(t, 2, starts)
}

func TestBridge(t *testing.T) {
	f := newFake(t)
	s, events := newService(t, f, nil)
	s.start(t.Context())
	defer func() {
		close(f.drop)
		require.NoError(t, s.ServiceShutdown())
	}()
	require.NoError(t, s.Connect(t.Context()))

	next := func() emitted {
		select {
		case e := <-events:
			return e
		case <-time.After(10 * time.Second):
			t.Fatal("no event")
			return emitted{}
		}
	}
	first := next()
	require.Equal(t, EventAgent, first.name)
	require.Equal(t, rpcproto.EventConnection, first.data.(AgentEvent).Event)

	f.drop <- struct{}{} // the connection is lost
	require.Equal(t, EventReconnected, next().name)
	require.Equal(t, EventAgent, next().name)
}

func TestSystemService(t *testing.T) {
	f := newFake(t)
	agent, _ := newService(t, f, nil)
	s := NewSystemService(nil, agent, t.TempDir(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.Equal(t, "9.9.9", s.AppInfo(t.Context()).AgentVersion)
	require.ErrorIs(t, s.OpenFile("relative.txt"), errNotAbsolute)
	require.ErrorIs(t, s.OpenInExplorer("relative.txt"), errNotAbsolute)
}
