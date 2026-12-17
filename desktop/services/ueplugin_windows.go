package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"avcs/desktop/internal/elevate"
)

const editorProcess = "UnrealEditor.exe"

// SystemUEDeps is UEDeps of this computer.
func SystemUEDeps(log *slog.Logger) UEDeps {
	return UEDeps{
		LauncherData:    filepath.Join(os.Getenv("ProgramData"), "Epic", "UnrealEngineLauncher", "LauncherInstalled.dat"),
		RegistryEngines: registryEngines,
		InstallDir:      installDir,
		EditorRunning:   func() (bool, error) { return processRunning(editorProcess) },
		Elevate: func(ctx context.Context, args []string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			return elevate.Run(ctx, exe, args)
		},
		Log: log,
	}
}

func registryEngines(versions []string) map[string]string {
	found := map[string]string{}
	for _, v := range versions {
		if path, err := readString(registry.LOCAL_MACHINE, `SOFTWARE\EpicGames\Unreal Engine\`+v, "InstalledDirectory"); err == nil {
			found[v] = path
		}
	}
	return found
}

// installDir is InstallDir of the installer (07), or the folder of the
// executable for an application that was not installed.
func installDir() (string, error) {
	dir, err := readString(registry.CURRENT_USER, `Software\AVCS`, "InstallDir")
	if err == nil && dir != "" {
		return dir, nil
	}
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

func readString(root registry.Key, path, name string) (value string, err error) {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, key.Close()) }()
	value, _, err = key.GetStringValue(name)
	return value, err
}

func processRunning(name string) (running bool, err error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, fmt.Errorf("list the processes: %w", err)
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(snapshot)) }()
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), name) {
			return true, nil
		}
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return false, nil
	}
	return false, fmt.Errorf("list the processes: %w", err)
}
