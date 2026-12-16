// Package services holds the Go services that the frontend of the desktop
// application calls (05 §1.1).
package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"avcs/pkg/agentclient"
	"avcs/pkg/brand"
	"avcs/pkg/rpcproto"
)

// Names of the events that the frontend receives (05 §1.1).
const (
	EventAgent       = "agent:event"
	EventReconnected = "agent:reconnected"
)

// reconnectDelay is the pause between the attempts to subscribe again.
const reconnectDelay = time.Second

// AgentEvent is the body of EventAgent: an event of the agent as it is.
type AgentEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

// AgentDeps is what AgentService takes from outside; tests replace it.
type AgentDeps struct {
	// Ensure starts the agent if needed and returns the name of its pipe.
	Ensure func(ctx context.Context) (string, error)
	// Dial opens a connection to the agent.
	Dial func(ctx context.Context, pipe string) (*agentclient.Client, error)
	// Emit sends an event to the frontend; data is nil for an event without data.
	Emit func(name string, data any)
	Log  *slog.Logger
	// ReconnectDelay is 1 second when zero.
	ReconnectDelay time.Duration
}

// AgentService is the bridge to the agent. Every Call uses its own connection,
// so a long operation does not hold back the others (04 §11.1).
type AgentService struct {
	deps AgentDeps

	mu    sync.Mutex
	pipe  string
	known chan struct{} // closed once the pipe of the agent is known

	stop context.CancelFunc
	done chan struct{}
}

// NewAgentService returns the service; its startup runs the event bridge.
func NewAgentService(deps AgentDeps) *AgentService {
	if deps.ReconnectDelay == 0 {
		deps.ReconnectDelay = reconnectDelay
	}
	return &AgentService{deps: deps, known: make(chan struct{})}
}

// Connect starts the agent if it is not running and checks that it answers.
// The frontend calls it when it opens and on "Повторить".
func (s *AgentService) Connect(ctx context.Context) error {
	if _, err := s.ensure(ctx); err != nil {
		s.deps.Log.Error("cannot start the agent", "error", err)
		return errors.New("не удалось запустить агент AVCS")
	}
	client, _, err := s.open(ctx)
	if err != nil {
		s.deps.Log.Error("cannot reach the agent", "error", err)
		return errors.New("не удалось запустить агент AVCS")
	}
	return client.Close()
}

// Call sends one request to the agent and returns the result as JSON.
// paramsJSON is a JSON object or empty. An error carries the JSON
// {"code","message","details"} as its text (05 §1.1); progress frames are
// ignored, the frontend gets progress from the events.
func (s *AgentService) Call(ctx context.Context, method, paramsJSON string) (string, error) {
	if paramsJSON == "" {
		paramsJSON = "{}"
	}
	if !json.Valid([]byte(paramsJSON)) {
		return "", frontendError(rpcproto.NewError(rpcproto.CodeInvalidParams, "Неверные параметры запроса"))
	}
	client, _, err := s.open(ctx)
	if err != nil {
		return "", s.lost(method, err)
	}
	defer func() { _ = client.Close() }() // the answer is already read, a close error changes nothing

	var result json.RawMessage
	if err := client.Call(ctx, method, json.RawMessage(paramsJSON), &result, nil); err != nil {
		var agentErr *rpcproto.Error
		if errors.As(err, &agentErr) {
			return "", frontendError(agentErr)
		}
		return "", s.lost(method, err)
	}
	return string(result), nil
}

// lost reports a failure of the connection itself. Only the method and the
// error are logged: parameters may hold a password.
func (s *AgentService) lost(method string, err error) error {
	s.deps.Log.Error("call of the agent failed", "method", method, "error", err)
	return frontendError(rpcproto.NewError(rpcproto.CodeInternal, "Нет связи с агентом AVCS"))
}

func frontendError(e *rpcproto.Error) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode the error %s: %w", e.Code, err)
	}
	return errors.New(string(raw))
}

// ensure asks for the agent and remembers its pipe.
func (s *AgentService) ensure(ctx context.Context) (string, error) {
	pipe, err := s.deps.Ensure(ctx)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pipe == "" {
		close(s.known)
	}
	s.pipe = pipe
	return pipe, nil
}

func (s *AgentService) currentPipe() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pipe
}

// open returns a new connection that has said agent.hello as the desktop. If
// the agent is gone it is started again.
func (s *AgentService) open(ctx context.Context) (*agentclient.Client, rpcproto.HelloResult, error) {
	var hello rpcproto.HelloResult
	var client *agentclient.Client
	err := errors.New("the agent was not started yet")
	if pipe := s.currentPipe(); pipe != "" {
		client, err = s.deps.Dial(ctx, pipe)
	}
	if err != nil {
		pipe, ensureErr := s.ensure(ctx)
		if ensureErr != nil {
			return nil, hello, ensureErr
		}
		if client, err = s.deps.Dial(ctx, pipe); err != nil {
			return nil, hello, err
		}
	}
	params := rpcproto.HelloParams{Client: rpcproto.ClientDesktop, ClientVersion: brand.Version}
	if err := client.Call(ctx, rpcproto.MethodAgentHello, params, &hello, nil); err != nil {
		_ = client.Close() // the hello failed, that error is the one to report
		return nil, hello, fmt.Errorf("agent.hello: %w", err)
	}
	return client, hello, nil
}

// callRunning calls a method of the agent that already runs; it never starts
// one. It serves the tray, which must not bring back a stopped agent.
func (s *AgentService) callRunning(ctx context.Context, method string, params, result any) error {
	pipe := s.currentPipe()
	if pipe == "" {
		return errors.New("the agent was not started yet")
	}
	client, err := s.deps.Dial(ctx, pipe)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }() // the answer is already read, a close error changes nothing
	hello := rpcproto.HelloParams{Client: rpcproto.ClientDesktop, ClientVersion: brand.Version}
	if err := client.Call(ctx, rpcproto.MethodAgentHello, hello, nil, nil); err != nil {
		return fmt.Errorf("agent.hello: %w", err)
	}
	return client.Call(ctx, method, params, result, nil)
}

// agentVersion returns the version of the running agent.
func (s *AgentService) agentVersion(ctx context.Context) (string, error) {
	client, hello, err := s.open(ctx)
	if err != nil {
		return "", err
	}
	return hello.AgentVersion, client.Close()
}

// ServiceStartup runs the event bridge until the application ends. Wails does
// not bind the methods of its lifecycle to the frontend.
func (s *AgentService) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	s.start(ctx)
	return nil
}

// ServiceShutdown ends the event bridge and waits for it.
func (s *AgentService) ServiceShutdown() error {
	if s.stop != nil {
		s.stop()
		<-s.done
	}
	return nil
}

func (s *AgentService) start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	s.stop, s.done = cancel, make(chan struct{})
	go func() {
		defer close(s.done)
		s.bridge(ctx)
	}()
}

// bridge forwards the events of the agent. It never starts the agent: a
// stopped agent stays stopped until the user does something.
func (s *AgentService) bridge(ctx context.Context) {
	select {
	case <-s.known:
	case <-ctx.Done():
		return
	}
	connected := false
	for ctx.Err() == nil {
		events, client, err := s.subscribe(ctx)
		if err != nil {
			s.deps.Log.Debug("cannot subscribe to the agent", "error", err)
		} else {
			if connected {
				s.deps.Emit(EventReconnected, nil)
			}
			connected = true
			for ev := range events {
				s.deps.Emit(EventAgent, AgentEvent{Event: ev.Name, Data: ev.Data})
			}
			_ = client.Close() // the stream is over
		}
		select {
		case <-time.After(s.deps.ReconnectDelay):
		case <-ctx.Done():
		}
	}
}

func (s *AgentService) subscribe(ctx context.Context) (<-chan agentclient.Event, *agentclient.Client, error) {
	client, err := s.deps.Dial(ctx, s.currentPipe())
	if err != nil {
		return nil, nil, err
	}
	events, err := client.Subscribe(ctx, nil)
	if err != nil {
		_ = client.Close() // the subscription error is the one to report
		return nil, nil, err
	}
	return events, client, nil
}
