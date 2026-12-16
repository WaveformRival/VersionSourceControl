package ops_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/ops"
	"avcs/internal/clock"
	"avcs/pkg/api/apierr"
	"avcs/pkg/rpcproto"
)

type sink struct {
	mu       sync.Mutex
	progress []rpcproto.Progress
	finished []rpcproto.OpFinished
}

func (s *sink) Progress(_ string, p rpcproto.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.progress = append(s.progress, p)
}

func (s *sink) Finished(f rpcproto.OpFinished) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = append(s.finished, f)
}

var t0 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func TestProgressIsLimitedToTenPerSecond(t *testing.T) {
	clk := clock.NewFake(t0)
	sk := &sink{}
	r := ops.New(clk, sk)
	var direct []rpcproto.Progress
	op := r.Start(t.Context(), "sync.run", "ws1", func(p rpcproto.Progress) { direct = append(direct, p) })

	for i := 1; i <= 5; i++ {
		op.Report(rpcproto.Progress{Stage: "download", FilesDone: i})
	}
	require.Len(t, sk.progress, 1, "the first report goes at once, the next four are within 100 ms")
	require.Len(t, direct, 1)
	require.Equal(t, op.ID, sk.progress[0].OpID)

	clk.Advance(99 * time.Millisecond)
	op.Report(rpcproto.Progress{Stage: "download", FilesDone: 6})
	require.Len(t, sk.progress, 1)
	clk.Advance(time.Millisecond)
	op.Report(rpcproto.Progress{Stage: "download", FilesDone: 7})
	require.Len(t, sk.progress, 2)
	require.Equal(t, 7, sk.progress[1].FilesDone)
	require.Len(t, direct, 2)

	// ten per second at most, however often it is called
	for i := 0; i < 1000; i++ {
		clk.Advance(time.Millisecond)
		op.Report(rpcproto.Progress{FilesDone: i})
	}
	require.LessOrEqual(t, len(sk.progress), 2+10, "one second gives at most ten reports")

	// ops.list shows the last report even when it was not sent
	op.Report(rpcproto.Progress{Stage: "apply", FilesDone: 999})
	list := r.List()
	require.Len(t, list, 1)
	require.Equal(t, "apply", list[0].Progress.Stage)
	require.Equal(t, 999, list[0].Progress.FilesDone)
	op.Finish(nil)
}

func TestListFinishAndFinishedEvent(t *testing.T) {
	clk := clock.NewFake(t0)
	sk := &sink{}
	r := ops.New(clk, sk)
	a := r.Start(t.Context(), "sync.run", "ws1", nil)
	clk.Advance(time.Second)
	b := r.Start(t.Context(), "commit.create", "ws2", nil)

	list := r.List()
	require.Len(t, list, 2)
	require.Equal(t, a.ID, list[0].OpID, "the oldest first")
	require.Equal(t, "commit.create", list[1].Kind)
	require.Equal(t, "ws2", list[1].WorkspaceID)
	require.Nil(t, list[1].Progress, "null before the first report")
	require.Equal(t, t0, list[0].StartedAt)

	a.Finish(nil)
	a.Finish(errors.New("twice"))
	require.Len(t, sk.finished, 1, "the second Finish does nothing")
	require.True(t, sk.finished[0].OK)
	require.Nil(t, sk.finished[0].Error)
	require.Len(t, r.List(), 1)

	b.Finish(apierr.NewNotFound("branch"))
	require.False(t, sk.finished[1].OK)
	require.Equal(t, "NOT_FOUND", sk.finished[1].Error.Code)
	require.Empty(t, r.List())

	b.Report(rpcproto.Progress{Stage: "late"})
	require.Empty(t, sk.progress, "an ended operation reports nothing")
}

func TestCancel(t *testing.T) {
	sk := &sink{}
	r := ops.New(clock.NewFake(t0), sk)
	op := r.Start(t.Context(), "sync.run", "ws1", nil)
	require.NoError(t, op.Context().Err())

	require.False(t, r.Cancel("no-such-op"), "an unknown id is not an error")
	require.True(t, r.Cancel(op.ID))
	require.ErrorIs(t, op.Context().Err(), context.Canceled)
	op.Finish(op.Context().Err())
	require.Equal(t, rpcproto.CodeCanceled, sk.finished[0].Error.Code)
	require.False(t, r.Cancel(op.ID), "it has ended")
}

func TestParentContextAndCancelAll(t *testing.T) {
	r := ops.New(clock.NewFake(t0), nil)
	parent, cancel := context.WithCancel(t.Context())
	a := r.Start(parent, "a", "", nil)
	b := r.Start(t.Context(), "b", "", nil)
	cancel()
	require.Error(t, a.Context().Err(), "the context of the caller ends the operation")
	require.NoError(t, b.Context().Err())

	r.CancelAll()
	require.Error(t, b.Context().Err())
	a.Finish(nil)
	b.Finish(nil)
}

func TestWait(t *testing.T) {
	r := ops.New(clock.NewFake(t0), nil)
	require.True(t, r.Wait(t.Context()), "nothing runs")

	op := r.Start(t.Context(), "a", "", nil)
	short, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	require.False(t, r.Wait(short), "the operation still runs")

	done := make(chan bool)
	go func() { done <- r.Wait(t.Context()) }()
	op.Finish(nil)
	require.True(t, <-done)
}

func TestToError(t *testing.T) {
	require.Equal(t, rpcproto.CodeCanceled, ops.ToError(context.Canceled).Code)
	require.Equal(t, rpcproto.CodeCanceled, ops.ToError(errors.Join(errors.New("x"), context.Canceled)).Code)
	require.Equal(t, rpcproto.CodeInternal, ops.ToError(errors.New("disk exploded")).Code)
	require.NotContains(t, ops.ToError(errors.New("secret detail")).Message, "secret detail", "internal details stay in the log")
	pe := rpcproto.NewError(rpcproto.CodeWorkspaceBusy, "busy")
	require.Same(t, pe, ops.ToError(pe))
	require.Equal(t, "LOCKED_BY_OTHER", ops.ToError(apierr.NewLockedByOther(nil)).Code)
}

// The client chooses the op_id (04 §6), so that it can cancel the operation.
func TestStartWithTheIDOfTheClient(t *testing.T) {
	r := ops.New(clock.NewFake(t0), nil)
	op, ok := r.StartWithID(t.Context(), "mine", "sync.run", "ws1", nil)
	require.True(t, ok)
	require.Equal(t, "mine", op.ID)
	_, ok = r.StartWithID(t.Context(), "mine", "sync.run", "ws2", nil)
	require.False(t, ok, "taken")
	require.True(t, r.Cancel("mine"))
	require.ErrorIs(t, op.Context().Err(), context.Canceled)
	op.Finish(nil)
	again, ok := r.StartWithID(t.Context(), "mine", "sync.run", "ws1", nil)
	require.True(t, ok, "free after the end")
	again.Finish(nil)
}
