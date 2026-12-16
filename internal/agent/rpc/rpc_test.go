package rpc_test

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/ops"
	"avcs/internal/agent/rpc"
	"avcs/internal/agent/store"
	"avcs/internal/clock"
	"avcs/pkg/agentclient"
	"avcs/pkg/rpcproto"
)

// memListener is a listener whose connections are in-memory pipes.
type memListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newMemListener() *memListener {
	return &memListener{ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *memListener) Addr() net.Addr { return memAddr{} }

func (l *memListener) dial(ctx context.Context) (net.Conn, error) {
	c1, c2 := net.Pipe()
	select {
	case l.ch <- c2:
		return c1, nil
	case <-l.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type memAddr struct{}

func (memAddr) Network() string { return "mem" }
func (memAddr) String() string  { return "mem" }

type env struct {
	srv      *rpc.Server
	ln       *memListener
	ops      *ops.Registry
	hub      *rpc.Hub
	shutdown chan struct{}
	stop     context.CancelFunc
	done     chan error
}

func start(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "agent.db"), clock.Real{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() }) // after the server stopped
	hub := rpc.NewHub()
	reg := ops.New(clock.Real{}, hub)
	e := &env{ln: newMemListener(), ops: reg, hub: hub, shutdown: make(chan struct{}, 1), done: make(chan error, 1)}
	e.srv = rpc.New(rpc.Options{
		Version: "1.2.3", PID: 4242, Ops: reg, Hub: hub, Settings: st,
		Shutdown: func() { e.shutdown <- struct{}{} },
	})
	ctx, cancel := context.WithCancel(t.Context())
	e.stop = cancel
	go func() { e.done <- e.srv.Serve(ctx, e.ln) }()
	t.Cleanup(func() { cancel(); require.NoError(t, <-e.done) })
	return e
}

func (e *env) client(t *testing.T, kind rpcproto.Client) *agentclient.Client {
	t.Helper()
	conn, err := e.ln.dial(t.Context())
	require.NoError(t, err)
	c := agentclient.NewClient(conn, e.ln.dial)
	t.Cleanup(func() { _ = c.Close() }) // the server may have closed it already
	if kind != "" {
		var res rpcproto.HelloResult
		require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: kind, ClientVersion: "1.0.0"}, &res, nil))
	}
	return c
}

func TestHello(t *testing.T) {
	e := start(t)
	c := e.client(t, "")
	var res rpcproto.HelloResult
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: rpcproto.ClientDesktop, ClientVersion: "1.0.0"}, &res, nil))
	require.Equal(t, rpcproto.HelloResult{AgentVersion: "1.2.3", Protocol: 1, PID: 4242}, res)

	err := c.Call(t.Context(), rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: "browser"}, nil, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams), err)
}

// 04 §11.5: three methods are only for the desktop app and avcs-dev.
func TestClientPermissions(t *testing.T) {
	for _, tc := range []struct {
		kind    rpcproto.Client
		allowed bool
	}{{"", false}, {rpcproto.ClientUEPlugin, false}, {rpcproto.ClientDesktop, true}, {rpcproto.ClientDev, true}} {
		t.Run("client "+string(tc.kind), func(t *testing.T) {
			e := start(t)
			c := e.client(t, tc.kind)
			for _, m := range []string{rpcproto.MethodServerCall, rpcproto.MethodAgentSettingsSet} {
				err := c.Call(t.Context(), m, map[string]any{}, nil, nil)
				if tc.allowed {
					require.False(t, rpcproto.IsCode(err, rpcproto.CodeNotAllowedForClient), "%s: %v", m, err)
				} else {
					require.True(t, rpcproto.IsCode(err, rpcproto.CodeNotAllowedForClient), "%s: %v", m, err)
				}
			}
			err := c.Call(t.Context(), rpcproto.MethodAgentShutdown, nil, nil, nil)
			if tc.allowed {
				require.NoError(t, err)
				select {
				case <-e.shutdown:
				case <-time.After(5 * time.Second):
					t.Fatal("shutdown was not requested")
				}
			} else {
				require.True(t, rpcproto.IsCode(err, rpcproto.CodeNotAllowedForClient), err)
				require.Empty(t, e.shutdown)
			}
			// everybody reads the settings and the operations
			require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentSettingsGet, nil, nil, nil))
			require.NoError(t, c.Call(t.Context(), rpcproto.MethodOpsList, nil, nil, nil))
		})
	}
}

func TestServerCallIsNotImplementedYet(t *testing.T) {
	e := start(t)
	c := e.client(t, rpcproto.ClientDesktop)
	err := c.Call(t.Context(), rpcproto.MethodServerCall, map[string]any{}, nil, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeUnknownMethod), err)
}

func TestUnknownMethodAndBadParams(t *testing.T) {
	e := start(t)
	c := e.client(t, rpcproto.ClientDev)
	require.True(t, rpcproto.IsCode(c.Call(t.Context(), "no.such", nil, nil, nil), rpcproto.CodeUnknownMethod))
	require.True(t, rpcproto.IsCode(c.Call(t.Context(), rpcproto.MethodOpsCancel, map[string]any{}, nil, nil), rpcproto.CodeInvalidParams), "no op_id")
	require.True(t, rpcproto.IsCode(c.Call(t.Context(), rpcproto.MethodOpsCancel, []int{1}, nil, nil), rpcproto.CodeInvalidParams), "not an object")
	// the connection is still good after errors
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodOpsList, nil, nil, nil))
}

func TestSettings(t *testing.T) {
	e := start(t)
	c := e.client(t, rpcproto.ClientDesktop)
	var s rpcproto.Settings
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentSettingsGet, nil, &s, nil))
	require.Equal(t, rpcproto.DefaultSettings(), s)

	n := 16
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentSettingsSet, rpcproto.SettingsPatch{TransferParallel: &n}, &s, nil))
	require.Equal(t, 16, s.TransferParallel)
	var again rpcproto.Settings
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentSettingsGet, nil, &again, nil))
	require.Equal(t, s, again)

	bad := 64
	err := c.Call(t.Context(), rpcproto.MethodAgentSettingsSet, rpcproto.SettingsPatch{TransferParallel: &bad}, nil, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams), err)
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentSettingsGet, nil, &again, nil))
	require.Equal(t, 16, again.TransferParallel, "a rejected value changes nothing")
}

// longOp registers a test operation under the name of a long method: it
// reports once and then waits until it is canceled.
func longOp(e *env, started chan<- string) {
	e.srv.Handle(rpcproto.MethodSyncRun, func(c *rpc.Call) (any, error) {
		c.Op.Report(rpcproto.Progress{Stage: "download", Message: "Загрузка", FilesTotal: 10})
		started <- c.Op.ID
		<-c.Context.Done()
		return nil, c.Context.Err()
	})
}

func TestOpsCancelStopsALongOperation(t *testing.T) {
	e := start(t)
	started := make(chan string, 1)
	longOp(e, started)
	caller := e.client(t, rpcproto.ClientDesktop)
	other := e.client(t, rpcproto.ClientDesktop)

	type outcome struct {
		err      error
		progress []rpcproto.Progress
	}
	res := make(chan outcome, 1)
	go func() {
		var o outcome
		o.err = caller.Call(t.Context(), rpcproto.MethodSyncRun, map[string]any{"workspace_id": "ws1"}, nil, func(p rpcproto.Progress) { o.progress = append(o.progress, p) })
		res <- o
	}()
	opID := <-started

	// ops.list from another connection shows it with its progress
	var list rpcproto.OpsResult
	require.NoError(t, other.Call(t.Context(), rpcproto.MethodOpsList, nil, &list, nil))
	require.Len(t, list.Ops, 1)
	require.Equal(t, opID, list.Ops[0].OpID)
	require.Equal(t, "sync.run", list.Ops[0].Kind)
	require.Equal(t, "ws1", list.Ops[0].WorkspaceID)
	require.Equal(t, "download", list.Ops[0].Progress.Stage)

	require.NoError(t, other.Call(t.Context(), rpcproto.MethodOpsCancel, rpcproto.OpCancelParams{OpID: opID}, nil, nil))
	select {
	case o := <-res:
		require.True(t, rpcproto.IsCode(o.err, rpcproto.CodeCanceled), o.err)
		require.Len(t, o.progress, 1, "the caller got the progress frame before the answer")
		require.Equal(t, opID, o.progress[0].OpID)
	case <-time.After(5 * time.Second):
		t.Fatal("the operation was not stopped")
	}

	require.NoError(t, other.Call(t.Context(), rpcproto.MethodOpsList, nil, &list, nil))
	require.Empty(t, list.Ops)
	// an operation that is gone: not an error
	require.NoError(t, other.Call(t.Context(), rpcproto.MethodOpsCancel, rpcproto.OpCancelParams{OpID: opID}, nil, nil))
}

func TestEventsOfAnOperation(t *testing.T) {
	e := start(t)
	started := make(chan string, 2)
	longOp(e, started)
	watcher := e.client(t, rpcproto.ClientDesktop)
	mine, err := watcher.Subscribe(t.Context(), []string{"ws1"})
	require.NoError(t, err)
	others, err := watcher.Subscribe(t.Context(), []string{"ws-other"})
	require.NoError(t, err)
	all, err := watcher.Subscribe(t.Context(), nil)
	require.NoError(t, err)

	caller := e.client(t, rpcproto.ClientDesktop)
	done := make(chan error, 1)
	go func() {
		done <- caller.Call(t.Context(), rpcproto.MethodSyncRun, map[string]any{"workspace_id": "ws1"}, nil, nil)
	}()
	opID := <-started

	next := func(ch <-chan agentclient.Event) agentclient.Event {
		t.Helper()
		select {
		case ev, ok := <-ch:
			require.True(t, ok)
			return ev
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
			return agentclient.Event{}
		}
	}
	ev := next(mine)
	require.Equal(t, rpcproto.EventOpProgress, ev.Name)
	var p rpcproto.Progress
	require.NoError(t, ev.Decode(&p))
	require.Equal(t, opID, p.OpID)
	require.Equal(t, 10, p.FilesTotal)

	require.True(t, e.ops.Cancel(opID))
	require.Error(t, <-done)
	ev = next(mine)
	require.Equal(t, rpcproto.EventOpFinished, ev.Name)
	var f rpcproto.OpFinished
	require.NoError(t, ev.Decode(&f))
	require.Equal(t, opID, f.OpID)
	require.Equal(t, "sync.run", f.Kind)
	require.Equal(t, "ws1", f.WorkspaceID)
	require.False(t, f.OK)
	require.Equal(t, rpcproto.CodeCanceled, f.Error.Code)
	require.Equal(t, "Операция отменена", f.Error.Message)

	require.Equal(t, rpcproto.EventOpProgress, next(all).Name)
	require.Equal(t, rpcproto.EventOpFinished, next(all).Name)
	select {
	case ev := <-others:
		t.Fatalf("the subscriber of another workspace got %s", ev.Name)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestShutdownAnswersBeforeItStops(t *testing.T) {
	e := start(t)
	c := e.client(t, rpcproto.ClientDesktop)
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentShutdown, nil, nil, nil), "the answer is sent first")
	<-e.shutdown
}

func TestServerStopClosesConnections(t *testing.T) {
	e := start(t)
	c := e.client(t, rpcproto.ClientDesktop)
	events, err := c.Subscribe(t.Context(), nil)
	require.NoError(t, err)
	e.stop()
	require.NoError(t, <-e.done)
	select {
	case _, ok := <-events:
		require.False(t, ok, "the stream ends")
	case <-time.After(5 * time.Second):
		t.Fatal("the event stream was not closed")
	}
	require.Error(t, c.Call(t.Context(), rpcproto.MethodOpsList, nil, nil, nil))
	e.done <- nil // the cleanup waits for it
}

func TestPanicOfAHandlerIsAnInternalError(t *testing.T) {
	e := start(t)
	e.srv.Handle(rpcproto.MethodWorkspaceList, func(*rpc.Call) (any, error) { panic("boom") })
	e.srv.Handle(rpcproto.MethodWorkspaceInfo, func(*rpc.Call) (any, error) { return nil, errors.New("disk exploded: C:\\secret") })
	c := e.client(t, rpcproto.ClientDesktop)
	err := c.Call(t.Context(), rpcproto.MethodWorkspaceList, nil, nil, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInternal), err)
	err = c.Call(t.Context(), rpcproto.MethodWorkspaceInfo, nil, nil, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInternal), err)
	require.NotContains(t, err.Error(), "secret", "the details of an internal error do not go to the client")
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodOpsList, nil, nil, nil), "the agent and the connection live")
}

func TestHubDropsASubscriberThatDoesNotRead(t *testing.T) {
	h := rpc.NewHub()
	slow := h.Subscribe(nil)
	for i := 0; i < rpc.SubscriberBuffer+10; i++ {
		h.Publish("", rpcproto.EventNotification, rpcproto.Notification{Kind: "commit"})
	}
	require.True(t, slow.Overflowed())
	fresh := h.Subscribe(nil)
	h.Publish("", rpcproto.EventNotification, rpcproto.Notification{})
	require.Len(t, fresh.C(), 1)
	require.False(t, fresh.Overflowed())
	slow.Close()
	h.Publish("", rpcproto.EventNotification, rpcproto.Notification{})
	require.Len(t, fresh.C(), 2)
}
