package services

import (
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCopyAside(t *testing.T) {
	s := NewSystemService(nil, nil, t.TempDir(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dir := t.TempDir()
	src := filepath.Join(dir, "Дом 1.uasset")
	require.NoError(t, os.WriteFile(src, []byte("first"), 0o600))

	first, err := s.CopyAside(src)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "Дом 1.mine.uasset"), first)

	require.NoError(t, os.WriteFile(src, []byte("second"), 0o600))
	second, err := s.CopyAside(src)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "Дом 1.mine2.uasset"), second)

	// The earlier copy is not replaced, and no temporary file is left.
	for path, want := range map[string]string{first: "first", second: "second", src: "second"} {
		got, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 3)

	_, err = s.CopyAside(filepath.Join(dir, "absent.uasset"))
	require.ErrorIs(t, err, fs.ErrNotExist)
	_, err = s.CopyAside("relative.txt")
	require.ErrorIs(t, err, errNotAbsolute)
	entries, err = os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 3)
}
