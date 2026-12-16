package admin

import (
	"context"
	"errors"
	"time"

	"github.com/robfig/cron/v3"

	"avcs/internal/server/config"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// entry is one schedule of the scheduler.
type entry struct {
	kind  api.JobKind
	sched cron.Schedule
}

// Scheduler starts the jobs by gc.schedule and backup.schedule (07 §2).
type Scheduler struct {
	svc     *Service
	entries []entry
	// sleep waits for d or ctx; the tests replace it.
	sleep func(ctx context.Context, d time.Duration) error
}

// NewScheduler reads the schedules of the configuration. An empty schedule is off.
func NewScheduler(svc *Service, cfg *config.Config) (*Scheduler, error) {
	sc := &Scheduler{svc: svc, sleep: realSleep}
	for _, e := range []struct {
		kind api.JobKind
		expr string
	}{{api.JobGC, cfg.GC.Schedule}, {api.JobBackup, cfg.Backup.Schedule}} {
		s, err := config.ParseSchedule(e.expr)
		if err != nil {
			return nil, err
		}
		if s != nil {
			sc.entries = append(sc.entries, entry{kind: e.kind, sched: s})
		}
	}
	return sc, nil
}

func realSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run blocks until ctx ends. When a job is due and another still runs, the
// run is skipped and logged: the next time comes by the schedule.
func (sc *Scheduler) Run(ctx context.Context) {
	if len(sc.entries) == 0 {
		return
	}
	for ctx.Err() == nil {
		now := sc.svc.clk.Now()
		var next time.Time
		var due []api.JobKind
		for _, e := range sc.entries {
			t := e.sched.Next(now)
			switch {
			case next.IsZero() || t.Before(next):
				next, due = t, []api.JobKind{e.kind}
			case t.Equal(next):
				due = append(due, e.kind)
			}
		}
		if err := sc.sleep(ctx, next.Sub(now)); err != nil {
			return
		}
		for _, k := range due {
			sc.start(ctx, k)
		}
	}
}

func (sc *Scheduler) start(ctx context.Context, kind api.JobKind) {
	_, err := sc.svc.Start(ctx, kind, 0)
	var ae *apierr.Error
	switch {
	case err == nil:
		sc.svc.log.Info("scheduled job started", "kind", kind)
	case errors.As(err, &ae) && ae.Code == apierr.JobRunning:
		sc.svc.log.Warn("scheduled job skipped: another job is running", "kind", kind)
	default:
		sc.svc.log.Error("scheduled job was not started", "kind", kind, "error", err)
	}
}
