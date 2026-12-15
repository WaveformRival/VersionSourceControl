// Package lockpolicy holds the default and the matching rules for lockable
// and text files (see docs/plan/02-storage-model.md §8.1).
package lockpolicy

import (
	"bytes"
	"strings"

	"avcs/pkg/core/ignore"
)

const (
	// DefaultLockable lists, separated by spaces, the patterns of files that
	// cannot be merged and therefore are locked before editing.
	DefaultLockable = "*.uasset *.umap *.upk *.ubulk *.uexp *.fbx *.obj *.abc *.glb *.usd *.usdc *.usdz *.max *.ma *.mb *.blend *.c4d *.skp *.rvt *.rfa *.3dm *.3ds *.dwg *.psd *.psb *.tif *.tiff *.exr *.hdr *.tga *.png *.jpg *.jpeg *.bmp *.dds *.webp *.mp4 *.mov *.avi *.mkv *.wav *.mp3 *.ogg *.flac *.zip *.7z *.rar *.pdf *.docx *.xlsx *.pptx"

	// DefaultText lists, separated by spaces, the patterns of files that are
	// shown as text in diffs.
	DefaultText = "*.ini *.uproject *.uplugin *.cpp *.h *.hpp *.c *.cc *.inl *.cs *.py *.json *.txt *.md *.xml *.csv *.yaml *.yml *.toml *.usf *.ush *.hlsl *.bat *.cmd *.ps1 *.sh *.avcsignore *.gitignore *.editorconfig *.natvis *.udatasmith *.ies *.cube"

	// SniffLen is the number of leading bytes inspected by LooksLikeText.
	SniffLen = 8000
)

// Split turns a space-separated list such as DefaultLockable into patterns.
func Split(list string) []string {
	return strings.Fields(list)
}

// DefaultLockablePatterns returns DefaultLockable as a new slice.
func DefaultLockablePatterns() []string {
	return Split(DefaultLockable)
}

// DefaultTextPatterns returns DefaultText as a new slice.
func DefaultTextPatterns() []string {
	return Split(DefaultText)
}

// Matcher tells whether a file path is selected by a list of patterns, for
// example lockable_patterns or text_patterns of a repository. The syntax is
// that of .gitignore; patterns and paths are compared in lower case, and a
// pattern without "/" applies to the file name at any depth. The zero value
// matches nothing. A Matcher is immutable and safe for concurrent use.
type Matcher struct {
	patterns *ignore.Patterns
}

// New compiles patterns, one per element.
func New(patterns []string) *Matcher {
	return &Matcher{patterns: ignore.Parse(strings.Join(patterns, "\n"))}
}

// Match reports whether the file at the repository path p is selected.
func (m *Matcher) Match(path string) bool {
	if m == nil {
		return false
	}
	return m.patterns.Match(path, false)
}

// LooksLikeText reports whether data, the beginning of a file, looks like
// text: the first SniffLen bytes contain no NUL byte. It is used only for
// files that match no text pattern.
func LooksLikeText(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), SniffLen)], 0) < 0
}
