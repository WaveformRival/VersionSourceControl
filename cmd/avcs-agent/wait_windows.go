//go:build windows

package main

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

// waitProcessExit waits until the process with the pid ends. A process that
// is gone already (it cannot be opened) counts as ended.
func waitProcessExit(pid int, timeout time.Duration) (bool, error) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid)) //nolint:gosec // G115: a process id fits in 32 bits
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) { // there is no such process
			return true, nil
		}
		return false, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()                             // a handle for waiting only
	ev, err := windows.WaitForSingleObject(h, uint32(timeout.Milliseconds())) //nolint:gosec // G115: 15 seconds fit
	if err != nil {
		return false, fmt.Errorf("wait for process %d: %w", pid, err)
	}
	return ev == windows.WAIT_OBJECT_0, nil
}
