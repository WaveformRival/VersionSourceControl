// Package agentclient is the Go client of the agent's named pipe (see
// docs/plan/04-agent.md §11). The desktop app, avcs-dev and the integration
// tests use it. The protocol itself lives in pkg/rpcproto.
package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"

	"avcs/pkg/rpcproto"
)

var (
	// ErrClosed is returned by a client whose connection is closed or broken.
	// A canceled call breaks the connection, because the agent is still
	// writing the answer: dial again.
	ErrClosed = errors.New("agentclient: connection is closed")
	// ErrNoDialer is returned by Subscribe on a client that has no way to open a second connection.
	ErrNoDialer = errors.New("agentclient: the client cannot open another connection")
	// ErrProtocol is returned when the agent sends a message that does not fit the conversation.
	ErrProtocol = errors.New("agentclient: protocol violation")
)

// Dialer opens a new connection to the agent.
type Dialer func(ctx context.Context) (net.Conn, error)

// Event is an event received after Subscribe.
type Event struct {
	// Name is one of the rpcproto.Event* names.
	Name string
	// Data is the data of the event; decode it with Decode.
	Data json.RawMessage
}

// Decode decodes the data of the event into v.
func (e Event) Decode(v any) error {
	if len(e.Data) == 0 {
		return nil
	}
	return json.Unmarshal(e.Data, v)
}

// Client is a connection to the agent. Calls on one Client run one after
// another; use several clients for parallel calls (04 §11.1).
type Client struct {
	dial Dialer

	mu     sync.Mutex // serializes calls
	conn   net.Conn
	rpc    *rpcproto.Conn
	nextID uint64
	broken bool
}

// NewClient returns a client over an open connection. dial opens the
// connections of Subscribe and may be nil; then Subscribe fails with ErrNoDialer.
func NewClient(conn net.Conn, dial Dialer) *Client {
	return &Client{dial: dial, conn: conn, rpc: rpcproto.NewConn(conn)}
}

// Dial connects to the agent's pipe. Subscribe opens its connections the same way.
func Dial(ctx context.Context, pipeName string) (*Client, error) {
	dial := func(ctx context.Context) (net.Conn, error) { return dialPipe(ctx, pipeName) }
	conn, err := dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", pipeName, err)
	}
	return NewClient(conn, dial), nil
}

// Close closes the connection. Calling it again is harmless.
func (c *Client) Close() error {
	// Closing must work while a call is blocked, so it does not take c.mu.
	return c.conn.Close()
}

// Call sends a request and waits for its final answer. params and out may be
// nil. onProgress, when not nil, receives every progress frame of the call
// in the goroutine of the caller. An error of the agent is returned as
// *rpcproto.Error.
//
// When ctx ends during the call the connection is closed and the call
// returns the error of ctx: the answer cannot be read any more, so the client
// is not usable afterwards (ErrClosed). To stop a long operation and keep the
// connection, call ops.cancel on another connection.
func (c *Client) Call(ctx context.Context, method string, params, out any, onProgress func(rpcproto.Progress)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err // nothing was sent: the connection stays usable
	}

	c.nextID++
	id := strconv.FormatUint(c.nextID, 10)
	req, err := rpcproto.NewRequest(id, method, params)
	if err != nil {
		return err // nothing was sent
	}

	stop := context.AfterFunc(ctx, func() { _ = c.conn.Close() }) // unblocks Send and Recv
	msg, err := c.exchange(id, req, onProgress)
	if !stop() {
		// The context ended and the closing has started: the connection is
		// gone even if the answer arrived in time (then the answer is still returned).
		c.broken = true
	}
	if err != nil {
		var agentErr *rpcproto.Error
		if errors.As(err, &agentErr) {
			return err // a normal answer of the agent, the connection is fine
		}
		c.broken = true
		_ = c.conn.Close() // the stream is in an unknown state; the close error adds nothing
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", method, ctx.Err())
		}
		return err
	}
	if out == nil {
		return nil
	}
	if err := msg.DecodeResult(out); err != nil {
		return fmt.Errorf("decode result of %s: %w", method, err)
	}
	return nil
}

// exchange sends req and returns the final answer. It returns an
// *rpcproto.Error for an error of the agent.
func (c *Client) exchange(id string, req *rpcproto.Message, onProgress func(rpcproto.Progress)) (*rpcproto.Message, error) {
	if err := c.rpc.Send(req); err != nil {
		return nil, fmt.Errorf("send %s: %w", req.Method, err)
	}
	for {
		msg, err := c.rpc.Recv()
		if err != nil {
			return nil, fmt.Errorf("receive answer to %s: %w", req.Method, err)
		}
		if msg.Kind() == rpcproto.KindEvent || msg.Kind() == rpcproto.KindRequest {
			return nil, fmt.Errorf("%w: unexpected message while waiting for %s", ErrProtocol, req.Method)
		}
		if msg.ID != id {
			return nil, fmt.Errorf("%w: answer to request %q while waiting for %q", ErrProtocol, msg.ID, id)
		}
		switch msg.Kind() {
		case rpcproto.KindProgress:
			if onProgress != nil {
				onProgress(*msg.Progress)
			}
		case rpcproto.KindError:
			return nil, msg.Error
		default: // the result
			return msg, nil
		}
	}
}

// Subscribe opens a new connection, sends events.subscribe and returns the
// channel of events. An empty workspaceIDs means every workspace. The
// channel is closed when ctx ends or the connection is lost; the caller then
// subscribes again. A slow reader makes the agent wait, so read the channel.
func (c *Client) Subscribe(ctx context.Context, workspaceIDs []string) (<-chan Event, error) {
	if c.dial == nil {
		return nil, ErrNoDialer
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect for events: %w", err)
	}
	rc := rpcproto.NewConn(conn)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })

	fail := func(err error) (<-chan Event, error) {
		stop()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}

	req, err := rpcproto.NewRequest("1", rpcproto.MethodEventsSubscribe, rpcproto.SubscribeParams{WorkspaceIDs: workspaceIDs})
	if err != nil {
		return fail(err)
	}
	if err := rc.Send(req); err != nil {
		return fail(fmt.Errorf("send events.subscribe: %w", err))
	}
	for {
		msg, err := rc.Recv()
		if err != nil {
			return fail(fmt.Errorf("receive answer to events.subscribe: %w", err))
		}
		if msg.ID != "1" {
			return fail(fmt.Errorf("%w: unexpected message while waiting for events.subscribe", ErrProtocol))
		}
		if msg.Kind() == rpcproto.KindError {
			return fail(msg.Error)
		}
		if msg.Kind() == rpcproto.KindResult {
			break
		}
	}

	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		defer func() { _ = conn.Close() }() // the stream is over, a close error changes nothing
		defer stop()
		for {
			msg, err := rc.Recv()
			if err != nil {
				if errors.Is(err, rpcproto.ErrInvalidMessage) {
					continue // a bad frame does not end the stream
				}
				return
			}
			if msg.Kind() != rpcproto.KindEvent {
				continue
			}
			select {
			case ch <- Event{Name: msg.Event, Data: msg.Data}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}
