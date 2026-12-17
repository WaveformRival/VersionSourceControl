package chunks_test

import (
	"bytes"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/admin"
	"avcs/internal/server/chunks"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
)

type raceEnv struct {
	clk   *clock.Fake
	db    *db.DB
	cs    *chunks.Store
	admin *admin.Service
	repo  chunks.Repo
}

func newRaceEnv(t *testing.T) *raceEnv {
	t.Helper()
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	d, err := db.Open(t.Context(), filepath.Join(dir, db.FileName), db.Options{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	cs, err := chunks.New(chunks.Options{DB: d, Clock: clk, ObjectsDir: filepath.Join(dir, "objects"), TmpDir: filepath.Join(dir, "tmp")})
	require.NoError(t, err)
	require.NoError(t, d.WriteTx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(),
			`INSERT INTO repos (id, uuid, name, name_key, description, default_branch, settings_json, next_commit_id, archived, created_by, created_at)
			 VALUES (1, 'race', 'race', 'race', '', 'main', '{}', 1, 0, NULL, 'x')`)
		return err
	}))
	cfg := config.Default()
	return &raceEnv{clk: clk, db: d, cs: cs, admin: admin.New(admin.Options{DB: d, Clock: clk, Config: &cfg, Chunks: cs}),
		repo: chunks.Repo{ID: 1, UUID: "race"}}
}

type chunk struct {
	h      hash.Hash
	code   int
	raw    int
	stored []byte
}

func newChunk(content string) chunk {
	raw := []byte(content)
	stored, code := compress.Encode(raw)
	return chunk{h: hash.Sum(raw), code: code, raw: len(raw), stored: stored}
}

func (e *raceEnv) put(t *testing.T, c chunk) (bool, error) {
	t.Helper()
	return e.cs.Put(t.Context(), e.repo, c.h, c.code, c.raw, c.stored)
}

func (e *raceEnv) hasRow(t *testing.T, c chunk) bool {
	t.Helper()
	missing, err := e.cs.Missing(t.Context(), e.repo, []hash.Hash{c.h})
	require.NoError(t, err)
	return len(missing) == 0
}

// gcOnce makes the next insert of rows run GC first, as if GC removed the
// chunk between the write of its file and the insert of its row.
func (e *raceEnv) gcOnce(t *testing.T, deleted int64) {
	t.Helper()
	chunks.SetBeforeInsert(e.cs, func() {
		chunks.SetBeforeInsert(e.cs, nil)
		res, err := e.admin.GC(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, deleted, res["chunks_deleted"])
	})
}

func wantUnavailable(t *testing.T, err error) {
	t.Helper()
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "want UNAVAILABLE, got %v", err)
	require.Equal(t, apierr.Unavailable, ae.Code)
}

// S26: a day-old orphan chunk is uploaded again (its file was there, so it
// was not rewritten) while GC deletes it. No row stays without a file, the
// upload asks to be repeated, and the repeat stores the chunk.
func TestPutRacesGC(t *testing.T) {
	e := newRaceEnv(t)
	x := newChunk("a chunk of a commit that failed a day ago")
	created, err := e.put(t, x)
	require.NoError(t, err)
	require.True(t, created)
	e.clk.Advance(admin.OrphanChunkAge + time.Hour)

	e.gcOnce(t, 1)
	_, err = e.put(t, x)
	wantUnavailable(t, err)
	require.False(t, e.hasRow(t, x), "a row without its file")
	require.NoFileExists(t, e.cs.Path(e.repo.UUID, x.h))

	created, err = e.put(t, x)
	require.NoError(t, err)
	require.True(t, created)
	require.FileExists(t, e.cs.Path(e.repo.UUID, x.h))
}

// The same in batch-upload: the rows of the other chunks stay.
func TestPutFramesRacesGC(t *testing.T) {
	e := newRaceEnv(t)
	x, y := newChunk("an old orphan chunk"), newChunk("a new chunk")
	_, err := e.put(t, x)
	require.NoError(t, err)
	e.clk.Advance(admin.OrphanChunkAge + time.Hour)

	body := func() *bytes.Buffer {
		var buf bytes.Buffer
		w := frames.NewWriter(&buf)
		for _, c := range []chunk{x, y} {
			require.NoError(t, w.WriteFrame(c.h, c.code, c.raw, c.stored))
		}
		return &buf
	}
	e.gcOnce(t, 1)
	_, err = e.cs.PutFrames(t.Context(), e.repo, body())
	wantUnavailable(t, err)
	require.False(t, e.hasRow(t, x))
	require.True(t, e.hasRow(t, y))
	require.FileExists(t, e.cs.Path(e.repo.UUID, y.h))

	resp, err := e.cs.PutFrames(t.Context(), e.repo, body())
	require.NoError(t, err)
	require.Equal(t, 1, resp.Created)
	require.Equal(t, 1, resp.Existed)
	require.FileExists(t, e.cs.Path(e.repo.UUID, x.h))
}
