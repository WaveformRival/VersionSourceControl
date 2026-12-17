// Package autostart turns the start of the agent with Windows on and off: the
// value AVCSAgent of the Run key of the user (docs/plan/04-agent.md §1).
package autostart

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/windows/registry"

	"avcs/pkg/brand"
)

// ValueName is the name of the value in the Run key.
const ValueName = "AVCSAgent"

const (
	runKey          = `Software\Microsoft\Windows\CurrentVersion\Run`
	installDirValue = "InstallDir"
)

// Run is where the autostart is written. Both keys are under
// HKEY_CURRENT_USER; tests point them at keys of their own.
type Run struct {
	// RunKey holds the programs started at the logon of the user.
	RunKey string
	// InstallKey holds InstallDir, written by the installer.
	InstallKey string
}

// Default is the Run key of Windows and the key of the installer.
func Default() Run { return Run{RunKey: runKey, InstallKey: brand.RegistryKey} }

// Apply adds or removes the value. Without InstallDir (the agent was not
// installed) there is nothing to start, so enabling changes nothing.
func (r Run) Apply(enabled bool) error {
	if !enabled {
		return r.remove()
	}
	dir, err := r.installDir()
	if err != nil || dir == "" {
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.RunKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("open the Run key: %w", err)
	}
	defer func() { _ = k.Close() }() // the value is written by SetStringValue
	want := `"` + filepath.Join(dir, brand.AgentExe) + `"`
	if have, _, err := k.GetStringValue(ValueName); err == nil && have == want {
		return nil
	}
	if err := k.SetStringValue(ValueName, want); err != nil {
		return fmt.Errorf("write %s: %w", ValueName, err)
	}
	return nil
}

func (r Run) remove() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.RunKey, registry.SET_VALUE)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the Run key: %w", err)
	}
	defer func() { _ = k.Close() }() // the value is removed by DeleteValue
	if err := k.DeleteValue(ValueName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", ValueName, err)
	}
	return nil
}

// installDir is "" when the agent was not installed.
func (r Run) installDir() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.InstallKey, registry.QUERY_VALUE)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open the key of the installer: %w", err)
	}
	defer func() { _ = k.Close() }() // a read-only handle
	dir, _, err := k.GetStringValue(installDirValue)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read InstallDir: %w", err)
	}
	return dir, nil
}

// choiceValue is the check box "start at logon" of the installer (07 §6): a
// DWORD in InstallKey that the agent moves into its settings.
const choiceValue = "Autostart"

// Choice is what the installer has left for the agent; nil when nothing.
func (r Run) Choice() (*bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.InstallKey, registry.QUERY_VALUE)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the key of the installer: %w", err)
	}
	defer func() { _ = k.Close() }() // a read-only handle
	v, _, err := k.GetIntegerValue(choiceValue)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", choiceValue, err)
	}
	on := v != 0
	return &on, nil
}

// ClearChoice removes the choice once it is in the settings.
func (r Run) ClearChoice() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.InstallKey, registry.SET_VALUE)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the key of the installer: %w", err)
	}
	defer func() { _ = k.Close() }() // the value is removed by DeleteValue
	if err := k.DeleteValue(choiceValue); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", choiceValue, err)
	}
	return nil
}
