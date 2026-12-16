package creds_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/creds"
)

func TestMemoryStore(t *testing.T) {
	s := creds.NewMemory()
	_, err := s.Get("https://a:7443")
	require.ErrorIs(t, err, creds.ErrNotFound)

	require.NoError(t, s.Set("https://a:7443", creds.Credential{Login: "ivan", Token: "avcs_1"}))
	require.NoError(t, s.Set("https://b:7443", creds.Credential{Login: "olga", Token: "avcs_2"}))
	got, err := s.Get("https://a:7443")
	require.NoError(t, err)
	require.Equal(t, creds.Credential{Login: "ivan", Token: "avcs_1"}, got)

	require.NoError(t, s.Delete("https://a:7443"))
	require.NoError(t, s.Delete("https://a:7443"), "deleting a missing one is not an error")
	_, err = s.Get("https://a:7443")
	require.ErrorIs(t, err, creds.ErrNotFound)
	_, err = s.Get("https://b:7443")
	require.NoError(t, err)
}

func TestTarget(t *testing.T) {
	require.Equal(t, "AVCS/https://vcs.studio.local:7443", creds.Target("https://vcs.studio.local:7443"))
}
