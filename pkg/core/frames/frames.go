// Package frames implements the binary stream of chunks used by the batch
// upload and download endpoints (see docs/plan/03-server-api.md §13).
//
// A stream is a sequence of frames without any header, up to EOF:
//
//	Frame = Hash[32] | Compression[1] | RawSize[uint32 LE] | StoredSize[uint32 LE] | Data[StoredSize]
//
// Hash is the BLAKE3 hash of the uncompressed chunk, Compression is a code of
// package compress (0 or 1), RawSize is the uncompressed size and Data holds
// the stored (possibly compressed) bytes.
package frames

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"avcs/pkg/core/hash"
)

const (
	// ContentType is the media type of a frame stream.
	ContentType = "application/vnd.avcs.frames"

	// HeaderSize is the size of the fixed part of a frame in bytes.
	HeaderSize = hash.Size + 1 + 4 + 4

	// MaxRawSize is the largest uncompressed size of a frame.
	MaxRawSize = 8 << 20
	// MaxOverhead is how much larger than RawSize the stored data may be.
	MaxOverhead = 64 << 10
)

// ErrInvalidFrame is wrapped by errors that report a frame violating the format limits.
var ErrInvalidFrame = errors.New("invalid frame")

// Frame is one chunk of a stream.
type Frame struct {
	// Hash is the BLAKE3 hash of the uncompressed chunk.
	Hash hash.Hash
	// Compression is the compression code of Data: 0 (none) or 1 (zstd).
	Compression int
	// RawSize is the uncompressed size of the chunk in bytes.
	RawSize int
	// Data holds the stored bytes; its length is the stored size. A Frame
	// returned by Reader.Next shares its buffer with the Reader.
	Data []byte
}

// check validates the numeric fields against the limits of the format.
func check(code, rawSize, storedSize int) error {
	switch {
	case code != 0 && code != 1:
		return fmt.Errorf("%w: compression code %d", ErrInvalidFrame, code)
	case rawSize < 0 || rawSize > MaxRawSize:
		return fmt.Errorf("%w: raw size %d", ErrInvalidFrame, rawSize)
	case storedSize < 0 || storedSize > rawSize+MaxOverhead:
		return fmt.Errorf("%w: stored size %d for raw size %d", ErrInvalidFrame, storedSize, rawSize)
	}
	return nil
}

// Writer writes a stream of frames. It does not buffer: each frame is written
// with two Write calls (header, data), so wrap an unbuffered destination in a
// bufio.Writer if that matters. After a write error the stream is broken and
// the Writer keeps returning that error.
type Writer struct {
	w      io.Writer
	err    error
	header [HeaderSize]byte // a field, not a local: a local would escape through the io.Writer interface
}

// NewWriter returns a Writer that writes to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

// WriteFrame writes one frame. code is the compression code of stored,
// rawSize the uncompressed size of the chunk with hash h. Arguments that
// violate the format limits are rejected with ErrInvalidFrame before anything
// is written.
func (fw *Writer) WriteFrame(h hash.Hash, code int, rawSize int, stored []byte) error {
	if fw.err != nil {
		return fw.err
	}
	if err := check(code, rawSize, len(stored)); err != nil {
		return err
	}

	header := &fw.header
	copy(header[:], h[:])
	header[hash.Size] = byte(code)                                           //nolint:gosec // G115: check allows only 0 and 1
	binary.LittleEndian.PutUint32(header[hash.Size+1:], uint32(rawSize))     //nolint:gosec // G115: the values were checked by check
	binary.LittleEndian.PutUint32(header[hash.Size+5:], uint32(len(stored))) //nolint:gosec // G115: the values were checked by check

	if _, err := fw.w.Write(header[:]); err != nil {
		fw.err = fmt.Errorf("write frame header: %w", err)
		return fw.err
	}
	if len(stored) > 0 {
		if _, err := fw.w.Write(stored); err != nil {
			fw.err = fmt.Errorf("write frame data: %w", err)
			return fw.err
		}
	}
	return nil
}

// Reader reads a stream of frames. After any error, including io.EOF, the
// Reader keeps returning that error.
type Reader struct {
	r      io.Reader
	buf    []byte
	err    error
	header [HeaderSize]byte // a field, not a local: a local would escape through the io.Reader interface
}

// NewReader returns a Reader that reads from r.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: r}
}

// Next returns the next frame. The Data of the frame is only valid until the
// next call to Next.
//
// It returns io.EOF exactly when the stream ends on a frame boundary and
// io.ErrUnexpectedEOF when it ends in the middle of a frame. A frame that
// violates the format limits yields an error that wraps ErrInvalidFrame;
// nothing is allocated for it. Errors of the underlying reader are wrapped.
func (fr *Reader) Next() (Frame, error) {
	if fr.err != nil {
		return Frame{}, fr.err
	}
	f, err := fr.next()
	if err != nil {
		fr.err = err
		return Frame{}, err
	}
	return f, nil
}

func (fr *Reader) next() (Frame, error) {
	header := &fr.header
	if _, err := io.ReadFull(fr.r, header[:]); err != nil {
		return Frame{}, mapReadError(err, "read frame header")
	}

	var f Frame
	copy(f.Hash[:], header[:hash.Size])
	f.Compression = int(header[hash.Size])
	rawSize := binary.LittleEndian.Uint32(header[hash.Size+1:])
	storedSize := binary.LittleEndian.Uint32(header[hash.Size+5:])

	// Compare as uint32 first, so that the conversion to int below is exact on every platform.
	if rawSize > MaxRawSize || storedSize > MaxRawSize+MaxOverhead {
		return Frame{}, fmt.Errorf("%w: raw size %d, stored size %d", ErrInvalidFrame, rawSize, storedSize)
	}
	f.RawSize = int(rawSize)
	if err := check(f.Compression, f.RawSize, int(storedSize)); err != nil {
		return Frame{}, err
	}

	if cap(fr.buf) < int(storedSize) {
		fr.buf = make([]byte, storedSize)
	}
	f.Data = fr.buf[:storedSize]
	if _, err := io.ReadFull(fr.r, f.Data); err != nil {
		if errors.Is(err, io.EOF) {
			// The header was complete, so a stream that ends here is cut short.
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, mapReadError(err, "read frame data")
	}
	return f, nil
}

// mapReadError returns io.EOF and io.ErrUnexpectedEOF unchanged and wraps
// every other error with context.
func mapReadError(err error, what string) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}
