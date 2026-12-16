package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/admin"
	"avcs/internal/server/chunks"
	"avcs/internal/server/db"
	"avcs/internal/server/locks"
	"avcs/internal/server/trees"
	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

// postCommit sends a commit without testify: it runs in goroutines.
func (e *authEnv) postCommit(token string, changes ...api.CommitChange) (int, error) {
	data, err := json.Marshal(commitReq(changes...))
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.ts.URL+repoBase+"/commits", bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set(api.HeaderClient, clientHeader)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		return 0, err
	}
	if err := resp.Body.Close(); err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}

// copyDir copies a tree the way an administrator restores it with robocopy.
func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		data, err := os.ReadFile(path) //nolint:gosec // G304: a path of the test
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	}))
}

// S22: a backup while 50 commits run, then a restore into a new data_dir.
func TestBackupS22(t *testing.T) {
	e := newRepoEnv(t)
	w, root := e.tokens["writer"], e.tokens["root"]
	dataDir := filepath.Dir(e.objects)
	e.cfg.Storage.DataDir = dataDir
	e.cfg.Backup.Dest = filepath.Join(t.TempDir(), "backup")
	e.cfg.Backup.Keep = 2
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "tls"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "tls", "server.crt"), []byte("certificate"), 0o600))

	const n = 50
	blobs := make([]api.Blob, n)
	for i := range blobs {
		blobs[i] = e.file(t, w, fmt.Sprintf("content of file %d", i))
	}
	e.commit(t, w, addC("first.txt", e.file(t, w, "the first file")))

	start := make(chan struct{})
	statuses := make([]int, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range blobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			statuses[i], errs[i] = e.postCommit(w, addC(fmt.Sprintf("dir/f%02d.txt", i), blobs[i]))
		}()
	}
	close(start)
	j := e.runJob(t, root, api.JobBackup)
	wg.Wait()
	for i := range statuses {
		require.NoError(t, errs[i])
		require.Equal(t, http.StatusCreated, statuses[i], "commit %d", i)
	}
	require.Equal(t, api.JobSucceeded, j.Status, j.Result)
	require.Positive(t, num(j.Result["objects_copied"]))

	headNow, _ := e.snapshot(t, w, "")
	require.Equal(t, int64(n+1), headNow.CommitID)

	// What the administrator finds in the destination.
	dest := e.cfg.Backup.Dest
	dbName, ok := j.Result["db_file"].(string)
	require.True(t, ok)
	require.FileExists(t, filepath.Join(dest, "db", dbName))
	require.FileExists(t, filepath.Join(dest, "db", dbName[:len(dbName)-3]+".json"))
	require.FileExists(t, filepath.Join(dest, "tls", "server.crt"))

	// Restore (07 §5): the snapshot, the objects, tls; a new data_dir.
	restored := t.TempDir()
	data, err := os.ReadFile(filepath.Join(dest, "db", dbName)) //nolint:gosec // G304: a path of the test
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(restored, db.FileName), data, 0o600))
	copyDir(t, filepath.Join(dest, "objects"), filepath.Join(restored, "objects"))
	copyDir(t, filepath.Join(dest, "tls"), filepath.Join(restored, "tls"))

	ctx := t.Context()
	d2, err := db.Open(ctx, filepath.Join(restored, db.FileName), db.Options{Clock: e.clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d2.Close()) })
	store2, err := chunks.New(chunks.Options{
		DB: d2, Clock: e.clk, ObjectsDir: filepath.Join(restored, "objects"), TmpDir: filepath.Join(restored, "tmp"),
	})
	require.NoError(t, err)
	cfg2 := *e.cfg
	cfg2.Storage.DataDir = restored
	adm2 := admin.New(admin.Options{DB: d2, Clock: e.clk, Config: &cfg2, Chunks: store2})

	res, err := adm2.Fsck(ctx, admin.FsckOptions{Deep: true})
	require.NoError(t, err, res)

	// The head of the copy is not newer than the original, and its snapshot is complete.
	var repoID, head int64
	var repoUUID string
	require.NoError(t, d2.Read(ctx).QueryRowContext(ctx,
		`SELECT r.id, r.uuid, b.head_commit_id FROM repos r JOIN branches b ON b.repo_id = r.id WHERE r.name = 'villa' AND b.name = 'main'`).
		Scan(&repoID, &repoUUID, &head))
	require.LessOrEqual(t, head, headNow.CommitID)
	require.GreaterOrEqual(t, head, int64(1))
	var rootTree []byte
	require.NoError(t, d2.Read(ctx).QueryRowContext(ctx,
		`SELECT root_tree FROM commits WHERE repo_id = ? AND id = ?`, repoID, head).Scan(&rootTree))
	rootHash, err := locks.ToHash(rootTree)
	require.NoError(t, err)
	files := 0
	require.NoError(t, trees.New(d2, 0).Diff(ctx, d2.Read(ctx), repoID, hash.Hash{}, rootHash, func(en trees.DiffEntry) error {
		files++
		rows, err := d2.Read(ctx).QueryContext(ctx, `SELECT chunk_hash FROM blob_chunks WHERE repo_id = ? AND blob_hash = ?`, repoID, en.NewBlob[:])
		if err != nil {
			return err
		}
		defer func() { require.NoError(t, rows.Close()) }()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			ch, err := locks.ToHash(raw)
			if err != nil {
				return err
			}
			if _, err := os.Stat(store2.Path(repoUUID, ch)); err != nil {
				return fmt.Errorf("%s: %w", en.Path, err)
			}
		}
		return rows.Err()
	}))
	require.Equal(t, int(head), files, "every commit up to the head added one file")

	// A second backup is incremental, and only `keep` snapshots stay.
	e.clk.Advance(1e9)
	j2 := e.runJob(t, root, api.JobBackup)
	require.Equal(t, api.JobSucceeded, j2.Status, j2.Result)
	require.Zero(t, num(j2.Result["objects_copied"]), "every chunk was uploaded before the first backup")
	e.clk.Advance(1e9)
	j3 := e.runJob(t, root, api.JobBackup)
	require.Equal(t, api.JobSucceeded, j3.Status, j3.Result)
	require.Zero(t, num(j3.Result["objects_copied"]))
	matches, err := filepath.Glob(filepath.Join(dest, "db", "avcs-*.db"))
	require.NoError(t, err)
	require.Len(t, matches, 2)
}

func TestBackupRefusesDestInsideDataDir(t *testing.T) {
	e := newRepoEnv(t)
	e.cfg.Storage.DataDir = filepath.Dir(e.objects)
	e.cfg.Backup.Dest = filepath.Join(e.cfg.Storage.DataDir, "backup")
	j := e.runJob(t, e.tokens["root"], api.JobBackup)
	require.Equal(t, api.JobFailed, j.Status)
	require.Contains(t, j.Result["error"], "inside the data directory")
}
