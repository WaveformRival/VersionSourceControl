//go:build !windows

package services

import (
	"context"
	"errors"
	"log/slog"
)

// SystemUEDeps has nothing to find outside Windows.
func SystemUEDeps(log *slog.Logger) UEDeps {
	unsupported := errors.New("only on Windows")
	return UEDeps{
		RegistryEngines: func([]string) map[string]string { return nil },
		InstallDir:      func() (string, error) { return "", unsupported },
		EditorRunning:   func() (bool, error) { return false, nil },
		Elevate:         func(context.Context, []string) error { return unsupported },
		Log:             log,
	}
}
