package chunker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"

	rc "github.com/restic/chunker"

	"avcs/pkg/core/hash"
)

// randomBytes returns n deterministic pseudo-random bytes.
func randomBytes(n int, seed byte) []byte {
	var key [32]byte
	key[0] = seed
	b := make([]byte, n)
	// ChaCha8.Read never fails.
	_, _ = rand.NewChaCha8(key).Read(b)
	return b
}

type splitResult struct {
	blob   hash.Hash
	size   int64
	chunks []Chunk
	data   []byte // concatenation of all chunk data as seen by fn
}

func splitAll(t testing.TB, r io.Reader) splitResult {
	t.Helper()
	var res splitResult
	var err error
	res.blob, res.size, err = Split(context.Background(), r, func(c Chunk, data []byte) error {
		res.chunks = append(res.chunks, c)
		res.data = append(res.data, data...)
		require.EqualValues(t, c.Size, len(data))
		return nil
	})
	require.NoError(t, err)
	return res
}

// checkInvariants verifies every property that must hold for any input.
func checkInvariants(t *testing.T, input []byte, res splitResult) {
	t.Helper()
	require.Equal(t, hash.Sum(input), res.blob, "blob hash")
	require.EqualValues(t, len(input), res.size, "size")
	require.True(t, bytes.Equal(input, res.data), "chunks must concatenate to the input")

	var offset int64
	for i, c := range res.chunks {
		require.Equal(t, i, c.Index)
		require.Equal(t, offset, c.Offset, "chunk %d offset", i)
		require.Positive(t, c.Size)
		require.LessOrEqual(t, c.Size, int64(MaxSize), "chunk %d too large", i)
		if i < len(res.chunks)-1 {
			require.GreaterOrEqual(t, c.Size, int64(MinSize), "chunk %d too small", i)
		}
		require.Equal(t, hash.Sum(input[c.Offset:c.Offset+c.Size]), c.Hash, "chunk %d hash", i)
		offset += c.Size
	}
	require.Equal(t, res.size, offset)
}

func TestPolIrreducible(t *testing.T) {
	require.True(t, Pol.Irreducible())
	require.Equal(t, rc.Pol(0x3DA3358B4DC173), Pol)
}

func TestEmpty(t *testing.T) {
	called := false
	blob, size, err := Split(context.Background(), bytes.NewReader(nil), func(Chunk, []byte) error {
		called = true
		return nil
	})
	require.NoError(t, err)
	require.False(t, called, "no chunks for an empty stream")
	require.Zero(t, size)
	require.Equal(t, "af1349b9f5f9a1a6a0404dea36dcc9499bcb25c9adc112b7cc9a93cae41f3262", blob.String())
}

func TestSingleChunk(t *testing.T) {
	for _, n := range []int{1, 2, 100, 4096, MinSize - 1, MinSize} {
		input := randomBytes(n, 1)
		res := splitAll(t, bytes.NewReader(input))

		require.Len(t, res.chunks, 1, "size %d", n)
		require.Equal(t, Chunk{Index: 0, Offset: 0, Size: int64(n), Hash: hash.Sum(input)}, res.chunks[0])
		require.Equal(t, res.chunks[0].Hash, res.blob, "blob of one chunk equals the chunk hash")
		checkInvariants(t, input, res)
	}
}

func TestInvariants(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
	}{
		{"MinSize+1", randomBytes(MinSize+1, 2)},
		{"two minimum chunks", randomBytes(2*MinSize+17, 3)},
		{"3 MiB", randomBytes(3<<20, 4)},
		{"40 MiB random", randomBytes(40<<20, 5)},
		{"20 MiB zeros", make([]byte, 20<<20)},
		{"20 MiB repeated pattern", bytes.Repeat([]byte("0123456789abcdef"), (20<<20)/16)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkInvariants(t, tt.input, splitAll(t, bytes.NewReader(tt.input)))
		})
	}
}

func TestAverageChunkSize(t *testing.T) {
	input := randomBytes(64<<20, 6)
	res := splitAll(t, bytes.NewReader(input))
	avg := float64(len(input)) / float64(len(res.chunks))
	require.Greater(t, avg, float64(MinSize), "average chunk size")
	require.Less(t, avg, float64(3<<20), "average chunk size")
}

func TestDeterministic(t *testing.T) {
	input := randomBytes(24<<20, 7)
	a := splitAll(t, bytes.NewReader(input))
	b := splitAll(t, bytes.NewReader(input))
	require.Equal(t, a.chunks, b.chunks)
	require.Equal(t, a.blob, b.blob)
}

// TestMatchesReference compares chunk boundaries with the reference
// restic/chunker implementation configured with the same parameters.
func TestMatchesReference(t *testing.T) {
	for _, input := range [][]byte{
		randomBytes(30<<20, 8),
		make([]byte, 12<<20),
		bytes.Repeat([]byte("abc"), 5<<20),
	} {
		ref := rc.New(bytes.NewReader(input), Pol, rc.WithBoundaries(MinSize, MaxSize), rc.WithAverageBits(AverageBits))
		var want []Chunk
		var buf []byte
		for {
			c, err := ref.Next(buf)
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			want = append(want, Chunk{
				Index:  len(want),
				Offset: int64(c.Start),
				Size:   int64(c.Length),
				Hash:   hash.Sum(c.Data),
			})
		}
		require.Equal(t, want, splitAll(t, bytes.NewReader(input)).chunks)
	}
}

func TestReuseAfterInsertion(t *testing.T) {
	original := randomBytes(50<<20, 9)
	modified := append([]byte{0x42}, original...)

	before := splitAll(t, bytes.NewReader(original))
	after := splitAll(t, bytes.NewReader(modified))

	known := make(map[hash.Hash]bool, len(before.chunks))
	for _, c := range before.chunks {
		known[c.Hash] = true
	}
	reused := 0
	for _, c := range after.chunks {
		if known[c.Hash] {
			reused++
		}
	}
	ratio := float64(reused) / float64(len(after.chunks))
	t.Logf("chunks: %d before, %d after, %d reused (%.1f%%)", len(before.chunks), len(after.chunks), reused, ratio*100)
	require.GreaterOrEqual(t, ratio, 0.9)
	require.NotEqual(t, before.blob, after.blob)
}

// emptyReadsReader returns (0, nil) before every real read.
type emptyReadsReader struct{ r io.Reader }

func (e *emptyReadsReader) Read(p []byte) (int, error) {
	if rand.IntN(2) == 0 {
		return 0, nil
	}
	return e.r.Read(p)
}

// stuckReader never makes progress.
type stuckReader struct{}

func (stuckReader) Read([]byte) (int, error) { return 0, nil }

func TestSlowAndOddReaders(t *testing.T) {
	small := randomBytes(1<<20+12345, 10)
	large := randomBytes(9<<20+777, 11)

	readers := map[string]func(io.Reader) io.Reader{
		"half":        iotest.HalfReader,
		"data+EOF":    iotest.DataErrReader,
		"empty reads": func(r io.Reader) io.Reader { return &emptyReadsReader{r} },
	}
	for name, wrap := range readers {
		for _, input := range [][]byte{small, large, small[:MinSize], small[:100]} {
			t.Run(name, func(t *testing.T) {
				want := splitAll(t, bytes.NewReader(input))
				got := splitAll(t, wrap(bytes.NewReader(input)))
				require.Equal(t, want.chunks, got.chunks)
				require.Equal(t, want.blob, got.blob)
				checkInvariants(t, input, got)
			})
		}
	}

	t.Run("one byte at a time", func(t *testing.T) {
		want := splitAll(t, bytes.NewReader(small))
		got := splitAll(t, iotest.OneByteReader(bytes.NewReader(small)))
		require.Equal(t, want.chunks, got.chunks)
		require.Equal(t, want.blob, got.blob)
	})

	t.Run("stuck reader", func(t *testing.T) {
		_, _, err := Split(context.Background(), stuckReader{}, func(Chunk, []byte) error { return nil })
		require.ErrorIs(t, err, io.ErrNoProgress)
	})
}

func TestErrors(t *testing.T) {
	sentinel := errors.New("boom")
	large := randomBytes(12<<20, 12)
	nop := func(Chunk, []byte) error { return nil }

	assertFailed := func(t *testing.T, blob hash.Hash, size int64, err error, target error) {
		t.Helper()
		require.ErrorIs(t, err, target)
		require.True(t, blob.IsZero())
		require.Zero(t, size)
	}

	t.Run("context canceled before start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		blob, size, err := Split(ctx, bytes.NewReader(large), nop)
		assertFailed(t, blob, size, err, context.Canceled)
	})

	t.Run("context canceled between chunks", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		blob, size, err := Split(ctx, bytes.NewReader(large), func(Chunk, []byte) error {
			calls++
			cancel()
			return nil
		})
		assertFailed(t, blob, size, err, context.Canceled)
		require.Equal(t, 1, calls, "no chunks may be emitted after cancellation")
	})

	t.Run("callback error on a large stream", func(t *testing.T) {
		calls := 0
		blob, size, err := Split(context.Background(), bytes.NewReader(large), func(Chunk, []byte) error {
			calls++
			if calls == 2 {
				return sentinel
			}
			return nil
		})
		assertFailed(t, blob, size, err, sentinel)
		require.Equal(t, 2, calls)
	})

	t.Run("callback error on a small stream", func(t *testing.T) {
		blob, size, err := Split(context.Background(), bytes.NewReader(large[:1000]), func(Chunk, []byte) error { return sentinel })
		assertFailed(t, blob, size, err, sentinel)
	})

	t.Run("reader error on a large stream", func(t *testing.T) {
		r := io.MultiReader(bytes.NewReader(large), iotest.ErrReader(sentinel))
		blob, size, err := Split(context.Background(), r, nop)
		assertFailed(t, blob, size, err, sentinel)
	})

	t.Run("reader error on a small stream", func(t *testing.T) {
		r := io.MultiReader(bytes.NewReader(large[:1000]), iotest.ErrReader(sentinel))
		blob, size, err := Split(context.Background(), r, nop)
		assertFailed(t, blob, size, err, sentinel)
	})

	t.Run("reader error immediately", func(t *testing.T) {
		blob, size, err := Split(context.Background(), iotest.ErrReader(sentinel), nop)
		assertFailed(t, blob, size, err, sentinel)
	})
}

func TestConcurrentSplits(t *testing.T) {
	inputs := [][]byte{randomBytes(9<<20, 13), randomBytes(7<<20, 14), randomBytes(100, 15)}
	want := make([]splitResult, len(inputs))
	for i, in := range inputs {
		want[i] = splitAll(t, bytes.NewReader(in))
	}

	errs := make(chan error, len(inputs)*4)
	for range 4 {
		for i, in := range inputs {
			go func() {
				blob, size, err := Split(context.Background(), bytes.NewReader(in), func(Chunk, []byte) error { return nil })
				switch {
				case err != nil:
					errs <- err
				case blob != want[i].blob || size != want[i].size:
					errs <- errors.New("result differs from sequential run")
				default:
					errs <- nil
				}
			}()
		}
	}
	for range len(inputs) * 4 {
		require.NoError(t, <-errs)
	}
}

// TestNoPerChunkAllocations checks that the allocation count does not grow
// with the number of chunks.
func TestNoPerChunkAllocations(t *testing.T) {
	small := randomBytes(16<<20, 16)
	large := randomBytes(96<<20, 16)
	ctx := context.Background()

	var smallChunks, largeChunks int
	count := func(n *int) func(Chunk, []byte) error {
		return func(Chunk, []byte) error { *n++; return nil }
	}
	allocs := func(data []byte, n *int) float64 {
		return testing.AllocsPerRun(3, func() {
			*n = 0
			if _, _, err := Split(ctx, bytes.NewReader(data), count(n)); err != nil {
				t.Fatal(err)
			}
		})
	}

	smallAllocs := allocs(small, &smallChunks)
	largeAllocs := allocs(large, &largeChunks)
	t.Logf("%d chunks: %.1f allocs; %d chunks: %.1f allocs", smallChunks, smallAllocs, largeChunks, largeAllocs)

	require.Greater(t, largeChunks-smallChunks, 20, "test data must differ in chunk count")
	require.Less(t, largeAllocs-smallAllocs, 5.0, "allocations must not scale with chunk count")
}

// cyclicReader endlessly repeats a block, limited to total bytes.
type cyclicReader struct {
	block []byte
	pos   int
	left  int64
}

func (c *cyclicReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n := copy(p, c.block[c.pos:])
	c.pos = (c.pos + n) % len(c.block)
	c.left -= int64(n)
	return n, nil
}

// BenchmarkSplit chunks and hashes 1 GiB of data; the reported MB/s is the
// throughput of Split (target: at least 400 MB/s).
func BenchmarkSplit(b *testing.B) {
	const total = 1 << 30
	block := randomBytes(64<<20, 17)
	ctx := context.Background()
	fn := func(Chunk, []byte) error { return nil }

	b.SetBytes(total)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		r := &cyclicReader{block: block, left: total}
		if _, size, err := Split(ctx, r, fn); err != nil || size != total {
			b.Fatalf("size=%d err=%v", size, err)
		}
	}
}
