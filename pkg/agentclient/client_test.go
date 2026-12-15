package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

// agentSide is the test double of the agent at the other end of a connection.
type agentSide struct {
	t    *testing.T
	conn net.Conn
	rpc  *rpcproto.Conn
}

func newAgentSide(t *testing.T, conn net.Conn) *agentSide {
	t.Helper()
	return &agentSide{t: t, conn: conn, rpc: rpcproto.NewConn(conn)}
}

// recv reads the next request of the client.
func (a *agentSide) recv() *rpcproto.Message {
	a.t.Helper()
	m, err := a.rpc.Recv()
	require.NoError(a.t, err)
	require.Equal(a.t, rpcproto.KindRequest, m.Kind())
	return m
}

func (a *agentSide) send(m *rpcproto.Message, err error) {
	a.t.Helper()
	require.NoError(a.t, err)
	require.NoError(a.t, a.rpc.Send(m))
}

func (a *agentSide) reply(id string, result any) {
	a.t.Helper()
	a.send(rpcproto.NewResult(id, result))
}

// pair returns a client and the agent side of its connection. The dialer of
// the client hands the agent side of every further connection to accepted.
func pair(t *testing.T) (*Client, *agentSide, <-chan *agentSide) {
	t.Helper()
	a, b := net.Pipe()
	accepted := make(chan *agentSide, 4)
	dial := func(ctx context.Context) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, s := net.Pipe()
		t.Cleanup(func() { _ = c.Close(); _ = s.Close() })
		accepted <- newAgentSide(t, s)
		return c, nil
	}
	client := NewClient(a, dial)
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	return client, newAgentSide(t, b), accepted
}

func TestCallDecodesTheResult(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		req := agent.recv()
		var p rpcproto.HelloParams
		require.NoError(t, req.DecodeParams(&p))
		require.Equal(t, rpcproto.MethodAgentHello, req.Method)
		require.Equal(t, rpcproto.HelloParams{Client: rpcproto.ClientDev, ClientVersion: "1.2.3"}, p)
		agent.reply(req.ID, rpcproto.HelloResult{AgentVersion: "1.0.0", Protocol: 1, PID: 42})
	}()

	var res rpcproto.HelloResult
	err := client.Call(context.Background(), rpcproto.MethodAgentHello,
		rpcproto.HelloParams{Client: rpcproto.ClientDev, ClientVersion: "1.2.3"}, &res, nil)
	require.NoError(t, err)
	require.Equal(t, rpcproto.HelloResult{AgentVersion: "1.0.0", Protocol: 1, PID: 42}, res)
}

func TestCallsOnOneConnectionRunInSequenceWithDistinctIDs(t *testing.T) {
	client, agent, _ := pair(t)
	ids := make(chan string, 3)
	go func() {
		for i := 0; i < 3; i++ {
			req := agent.recv()
			ids <- req.ID
			agent.reply(req.ID, nil)
		}
	}()
	for i := 0; i < 3; i++ {
		require.NoError(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil))
	}
	require.Len(t, map[string]bool{<-ids: true, <-ids: true, <-ids: true}, 3)
}

func TestCallDeliversProgressInOrder(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		req := agent.recv()
		for i := 1; i <= 3; i++ {
			agent.send(rpcproto.NewProgressMessage(req.ID, rpcproto.Progress{OpID: "op", Stage: rpcproto.StageUpload, FilesDone: i, FilesTotal: 3}), nil)
		}
		agent.reply(req.ID, rpcproto.SyncResult{Downloaded: 3, UpToDate: true})
	}()

	var got []int
	var res rpcproto.SyncResult
	err := client.Call(context.Background(), rpcproto.MethodSyncRun, rpcproto.SyncParams{WorkspaceID: "w", OpID: "op"}, &res,
		func(p rpcproto.Progress) { got = append(got, p.FilesDone) })
	require.NoError(t, err)
	require.Equal(t, []int{1, 2, 3}, got)
	require.Equal(t, 3, res.Downloaded)
}

func TestCallIgnoresProgressWithoutACallback(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		req := agent.recv()
		agent.send(rpcproto.NewProgressMessage(req.ID, rpcproto.Progress{Stage: rpcproto.StageScan}), nil)
		agent.reply(req.ID, nil)
	}()
	require.NoError(t, client.Call(context.Background(), rpcproto.MethodWorkspaceRefresh, nil, nil, nil))
}

func TestAgentErrorIsReturnedAndTheConnectionStaysUsable(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		req := agent.recv()
		agent.send(rpcproto.NewErrorMessage(req.ID, rpcproto.NewError(rpcproto.CodeWorkspaceBusy, "Занято").
			WithDetails(map[string]any{"op_id": "o1", "kind": "sync.run"})), nil)
		req = agent.recv()
		agent.reply(req.ID, nil)
	}()

	err := client.Call(context.Background(), rpcproto.MethodSyncRun, nil, nil, nil)
	require.Error(t, err)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceBusy))
	var re *rpcproto.Error
	require.ErrorAs(t, err, &re)
	var d rpcproto.BusyDetails
	require.NoError(t, re.DecodeDetails(&d))
	require.Equal(t, "o1", d.OpID)

	require.NoError(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil))
}

func TestResultDecodeErrorKeepsTheConnection(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		req := agent.recv()
		agent.reply(req.ID, map[string]any{"pid": "not a number"})
		req = agent.recv()
		agent.reply(req.ID, nil)
	}()
	var res rpcproto.HelloResult
	require.Error(t, client.Call(context.Background(), rpcproto.MethodAgentHello, nil, &res, nil))
	require.NoError(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil))
}

func TestParamsThatCannotBeEncodedAreNotSent(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		req := agent.recv()
		agent.reply(req.ID, nil)
	}()
	require.Error(t, client.Call(context.Background(), rpcproto.MethodOpsList, make(chan int), nil, nil))
	require.NoError(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil))
}

func TestCanceledContextBeforeTheCallLeavesTheConnectionUsable(t *testing.T) {
	client, agent, _ := pair(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, client.Call(ctx, rpcproto.MethodOpsList, nil, nil, nil), context.Canceled)

	go func() {
		req := agent.recv()
		agent.reply(req.ID, nil)
	}()
	require.NoError(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil))
}

func TestCancelDuringACallClosesTheConnection(t *testing.T) {
	client, agent, _ := pair(t)
	received := make(chan struct{})
	go func() {
		agent.recv()
		close(received) // the agent never answers
	}()

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- client.Call(ctx, rpcproto.MethodSyncRun, nil, nil, nil) }()
	<-received
	cancel()

	require.ErrorIs(t, <-errc, context.Canceled)
	require.ErrorIs(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil), ErrClosed)
}

func TestDeadlineEndsACall(t *testing.T) {
	client, agent, _ := pair(t)
	go func() { agent.recv() }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, client.Call(ctx, rpcproto.MethodSyncRun, nil, nil, nil), context.DeadlineExceeded)
}

func TestConnectionLostDuringACall(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		agent.recv()
		_ = agent.conn.Close()
	}()
	err := client.Call(context.Background(), rpcproto.MethodSyncRun, nil, nil, nil)
	require.Error(t, err)
	require.True(t, errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe), "got %v", err)
	require.ErrorIs(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil), ErrClosed)
}

func TestProtocolViolations(t *testing.T) {
	cases := map[string]func(a *agentSide, id string){
		"answer to another request": func(a *agentSide, _ string) { a.reply("999", nil) },
		"event instead of an answer": func(a *agentSide, _ string) {
			a.send(rpcproto.NewEventMessage(rpcproto.EventConnection, nil))
		},
		"request from the agent": func(a *agentSide, _ string) {
			a.send(rpcproto.NewRequest("1", rpcproto.MethodOpsList, nil))
		},
	}
	for name, respond := range cases {
		t.Run(name, func(t *testing.T) {
			client, agent, _ := pair(t)
			go func() {
				req := agent.recv()
				respond(agent, req.ID)
			}()
			require.ErrorIs(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil), ErrProtocol)
			require.ErrorIs(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil), ErrClosed)
		})
	}
}

func TestLargeFramesInBothDirections(t *testing.T) {
	client, agent, _ := pair(t)
	big := make([]byte, 5<<20)
	for i := range big {
		big[i] = byte('a' + i%26)
	}
	body := json.RawMessage(`"` + string(big) + `"`)
	go func() {
		req := agent.recv()
		var p rpcproto.ServerCallParams
		require.NoError(t, req.DecodeParams(&p))
		agent.reply(req.ID, rpcproto.ServerCallResult{Status: 200, Body: p.Body})
	}()
	var res rpcproto.ServerCallResult
	require.NoError(t, client.Call(context.Background(), rpcproto.MethodServerCall,
		rpcproto.ServerCallParams{ServerURL: "https://vcs:7443", Method: "POST", Path: "/api/v1/x", Body: body}, &res, nil))
	require.Equal(t, 200, res.Status)
	require.Len(t, res.Body, len(body))
}

func TestFrameOverTheLimitBreaksTheCall(t *testing.T) {
	client, agent, _ := pair(t)
	go func() {
		agent.recv()
		_, _ = agent.conn.Write([]byte{0xFF, 0xFF, 0xFF, 0xFF}) // announces more than 64 MiB
	}()
	err := client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil)
	require.ErrorIs(t, err, rpcproto.ErrFrameTooLarge)
	require.ErrorIs(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil), ErrClosed)
}

func TestSubscribeDeliversEvents(t *testing.T) {
	client, _, accepted := pair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		agent := <-accepted
		req := agent.recv()
		require.Equal(t, rpcproto.MethodEventsSubscribe, req.Method)
		var p rpcproto.SubscribeParams
		require.NoError(t, req.DecodeParams(&p))
		require.Equal(t, api.List[string]{"w1", "w2"}, p.WorkspaceIDs)
		agent.reply(req.ID, nil)
		agent.send(rpcproto.NewEventMessage(rpcproto.EventWorkspaceChanged,
			rpcproto.WorkspaceChanged{WorkspaceID: "w1", Reason: rpcproto.ReasonScan}))
		require.NoError(t, agent.rpc.Send(&rpcproto.Message{ID: "x"})) // an invalid message is skipped
		agent.send(rpcproto.NewEventMessage(rpcproto.EventNotification,
			rpcproto.Notification{Kind: rpcproto.NotifyCommit, Title: "t", Text: "x"}))
	}()

	events, err := client.Subscribe(ctx, []string{"w1", "w2"})
	require.NoError(t, err)

	ev := <-events
	require.Equal(t, rpcproto.EventWorkspaceChanged, ev.Name)
	var wc rpcproto.WorkspaceChanged
	require.NoError(t, ev.Decode(&wc))
	require.Equal(t, "w1", wc.WorkspaceID)
	require.Nil(t, wc.Paths)

	ev = <-events
	require.Equal(t, rpcproto.EventNotification, ev.Name)

	cancel()
	require.Eventually(t, func() bool {
		select {
		case _, ok := <-events:
			return !ok
		default:
			return false
		}
	}, 5*time.Second, time.Millisecond, "the channel must be closed after cancel")
}

func TestSubscribeChannelClosesWhenTheAgentHangsUp(t *testing.T) {
	client, _, accepted := pair(t)
	go func() {
		agent := <-accepted
		req := agent.recv()
		agent.reply(req.ID, nil)
		_ = agent.conn.Close()
	}()
	events, err := client.Subscribe(context.Background(), nil)
	require.NoError(t, err)
	_, ok := <-events
	require.False(t, ok)
}

func TestSubscribeReturnsTheErrorOfTheAgent(t *testing.T) {
	client, _, accepted := pair(t)
	go func() {
		agent := <-accepted
		req := agent.recv()
		agent.send(rpcproto.NewErrorMessage(req.ID, rpcproto.NewError(rpcproto.CodeInvalidParams, "Неверные параметры")), nil)
	}()
	_, err := client.Subscribe(context.Background(), []string{"nope"})
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams))
}

func TestSubscribeNeedsADialer(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	_, err := NewClient(a, nil).Subscribe(context.Background(), nil)
	require.ErrorIs(t, err, ErrNoDialer)
}

func TestSubscribeDoesNotDisturbTheCallConnection(t *testing.T) {
	client, agent, accepted := pair(t)
	go func() {
		sub := <-accepted
		req := sub.recv()
		sub.reply(req.ID, nil)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := client.Subscribe(ctx, nil)
	require.NoError(t, err)

	go func() {
		req := agent.recv()
		agent.reply(req.ID, nil)
	}()
	require.NoError(t, client.Call(context.Background(), rpcproto.MethodOpsList, nil, nil, nil))
}

func TestEventDecodeOfEmptyData(t *testing.T) {
	var v rpcproto.Empty
	require.NoError(t, Event{Name: "x"}.Decode(&v))
}

func TestCloseUnblocksACall(t *testing.T) {
	client, agent, _ := pair(t)
	received := make(chan struct{})
	go func() {
		agent.recv()
		close(received)
	}()
	errc := make(chan error, 1)
	go func() { errc <- client.Call(context.Background(), rpcproto.MethodSyncRun, nil, nil, nil) }()
	<-received
	require.NoError(t, client.Close())
	require.Error(t, <-errc)
}
