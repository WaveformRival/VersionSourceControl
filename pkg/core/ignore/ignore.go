// Package ignore implements the .avcsignore pattern language (see
// docs/plan/02-storage-model.md §12 and §8.1).
//
// The syntax is that of .gitignore: comments, negation with "!", anchoring
// with a leading or inner "/", directory-only patterns with a trailing "/" and
// "**". Matching is case-insensitive: both the pattern and the path are
// lower-cased first, as paths are compared by paths.PathKey everywhere.
package ignore

import (
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"

	"avcs/pkg/brand"
	"avcs/pkg/core/paths"
)

// DefaultUETemplate is the .avcsignore written to the root of an imported
// Unreal Engine project when the file does not exist yet.
const DefaultUETemplate = `# AVCS ignore — синтаксис как у .gitignore
# Unreal Engine: генерируемые папки
/Binaries/
/Intermediate/
/DerivedDataCache/
/Saved/
/Build/**/Intermediate/
Plugins/**/Intermediate/
# Для C++-проектов бинарники плагинов можно игнорировать; для Blueprint-only проектов НЕ игнорируйте Plugins/**/Binaries/
# IDE
/.vs/
/.vscode/
/.idea/
*.sln
*.suo
*.sdf
*.opensdf
*.VC.db
*.VC.opendb
# Системный мусор
Thumbs.db
Desktop.ini
.DS_Store
~$*
*.tmp
`

// Patterns is a compiled list of gitignore-style patterns. The zero value
// matches nothing. A Patterns value is immutable and safe for concurrent use.
type Patterns struct {
	rules []rule
}

type rule struct {
	pattern gitignore.Pattern
	// nameOnly is true for patterns without an inner "/": they apply to the
	// name of an entry at any depth, never to the directories above it.
	nameOnly bool
	// suffix is the literal tail of a nameOnly pattern ("." plus the
	// extension for "*.ext"). A name that does not end with it cannot match,
	// which lets most patterns be skipped with a cheap string comparison.
	suffix string
}

// Parse compiles the text of an ignore file. Lines are separated by "\n" or
// "\r\n". Blank lines and lines starting with "#" are skipped, a leading UTF-8
// byte order mark is dropped. Escaping with a backslash is not supported.
func Parse(text string) *Patterns {
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	p := &Patterns{}
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.ToLower(line)
		nameOnly, suffix := analyze(line)
		p.rules = append(p.rules, rule{
			pattern:  gitignore.ParsePattern(line, nil),
			nameOnly: nameOnly,
			suffix:   suffix,
		})
	}
	return p
}

// analyze reports whether the pattern line, after removing the negation mark,
// trailing spaces and the trailing "/", contains no "/" (nameOnly), and, for
// such a pattern, its literal tail after the last wildcard or escape.
func analyze(line string) (nameOnly bool, suffix string) {
	line = strings.TrimPrefix(line, "!")
	if !strings.HasSuffix(line, `\ `) {
		line = strings.TrimRight(line, " ")
	}
	line = strings.TrimSuffix(line, "/")
	if strings.Contains(line, "/") {
		return false, ""
	}
	if strings.Contains(line, `\`) {
		return true, "" // escapes are rare: skip the optimization
	}
	return true, line[strings.LastIndexAny(line, "*?[]")+1:]
}

// Match reports whether the repository path p (with "/" separators) is
// selected by the patterns. isDir tells whether p names a directory.
//
// As in Git, an entry is selected if the last matching pattern is not a
// negation, and everything below a selected directory is selected too: a file
// cannot be re-included while one of its parent directories is selected.
func (p *Patterns) Match(path string, isDir bool) bool {
	if p == nil || len(p.rules) == 0 || path == "" {
		return false
	}
	parts := strings.Split(paths.PathKey(path), "/")
	for i := range parts {
		dir := isDir || i < len(parts)-1
		if p.matchEntry(parts[:i+1], dir) {
			return true
		}
	}
	return false
}

// matchEntry applies the last matching pattern to the entry that ends the prefix.
func (p *Patterns) matchEntry(prefix []string, isDir bool) bool {
	for i := len(p.rules) - 1; i >= 0; i-- {
		r := p.rules[i]
		target := prefix
		if r.nameOnly {
			target = prefix[len(prefix)-1:]
			if r.suffix != "" && !strings.HasSuffix(target[0], r.suffix) {
				continue
			}
		}
		if res := r.pattern.Match(target, isDir); res != gitignore.NoMatch {
			return res == gitignore.Exclude
		}
	}
	return false
}

// Matcher decides which workspace paths are ignored: those selected by the
// root .avcsignore plus the service directory, which is always ignored.
type Matcher struct {
	patterns *Patterns
}

// New returns a Matcher for the text of the root .avcsignore. Empty text is valid.
// Only the root file counts: ignore files in subdirectories are not supported.
func New(text string) *Matcher {
	return &Matcher{patterns: Parse(text)}
}

// Ignored reports whether the repository path p is ignored. isDir tells
// whether p is a directory. The service directory ".avcs" (any case) and
// everything below it is always ignored. Whether an ignored path that is
// already tracked stays tracked is decided by the caller, as in Git.
func (m *Matcher) Ignored(path string, isDir bool) bool {
	first, _, _ := strings.Cut(path, "/")
	if paths.PathKey(first) == brand.WorkspaceDir {
		return true
	}
	return m.patterns.Match(path, isDir)
}
