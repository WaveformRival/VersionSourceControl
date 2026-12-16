//go:build windows && integration

package workspace_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/workspace"
)

// A20 (08): the model and changes.list follow the disk.
func TestA20Watcher(t *testing.T) {
	name := func(i int) string { return fmt.Sprintf("Content/f%03d.uasset", i) }
	r, ws, root := watched(t, workspace.RegistryOptions{}, func(root string) {
		for i := range 100 {
			save(t, root, name(i), "old")
		}
	})

	// 100 quick changes: rewritten, deleted and new files.
	for i := range 100 {
		switch i % 4 {
		case 0:
			require.NoError(t, os.Remove(filepath.Join(root, filepath.FromSlash(name(i)))))
		case 1:
			save(t, root, fmt.Sprintf("Content/new%03d.uasset", i), "new")
		default:
			save(t, root, name(i), "changed")
		}
	}
	require.Eventually(t, func() bool {
		for i := range 100 {
			ok := false
			switch i % 4 {
			case 0:
				ok = gone(ws, name(i))()
			case 1:
				ok = onDisk(ws, fmt.Sprintf("Content/new%03d.uasset", i), "new")()
			default:
				ok = onDisk(ws, name(i), "changed")()
			}
			if !ok {
				return false
			}
		}
		return true
	}, 3*time.Second, tick, "up to date within 3 seconds")
	listed := func() int {
		res, err := r.Changes(t.Context(), ws.Meta().WorkspaceID)
		require.NoError(t, err)
		return len(res.Changes)
	}
	require.Equal(t, 100, listed(), "75 kept and 25 new files")

	// 20 000 new files: more than the watcher handles one by one.
	const many = 20000
	bulk := func(i int) string { return fmt.Sprintf("Bulk/%02d/f%05d.uasset", i%20, i) }
	for i := range many {
		save(t, root, bulk(i), bulk(i))
	}
	start := time.Now()
	require.Eventually(t, func() bool {
		for i := range many {
			if !onDisk(ws, bulk(i), bulk(i))() {
				return false
			}
		}
		return true
	}, 3*time.Minute, 100*time.Millisecond)
	t.Logf("20 000 files were in the model %s after the last was written", time.Since(start))
	require.Equal(t, 100+many, listed())
}
