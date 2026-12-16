//go:build integration

package testutil_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/testutil"
	"avcs/pkg/api"
)

func TestStartServer(t *testing.T) {
	s := testutil.StartServer(t)
	require.Len(t, s.Pin, 64)
	require.NotEmpty(t, s.AdminToken)
	u := s.CreateUser(t, "ivan", false)
	s.CreateRepo(t, "villa")
	s.AddMember(t, "villa", u.ID, api.RoleWriter)
	old := s.Pin
	s.ReplaceCertificate(t)
	require.NotEqual(t, old, s.Pin)
}
