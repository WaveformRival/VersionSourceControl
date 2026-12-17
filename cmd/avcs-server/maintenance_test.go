package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGCAndFsckCommands(t *testing.T) {
	path, cfg := certConfig(t, "[tls]\nmode = \"none\"\n")
	require.Equal(t, 0, exec(t, "", cmdInit, "--admin-login", "admin", "--config", path).code)

	r := exec(t, "", cmdGC, "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Contains(t, r.stdout, "Сборка мусора (задача 1): выполнена")
	require.Contains(t, r.stdout, "chunks_deleted: 0")

	r = exec(t, "", cmdFsck, "--deep", "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Contains(t, r.stdout, "Проверка целостности (задача 2): выполнена")
	require.Contains(t, r.stdout, "deep: true")

	// an extra file: the check fails, --fix removes it
	stray := filepath.Join(cfg.Storage.DataDir, "objects", "gone", "00", "00", "0000")
	require.NoError(t, os.MkdirAll(filepath.Dir(stray), 0o750))
	require.NoError(t, os.WriteFile(stray, []byte("x"), 0o600))
	r = exec(t, "", cmdFsck, "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stdout, "extra_files: 1")
	require.Contains(t, r.stderr, "найдены проблемы")
	require.FileExists(t, stray)

	r = exec(t, "", cmdFsck, "--fix", "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Contains(t, r.stdout, "extra_files_removed: 1")
	require.NoFileExists(t, stray)
}

func TestGCNeedsAnInitializedServer(t *testing.T) {
	path, _ := certConfig(t, "[tls]\nmode = \"none\"\n")
	for _, c := range []string{cmdGC, cmdFsck} {
		r := exec(t, "", c, "--config", path)
		require.Equal(t, 1, r.code)
		require.Contains(t, r.stderr, "сначала выполните init")
	}
}

func TestBackupCommand(t *testing.T) {
	path, _ := certConfig(t, "[tls]\nmode = \"none\"\n[backup]\nkeep = 1\n")
	require.Equal(t, 0, exec(t, "", cmdInit, "--admin-login", "admin", "--config", path).code)

	r := exec(t, "", cmdBackup, "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "не задан каталог резервных копий")

	dest := filepath.Join(t.TempDir(), "copies")
	r = exec(t, "", cmdBackup, "--dest", dest, "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Contains(t, r.stdout, "Резервное копирование (задача 1): выполнена")
	require.Contains(t, r.stdout, "db_file: avcs-")
	snapshots, err := filepath.Glob(filepath.Join(dest, "db", "avcs-*.db"))
	require.NoError(t, err)
	require.Len(t, snapshots, 1)
}

func TestBackupDestInsideDataDirFails(t *testing.T) {
	path, cfg := certConfig(t, "[tls]\nmode = \"none\"\n")
	require.Equal(t, 0, exec(t, "", cmdInit, "--admin-login", "admin", "--config", path).code)
	r := exec(t, "", cmdBackup, "--dest", filepath.Join(cfg.Storage.DataDir, "copies"), "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "inside the data directory")
}

// T7.2: the steps of 07 §5 work on a restored snapshot: fsck before the first
// start, although the backup job itself was running when the copy was made.
func TestFsckOfARestoredSnapshot(t *testing.T) {
	path, cfg := certConfig(t, "[tls]\nmode = \"none\"\n")
	require.Equal(t, 0, exec(t, "", cmdInit, "--admin-login", "admin", "--config", path).code)
	dest := filepath.Join(t.TempDir(), "copies")
	r := exec(t, "", cmdBackup, "--dest", dest, "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	snapshots, err := filepath.Glob(filepath.Join(dest, "db", "avcs-*.db"))
	require.NoError(t, err)
	require.Len(t, snapshots, 1)

	for _, name := range []string{"avcs.db-wal", "avcs.db-shm"} {
		require.NoError(t, os.RemoveAll(filepath.Join(cfg.Storage.DataDir, name)))
	}
	data, err := os.ReadFile(snapshots[0])
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Storage.DataDir, "avcs.db"), data, 0o600))

	r = exec(t, "", cmdFsck, "--deep", "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
}
