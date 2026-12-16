package testutil

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/genproject"
)

// GenProject writes the deterministic test project into dir (08 §2, §6.1).
func GenProject(t *testing.T, dir string, spec genproject.Spec, seed uint64) genproject.Result {
	t.Helper()
	res, err := genproject.Generate(t.Context(), dir, spec, seed)
	require.NoError(t, err)
	return res
}
