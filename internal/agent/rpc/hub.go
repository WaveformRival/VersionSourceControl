package rpc

import (
	"sync"
	"sync/atomic"

	"avcs/pkg/rpcproto"
)

// SubscriberBuffer is how many events a subscriber may lag behind. A client
// that lags more is disconnected: it reads the state again when it reconnects.
const SubscriberBuffer = 1024

// Hub fans the events of the agent out to the connections that did
// events.subscribe (04 §11.4). It is the Sink of the operations registry.
type Hub struct {
	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

// NewHub creates an empty Hub.
func NewHub() *Hub { return &Hub{subs: map[*Subscription]struct{}{}} }

// Subscription is one subscriber.
type Subscription struct {
	h  *Hub
	ch chan *rpcproto.Message
	// workspaces is nil for every workspace.
	workspaces map[string]bool
	overflowed atomic.Bool
}

// Subscribe registers a subscriber for the workspaces (all when empty).
func (h *Hub) Subscribe(workspaceIDs []string) *Subscription {
	s := &Subscription{h: h, ch: make(chan *rpcproto.Message, SubscriberBuffer)}
	if len(workspaceIDs) > 0 {
		s.workspaces = make(map[string]bool, len(workspaceIDs))
		for _, id := range workspaceIDs {
			s.workspaces[id] = true
		}
	}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

// C returns the channel of events. It is never closed: stop reading after Close.
func (s *Subscription) C() <-chan *rpcproto.Message { return s.ch }

// Overflowed tells that events were lost because the subscriber did not read.
func (s *Subscription) Overflowed() bool { return s.overflowed.Load() }

// Close unsubscribes.
func (s *Subscription) Close() {
	s.h.mu.Lock()
	delete(s.h.subs, s)
	s.h.mu.Unlock()
}

// Publish sends an event to the subscribers of the workspace. An empty
// workspaceID is an event of no workspace: everyone gets it.
func (h *Hub) Publish(workspaceID, event string, data any) {
	msg, err := rpcproto.NewEventMessage(event, data)
	if err != nil {
		return // the data are the own structures of the agent: they always encode
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if workspaceID != "" && s.workspaces != nil && !s.workspaces[workspaceID] {
			continue
		}
		select {
		case s.ch <- msg:
		default:
			s.overflowed.Store(true)
		}
	}
}

// Progress implements ops.Sink.
func (h *Hub) Progress(workspaceID string, p rpcproto.Progress) {
	h.Publish(workspaceID, rpcproto.EventOpProgress, p)
}

// Finished implements ops.Sink.
func (h *Hub) Finished(f rpcproto.OpFinished) {
	h.Publish(f.WorkspaceID, rpcproto.EventOpFinished, f)
}
