package admin

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/pkg/api"
)

func newTestService(t *testing.T, clk clock.Clock, cfg *config.Config) *Service {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), db.FileName), db.Options{Clock: clk, Logger: logger})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	return New(Options{DB: d, Clock: clk, Logger: logger, Config: cfg})
}

func TestSchedulerStartsGCByTheSchedule(t *testing.T) {
	// Wednesday 2026-12-16 10:00 UTC; the default schedule is Sunday 03:00.
	clk := clock.NewFake(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	cfg := config.Default()
	svc := newTestService(t, clk, &cfg)
	sc, err := NewScheduler(svc, &cfg)
	require.NoError(t, err)
	require.Len(t, sc.entries, 1, "the backup has no schedule")

	ctx, cancel := context.WithCancel(t.Context())
	var waits []time.Duration
	sc.sleep = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(waits) > 1 {
			cancel()
			return ctx.Err()
		}
		clk.Advance(d)
		return nil
	}
	sc.Run(ctx)
	svc.Wait()

	require.Equal(t, []time.Duration{3*24*time.Hour + 17*time.Hour}, waits[:1])
	jobs, err := svc.List(t.Context(), 10)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	require.Equal(t, api.JobGC, jobs[0].Kind)
	require.Nil(t, jobs[0].StartedBy, "a scheduled job has no user")
	require.Equal(t, api.JobSucceeded, jobs[0].Status)
}

func TestSchedulerSkipsWhenBusyAndOffWithoutSchedule(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	cfg := config.Default()
	svc := newTestService(t, clk, &cfg)
	sc, err := NewScheduler(svc, &cfg)
	require.NoError(t, err)

	// A running job: the scheduled one is skipped, and no second row appears.
	require.NoError(t, svc.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO jobs (kind, status, started_at) VALUES ('fsck', 'running', ?)`, db.FormatTime(clk.Now()))
		return err
	}))
	sc.start(t.Context(), api.JobGC)
	svc.Wait()
	jobs, err := svc.List(t.Context(), 10)
	require.NoError(t, err)
	require.Len(t, jobs, 1)

	cfg.GC.Schedule = ""
	sc, err = NewScheduler(svc, &cfg)
	require.NoError(t, err)
	require.Empty(t, sc.entries)
	sc.Run(t.Context()) // returns at once

	cfg.GC.Schedule = "not a cron"
	_, err = NewScheduler(svc, &cfg)
	require.Error(t, err)
}
