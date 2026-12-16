// Package diagnostics packs the logs and agent.db into a zip for support
// (agent.diagnostics, docs/plan/04-agent.md §12). The tokens are not in either:
// they stay in the Credential Manager and are never logged.
package diagnostics

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// Sources are what goes into the zip.
type Sources struct {
	// DB is the open agent.db; a consistent copy of it is taken.
	DB *sql.DB
	// LogsDir holds agent.log and its rotated files.
	LogsDir string
	// TempDir is where the copy of the database is made; it must exist.
	TempDir string
}

// Write creates the zip dest, replacing a file of that name. Nothing is left
// behind when it fails.
func Write(ctx context.Context, src Sources, dest string) (err error) {
	work, err := os.MkdirTemp(src.TempDir, "diag-*")
	if err != nil {
		return fmt.Errorf("create a temporary folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(work) }() // only the copy of this call is there

	dbCopy := filepath.Join(work, "agent.db")
	if _, err := src.DB.ExecContext(ctx, `VACUUM INTO ?`, dbCopy); err != nil {
		return fmt.Errorf("copy agent.db: %w", err)
	}
	logs, err := os.ReadDir(src.LogsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("list the logs: %w", err)
	}

	tmp := dest + "." + uuid.NewString() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: next to the file the user chose
	if err != nil {
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()      // closed already, or the first error is the one to report
			_ = os.Remove(tmp) // the same
		}
	}()

	z := zip.NewWriter(f)
	if err := add(ctx, z, "agent.db", dbCopy); err != nil {
		return err
	}
	for _, l := range logs {
		if l.IsDir() {
			continue
		}
		// The log is rotated while the agent works: a file may be gone by now.
		if err := add(ctx, z, "logs/"+l.Name(), filepath.Join(src.LogsDir, l.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return fmt.Errorf("finish the zip: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("replace %s: %w", dest, err)
	}
	return nil
}

func add(ctx context.Context, z *zip.Writer, name, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(path) //nolint:gosec // G304: a file of the agent home
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = in.Close() }() // read only
	out, err := z.Create(name)
	if err != nil {
		return fmt.Errorf("add %s: %w", name, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("add %s: %w", name, err)
	}
	return nil
}
