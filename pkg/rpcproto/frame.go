// Package rpcproto defines the protocol of the agent's named pipe (see
// docs/plan/04-agent.md §11–§13): framing, message envelope, method names,
// error codes and the DTOs of every method and event. It does not depend on
// the operating system, so the agent, the desktop app and the tests share it.
package rpcproto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// MaxFrameSize is the largest payload of one frame (04 §11.2).
const MaxFrameSize = 64 << 20

// Protocol is the protocol version reported by agent.hello.
const Protocol = 1

// headerSize is the size of the length prefix.
const headerSize = 4

// smallFrame is the size up to which a frame is sent with one Write call.
const smallFrame = 64 << 10

// growStep bounds how much memory a reader commits before the bytes of a
// large frame have actually arrived.
const growStep = 1 << 20

// ErrFrameTooLarge is returned for a frame longer than MaxFrameSize. After
// it the connection must be closed: the stream is not usable.
var ErrFrameTooLarge = errors.New("rpcproto: frame is too large")

// Writer writes frames: [length: uint32 little-endian][payload]. It is not
// safe for concurrent use.
type Writer struct {
	w   io.Writer
	buf []byte
}

// NewWriter returns a Writer that writes to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

// WriteFrame writes one frame. A payload over MaxFrameSize is rejected
// before anything is written.
func (w *Writer) WriteFrame(payload []byte) error {
	if len(payload) > MaxFrameSize {
		return fmt.Errorf("%w: %d bytes", ErrFrameTooLarge, len(payload))
	}
	n := uint32(len(payload)) //nolint:gosec // G115: checked against MaxFrameSize above
	if len(payload) <= smallFrame {
		// One Write keeps a small frame in one pipe operation.
		w.buf = append(w.buf[:0], 0, 0, 0, 0)
		binary.LittleEndian.PutUint32(w.buf, n)
		w.buf = append(w.buf, payload...)
		return writeAll(w.w, w.buf)
	}
	var hdr [headerSize]byte
	binary.LittleEndian.PutUint32(hdr[:], n)
	if err := writeAll(w.w, hdr[:]); err != nil {
		return err
	}
	return writeAll(w.w, payload)
}

func writeAll(w io.Writer, p []byte) error {
	n, err := w.Write(p)
	if err != nil {
		return err
	}
	if n < len(p) {
		return io.ErrShortWrite
	}
	return nil
}

// Reader reads frames written by Writer. It is not safe for concurrent use.
type Reader struct {
	r   io.Reader
	hdr [headerSize]byte
	buf []byte
}

// NewReader returns a Reader that reads from r.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: r}
}

// Next reads the next frame. It returns io.EOF only when the stream ends
// exactly between frames and io.ErrUnexpectedEOF when it ends inside one. A
// length over MaxFrameSize gives ErrFrameTooLarge without reading the body.
// The returned slice is valid until the next call.
func (r *Reader) Next() ([]byte, error) {
	if _, err := io.ReadFull(r.r, r.hdr[:]); err != nil {
		return nil, err // io.EOF if nothing was read, io.ErrUnexpectedEOF inside the header
	}
	n := binary.LittleEndian.Uint32(r.hdr[:])
	if n > MaxFrameSize {
		return nil, fmt.Errorf("%w: header announces %d bytes", ErrFrameTooLarge, n)
	}
	size := int(n)
	// The length comes from the peer: grow the buffer while the bytes arrive
	// instead of allocating the announced size at once.
	r.buf = r.buf[:0]
	for len(r.buf) < size {
		chunk := min(size-len(r.buf), growStep)
		start := len(r.buf)
		r.buf = append(r.buf, make([]byte, chunk)...)
		if _, err := io.ReadFull(r.r, r.buf[start:]); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
	return r.buf, nil
}
