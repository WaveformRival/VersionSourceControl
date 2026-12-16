//go:build !windows

package workspace

import "os"

// replaceFile: the agent runs on Windows only.
func replaceFile(tmp, dst string) error { return os.Rename(tmp, dst) }

func inUse(error) bool { return false }

func setReadOnly(path string, on bool) error {
	if on {
		return os.Chmod(path, 0o400)
	}
	return os.Chmod(path, 0o600)
}
