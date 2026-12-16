// Package servers keeps the connections of the agent to the servers it knows:
// the clients, the logins, the event streams and the pipe methods auth.*,
// server.call and repos.* (docs/plan/04-agent.md §8, §9.1, §12).
package servers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"avcs/internal/agent/creds"
	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/store"
	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

// saveEvery limits how often last_event_id is written (04 §9.1).
const saveEvery = time.Second

// Publisher delivers events to the subscribers of the pipe.
type Publisher interface {
	Publish(workspaceID, event string, data any)
}

// Tuning shortens the pauses in tests; the zero value is what the specification says.
type Tuning struct {
	RetryPauses            []time.Duration
	MinBackoff, MaxBackoff time.Duration
}

// Options are the dependencies of the Manager.
type Options struct {
	Store      *store.Store
	Creds      creds.Store
	Events     Publisher
	Logger     *slog.Logger
	Version    string
	DeviceName string
	Tuning     Tuning
}

// Manager owns the connections to the servers.
type Manager struct {
	o Options

	mu      sync.Mutex
	entries map[string]*entry
	ctx     context.Context // of the watchers; nil before Start and after Stop
	cancel  context.CancelFunc
}

type entry struct {
	client    *serverclient.Client
	stopWatch context.CancelFunc
	watchDone chan struct{}
}

// New returns a Manager; Start connects it.
func New(o Options) *Manager {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Manager{o: o, entries: map[string]*entry{}}
}

// Start opens the event streams of the servers the user is logged in to.
func (m *Manager) Start(ctx context.Context) error {
	list, err := m.o.Store.Servers(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.mu.Unlock()
	for _, s := range list {
		if m.token(s.URL) == "" {
			continue
		}
		if err := m.startWatch(ctx, s.URL); err != nil {
			m.o.Logger.Warn("watch the server", "server", s.URL, "error", err)
		}
	}
	return nil
}

// Stop ends the event streams and waits for them.
func (m *Manager) Stop() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
	}
	m.ctx = nil
	urls := make([]string, 0, len(m.entries))
	for u := range m.entries {
		urls = append(urls, u)
	}
	m.mu.Unlock()
	for _, u := range urls {
		m.drop(u)
	}
}

func (m *Manager) token(url string) string {
	c, err := m.o.Creds.Get(url)
	if err != nil {
		if !errors.Is(err, creds.ErrNotFound) {
			m.o.Logger.Warn("read the credential", "server", url, "error", err)
		}
		return ""
	}
	return c.Token
}

// Client returns the client of the server with the normalized URL.
func (m *Manager) Client(ctx context.Context, url string) (*serverclient.Client, error) {
	e, err := m.entry(ctx, url)
	if err != nil {
		return nil, err
	}
	return e.client, nil
}

func (m *Manager) entry(ctx context.Context, url string) (*entry, error) {
	pin := ""
	srv, err := m.o.Store.Server(ctx, url)
	switch {
	case err == nil:
		pin = srv.CertPin
	case !errors.Is(err, store.ErrServerNotFound):
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[url]; e != nil {
		return e, nil
	}
	e := &entry{client: serverclient.New(serverclient.Config{
		URL: url, Pin: pin, Version: m.o.Version, Logger: m.o.Logger, RetryPauses: m.o.Tuning.RetryPauses,
		Token: func() string { return m.token(url) },
		OnState: func(s rpcproto.Connection) {
			m.publish(rpcproto.EventConnection, rpcproto.ConnectionChanged{ServerURL: url, State: s})
		},
	})}
	m.entries[url] = e
	return e, nil
}

// drop forgets the client of a server and ends its event stream.
func (m *Manager) drop(url string) {
	m.mu.Lock()
	e := m.entries[url]
	delete(m.entries, url)
	m.mu.Unlock()
	if e == nil {
		return
	}
	if e.stopWatch != nil {
		e.stopWatch()
		<-e.watchDone
	}
	e.client.Close()
}

func (m *Manager) publish(event string, data any) {
	if m.o.Events != nil {
		m.o.Events.Publish("", event, data)
	}
}

// startWatch opens the event stream of the server unless it is open already.
func (m *Manager) startWatch(ctx context.Context, url string) error {
	srv, err := m.o.Store.Server(ctx, url)
	if err != nil {
		return err
	}
	e, err := m.entry(ctx, url)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil || e.stopWatch != nil || m.entries[url] != e {
		return nil
	}
	wctx, cancel := context.WithCancel(m.ctx)
	e.stopWatch, e.watchDone = cancel, make(chan struct{})
	go m.watch(wctx, url, e.client, srv.LastEventID, e.watchDone)
	return nil
}

// watch follows the events of one server until ctx ends or the token is refused.
func (m *Manager) watch(ctx context.Context, url string, c *serverclient.Client, since int64, done chan struct{}) {
	defer close(done)
	var last atomic.Int64
	last.Store(since)
	saved := since
	save := func() {
		id := last.Load()
		if id == saved {
			return
		}
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := m.o.Store.SetLastEventID(sctx, url, id); err != nil {
			m.o.Logger.Warn("save the last event id", "server", url, "error", err)
			return
		}
		saved = id
	}
	stopSaver, saverDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(saverDone)
		t := time.NewTicker(saveEvery)
		defer t.Stop()
		for {
			select {
			case <-stopSaver:
				save()
				return
			case <-t.C:
				save()
			}
		}
	}()
	defer func() { close(stopSaver); <-saverDone }()

	var helloID int64
	err := c.Watch(ctx, serverclient.WatchConfig{
		Since:       last.Load,
		MinBackoff:  m.o.Tuning.MinBackoff,
		MaxBackoff:  m.o.Tuning.MaxBackoff,
		OnConnected: func(id int64) { helloID = id },
		OnEvent: func(ev api.Event) {
			m.publish(rpcproto.EventServerEvent, rpcproto.ServerEvent{ServerURL: url, Event: ev})
			last.Store(ev.ID)
		},
		// The events that were asked for are gone: go on from the head of the
		// log. The workspaces reload their state here from T3.3 on.
		OnResync: func() { last.Store(helloID) },
	})
	if err != nil {
		m.o.Logger.Info("events stopped", "server", url, "reason", err)
	}
}

// State is the state of the connection to a server, as auth.servers reports it.
func (m *Manager) State(url string) rpcproto.Connection {
	hasToken := m.token(url) != ""
	m.mu.Lock()
	e := m.entries[url]
	m.mu.Unlock()
	if e != nil {
		s := e.client.State()
		if s == rpcproto.ConnCertChanged || s == rpcproto.ConnCertUntrusted {
			return s
		}
		if hasToken {
			return s
		}
	}
	if hasToken {
		return rpcproto.ConnOffline
	}
	return rpcproto.ConnAuthRequired
}

// errf is an agent error with a formatted text.
func errf(code, format string, args ...any) *rpcproto.Error {
	return rpcproto.NewError(code, fmt.Sprintf(format, args...))
}
