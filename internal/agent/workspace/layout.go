package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"avcs/pkg/brand"
)

// The files of the service folder of a working copy (04 §2).
const (
	markerFile = "workspace.json"
	stateFile  = "state.db"
	tmpDir     = "tmp"
)

// ServiceDir is <root>\.avcs.
func ServiceDir(root string) string { return filepath.Join(root, brand.WorkspaceDir) }

// StatePath is <root>\.avcs\state.db.
func StatePath(root string) string { return filepath.Join(ServiceDir(root), stateFile) }

// TmpDir is the folder of the temporary files, on the volume of the working copy.
func TmpDir(root string) string { return filepath.Join(ServiceDir(root), tmpDir) }

// Marker is workspace.json: enough to find and restore the working copy.
type Marker struct {
	WorkspaceID string `json:"workspace_id"`
	ServerURL   string `json:"server_url"`
	Repo        string `json:"repo"`
}

// ReadMarker reads <root>\.avcs\workspace.json.
func ReadMarker(root string) (Marker, error) {
	var m Marker
	raw, err := os.ReadFile(filepath.Join(ServiceDir(root), markerFile)) //nolint:gosec // G304: a file of the working copy
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("decode %s: %w", markerFile, err)
	}
	return m, nil
}

// createLayout makes .avcs (hidden), tmp and workspace.json.
func createLayout(root string, m Meta) error {
	if err := os.MkdirAll(TmpDir(root), 0o750); err != nil {
		return fmt.Errorf("create the service folder: %w", err)
	}
	if err := hide(ServiceDir(root)); err != nil {
		return fmt.Errorf("hide the service folder: %w", err)
	}
	raw, err := json.Marshal(Marker{WorkspaceID: m.WorkspaceID, ServerURL: m.ServerURL, Repo: m.Repo})
	if err != nil {
		return fmt.Errorf("encode %s: %w", markerFile, err)
	}
	path := filepath.Join(ServiceDir(root), markerFile)
	tmp := path + "." + uuid.NewString() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", markerFile, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp) // the error of the rename is the one to report
		return fmt.Errorf("rename %s: %w", markerFile, err)
	}
	return nil
}
