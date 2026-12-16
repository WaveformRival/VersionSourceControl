//go:build windows

package workspace

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type sinkFake struct {
	mu       sync.Mutex
	seen     map[string]bool // path -> deep
	overflow int
	errs     []error
}

func (s *sinkFake) changed(list []fsChange) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range list {
		s.seen[c.path] = s.seen[c.path] || c.deep
	}
}

func (s *sinkFake) overflowed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overflow++
}

func (s *sinkFake) failed(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs = append(s.errs, err)
}

func (s *sinkFake) has(path string, deep bool) func() bool {
	return func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		got, ok := s.seen[path]
		return ok && got == deep
	}
}

func TestWatchDirReports(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "Папка")
	require.NoError(t, os.Mkdir(old, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(old, "old.txt"), []byte("1"), 0o600))
	s := &sinkFake{seen: map[string]bool{}}
	stop, err := watchDir(root, watchBuffer, s)
	require.NoError(t, err)
	defer stop()

	// Armed when watchDir returns: what happens now is not lost.
	require.NoError(t, os.WriteFile(filepath.Join(old, "old.txt"), []byte("22"), 0o600))
	require.Eventually(t, s.has("Папка/old.txt", false), 10*time.Second, 10*time.Millisecond)
	require.NoError(t, os.WriteFile(filepath.Join(root, "new.txt"), []byte("1"), 0o600))
	require.Eventually(t, s.has("new.txt", true), 10*time.Second, 10*time.Millisecond)
	require.NoError(t, os.Rename(old, filepath.Join(root, "other")))
	require.Eventually(t, s.has("other", true), 10*time.Second, 10*time.Millisecond)

	stop()
	stop() // twice is harmless
	require.Empty(t, s.errs)
	require.NoError(t, os.RemoveAll(root), "the handle is released")
}

func TestWatchDirOverflows(t *testing.T) {
	root := t.TempDir()
	s := &sinkFake{seen: map[string]bool{}}
	stop, err := watchDir(root, 16, s) // no record with a name fits
	require.NoError(t, err)
	defer stop()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a long enough name.txt"), []byte("1"), 0o600))
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.overflow > 0
	}, 10*time.Second, 10*time.Millisecond)
}

func TestWatchDirOfAMissingFolder(t *testing.T) {
	_, err := watchDir(filepath.Join(t.TempDir(), "none"), watchBuffer, &sinkFake{})
	require.Error(t, err)
}
