// Package compress implements the optional zstd compression of stored chunks
// (see docs/plan/02-storage-model.md §4).
//
// Encoders and decoders are pooled, so they are created once per concurrent
// caller and reused for the rest of the process lifetime.
package compress

import (
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// Compression codes stored next to every chunk.
const (
	// CodeNone marks bytes that are stored as is.
	CodeNone = 0
	// CodeZstd marks bytes stored as a single zstd frame.
	CodeZstd = 1
)

const (
	// MinSize is the smallest input Encode tries to compress.
	MinSize = 4096
	// MaxRawSize is the largest uncompressed size Decode accepts. It bounds
	// the memory a corrupt or hostile size field can make Decode allocate.
	MaxRawSize = 64 << 20

	// maxScratch is the largest scratch buffer kept in the pool.
	maxScratch = 16 << 20
)

var (
	// ErrUnknownCode is returned by Decode for a compression code other than
	// CodeNone and CodeZstd.
	ErrUnknownCode = errors.New("unknown compression code")
	// ErrRawSize is returned by Decode when the stored data does not decode to
	// exactly the announced uncompressed size, or when that size is invalid.
	ErrRawSize = errors.New("uncompressed size mismatch")
	// ErrCorrupt is returned by Decode when zstd data cannot be decoded.
	ErrCorrupt = errors.New("corrupt compressed data")
)

var (
	encoderPool = sync.Pool{New: func() any {
		e, err := zstd.NewWriter(nil,
			zstd.WithEncoderLevel(zstd.SpeedDefault),
			zstd.WithEncoderConcurrency(1),
		)
		if err != nil {
			return err
		}
		return e
	}}
	decoderPool = sync.Pool{New: func() any {
		d, err := zstd.NewReader(nil,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxMemory(MaxRawSize),
			zstd.WithDecodeAllCapLimit(true),
		)
		if err != nil {
			return err
		}
		return d
	}}
	// frameDecoderPool serves DecodeFrame for frames of unknown size: the
	// decoder itself refuses output beyond MaxRawSize.
	frameDecoderPool = sync.Pool{New: func() any {
		d, err := zstd.NewReader(nil,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxMemory(MaxRawSize),
		)
		if err != nil {
			return err
		}
		return d
	}}
	// scratchPool holds buffers for trial compression, so that an input that
	// does not compress well costs no allocation.
	scratchPool = sync.Pool{New: func() any { return new([]byte) }}
)

// Encode returns the bytes to store for raw and their compression code.
//
// Inputs shorter than MinSize are returned unchanged with CodeNone. Larger
// inputs are compressed with zstd; if the result is more than 95% of the
// input size, raw is returned unchanged with CodeNone. In every case where
// CodeNone is returned, the result is raw itself, not a copy.
func Encode(raw []byte) (stored []byte, code int) {
	if len(raw) < MinSize {
		return raw, CodeNone
	}
	enc, ok := encoderPool.Get().(*zstd.Encoder)
	if !ok {
		// The encoder could not be created; storing uncompressed is always valid.
		return raw, CodeNone
	}
	defer encoderPool.Put(enc)

	sp := scratchPool.Get().(*[]byte)
	defer scratchPool.Put(sp)

	out := enc.EncodeAll(raw, (*sp)[:0])
	if cap(out) <= maxScratch {
		*sp = out[:0]
	}
	if len(out) > len(raw)*95/100 {
		return raw, CodeNone
	}
	return append([]byte(nil), out...), CodeZstd
}

// EncodeZstd always compresses raw with zstd, without the size and ratio
// heuristic of Encode. Trees are stored this way (02 §5.3): their code is
// always CodeZstd, even for the two bytes of the empty tree.
func EncodeZstd(raw []byte) ([]byte, error) {
	enc, ok := encoderPool.Get().(*zstd.Encoder)
	if !ok {
		return nil, errors.New("create zstd encoder")
	}
	defer encoderPool.Put(enc)
	return enc.EncodeAll(raw, nil), nil
}

// Decode returns the uncompressed bytes of stored, which must decode to
// exactly rawSize bytes. For CodeNone the result is stored itself, not a copy.
//
// Decoding stops with an error as soon as the output would exceed rawSize, so
// a small hostile input cannot expand beyond the announced size. rawSize must
// be in [0, MaxRawSize].
func Decode(stored []byte, code int, rawSize int) ([]byte, error) {
	if rawSize < 0 || rawSize > MaxRawSize {
		return nil, fmt.Errorf("%w: invalid size %d", ErrRawSize, rawSize)
	}
	switch code {
	case CodeNone:
		if len(stored) != rawSize {
			return nil, fmt.Errorf("%w: stored %d bytes, want %d", ErrRawSize, len(stored), rawSize)
		}
		return stored, nil
	case CodeZstd:
		return decodeZstd(stored, rawSize)
	default:
		return nil, fmt.Errorf("%w: %d", ErrUnknownCode, code)
	}
}

// DecodeFrame decodes a single zstd frame that is stored without a separate
// size, such as the trees of 02 §5.3. The encoder omits the content size of
// small frames, so the size is taken from the header when it is there and is
// otherwise bounded by MaxRawSize while decoding.
func DecodeFrame(stored []byte) ([]byte, error) {
	var h zstd.Header
	if err := h.Decode(stored); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if h.HasFCS {
		if h.FrameContentSize > MaxRawSize {
			return nil, fmt.Errorf("%w: invalid size %d", ErrRawSize, h.FrameContentSize)
		}
		return decodeZstd(stored, int(h.FrameContentSize))
	}
	dec, ok := frameDecoderPool.Get().(*zstd.Decoder)
	if !ok {
		return nil, errors.New("create zstd decoder")
	}
	defer frameDecoderPool.Put(dec)
	out, err := dec.DecodeAll(stored, nil)
	switch {
	case errors.Is(err, zstd.ErrDecoderSizeExceeded), errors.Is(err, zstd.ErrFrameSizeExceeded):
		return nil, fmt.Errorf("%w: %w", ErrRawSize, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	return out, nil
}

func decodeZstd(stored []byte, rawSize int) ([]byte, error) {
	dec, ok := decoderPool.Get().(*zstd.Decoder)
	if !ok {
		return nil, errors.New("create zstd decoder")
	}
	defer decoderPool.Put(dec)

	// With WithDecodeAllCapLimit the capacity of dst is the output limit.
	out, err := dec.DecodeAll(stored, make([]byte, 0, rawSize))
	switch {
	case errors.Is(err, zstd.ErrDecoderSizeExceeded), errors.Is(err, zstd.ErrFrameSizeExceeded),
		errors.Is(err, zstd.ErrFrameSizeMismatch):
		return nil, fmt.Errorf("%w: %w", ErrRawSize, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	case len(out) != rawSize:
		return nil, fmt.Errorf("%w: decoded %d bytes, want %d", ErrRawSize, len(out), rawSize)
	}
	return out, nil
}
