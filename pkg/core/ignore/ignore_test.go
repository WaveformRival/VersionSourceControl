package ignore

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const planFile = "../../../docs/plan/02-storage-model.md"

// TestTemplateMatchesPlan compares DefaultUETemplate with the code block of
// §12 of the plan, character by character.
func TestTemplateMatchesPlan(t *testing.T) {
	raw, err := os.ReadFile(planFile)
	require.NoError(t, err)
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")

	_, section, found := strings.Cut(doc, "## 12. ")
	require.True(t, found, "section 12 not found")
	_, block, found := strings.Cut(section, "```\n")
	require.True(t, found, "code block not found")
	template, _, found := strings.Cut(block, "```")
	require.True(t, found, "code block is not closed")

	require.Equal(t, template, DefaultUETemplate)
}

type matchCase struct {
	path  string
	isDir bool
	want  bool
}

func file(path string, want bool) matchCase { return matchCase{path, false, want} }
func dir(path string, want bool) matchCase  { return matchCase{path, true, want} }

func runCases(t *testing.T, text string, cases []matchCase) {
	t.Helper()
	m := New(text)
	for _, c := range cases {
		kind := "file"
		if c.isDir {
			kind = "dir"
		}
		t.Run(kind+" "+c.path, func(t *testing.T) {
			require.Equal(t, c.want, m.Ignored(c.path, c.isDir), "Ignored(%q, isDir=%v)", c.path, c.isDir)
		})
	}
}

func TestUETemplate(t *testing.T) {
	runCases(t, DefaultUETemplate, []matchCase{
		// Generated directories at the project root.
		file("Binaries/Win64/Villa.exe", true),
		dir("Binaries", true),
		file("Intermediate/Build/x.obj", true),
		file("DerivedDataCache/a/b.ddc", true),
		file("Saved/Logs/Villa.log", true),
		file("saved/logs/villa.log", true),
		file("Build/Win64/Intermediate/x.obj", true),
		file("Build/Intermediate/x.obj", true),
		file("Plugins/MyPlugin/Intermediate/Build/x.obj", true),
		file("Plugins/A/B/Intermediate/x", true),
		file("Plugins/Intermediate/x", true),

		// The same names elsewhere are content: the patterns are anchored.
		file("Content/Binaries/a.uasset", false),
		file("Content/Saved/a.uasset", false),
		file("Content/Intermediate/a.uasset", false),
		file("Content/Build/Win64/Intermediate/x", false),
		file("MyPlugins/X/Intermediate/a", false),
		file("Plugins/MyPlugin/Binaries/Win64/x.dll", false),
		file("Plugins/MyPlugin/Source/x.cpp", false),
		file("Build/Win64/x.txt", false),

		// A file named like an ignored directory is not ignored.
		file("Binaries", false),
		file("Saved", false),

		// IDE files.
		file(".vs/Villa/v17/.suo", true),
		file(".vscode/settings.json", true),
		file(".idea/workspace.xml", true),
		file("Villa.sln", true),
		file("Sub/Villa.sln", true),
		file("Villa.suo", true),
		file("Villa.sdf", true),
		file("Villa.opensdf", true),
		file("Villa.VC.db", true),
		file("Villa.VC.opendb", true),
		file("Villa.VC.OPENDB", true),
		file("Sub/.vs/x", false),

		// System junk.
		file("Thumbs.db", true),
		file("Content/Textures/Thumbs.db", true),
		file("THUMBS.DB", true),
		file("desktop.ini", true),
		file("Content/Desktop.ini", true),
		file(".DS_Store", true),
		file("Content/.DS_Store", true),
		file("~$report.docx", true),
		file("Docs/~$report.docx", true),
		file("a.tmp", true),
		file("Docs/b.TMP", true),
		file("a.tmpx", false),
		file("tmp/a.txt", false),

		// Project content.
		file("Content/Maps/Level01.umap", false),
		file("Content/A.uasset", false),
		file("Config/DefaultEngine.ini", false),
		file("Source/Villa/Villa.cpp", false),
		file("Villa.uproject", false),
		file(".avcsignore", false),
		file(".gitignore", false),
		file("Docs/readme.md", false),
	})
}

func TestServiceDirectoryIsAlwaysIgnored(t *testing.T) {
	for _, text := range []string{"", "# nothing", "!.avcs/", "!*"} {
		runCases(t, text, []matchCase{
			dir(".avcs", true),
			file(".avcs/state.db", true),
			file(".AVCS/state.db", true),
			file(".AvCs/tmp/x", true),
			file(".avcsignore", false),
			file(".avcs2/x", false),
			file("Content/.avcs/x", false),
		})
	}
}

func TestNoPatterns(t *testing.T) {
	runCases(t, "", []matchCase{
		file("a.txt", false),
		file("Content/a.uasset", false),
		dir("Saved", false),
	})
	var nilMatcher *Patterns
	require.False(t, nilMatcher.Match("a", false))
	require.False(t, (&Patterns{}).Match("a", false))
}

func TestCommentsBlankLinesAndLineEndings(t *testing.T) {
	text := "\xef\xbb\xbf# comment\r\n\r\n   \r\n*.log\r\n  # not a comment, a pattern with leading spaces\r\n!keep.log\r\n"
	runCases(t, text, []matchCase{
		file("a.log", true),
		file("sub/a.log", true),
		file("keep.log", false),
		file("# comment", false),
		file("a.txt", false),
	})
}

func TestTrailingSpacesAreIgnored(t *testing.T) {
	runCases(t, "*.bak   \nfoo/  \n", []matchCase{
		file("a.bak", true),
		file("foo/x", true),
		file("a.bak   ", false),
	})
}

func TestCaseInsensitive(t *testing.T) {
	runCases(t, "Thumbs.DB\n*.TMP\nЧерновик/\n/MyDir/\n", []matchCase{
		file("thumbs.db", true),
		file("THUMBS.db", true),
		file("a/b.tmp", true),
		file("a/B.Tmp", true),
		file("черновик/a.txt", true),
		file("ЧЕРНОВИК/a.txt", true),
		file("Sub/Черновик/a.txt", true),
		file("mydir/x", true),
		file("MYDIR/x", true),
		file("sub/mydir/x", false),
	})
}

func TestNameWithoutSlashMatchesAtAnyDepth(t *testing.T) {
	runCases(t, "foo\n*.bak\n", []matchCase{
		file("foo", true),
		file("a/foo", true),
		file("a/b/c/foo", true),
		file("a/foo/b", true), // a matched directory excludes its content
		file("foobar", false),
		file("a/b.bak", true),
		file("a/bak", false),
	})
}

func TestAnchoring(t *testing.T) {
	runCases(t, "/rooted\n/dir/\nsub/inner\n", []matchCase{
		file("rooted", true),
		file("a/rooted", false),
		file("dir/x", true),
		file("a/dir/x", false),
		dir("dir", true),
		file("sub/inner", true),
		file("sub/inner/x", true),
		file("a/sub/inner", false),
		file("sub/other", false),
	})
}

func TestDirectoryOnlyPatterns(t *testing.T) {
	runCases(t, "build/\n/out/\n", []matchCase{
		dir("build", true),
		file("build/x.o", true),
		file("a/build/x.o", true),
		dir("a/build", true),
		file("build", false),   // a file named build
		file("a/build", false), // a file named build
		dir("out", true),
		file("out", false),
		file("out/x", true),
	})
}

func TestDoubleStar(t *testing.T) {
	text := "**/cache\na/**/b\nx/**\n**/y/**/z.txt\n"
	runCases(t, text, []matchCase{
		// "**/name" matches the name at any depth.
		file("cache", true),
		file("p/cache", true),
		file("p/q/cache/f", true),
		file("p/q/cache2", false),

		// "a/**/b": zero or more directories in between.
		file("a/b", true),
		file("a/x/b", true),
		file("a/x/y/b", true),
		file("a/x/y/b/f", true),
		file("b", false),
		file("q/a/b", false),
		file("a/x/c", false),

		// "x/**": everything inside.
		file("x/f", true),
		file("x/d/f", true),
		file("w/x/f", false),

		// "**/y/**/z.txt".
		file("y/z.txt", true),
		file("p/y/z.txt", true),
		file("p/y/q/r/z.txt", true),
		file("p/y/q/other.txt", false),
	})
}

func TestWildcards(t *testing.T) {
	runCases(t, "?.dat\nimg[0-9].png\nfile*name\nsrc/*.gen\n", []matchCase{
		file("a.dat", true),
		file("ab.dat", false),
		file("dir/z.dat", true),
		file("img5.png", true),
		file("img55.png", false),
		file("imgx.png", false),
		file("filename", true),
		file("file_long_name", true),
		file("src/a.gen", true),
		file("src/sub/a.gen", false), // "*" does not cross directories
		file("other/src/a.gen", false),
	})
}

func TestNegation(t *testing.T) {
	runCases(t, "*.log\n!keep.log\n/data/*\n!/data/keep/\nfoo\n!foo\n", []matchCase{
		file("a.log", true),
		file("sub/a.log", true),
		file("keep.log", false),
		file("sub/keep.log", false),

		file("data/x", true),
		file("data/other/x", true),
		dir("data/keep", false),
		file("data/keep/x", false),

		file("foo", false), // the last matching pattern wins
	})
}

func TestNegationOrderMatters(t *testing.T) {
	runCases(t, "!keep.log\n*.log\n", []matchCase{
		file("keep.log", true), // the later "*.log" overrides the earlier negation
		file("a.log", true),
	})
}

func TestCannotReincludeUnderIgnoredDirectory(t *testing.T) {
	runCases(t, "build/\n!build/keep.txt\ncache\n!cache/x.txt\n", []matchCase{
		file("build/keep.txt", true),
		file("build/other.txt", true),
		file("cache/x.txt", true),
		file("cache/y.txt", true),
	})
}

func TestNegatedDirectoryDoesNotAffectItsFiles(t *testing.T) {
	// "!foo" re-includes a directory named foo, but files inside it are still
	// judged on their own.
	runCases(t, "*.tmp\n!foo\n", []matchCase{
		file("foo/a.txt", false),
		file("foo/a.tmp", true),
		dir("foo", false),
	})
}

func TestUnicodeNames(t *testing.T) {
	runCases(t, "*.ТМП\n/Кэш/\nрезерв?.txt\n", []matchCase{
		file("файл.тмп", true),
		file("Папка/ФАЙЛ.ТМП", true),
		file("Кэш/a", true),
		file("кэш/a", true),
		file("a/Кэш/a", false),
		file("резерв1.txt", true),
		file("Резерв2.TXT", true),
		file("резерв12.txt", false),
	})
}

func TestBadPatternMatchesNothing(t *testing.T) {
	runCases(t, "[abc\nfoo[\n", []matchCase{
		file("a", false),
		file("foo", false),
		file("[abc", false),
	})
}

func TestEmptyPathIsNeverIgnored(t *testing.T) {
	require.False(t, New("*").Ignored("", false))
}

// TestSuffixShortcutDoesNotChangeResults compares the optimized matching with
// the same rules evaluated without the literal-suffix shortcut.
func TestSuffixShortcutDoesNotChangeResults(t *testing.T) {
	text := DefaultUETemplate + "\n*.ТМП\nimg[0-9].png\n?.dat\nfile*name\n!keep*.log\n*.log\nlast.\n[ab]c\n"
	fast := Parse(text)
	slow := &Patterns{rules: make([]rule, len(fast.rules))}
	for i, r := range fast.rules {
		r.suffix = ""
		slow.rules[i] = r
	}

	names := []string{"a", "Thumbs.db", "x.tmp", "x.тмп", "img5.png", "img55.png", "z.dat", "file_name", "filename",
		"keep1.log", "other.log", "last.", "last", "ac", "bc", "cc", "Villa.sln", "x.VC.db", "~$a.docx", "Binaries", "Intermediate"}
	dirs := []string{"", "Content/", "Binaries/", "Plugins/X/", "Build/Win64/", "a/b/c/"}
	for _, d := range dirs {
		for _, n := range names {
			for _, isDir := range []bool{false, true} {
				path := d + n
				require.Equal(t, slow.Match(path, isDir), fast.Match(path, isDir), "path %q isDir=%v", path, isDir)
			}
		}
	}
}

func TestParseIsReusableAndConcurrentSafe(t *testing.T) {
	p := Parse(DefaultUETemplate)
	done := make(chan bool, 8)
	for range 8 {
		go func() {
			ok := p.Match("Binaries/x", false) && !p.Match("Content/x.uasset", false)
			done <- ok
		}()
	}
	for range 8 {
		require.True(t, <-done)
	}
}

func BenchmarkIgnoredUETemplate(b *testing.B) {
	m := New(DefaultUETemplate)
	list := []string{
		"Content/Maps/Level01.umap",
		"Content/__ExternalActors__/Maps/Level01/A/B/ABC123DEF456.uasset",
		"Saved/Logs/Villa.log",
		"Plugins/MyPlugin/Source/MyPlugin/Private/Module.cpp",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		_ = m.Ignored(list[i%len(list)], false)
	}
}
