// Package store is agent.db: servers, workspaces and settings (docs/plan/04-agent.md §2.1).
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strconv"
	"strings"

	_ "modernc.org/sqlite" // the driver "sqlite"

	"avcs/internal/clock"
	"avcs/internal/server/db"
	"avcs/pkg/rpcproto"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const pragmas = "_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(10000)"

// Store is the open agent.db. One connection serves it: the agent writes
// rarely, and one connection keeps the transactions simple.
type Store struct {
	db  *sql.DB
	clk clock.Clock
}

// Open opens (and creates) the database file and applies the migrations.
func Open(ctx context.Context, path string, clk clock.Clock) (*Store, error) {
	conn, err := sql.Open("sqlite", fileURI(path)+"?"+pragmas)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	conn.SetMaxOpenConns(1)
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		_ = conn.Close() // the first error is reported
		return nil, err
	}
	if err := db.Migrate(ctx, conn, sub, clk); err != nil {
		_ = conn.Close() // the first error is reported
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	return &Store{db: conn, clk: clk}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB gives the connection to the packages of the agent that own other tables.
func (s *Store) DB() *sql.DB { return s.db }

func fileURI(path string) string {
	p := strings.ReplaceAll(path, `\`, "/")
	if len(p) >= 2 && p[1] == ':' {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	return "file:" + u.EscapedPath()
}

// ValidationError is a setting that is out of range.
type ValidationError struct{ Field, Reason string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Reason }

// Settings returns the settings; a key that was never set has its default.
func (s *Store) Settings(ctx context.Context) (rpcproto.Settings, error) {
	out := rpcproto.DefaultSettings()
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return out, fmt.Errorf("read settings: %w", err)
	}
	defer func() { _ = rows.Close() }() // a read-only cursor: Err reports failures
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return out, fmt.Errorf("scan a setting: %w", err)
		}
		if err := apply(&out, k, v); err != nil {
			// A value that does not parse is ignored: the default stays (the file may come from another version).
			continue
		}
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("read settings: %w", err)
	}
	return out, nil
}

func apply(s *rpcproto.Settings, k, v string) error {
	switch k {
	case "autostart", "notifications":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return err
		}
		if k == "autostart" {
			s.Autostart = b
		} else {
			s.Notifications = b
		}
		return nil
	case "transfer_parallelism", "bandwidth_limit_mbps", "full_rescan_minutes":
		n, err := strconv.Atoi(v)
		if err != nil {
			return err // the default stays
		}
		switch k {
		case "transfer_parallelism":
			s.TransferParallel = n
		case "bandwidth_limit_mbps":
			s.BandwidthLimitMbps = n
		default:
			s.FullRescanMinutes = n
		}
		return nil
	}
	return errors.New("unknown setting")
}

// Ranges of the settings (04 §2.1).
const (
	minParallel, maxParallel = 1, 32
	minRescan, maxRescan     = 1, 120
)

// Validate checks the ranges of the settings.
func Validate(s rpcproto.Settings) error {
	switch {
	case s.TransferParallel < minParallel || s.TransferParallel > maxParallel:
		return &ValidationError{"transfer_parallelism", "от 1 до 32"}
	case s.BandwidthLimitMbps < 0:
		return &ValidationError{"bandwidth_limit_mbps", "не меньше 0 (0 — без ограничения)"}
	case s.FullRescanMinutes < minRescan || s.FullRescanMinutes > maxRescan:
		return &ValidationError{"full_rescan_minutes", "от 1 до 120"}
	}
	return nil
}

// Patch applies the set fields of p, stores the result and returns the settings.
// Nothing is stored when a value is out of range.
func (s *Store) Patch(ctx context.Context, p rpcproto.SettingsPatch) (rpcproto.Settings, error) {
	cur, err := s.Settings(ctx)
	if err != nil {
		return cur, err
	}
	if p.Autostart != nil {
		cur.Autostart = *p.Autostart
	}
	if p.TransferParallel != nil {
		cur.TransferParallel = *p.TransferParallel
	}
	if p.BandwidthLimitMbps != nil {
		cur.BandwidthLimitMbps = *p.BandwidthLimitMbps
	}
	if p.FullRescanMinutes != nil {
		cur.FullRescanMinutes = *p.FullRescanMinutes
	}
	if p.Notifications != nil {
		cur.Notifications = *p.Notifications
	}
	if err := Validate(cur); err != nil {
		return cur, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return cur, fmt.Errorf("begin: %w", err)
	}
	for k, v := range map[string]string{
		"autostart":            strconv.FormatBool(cur.Autostart),
		"notifications":        strconv.FormatBool(cur.Notifications),
		"transfer_parallelism": strconv.Itoa(cur.TransferParallel),
		"bandwidth_limit_mbps": strconv.Itoa(cur.BandwidthLimitMbps),
		"full_rescan_minutes":  strconv.Itoa(cur.FullRescanMinutes),
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			_ = tx.Rollback() // the first error is reported
			return cur, fmt.Errorf("store setting %s: %w", k, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return cur, fmt.Errorf("commit settings: %w", err)
	}
	return cur, nil
}
