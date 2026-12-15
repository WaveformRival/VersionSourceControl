package paths

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	segment255 := strings.Repeat("a", 255)
	// 4 segments of 255 bytes plus 3 separators = 1023 bytes.
	path1023 := strings.Join([]string{segment255, segment255, segment255, segment255}, "/")
	// 5 segments of 200 bytes and a sixth one: 1004 + 1 + 19 = 1024 bytes.
	seg200 := strings.Repeat("a", 200)
	path1024 := strings.Join([]string{seg200, seg200, seg200, seg200, seg200, strings.Repeat("b", 19)}, "/")
	path1025 := path1024 + "b"

	tests := []struct {
		name   string
		path   string
		reason string // empty means valid
	}{
		// Valid paths.
		{"simple file", "a.txt", ""},
		{"nested", "Content/Maps/Level01.umap", ""},
		{"OFPA external actors", "Content/__ExternalActors__/Maps/Level01/A/B/ABC123.uasset", ""},
		{"Cyrillic", "Контент/Материалы/Стена_01.uasset", ""},
		{"spaces inside", "My Project/Some File.uasset", ""},
		{"leading space in name", " a/ b", ""},
		{"dots inside", "a.b.c/d..e", ""},
		{"hidden file", ".gitkeep", ""},
		{"ignore file", ".avcsignore", ""},
		{"avcs not at start", "Content/.avcs/x", ""},
		{"avcs as prefix of a name", ".avcs2/x", ""},
		{"similar to reserved", "console/aux1/com0.txt/lpt10", ""},
		{"DEL is allowed", "a\x7fb", ""},
		{"emoji", "Новый 😀/файл.txt", ""},
		{"max total length", path1024, ""},
		{"segment of 255 units", segment255, ""},
		{"segment of 127 emoji plus a letter (255 units)", strings.Repeat("😀", 127) + "a", ""},
		{"255 Cyrillic letters (510 bytes)", strings.Repeat("ж", 255), ""},
		{"1023 bytes", path1023, ""},

		// Rule 1: UTF-8 and length.
		{"empty", "", ReasonEmpty},
		{"invalid UTF-8", "a\xffb", ReasonInvalidUTF8},
		{"truncated UTF-8", "a\xd0", ReasonInvalidUTF8},
		{"encoded surrogate", "a\xed\xa0\x80b", ReasonInvalidUTF8},
		{"1025 bytes", path1025, ReasonTooLong},

		// Rule 2: slashes.
		{"leading slash", "/a", ReasonLeadingSlash},
		{"only a slash", "/", ReasonLeadingSlash},
		{"trailing slash", "a/", ReasonTrailingSlash},
		{"double slash", "a//b", ReasonDoubleSlash},

		// Rule 3: segments.
		{"dot segment", "a/./b", ReasonDotSegment},
		{"dot only", ".", ReasonDotSegment},
		{"dotdot segment", "a/../b", ReasonDotSegment},
		{"dotdot at start", "../a", ReasonDotSegment},
		{"segment of 256 units", strings.Repeat("a", 256), ReasonSegmentTooLong},
		{"segment of 128 emoji (256 units)", strings.Repeat("😀", 128), ReasonSegmentTooLong},
		{"long segment in the middle", "a/" + strings.Repeat("я", 256) + "/b", ReasonSegmentTooLong},
		{"trailing dot", "a/b.", ReasonTrailingDotSpace},
		{"trailing dots", "a/b...", ReasonTrailingDotSpace},
		{"trailing space", "a/b ", ReasonTrailingDotSpace},
		{"trailing dot in a directory", "a./b", ReasonTrailingDotSpace},
		{"only a space", " ", ReasonTrailingDotSpace},

		// Rule 4: forbidden characters.
		{"less-than", "a<b", ReasonForbiddenChar},
		{"greater-than", "a>b", ReasonForbiddenChar},
		{"colon", "a:b", ReasonForbiddenChar},
		{"alternate data stream", "file.txt:stream", ReasonForbiddenChar},
		{"drive letter", "D:/x", ReasonForbiddenChar},
		{"double quote", `a"b`, ReasonForbiddenChar},
		{"backslash", `a\b`, ReasonForbiddenChar},
		{"pipe", "a|b", ReasonForbiddenChar},
		{"question mark", "a?b", ReasonForbiddenChar},
		{"asterisk", "a*b", ReasonForbiddenChar},
		{"NUL character", "a\x00b", ReasonForbiddenChar},
		{"tab", "a\tb", ReasonForbiddenChar},
		{"newline", "a\nb", ReasonForbiddenChar},
		{"0x1F", "a\x1fb", ReasonForbiddenChar},

		// Rule 5: reserved Windows names.
		{"CON", "CON", ReasonReservedName},
		{"lower-case con", "con", ReasonReservedName},
		{"PRN", "dir/PRN", ReasonReservedName},
		{"AUX with extension", "aux.uasset", ReasonReservedName},
		{"NUL with extension", "Content/nul.txt", ReasonReservedName},
		{"mixed case Nul", "NuL", ReasonReservedName},
		{"COM1", "COM1", ReasonReservedName},
		{"COM9 with extension", "x/com9.log", ReasonReservedName},
		{"LPT1", "lpt1", ReasonReservedName},
		{"LPT9 with extension", "LPT9.txt", ReasonReservedName},
		{"reserved directory name", "Content/aux/file.txt", ReasonReservedName},
		{"reserved with multiple extensions", "con.tar.gz", ReasonReservedName},

		// Rule 6: the workspace service directory.
		{"avcs directory", ".avcs/state.db", ReasonWorkspaceDir},
		{"avcs alone", ".avcs", ReasonWorkspaceDir},
		{"AVCS upper case", ".AVCS/x", ReasonWorkspaceDir},
		{"avcs mixed case", ".AvCs/x", ReasonWorkspaceDir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.path)
			if tt.reason == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidPath)

			var pe *InvalidPathError
			require.True(t, errors.As(err, &pe))
			require.Equal(t, tt.reason, pe.Reason)
			require.Equal(t, tt.path, pe.Path)
		})
	}
	require.GreaterOrEqual(t, len(tests), 40)
}

func TestValidateErrorMessage(t *testing.T) {
	err := Validate("a:b")
	require.EqualError(t, err, `invalid path "a:b": forbidden_char`)
}

func TestPathKey(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"Content/A.uasset", "content/a.uasset"},
		{"content/a.uasset", "content/a.uasset"},
		{"CONTENT/A.UASSET", "content/a.uasset"},
		{"Контент/Стена.uasset", "контент/стена.uasset"},
		{"КОНТЕНТ/СТЕНА.UASSET", "контент/стена.uasset"},
		{"Ünïcödé", "ünïcödé"},
		{"", ""},
	}
	for _, tt := range tests {
		require.Equal(t, tt.want, PathKey(tt.in), tt.in)
	}

	require.Equal(t, PathKey("Content/A.uasset"), PathKey("content/a.UASSET"))
	require.NotEqual(t, PathKey("a/b"), PathKey("a/c"))
}

func TestPathKeyDoesNotNormalizeUnicode(t *testing.T) {
	nfc := "caf\u00e9"  // é as one code point
	nfd := "cafe\u0301" // e followed by a combining accent
	require.NoError(t, Validate(nfc))
	require.NoError(t, Validate(nfd))
	require.NotEqual(t, PathKey(nfc), PathKey(nfd), "NFC and NFD forms stay different")
}

func TestFromOS(t *testing.T) {
	tests := []struct {
		name string
		root string
		abs  string
		want string
	}{
		{"backslashes", `D:\Projects\Villa`, `D:\Projects\Villa\Content\A.uasset`, "Content/A.uasset"},
		{"forward slashes from UE", `D:\Projects\Villa`, `D:/Projects/Villa/Content/A.uasset`, "Content/A.uasset"},
		{"mixed slashes", `D:\Projects\Villa`, `D:\Projects/Villa\Content/A.uasset`, "Content/A.uasset"},
		{"root with forward slashes", `D:/Projects/Villa`, `D:\Projects\Villa\Content\A.uasset`, "Content/A.uasset"},
		{"root with trailing slash", `D:\Projects\Villa\`, `D:\Projects\Villa\x.txt`, "x.txt"},
		{"root differs in case", `D:\Projects\Villa`, `d:\PROJECTS\villa\Content\a.uasset`, "Content/a.uasset"},
		{"keeps case of the rest", `D:\Projects\Villa`, `D:\Projects\Villa\CoNtEnT\MiXeD.UASSET`, "CoNtEnT/MiXeD.UASSET"},
		{"dot segments", `D:\Projects\Villa`, `D:\Projects\Villa\.\Content\.\A.uasset`, "Content/A.uasset"},
		{"dotdot stays inside", `D:\Projects\Villa`, `D:\Projects\Villa\Content\..\Maps\L.umap`, "Maps/L.umap"},
		{"repeated separators", `D:\Projects\Villa`, `D:\\Projects\\Villa\\\Content\\A.uasset`, "Content/A.uasset"},
		{"trailing separator on the path", `D:\Projects\Villa`, `D:\Projects\Villa\Content\`, "Content"},
		{"drive root", `D:\`, `D:\a.txt`, "a.txt"},
		{"drive root nested", `D:/`, `d:/Dir/a.txt`, "Dir/a.txt"},
		{"Cyrillic", `D:\Проекты\Вилла`, `D:\ПРОЕКТЫ\Вилла\Контент\Стена.uasset`, "Контент/Стена.uasset"},
		{"upper case with multi-rune lower case", `D:\Projects\Villa`, `D:\Projects\Villa\İstanbul\a.uasset`, "İstanbul/a.uasset"},
		{"root with a longer upper case form", `D:\İ`, `D:\i\a.uasset`, "a.uasset"},
		{"UNC", `\\srv\share\proj`, `\\SRV\Share\proj\Content\A.uasset`, "Content/A.uasset"},
		{"UNC share root", `\\srv\share`, `//srv/share/a.txt`, "a.txt"},
		{"spaces in names", `D:\My Projects\Villa 2`, `D:\My Projects\Villa 2\Some Dir\Some File.uasset`, "Some Dir/Some File.uasset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromOS(tt.root, tt.abs)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestFromOSOutsideRoot(t *testing.T) {
	tests := []struct {
		name string
		root string
		abs  string
	}{
		{"sibling directory", `D:\Projects\Villa`, `D:\Projects\Other\a.txt`},
		{"sibling with the same prefix", `D:\Projects\Villa`, `D:\Projects\Villa2\a.txt`},
		{"parent directory", `D:\Projects\Villa`, `D:\Projects\a.txt`},
		{"another drive", `D:\Projects\Villa`, `E:\Projects\Villa\a.txt`},
		{"dotdot escapes the root", `D:\Projects\Villa`, `D:\Projects\Villa\..\Other\a.txt`},
		{"dotdot to the drive root", `D:\Projects\Villa`, `D:\Projects\Villa\..\..\..\..\a.txt`},
		{"another UNC share", `\\srv\share\proj`, `\\srv\docs\proj\a.txt`},
		{"another UNC server", `\\srv\share`, `\\srv2\share\a.txt`},
		{"UNC path for a drive root", `D:\Projects\Villa`, `\\srv\share\Projects\Villa\a.txt`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromOS(tt.root, tt.abs)
			require.ErrorIs(t, err, ErrOutsideRoot)
			require.Empty(t, got)
		})
	}
}

func TestFromOSNotAbsolute(t *testing.T) {
	tests := []struct {
		name string
		root string
		abs  string
	}{
		{"relative path", `D:\Projects\Villa`, `Content\a.txt`},
		{"drive relative", `D:\Projects\Villa`, `D:Content\a.txt`},
		{"rooted without a drive", `D:\Projects\Villa`, `\Projects\Villa\a.txt`},
		{"empty path", `D:\Projects\Villa`, ``},
		{"repository path", `D:\Projects\Villa`, `Content/a.txt`},
		{"relative root", `Projects\Villa`, `D:\Projects\Villa\a.txt`},
		{"empty root", ``, `D:\a.txt`},
		{"incomplete UNC", `D:\Projects\Villa`, `\\srv`},
		{"UNC without share", `\\srv\`, `\\srv\share\a.txt`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := FromOS(tt.root, tt.abs)
			require.ErrorIs(t, err, ErrNotAbsolute)
		})
	}
}

func TestFromOSInvalidResult(t *testing.T) {
	const root = `D:\Projects\Villa`
	tests := []struct {
		name   string
		abs    string
		reason string
	}{
		{"root itself", root, ReasonEmpty},
		{"root with trailing slash", root + `\`, ReasonEmpty},
		{"dotdot back to the root", root + `\Content\..`, ReasonEmpty},
		{"reserved name", root + `\Content\CON.uasset`, ReasonReservedName},
		{"service directory", root + `\.avcs\state.db`, ReasonWorkspaceDir},
		{"service directory in other case", root + `\.AVCS\state.db`, ReasonWorkspaceDir},
		{"trailing dot", root + `\Content\file.`, ReasonTrailingDotSpace},
		{"alternate data stream", root + `\a.txt:stream`, ReasonForbiddenChar},
		{"wildcard", root + `\a*.txt`, ReasonForbiddenChar},
		{"too long", root + `\` + strings.Repeat("a", 256), ReasonSegmentTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := FromOS(root, tt.abs)
			require.ErrorIs(t, err, ErrInvalidPath)
			var pe *InvalidPathError
			require.True(t, errors.As(err, &pe))
			require.Equal(t, tt.reason, pe.Reason)
		})
	}
}

func TestFromOSLongPaths(t *testing.T) {
	const root = `D:\Проекты\Вилла`
	seg := strings.Repeat("ж", 100) // 200 bytes
	rel := strings.Join([]string{seg, seg, seg, seg, seg}, "/")
	require.Len(t, rel, 1004)

	got, err := FromOS(root, ToOS(root, rel))
	require.NoError(t, err)
	require.Equal(t, rel, got)

	// The OS path may be much longer than the repository limit; only the
	// part below the root counts.
	deepRoot := `D:\` + strings.Repeat(`very long directory name\`, 20) + `Villa`
	got, err = FromOS(deepRoot, deepRoot+`\Content\a.uasset`)
	require.NoError(t, err)
	require.Equal(t, "Content/a.uasset", got)

	// One byte over the limit.
	_, err = FromOS(root, ToOS(root, rel+"/"+strings.Repeat("a", 21)))
	require.ErrorIs(t, err, ErrInvalidPath)
}

func TestToOS(t *testing.T) {
	tests := []struct {
		name string
		root string
		p    string
		want string
	}{
		{"simple", `D:\Projects\Villa`, "Content/A.uasset", `D:\Projects\Villa\Content\A.uasset`},
		{"single file", `D:\Projects\Villa`, "a.txt", `D:\Projects\Villa\a.txt`},
		{"root with trailing backslash", `D:\Projects\Villa\`, "a.txt", `D:\Projects\Villa\a.txt`},
		{"root with forward slashes", `D:/Projects/Villa`, "a/b.txt", `D:\Projects\Villa\a\b.txt`},
		{"drive root", `D:\`, "a.txt", `D:\a.txt`},
		{"Cyrillic", `D:\Проекты`, "Контент/Стена.uasset", `D:\Проекты\Контент\Стена.uasset`},
		{"UNC", `\\srv\share\proj`, "a/b", `\\srv\share\proj\a\b`},
		{"empty path is the root", `D:\Projects\Villa`, "", `D:\Projects\Villa`},
		{"empty path with trailing backslash", `D:\Projects\Villa\`, "", `D:\Projects\Villa`},
		{"empty path on a drive root", `D:\`, "", `D:\`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, ToOS(tt.root, tt.p))
		})
	}
}

func TestRoundTrip(t *testing.T) {
	roots := []string{`D:\Projects\Villa`, `d:/Projects/Villa/`, `\\srv\share\proj`, `D:\`}
	paths := []string{
		"a.txt",
		"Content/Maps/Level01.umap",
		"Контент/Материалы/Стена_01.uasset",
		"Новый 😀/файл.txt",
		"A/b/C/d/E.uasset",
	}
	for _, root := range roots {
		for _, p := range paths {
			require.NoError(t, Validate(p))
			got, err := FromOS(root, ToOS(root, p))
			require.NoError(t, err, "root %q path %q", root, p)
			require.Equal(t, p, got)
		}
	}
}

// FuzzValidate checks that accepted paths satisfy the rules and survive a
// conversion to an OS path and back. Under `go test` only the seeds run.
func FuzzValidate(f *testing.F) {
	for _, seed := range []string{"a.txt", "a/b/c", "", "/", "a//b", "con", "a\x00", "😀/x", ".avcs/x", "a/../b", "ж/ж"} {
		f.Add(seed)
	}
	const root = `D:\Projects\Villa`
	f.Fuzz(func(t *testing.T, p string) {
		if Validate(p) != nil {
			return
		}
		require.True(t, len(p) >= 1 && len(p) <= MaxPathBytes)
		require.NotContains(t, p, `\`)
		require.NotContains(t, p, "//")
		got, err := FromOS(root, ToOS(root, p))
		require.NoError(t, err)
		require.Equal(t, p, got)
		require.Equal(t, PathKey(p), PathKey(got))
	})
}
