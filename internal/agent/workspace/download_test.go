package workspace

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

func TestPlanJobs(t *testing.T) {
	chunk := func(name string, size int64) api.ManifestChunk {
		return api.ManifestChunk{Hash: *sum(name), Size: size, StoredSize: size}
	}
	big := int64(smallChunk + 1)
	manifests := map[hash.Hash]api.Manifest{
		*sum("f1"): {Chunks: []api.ManifestChunk{chunk("a", 10), chunk("b", 10), chunk("a", 10)}},
		*sum("f2"): {Chunks: []api.ManifestChunk{chunk("big", big)}},
		*sum("f3"): {Chunks: []api.ManifestChunk{chunk("c", 10)}},
		*sum("f4"): {}, // an empty file
	}
	jobs, refs := planJobs([]wanted{{blob: *sum("f1")}, {blob: *sum("f2")}, {blob: *sum("f3")}, {blob: *sum("f4")}}, manifests)

	require.Len(t, jobs, 3, "a batch, the large chunk, a batch: in the order of the files")
	require.Len(t, jobs[0].chunks, 2, "a repeated chunk is asked for once")
	require.Equal(t, 3, jobs[0].refs)
	require.False(t, jobs[1].batch)
	require.Equal(t, big, jobs[1].raw)
	require.Len(t, refs[0], 3)
	require.Empty(t, refs[3])
}

func TestPlanJobsFillsBatches(t *testing.T) {
	var chunks []api.ManifestChunk
	for i := range 100 {
		chunks = append(chunks, api.ManifestChunk{Hash: hash.Sum([]byte{byte(i)}), Size: smallChunk, StoredSize: smallChunk})
	}
	jobs, _ := planJobs([]wanted{{blob: *sum("f")}}, map[hash.Hash]api.Manifest{*sum("f"): {Chunks: chunks}})
	require.Len(t, jobs, 4)
	for _, j := range jobs {
		require.LessOrEqual(t, j.raw, int64(batchBytes))
	}
}

func TestBudget(t *testing.T) {
	b := newBudget(10)
	require.True(t, b.acquire(8))
	got := make(chan bool)
	go func() { got <- b.acquire(20) }() // larger than the budget: waits until all is free
	b.release(8)
	require.True(t, <-got)
	go func() { got <- b.acquire(1) }()
	b.close()
	require.False(t, <-got)
}
