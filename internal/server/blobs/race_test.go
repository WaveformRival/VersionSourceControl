package blobs_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/admin"
	"avcs/internal/server/blobs"
	"avcs/internal/server/chunks"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

type raceEnv struct {
	clk   *clock.Fake
	db    *db.DB
	cs    *chunks.Store
	blobs *blobs.Service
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
			 VALUES (1, 'race', 'race', 'race', '', 'main', '{"max_file_size_mb":51200}', 1, 0, NULL, 'x')`)
		return err
	}))
	cfg := config.Default()
	return &raceEnv{clk: clk, db: d, cs: cs, blobs: blobs.New(d, clk, cs),
		admin: admin.New(admin.Options{DB: d, Clock: clk, Config: &cfg, Chunks: cs}), repo: chunks.Repo{ID: 1, UUID: "race"}}
}

// put stores the content as one chunk and returns the blob made of it.
func (e *raceEnv) put(t *testing.T, content string) api.Blob {
	t.Helper()
	raw := []byte(content)
	h := hash.Sum(raw)
	stored, code := compress.Encode(raw)
	_, err := e.cs.Put(t.Context(), e.repo, h, code, len(raw), stored)
	require.NoError(t, err)
	return api.Blob{Hash: h, Size: int64(len(raw)), Chunks: []api.BlobChunk{{Hash: h, Size: int64(len(raw))}}}
}

func (e *raceEnv) count(t *testing.T, table string) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+table).Scan(&n))
	return n
}

// wantCode checks the code of the error and returns its details.
func wantCode(t *testing.T, err error, code apierr.Code) map[string]any {
	t.Helper()
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "want %s, got %v", code, err)
	require.Equal(t, code, ae.Code)
	return ae.Details
}

// S26: GC deletes a day-old chunk while a blob that uses it is registered
// (the agent repeats a commit that failed days ago). The blob is not made,
// and the agent uploads the chunk again.
func TestRegisterRacesGC(t *testing.T) {
	e := newRaceEnv(t)
	b := e.put(t, "the content of a commit that failed a day ago")
	e.clk.Advance(admin.OrphanChunkAge + time.Hour)

	ran := false
	blobs.SetBeforeInsert(e.blobs, func() {
		ran = true
		res, err := e.admin.GC(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 1, res["chunks_deleted"])
	})
	_, err := e.blobs.Register(t.Context(), e.repo, []api.Blob{b})
	require.True(t, ran)
	details := wantCode(t, err, apierr.ChunkMissing)
	require.Equal(t, api.List[hash.Hash]{b.Chunks[0].Hash}, details["chunks"])
	require.Zero(t, e.count(t, "blobs"), "no blob names a chunk that is gone")
	require.Zero(t, e.count(t, "blob_chunks"))

	blobs.SetBeforeInsert(e.blobs, nil)
	e.put(t, "the content of a commit that failed a day ago")
	resp, err := e.blobs.Register(t.Context(), e.repo, []api.Blob{b})
	require.NoError(t, err)
	require.Equal(t, api.List[hash.Hash]{b.Hash}, resp.Created)
}

// A chunk that repeats in the blob is named once.
func TestRegisterRacesGCWithARepeatedChunk(t *testing.T) {
	e := newRaceEnv(t)
	one := e.put(t, "a part that repeats")
	twice := strings.Repeat("a part that repeats", 2)
	b := api.Blob{Hash: hash.Sum([]byte(twice)), Size: int64(len(twice)), Chunks: []api.BlobChunk{one.Chunks[0], one.Chunks[0]}}
	e.clk.Advance(admin.OrphanChunkAge + time.Hour)
	blobs.SetBeforeInsert(e.blobs, func() {
		_, err := e.admin.GC(t.Context())
		require.NoError(t, err)
	})
	_, err := e.blobs.Register(t.Context(), e.repo, []api.Blob{b})
	details := wantCode(t, err, apierr.ChunkMissing)
	require.Equal(t, api.List[hash.Hash]{one.Chunks[0].Hash}, details["chunks"])
}

// The check of a registered blob reads its own rows by the primary key. With
// DISTINCT SQLite read every row of the repository through
// blob_chunks_by_chunk, and the first commit of the large project took 912 s
// instead of about 500.
func TestLostChunksUsesThePrimaryKey(t *testing.T) {
	e := newRaceEnv(t)
	rows, err := e.db.Read(t.Context()).QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+blobs.LostChunksQuery, 1, []byte{1})
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	text := strings.Join(plan, "\n")
	require.Contains(t, text, "SEARCH bc USING PRIMARY KEY (repo_id=? AND blob_hash=?)")
	require.NotContains(t, text, "blob_chunks_by_chunk")
}

// A chunk whose file is gone is CHUNK_MISSING, not INTERNAL, and the upload
// puts the file back.
func TestRegisterWithoutAChunkFile(t *testing.T) {
	e := newRaceEnv(t)
	b := e.put(t, "a chunk whose file is lost")
	require.NoError(t, os.Remove(e.cs.Path(e.repo.UUID, b.Chunks[0].Hash)))

	_, err := e.blobs.Register(t.Context(), e.repo, []api.Blob{b})
	wantCode(t, err, apierr.ChunkMissing)
	require.Zero(t, e.count(t, "blobs"))

	e.put(t, "a chunk whose file is lost")
	require.FileExists(t, e.cs.Path(e.repo.UUID, b.Chunks[0].Hash))
	_, err = e.blobs.Register(t.Context(), e.repo, []api.Blob{b})
	require.NoError(t, err)
}
