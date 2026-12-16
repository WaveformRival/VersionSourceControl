// Package db opens the SQLite database of the server (docs/plan/02-storage-model.md §8.2):
// one write connection for every change and a pool of read-only connections.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // the driver "sqlite"

	"avcs/internal/clock"
	"avcs/internal/server/migrations"
)

// FileName is the name of the database file in data_dir.
const FileName = "avcs.db"

// pragmas are set on every connection through the DSN.
const pragmas = "_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(10000)"

// Options are the dependencies of Open.
type Options struct {
	// Clock gives the time of the migration records. Required.
	Clock clock.Clock
	// Logger receives the messages of the database; nil discards them.
	Logger *slog.Logger
}

// DB is the database of the server.
type DB struct {
	write *sql.DB
	read  *sql.DB
	log   *slog.Logger

	hooksMu sync.Mutex
	hooks   []func()
}

// AfterCommit registers fn to run after every successful write transaction.
// It runs in the goroutine of the writer, outside the transaction, so it must
// not block and must not write.
func (d *DB) AfterCommit(fn func()) {
	d.hooksMu.Lock()
	defer d.hooksMu.Unlock()
	d.hooks = append(d.hooks, fn)
}

// Open opens the database file (creating it), applies the migrations and
// returns the database. The directory of the file must exist.
func Open(ctx context.Context, path string, opts Options) (*DB, error) {
	if opts.Clock == nil {
		return nil, errors.New("db: Options.Clock is required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	base := fileURI(path)
	write, err := sql.Open("sqlite", base+"?"+pragmas+"&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open the database %s: %w", path, err)
	}
	write.SetMaxOpenConns(1)

	d := &DB{write: write, log: logger}
	if err := d.init(ctx, path, base, opts.Clock); err != nil {
		_ = d.Close() // the failure of the start is the error to report
		return nil, err
	}
	return d, nil
}

func (d *DB) init(ctx context.Context, path, base string, clk clock.Clock) error {
	// The first statement creates the file and sets the pragmas of the connection.
	if err := d.write.PingContext(ctx); err != nil {
		return fmt.Errorf("open the database %s: %w", path, err)
	}
	if err := checkPragmas(ctx, d.write); err != nil {
		return err
	}
	if err := Migrate(ctx, d.write, migrations.FS, clk); err != nil {
		return err
	}
	if _, err := d.write.ExecContext(ctx, `PRAGMA optimize`); err != nil {
		return fmt.Errorf("pragma optimize: %w", err)
	}

	// The read pool is opened after the migrations: mode=ro needs the file.
	read, err := sql.Open("sqlite", base+"?"+pragmas+"&mode=ro")
	if err != nil {
		return fmt.Errorf("open the read pool: %w", err)
	}
	read.SetMaxOpenConns(runtime.NumCPU() * 2)
	d.read = read
	if err := read.PingContext(ctx); err != nil {
		return fmt.Errorf("open the read pool: %w", err)
	}
	return checkPragmas(ctx, read)
}

// checkPragmas makes sure that the database really works in WAL mode with
// foreign keys on: a file system without shared memory silently falls back to
// another journal mode, and the server must not run like that.
func checkPragmas(ctx context.Context, conn *sql.DB) error {
	var mode string
	if err := conn.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		return fmt.Errorf("read journal_mode: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("db: journal_mode is %q, WAL is required (is the data directory on a network drive?)", mode)
	}
	var fk int
	if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		return fmt.Errorf("read foreign_keys: %w", err)
	}
	if fk != 1 {
		return errors.New("db: foreign keys are not enabled")
	}
	return nil
}

// fileURI turns a file path into the URI that SQLite understands, escaping
// the characters that would end the path or start the query.
func fileURI(path string) string {
	p := strings.ReplaceAll(path, `\`, "/")
	if len(p) >= 2 && p[1] == ':' {
		p = "/" + p // C:/dir -> /C:/dir, as in file:///C:/dir
	}
	u := url.URL{Scheme: "file", Path: p}
	// Opaque form "file:/C:/dir/x.db" keeps the path as it is.
	return "file:" + u.EscapedPath()
}

// Close closes both pools. It is safe to call it twice.
func (d *DB) Close() error {
	var errs []error
	if d.read != nil {
		errs = append(errs, d.read.Close())
	}
	if d.write != nil {
		errs = append(errs, d.write.Close())
	}
	return errors.Join(errs...)
}

// Read returns the pool of read-only connections. Never write through it.
// The context parameter is part of the contract of 02 §8.2 and is not used.
func (d *DB) Read(_ context.Context) *sql.DB {
	return d.read
}

// WriteTx runs fn in a write transaction (BEGIN IMMEDIATE). Writers are
// serialized: there is one write connection. The transaction is committed
// when fn returns nil and rolled back when it returns an error or panics
// (the panic goes on). The error of fn is returned as it is, so that callers
// can test it with errors.Is and errors.As.
func (d *DB) WriteTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := d.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin a write transaction: %w", err)
	}
	done := false
	defer func() {
		if done {
			return
		}
		// fn returned an error or panicked: the changes must not stay.
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			d.log.Error("rollback failed", "error", rbErr)
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit a write transaction: %w", err)
	}
	done = true
	d.hooksMu.Lock()
	hooks := append([]func(){}, d.hooks...)
	d.hooksMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
	return nil
}

// Checkpoint moves the write-ahead log into the database file and truncates it.
func (d *DB) Checkpoint(ctx context.Context) error {
	var busy, logFrames, checkpointed int
	if err := d.write.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("wal checkpoint: %w", err)
	}
	if busy != 0 {
		// A reader holds the log: the next checkpoint will get it.
		d.log.Debug("wal checkpoint was blocked by a reader")
	}
	return nil
}

// RunCheckpoints runs Checkpoint every interval (an hour in the server)
// until ctx ends. It blocks; start it in a goroutine.
func (d *DB) RunCheckpoints(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := d.Checkpoint(ctx); err != nil && ctx.Err() == nil {
				d.log.Error("wal checkpoint failed", "error", err)
			}
		}
	}
}
