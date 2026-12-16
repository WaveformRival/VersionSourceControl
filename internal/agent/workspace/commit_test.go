package workspace

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

func TestDetectMoves(t *testing.T) {
	blob := func(s string) *hash.Hash { h := hash.Sum([]byte(s)); return &h }
	del := func(path, content string) api.CommitChange {
		return api.CommitChange{Path: path, Action: api.ActionDelete, BaseBlob: blob(content)}
	}
	add := func(path, content string) api.CommitChange {
		return api.CommitChange{Path: path, Action: api.ActionAdd, NewBlob: blob(content)}
	}
	changes := []api.CommitChange{
		del("a/one", "1"), add("b/renamed", "1"), // the only pair of a content
		del("a/x.uasset", "2"), del("a/y.uasset", "2"), add("b/Y.uasset", "2"), add("b/z", "2"), // by name
		del("a/p", "3"), add("b/q", "3"), add("b/r", "3"), // two candidates, no name
		add("b/new", "4"), del("a/gone", "5"),
	}
	detectMoves(changes)
	moved := map[string]string{}
	for _, c := range changes {
		if c.MovedFrom != nil {
			moved[c.Path] = *c.MovedFrom
		}
	}
	require.Equal(t, map[string]string{"b/renamed": "a/one", "b/Y.uasset": "a/y.uasset"}, moved)
}

// 02 §4: the formats that are compressed already are not compressed again.
func TestCompressedAlready(t *testing.T) {
	for _, p := range []string{"Content/a.png", "a.JPG", "x/y.7z", "s.flac"} {
		require.True(t, compressedAlready(p), p)
	}
	for _, p := range []string{"a.uasset", "png", "a.png.uasset", "Config/x.ini"} {
		require.False(t, compressedAlready(p), p)
	}
}
