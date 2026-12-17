package httpapi_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/admin"
	"avcs/internal/server/audit"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

func (e *authEnv) runJob(t *testing.T, token string, kind api.JobKind) api.Job {
	t.Helper()
	r := e.call(t, "POST", "/api/v1/admin/jobs", token, api.CreateJobRequest{Kind: kind})
	require.Equal(t, 202, r.StatusCode, string(r.body))
	var j api.Job
	require.NoError(t, json.Unmarshal(r.body, &j))
	require.Equal(t, api.JobRunning, j.Status)
	e.admin.Wait()
	r = e.call(t, "GET", "/api/v1/admin/jobs/"+itoa(j.ID), token, nil)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	require.NoError(t, json.Unmarshal(r.body, &j))
	return j
}

func (e *authEnv) chunkCount(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT COUNT(*) FROM chunks`).Scan(&n))
	return n
}

func (e *authEnv) repoUUID(t *testing.T) string {
	t.Helper()
	var u string
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT uuid FROM repos WHERE name = 'villa'`).Scan(&u))
	return u
}

// num reads a number of a result: int64 straight from a runner, float64 after JSON.
func num(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}

// S21: GC with the fake clock.
func TestGCS21(t *testing.T) {
	e := newRepoEnv(t)
	w, root := e.tokens["writer"], e.tokens["root"]
	kept := e.file(t, w, "committed content")
	e.commit(t, w, addC("k.txt", kept))
	loose := e.file(t, w, "a blob that nobody commits")
	orphanRaw := []byte("an orphan chunk")
	orphan := hash.Sum(orphanRaw)
	stored, code := compress.Encode(orphanRaw)
	require.Contains(t, []int{200, 201}, e.putChunk(t, w, chunkBase+"/"+orphan.String(), code, len(orphanRaw), stored).StatusCode)
	uuid := e.repoUUID(t)
	require.Equal(t, 3, e.chunkCount(t))

	// A fresh state: nothing is old enough.
	j := e.runJob(t, root, api.JobGC)
	require.Equal(t, api.JobSucceeded, j.Status, j.Result)
	require.Zero(t, num(j.Result["chunks_deleted"]))
	require.Zero(t, num(j.Result["blobs_deleted"]))

	// A day and an hour: the orphan chunk goes, the chunk of the loose blob stays.
	e.clk.Advance(25 * time.Hour)
	j = e.runJob(t, root, api.JobGC)
	require.Equal(t, int64(1), num(j.Result["chunks_deleted"]), j.Result)
	require.Equal(t, int64(len(stored)), num(j.Result["bytes_freed"]))
	require.NoFileExists(t, e.chunks.Path(uuid, orphan))
	require.Equal(t, 2, e.chunkCount(t))

	// Eight days: the loose blob and its chunk go, the committed data stays.
	e.clk.Advance(7 * 24 * time.Hour)
	j = e.runJob(t, root, api.JobGC)
	require.Equal(t, int64(1), num(j.Result["blobs_deleted"]), j.Result)
	require.Equal(t, int64(1), num(j.Result["chunks_deleted"]), j.Result)
	require.Positive(t, num(j.Result["events_deleted"]), "the events are older than the retention")
	require.NoFileExists(t, e.chunks.Path(uuid, loose.Chunks[0].Hash))
	require.FileExists(t, e.chunks.Path(uuid, kept.Chunks[0].Hash))
	require.Equal(t, 1, e.chunkCount(t))

	// The committed file is still readable, and fsck is clean.
	hdr, files := e.snapshot(t, w, "")
	require.NotZero(t, hdr.CommitID)
	require.Len(t, files, 1)
	res, err := e.admin.Fsck(t.Context(), admin.FsckOptions{Deep: true})
	require.NoError(t, err)
	require.Equal(t, int64(1), num(res["chunks_checked"]))

	// The start of each job is in the audit log, with the administrator.
	last, _ := e.latest(t, root)
	require.Equal(t, audit.JobStart, last.Action)
	require.Equal(t, "root", last.User.Login)
	require.Equal(t, "gc", last.Details["kind"])
}

func TestGCKeepsARegisteredBlobAndOldRows(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	// the tokens and the login attempts: old ones go, fresh ones stay
	require.NoError(t, e.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
		old := e.clk.Now().Add(-40 * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000000000Z")
		if _, err := tx.Exec(`INSERT INTO login_attempts (login_key, ip, success, at) VALUES ('x', '1.1.1.1', 0, ?), ('y', '1.1.1.1', 0, ?)`,
			old, e.clk.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO tokens (user_id, token_hash, device_name, created_at, last_used_at, expires_at)
			VALUES (1, x'01', 'd', ?, ?, ?)`, old, old, old)
		return err
	}))
	e.file(t, w, "x")
	j := e.runJob(t, e.tokens["root"], api.JobGC)
	require.Equal(t, int64(1), num(j.Result["login_attempts_deleted"]))
	require.Equal(t, int64(1), num(j.Result["tokens_deleted"]))
	require.Zero(t, num(j.Result["blobs_deleted"]))
}

func TestFsck(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	a := e.file(t, w, "alpha content")
	b := e.file(t, w, "bravo content")
	e.commit(t, w, addC("a.txt", a), addC("b.txt", b))
	uuid := e.repoUUID(t)

	res, err := e.admin.Fsck(t.Context(), admin.FsckOptions{Deep: true})
	require.NoError(t, err)
	require.Equal(t, int64(2), num(res["chunks_checked"]))
	require.Empty(t, res["missing"])

	// A replaced chunk of the same length: only --deep sees it.
	pa := e.chunks.Path(uuid, a.Chunks[0].Hash)
	orig, err := os.ReadFile(pa)
	require.NoError(t, err)
	forged := append([]byte(nil), orig...)
	forged[len(forged)-1] ^= 0xff
	require.NoError(t, os.WriteFile(pa, forged, 0o600))
	_, err = e.admin.Fsck(t.Context(), admin.FsckOptions{})
	require.NoError(t, err, "a shallow check looks at the size only")
	res, err = e.admin.Fsck(t.Context(), admin.FsckOptions{Deep: true})
	require.ErrorIs(t, err, admin.ErrProblems)
	require.Equal(t, []string{uuid + "/" + a.Chunks[0].Hash.String()}, res["corrupt"])
	require.NoError(t, os.WriteFile(pa, orig, 0o600))

	// A missing file.
	pb := e.chunks.Path(uuid, b.Chunks[0].Hash)
	require.NoError(t, os.Rename(pb, pb+".moved"))
	res, err = e.admin.Fsck(t.Context(), admin.FsckOptions{})
	require.ErrorIs(t, err, admin.ErrProblems)
	require.Equal(t, []string{uuid + "/" + b.Chunks[0].Hash.String()}, res["missing"])
	require.NoError(t, os.Rename(pb+".moved", pb))

	// Extra files: reported, and removed only with --fix.
	stray := filepath.Join(e.objects, uuid, "ab", "cd", "ffff")
	require.NoError(t, os.MkdirAll(filepath.Dir(stray), 0o750))
	require.NoError(t, os.WriteFile(stray, []byte("x"), 0o600))
	alien := filepath.Join(e.objects, "deleted-repo", "00", "00", "0000")
	require.NoError(t, os.MkdirAll(filepath.Dir(alien), 0o750))
	require.NoError(t, os.WriteFile(alien, []byte("x"), 0o600))
	res, err = e.admin.Fsck(t.Context(), admin.FsckOptions{})
	require.ErrorIs(t, err, admin.ErrProblems)
	require.Equal(t, int64(2), num(res["extra_files"]))
	require.FileExists(t, stray)

	res, err = e.admin.Fsck(t.Context(), admin.FsckOptions{Fix: true})
	require.NoError(t, err)
	require.Equal(t, int64(2), num(res["extra_files_removed"]))
	require.NoFileExists(t, stray)
	require.NoFileExists(t, alien)
	require.FileExists(t, pa)
	require.FileExists(t, pb)
	_, err = e.admin.Fsck(t.Context(), admin.FsckOptions{Deep: true})
	require.NoError(t, err)
}

func TestFsckJobFailsWithProblems(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	a := e.file(t, w, "alpha")
	require.NoError(t, os.Remove(e.chunks.Path(e.repoUUID(t), a.Chunks[0].Hash)))
	j := e.runJob(t, e.tokens["root"], api.JobFsck)
	require.Equal(t, api.JobFailed, j.Status)
	require.Len(t, j.Result["missing"], 1)
	require.NotNil(t, j.FinishedAt)
	require.Equal(t, "root", j.StartedBy.Login)
}

func TestJobsRules(t *testing.T) {
	e := newRepoEnv(t)
	root, w := e.tokens["root"], e.tokens["writer"]
	post := func(token string, kind api.JobKind) reply {
		return e.call(t, "POST", "/api/v1/admin/jobs", token, api.CreateJobRequest{Kind: kind})
	}
	t.Run("rights", func(t *testing.T) {
		wantError(t, post(w, api.JobGC), apierr.Forbidden)
		wantError(t, post("", api.JobGC), apierr.Unauthenticated)
		for _, p := range []string{"/api/v1/admin/status", "/api/v1/admin/jobs", "/api/v1/admin/jobs/1"} {
			wantError(t, e.call(t, "GET", p, w, nil), apierr.Forbidden)
		}
	})
	t.Run("kinds", func(t *testing.T) {
		wantError(t, post(root, "defrag"), apierr.ValidationFailed)
		wantError(t, post(root, api.JobBackup), apierr.ValidationFailed) // backup.dest is not set
		e.cfg.Storage.DataDir = t.TempDir()
		e.cfg.Backup.Dest = filepath.Join(t.TempDir(), "backup")
		require.Equal(t, 202, post(root, api.JobBackup).StatusCode)
		e.admin.Wait()
		e.cfg.Backup.Dest = ""
	})
	t.Run("one job at a time", func(t *testing.T) {
		require.NoError(t, e.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO jobs (kind, status, started_at) VALUES ('backup', 'running', ?)`, "2026-01-01T00:00:00.000000000Z")
			return err
		}))
		err := errorOf(t, post(root, api.JobGC), apierr.JobRunning)
		var d struct {
			Job api.Job `json:"job"`
		}
		raw, jerr := json.Marshal(err.Details)
		require.NoError(t, jerr)
		require.NoError(t, json.Unmarshal(raw, &d))
		require.Equal(t, api.JobBackup, d.Job.Kind)

		st := e.call(t, "GET", "/api/v1/admin/status", root, nil)
		var status api.AdminStatus
		require.NoError(t, json.Unmarshal(st.body, &status))
		require.Len(t, status.JobsRunning, 1)

		// a restart marks it failed and frees the slot
		require.NoError(t, e.admin.Recover(t.Context()))
		j := e.runJob(t, root, api.JobGC)
		require.Equal(t, api.JobSucceeded, j.Status)
		r := e.call(t, "GET", "/api/v1/admin/jobs", root, nil)
		var list api.JobsResponse
		require.NoError(t, json.Unmarshal(r.body, &list))
		require.Len(t, list.Jobs, 3) // the backup of "kinds", the interrupted one and the gc
		require.Equal(t, api.JobGC, list.Jobs[0].Kind, "the newest first")
		require.Equal(t, api.JobFailed, list.Jobs[1].Status)
		require.Contains(t, list.Jobs[1].Result["error"], "остановкой")
		require.Nil(t, list.Jobs[1].StartedBy)
	})
	t.Run("list and get", func(t *testing.T) {
		require.Equal(t, 200, e.call(t, "GET", "/api/v1/admin/jobs?limit=1", root, nil).StatusCode)
		wantError(t, e.call(t, "GET", "/api/v1/admin/jobs?limit=101", root, nil), apierr.ValidationFailed)
	})
	t.Run("get unknown", func(t *testing.T) {
		wantError(t, e.call(t, "GET", "/api/v1/admin/jobs/999", root, nil), apierr.NotFound)
		wantError(t, e.call(t, "GET", "/api/v1/admin/jobs/abc", root, nil), apierr.NotFound)
	})
}

func TestAdminStatus(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	e.cfg.Storage.DataDir = t.TempDir() // an existing folder for the disk figures
	e.commit(t, w, addC("a.txt", e.file(t, w, "alpha")))
	r := e.call(t, "GET", "/api/v1/admin/status", e.tokens["root"], nil)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var st api.AdminStatus
	require.NoError(t, json.Unmarshal(r.body, &st))
	require.Equal(t, "1.0.0-test", st.Version)
	require.Equal(t, e.cfg.Storage.DataDir, st.DataDir)
	require.Equal(t, int64(6), st.Users) // root, reader, writer, maint, stranger, spare
	require.Positive(t, st.ObjectsBytes)
	require.Positive(t, st.DiskTotalBytes)
	require.Equal(t, e.cfg.Backup.Dest != "", st.BackupEnabled)
	require.Positive(t, st.DiskFreeBytes)
	require.Len(t, st.Repos, 2)
	require.Equal(t, "other", st.Repos[0].Name)
	require.Equal(t, "villa", st.Repos[1].Name)
	require.Equal(t, int64(1), st.Repos[1].CommitCount)
	require.Positive(t, st.Repos[1].StorageBytes)
	require.Empty(t, st.JobsRunning)
	e.clk.Advance(90 * time.Second)
	r = e.call(t, "GET", "/api/v1/admin/status", e.tokens["root"], nil)
	require.NoError(t, json.Unmarshal(r.body, &st))
	require.Equal(t, int64(90), st.UptimeSec)
}
