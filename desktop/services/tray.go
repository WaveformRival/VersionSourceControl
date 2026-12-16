// The logic behind the icon of the notification area and the notifications of
// Windows (05 §10). The drawing and the menu are in main.

package services

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"avcs/pkg/rpcproto"
)

// TrayState is what the icon of the tray shows.
type TrayState int

// States of the tray, the more important ones later.
const (
	TrayNormal TrayState = iota
	TrayIncoming
	TrayError
	TraySyncing
)

// trayInterval is how often the state is asked again without an event: a
// removed working copy sends none.
const trayInterval = 30 * time.Second

// TrayDeps is what the tray shows things with.
type TrayDeps struct {
	Agent *AgentService
	// SetState is called when the state changes.
	SetState func(TrayState)
	// Notify shows a notification of Windows.
	Notify func(rpcproto.Notification)
	Log    *slog.Logger
}

// Tray follows the events of the agent for the icon of the tray.
type Tray struct {
	deps TrayDeps

	mu      sync.Mutex
	running map[string]bool // ids of the operations in progress

	dirty         chan struct{}
	notifications chan rpcproto.Notification
	receiving     atomic.Bool
}

// NewTray returns the tray; Run makes it work.
func NewTray(deps TrayDeps) *Tray {
	return &Tray{
		deps:    deps,
		running: map[string]bool{},
		dirty:   make(chan struct{}, 1),
		// A burst beyond this is dropped, the window shows every one anyway.
		notifications: make(chan rpcproto.Notification, 16),
	}
}

// Observe takes the events that go to the frontend. It does not block: the
// bridge to the agent calls it.
func (t *Tray) Observe(name string, data any) {
	if name == EventReconnected {
		t.mu.Lock()
		clear(t.running) // the ends of the operations may be lost
		t.mu.Unlock()
		t.refresh()
		return
	}
	event, ok := data.(AgentEvent)
	if name != EventAgent || !ok {
		return
	}
	switch event.Event {
	case rpcproto.EventOpProgress:
		var p rpcproto.Progress
		if t.decode(event, &p) && p.OpID != "" && !t.setRunning(p.OpID, true) {
			t.refresh()
		}
	case rpcproto.EventOpFinished:
		var f rpcproto.OpFinished
		if t.decode(event, &f) {
			t.setRunning(f.OpID, false)
			t.refresh()
		}
	case rpcproto.EventWorkspaceInfo, rpcproto.EventConnection:
		t.refresh()
	case rpcproto.EventNotification:
		var n rpcproto.Notification
		if !t.decode(event, &n) {
			return
		}
		select {
		case t.notifications <- n:
		default:
			t.deps.Log.Warn("too many notifications, one is dropped", "kind", n.Kind)
		}
	}
}

func (t *Tray) decode(event AgentEvent, v any) bool {
	if err := json.Unmarshal(event.Data, v); err != nil {
		t.deps.Log.Warn("cannot read an event of the agent", "event", event.Event, "error", err)
		return false
	}
	return true
}

// setRunning records an operation and reports whether it was known as running.
func (t *Tray) setRunning(id string, running bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	was := t.running[id]
	if running {
		t.running[id] = true
	} else {
		delete(t.running, id)
	}
	return was
}

func (t *Tray) refresh() {
	select {
	case t.dirty <- struct{}{}:
	default: // a refresh is already due
	}
}

// Run shows the state and the notifications until ctx ends.
func (t *Tray) Run(ctx context.Context) {
	ticker := time.NewTicker(trayInterval)
	defer ticker.Stop()
	shown := TrayNormal
	update := func() {
		if state := t.state(ctx); state != shown && ctx.Err() == nil {
			shown = state
			t.deps.SetState(state)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-t.notifications:
			t.notify(ctx, n)
		case <-t.dirty:
			update()
		case <-ticker.C:
			update()
		}
	}
}

func (t *Tray) workspaces(ctx context.Context) ([]rpcproto.WorkspaceInfo, error) {
	var res rpcproto.WorkspacesResult
	err := t.deps.Agent.callRunning(ctx, rpcproto.MethodWorkspaceList, struct{}{}, &res)
	return res.Workspaces, err
}

func (t *Tray) state(ctx context.Context) TrayState {
	list, err := t.workspaces(ctx)
	if err != nil {
		t.deps.Log.Debug("cannot ask the working copies", "error", err)
		return TrayError
	}
	t.mu.Lock()
	syncing := len(t.running) > 0
	t.mu.Unlock()
	return trayState(list, syncing)
}

func trayState(list []rpcproto.WorkspaceInfo, syncing bool) TrayState {
	state := TrayNormal
	for _, w := range list {
		switch {
		case w.BusyOp != nil:
			syncing = true
		case w.Connection != rpcproto.ConnOnline:
			state = max(state, TrayError)
		case w.IncomingCount > 0:
			state = max(state, TrayIncoming)
		}
	}
	if syncing {
		return TraySyncing
	}
	return state
}

// notify shows the notification unless the user has turned them off.
func (t *Tray) notify(ctx context.Context, n rpcproto.Notification) {
	var settings rpcproto.Settings
	if err := t.deps.Agent.callRunning(ctx, rpcproto.MethodAgentSettingsGet, struct{}{}, &settings); err != nil {
		t.deps.Log.Warn("cannot read the settings of the agent", "error", err)
		return
	}
	if settings.Notifications {
		t.deps.Notify(n)
	}
}

// ReceiveAll brings every working copy to the latest version, one after
// another. A second call while it works does nothing. Files that could not be
// received are told by the agent itself.
func (t *Tray) ReceiveAll(ctx context.Context) {
	if !t.receiving.CompareAndSwap(false, true) {
		return
	}
	defer t.receiving.Store(false)
	list, err := t.workspaces(ctx)
	if err != nil {
		t.deps.Log.Error("cannot ask the working copies", "error", err)
		t.notify(ctx, rpcproto.Notification{Title: "Не удалось получить изменения", Text: "Нет связи с агентом AVCS"})
		return
	}
	for _, w := range list {
		var res rpcproto.SyncResult
		params := rpcproto.SyncParams{WorkspaceID: w.ID, OpID: rand.Text()}
		n := rpcproto.Notification{WorkspaceID: w.ID, Title: w.Name}
		if err := t.deps.Agent.callRunning(ctx, rpcproto.MethodSyncRun, params, &res); err != nil {
			t.deps.Log.Error("cannot receive the changes", "workspace", w.ID, "error", err)
			n.Text = "Не удалось получить изменения: " + err.Error()
		} else if len(res.Conflicts) > 0 {
			n.Text = fmt.Sprintf("Конфликты: %d. Разрешите их в приложении.", len(res.Conflicts))
		} else {
			continue
		}
		t.notify(ctx, n)
	}
}

// ShutdownAgent asks the running agent to stop.
func (t *Tray) ShutdownAgent(ctx context.Context) error {
	return t.deps.Agent.callRunning(ctx, rpcproto.MethodAgentShutdown, struct{}{}, nil)
}
