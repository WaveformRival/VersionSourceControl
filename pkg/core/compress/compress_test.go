package compress

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func randomBytes(n int, seed byte) []byte {
	var key [32]byte
	key[0] = seed
	b := make([]byte, n)
	// ChaCha8.Read never fails.
	_, _ = rand.NewChaCha8(key).Read(b)
	return b
}

// textBytes returns n bytes of compressible, log-like text.
func textBytes(n int) []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "line %d: the quick brown fox jumps over the lazy dog %d\n", i, i*7%13)
	}
	return b.Bytes()[:n]
}

// mixed returns n bytes where the first randomPart percent are random and the rest zeros.
func mixed(n, randomPercent int) []byte {
	b := make([]byte, n)
	copy(b, randomBytes(n*randomPercent/100, 99))
	return b
}

func TestRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		raw  []byte
	}{
		{"MinSize text", textBytes(MinSize)},
		{"64 KiB text", textBytes(64 << 10)},
		{"1 MiB text", textBytes(1 << 20)},
		{"8 MiB text", textBytes(8 << 20)},
		{"1 MiB zeros", make([]byte, 1<<20)},
		{"1 MiB 90% random", mixed(1<<20, 90)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored, code := Encode(tt.raw)
			require.Equal(t, CodeZstd, code)
			require.Less(t, len(stored), len(tt.raw))
			require.LessOrEqual(t, len(stored), len(tt.raw)*95/100)

			got, err := Decode(stored, code, len(tt.raw))
			require.NoError(t, err)
			require.True(t, bytes.Equal(tt.raw, got), "round trip must restore the input")
		})
	}
}

func TestEncodeLeavesInputAlone(t *testing.T) {
	raw := textBytes(100 << 10)
	orig := bytes.Clone(raw)
	stored, code := Encode(raw)
	require.Equal(t, CodeZstd, code)
	require.Equal(t, orig, raw)

	// The result must not alias pooled scratch memory: encoding again must
	// not change an earlier result.
	snapshot := bytes.Clone(stored)
	_, _ = Encode(textBytes(200 << 10))
	require.Equal(t, snapshot, stored)
}

func TestIncompressibleIsStoredRaw(t *testing.T) {
	for _, n := range []int{MinSize, 100 << 10, 4 << 20} {
		raw := randomBytes(n, 1)
		stored, code := Encode(raw)
		require.Equal(t, CodeNone, code, "size %d", n)
		require.Same(t, &raw[0], &stored[0], "raw must be returned without a copy")
	}
}

func TestSmallInputsAreNotCompressed(t *testing.T) {
	for _, n := range []int{0, 1, 100, MinSize - 1} {
		// Zeros would compress extremely well if compression was attempted.
		raw := make([]byte, n)
		stored, code := Encode(raw)
		require.Equal(t, CodeNone, code, "size %d", n)
		require.Equal(t, raw, stored)
	}
	_, code := Encode(make([]byte, MinSize))
	require.Equal(t, CodeZstd, code, "MinSize itself is compressed")
}

func TestNinetyFivePercentThreshold(t *testing.T) {
	const n = 1 << 20

	// About 97% random: zstd saves almost nothing, so the result is above 95%.
	_, code := Encode(mixed(n, 97))
	require.Equal(t, CodeNone, code, "97% random data must be stored raw")

	// About 90% random: compressed size is below 95%.
	stored, code := Encode(mixed(n, 90))
	require.Equal(t, CodeZstd, code)
	require.LessOrEqual(t, len(stored), n*95/100)
}

func TestDecodeNone(t *testing.T) {
	raw := randomBytes(1000, 2)
	got, err := Decode(raw, CodeNone, len(raw))
	require.NoError(t, err)
	require.Equal(t, raw, got)

	_, err = Decode(raw, CodeNone, len(raw)-1)
	require.ErrorIs(t, err, ErrRawSize)
	_, err = Decode(raw, CodeNone, len(raw)+1)
	require.ErrorIs(t, err, ErrRawSize)

	got, err = Decode(nil, CodeNone, 0)
	require.NoError(t, err)
	require.Empty(t, got)
}

// zstdFrame compresses data with an independent encoder.
func zstdFrame(t *testing.T, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, enc.Close()) }()
	return enc.EncodeAll(data, nil)
}

func TestDecodeErrors(t *testing.T) {
	raw := textBytes(100 << 10)
	stored, code := Encode(raw)
	require.Equal(t, CodeZstd, code)

	corrupted := bytes.Clone(stored)
	corrupted[len(corrupted)/2] ^= 0xFF

	// A stream without content size in the frame header.
	var streamed bytes.Buffer
	sw, err := zstd.NewWriter(&streamed)
	require.NoError(t, err)
	_, err = sw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, sw.Close())

	tests := []struct {
		name    string
		stored  []byte
		code    int
		rawSize int
		target  error
	}{
		{"rawSize smaller than real", stored, CodeZstd, len(raw) - 1, ErrRawSize},
		{"rawSize much smaller than real", stored, CodeZstd, 10, ErrRawSize},
		{"rawSize larger than real", stored, CodeZstd, len(raw) + 1, ErrRawSize},
		{"rawSize zero", stored, CodeZstd, 0, ErrRawSize},
		{"negative rawSize", stored, CodeZstd, -1, ErrRawSize},
		{"rawSize over the limit", stored, CodeZstd, MaxRawSize + 1, ErrRawSize},
		{"negative rawSize with code 0", nil, CodeNone, -1, ErrRawSize},
		{"unknown code 2", stored, 2, len(raw), ErrUnknownCode},
		{"unknown code -1", stored, -1, len(raw), ErrUnknownCode},
		{"corrupted data", corrupted, CodeZstd, len(raw), ErrCorrupt},
		{"truncated data", stored[:len(stored)/2], CodeZstd, len(raw), ErrCorrupt},
		{"garbage", []byte("this is definitely not a zstd frame"), CodeZstd, 100, ErrCorrupt},
		{"streamed frame bigger than rawSize", streamed.Bytes(), CodeZstd, len(raw) / 2, ErrRawSize},
		{"frame bomb", zstdFrame(t, make([]byte, 32<<20)), CodeZstd, 1 << 20, ErrRawSize},
		{"two frames exceed rawSize", append(zstdFrame(t, raw), zstdFrame(t, raw)...), CodeZstd, len(raw), ErrRawSize},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Decode(tt.stored, tt.code, tt.rawSize)
			require.ErrorIs(t, err, tt.target)
			require.Nil(t, got)
		})
	}

	// The same frames are fine when the announced size is right.
	got, err := Decode(streamed.Bytes(), CodeZstd, len(raw))
	require.NoError(t, err)
	require.Equal(t, raw, got)
}

func TestDecodeEmptyZstd(t *testing.T) {
	got, err := Decode(zstdFrame(t, nil), CodeZstd, 0)
	require.NoError(t, err)
	require.Empty(t, got)
}

// TestPoolsReuseCodecs checks that encoders, decoders and scratch buffers are
// reused: after warm-up the number of allocations per call is a small
// constant and does not depend on creating a codec.
func TestPoolsReuseCodecs(t *testing.T) {
	text := textBytes(256 << 10)
	random := randomBytes(256<<10, 3)
	stored, code := Encode(text)
	require.Equal(t, CodeZstd, code)

	encodeText := testing.AllocsPerRun(50, func() { _, _ = Encode(text) })
	encodeRandom := testing.AllocsPerRun(50, func() { _, _ = Encode(random) })
	decode := testing.AllocsPerRun(50, func() {
		if _, err := Decode(stored, CodeZstd, len(text)); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("allocs per call: Encode(compressible)=%.0f Encode(incompressible)=%.0f Decode=%.0f", encodeText, encodeRandom, decode)

	// A new zstd encoder or decoder costs dozens of allocations per call.
	require.LessOrEqual(t, encodeText, 2.0, "only the result slice may be allocated")
	require.Zero(t, encodeRandom, "an incompressible input must not allocate")
	require.LessOrEqual(t, decode, 3.0, "only the output slice may be allocated")

	newEncoderEveryCall := testing.AllocsPerRun(5, func() {
		e, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
		if err != nil {
			t.Fatal(err)
		}
		_ = e.EncodeAll(text, nil)
		_ = e.Close()
	})
	t.Logf("for comparison, a fresh encoder per call: %.0f allocs", newEncoderEveryCall)
	require.Greater(t, newEncoderEveryCall, encodeText+5, "the pooled path must be clearly cheaper")
}

func TestConcurrentUse(t *testing.T) {
	inputs := [][]byte{textBytes(5000), textBytes(300 << 10), mixed(1<<20, 90), randomBytes(50<<10, 4)}

	var wg sync.WaitGroup
	errs := make(chan error, 8*len(inputs))
	for range 8 {
		for _, raw := range inputs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 5 {
					stored, code := Encode(raw)
					got, err := Decode(stored, code, len(raw))
					switch {
					case err != nil:
						errs <- err
						return
					case !bytes.Equal(got, raw):
						errs <- fmt.Errorf("round trip mismatch for %d bytes", len(raw))
						return
					}
				}
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func BenchmarkEncode(b *testing.B) {
	raw := textBytes(1 << 20)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_, _ = Encode(raw)
	}
}

func BenchmarkDecode(b *testing.B) {
	raw := textBytes(1 << 20)
	stored, _ := Encode(raw)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := Decode(stored, CodeZstd, len(raw)); err != nil {
			b.Fatal(err)
		}
	}
}

func TestEncodeZstdAlwaysCompresses(t *testing.T) {
	// Even two bytes are stored as a zstd frame, which Decode reads (02 §5.3).
	for _, raw := range [][]byte{[]byte("[]"), textBytes(100), randomBytes(5000, 3), {}} {
		stored, err := EncodeZstd(raw)
		require.NoError(t, err)
		got, err := Decode(stored, CodeZstd, len(raw))
		require.NoError(t, err)
		require.Equal(t, len(raw), len(got))
		if len(raw) > 0 {
			require.Equal(t, raw, got)
		}
	}
	// A call must not change the input.
	in := []byte("[]")
	_, err := EncodeZstd(in)
	require.NoError(t, err)
	require.Equal(t, "[]", string(in))
}

func TestDecodeFrame(t *testing.T) {
	for _, n := range []int{0, 2, 100, 5000, 1 << 20} {
		raw := bytes.Repeat([]byte("ab"), n/2)
		packed, err := EncodeZstd(raw)
		require.NoError(t, err)
		got, err := DecodeFrame(packed)
		require.NoError(t, err, n)
		require.Equal(t, len(raw), len(got), n)
	}
	_, err := DecodeFrame([]byte("not zstd at all"))
	require.ErrorIs(t, err, ErrCorrupt)

	// A frame that expands beyond MaxRawSize is refused while decoding.
	big, err := EncodeZstd(make([]byte, MaxRawSize+1))
	require.NoError(t, err)
	_, err = DecodeFrame(big)
	require.ErrorIs(t, err, ErrRawSize)
}
