package services

// «Unreal Engine» of the application (05 §11): the installed engines and the
// installation of the plugin into an engine or into a project.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	pluginName = "AVCSSourceControl"
	// InstallPluginFlag starts the application as the elevated installer.
	InstallPluginFlag = "--install-plugin"
)

// engineVersions are the supported versions of Unreal Engine.
var engineVersions = []string{"5.5", "5.6", "5.7", "5.8"} //nolint:gochecknoglobals // a constant list

// Engine is an installed engine. The versions of the plugin are empty when it
// is not installed, or when the application has no build for this engine.
type Engine struct {
	Version          string `json:"version"`
	Path             string `json:"path"`
	InstalledVersion string `json:"installed_version"`
	AvailableVersion string `json:"available_version"`
}

// UEState is what the page «Unreal Engine» shows.
type UEState struct {
	Engines       []Engine `json:"engines"`
	EditorRunning bool     `json:"editor_running"`
}

// UEDeps is what the service asks of the computer.
type UEDeps struct {
	// LauncherData is LauncherInstalled.dat of the Epic Games Launcher.
	LauncherData string
	// RegistryEngines maps a version to its folder, after the registry.
	RegistryEngines func(versions []string) map[string]string
	// InstallDir is the folder of the installed application.
	InstallDir    func() (string, error)
	EditorRunning func() (bool, error)
	// Elevate runs RunInstallPlugin with the rights of an administrator.
	Elevate func(ctx context.Context, args []string) error
	Log     *slog.Logger
}

// UEPluginService finds engines and installs the plugin.
type UEPluginService struct{ deps UEDeps }

// NewUEPluginService returns the service.
func NewUEPluginService(deps UEDeps) *UEPluginService { return &UEPluginService{deps: deps} }

var (
	errEditorRunning = errors.New("закройте Unreal Editor")
	errNoBuild       = errors.New("в программе нет плагина для этой версии Unreal Engine")
)

// State lists the engines of versions 5.5–5.8.
func (s *UEPluginService) State() (UEState, error) {
	running, err := s.deps.EditorRunning()
	if err != nil {
		return UEState{}, fmt.Errorf("не удалось проверить, запущен ли Unreal Editor: %w", err)
	}
	state := UEState{Engines: []Engine{}, EditorRunning: running}
	for version, path := range s.engines() {
		e := Engine{Version: version, Path: path, InstalledVersion: s.pluginVersion(engineTarget(path))}
		if src, err := s.source(version); err == nil {
			e.AvailableVersion = s.pluginVersion(src)
		}
		state.Engines = append(state.Engines, e)
	}
	slices.SortFunc(state.Engines, func(a, b Engine) int { return strings.Compare(a.Version, b.Version) })
	return state, nil
}

// InstallToEngine copies the plugin into an engine; Windows asks for the rights
// of an administrator.
func (s *UEPluginService) InstallToEngine(ctx context.Context, version string) error {
	path, ok := s.engines()[version]
	if !ok {
		return fmt.Errorf("Unreal Engine %s не найден", version) //nolint:staticcheck // ST1005: a name
	}
	src, err := s.check(version)
	if err != nil {
		return err
	}
	if err := s.deps.Elevate(ctx, []string{InstallPluginFlag, "--src", src, "--dst", engineTarget(path)}); err != nil {
		s.deps.Log.Warn("cannot install the plugin into an engine", "version", version, "error", err)
		return fmt.Errorf("не удалось установить плагин: %w", err)
	}
	return nil
}

// InstallToProject copies the plugin into Plugins of a working copy and returns
// its folder.
func (s *UEPluginService) InstallToProject(version, root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", errNotAbsolute
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return "", errors.New("папка рабочей копии не найдена")
	}
	src, err := s.check(version)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(root, "Plugins", pluginName)
	if err := installPlugin(src, dst); err != nil {
		s.deps.Log.Warn("cannot install the plugin into a project", "error", err)
		return "", fmt.Errorf("не удалось установить плагин: %w", err)
	}
	return dst, nil
}

// check refuses while the editor runs and returns the source of the version.
func (s *UEPluginService) check(version string) (string, error) {
	running, err := s.deps.EditorRunning()
	if err != nil {
		return "", fmt.Errorf("не удалось проверить, запущен ли Unreal Editor: %w", err)
	}
	if running {
		return "", errEditorRunning
	}
	src, err := s.source(version)
	if err != nil || s.pluginVersion(src) == "" {
		return "", errNoBuild
	}
	return src, nil
}

func (s *UEPluginService) source(version string) (string, error) {
	// The version goes into a path.
	if !slices.Contains(engineVersions, version) {
		return "", errNoBuild
	}
	dir, err := s.deps.InstallDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ueplugin", "UE_"+version, pluginName), nil
}

func engineTarget(engine string) string {
	return filepath.Join(engine, "Engine", "Plugins", "Marketplace", pluginName)
}

// engines maps a version to its folder: the launcher first, then the registry.
func (s *UEPluginService) engines() map[string]string {
	found := map[string]string{}
	add := func(version, path string) {
		if _, ok := found[version]; ok || !slices.Contains(engineVersions, version) || !filepath.IsAbs(path) {
			return
		}
		if fi, err := os.Stat(filepath.Join(path, "Engine")); err == nil && fi.IsDir() {
			found[version] = filepath.Clean(path)
		}
	}
	var launcher struct {
		InstallationList []struct {
			AppName         string
			InstallLocation string
		}
	}
	if err := readJSON(s.deps.LauncherData, &launcher); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.deps.Log.Warn("cannot read the list of the launcher", "error", err)
	}
	for _, i := range launcher.InstallationList {
		if version, ok := strings.CutPrefix(i.AppName, "UE_"); ok {
			add(version, i.InstallLocation)
		}
	}
	for version, path := range s.deps.RegistryEngines(engineVersions) {
		add(version, path)
	}
	return found
}

// pluginVersion is VersionName of the plugin in the folder, "" without one.
func (s *UEPluginService) pluginVersion(dir string) string {
	var plugin struct{ VersionName string }
	err := readJSON(filepath.Join(dir, pluginName+".uplugin"), &plugin)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.deps.Log.Warn("cannot read the plugin", "dir", dir, "error", err)
	}
	return plugin.VersionName
}

// readJSON reads a file of Unreal, which may start with a byte order mark.
func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: files of the engine and of the plugin
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\ufeff")), v)
}

// RunInstallPlugin is the elevated mode: --install-plugin --src <…> --dst <…>.
// It deletes the old folder, so it accepts only the folder of the plugin in an
// engine.
func RunInstallPlugin(args []string) error {
	if len(args) != 5 || args[0] != InstallPluginFlag || args[1] != "--src" || args[3] != "--dst" {
		return errors.New("usage: --install-plugin --src <dir> --dst <dir>")
	}
	src, dst := filepath.Clean(args[2]), filepath.Clean(args[4])
	want := engineTarget("")
	if !filepath.IsAbs(src) || !filepath.IsAbs(dst) ||
		!strings.HasSuffix(strings.ToLower(dst), strings.ToLower(string(filepath.Separator)+want)) {
		return fmt.Errorf("the destination must be <engine>%c%s", filepath.Separator, want)
	}
	return installPlugin(src, dst)
}

// installPlugin replaces dst with a copy of src. The copy is made and verified
// next to dst, so a failure keeps the old plugin.
func installPlugin(src, dst string) (err error) {
	if _, err := os.Stat(filepath.Join(src, pluginName+".uplugin")); err != nil {
		return fmt.Errorf("no plugin in %s: %w", src, err)
	}
	staged, old := dst+".new-"+rand.Text()[:8], dst+".old-"+rand.Text()[:8]
	defer func() { err = errors.Join(err, os.RemoveAll(staged)) }()
	if err := copyTree(src, staged); err != nil {
		return err
	}
	replaced := true
	if err := os.Rename(dst, old); errors.Is(err, fs.ErrNotExist) {
		replaced = false
	} else if err != nil {
		return err
	}
	if err := os.Rename(staged, dst); err != nil {
		if replaced {
			return errors.Join(err, os.Rename(old, dst))
		}
		return err
	}
	if replaced {
		return os.RemoveAll(old)
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755) //nolint:gosec // G301: a folder of the engine or of a project
		}
		// A link would let the elevated copy read what it must not.
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		return copyVerified(path, target)
	})
}

func copyVerified(src, dst string) (err error) {
	in, err := os.Open(src) //nolint:gosec // G304: a file of the plugin
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()                                      // only read
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // G302,G304: as the source
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	want, err := copyContent(io.Discard, src)
	if err != nil {
		return err
	}
	got, err := copyContent(io.Discard, dst)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("the copy of %s differs from the original", src)
	}
	return nil
}
