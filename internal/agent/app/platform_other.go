//go:build !windows

package app

import (
	"errors"
	"net"
)

// DefaultPlatform has no implementation outside Windows: the agent runs there only.
func DefaultPlatform() Platform {
	return Platform{
		Acquire: func(string) (func(), error) { return nil, errors.New("the agent runs on Windows only") },
		Listen:  func(string, string) (net.Listener, error) { return nil, errors.New("the agent runs on Windows only") },
	}
}
