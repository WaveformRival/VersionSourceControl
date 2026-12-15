package setup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRemoveDatabaseRemovesTheWalFilesToo(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "avcs.db")
	other := filepath.Join(dir, "keep.txt")
	for _, p := range []string{base, base + "-wal", base + "-shm", other} {
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
	}
	removeDatabase(base)
	for _, p := range []string{base, base + "-wal", base + "-shm"} {
		require.NoFileExists(t, p)
	}
	require.FileExists(t, other, "only the database files go")
	removeDatabase(base) // nothing left: no failure
}
