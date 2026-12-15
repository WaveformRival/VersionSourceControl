package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"

	"avcs/internal/clock"
)

// migrationName matches the files NNNN_name.sql.
var migrationName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

// ErrDatabaseNewer is returned when the database was migrated by a newer
// server: running an older one on it could damage the data.
var ErrDatabaseNewer = errors.New("db: the database was created by a newer version of the server")

type migration struct {
	version int
	name    string
	sql     string
}

// loadMigrations reads and orders the migration files. Versions must be
// unique and consecutive from 1.
func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var list []migration
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migration file %q does not match NNNN_name.sql", e.Name())
		}
		version, err := strconv.Atoi(m[1])
		if err != nil || version < 1 {
			return nil, fmt.Errorf("migration file %q has a bad version", e.Name())
		}
		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", e.Name(), err)
		}
		list = append(list, migration{version: version, name: e.Name(), sql: string(body)})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].version < list[j].version })
	for i, m := range list {
		if m.version != i+1 {
			return nil, fmt.Errorf("migration versions must be consecutive from 1: found %s at position %d", m.name, i+1)
		}
	}
	return list, nil
}

// Migrate applies the missing migrations in ascending order, each in its own
// transaction, and records them in schema_migrations. It does nothing when
// the database is up to date. It uses the connection pool of conn, which
// must be the write pool.
func Migrate(ctx context.Context, conn *sql.DB, fsys fs.FS, clk clock.Clock) error {
	list, err := loadMigrations(fsys)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	var current sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("read the schema version: %w", err)
	}
	if int(current.Int64) > len(list) {
		return fmt.Errorf("%w (schema version %d, this server knows %d)", ErrDatabaseNewer, current.Int64, len(list))
	}

	for _, m := range list[current.Int64:] {
		if err := apply(ctx, conn, m, clk); err != nil {
			return err
		}
	}
	return nil
}

func apply(ctx context.Context, conn *sql.DB, m migration, clk clock.Clock) (err error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", m.name, err)
	}
	defer func() {
		if err != nil {
			// The migration failed: nothing of it stays. The rollback error adds nothing to the first one.
			_ = tx.Rollback()
		}
	}()
	if _, err = tx.ExecContext(ctx, m.sql); err != nil {
		return fmt.Errorf("apply migration %s: %w", m.name, err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
		m.version, clk.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")); err != nil {
		return fmt.Errorf("record migration %s: %w", m.name, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", m.name, err)
	}
	return nil
}
