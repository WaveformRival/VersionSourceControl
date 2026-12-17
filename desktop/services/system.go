package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"avcs/pkg/brand"
)

// AppInfo is the result of SystemService.AppInfo. AgentVersion is empty when
// the agent does not answer.
type AppInfo struct {
	DesktopVersion string `json:"desktop_version"`
	AgentVersion   string `json:"agent_version"`
}

// Dialogs shows the file dialogs of the application.
type Dialogs interface {
	// PickFolder returns "" when the user closes the dialog.
	PickFolder(title string) (string, error)
	PickSaveFile(defaultName string) (string, error)
}

// SystemService is what the frontend asks of Windows (05 §1.1).
type SystemService struct {
	dialogs Dialogs
	agent   *AgentService
	logDir  string
	// settingsPath is desktop.json; saved is told about its new content.
	settingsPath string
	saved        func(UISettings)
	log          *slog.Logger
}

// NewSystemService returns the service. dataDir holds desktop.json and the logs
// of the client; saved is called after the settings of the window change.
func NewSystemService(dialogs Dialogs, agent *AgentService, dataDir string, saved func(UISettings), log *slog.Logger) *SystemService {
	return &SystemService{
		dialogs: dialogs, agent: agent, saved: saved, log: log,
		logDir: filepath.Join(dataDir, "logs"), settingsPath: filepath.Join(dataDir, "desktop.json"),
	}
}

var errNotAbsolute = errors.New("нужен полный путь к файлу")

// OpenInExplorer shows the file in Explorer.
func (s *SystemService) OpenInExplorer(path string) error {
	if !filepath.IsAbs(path) {
		return errNotAbsolute
	}
	if err := selectInExplorer(filepath.Clean(path)); err != nil {
		return fmt.Errorf("не удалось открыть проводник: %w", err)
	}
	return nil
}

// OpenFile opens the file with the program of its type.
func (s *SystemService) OpenFile(path string) error {
	if !filepath.IsAbs(path) {
		return errNotAbsolute
	}
	if err := shellOpen(filepath.Clean(path)); err != nil {
		return fmt.Errorf("не удалось открыть файл: %w", err)
	}
	return nil
}

// CopyAside copies the file next to itself as "<name>.mine<ext>" and returns the
// path of the copy: the own version of a conflict, kept before the one of the
// server replaces it (05 §9).
func (s *SystemService) CopyAside(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errNotAbsolute
	}
	dest, err := copyAside(filepath.Clean(path))
	if err != nil {
		s.log.Warn("cannot copy a file aside", "path", path, "error", err)
		return "", fmt.Errorf("не удалось сохранить копию: %w", err)
	}
	return dest, nil
}

// OpenLog opens the log of the agent, or the folder of the logs while there is none.
func (s *SystemService) OpenLog() error {
	if err := shellOpen(filepath.Join(s.logDir, "agent.log")); err == nil {
		return nil
	}
	if err := shellOpen(s.logDir); err != nil {
		return fmt.Errorf("не удалось открыть журнал: %w", err)
	}
	return nil
}

// UISettings returns the settings of the window (05 §13). A damaged file gives
// the defaults.
func (s *SystemService) UISettings() UISettings {
	settings, err := ReadUISettings(s.settingsPath)
	if err != nil {
		s.log.Warn("cannot read the settings", "error", err)
	}
	return settings
}

// SaveUISettings writes desktop.json.
func (s *SystemService) SaveUISettings(settings UISettings) error {
	if err := writeUISettings(s.settingsPath, settings); err != nil {
		s.log.Warn("cannot save the settings", "error", err)
		return fmt.Errorf("не удалось сохранить настройки: %w", err)
	}
	if s.saved != nil {
		s.saved(settings)
	}
	return nil
}

// PickFolder asks for a folder.
func (s *SystemService) PickFolder(title string) (string, error) {
	return s.dialogs.PickFolder(title)
}

// PickSaveFile asks where to save a file.
func (s *SystemService) PickSaveFile(defaultName string) (string, error) {
	return s.dialogs.PickSaveFile(defaultName)
}

// AppInfo returns the versions of the desktop application and of the agent.
func (s *SystemService) AppInfo(ctx context.Context) AppInfo {
	info := AppInfo{DesktopVersion: brand.Version}
	version, err := s.agent.agentVersion(ctx)
	if err != nil {
		s.log.Warn("cannot ask the version of the agent", "error", err)
		return info
	}
	info.AgentVersion = version
	return info
}
