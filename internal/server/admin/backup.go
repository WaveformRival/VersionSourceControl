package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"avcs/internal/server/db"
	"avcs/pkg/api"

	"github.com/google/uuid"
)

const (
	snapshotPrefix = "avcs-"
	snapshotLayout = "20060102-150405"
)

// BackupMeta is the file avcs-<ts>.json next to a database snapshot (07 §5).
type BackupMeta struct {
	ServerVersion string `json:"server_version"`
	CreatedAt     string `json:"created_at"`
	DBFile        string `json:"db_file"`
	ObjectsCopied int64  `json:"objects_copied"`
	BytesCopied   int64  `json:"bytes_copied"`
	DurationSec   int64  `json:"duration_sec"`
}

// Backup makes a copy of the data into dest (07 §5): a consistent snapshot of
// the database first, then the TLS files, then the chunks that dest lacks.
// The chunks are immutable, so the copy is incremental. The database goes
// first: a chunk is on disk before its row is in the database, so every chunk
// that the snapshot knows is copied afterwards.
func (s *Service) Backup(ctx context.Context, dest string) (api.Object, error) {
	if dest == "" {
		return nil, errors.New("backup.dest is not set")
	}
	dataDir := s.cfg.Storage.DataDir
	if inside(dataDir, dest) {
		return nil, fmt.Errorf("backup destination %s is inside the data directory %s", dest, dataDir)
	}
	started := s.clk.Now()
	stamp := started.UTC().Format(snapshotLayout)
	dbDir := filepath.Join(dest, "db")
	if err := os.MkdirAll(dbDir, 0o750); err != nil {
		return nil, fmt.Errorf("create %s: %w", dbDir, err)
	}

	dbName := snapshotPrefix + stamp + ".db"
	dbPath := filepath.Join(dbDir, dbName)
	if _, err := os.Stat(dbPath); err == nil {
		return nil, fmt.Errorf("snapshot %s already exists", dbPath)
	}
	// VACUUM INTO writes a complete file; an interrupted one must not look like a snapshot.
	partial := dbPath + ".partial"
	if err := os.Remove(partial); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove %s: %w", partial, err)
	}
	if _, err := s.db.Read(ctx).ExecContext(ctx, `VACUUM INTO ?`, partial); err != nil {
		return nil, fmt.Errorf("snapshot of the database: %w", err)
	}
	if err := s.closeJobs(ctx, partial); err != nil {
		return nil, err
	}
	if err := syncFile(partial); err != nil {
		return nil, err
	}
	if err := os.Rename(partial, dbPath); err != nil {
		return nil, fmt.Errorf("rename %s: %w", partial, err)
	}

	var copied, bytes int64
	tlsSrc := filepath.Join(dataDir, "tls")
	if _, err := os.Stat(tlsSrc); err == nil {
		if _, _, err := copyTree(ctx, tlsSrc, filepath.Join(dest, "tls"), true); err != nil {
			return nil, fmt.Errorf("copy tls: %w", err)
		}
	}
	objSrc := filepath.Join(dataDir, "objects")
	if _, err := os.Stat(objSrc); err == nil {
		var err error
		if copied, bytes, err = copyTree(ctx, objSrc, filepath.Join(dest, "objects"), false); err != nil {
			return nil, fmt.Errorf("copy objects: %w", err)
		}
	}

	duration := int64(s.clk.Now().Sub(started) / time.Second)
	meta := BackupMeta{
		ServerVersion: s.version, CreatedAt: started.UTC().Format(time.RFC3339), DBFile: dbName,
		ObjectsCopied: copied, BytesCopied: bytes, DurationSec: duration,
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the description of the backup: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dbDir, snapshotPrefix+stamp+".json"), raw); err != nil {
		return nil, err
	}
	removed, err := pruneSnapshots(dbDir, s.cfg.Backup.Keep)
	if err != nil {
		return nil, err
	}
	s.log.Info("backup done", "dest", dest, "db_file", dbName, "objects_copied", copied, "bytes_copied", bytes, "pruned", removed)
	return api.Object{
		"db_file": dbName, "objects_copied": copied, "bytes_copied": bytes,
		"duration_sec": duration, "snapshots_removed": removed,
	}, nil
}

// closeJobs ends the job rows of a snapshot. Only the backup itself can be
// running when the copy is made, and a server restored from it would refuse
// fsck and gc as long as that job looks alive (07 §5).
func (s *Service) closeJobs(ctx context.Context, snapshot string) (err error) {
	copied, err := sql.Open("sqlite", snapshot)
	if err != nil {
		return fmt.Errorf("open the snapshot: %w", err)
	}
	defer func() { err = errors.Join(err, copied.Close()) }()
	if _, err := copied.ExecContext(ctx, `UPDATE jobs SET status = 'succeeded', finished_at = ? WHERE status = 'running'`,
		db.FormatTime(s.clk.Now())); err != nil {
		return fmt.Errorf("end the jobs of the snapshot: %w", err)
	}
	return nil
}

// inside tells whether path is dir or lies under it.
func inside(dir, path string) bool {
	a, err1 := filepath.Abs(dir)
	b, err2 := filepath.Abs(path)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(a, b)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// copyTree copies the files of src that dst lacks (or, with overwrite, all of
// them). Every file goes through a temporary file and a rename, and the size
// of the copy is checked.
func copyTree(ctx context.Context, src, dst string, overwrite bool) (files, bytes int64, err error) {
	var todo []string
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if !overwrite {
			if _, serr := os.Stat(filepath.Join(dst, rel)); serr == nil {
				return nil
			}
		}
		todo = append(todo, rel)
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("walk %s: %w", src, err)
	}
	for _, rel := range todo {
		if err := ctx.Err(); err != nil {
			return files, bytes, err
		}
		n, err := copyFile(filepath.Join(src, rel), filepath.Join(dst, rel))
		if err != nil {
			return files, bytes, err
		}
		files++
		bytes += n
	}
	return files, bytes, nil
}

func copyFile(src, dst string) (n int64, err error) {
	in, err := os.Open(src) //nolint:gosec // G304: the path is inside the data directory of the server
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }() // read-only file: nothing is lost by a failed Close
	st, err := in.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat %s: %w", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return 0, fmt.Errorf("create %s: %w", filepath.Dir(dst), err)
	}
	tmp := dst + ".tmp-" + uuid.NewString()
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the backup directory of the administrator
	if err != nil {
		return 0, fmt.Errorf("create %s: %w", tmp, err)
	}
	fail := func(err error) (int64, error) {
		_ = out.Close()    // the copy failed already; the first error is reported
		_ = os.Remove(tmp) // a partial copy must not stay
		return 0, err
	}
	n, err = io.Copy(out, in)
	if err != nil {
		return fail(fmt.Errorf("copy %s: %w", src, err))
	}
	if n != st.Size() {
		return fail(fmt.Errorf("copy %s: %d bytes of %d", src, n, st.Size()))
	}
	if err := out.Sync(); err != nil {
		return fail(fmt.Errorf("sync %s: %w", tmp, err))
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp) // see above
		return 0, fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp) // see above
		return 0, fmt.Errorf("rename %s: %w", tmp, err)
	}
	return n, nil
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // G304: the backup directory of the administrator
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close() // the sync error is the one to report
		return fmt.Errorf("sync %s: %w", path, err)
	}
	return f.Close()
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp-" + uuid.NewString()
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp) // the rename error is reported
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

// pruneSnapshots keeps the newest keep snapshots of the database (and their
// descriptions). The names carry the time, so the order of names is the order of time.
func pruneSnapshots(dbDir string, keep int) (int, error) {
	if keep < 1 {
		return 0, nil
	}
	entries, err := os.ReadDir(dbDir)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", dbDir, err)
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, snapshotPrefix) && strings.HasSuffix(n, ".db") {
			names = append(names, strings.TrimSuffix(n, ".db"))
		}
	}
	sort.Strings(names)
	removed := 0
	for len(names) > keep {
		base := names[0]
		names = names[1:]
		for _, ext := range []string{".db", ".json"} {
			if err := os.Remove(filepath.Join(dbDir, base+ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return removed, fmt.Errorf("remove the old snapshot: %w", err)
			}
		}
		removed++
	}
	return removed, nil
}
