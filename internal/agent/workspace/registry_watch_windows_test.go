//go:build windows

package workspace_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/workspace"
	"avcs/pkg/core/hash"
)

const tick = 10 * time.Millisecond

// watched starts a registry with one working copy and waits for its first scan.
// The periodic scan is far away, unless the options say otherwise.
func watched(t *testing.T, o workspace.RegistryOptions, prepare func(root string)) (*workspace.Registry, *workspace.Workspace, string) {
	t.Helper()
	e := newEnv(t)
	row, w := add(t, e.st, "Watch")
	require.NoError(t, w.Close(t.Context()))
	if prepare != nil {
		prepare(row.RootPath)
	}
	o.Store = e.st
	if o.RescanEvery == 0 {
		o.RescanEvery = time.Hour
	}
	r := workspace.NewRegistry(o)
	require.NoError(t, r.Open(t.Context()))
	t.Cleanup(func() { r.Close(context.Background()) })
	r.Start(t.Context())
	ws, err := r.Get(row.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		info, err := r.Info(t.Context(), row.ID)
		return err == nil && info.LastScanAt != nil
	}, 30*time.Second, tick)
	return r, ws, row.RootPath
}

func save(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o700))
	require.NoError(t, os.WriteFile(abs, []byte(content), 0o600))
}

func onDisk(ws *workspace.Workspace, rel, content string) func() bool {
	return func() bool {
		f, ok := ws.File(rel)
		return ok && f.Path == rel && f.DiskBlob != nil && *f.DiskBlob == hash.Sum([]byte(content))
	}
}

func gone(ws *workspace.Workspace, rel string) func() bool {
	return func() bool {
		f, ok := ws.File(rel)
		return !ok || f.DiskSize == nil
	}
}

// fast shortens the debounce.
var fast = workspace.RegistryOptions{WatchQuiet: 50 * time.Millisecond, WatchMax: 200 * time.Millisecond}

func TestWatcherKeepsTheModel(t *testing.T) {
	ev := &events{}
	o := fast
	o.Events = ev
	_, ws, root := watched(t, o, func(root string) { save(t, root, ".avcsignore", "/Saved/\n") })

	save(t, root, "Content/a.uasset", "one")
	require.Eventually(t, onDisk(ws, "Content/a.uasset", "one"), 10*time.Second, tick)
	save(t, root, "Content/a.uasset", "second")
	require.Eventually(t, onDisk(ws, "Content/a.uasset", "second"), 10*time.Second, tick)

	require.NoError(t, os.Rename(filepath.Join(root, "Content", "a.uasset"), filepath.Join(root, "Content", "A.uasset")))
	require.Eventually(t, onDisk(ws, "Content/A.uasset", "second"), 10*time.Second, tick, "a rename of the case only")

	require.NoError(t, os.Rename(filepath.Join(root, "Content"), filepath.Join(root, "Moved")))
	require.Eventually(t, onDisk(ws, "Moved/A.uasset", "second"), 10*time.Second, tick, "a renamed folder")
	require.Eventually(t, gone(ws, "Content/A.uasset"), 10*time.Second, tick)

	// A folder moved in from outside is reported without its files.
	outside := t.TempDir()
	save(t, outside, "In/deep/b.txt", "b")
	require.NoError(t, os.Rename(filepath.Join(outside, "In"), filepath.Join(root, "In")))
	require.Eventually(t, onDisk(ws, "In/deep/b.txt", "b"), 10*time.Second, tick)

	require.NoError(t, os.RemoveAll(filepath.Join(root, "In")))
	require.Eventually(t, gone(ws, "In/deep/b.txt"), 10*time.Second, tick, "a deleted folder")

	save(t, root, "Saved/log.txt", "x")
	save(t, root, "last.txt", "x")
	require.Eventually(t, onDisk(ws, "last.txt", "x"), 10*time.Second, tick)
	_, ok := ws.File("Saved/log.txt")
	require.False(t, ok, "ignored")
	require.Eventually(t, func() bool { c, _ := ev.last(); return len(c.Paths) == 1 && c.Paths[0] == "last.txt" },
		10*time.Second, tick, "the event names what was looked at")

	// New rules apply to the whole working copy.
	save(t, root, ".avcsignore", "/Saved/\nlast.txt\n")
	require.Eventually(t, gone(ws, "last.txt"), 10*time.Second, tick)
}

// 04 §4.2: a buffer that overflowed means a full scan.
func TestWatcherOverflowScansEverything(t *testing.T) {
	o := fast
	o.WatchBuffer = 16
	_, ws, root := watched(t, o, nil)
	save(t, root, "Content/overflowing.uasset", "x")
	require.Eventually(t, onDisk(ws, "Content/overflowing.uasset", "x"), 10*time.Second, tick)
}

func TestWithoutWatcherTheDiskIsPolled(t *testing.T) {
	o := workspace.WithoutWatch(workspace.RegistryOptions{PollEvery: 20 * time.Millisecond})
	_, ws, root := watched(t, o, nil)
	save(t, root, "a.txt", "a")
	require.Eventually(t, onDisk(ws, "a.txt", "a"), 10*time.Second, tick)
}

func TestAFailedWatcherFallsBackToPolling(t *testing.T) {
	fail, stopped := make(chan error), make(chan struct{}, 1)
	o := workspace.WithFailingWatch(workspace.RegistryOptions{PollEvery: 20 * time.Millisecond}, fail, stopped)
	_, ws, root := watched(t, o, nil)
	fail <- errors.New("the drive is gone")
	<-stopped
	save(t, root, "a.txt", "a")
	require.Eventually(t, onDisk(ws, "a.txt", "a"), 10*time.Second, tick)
}
