//go:build !windows

package workspace

// networkPath reports whether the folder is on a network drive; only Windows
// tells.
func networkPath(string) bool { return false }
