//go:build !windows

package workspace

import "errors"

// watchDir: the agent runs on Windows only.
func watchDir(string, int, watchSink) (func(), error) {
	return nil, errors.New("watching is not supported on this system")
}
