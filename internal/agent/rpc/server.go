// Package rpc is the pipe server of the agent: the connections, the
// dispatcher of the methods and the event streams (docs/plan/04-agent.md §11).
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"

	"avcs/internal/agent/ops"
	"avcs/pkg/rpcproto"
)

// Protocol is the version of the pipe protocol (04 §12, agent.hello).
const Protocol = 1

// SettingsStore is the part of the store that the settings methods use.
type SettingsStore interface {
	Settings(ctx context.Context) (rpcproto.Settings, error)
	Patch(ctx context.Context, p rpcproto.SettingsPatch) (rpcproto.Settings, error)
}

// Options are the dependencies of the Server.
type Options struct {
	Logger  *slog.Logger
	Version string
	PID     int
	Ops     *ops.Registry
	Hub     *Hub
	// Settings serves agent.settings.*.
	Settings SettingsStore
	// ApplySettings puts stored settings into effect (autostart, speed limit); may be nil.
	ApplySettings func(rpcproto.Settings) error
	// Shutdown asks the process to stop; it is called after the answer to agent.shutdown is sent.
	Shutdown func()
}

// Handler runs a method. A returned *rpcproto.Error, *apierr.Error or any
// other error is turned into the error answer (other errors are INTERNAL).
type Handler func(c *Call) (any, error)

// Call is a request that is being served.
type Call struct {
	// Context ends when the operation is canceled (long methods), when the
	// connection closes or when the agent stops.
	Context context.Context
	// Method is the name of the method.
	Method string
	// Client is the kind of the client of the connection ("" before agent.hello).
	Client rpcproto.Client
	// Op is the registered operation of a long method; nil for the others.
	Op *ops.Op

	params json.RawMessage
	conn   *conn
	after  []func()
	stream *Subscription
}

// Params decodes the params into v. A bad JSON gives INVALID_PARAMS.
func (c *Call) Params(v any) error {
	raw := c.params
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return rpcproto.NewError(rpcproto.CodeInvalidParams, "Неверные параметры метода "+c.Method)
	}
	return nil
}

// SetClient records the kind of the client of the connection (agent.hello).
func (c *Call) SetClient(k rpcproto.Client) { c.conn.setClient(k) }

// After runs fn once the answer has been sent.
func (c *Call) After(fn func()) { c.after = append(c.after, fn) }

// Stream turns the connection into the event stream of sub after the answer.
func (c *Call) Stream(sub *Subscription) { c.stream = sub }

// Server serves the connections of a listener.
type Server struct {
	o        Options
	log      *slog.Logger
	handlers map[string]Handler

	mu    sync.Mutex
	conns map[*conn]struct{}
	wg    sync.WaitGroup
}

// New creates the Server with the methods of the skeleton (T3.1): agent.hello,
// agent.shutdown, agent.settings.get and .set, ops.cancel, ops.list and events.subscribe.
func New(o Options) *Server {
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Server{o: o, log: log.With("component", "rpc"), handlers: map[string]Handler{}, conns: map[*conn]struct{}{}}
	s.registerBuiltin()
	return s
}

// Handle registers a method; the later tasks add theirs here.
func (s *Server) Handle(method string, h Handler) { s.handlers[method] = h }

// Serve accepts connections until ctx ends or the listener fails. On the end
// it closes the listener and every connection and waits for the goroutines.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-sctx.Done()
		_ = ln.Close() // unblocks Accept; the stop is already under way
		s.closeConns()
	}()
	for {
		nc, err := ln.Accept()
		if err != nil {
			if sctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				s.wg.Wait()
				return nil
			}
			cancel()
			s.wg.Wait()
			return fmt.Errorf("accept on the pipe: %w", err)
		}
		c := &conn{s: s, nc: nc, rpc: rpcproto.NewConn(nc)}
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			c.serve(sctx)
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
		}()
	}
}

func (s *Server) closeConns() {
	s.mu.Lock()
	all := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		all = append(all, c)
	}
	s.mu.Unlock()
	for _, c := range all {
		_ = c.nc.Close() // unblocks the reader of the connection
	}
}

type conn struct {
	s   *Server
	nc  net.Conn
	rpc *rpcproto.Conn

	wmu sync.Mutex // one writer at a time: progress comes from the goroutine of an operation

	mu     sync.Mutex
	client rpcproto.Client
}

func (c *conn) setClient(k rpcproto.Client) {
	c.mu.Lock()
	c.client = k
	c.mu.Unlock()
}

func (c *conn) kind() rpcproto.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.client
}

func (c *conn) send(m *rpcproto.Message) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.rpc.Send(m)
}

func (c *conn) serve(ctx context.Context) {
	defer func() { _ = c.nc.Close() }() // the connection ends here; nothing more to do on a close error
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for {
		m, err := c.rpc.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				c.s.log.Debug("connection closed", "error", err)
			}
			return
		}
		if m.Kind() != rpcproto.KindRequest {
			_ = c.send(rpcproto.NewErrorMessage(m.ID, rpcproto.NewError(rpcproto.CodeInvalidParams, "Ожидался запрос"))) // the connection is closed next
			return
		}
		call, reply := c.dispatch(cctx, m)
		if err := c.send(reply); err != nil {
			return
		}
		for _, fn := range call.after {
			fn()
		}
		if call.stream != nil {
			c.stream(cctx, call.stream)
			return
		}
	}
}

// dispatch runs the method and returns the final answer.
func (c *conn) dispatch(ctx context.Context, m *rpcproto.Message) (*Call, *rpcproto.Message) {
	call := &Call{Context: ctx, Method: m.Method, Client: c.kind(), params: m.Params, conn: c}
	if !rpcproto.AllowedFor(m.Method, call.Client) {
		return call, rpcproto.NewErrorMessage(m.ID, rpcproto.NewError(rpcproto.CodeNotAllowedForClient,
			"Метод "+m.Method+" недоступен этому клиенту"))
	}
	h := c.s.handlers[m.Method]
	if h == nil {
		return call, rpcproto.NewErrorMessage(m.ID, rpcproto.NewError(rpcproto.CodeUnknownMethod, "Неизвестный метод "+m.Method))
	}

	if rpcproto.IsLong(m.Method) && c.s.o.Ops != nil {
		var wsParam struct {
			WorkspaceID string `json:"workspace_id"`
			OpID        string `json:"op_id"`
		}
		_ = json.Unmarshal(m.Params, &wsParam) // best effort: the handler reports bad params
		op, ok := c.s.o.Ops.StartWithID(ctx, wsParam.OpID, m.Method, wsParam.WorkspaceID, func(p rpcproto.Progress) {
			_ = c.send(rpcproto.NewProgressMessage(m.ID, p)) // a lost progress frame is harmless: the final answer follows
		})
		if !ok {
			return call, rpcproto.NewErrorMessage(m.ID,
				rpcproto.NewError(rpcproto.CodeInvalidParams, "Операция с таким op_id уже идёт"))
		}
		call.Op = op
		call.Context = op.Context()
	}

	result, err := c.run(h, call)
	if call.Op != nil {
		call.Op.Finish(err)
	}
	if err != nil {
		return call, rpcproto.NewErrorMessage(m.ID, ops.ToError(err))
	}
	reply, merr := rpcproto.NewResult(m.ID, result)
	if merr != nil {
		c.s.log.Error("encode the result", "method", m.Method, "error", merr)
		return call, rpcproto.NewErrorMessage(m.ID, rpcproto.NewError(rpcproto.CodeInternal, "Внутренняя ошибка агента"))
	}
	return call, reply
}

// run calls the handler; a panic of a handler is an INTERNAL error, not the end of the agent.
func (c *conn) run(h Handler, call *Call) (result any, err error) {
	defer func() {
		if v := recover(); v != nil {
			c.s.log.Error("handler panic", "method", call.Method, "panic", fmt.Sprint(v))
			result, err = nil, rpcproto.NewError(rpcproto.CodeInternal, "Внутренняя ошибка агента")
		}
	}()
	result, err = h(call)
	if err != nil {
		c.logFailure(call.Method, err)
	}
	return result, err
}

func (c *conn) logFailure(method string, err error) {
	pe := ops.ToError(err)
	if pe.Code == rpcproto.CodeInternal {
		c.s.log.Error("method failed", "method", method, "error", err)
		return
	}
	c.s.log.Debug("method failed", "method", method, "code", pe.Code)
}

// stream sends the events of sub until the client closes the connection, the
// agent stops or the client lags too much.
func (c *conn) stream(ctx context.Context, sub *Subscription) {
	defer sub.Close()
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			if _, err := c.rpc.Recv(); err != nil {
				return // the client closed the connection (it may not send requests any more)
			}
		}
	}()
	for {
		select {
		case m := <-sub.C():
			if err := c.send(m); err != nil {
				return
			}
			if sub.Overflowed() {
				c.s.log.Warn("subscriber is too slow: disconnected")
				return
			}
		case <-gone:
			return
		case <-ctx.Done():
			return
		}
	}
}
