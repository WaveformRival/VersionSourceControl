package genproject_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/genproject"
	"avcs/pkg/core/hash"
)

func tiny() genproject.Spec {
	large := genproject.Large()
	small := genproject.Small()
	g := large.Groups[0]
	g.Count, g.MaxSize = 30, 4<<10
	big := small.Groups[1]
	big.Count, big.MinSize, big.MaxSize = 2, 1<<20, 3<<20
	return genproject.Spec{Groups: []genproject.Group{g, big}, Ini: small.Ini}
}

// tree hashes every file of dir by itself, not trusting the generator.
func tree(t *testing.T, dir string) map[string]hash.Hash {
	t.Helper()
	out := map[string]hash.Hash{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		require.NoError(t, err)
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		rel, err := filepath.Rel(dir, path)
		require.NoError(t, err)
		out[filepath.ToSlash(rel)] = hash.Sum(b)
		return nil
	}))
	return out
}

// T3.15: one seed gives the same tree, another seed another one.
func TestGenerateIsDeterministic(t *testing.T) {
	a, b, c := t.TempDir(), filepath.Join(t.TempDir(), "new"), t.TempDir()
	ra, err := genproject.Generate(t.Context(), a, tiny(), 42)
	require.NoError(t, err)
	rb, err := genproject.Generate(t.Context(), b, tiny(), 42)
	require.NoError(t, err)
	rc, err := genproject.Generate(t.Context(), c, tiny(), 43)
	require.NoError(t, err)

	require.Equal(t, ra, rb)
	require.Equal(t, tree(t, a), tree(t, b))
	require.NotEqual(t, ra.TreeHash, rc.TreeHash)
	require.Equal(t, 36, ra.Files)
	require.Len(t, tree(t, a), 36)

	_, err = genproject.Generate(t.Context(), a, tiny(), 42)
	require.ErrorContains(t, err, "not empty")
}

func TestSpecifications(t *testing.T) {
	for _, tt := range []struct {
		name         string
		files        int
		minGB, maxGB float64
	}{
		{"small", 2109, 1, 3},
		{"large", 99957, 40, 62},
	} {
		spec, err := genproject.ByName(tt.name)
		require.NoError(t, err)
		files := genproject.Plan(spec, 42)
		require.Len(t, files, tt.files)
		seen := map[string]bool{}
		var total int64
		for _, f := range files {
			require.False(t, seen[f.Path], f.Path)
			seen[f.Path] = true
			total += f.Size
		}
		gb := float64(total) / 1e9
		require.True(t, gb > tt.minGB && gb < tt.maxGB, "%s: %.1f GB", tt.name, gb)
	}
	_, err := genproject.ByName("medium")
	require.Error(t, err)
}

func TestMutate(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, d := range []string{a, b} {
		_, err := genproject.Generate(t.Context(), d, tiny(), 1)
		require.NoError(t, err)
	}
	list, err := genproject.Assets(a, 0)
	require.NoError(t, err)
	require.Len(t, list, 32, "the ini files are not assets")
	for _, rel := range list { // a locked-out file is changed too
		require.NoError(t, os.Chmod(filepath.Join(a, filepath.FromSlash(rel)), 0o444))
	}
	before := map[string][]byte{}
	for _, rel := range list {
		before[rel], err = os.ReadFile(filepath.Join(a, filepath.FromSlash(rel)))
		require.NoError(t, err)
	}

	o := genproject.MutateOptions{Files: 3, Percent: 10, Seed: 7}
	changed, err := genproject.Mutate(t.Context(), a, o)
	require.NoError(t, err)
	require.Len(t, changed, 3)
	again, err := genproject.Mutate(t.Context(), b, o)
	require.NoError(t, err)
	require.Equal(t, changed, again)
	require.Equal(t, tree(t, a), tree(t, b), "the same seed changes the same bytes")

	for _, rel := range list {
		now, err := os.ReadFile(filepath.Join(a, filepath.FromSlash(rel)))
		require.NoError(t, err)
		require.Len(t, now, len(before[rel]))
		diff := 0
		for i := range now {
			if now[i] != before[rel][i] {
				diff++
			}
		}
		want := 0
		if contains(changed, rel) {
			want = len(now) / 10
		}
		require.Equal(t, want, diff, rel)
	}

	_, err = genproject.Mutate(t.Context(), a, genproject.MutateOptions{Files: 100, Percent: 1})
	require.Error(t, err)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
