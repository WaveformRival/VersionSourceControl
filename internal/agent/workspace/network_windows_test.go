package workspace

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNetworkPath(t *testing.T) {
	require.True(t, networkPath(`\\nas\projects\Villa`))
	require.True(t, networkPath(`\\?\UNC\nas\projects\Villa`))
	require.False(t, networkPath(t.TempDir()))
	require.False(t, networkPath(`\\?\`+t.TempDir()))
}
