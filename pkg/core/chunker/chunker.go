// Package chunker splits a byte stream into content-defined chunks and
// computes the blob hash of the whole stream (see docs/plan/02-storage-model.md §3).
package chunker

import (
	"context"
	"fmt"
	"io"
	"sync"

	rc "github.com/restic/chunker"

	"avcs/pkg/core/hash"
)

// Pol is the Rabin fingerprint polynomial. It must never change after the
// first release: a different polynomial still works, but stops deduplicating
// against data chunked by other versions.
const Pol = rc.Pol(0x3DA3358B4DC173)

const (
	// MinSize is the minimum chunk size (the last chunk of a stream may be smaller).
	MinSize = 512 << 10
	// MaxSize is the maximum chunk size.
	MaxSize = 8 << 20
	// AverageBits sets the average chunk size to 2^AverageBits bytes (about 1 MiB).
	AverageBits = 20

	// readSize is the largest single read from the source. It bounds the amount
	// of data moved to the start of the buffer after each chunk boundary.
	readSize = 256 << 10
	// maxEmptyReads is the number of consecutive empty reads tolerated before
	// the source is considered stuck.
	maxEmptyReads = 100
)

// Chunk describes one content-defined chunk of a stream.
type Chunk struct {
	// Index is the zero-based position of the chunk in the stream.
	Index int
	// Offset is the position of the first byte of the chunk in the stream.
	Offset int64
	// Size is the uncompressed size of the chunk in bytes.
	Size int64
	// Hash is the BLAKE3 hash of the chunk bytes.
	Hash hash.Hash
}

// bufPool holds MaxSize buffers; one is borrowed for the duration of a Split call.
var bufPool = sync.Pool{
	New: func() any {
		b := make([]byte, MaxSize)
		return &b
	},
}

// Split reads r until EOF and calls fn for every chunk in order. The data
// slice passed to fn is only valid during the call. Split also hashes the
// whole stream and returns that blob hash together with the stream size.
//
// An empty stream yields no chunks and the BLAKE3 hash of the empty string.
// A stream of at most MinSize bytes is exactly one chunk, and its blob hash
// equals the chunk hash.
//
// If ctx is canceled, r fails or fn returns an error, Split stops and
// returns that error with a zero hash and size.
func Split(ctx context.Context, r io.Reader, fn func(c Chunk, data []byte) error) (blob hash.Hash, size int64, err error) {
	bufp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bufp)
	buf := *bufp

	var (
		next   int   // index of the next chunk
		offset int64 // stream offset of buf[0]
	)
	emit := func(data []byte) (hash.Hash, error) {
		h := hash.Sum(data)
		c := Chunk{Index: next, Offset: offset, Size: int64(len(data)), Hash: h}
		if err := fn(c, data); err != nil {
			return hash.Hash{}, fmt.Errorf("chunk %d: %w", next, err)
		}
		next++
		offset += int64(len(data))
		return h, nil
	}

	if err := ctx.Err(); err != nil {
		return hash.Hash{}, 0, err
	}

	// Small streams are a single chunk and never reach the chunker.
	fill, err := readFull(r, buf[:MinSize+1])
	switch err {
	case nil:
		// More than MinSize bytes: use the chunker below.
	case io.EOF:
		if fill == 0 {
			return hash.Sum(nil), 0, nil
		}
		h, err := emit(buf[:fill])
		if err != nil {
			return hash.Hash{}, 0, err
		}
		return h, int64(fill), nil
	default:
		return hash.Hash{}, 0, fmt.Errorf("read: %w", err)
	}

	blobHasher := hash.NewHasher()
	base := rc.NewBase(Pol, rc.WithBaseBoundaries(MinSize, MaxSize), rc.WithBaseAverageBits(AverageBits))

	// buf[:fill] holds the current chunk so far, followed by bytes that
	// belong to the next chunk after a boundary. buf[:scanned] has already
	// been fed to the chunker.
	scanned := 0
	eof := false
	for {
		if err := ctx.Err(); err != nil {
			return hash.Hash{}, 0, err
		}

		if scanned < fill {
			split := base.NextSplitPoint(buf[scanned:fill])
			if split < 0 {
				scanned = fill
				continue
			}
			end := scanned + split
			if _, err := blobHasher.Write(buf[:end]); err != nil {
				return hash.Hash{}, 0, fmt.Errorf("hash blob: %w", err)
			}
			if _, err := emit(buf[:end]); err != nil {
				return hash.Hash{}, 0, err
			}
			fill = copy(buf, buf[end:fill])
			scanned = 0
			continue
		}

		if eof {
			break
		}
		if fill == len(buf) {
			// The chunker cuts at MaxSize, so this cannot happen.
			return hash.Hash{}, 0, fmt.Errorf("chunk exceeds %d bytes", MaxSize)
		}
		n, err := readSome(r, buf[fill:min(fill+readSize, len(buf))])
		fill += n
		switch err {
		case nil:
		case io.EOF:
			eof = true
		default:
			return hash.Hash{}, 0, fmt.Errorf("read: %w", err)
		}
	}

	if fill > 0 {
		if _, err := blobHasher.Write(buf[:fill]); err != nil {
			return hash.Hash{}, 0, fmt.Errorf("hash blob: %w", err)
		}
		if _, err := emit(buf[:fill]); err != nil {
			return hash.Hash{}, 0, err
		}
	}
	return blobHasher.Sum(), offset, nil
}

// readFull fills p completely unless the source ends or fails. Unlike
// io.ReadFull it gives up with io.ErrNoProgress on a source that keeps
// returning no data. A short read at the end of the source returns the
// number of bytes read and io.EOF.
func readFull(r io.Reader, p []byte) (int, error) {
	n := 0
	for n < len(p) {
		m, err := readSome(r, p[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// readSome reads at least one byte into p unless the source ends or fails.
// Data returned together with an error is not lost.
func readSome(r io.Reader, p []byte) (int, error) {
	for range maxEmptyReads {
		n, err := r.Read(p)
		if n > 0 || err != nil {
			return n, err
		}
	}
	return 0, io.ErrNoProgress
}
