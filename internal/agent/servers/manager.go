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

	"golang.org/x/time/rate"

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

// Listener is what the working copies want to know from the servers (04 §9).
// The calls for one server are made one at a time, in the order of the server.
type Listener interface {
	// ServerConnected: the event stream is open.
	ServerConnected(ctx context.Context, url string)
	// ServerEvents: events that were received together.
	ServerEvents(ctx context.Context, url string, events []api.Event)
	// ServerResync: events were lost, everything has to be read again.
	ServerResync(ctx context.Context, url string)
	// WorkspaceIDs lists the working copies of the server.
	WorkspaceIDs(url string) []string
}

// eventQueue is how many messages of a server wait for the Listener before the
// reading of the stream stops.
const eventQueue = 1024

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
	// limit is the speed limit of the transfers, one for all servers.
	limit *rate.Limiter

	mu       sync.Mutex
	entries  map[string]*entry
	ctx      context.Context // of the watchers; nil before Start and after Stop
	cancel   context.CancelFunc
	listener Listener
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
	return &Manager{o: o, limit: serverclient.NewLimiter(), entries: map[string]*entry{}}
}

// SetBandwidth applies the setting bandwidth_limit_mbps (0 — no limit).
func (m *Manager) SetBandwidth(mbps int) { serverclient.SetBandwidth(m.limit, mbps) }

// Listen sets who is told what the servers report; call it before Start.
func (m *Manager) Listen(l Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listener = l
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
		URL: url, Pin: pin, Limiter: m.limit, Version: m.o.Version, Logger: m.o.Logger, RetryPauses: m.o.Tuning.RetryPauses,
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
	go m.watch(wctx, url, e.client, m.listener, srv.LastEventID, e.watchDone)
	return nil
}

// watch follows the events of one server until ctx ends or the token is
// refused. The stream is read in one goroutine; the listener is served in
// another, so that a long reload does not stop the pings from being answered.
func (m *Manager) watch(ctx context.Context, url string, c *serverclient.Client, l Listener, since int64, done chan struct{}) {
	defer close(done)
	var received, processed atomic.Int64 // where to reconnect from; what is saved
	received.Store(since)
	processed.Store(since)
	saved := since
	save := func() {
		id := processed.Load()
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

	queue, served := make(chan message, eventQueue), make(chan struct{})
	go func() {
		defer close(served)
		serve(ctx, url, l, queue, &processed)
	}()
	defer func() { close(queue); <-served }()

	var helloID int64
	wc := serverclient.WatchConfig{
		Since:      received.Load,
		MinBackoff: m.o.Tuning.MinBackoff,
		MaxBackoff: m.o.Tuning.MaxBackoff,
		OnConnected: func(id int64) {
			helloID = id
			// A server that knows less than was received was restored from a backup.
			if id < received.Load() {
				m.o.Logger.Warn("the server lost events, everything is read again", "server", url, "last_id", id)
				received.Store(id)
				queue <- message{resync: true, last: id}
				return
			}
			queue <- message{connected: true}
		},
		OnEvent: func(ev api.Event) {
			m.publish(rpcproto.EventServerEvent, rpcproto.ServerEvent{ServerURL: url, Event: ev})
			received.Store(ev.ID)
			queue <- message{event: &ev}
		},
		OnResync: func() {
			received.Store(helloID)
			queue <- message{resync: true, last: helloID}
		},
	}
	if l != nil {
		wc.Workspaces = func() []string { return l.WorkspaceIDs(url) }
	}
	if err := c.Watch(ctx, wc); err != nil {
		m.o.Logger.Info("events stopped", "server", url, "reason", err)
	}
}

// message is what the reader of a stream passes to serve.
type message struct {
	event             *api.Event
	connected, resync bool
	last              int64 // for resync: go on from this id
}

// serve gives the messages to the listener, the events that wait together at
// once, and records how far it came.
func serve(ctx context.Context, url string, l Listener, queue <-chan message, processed *atomic.Int64) {
	var events []api.Event
	deliver := func() {
		if len(events) == 0 {
			return
		}
		if l != nil {
			l.ServerEvents(ctx, url, events)
		}
		processed.Store(events[len(events)-1].ID)
		events = nil
	}
	for msg := range queue {
		switch {
		case msg.event != nil:
			events = append(events, *msg.event)
		case msg.resync:
			deliver()
			if l != nil {
				l.ServerResync(ctx, url)
			}
			processed.Store(msg.last)
		case msg.connected:
			deliver()
			if l != nil {
				l.ServerConnected(ctx, url)
			}
		}
		if len(queue) == 0 || len(events) >= eventQueue {
			deliver()
		}
	}
	deliver()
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
