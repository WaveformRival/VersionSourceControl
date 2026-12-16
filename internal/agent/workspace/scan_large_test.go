//go:build windows && large

package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The files of the `large` project (08 §6.1) by count. A rescan without changes
// only reads the folders, so the sizes are not reproduced: every file is small.
const (
	largeActors = 95000
	largeOther  = 4950
)

// 08 §6.3: a full rescan of `large` without changes takes at most 10 s.
func TestLargeRescanWithoutChanges(t *testing.T) {
	w := create(t, Options{FlushDelay: time.Hour})
	made := map[string]bool{}
	put := func(rel string) {
		abs := filepath.Join(w.Root(), filepath.FromSlash(rel))
		if dir := filepath.Dir(abs); !made[dir] {
			require.NoError(t, os.MkdirAll(dir, 0o700))
			made[dir] = true
		}
		require.NoError(t, os.WriteFile(abs, []byte(rel), 0o600))
		require.NoError(t, os.Chtimes(abs, past, past))
	}
	for i := range largeActors {
		put(fmt.Sprintf("Content/__ExternalActors__/Maps/L%d/%X/%02X/%032x.uasset", i%8, i%16, i/16%64, i))
	}
	for i := range largeOther {
		put(fmt.Sprintf("Content/Assets/Set%03d/asset%05d.uasset", i%100, i))
	}
	require.NoError(t, os.WriteFile(filepath.Join(w.Root(), ".avcsignore"), []byte("/Saved/\n/Intermediate/\n/DerivedDataCache/\n/Binaries/\n*.sln\n"), 0o600))

	start := time.Now()
	scanAll(t, w)
	t.Logf("first scan of %d files (hashing small files): %s", len(w.Files()), time.Since(start))
	require.Len(t, w.Files(), largeActors+largeOther+1)

	// .avcsignore was just written and is racy; let the racy window pass for it.
	require.NoError(t, os.Chtimes(filepath.Join(w.Root(), ".avcsignore"), past, past))
	scanAll(t, w)
	for range 3 {
		start = time.Now()
		scanAll(t, w)
		took := time.Since(start)
		t.Logf("rescan without changes: %s", took)
		require.LessOrEqual(t, took, 10*time.Second)
	}

	require.NoError(t, w.Close(t.Context()))
	start = time.Now()
	n, err := Open(t.Context(), w.Root(), Options{})
	require.NoError(t, err)
	t.Logf("load of the model: %s", time.Since(start))
	start = time.Now()
	require.NoError(t, n.Scan(t.Context(), nil, nil))
	t.Logf("first rescan after the load: %s", time.Since(start))
	require.NoError(t, n.Close(t.Context()))
}
