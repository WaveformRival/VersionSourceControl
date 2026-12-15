package lockpolicy

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const planFile = "../../../docs/plan/02-storage-model.md"

// planList returns the backquoted list that follows "- `<name>`: " in §8.1 of the plan.
func planList(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(planFile)
	require.NoError(t, err)
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")

	re := regexp.MustCompile("(?m)^- `" + name + "`: `([^`]+)`\\.$")
	m := re.FindStringSubmatch(doc)
	require.NotNil(t, m, "%s not found in the plan", name)
	return m[1]
}

// TestDefaultsMatchPlan compares the constants with the lists in 02 §8.1 word for word.
func TestDefaultsMatchPlan(t *testing.T) {
	require.Equal(t, planList(t, "DefaultLockable"), DefaultLockable)
	require.Equal(t, planList(t, "DefaultText"), DefaultText)
}

func TestSplitAndDefaults(t *testing.T) {
	require.Equal(t, []string{"*.a", "*.b"}, Split("  *.a   *.b "))
	require.Empty(t, Split(""))

	lockable := DefaultLockablePatterns()
	require.Len(t, lockable, 51)
	require.Equal(t, "*.uasset", lockable[0])
	require.Equal(t, "*.pptx", lockable[len(lockable)-1])

	text := DefaultTextPatterns()
	require.Len(t, text, 33)
	require.Equal(t, "*.ini", text[0])

	// The functions return independent slices.
	lockable[0] = "changed"
	require.Equal(t, "*.uasset", DefaultLockablePatterns()[0])

	// No pattern is listed twice and every pattern is a plain "*.ext".
	for _, list := range [][]string{DefaultLockablePatterns(), DefaultTextPatterns()} {
		seen := map[string]bool{}
		for _, p := range list {
			require.Regexp(t, `^\*\.[a-z0-9]+$`, p)
			require.False(t, seen[p], "duplicate pattern %s", p)
			seen[p] = true
		}
	}
}

func TestDefaultLockable(t *testing.T) {
	m := New(DefaultLockablePatterns())
	tests := []struct {
		path string
		want bool
	}{
		{"Content/A.uasset", true},
		{"Content/Maps/Level01.umap", true},
		{"a.uasset", true},
		{"CONTENT/A.UASSET", true},
		{"Content/A.UAsset", true},
		{"Content/__ExternalActors__/Maps/L/A/B/ABC.uasset", true},
		{"Models/wall.fbx", true},
		{"Tex/diffuse.PNG", true},
		{"Tex/diffuse.tif", true},
		{"Tex/diffuse.tiff", true},
		{"Docs/spec.pdf", true},
		{"Docs/Таблица.xlsx", true},
		{"Архив/Модель.7z", true},
		{"Video/walkthrough.mp4", true},
		{"scene.blend", true},
		{"a.b.c.exr", true},

		{"Config/DefaultEngine.ini", false},
		{"Source/Villa/Villa.cpp", false},
		{"Villa.uproject", false},
		{"readme.md", false},
		{"Content/uasset", false},
		{"Content/A.uasset.bak", false},
		{"Content/A.uassetx", false},
		{"Content/xuasset", false},
		{"no_extension", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			require.Equal(t, tt.want, m.Match(tt.path))
		})
	}
}

func TestEveryDefaultLockablePatternMatches(t *testing.T) {
	m := New(DefaultLockablePatterns())
	for _, p := range DefaultLockablePatterns() {
		ext := strings.TrimPrefix(p, "*")
		require.True(t, m.Match("Content/Some Dir/file"+ext), p)
		require.True(t, m.Match("FILE"+strings.ToUpper(ext)), p)
	}
}

func TestDefaultText(t *testing.T) {
	m := New(DefaultTextPatterns())
	tests := []struct {
		path string
		want bool
	}{
		{"Config/DefaultEngine.ini", true},
		{"Villa.uproject", true},
		{"Plugins/X/X.uplugin", true},
		{"Source/Villa/Villa.cpp", true},
		{"Source/Villa/Villa.H", true},
		{"Shaders/a.usf", true},
		{".avcsignore", true}, // "*" also matches the empty string
		{".gitignore", true},
		{".editorconfig", true},
		{"x.avcsignore", true},
		{"Content/A.uasset", false},
		{"Tex/a.png", false},
		{"data.bin", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			require.Equal(t, tt.want, m.Match(tt.path))
		})
	}
}

func TestCustomPatterns(t *testing.T) {
	m := New([]string{
		"*.png",
		"!Icons/*.png",
		"Content/Movies/",
		"/Raw/*.dat",
		"special?.bin",
		"",
		"# comment",
	})
	tests := []struct {
		path string
		want bool
	}{
		{"a.png", true},
		{"deep/dir/a.png", true},
		{"Icons/a.png", false},
		{"icons/A.PNG", false},
		{"Other/Icons/a.png", true}, // the negation is anchored to the root
		{"Content/Movies/intro.mov", true},
		{"content/movies/Sub/x.txt", true},
		{"Content/Other/intro.mov", false},
		{"Raw/a.dat", true},
		{"x/Raw/a.dat", false},
		{"Raw/sub/a.dat", false},
		{"special1.bin", true},
		{"special12.bin", false},
		{"comment", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			require.Equal(t, tt.want, m.Match(tt.path))
		})
	}
}

func TestEmptyAndNilMatchers(t *testing.T) {
	require.False(t, New(nil).Match("a.uasset"))
	require.False(t, New([]string{}).Match("a.uasset"))
	require.False(t, (&Matcher{}).Match("a.uasset"))
	var m *Matcher
	require.False(t, m.Match("a.uasset"))
}

func TestMatchEmptyPath(t *testing.T) {
	require.False(t, New([]string{"*"}).Match(""))
}

func TestLooksLikeText(t *testing.T) {
	big := bytes.Repeat([]byte("a"), SniffLen+500)

	withNUL := func(base []byte, at int) []byte {
		b := bytes.Clone(base)
		b[at] = 0
		return b
	}

	tests := []struct {
		name string
		data []byte
		want bool
	}{
		{"empty", nil, true},
		{"ascii", []byte("hello, world\n"), true},
		{"Cyrillic UTF-8", []byte("Привет, мир\n"), true},
		{"CRLF", []byte("a\r\nb\r\n"), true},
		{"NUL at the start", []byte{0, 'a'}, false},
		{"only NUL", []byte{0}, false},
		{"NUL in the middle", []byte("ab\x00cd"), false},
		{"NUL at index 0 of a long file", withNUL(big, 0), false},
		{"NUL at the last inspected byte", withNUL(big, SniffLen-1), false},
		{"NUL right after the inspected part", withNUL(big, SniffLen), true},
		{"NUL far away", withNUL(big, SniffLen+400), true},
		{"UTF-16 text has NUL bytes", []byte{0xff, 0xfe, 'a', 0, 'b', 0}, false},
		{"exactly SniffLen bytes without NUL", big[:SniffLen], true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, LooksLikeText(tt.data))
		})
	}
}

func BenchmarkMatchDefaultLockable(b *testing.B) {
	m := New(DefaultLockablePatterns())
	list := []string{
		"Content/Maps/Level01.umap",
		"Content/__ExternalActors__/Maps/Level01/A/B/ABC123DEF456.uasset",
		"Source/Villa/Private/Villa.cpp",
		"Config/DefaultEngine.ini",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		_ = m.Match(list[i%len(list)])
	}
}
