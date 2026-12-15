package db_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/db"
	"avcs/internal/server/migrations"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func openAt(t *testing.T, path string, clk clock.Clock) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), path, db.Options{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func openTemp(t *testing.T) (*db.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), db.FileName)
	return openAt(t, path, clock.NewFake(t0)), path
}

// planSchema returns the SQL block of 02 §8.
func planSchema(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "plan", "02-storage-model.md"))
	require.NoError(t, err)
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	i := strings.Index(text, "## 8. Схема БД сервера")
	require.GreaterOrEqual(t, i, 0)
	m := regexp.MustCompile("(?s)```sql\n(.*?)```").FindStringSubmatch(text[i:])
	require.NotNil(t, m)
	return m[1]
}

func names(t *testing.T, conn *sql.DB, kind string) []string {
	t.Helper()
	rows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = ? AND name NOT LIKE 'sqlite_%' ORDER BY name`, kind)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var out []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		out = append(out, n)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestNewDatabaseContainsEveryTableAndIndexOfThePlan(t *testing.T) {
	d, _ := openTemp(t)
	schema := planSchema(t)

	var wantTables, wantIndexes []string
	for _, m := range regexp.MustCompile(`CREATE TABLE (\w+)`).FindAllStringSubmatch(schema, -1) {
		wantTables = append(wantTables, m[1])
	}
	for _, m := range regexp.MustCompile(`CREATE (?:UNIQUE )?INDEX (\w+)`).FindAllStringSubmatch(schema, -1) {
		wantIndexes = append(wantIndexes, m[1])
	}
	require.Len(t, wantTables, 18, "02 §8 lists 18 tables")
	wantTables = append(wantTables, "schema_migrations")
	sort.Strings(wantTables)
	sort.Strings(wantIndexes)

	require.Equal(t, wantTables, names(t, d.Read(context.Background()), "table"))
	require.Equal(t, wantIndexes, names(t, d.Read(context.Background()), "index"))
}

func TestMigrationFileIsTheSchemaOfThePlan(t *testing.T) {
	raw, err := migrations.FS.ReadFile("0001_init.sql")
	require.NoError(t, err)
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	// The file starts with a comment of its own, then the block of the plan.
	body := text[strings.Index(text, "\n\n")+2:]
	require.Equal(t, planSchema(t), body)
}

func TestMigrationIsRecordedWithTheClockTime(t *testing.T) {
	d, _ := openTemp(t)
	var version int
	var at string
	require.NoError(t, d.Read(context.Background()).QueryRow(`SELECT version, applied_at FROM schema_migrations`).Scan(&version, &at))
	require.Equal(t, 1, version)
	require.Equal(t, "2026-12-15T10:00:00.000000000Z", at)
}

func TestReopenDoesNothing(t *testing.T) {
	clk := clock.NewFake(t0)
	path := filepath.Join(t.TempDir(), db.FileName)
	ctx := context.Background()

	d := openAt(t, path, clk)
	require.NoError(t, d.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('server_id', 'abc')`)
		return err
	}))
	before := names(t, d.Read(ctx), "table")
	var versionsBefore []string
	rows, err := d.Read(ctx).Query(`SELECT version || '@' || applied_at FROM schema_migrations`)
	require.NoError(t, err)
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		versionsBefore = append(versionsBefore, s)
	}
	require.NoError(t, rows.Close())
	require.NoError(t, d.Close())

	clk.Advance(48 * time.Hour)
	d2 := openAt(t, path, clk)
	var versionsAfter []string
	rows, err = d2.Read(ctx).Query(`SELECT version || '@' || applied_at FROM schema_migrations`)
	require.NoError(t, err)
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		versionsAfter = append(versionsAfter, s)
	}
	require.NoError(t, rows.Close())

	require.Equal(t, versionsBefore, versionsAfter, "no migration is applied or recorded again")
	require.Equal(t, before, names(t, d2.Read(ctx), "table"))
	var v string
	require.NoError(t, d2.Read(ctx).QueryRow(`SELECT value FROM server_meta WHERE key = 'server_id'`).Scan(&v))
	require.Equal(t, "abc", v, "the data stays")
}

// pragma reads a PRAGMA on every connection of a pool, holding all of them
// open at the same time so that each one is a new connection.
func pragmaOnAllConnections(t *testing.T, pool *sql.DB, maxConns int, pragma string) []string {
	t.Helper()
	ctx := context.Background()
	var conns []*sql.Conn
	var out []string
	for i := 0; i < maxConns; i++ {
		c, err := pool.Conn(ctx)
		require.NoError(t, err)
		conns = append(conns, c)
		var v string
		require.NoError(t, c.QueryRowContext(ctx, `PRAGMA `+pragma).Scan(&v))
		out = append(out, v)
	}
	for _, c := range conns {
		require.NoError(t, c.Close())
	}
	return out
}

func TestPragmasOfTheReadPool(t *testing.T) {
	d, _ := openTemp(t)
	pool := d.Read(context.Background())
	maxConns := runtime.NumCPU() * 2
	require.Equal(t, maxConns, pool.Stats().MaxOpenConnections)

	for pragma, want := range map[string]string{
		"journal_mode": "wal",
		"foreign_keys": "1",
		"synchronous":  "1", // NORMAL
		"busy_timeout": "10000",
		"query_only":   "0",
	} {
		for i, got := range pragmaOnAllConnections(t, pool, maxConns, pragma) {
			require.Equal(t, want, got, "PRAGMA %s on connection %d of the read pool", pragma, i)
		}
	}
}

func TestPragmasOfTheWritePool(t *testing.T) {
	d, _ := openTemp(t)
	ctx := context.Background()
	// The write pool is not exposed; read its pragmas inside a write transaction.
	got := map[string]string{}
	require.NoError(t, d.WriteTx(ctx, func(tx *sql.Tx) error {
		for _, p := range []string{"journal_mode", "foreign_keys", "synchronous", "busy_timeout"} {
			var v string
			if err := tx.QueryRow(`PRAGMA ` + p).Scan(&v); err != nil {
				return err
			}
			got[p] = v
		}
		return nil
	}))
	require.Equal(t, map[string]string{
		"journal_mode": "wal", "foreign_keys": "1", "synchronous": "1", "busy_timeout": "10000",
	}, got)
}

func TestReadPoolIsReadOnly(t *testing.T) {
	d, _ := openTemp(t)
	_, err := d.Read(context.Background()).Exec(`INSERT INTO server_meta(key, value) VALUES ('k', 'v')`)
	require.ErrorContains(t, err, "readonly")
}

func TestForeignKeysAreEnforced(t *testing.T) {
	d, _ := openTemp(t)
	err := d.WriteTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO repo_members(repo_id, user_id, role) VALUES (999, 999, 'reader')`)
		return err
	})
	require.ErrorContains(t, err, "FOREIGN KEY constraint failed")
}

func TestChecksOfTheSchemaAreEnforced(t *testing.T) {
	d, _ := openTemp(t)
	err := d.WriteTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO jobs(kind, status, started_at) VALUES ('format-disk', 'running', 'x')`)
		return err
	})
	require.ErrorContains(t, err, "CHECK constraint failed")
}

func count(t *testing.T, conn *sql.DB, table string) int {
	t.Helper()
	var n int
	require.NoError(t, conn.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&n))
	return n
}

func TestWriteTxCommits(t *testing.T) {
	d, _ := openTemp(t)
	ctx := context.Background()
	require.NoError(t, d.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('a', '1'), ('b', '2')`)
		return err
	}))
	require.Equal(t, 2, count(t, d.Read(ctx), "server_meta"))
}

func TestWriteTxRollsBackOnError(t *testing.T) {
	d, _ := openTemp(t)
	ctx := context.Background()
	boom := errors.New("boom")

	err := d.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('a', '1')`); err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom, "the error of the function is returned as it is")
	require.Equal(t, err, boom)
	require.Zero(t, count(t, d.Read(ctx), "server_meta"), "the insert is rolled back")

	// A failing statement in the middle undoes the statements before it.
	err = d.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('a', '1')`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('a', 'duplicate')`)
		return err
	})
	require.ErrorContains(t, err, "UNIQUE constraint failed")
	require.Zero(t, count(t, d.Read(ctx), "server_meta"))

	// The connection is usable afterwards.
	require.NoError(t, d.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('c', '3')`)
		return err
	}))
	require.Equal(t, 1, count(t, d.Read(ctx), "server_meta"))
}

func TestWriteTxRollsBackOnPanicAndRethrows(t *testing.T) {
	d, _ := openTemp(t)
	ctx := context.Background()
	require.PanicsWithValue(t, "oops", func() {
		_ = d.WriteTx(ctx, func(tx *sql.Tx) error {
			_, _ = tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('a', '1')`)
			panic("oops")
		})
	})
	require.Zero(t, count(t, d.Read(ctx), "server_meta"))
	// The write connection was given back: another transaction can start.
	require.NoError(t, d.WriteTx(ctx, func(*sql.Tx) error { return nil }))
}

func TestWriteTxesAreSerialized(t *testing.T) {
	d, _ := openTemp(t)
	ctx := context.Background()
	firstIn := make(chan struct{})
	release := make(chan struct{})
	secondIn := make(chan struct{})
	done := make(chan error, 2)

	go func() {
		done <- d.WriteTx(ctx, func(*sql.Tx) error {
			close(firstIn)
			<-release
			return nil
		})
	}()
	<-firstIn
	go func() {
		done <- d.WriteTx(ctx, func(*sql.Tx) error {
			close(secondIn)
			return nil
		})
	}()

	// The second transaction waits for the only write connection.
	require.Eventually(t, func() bool { return waitCount(d) >= 1 }, 5*time.Second, time.Millisecond)
	select {
	case <-secondIn:
		t.Fatal("the second write transaction started while the first was open")
	default:
	}
	close(release)
	<-secondIn
	require.NoError(t, <-done)
	require.NoError(t, <-done)
}

// waitCount reports how many callers had to wait for the write connection.
func waitCount(d *db.DB) int64 { return d.WriteStats().WaitCount }

func TestWriteTxTakesTheWriteLockAtOnce(t *testing.T) {
	// BEGIN IMMEDIATE: even before the first write, another connection cannot start a write.
	d, path := openTemp(t)
	other, err := sql.Open("sqlite", db.FileURI(path)+"?_pragma=busy_timeout(50)")
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	other.SetMaxOpenConns(1)

	err = d.WriteTx(context.Background(), func(*sql.Tx) error {
		_, err := other.Exec(`BEGIN IMMEDIATE`)
		require.Error(t, err, "the write lock must be held from the start of the transaction")
		require.ErrorContains(t, err, "locked")
		return nil
	})
	require.NoError(t, err)

	// After the commit the lock is free.
	_, err = other.Exec(`BEGIN IMMEDIATE`)
	require.NoError(t, err)
	_, err = other.Exec(`ROLLBACK`)
	require.NoError(t, err)
}

func TestReadersSeeOnlyCommittedDataAndDoNotWait(t *testing.T) {
	d, _ := openTemp(t)
	ctx := context.Background()
	inserted := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- d.WriteTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('a', '1')`); err != nil {
				return err
			}
			close(inserted)
			<-release
			return nil
		})
	}()
	<-inserted
	require.Zero(t, count(t, d.Read(ctx), "server_meta"), "an open transaction is invisible and does not block readers")
	close(release)
	require.NoError(t, <-done)
	require.Equal(t, 1, count(t, d.Read(ctx), "server_meta"))
}

func TestWriteTxHonorsTheContext(t *testing.T) {
	d, _ := openTemp(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, d.WriteTx(canceled, func(*sql.Tx) error { return nil }), context.Canceled)

	// Waiting for the busy write connection ends with the context.
	inside := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- d.WriteTx(context.Background(), func(*sql.Tx) error {
			close(inside)
			<-release
			return nil
		})
	}()
	<-inside
	ctx, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	require.ErrorIs(t, d.WriteTx(ctx, func(*sql.Tx) error { return nil }), context.DeadlineExceeded)
	close(release)
	require.NoError(t, <-done)
}

func TestOpenErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	_, err := db.Open(ctx, filepath.Join(dir, "no-such-dir", db.FileName), db.Options{Clock: clock.NewFake(t0)})
	require.Error(t, err, "the directory must exist")

	_, err = db.Open(ctx, filepath.Join(dir, "x.db"), db.Options{})
	require.ErrorContains(t, err, "Clock")

	garbage := filepath.Join(dir, "garbage.db")
	require.NoError(t, os.WriteFile(garbage, []byte(strings.Repeat("this is not a database ", 200)), 0o600))
	_, err = db.Open(ctx, garbage, db.Options{Clock: clock.NewFake(t0)})
	require.Error(t, err)

	// A directory in place of the file.
	_, err = db.Open(ctx, dir, db.Options{Clock: clock.NewFake(t0)})
	require.Error(t, err)
}

func TestPathsWithSpecialCharacters(t *testing.T) {
	for _, name := range []string{"with space", "hash#mark", "percent%20sign", "плюс ёлка", "a&b=c", "semi;colon", "plus+sign"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), name)
			require.NoError(t, os.Mkdir(dir, 0o750))
			path := filepath.Join(dir, db.FileName)
			clk := clock.NewFake(t0)

			d := openAt(t, path, clk)
			require.NoError(t, d.WriteTx(context.Background(), func(tx *sql.Tx) error {
				_, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('k', 'v')`)
				return err
			}))
			require.NoError(t, d.Close())

			_, err := os.Stat(path)
			require.NoError(t, err, "the file is where it was asked for")
			d2 := openAt(t, path, clk)
			require.Equal(t, 1, count(t, d2.Read(context.Background()), "server_meta"))
		})
	}
}

func TestCheckpointTruncatesTheLog(t *testing.T) {
	d, path := openTemp(t)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		require.NoError(t, d.WriteTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES (?, ?)`, "k"+string(rune('a'+i)), strings.Repeat("x", 4000))
			return err
		}))
	}
	walSize := func() int64 {
		st, err := os.Stat(path + "-wal")
		require.NoError(t, err)
		return st.Size()
	}
	require.Positive(t, walSize(), "the writes are in the log")
	require.NoError(t, d.Checkpoint(ctx))
	require.Zero(t, walSize(), "the checkpoint truncates the log")
	require.Equal(t, 20, count(t, d.Read(ctx), "server_meta"), "no data is lost")
}

func TestRunCheckpointsRunsPeriodicallyAndStops(t *testing.T) {
	d, path := openTemp(t)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		d.RunCheckpoints(ctx, 5*time.Millisecond)
		close(stopped)
	}()

	require.NoError(t, d.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO server_meta(key, value) VALUES ('k', ?)`, strings.Repeat("x", 4000))
		return err
	}))
	require.Eventually(t, func() bool {
		st, err := os.Stat(path + "-wal")
		return err == nil && st.Size() == 0
	}, 10*time.Second, 5*time.Millisecond, "the periodic checkpoint empties the log")

	cancel()
	<-stopped
}

func TestCloseTwice(t *testing.T) {
	d, _ := openTemp(t)
	require.NoError(t, d.Close())
	_ = d.Close() // the second call must not panic; closed pools report nothing harmful
}
