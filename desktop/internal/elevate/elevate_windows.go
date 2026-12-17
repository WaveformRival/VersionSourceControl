// Package elevate runs a program with the rights of an administrator (05 §11).
package elevate

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrCancelled is the refusal of the question of UAC.
var ErrCancelled = errors.New("установка отменена: не даны права администратора")

// ShellExecuteW cannot tell the exit code, so its Ex form is used.
var shellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW") //nolint:gochecknoglobals // a DLL entry

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
)

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	window     windows.Handle
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    windows.Handle
	idList     uintptr
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

// commandLine quotes the arguments as the C runtime of Windows reads them.
func commandLine(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = windows.EscapeArg(a)
	}
	return strings.Join(quoted, " ")
}

// Run starts exe elevated, waits for it and fails when its exit code is not 0.
// Canceling ctx stops the waiting only: an elevated process cannot be ended.
func Run(ctx context.Context, exe string, args []string) (err error) {
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	parameters, err := windows.UTF16PtrFromString(commandLine(args))
	if err != nil {
		return err
	}
	info := shellExecuteInfo{
		mask: seeMaskNoCloseProcess | seeMaskNoAsync,
		verb: verb, file: file, parameters: parameters, show: windows.SW_HIDE,
	}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, callErr := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))) //nolint:gosec // G103: the structure of the call
	runtime.KeepAlive(&info)
	if ok == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) { //nolint:misspell // the name of Windows
			return ErrCancelled
		}
		return fmt.Errorf("start %s elevated: %w", exe, callErr)
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(info.process)) }()
	for {
		event, err := windows.WaitForSingleObject(info.process, 200)
		if err != nil {
			return fmt.Errorf("wait for the installer: %w", err)
		}
		if event == windows.WAIT_OBJECT_0 {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		return fmt.Errorf("read the exit code of the installer: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("программа установки завершилась с кодом %d", code)
	}
	return nil
}
