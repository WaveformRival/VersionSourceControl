//go:build !windows

package agentclient

import (
	"context"
	"net"
	"os"
)

// The agent exists on Windows only; on other systems the package builds so
// that the shared code can be tested, and every connection attempt fails.

func dialPipe(context.Context, string) (net.Conn, error) {
	return nil, ErrUnsupported
}

// DefaultPipeName is not available on this system.
func DefaultPipeName() (string, error) {
	return "", ErrUnsupported
}

func systemEnv() env {
	return env{
		getenv:       os.Getenv,
		readFile:     os.ReadFile,
		dial:         func(context.Context, string) (net.Conn, error) { return nil, ErrUnsupported },
		localAppData: func() string { return os.Getenv("LOCALAPPDATA") },
		installDir:   func() (string, error) { return "", ErrNotInstalled },
		start:        func(string) error { return ErrUnsupported },
		defaultPipe:  DefaultPipeName,
	}
}
