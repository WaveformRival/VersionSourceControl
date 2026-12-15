package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/db"
)

// rawPool opens a plain connection pool for the runner tests.
func rawPool(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", db.FileURI(filepath.Join(t.TempDir(), "m.db"))+"?_pragma=foreign_keys(ON)")
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func fsOf(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, body := range files {
		m[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return m
}

func tableExists(t *testing.T, conn *sql.DB, name string) bool {
	t.Helper()
	var n int
	require.NoError(t, conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n))
	return n == 1
}

func TestMigrateAppliesInOrderOnceAndRecordsEach(t *testing.T) {
	conn := rawPool(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	files := fsOf(map[string]string{
		"0002_second.sql": `CREATE TABLE b (id INTEGER PRIMARY KEY, a_id INTEGER REFERENCES a(id));`,
		"0001_first.sql":  `CREATE TABLE a (id INTEGER PRIMARY KEY);`,
	})
	require.NoError(t, db.Migrate(ctx, conn, files, clk))
	require.True(t, tableExists(t, conn, "a"))
	require.True(t, tableExists(t, conn, "b"))

	// A third file is added later: only it is applied.
	clk.Advance(time.Hour)
	files["0003_third.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE c (id INTEGER PRIMARY KEY);`)}
	require.NoError(t, db.Migrate(ctx, conn, files, clk))
	require.NoError(t, db.Migrate(ctx, conn, files, clk), "a repeated run does nothing")

	rows, err := conn.Query(`SELECT version, applied_at FROM schema_migrations ORDER BY version`)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var got []string
	for rows.Next() {
		var v int
		var at string
		require.NoError(t, rows.Scan(&v, &at))
		got = append(got, at)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{
		"2026-01-02T03:04:05.000000000Z", "2026-01-02T03:04:05.000000000Z", "2026-01-02T04:04:05.000000000Z",
	}, got)
}

func TestFailedMigrationLeavesNothingBehind(t *testing.T) {
	conn := rawPool(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Now())
	files := fsOf(map[string]string{
		"0001_ok.sql":  `CREATE TABLE a (id INTEGER PRIMARY KEY);`,
		"0002_bad.sql": `CREATE TABLE b (id INTEGER PRIMARY KEY); INSERT INTO no_such_table VALUES (1);`,
	})
	err := db.Migrate(ctx, conn, files, clk)
	require.ErrorContains(t, err, "0002_bad.sql")
	require.True(t, tableExists(t, conn, "a"), "the earlier migration stays")
	require.False(t, tableExists(t, conn, "b"), "the failed one is rolled back as a whole")

	var version int
	require.NoError(t, conn.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version))
	require.Equal(t, 1, version)

	// Fixed file: the next run applies it.
	files["0002_bad.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE b (id INTEGER PRIMARY KEY);`)}
	require.NoError(t, db.Migrate(ctx, conn, files, clk))
	require.True(t, tableExists(t, conn, "b"))
}

func TestNewerDatabaseIsRefused(t *testing.T) {
	conn := rawPool(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Now())
	newer := fsOf(map[string]string{
		"0001_a.sql": `CREATE TABLE a (id INTEGER PRIMARY KEY);`,
		"0002_b.sql": `CREATE TABLE b (id INTEGER PRIMARY KEY);`,
	})
	require.NoError(t, db.Migrate(ctx, conn, newer, clk))

	older := fsOf(map[string]string{"0001_a.sql": `CREATE TABLE a (id INTEGER PRIMARY KEY);`})
	err := db.Migrate(ctx, conn, older, clk)
	require.ErrorIs(t, err, db.ErrDatabaseNewer)
	require.ErrorContains(t, err, "2")
}

func TestBadMigrationFiles(t *testing.T) {
	cases := map[string]map[string]string{
		"bad name":      {"init.sql": `SELECT 1;`},
		"upper case":    {"0001_Init.sql": `SELECT 1;`},
		"zero version":  {"0000_zero.sql": `SELECT 1;`},
		"gap":           {"0001_a.sql": `SELECT 1;`, "0003_c.sql": `SELECT 1;`},
		"starts from 2": {"0002_b.sql": `SELECT 1;`},
		"duplicate":     {"0001_a.sql": `SELECT 1;`, "0001_b.sql": `SELECT 1;`},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			require.Error(t, db.Migrate(context.Background(), rawPool(t), fsOf(files), clock.NewFake(time.Now())))
		})
	}
}
