// Package auth is the authentication of the server (docs/plan/03-server-api.md
// §4, 07 §1.2–§1.3): argon2id password hashes, tokens, the login with its
// limit of attempts, and the check of a token on a request.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"avcs/pkg/api/apierr"
)

// Parameters of the password hash (07 §1.2).
const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024 // KiB
	argonThreads uint8  = 4
	argonKeyLen  uint32 = 32
	saltLen             = 16

	// MinPasswordLen and MaxPasswordLen bound a password in characters.
	MinPasswordLen = 8
	MaxPasswordLen = 128
	// MaxPasswordBytes bounds what the server reads as a password at all, so
	// that a huge string is never copied around.
	MaxPasswordBytes = 4 * MaxPasswordLen

	// GeneratedPasswordLen is the length of the passwords that the server makes.
	GeneratedPasswordLen = 16
)

// generatedAlphabet has no characters that are easy to confuse (0 O 1 l I).
const generatedAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

var rawStd = base64.RawStdEncoding

// ValidatePassword checks the length of a new password. field names the JSON
// field for the error.
func ValidatePassword(field, password string) error {
	if n := utf8.RuneCountInString(password); n < MinPasswordLen || n > MaxPasswordLen || len(password) > MaxPasswordBytes {
		return apierr.NewValidationFailed(field,
			fmt.Sprintf("пароль должен быть от %d до %d символов", MinPasswordLen, MaxPasswordLen))
	}
	return nil
}

// GeneratePassword returns a random password of GeneratedPasswordLen characters.
func GeneratePassword() (string, error) {
	alphabetLen := big.NewInt(int64(len(generatedAlphabet)))
	out := make([]byte, GeneratedPasswordLen)
	for i := range out {
		n, err := rand.Int(rand.Reader, alphabetLen)
		if err != nil {
			return "", fmt.Errorf("generate a password: %w", err)
		}
		out[i] = generatedAlphabet[n.Int64()]
	}
	return string(out), nil
}

// Hasher makes and checks password hashes. Argon2 takes 64 MiB, so it lets
// only a few run at once: a burst of logins must not exhaust the memory of the
// server. One Hasher is shared by everything that hashes.
type Hasher struct {
	sem chan struct{}

	dummyOnce sync.Once
	dummy     string
	dummyErr  error
}

// NewHasher returns a Hasher that runs at most parallel hashes at a time
// (at least one).
func NewHasher(parallel int) *Hasher {
	if parallel < 1 {
		parallel = 1
	}
	return &Hasher{sem: make(chan struct{}, parallel)}
}

func (h *Hasher) acquire(ctx context.Context) (release func(), err error) {
	select {
	case h.sem <- struct{}{}:
		return func() { <-h.sem }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for the password hasher: %w", ctx.Err())
	}
}

// Hash returns the PHC string of the password:
// $argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>.
func (h *Hasher) Hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", fmt.Errorf("make a salt: %w", err)
	}
	release, err := h.acquire(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return encodePHC(password, salt), nil
}

func encodePHC(password string, salt []byte) string {
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, rawStd.EncodeToString(salt), rawStd.EncodeToString(key))
}

// Verify reports whether the password matches the PHC string. A string that is
// not a hash of ours is an error, not a mismatch.
func (h *Hasher) Verify(ctx context.Context, password, phc string) (bool, error) {
	p, err := parsePHC(phc)
	if err != nil {
		return false, err
	}
	release, err := h.acquire(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	// parsePHC has limited the length of the key to 16..64 bytes.
	key := argon2.IDKey([]byte(password), p.salt, p.time, p.memory, p.threads, uint32(len(p.key))) //nolint:gosec // see above
	return subtle.ConstantTimeCompare(key, p.key) == 1, nil
}

// VerifyUnknown spends the time of a check on a hash that nobody owns. The
// login of a user that does not exist calls it, so that the time of the answer
// does not tell whether the user exists (03 §4).
func (h *Hasher) VerifyUnknown(ctx context.Context, password string) error {
	h.dummyOnce.Do(func() {
		// The password of the dummy hash is never used: nobody can know it.
		secret, err := GeneratePassword()
		if err != nil {
			h.dummyErr = err
			return
		}
		h.dummy, h.dummyErr = h.Hash(context.Background(), secret)
	})
	if h.dummyErr != nil {
		return h.dummyErr
	}
	_, err := h.Verify(ctx, password, h.dummy)
	return err
}

type phcParams struct {
	memory  uint32
	time    uint32
	threads uint8
	salt    []byte
	key     []byte
}

// Limits for a hash read from the database: they only guard against a damaged
// value that would make the server allocate gigabytes.
const (
	maxMemoryKiB = 1 << 20
	maxTime      = 20
	maxThreads   = 32
)

var errBadHash = errors.New("auth: the stored password hash is not an argon2id PHC string")

func parsePHC(s string) (phcParams, error) {
	// "", "argon2id", "v=19", "m=…,t=…,p=…", salt, hash
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return phcParams{}, errBadHash
	}
	if parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return phcParams{}, fmt.Errorf("%w: unsupported version %q", errBadHash, parts[2])
	}
	var p phcParams
	var seen int
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, ok := strings.Cut(kv, "=")
		n, err := strconv.ParseUint(v, 10, 32)
		if !ok || err != nil {
			return phcParams{}, fmt.Errorf("%w: parameter %q", errBadHash, kv)
		}
		switch k {
		case "m":
			p.memory = uint32(n)
		case "t":
			p.time = uint32(n)
		case "p":
			if n > maxThreads {
				return phcParams{}, fmt.Errorf("%w: too many threads", errBadHash)
			}
			p.threads = uint8(n)
		default:
			return phcParams{}, fmt.Errorf("%w: parameter %q", errBadHash, kv)
		}
		seen++
	}
	if seen != 3 || p.memory == 0 || p.time == 0 || p.threads == 0 || p.memory > maxMemoryKiB || p.time > maxTime {
		return phcParams{}, fmt.Errorf("%w: parameters %q", errBadHash, parts[3])
	}
	var err error
	if p.salt, err = rawStd.DecodeString(parts[4]); err != nil || len(p.salt) < 8 {
		return phcParams{}, fmt.Errorf("%w: salt", errBadHash)
	}
	if p.key, err = rawStd.DecodeString(parts[5]); err != nil || len(p.key) < 16 || len(p.key) > 64 {
		return phcParams{}, fmt.Errorf("%w: hash", errBadHash)
	}
	return p, nil
}
