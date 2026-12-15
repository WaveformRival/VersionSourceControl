package agentclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"avcs/pkg/rpcproto"
)

// dialTimeout bounds Dial when the context has no deadline, for example
// while the pipe is busy with other clients.
const dialTimeout = 10 * time.Second

func dialPipe(ctx context.Context, name string) (net.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, dialTimeout)
		defer cancel()
	}
	return winio.DialPipeContext(ctx, name)
}

// DefaultPipeName returns the name of the pipe of the current user: the
// prefix of 04 §11.1 and the SID from the token of the process.
func DefaultPipeName() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get the user of the process: %w", err)
	}
	return rpcproto.PipeName(user.User.Sid.String()), nil
}

// installDir reads HKCU\Software\AVCS\InstallDir.
func installDir() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\AVCS`, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", ErrNotInstalled
		}
		return "", fmt.Errorf("open HKCU\\Software\\AVCS: %w", err)
	}
	defer func() { _ = k.Close() }() // a read-only key: a close error changes nothing
	dir, _, err := k.GetStringValue("InstallDir")
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", ErrNotInstalled
		}
		return "", fmt.Errorf("read InstallDir: %w", err)
	}
	if dir == "" {
		return "", ErrNotInstalled
	}
	return dir, nil
}

// startDetached starts the agent without a window and without a console,
// in its own process group, so that it outlives the caller.
func startDetached(exe string) error {
	if _, err := os.Stat(exe); err != nil {
		return err
	}
	cmd := exec.Command(exe) //nolint:gosec // G204: the path comes from HKCU\Software\AVCS, written by the installer
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func systemEnv() env {
	return env{
		getenv:   os.Getenv,
		readFile: os.ReadFile,
		dial:     dialPipe,
		localAppData: func() string {
			return os.Getenv("LOCALAPPDATA")
		},
		installDir:  installDir,
		start:       startDetached,
		defaultPipe: DefaultPipeName,
	}
}
