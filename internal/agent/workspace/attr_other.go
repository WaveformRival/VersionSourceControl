//go:build !windows

package workspace

import "os"

func hide(string) error { return nil }

func makeWritable(path string) error { return os.Chmod(path, 0o600) }
