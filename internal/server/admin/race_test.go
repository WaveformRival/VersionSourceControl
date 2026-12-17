package admin

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/chunks"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

type raceEnv struct {
	clk  *clock.Fake
	db   *db.DB
	cs   *chunks.Store
	svc  *Service
	repo chunks.Repo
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
	cfg := config.Default()
	e := &raceEnv{clk: clk, db: d, cs: cs, svc: New(Options{DB: d, Clock: clk, Config: &cfg, Chunks: cs})}
	e.repo = e.addRepo(t, 1)
	return e
}

func (e *raceEnv) addRepo(t *testing.T, id int64) chunks.Repo {
	t.Helper()
	r := chunks.Repo{ID: id, UUID: "repo-" + string(rune('0'+id))}
	require.NoError(t, e.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(),
			`INSERT INTO repos (id, uuid, name, name_key, description, default_branch, settings_json, next_commit_id, archived, created_by, created_at)
			 VALUES (?, ?, ?, ?, '', 'main', '{}', 1, 0, NULL, 'x')`, r.ID, r.UUID, r.UUID, r.UUID)
		return err
	}))
	return r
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

func (e *raceEnv) put(t *testing.T, r chunks.Repo, c chunk) {
	t.Helper()
	_, err := e.cs.Put(t.Context(), r, c.h, c.code, c.raw, c.stored)
	require.NoError(t, err)
}

// plant puts the file of a chunk in place without its row: an upload that has
// renamed the file and not yet inserted the row.
func (e *raceEnv) plant(t *testing.T, r chunks.Repo, c chunk) string {
	t.Helper()
	p := e.cs.Path(r.UUID, c.h)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
	require.NoError(t, os.WriteFile(p, c.stored, 0o600))
	return p
}

// S26 (K1): chunks uploaded while fsck walks objects/ are not extra files, in
// a repository created during the walk too; a real extra file still goes.
func TestFsckFixRacesUpload(t *testing.T) {
	for _, fix := range []bool{false, true} {
		t.Run(map[bool]string{false: "report", true: "fix"}[fix], func(t *testing.T) {
			e := newRaceEnv(t)
			e.put(t, e.repo, newChunk("a committed chunk"))
			a, b := newChunk("uploaded during the walk"), newChunk("uploaded to a new repository")
			pa := e.plant(t, e.repo, a)
			newRepo := chunks.Repo{ID: 2, UUID: "repo-2"}
			pb := e.plant(t, newRepo, b)
			lone := newChunk("a file without a row")
			stray := e.plant(t, e.repo, lone)

			e.svc.afterWalk = func() {
				e.put(t, e.repo, a)
				e.addRepo(t, 2)
				e.put(t, newRepo, b)
			}
			res, err := e.svc.Fsck(t.Context(), FsckOptions{Fix: fix})
			require.FileExists(t, pa)
			require.FileExists(t, pb)
			require.EqualValues(t, 1, res["extra_files"], res)
			x := lone.h.String()
			require.Equal(t, []string{"repo-1/" + x[:2] + "/" + x[2:4] + "/" + x}, res["extra_files_list"])
			if fix {
				require.NoError(t, err)
				require.EqualValues(t, 1, res["extra_files_removed"])
				require.NoFileExists(t, stray)
			} else {
				require.ErrorIs(t, err, ErrProblems)
				require.FileExists(t, stray)
			}

			if fix {
				e.svc.afterWalk = nil
				res, err = e.svc.Fsck(t.Context(), FsckOptions{Deep: true})
				require.NoError(t, err, res)
				require.EqualValues(t, 3, res["chunks_checked"])
			}
		})
	}
}

// GC keeps the file of a chunk whose row came back after the rows were
// deleted, and removes the file of one that stays deleted.
func TestGCKeepsAChunkUploadedAgain(t *testing.T) {
	e := newRaceEnv(t)
	x, y := newChunk("uploaded again"), newChunk("stays deleted")
	e.put(t, e.repo, x)
	e.put(t, e.repo, y)
	e.clk.Advance(OrphanChunkAge + time.Hour)
	cut := e.clk.Now().Add(-OrphanChunkAge)
	batch, err := e.svc.orphanChunks(t.Context(), cut)
	require.NoError(t, err)
	require.Len(t, batch, 2)
	gone, err := e.svc.deleteChunkRows(t.Context(), batch, cut)
	require.NoError(t, err)
	require.Len(t, gone, 2)

	e.put(t, e.repo, x)
	n, freed, fileErrors, err := e.svc.removeChunkFiles(t.Context(), gone)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.EqualValues(t, len(y.stored), freed)
	require.Zero(t, fileErrors)
	require.FileExists(t, e.cs.Path(e.repo.UUID, x.h))
	require.NoFileExists(t, e.cs.Path(e.repo.UUID, y.h))
}
