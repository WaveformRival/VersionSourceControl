//go:build windows

package app

import (
	"errors"
	"fmt"
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// pipeBufferSize is the size of the buffers of the pipe (04 §11.1).
const pipeBufferSize = 65536

// DefaultPlatform is the Windows implementation.
func DefaultPlatform() Platform {
	return Platform{Acquire: acquireMutex, Listen: listenPipe}
}

// acquireMutex creates the named mutex Local\AVCS-Agent-<SID>. The mutex lives
// as long as the handle, so the second instance sees ERROR_ALREADY_EXISTS.
func acquireMutex(name string) (func(), error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("mutex name %q: %w", name, err)
	}
	h, err := windows.CreateMutex(nil, false, p)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			_ = windows.CloseHandle(h) // only a handle to the other instance's mutex
		}
		return nil, ErrAlreadyRunning
	}
	if err != nil {
		return nil, fmt.Errorf("create the mutex %s: %w", name, err)
	}
	return func() { _ = windows.CloseHandle(h) }, nil // the process is ending: nothing to do about an error
}

// listenPipe opens the pipe for the user with the SID alone: "D:P" is a
// protected DACL with one entry, generic all for that SID (04 §11.1).
func listenPipe(name, sid string) (net.Listener, error) {
	return winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    pipeBufferSize,
		OutputBufferSize:   pipeBufferSize,
	})
}
