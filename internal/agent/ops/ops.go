// Package ops is the registry of the long operations of the agent: op ids,
// cancellation, the list and the progress that is sent at most ten times per
// second (docs/plan/04-agent.md §11.3, §11.4).
package ops

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"avcs/internal/clock"
	"avcs/pkg/api/apierr"
	"avcs/pkg/rpcproto"
)

// MinProgressInterval is the shortest time between two reports of one operation (10 per second).
const MinProgressInterval = 100 * time.Millisecond

// Sink receives what the registry publishes: the events of 04 §11.4.
type Sink interface {
	// Progress is called for every report that passed the rate limit.
	Progress(workspaceID string, p rpcproto.Progress)
	// Finished is called once when an operation ends.
	Finished(f rpcproto.OpFinished)
}

// Registry owns the running operations.
type Registry struct {
	clk  clock.Clock
	sink Sink

	mu  sync.Mutex
	ops map[string]*Op
	wg  sync.WaitGroup
}

// New creates a Registry. The sink may be nil.
func New(clk clock.Clock, sink Sink) *Registry {
	return &Registry{clk: clk, sink: sink, ops: map[string]*Op{}}
}

// Op is one running operation.
type Op struct {
	// ID is the op_id.
	ID          string
	Kind        string
	WorkspaceID string
	StartedAt   time.Time

	r      *Registry
	ctx    context.Context
	cancel context.CancelFunc
	// direct also gets the reports that passed the rate limit (the connection of the caller).
	direct func(rpcproto.Progress)

	mu       sync.Mutex
	last     time.Time
	progress *rpcproto.Progress
	done     bool
}

// Start registers an operation. Its context ends when parent ends or when the
// operation is canceled. direct, when not nil, receives the progress of this
// operation in addition to the sink (it is the progress frame of the caller's connection).
func (r *Registry) Start(parent context.Context, kind, workspaceID string, direct func(rpcproto.Progress)) *Op {
	op, _ := r.StartWithID(parent, "", kind, workspaceID, direct) // a new id is never taken
	return op
}

// StartWithID is Start with the op_id that the client chose (04 §6); an empty
// id gets a new one. It reports false when an operation with the id runs.
func (r *Registry) StartWithID(parent context.Context, id, kind, workspaceID string, direct func(rpcproto.Progress)) (*Op, bool) {
	if id == "" {
		id = uuid.NewString()
	}
	ctx, cancel := context.WithCancel(parent)
	op := &Op{
		ID: id, Kind: kind, WorkspaceID: workspaceID, StartedAt: r.clk.Now(),
		r: r, ctx: ctx, cancel: cancel, direct: direct,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ops[id] != nil {
		cancel()
		return nil, false
	}
	r.ops[id] = op
	r.wg.Add(1)
	return op, true
}

// Context is canceled by ops.cancel, by the shutdown of the agent and when the operation ends.
func (o *Op) Context() context.Context { return o.ctx }

// Report sets the progress of the operation. The stage, the message and the
// counters are kept always (ops.list shows the last one), but they are sent
// at most every MinProgressInterval; the first report is sent at once.
func (o *Op) Report(p rpcproto.Progress) {
	p.OpID = o.ID
	now := o.r.clk.Now()
	o.mu.Lock()
	if o.done {
		o.mu.Unlock()
		return
	}
	o.progress = &p
	send := o.last.IsZero() || now.Sub(o.last) >= MinProgressInterval
	if send {
		o.last = now
	}
	o.mu.Unlock()
	if !send {
		return
	}
	if o.direct != nil {
		o.direct(p)
	}
	if o.r.sink != nil {
		o.r.sink.Progress(o.WorkspaceID, p)
	}
}

// Finish ends the operation with the result of its work (nil is success) and
// publishes op_finished. It is safe to call it twice: the second call does nothing.
func (o *Op) Finish(err error) {
	o.mu.Lock()
	if o.done {
		o.mu.Unlock()
		return
	}
	o.done = true
	o.mu.Unlock()

	o.cancel()
	o.r.mu.Lock()
	delete(o.r.ops, o.ID)
	o.r.mu.Unlock()
	if o.r.sink != nil {
		f := rpcproto.OpFinished{OpID: o.ID, Kind: o.Kind, WorkspaceID: o.WorkspaceID, OK: err == nil}
		if err != nil {
			f.Error = ToError(err)
		}
		o.r.sink.Finished(f)
	}
	o.r.wg.Done()
}

// Cancel cancels the operation with the id. An unknown id (the operation has
// just ended) is not an error: the result is the same. It tells whether an
// operation was found.
func (r *Registry) Cancel(id string) bool {
	r.mu.Lock()
	op := r.ops[id]
	r.mu.Unlock()
	if op == nil {
		return false
	}
	op.cancel()
	return true
}

// CancelAll cancels every operation (the shutdown of the agent).
func (r *Registry) CancelAll() {
	r.mu.Lock()
	all := make([]*Op, 0, len(r.ops))
	for _, op := range r.ops {
		all = append(all, op)
	}
	r.mu.Unlock()
	for _, op := range all {
		op.cancel()
	}
}

// Wait waits until every operation has finished, or until ctx ends. It tells
// whether all of them finished.
func (r *Registry) Wait(ctx context.Context) bool {
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

// List returns the running operations, the oldest first.
func (r *Registry) List() []rpcproto.OpInfo {
	r.mu.Lock()
	all := make([]*Op, 0, len(r.ops))
	for _, op := range r.ops {
		all = append(all, op)
	}
	r.mu.Unlock()
	sort.Slice(all, func(i, j int) bool {
		if all[i].StartedAt.Equal(all[j].StartedAt) {
			return all[i].ID < all[j].ID
		}
		return all[i].StartedAt.Before(all[j].StartedAt)
	})
	out := make([]rpcproto.OpInfo, 0, len(all))
	for _, op := range all {
		op.mu.Lock()
		info := rpcproto.OpInfo{OpID: op.ID, Kind: op.Kind, WorkspaceID: op.WorkspaceID, StartedAt: op.StartedAt}
		if op.progress != nil {
			p := *op.progress
			info.Progress = &p
		}
		op.mu.Unlock()
		out = append(out, info)
	}
	return out
}

// ToError turns the error of an operation into the error of the protocol:
// server errors and agent errors pass as they are, a canceled context gives the code of cancellation (04 §13).
func ToError(err error) *rpcproto.Error {
	var pe *rpcproto.Error
	if errors.As(err, &pe) {
		return pe
	}
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return rpcproto.FromAPI(ae)
	}
	if errors.Is(err, context.Canceled) {
		return rpcproto.NewError(rpcproto.CodeCanceled, "Операция отменена")
	}
	return rpcproto.NewError(rpcproto.CodeInternal, "Внутренняя ошибка агента")
}
