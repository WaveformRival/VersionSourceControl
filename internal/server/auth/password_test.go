package auth_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/auth"
	"avcs/pkg/api/apierr"
)

func TestHashIsAnArgon2idPHCStringWithTheParametersOfThePlan(t *testing.T) {
	h := auth.NewHasher(2)
	phc, err := h.Hash(context.Background(), "correct horse")
	require.NoError(t, err)
	// 07 §1.2: time=3, memory=64 MiB, threads=4, a salt of 16 bytes and a key of 32 bytes, both in raw standard base64.
	require.Regexp(t, regexp.MustCompile(`^\$argon2id\$v=19\$m=65536,t=3,p=4\$[A-Za-z0-9+/]{22}\$[A-Za-z0-9+/]{43}$`), phc)

	other, err := h.Hash(context.Background(), "correct horse")
	require.NoError(t, err)
	require.NotEqual(t, phc, other, "every hash has its own salt")
}

// knownHash is the hash of "secret-password" with the salt "0123456789abcdef" and the
// parameters of 07 §1.2, made once by golang.org/x/crypto/argon2 v0.61.0. It pins
// the stored format and the parameters: a change of either breaks the test, and
// the passwords already in the databases would stop working.
const knownHash = "$argon2id$v=19$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI"

func TestVerify(t *testing.T) {
	h := auth.NewHasher(2)
	ctx := context.Background()

	phc, err := h.Hash(ctx, "пароль-с-юникодом")
	require.NoError(t, err)
	ok, err := h.Verify(ctx, "пароль-с-юникодом", phc)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = h.Verify(ctx, "пароль-с-юникодом ", phc)
	require.NoError(t, err)
	require.False(t, ok, "one more character is a different password")
	ok, err = h.Verify(ctx, "", phc)
	require.NoError(t, err)
	require.False(t, ok)

	ok, err = h.Verify(ctx, "secret-password", knownHash)
	require.NoError(t, err)
	require.True(t, ok, "the stored format stays readable")
}

func TestVerifyRejectsAStringThatIsNotOurHash(t *testing.T) {
	h := auth.NewHasher(1)
	for _, bad := range []string{
		"",
		"plain text",
		"$argon2i$v=19$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI",
		"$argon2id$v=18$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI",
		"$argon2id$v=19$m=65536,t=3$MDEyMzQ1Njc4OWFiY2RlZg$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI",
		"$argon2id$v=19$m=0,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI",
		"$argon2id$v=19$m=4294967295,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI",
		"$argon2id$v=19$m=65536,t=3,p=4$!!!$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI",
		"$argon2id$v=19$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$AAAA",
	} {
		ok, err := h.Verify(context.Background(), "secret-password", bad)
		require.Error(t, err, bad)
		require.False(t, ok, bad)
	}
}

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		name string
		pw   string
		ok   bool
	}{
		{"empty", "", false},
		{"7 characters", "1234567", false},
		{"8 characters", "12345678", true},
		{"128 characters", strings.Repeat("x", 128), true},
		{"129 characters", strings.Repeat("x", 129), false},
		{"8 Cyrillic characters are 16 bytes", "пароль12", true},
		{"7 Cyrillic characters", "пароль1", false},
		{"128 Cyrillic characters are 256 bytes", strings.Repeat("я", 128), true},
		{"129 Cyrillic characters", strings.Repeat("я", 129), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := auth.ValidatePassword("password", c.pw)
			if c.ok {
				require.NoError(t, err)
				return
			}
			var ae *apierr.Error
			require.ErrorAs(t, err, &ae)
			require.Equal(t, apierr.ValidationFailed, ae.Code)
			require.Equal(t, "password", ae.Details["field"])
		})
	}
}

func TestGeneratePassword(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		pw, err := auth.GeneratePassword()
		require.NoError(t, err)
		require.Len(t, pw, 16)
		require.Regexp(t, regexp.MustCompile(`^[A-Za-z0-9]+$`), pw)
		require.NotRegexp(t, regexp.MustCompile(`[0OIl1]`), pw, "no characters that look alike")
		require.NoError(t, auth.ValidatePassword("password", pw))
		require.False(t, seen[pw], "random passwords differ")
		seen[pw] = true
	}
}
