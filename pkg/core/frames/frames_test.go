package frames

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"

	"avcs/pkg/core/hash"
)

type testFrame struct {
	hash    hash.Hash
	code    int
	rawSize int
	stored  []byte
}

func randomBytes(n int, seed byte) []byte {
	var key [32]byte
	key[0] = seed
	b := make([]byte, n)
	// ChaCha8.Read never fails.
	_, _ = rand.NewChaCha8(key).Read(b)
	return b
}

func sampleFrames() []testFrame {
	var out []testFrame
	add := func(code, raw, stored int, seed byte) {
		data := randomBytes(stored, seed)
		out = append(out, testFrame{hash.Sum(data), code, raw, data})
	}
	add(0, 100, 100, 1)
	add(1, 4096, 1000, 2)
	add(0, 1, 1, 3)
	add(1, 1<<20, 300<<10, 4)
	add(0, 0, 0, 5) // an empty chunk
	add(0, 65536, 65536, 6)
	return out
}

func encode(t testing.TB, in []testFrame) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := NewWriter(&buf)
	for _, f := range in {
		require.NoError(t, w.WriteFrame(f.hash, f.code, f.rawSize, f.stored))
	}
	return buf.Bytes()
}

func requireSameFrame(t *testing.T, want testFrame, got Frame) {
	t.Helper()
	require.Equal(t, want.hash, got.Hash)
	require.Equal(t, want.code, got.Compression)
	require.Equal(t, want.rawSize, got.RawSize)
	require.True(t, bytes.Equal(want.stored, got.Data), "data differs")
}

func TestConstants(t *testing.T) {
	require.Equal(t, 41, HeaderSize)
	require.Equal(t, 8<<20, MaxRawSize)
	require.Equal(t, 64<<10, MaxOverhead)
	require.Equal(t, "application/vnd.avcs.frames", ContentType)
}

func TestWireFormat(t *testing.T) {
	h := hash.Sum([]byte("abc"))
	stored := []byte{0xAA, 0xBB, 0xCC}

	var buf bytes.Buffer
	require.NoError(t, NewWriter(&buf).WriteFrame(h, 1, 0x01020304&0xFFFFF, stored))

	// 0x01020304 & 0xFFFFF = 0x20304: RawSize is below the 8 MiB limit.
	want := append([]byte{}, h[:]...)
	want = append(want, 1)                   // Compression
	want = append(want, 0x04, 0x03, 0x02, 0) // RawSize, little endian
	want = append(want, 3, 0, 0, 0)          // StoredSize, little endian
	want = append(want, stored...)
	require.Equal(t, want, buf.Bytes())
	require.Len(t, buf.Bytes(), HeaderSize+3)
}

func TestRoundTrip(t *testing.T) {
	in := sampleFrames()
	stream := encode(t, in)

	r := NewReader(bytes.NewReader(stream))
	for i, want := range in {
		got, err := r.Next()
		require.NoError(t, err, "frame %d", i)
		requireSameFrame(t, want, got)
	}
	_, err := r.Next()
	require.Equal(t, io.EOF, err, "io.EOF exactly at a frame boundary")

	// The error is sticky.
	_, err = r.Next()
	require.Equal(t, io.EOF, err)
}

func TestEmptyStream(t *testing.T) {
	_, err := NewReader(bytes.NewReader(nil)).Next()
	require.Equal(t, io.EOF, err)
}

func TestLimitsAreInclusive(t *testing.T) {
	h := hash.Sum(nil)
	// The largest frame: 8 MiB of raw data stored in 8 MiB + 64 KiB.
	stored := make([]byte, MaxRawSize+MaxOverhead)

	var buf bytes.Buffer
	require.NoError(t, NewWriter(&buf).WriteFrame(h, 1, MaxRawSize, stored))
	got, err := NewReader(&buf).Next()
	require.NoError(t, err)
	require.Equal(t, MaxRawSize, got.RawSize)
	require.Len(t, got.Data, MaxRawSize+MaxOverhead)
}

// TestTruncation cuts a stream at every possible length: only the cuts on a
// frame boundary may end with io.EOF.
func TestTruncation(t *testing.T) {
	in := []testFrame{
		{hash.Sum([]byte("1")), 0, 5, []byte("12345")},
		{hash.Sum([]byte("2")), 1, 100, []byte("abcdefghij")},
		{hash.Sum([]byte("3")), 0, 0, nil},
		{hash.Sum([]byte("4")), 0, 3, []byte("xyz")},
	}
	stream := encode(t, in)

	boundaries := map[int]int{0: 0} // stream offset -> number of complete frames
	off := 0
	for i, f := range in {
		off += HeaderSize + len(f.stored)
		boundaries[off] = i + 1
	}
	require.Equal(t, len(stream), off)

	for cut := 0; cut <= len(stream); cut++ {
		r := NewReader(bytes.NewReader(stream[:cut]))
		frames := 0
		var err error
		for {
			var f Frame
			f, err = r.Next()
			if err != nil {
				break
			}
			requireSameFrame(t, in[frames], f)
			frames++
		}

		if want, ok := boundaries[cut]; ok {
			require.Equal(t, io.EOF, err, "cut at %d (boundary)", cut)
			require.Equal(t, want, frames, "cut at %d", cut)
		} else {
			require.Equal(t, io.ErrUnexpectedEOF, err, "cut at %d (inside a frame)", cut)
		}
	}
}

func TestInvalidFrames(t *testing.T) {
	header := func(code byte, raw, stored uint32) []byte {
		b := make([]byte, HeaderSize)
		b[hash.Size] = code
		binary.LittleEndian.PutUint32(b[hash.Size+1:], raw)
		binary.LittleEndian.PutUint32(b[hash.Size+5:], stored)
		return b
	}
	tests := []struct {
		name string
		in   []byte
	}{
		{"compression code 2", header(2, 10, 10)},
		{"compression code 255", header(255, 10, 10)},
		{"raw size over the limit", header(0, MaxRawSize+1, 10)},
		{"raw size 4 GiB - 1", header(0, 0xFFFFFFFF, 10)},
		{"stored size over raw+64KiB", header(1, 100, 100+MaxOverhead+1)},
		{"stored size 4 GiB - 1", header(1, 100, 0xFFFFFFFF)},
		{"stored size over the absolute limit", header(1, MaxRawSize, MaxRawSize+MaxOverhead+1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Data after the header must not be needed to detect the problem.
			r := NewReader(bytes.NewReader(tt.in))
			_, err := r.Next()
			require.ErrorIs(t, err, ErrInvalidFrame)

			// The stream is out of sync after that: the error is sticky.
			_, err2 := r.Next()
			require.Equal(t, err, err2)
		})
	}
}

func TestInvalidFrameDoesNotAllocate(t *testing.T) {
	header := make([]byte, HeaderSize)
	binary.LittleEndian.PutUint32(header[hash.Size+1:], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(header[hash.Size+5:], 0xFFFFFFFF)

	var sink error
	allocs := testing.AllocsPerRun(20, func() {
		_, sink = NewReader(bytes.NewReader(header)).Next()
	})
	require.ErrorIs(t, sink, ErrInvalidFrame)
	require.Less(t, allocs, 10.0, "a hostile size must not make the reader allocate a buffer")
}

func TestWriterRejectsInvalidArguments(t *testing.T) {
	h := hash.Sum(nil)
	tests := []struct {
		name    string
		code    int
		rawSize int
		stored  []byte
	}{
		{"code 2", 2, 10, make([]byte, 10)},
		{"negative code", -1, 10, make([]byte, 10)},
		{"negative raw size", 0, -1, nil},
		{"raw size over the limit", 0, MaxRawSize + 1, nil},
		{"stored larger than raw+64KiB", 1, 10, make([]byte, 10+MaxOverhead+1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			w := NewWriter(&buf)
			err := w.WriteFrame(h, tt.code, tt.rawSize, tt.stored)
			require.ErrorIs(t, err, ErrInvalidFrame)
			require.Zero(t, buf.Len(), "nothing may be written for invalid arguments")

			// Invalid arguments do not break the stream.
			require.NoError(t, w.WriteFrame(h, 0, 3, []byte("abc")))
			require.Equal(t, HeaderSize+3, buf.Len())
		})
	}
}

// failingWriter accepts n bytes and then fails.
type failingWriter struct {
	left int
	err  error
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if len(p) <= f.left {
		f.left -= len(p)
		return len(p), nil
	}
	n := f.left
	f.left = 0
	return n, f.err
}

func TestWriterErrorsAreSticky(t *testing.T) {
	boom := errors.New("disk full")
	h := hash.Sum(nil)

	for _, limit := range []int{0, 10, HeaderSize - 1, HeaderSize, HeaderSize + 2} {
		w := NewWriter(&failingWriter{left: limit, err: boom})
		err := w.WriteFrame(h, 0, 5, []byte("12345"))
		require.ErrorIs(t, err, boom, "limit %d", limit)

		err2 := w.WriteFrame(h, 0, 1, []byte("x"))
		require.Equal(t, err, err2, "a broken stream stays broken (limit %d)", limit)
	}
}

func TestReaderPassesOnUnderlyingErrors(t *testing.T) {
	boom := errors.New("connection reset")
	stream := encode(t, sampleFrames()[:2])

	t.Run("in the header", func(t *testing.T) {
		r := NewReader(io.MultiReader(bytes.NewReader(stream[:10]), iotest.ErrReader(boom)))
		_, err := r.Next()
		require.ErrorIs(t, err, boom)
		require.NotEqual(t, io.ErrUnexpectedEOF, err)
	})
	t.Run("in the data", func(t *testing.T) {
		r := NewReader(io.MultiReader(bytes.NewReader(stream[:HeaderSize+5]), iotest.ErrReader(boom)))
		_, err := r.Next()
		require.ErrorIs(t, err, boom)
	})
	t.Run("between frames", func(t *testing.T) {
		first := HeaderSize + len(sampleFrames()[0].stored)
		r := NewReader(io.MultiReader(bytes.NewReader(stream[:first]), iotest.ErrReader(boom)))
		_, err := r.Next()
		require.NoError(t, err)
		_, err = r.Next()
		require.ErrorIs(t, err, boom)
	})
}

func TestSlowReaders(t *testing.T) {
	in := sampleFrames()
	stream := encode(t, in)

	wrappers := map[string]func(io.Reader) io.Reader{
		"one byte": iotest.OneByteReader,
		"half":     iotest.HalfReader,
		"data+EOF": iotest.DataErrReader,
	}
	for name, wrap := range wrappers {
		t.Run(name, func(t *testing.T) {
			r := NewReader(wrap(bytes.NewReader(stream)))
			for i, want := range in {
				got, err := r.Next()
				require.NoError(t, err, "frame %d", i)
				requireSameFrame(t, want, got)
			}
			_, err := r.Next()
			require.Equal(t, io.EOF, err)
		})
	}
}

func TestReaderReusesItsBuffer(t *testing.T) {
	var in []testFrame
	for i := range 50 {
		data := randomBytes(64<<10, byte(i))
		in = append(in, testFrame{hash.Sum(data), 0, len(data), data})
	}
	stream := encode(t, in)

	allocs := testing.AllocsPerRun(5, func() {
		r := NewReader(bytes.NewReader(stream))
		for {
			if _, err := r.Next(); err != nil {
				return
			}
		}
	})
	// A new buffer per frame would be 50 allocations.
	require.Less(t, allocs, 10.0)
}

// TestStreaming sends frames through a pipe, as the HTTP body of a batch upload does.
func TestStreaming(t *testing.T) {
	in := sampleFrames()
	pr, pw := io.Pipe()

	go func() {
		w := NewWriter(pw)
		for _, f := range in {
			if err := w.WriteFrame(f.hash, f.code, f.rawSize, f.stored); err != nil {
				_ = pw.CloseWithError(err) // the reader side reports the failure
				return
			}
		}
		_ = pw.Close() // Close on a pipe always returns nil
	}()

	r := NewReader(pr)
	for i, want := range in {
		got, err := r.Next()
		require.NoError(t, err, "frame %d", i)
		requireSameFrame(t, want, got)
	}
	_, err := r.Next()
	require.Equal(t, io.EOF, err)
}

// FuzzReader feeds arbitrary bytes to the Reader. Whatever it accepts must
// respect the limits and re-encode to exactly the bytes it was read from.
func FuzzReader(f *testing.F) {
	f.Add([]byte{})
	f.Add(encode(f, sampleFrames()[:3]))
	f.Add(encode(f, sampleFrames())[:50])
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data))
		var out bytes.Buffer
		w := NewWriter(&out)
		for {
			fr, err := r.Next()
			if err != nil {
				break
			}
			require.LessOrEqual(t, fr.RawSize, MaxRawSize)
			require.LessOrEqual(t, len(fr.Data), fr.RawSize+MaxOverhead)
			require.NoError(t, w.WriteFrame(fr.Hash, fr.Compression, fr.RawSize, fr.Data))
		}
		require.True(t, bytes.HasPrefix(data, out.Bytes()), "accepted frames must re-encode to the input prefix")
	})
}
