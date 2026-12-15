package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"

	"avcs/pkg/brand"
)

// tokenBytes is the number of random bytes of a token (03 §4).
const tokenBytes = 32

// NewToken returns a new token: "avcs_" and base64url without padding of 32
// random bytes. Only its hash is stored.
func NewToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", fmt.Errorf("make a token: %w", err)
	}
	return brand.TokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken returns SHA-256 of the token, which is what tokens.token_hash holds.
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
