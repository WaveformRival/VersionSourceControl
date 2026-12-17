// Package admin runs the maintenance of the server: the jobs table, garbage
// collection, fsck and the status (docs/plan/02-storage-model.md §11,
// 03-server-api.md §12).
package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"avcs/internal/clock"
	"avcs/internal/server/audit"
	"avcs/internal/server/chunks"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// Runner does the work of a job and returns its result. An error marks the
// job failed; a non-nil result is kept with it.
type Runner func(ctx context.Context) (api.Object, error)

// ErrProblems is returned by a runner that finished but found problems.
var ErrProblems = errors.New("problems found")

// Options are the dependencies of the Service.
type Options struct {
	DB     *db.DB
	Clock  clock.Clock
	Logger *slog.Logger
	Config *config.Config
	Chunks *chunks.Store
	// Version is shown by the status.
	Version string
	// BaseContext is the lifetime of the jobs that run in the background;
	// nil means context.Background().
	BaseContext context.Context
}

// Service owns the jobs.
type Service struct {
	db      *db.DB
	clk     clock.Clock
	log     *slog.Logger
	cfg     *config.Config
	chunks  *chunks.Store
	version string
	started time.Time
	base    context.Context

	mu      sync.Mutex
	runners map[api.JobKind]Runner
	wg      sync.WaitGroup

	afterWalk func() // a test hook: runs in fsck after the walk of objects/
}

// New creates the Service with the runners of gc, fsck (without --deep) and backup (to backup.dest).
func New(o Options) *Service {
	base := o.BaseContext
	if base == nil {
		base = context.Background()
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Service{db: o.DB, clk: o.Clock, log: log.With("component", "admin"), cfg: o.Config, chunks: o.Chunks,
		version: o.Version, started: o.Clock.Now(), base: base, runners: map[api.JobKind]Runner{}}
	s.runners[api.JobGC] = s.GC
	s.runners[api.JobFsck] = func(ctx context.Context) (api.Object, error) { return s.Fsck(ctx, FsckOptions{}) }
	s.runners[api.JobBackup] = func(ctx context.Context) (api.Object, error) { return s.Backup(ctx, s.cfg.Backup.Dest) }
	return s
}

// RunFsck does an fsck job with the flags of the command line and waits for it.
func (s *Service) RunFsck(ctx context.Context, o FsckOptions, userID int64) (*api.Job, error) {
	id, _, err := s.begin(ctx, api.JobFsck, userID)
	if err != nil {
		return nil, err
	}
	j := s.execute(ctx, id, api.JobFsck, func(ctx context.Context) (api.Object, error) { return s.Fsck(ctx, o) })
	return &j, nil
}

// SetRunner replaces the runner of a kind (tests do it).
func (s *Service) SetRunner(kind api.JobKind, r Runner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runners[kind] = r
}

// Supports tells whether the kind has a runner.
func (s *Service) Supports(kind api.JobKind) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runners[kind] != nil
}

// Wait blocks until the background jobs end.
func (s *Service) Wait() { s.wg.Wait() }

// Recover marks the jobs that were running when the server stopped as failed.
// Only the server process calls it, at its start.
func (s *Service) Recover(ctx context.Context) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE jobs SET status = 'failed', finished_at = ?, result_json = '{"error":"прервана остановкой сервера"}' WHERE status = 'running'`,
			db.FormatTime(s.clk.Now()))
		if err != nil {
			return fmt.Errorf("mark interrupted jobs: %w", err)
		}
		return nil
	})
}

const selectJob = `SELECT j.id, j.kind, j.status, u.id, u.login, u.display_name, j.started_at, j.finished_at, j.result_json
	FROM jobs j LEFT JOIN users u ON u.id = j.started_by`

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type scanner interface{ Scan(dest ...any) error }

func scanJob(row scanner) (api.Job, error) {
	var (
		j        api.Job
		uid      sql.NullInt64
		login    sql.NullString
		display  sql.NullString
		started  string
		finished sql.NullString
		result   string
	)
	if err := row.Scan(&j.ID, &j.Kind, &j.Status, &uid, &login, &display, &started, &finished, &result); err != nil {
		return j, err
	}
	if uid.Valid {
		j.StartedBy = &api.UserShort{ID: uid.Int64, Login: login.String, DisplayName: display.String}
	}
	var err error
	if j.StartedAt, err = db.ParseTime(started); err != nil {
		return j, err
	}
	if finished.Valid {
		t, err := db.ParseTime(finished.String)
		if err != nil {
			return j, err
		}
		j.FinishedAt = &t
	}
	j.Result = api.Object{}
	if err := json.Unmarshal([]byte(result), &j.Result); err != nil {
		return j, fmt.Errorf("decode the result of job %d: %w", j.ID, err)
	}
	return j, nil
}

// Get returns a job.
func (s *Service) Get(ctx context.Context, id int64) (*api.Job, error) {
	return getJob(ctx, s.db.Read(ctx), id)
}

func getJob(ctx context.Context, q querier, id int64) (*api.Job, error) {
	j, err := scanJob(q.QueryRowContext(ctx, selectJob+` WHERE j.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NewNotFound("job")
	}
	if err != nil {
		return nil, fmt.Errorf("read job %d: %w", id, err)
	}
	return &j, nil
}

// List returns the newest jobs first.
func (s *Service) List(ctx context.Context, limit int) ([]api.Job, error) {
	return s.query(ctx, ``, limit)
}

// Running returns the jobs that run now.
func (s *Service) Running(ctx context.Context) ([]api.Job, error) {
	return s.query(ctx, ` WHERE j.status = 'running'`, 100)
}

func (s *Service) query(ctx context.Context, where string, limit int) ([]api.Job, error) {
	rows, err := s.db.Read(ctx).QueryContext(ctx, selectJob+where+` ORDER BY j.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor: Err reports failures
	out := []api.Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan a job: %w", err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	return out, nil
}

// begin writes the row of a running job. Only one job runs at a time (02 §11).
func (s *Service) begin(ctx context.Context, kind api.JobKind, userID int64) (int64, Runner, error) {
	s.mu.Lock()
	run := s.runners[kind]
	s.mu.Unlock()
	if run == nil {
		return 0, nil, apierr.NewValidationFailed("kind", "задача этого вида не поддерживается")
	}
	var id int64
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var running int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM jobs WHERE status = 'running' ORDER BY id LIMIT 1`).Scan(&running)
		if err == nil {
			j, err := getJob(ctx, tx, running)
			if err != nil {
				return err
			}
			return apierr.NewJobRunning(*j)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("look for a running job: %w", err)
		}
		now := s.clk.Now()
		var by any
		if userID != 0 {
			by = userID
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, status, started_by, started_at) VALUES (?, 'running', ?, ?)`,
			string(kind), by, db.FormatTime(now))
		if err != nil {
			return fmt.Errorf("insert the job: %w", err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("id of the job: %w", err)
		}
		return audit.Record(ctx, tx, now, audit.Entry{
			UserID: userID, Action: audit.JobStart, Target: fmt.Sprintf("job:%d", id),
			Details: api.Object{"kind": string(kind), "scheduled": userID == 0},
		})
	})
	if err != nil {
		return 0, nil, err
	}
	return id, run, nil
}

// execute runs the job and writes its end. The context of a request must not
// be passed: the job outlives it.
func (s *Service) execute(ctx context.Context, id int64, kind api.JobKind, run Runner) api.Job {
	result, err := run(ctx)
	status := api.JobSucceeded
	if result == nil {
		result = api.Object{}
	}
	if err != nil {
		status = api.JobFailed
		if !errors.Is(err, ErrProblems) {
			result["error"] = err.Error()
		}
		s.log.Error("job failed", "job", id, "kind", kind, "error", err)
	}
	raw, merr := json.Marshal(result)
	if merr != nil {
		raw = []byte(`{}`)
	}
	// The end is written even when ctx is gone (the server stops): the row must not stay "running".
	wctx := context.WithoutCancel(ctx)
	werr := s.db.WriteTx(wctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(wctx, `UPDATE jobs SET status = ?, finished_at = ?, result_json = ? WHERE id = ?`,
			string(status), db.FormatTime(s.clk.Now()), string(raw), id)
		return err
	})
	if werr != nil {
		s.log.Error("job: the end was not written", "job", id, "error", werr)
	}
	j, gerr := s.Get(wctx, id)
	if gerr != nil {
		return api.Job{ID: id, Kind: kind, Status: status, Result: result}
	}
	return *j
}

// Start begins a job in the background and returns its row. userID 0 is the schedule.
func (s *Service) Start(ctx context.Context, kind api.JobKind, userID int64) (*api.Job, error) {
	id, run, err := s.begin(ctx, kind, userID)
	if err != nil {
		return nil, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.execute(s.base, id, kind, run)
	}()
	return s.Get(ctx, id)
}

// Run does a job and waits for its end (the command line).
func (s *Service) Run(ctx context.Context, kind api.JobKind, userID int64) (*api.Job, error) {
	id, run, err := s.begin(ctx, kind, userID)
	if err != nil {
		return nil, err
	}
	j := s.execute(ctx, id, kind, run)
	return &j, nil
}
