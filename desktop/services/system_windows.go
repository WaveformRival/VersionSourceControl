package services

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func selectInExplorer(path string) error {
	exe := filepath.Join(os.Getenv("SystemRoot"), "explorer.exe")
	// The window of Explorer outlives the call, so there is no context to end it.
	cmd := exec.Command(exe) //nolint:gosec,noctx // G204: explorer.exe of Windows itself
	// Explorer does not understand the usual quoting of the whole argument; a
	// path of Windows has no quotes of its own.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: fmt.Sprintf(`"%s" /select,"%s"`, exe, path)}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Explorer returns a non-zero code even on success, so only its start is checked.
	return cmd.Process.Release()
}

// moveNew renames a file and fails with fs.ErrExist when the new name is taken,
// which os.Rename would replace.
func moveNew(oldPath, newPath string) error {
	from, err := windows.UTF16PtrFromString(oldPath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(newPath)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

func shellOpen(path string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return errors.New("недопустимый путь")
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}
