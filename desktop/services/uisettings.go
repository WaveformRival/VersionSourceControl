package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// UISettings are the settings of the desktop application, kept in desktop.json
// (05 §13).
type UISettings struct {
	// Language is "ru" or "en"; "" follows the language of Windows.
	Language string `json:"language"`
	// Theme is "system", "light" or "dark".
	Theme          string `json:"theme"`
	MinimizeToTray bool   `json:"minimize_to_tray"`
}

func defaultUISettings() UISettings {
	return UISettings{Theme: "system", MinimizeToTray: true}
}

func (s UISettings) validate() error {
	if !slices.Contains([]string{"", "ru", "en"}, s.Language) {
		return fmt.Errorf("неизвестный язык %q", s.Language)
	}
	if !slices.Contains([]string{"system", "light", "dark"}, s.Theme) {
		return fmt.Errorf("неизвестная тема %q", s.Theme)
	}
	return nil
}

// ReadUISettings reads the file; a missing file or key means the default.
func ReadUISettings(path string) (UISettings, error) {
	s := defaultUISettings()
	raw, err := os.ReadFile(path) //nolint:gosec // G304: desktop.json of the application
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	read := s
	if err := json.Unmarshal(raw, &read); err != nil {
		return s, fmt.Errorf("desktop.json: %w", err)
	}
	if err := read.validate(); err != nil {
		return s, fmt.Errorf("desktop.json: %w", err)
	}
	return read, nil
}

// writeUISettings replaces the file atomically.
func writeUISettings(path string, s UISettings) (err error) {
	if err := s.validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "desktop-*.tmp")
	if err != nil {
		return err
	}
	// After the rename there is nothing to remove, and the error says so.
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
