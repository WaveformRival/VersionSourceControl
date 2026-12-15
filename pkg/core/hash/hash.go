// Package hash implements the 256-bit BLAKE3 content hash used to address
// chunks, blobs and trees (see docs/plan/02-storage-model.md §1).
package hash

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/zeebo/blake3"
)

const (
	// Size is the length of a Hash in bytes.
	Size = 32
	// HexLen is the length of the hex representation of a Hash.
	HexLen = Size * 2
)

// ErrInvalid is wrapped by every error that reports a malformed hash string.
var ErrInvalid = errors.New("invalid hash")

// Hash is a BLAKE3-256 digest.
type Hash [Size]byte

// String returns the hash as 64 lowercase hex characters.
func (h Hash) String() string {
	return hex.EncodeToString(h[:])
}

// IsZero reports whether h is the all-zero hash.
func (h Hash) IsZero() bool {
	return h == Hash{}
}

// MarshalJSON encodes the hash as a JSON string of 64 lowercase hex characters.
func (h Hash) MarshalJSON() ([]byte, error) {
	out := make([]byte, 0, HexLen+2)
	out = append(out, '"')
	out = hex.AppendEncode(out, h[:])
	out = append(out, '"')
	return out, nil
}

// UnmarshalJSON decodes a JSON string of exactly 64 characters [0-9a-f].
// A JSON null leaves the hash unchanged, as encoding/json conventions require.
func (h *Hash) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return nil
	}
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return fmt.Errorf("%w: expected a JSON string", ErrInvalid)
	}
	parsed, err := Parse(string(data[1 : len(data)-1]))
	if err != nil {
		return err
	}
	*h = parsed
	return nil
}

// Parse decodes a hash from exactly 64 characters [0-9a-f]. Upper-case digits,
// prefixes and surrounding spaces are rejected.
func Parse(s string) (Hash, error) {
	var h Hash
	if len(s) != HexLen {
		return h, fmt.Errorf("%w: length %d, want %d", ErrInvalid, len(s), HexLen)
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return Hash{}, fmt.Errorf("%w: non-hex character at position %d", ErrInvalid, i)
		}
	}
	if _, err := hex.Decode(h[:], []byte(s)); err != nil {
		return Hash{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return h, nil
}

// Sum returns the BLAKE3-256 hash of b.
func Sum(b []byte) Hash {
	return Hash(blake3.Sum256(b))
}

// Hasher computes a Hash incrementally. The zero value is not usable; create
// one with NewHasher.
type Hasher struct {
	h *blake3.Hasher
}

var _ io.Writer = (*Hasher)(nil)

// NewHasher returns a Hasher with empty state.
func NewHasher() *Hasher {
	return &Hasher{h: blake3.New()}
}

// Write adds p to the hashed data. It never returns an error.
func (h *Hasher) Write(p []byte) (int, error) {
	return h.h.Write(p)
}

// Sum returns the hash of all data written so far. It does not change the
// state, so more data can be written afterwards.
func (h *Hasher) Sum() Hash {
	var out Hash
	h.h.Sum(out[:0])
	return out
}
