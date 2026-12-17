package services

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func plugin(t *testing.T, dir, version string) {
	t.Helper()
	write(t, filepath.Join(dir, "AVCSSourceControl.uplugin"), "\ufeff{\"VersionName\":\""+version+"\"}")
}

type ueSetup struct {
	s               *UEPluginService
	install, engine string
	running         bool
	elevated        []string
}

func newUE(t *testing.T) *ueSetup {
	t.Helper()
	u := &ueSetup{install: t.TempDir(), engine: filepath.Join(t.TempDir(), "UE_5.8")}
	require.NoError(t, os.MkdirAll(filepath.Join(u.engine, "Engine"), 0o755))
	other := filepath.Join(t.TempDir(), "UE_5.6")
	require.NoError(t, os.MkdirAll(filepath.Join(other, "Engine"), 0o755))
	launcher := filepath.Join(t.TempDir(), "LauncherInstalled.dat")
	raw, err := json.Marshal(map[string]any{"InstallationList": []map[string]string{
		{"AppName": "UE_5.8", "InstallLocation": u.engine},
		{"AppName": "UE_5.4", "InstallLocation": u.engine},
		{"AppName": "Fortnite", "InstallLocation": u.engine},
		{"AppName": "UE_5.5", "InstallLocation": filepath.Join(u.engine, "gone")},
	}})
	require.NoError(t, err)
	write(t, launcher, string(raw))
	plugin(t, filepath.Join(u.install, "ueplugin", "UE_5.8", "AVCSSourceControl"), "1.1.0")
	u.s = NewUEPluginService(UEDeps{
		LauncherData: launcher,
		// The launcher wins over the registry for the same version.
		RegistryEngines: func([]string) map[string]string { return map[string]string{"5.6": other, "5.8": other} },
		InstallDir:      func() (string, error) { return u.install, nil },
		EditorRunning:   func() (bool, error) { return u.running, nil },
		Elevate:         func(_ context.Context, args []string) error { u.elevated = args; return RunInstallPlugin(args) },
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return u
}

func TestUEEngines(t *testing.T) {
	u := newUE(t)
	state, err := u.s.State()
	require.NoError(t, err)
	require.False(t, state.EditorRunning)
	require.Len(t, state.Engines, 2)
	require.Equal(t, "5.6", state.Engines[0].Version)
	require.Empty(t, state.Engines[0].AvailableVersion)
	require.Equal(t, Engine{Version: "5.8", Path: u.engine, AvailableVersion: "1.1.0"}, state.Engines[1])
}

func TestUEInstallToEngineReplacesTheOldPlugin(t *testing.T) {
	u := newUE(t)
	dst := filepath.Join(u.engine, "Engine", "Plugins", "Marketplace", "AVCSSourceControl")
	plugin(t, dst, "1.0.0")
	write(t, filepath.Join(dst, "Binaries", "stale.dll"), "old")
	write(t, filepath.Join(u.install, "ueplugin", "UE_5.8", "AVCSSourceControl", "Binaries", "new.dll"), "new")

	require.NoError(t, u.s.InstallToEngine(context.Background(), "5.8"))

	require.Equal(t, InstallPluginFlag, u.elevated[0])
	require.FileExists(t, filepath.Join(dst, "Binaries", "new.dll"))
	require.NoFileExists(t, filepath.Join(dst, "Binaries", "stale.dll"))
	left, err := os.ReadDir(filepath.Dir(dst))
	require.NoError(t, err)
	require.Len(t, left, 1, "no staged or old folder is left")
	state, err := u.s.State()
	require.NoError(t, err)
	require.Equal(t, "1.1.0", state.Engines[1].InstalledVersion)
}

func TestUEInstallToProject(t *testing.T) {
	u := newUE(t)
	root := t.TempDir()
	dst, err := u.s.InstallToProject("5.8", root)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "Plugins", "AVCSSourceControl"), dst)
	require.FileExists(t, filepath.Join(dst, "AVCSSourceControl.uplugin"))
	require.Nil(t, u.elevated, "a project needs no rights of an administrator")

	_, err = u.s.InstallToProject("5.6", root)
	require.ErrorIs(t, err, errNoBuild)
	_, err = u.s.InstallToProject(`..\..`, root)
	require.ErrorIs(t, err, errNoBuild)
}

func TestUEInstallIsRefusedWhileTheEditorRuns(t *testing.T) {
	u := newUE(t)
	u.running = true
	require.ErrorIs(t, u.s.InstallToEngine(context.Background(), "5.8"), errEditorRunning)
	_, err := u.s.InstallToProject("5.8", t.TempDir())
	require.ErrorIs(t, err, errEditorRunning)
}

func TestElevatedInstallerAcceptsOnlyTheFolderOfThePlugin(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	plugin(t, src, "1.0.0")
	write(t, filepath.Join(dst, "precious.txt"), "keep")
	require.Error(t, RunInstallPlugin([]string{InstallPluginFlag, "--src", src, "--dst", dst}))
	require.FileExists(t, filepath.Join(dst, "precious.txt"))
	require.Error(t, RunInstallPlugin([]string{InstallPluginFlag}))
}

func TestUISettingsAreSavedAndChecked(t *testing.T) {
	dir := t.TempDir()
	var saved []UISettings
	s := NewSystemService(nil, nil, dir, func(v UISettings) { saved = append(saved, v) }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.Equal(t, UISettings{Theme: "system", MinimizeToTray: true}, s.UISettings())
	want := UISettings{Language: "en", Theme: "dark"}
	require.NoError(t, s.SaveUISettings(want))
	require.Equal(t, want, s.UISettings())
	require.Error(t, s.SaveUISettings(UISettings{Language: "de", Theme: "dark"}))
	require.Equal(t, []UISettings{want}, saved)
	require.Equal(t, "en", Language(want))
}
