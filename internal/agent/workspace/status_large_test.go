//go:build windows && large

package workspace_test

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/rpcproto"
)

// 08 §6.3: with 100 000 files in the model, status.get of 1000 paths takes at
// most 50 ms (p95), and of the whole project with only_interesting and no
// changes at most 200 ms.
func TestLargeStatus(t *testing.T) {
	r, p := bigModel(t)
	p95 := func(run func() time.Duration) time.Duration {
		took := make([]time.Duration, 40)
		for i := range took {
			took[i] = run()
		}
		slices.Sort(took)
		t.Logf("min %s, median %s, max %s", took[0], took[len(took)/2], took[len(took)-1])
		return took[len(took)*95/100-1]
	}
	paths := p95(func() time.Duration { return statusOnce(t, r, p) })
	t.Logf("status.get of %d paths, p95: %s", askedPaths, paths)
	require.LessOrEqual(t, paths, 50*time.Millisecond)

	all := rpcproto.StatusParams{WorkspaceID: p.WorkspaceID, OnlyInteresting: true}
	whole := p95(func() time.Duration {
		start := time.Now()
		res, err := r.Status(t.Context(), all)
		require.NoError(t, err)
		require.Empty(t, res.Files)
		return time.Since(start)
	})
	t.Logf("status.get of the whole project, only_interesting, p95: %s", whole)
	require.LessOrEqual(t, whole, 200*time.Millisecond)
}
