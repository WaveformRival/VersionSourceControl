package rpcproto_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/rpcproto"
)

func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func TestFrameLayoutIsLittleEndianLength(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, rpcproto.NewWriter(&buf).WriteFrame([]byte("hello")))
	require.Equal(t, []byte{5, 0, 0, 0, 'h', 'e', 'l', 'l', 'o'}, buf.Bytes())

	buf.Reset()
	require.NoError(t, rpcproto.NewWriter(&buf).WriteFrame(pattern(0x010203)))
	require.Equal(t, []byte{0x03, 0x02, 0x01, 0x00}, buf.Bytes()[:4])
}

func TestFrameRoundTripOnNetPipe(t *testing.T) {
	sizes := []int{0, 1, 100, 65535, 65536, 65537, 1 << 20, 1<<20 + 1, 10 << 20}
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })

	done := make(chan error, 1)
	go func() {
		w := rpcproto.NewWriter(a)
		for _, n := range sizes {
			if err := w.WriteFrame(pattern(n)); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()

	r := rpcproto.NewReader(b)
	for _, n := range sizes {
		got, err := r.Next()
		require.NoError(t, err, "size %d", n)
		require.Len(t, got, n)
		require.True(t, bytes.Equal(pattern(n), got), "size %d", n)
	}
	require.NoError(t, <-done)
}

func TestFrameOfMaximumSize(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	payload := make([]byte, rpcproto.MaxFrameSize)
	payload[0], payload[len(payload)-1] = 1, 2

	done := make(chan error, 1)
	go func() { done <- rpcproto.NewWriter(a).WriteFrame(payload) }()

	got, err := rpcproto.NewReader(b).Next()
	require.NoError(t, err)
	require.Len(t, got, rpcproto.MaxFrameSize)
	require.Equal(t, byte(1), got[0])
	require.Equal(t, byte(2), got[len(got)-1])
	require.NoError(t, <-done)
}

func TestWriterRejectsOversizedFrameBeforeWriting(t *testing.T) {
	var buf bytes.Buffer
	err := rpcproto.NewWriter(&buf).WriteFrame(make([]byte, rpcproto.MaxFrameSize+1))
	require.ErrorIs(t, err, rpcproto.ErrFrameTooLarge)
	require.Zero(t, buf.Len(), "nothing may be written")
}

func TestReaderRejectsOversizedHeaderWithoutReadingBody(t *testing.T) {
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], rpcproto.MaxFrameSize+1)
	src := bytes.NewReader(append(hdr[:], bytes.Repeat([]byte{1}, 1000)...))

	_, err := rpcproto.NewReader(src).Next()
	require.ErrorIs(t, err, rpcproto.ErrFrameTooLarge)
	require.Equal(t, 1000, src.Len(), "the body must not be consumed")

	binary.LittleEndian.PutUint32(hdr[:], 0xFFFFFFFF)
	_, err = rpcproto.NewReader(bytes.NewReader(hdr[:])).Next()
	require.ErrorIs(t, err, rpcproto.ErrFrameTooLarge)
}

func TestOversizedFrameOnNetPipeIsAnError(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	go func() {
		var hdr [4]byte
		binary.LittleEndian.PutUint32(hdr[:], rpcproto.MaxFrameSize+1)
		_, _ = a.Write(hdr[:]) // the error is visible on the reading side
	}()
	_, err := rpcproto.NewReader(b).Next()
	require.ErrorIs(t, err, rpcproto.ErrFrameTooLarge)
}

func TestTruncatedStreamErrors(t *testing.T) {
	var buf bytes.Buffer
	w := rpcproto.NewWriter(&buf)
	require.NoError(t, w.WriteFrame([]byte("first")))
	require.NoError(t, w.WriteFrame(pattern(300)))
	full := buf.Bytes()
	boundary := 4 + len("first")

	for cut := 0; cut <= len(full); cut++ {
		r := rpcproto.NewReader(bytes.NewReader(full[:cut]))
		var err error
		frames := 0
		for {
			_, err = r.Next()
			if err != nil {
				break
			}
			frames++
		}
		switch cut {
		case 0, boundary, len(full):
			require.ErrorIs(t, err, io.EOF, "cut at %d: a clean end", cut)
			require.NotErrorIs(t, err, io.ErrUnexpectedEOF)
		default:
			require.ErrorIs(t, err, io.ErrUnexpectedEOF, "cut at %d", cut)
		}
	}
}

func TestLyingHeaderDoesNotAllocateTheAnnouncedSize(t *testing.T) {
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], rpcproto.MaxFrameSize) // 64 MiB announced
	stream := append(hdr[:], bytes.Repeat([]byte{7}, 10)...)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := rpcproto.NewReader(bytes.NewReader(stream)).Next()
	runtime.ReadMemStats(&after)

	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(8<<20),
		"the buffer must grow with the bytes that arrive")
}

func TestReaderReusesItsBuffer(t *testing.T) {
	var buf bytes.Buffer
	w := rpcproto.NewWriter(&buf)
	for i := 0; i < 3; i++ {
		require.NoError(t, w.WriteFrame(bytes.Repeat([]byte{byte('a' + i)}, 100)))
	}
	r := rpcproto.NewReader(&buf)
	for i := 0; i < 3; i++ {
		got, err := r.Next()
		require.NoError(t, err)
		require.Equal(t, bytes.Repeat([]byte{byte('a' + i)}, 100), got)
	}
	_, err := r.Next()
	require.ErrorIs(t, err, io.EOF)
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestWriterReportsWriteFailures(t *testing.T) {
	require.ErrorIs(t, rpcproto.NewWriter(shortWriter{}).WriteFrame([]byte("x")), io.ErrShortWrite)
	require.ErrorIs(t, rpcproto.NewWriter(shortWriter{}).WriteFrame(pattern(100000)), io.ErrShortWrite)
	require.Error(t, rpcproto.NewWriter(failWriter{}).WriteFrame([]byte("x")))
	require.Error(t, rpcproto.NewWriter(failWriter{}).WriteFrame(pattern(100000)))
}

func FuzzReader(f *testing.F) {
	var buf bytes.Buffer
	w := rpcproto.NewWriter(&buf)
	_ = w.WriteFrame([]byte(`{"id":"1","method":"x"}`)) // seed corpus only
	f.Add(buf.Bytes())
	f.Add([]byte{})
	f.Add([]byte{0xFF, 0xFF, 0xFF, 0xFF})
	f.Add([]byte{5, 0, 0, 0, 'a'})
	f.Fuzz(func(t *testing.T, data []byte) {
		r := rpcproto.NewReader(bytes.NewReader(data))
		for i := 0; i < 1000; i++ {
			p, err := r.Next()
			if err != nil {
				return
			}
			if len(p) > rpcproto.MaxFrameSize {
				t.Fatalf("frame of %d bytes", len(p))
			}
		}
	})
}
