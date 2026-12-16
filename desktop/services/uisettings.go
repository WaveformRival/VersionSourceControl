package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// UISettings are the settings of the desktop application, kept in desktop.json
// (05 §13).
type UISettings struct {
	MinimizeToTray bool `json:"minimize_to_tray"`
}

// ReadUISettings reads the file; a missing file or key means the default.
func ReadUISettings(path string) (UISettings, error) {
	s := UISettings{MinimizeToTray: true}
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
	return read, nil
}
