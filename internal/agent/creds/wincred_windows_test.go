//go:build windows

package creds_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/creds"
)

// The real Credential Manager of the user, with a unique target that the test removes.
func TestWindowsCredentialManager(t *testing.T) {
	s := creds.New(false)
	url := "https://avcs-test-" + uuid.NewString() + ".invalid:7443"
	t.Cleanup(func() { require.NoError(t, s.Delete(url)) })

	_, err := s.Get(url)
	require.ErrorIs(t, err, creds.ErrNotFound)
	require.NoError(t, s.Set(url, creds.Credential{Login: "ivan", Token: "avcs_secret"}))
	got, err := s.Get(url)
	require.NoError(t, err)
	require.Equal(t, creds.Credential{Login: "ivan", Token: "avcs_secret"}, got)
	require.NoError(t, s.Set(url, creds.Credential{Login: "ivan", Token: "avcs_new"}), "it replaces the old one")
	got, err = s.Get(url)
	require.NoError(t, err)
	require.Equal(t, "avcs_new", got.Token)
	require.NoError(t, s.Delete(url))
	_, err = s.Get(url)
	require.ErrorIs(t, err, creds.ErrNotFound)
}
