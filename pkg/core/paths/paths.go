// Package paths validates and converts repository paths (see
// docs/plan/02-storage-model.md §2).
//
// A repository path is a UTF-8 string relative to the workspace root with "/"
// as the separator. Unicode is never normalized, and paths are compared
// case-insensitively through PathKey, as Windows does.
//
// The conversion functions implement Windows path semantics on every host
// operating system, so the server (which may run on Linux) and the agent
// interpret paths identically.
package paths

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"avcs/pkg/brand"
)

const (
	// MaxPathBytes is the maximum length of a repository path in bytes.
	MaxPathBytes = 1024
	// MaxSegmentUnits is the maximum length of one path segment in UTF-16 code units.
	MaxSegmentUnits = 255
)

// Reasons reported by InvalidPathError. They are stable identifiers that
// clients map to messages for the user.
const (
	ReasonInvalidUTF8      = "invalid_utf8"
	ReasonEmpty            = "empty"
	ReasonTooLong          = "too_long"
	ReasonLeadingSlash     = "leading_slash"
	ReasonTrailingSlash    = "trailing_slash"
	ReasonDoubleSlash      = "double_slash"
	ReasonDotSegment       = "dot_segment"
	ReasonSegmentTooLong   = "segment_too_long"
	ReasonTrailingDotSpace = "trailing_dot_or_space"
	ReasonForbiddenChar    = "forbidden_char"
	ReasonReservedName     = "reserved_name"
	ReasonWorkspaceDir     = "workspace_dir"
)

var (
	// ErrInvalidPath is matched (with errors.Is) by every *InvalidPathError.
	ErrInvalidPath = errors.New("invalid path")
	// ErrOutsideRoot is returned by FromOS for a path that is not inside the workspace root.
	ErrOutsideRoot = errors.New("path is outside the workspace root")
	// ErrNotAbsolute is returned by FromOS when the root or the path is not an absolute Windows path.
	ErrNotAbsolute = errors.New("path is not absolute")
)

// InvalidPathError reports why a path violates the rules of 02 §2.1. It maps
// to the INVALID_PATH API error with details {"path", "reason"}.
type InvalidPathError struct {
	// Path is the rejected path.
	Path string
	// Reason is one of the Reason* constants.
	Reason string
}

// Error implements error.
func (e *InvalidPathError) Error() string {
	return fmt.Sprintf("invalid path %q: %s", e.Path, e.Reason)
}

// Is reports whether target is ErrInvalidPath.
func (e *InvalidPathError) Is(target error) bool {
	return target == ErrInvalidPath
}

const forbiddenChars = `<>:"\|?*`

// Validate checks p against the rules of 02 §2.1. It returns an
// *InvalidPathError that describes the first violated rule.
func Validate(p string) error {
	fail := func(reason string) error { return &InvalidPathError{Path: p, Reason: reason} }

	if len(p) == 0 {
		return fail(ReasonEmpty)
	}
	if len(p) > MaxPathBytes {
		return fail(ReasonTooLong)
	}
	if !utf8.ValidString(p) {
		return fail(ReasonInvalidUTF8)
	}
	if p[0] == '/' {
		return fail(ReasonLeadingSlash)
	}
	if p[len(p)-1] == '/' {
		return fail(ReasonTrailingSlash)
	}
	if strings.Contains(p, "//") {
		return fail(ReasonDoubleSlash)
	}
	// Control characters and the characters Windows forbids in names. Bytes of
	// multi-byte UTF-8 sequences are all >= 0x80, so a byte scan is exact.
	for i := range len(p) {
		if c := p[i]; c < 0x20 || strings.IndexByte(forbiddenChars, c) >= 0 {
			return fail(ReasonForbiddenChar)
		}
	}

	for i, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return fail(ReasonDotSegment)
		}
		if utf16Len(seg) > MaxSegmentUnits {
			return fail(ReasonSegmentTooLong)
		}
		if last := seg[len(seg)-1]; last == '.' || last == ' ' {
			return fail(ReasonTrailingDotSpace)
		}
		if isReservedName(seg) {
			return fail(ReasonReservedName)
		}
		if i == 0 && strings.ToLower(seg) == brand.WorkspaceDir {
			return fail(ReasonWorkspaceDir)
		}
	}
	return nil
}

// utf16Len returns the length of s in UTF-16 code units. s must be valid UTF-8.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// isReservedName reports whether seg is a Windows device name (CON, PRN, AUX,
// NUL, COM1-COM9, LPT1-LPT9), optionally followed by an extension.
func isReservedName(seg string) bool {
	stem := seg
	if dot := strings.IndexByte(seg, '.'); dot >= 0 {
		stem = seg[:dot]
	}
	stem = strings.ToLower(stem)
	switch stem {
	case "con", "prn", "aux", "nul":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "com") || strings.HasPrefix(stem, "lpt")) {
		return stem[3] >= '1' && stem[3] <= '9'
	}
	return false
}

// PathKey returns the comparison key of a repository path. Uniqueness of
// paths in trees, locks, history indexes and agent maps is decided by the key.
func PathKey(p string) string {
	return strings.ToLower(p)
}

// splitWindows splits an absolute Windows path (drive or UNC, with either kind
// of slash) into its volume ("D:" or "//server/share") and the cleaned list of
// segments below it: empty and "." segments are dropped, ".." removes the
// previous segment and cannot climb above the volume.
func splitWindows(p string) (string, []string, error) {
	p = strings.ReplaceAll(p, `\`, "/")

	var vol, rest string
	switch {
	case len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && p[2] == '/':
		vol, rest = p[:2], p[3:]
	case strings.HasPrefix(p, "//"):
		parts := strings.SplitN(strings.TrimLeft(p, "/"), "/", 3)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return "", nil, ErrNotAbsolute
		}
		vol, rest = "//"+parts[0]+"/"+parts[1], ""
		if len(parts) == 3 {
			rest = parts[2]
		}
	default:
		return "", nil, ErrNotAbsolute
	}

	var segs []string
	for seg := range strings.SplitSeq(rest, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(segs) > 0 {
				segs = segs[:len(segs)-1]
			}
		default:
			segs = append(segs, seg)
		}
	}
	return vol, segs, nil
}

func isLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// FromOS converts the absolute Windows path abs to a repository path relative
// to root. Both may use "\" or "/". The path is cleaned (".", ".." and
// repeated separators are resolved), must lie inside root (compared without
// regard to case, the rest keeps its original spelling) and must pass
// Validate. The root itself is not a repository path.
//
// Errors: ErrNotAbsolute, ErrOutsideRoot, or an *InvalidPathError.
func FromOS(root, abs string) (string, error) {
	rootVol, rootSegs, err := splitWindows(root)
	if err != nil {
		return "", fmt.Errorf("root %q: %w", root, err)
	}
	absVol, absSegs, err := splitWindows(abs)
	if err != nil {
		return "", fmt.Errorf("path %q: %w", abs, err)
	}

	// Segment-wise comparison: lower-casing may change byte lengths, so
	// offsets in a lower-cased string cannot be used on the original.
	if PathKey(rootVol) != PathKey(absVol) || len(absSegs) < len(rootSegs) {
		return "", fmt.Errorf("path %q: %w", abs, ErrOutsideRoot)
	}
	for i, seg := range rootSegs {
		if PathKey(seg) != PathKey(absSegs[i]) {
			return "", fmt.Errorf("path %q: %w", abs, ErrOutsideRoot)
		}
	}

	rel := strings.Join(absSegs[len(rootSegs):], "/")
	if err := Validate(rel); err != nil {
		return "", err
	}
	return rel, nil
}

// ToOS converts the repository path p to a Windows path below root, using "\"
// as the separator. It is the inverse of FromOS for valid paths; p must have
// passed Validate. An empty p yields root itself.
func ToOS(root, p string) string {
	root = strings.TrimRight(strings.ReplaceAll(root, "/", `\`), `\`)
	if p == "" {
		if len(root) == 2 && root[1] == ':' {
			return root + `\` // a drive root keeps its separator: "D:\"
		}
		return root
	}
	return root + `\` + strings.ReplaceAll(p, "/", `\`)
}
