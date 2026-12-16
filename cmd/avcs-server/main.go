// Command avcs-server is the AVCS server.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/kardianos/service"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/pkg/brand"
)

func main() {
	a := &app{stdout: os.Stdout, stderr: os.Stderr, defaultConfigPath: config.DefaultPath, hostname: os.Hostname}
	os.Exit(a.run(os.Args[1:]))
}

// Exit codes (07 §3).
const (
	exitOK    = 0
	exitError = 1
)

// app is the command line of the server with its streams, so that tests can drive it.
type app struct {
	stdout, stderr io.Writer
	// defaultConfigPath returns the file used when --config is not given.
	defaultConfigPath func() (string, error)
	// clock is the source of time; nil means the system clock.
	clock clock.Clock
	// hostname returns the name of the computer for the certificate (os.Hostname in production).
	hostname func() (string, error)
	// runCommand starts an external program (netsh); nil runs the real one.
	runCommand func(name string, args ...string) (string, error)
	// serviceControl installs, removes, starts or stops the service; nil is service.Control.
	serviceControl func(s service.Service, action string) error
}

func (a *app) now() time.Time {
	if a.clock == nil {
		return clock.Real{}.Now()
	}
	return a.clock.Now()
}

// run executes the command line and returns the process exit code.
func (a *app) run(args []string) int {
	inv, err := parseArgs(args)
	if err != nil {
		var ue *usageError
		if errors.As(err, &ue) {
			a.errorf("%v\n\n%s", ue, usageText())
		} else {
			a.errorf("%v", err)
		}
		return exitError
	}

	switch inv.Command {
	case cmdHelp:
		return a.printf(a.stdout, "%s", usageText())
	case cmdVersion:
		return a.printf(a.stdout, "%s\n", brand.VersionString(brand.ServerName))
	}

	var cfg config.Config
	if commandSpec(inv.Command).usesConfig {
		cfg, err = a.loadConfig(inv)
		if err != nil {
			a.errorf("%v", err)
			return exitError
		}
	}
	if err := a.execute(inv, &cfg); err != nil {
		a.errorf("%v", err)
		return exitError
	}
	return exitOK
}

func commandSpec(name string) *spec {
	for i := range commands {
		if commands[i].name == name {
			return &commands[i]
		}
	}
	return &spec{}
}

// loadConfig reads the file of --config or the default one.
func (a *app) loadConfig(inv *invocation) (config.Config, error) {
	path := inv.ConfigPath
	if path == "" {
		var err error
		if path, err = a.defaultConfigPath(); err != nil {
			return config.Config{}, err
		}
	}
	return config.Load(path)
}

// errNotImplemented is returned by the commands of the later tasks of the plan.
type errNotImplemented struct{ command string }

func (e errNotImplemented) Error() string {
	return fmt.Sprintf("команда %q ещё не реализована", e.command)
}

// execute runs a command. The configuration is already loaded and valid.
func (a *app) execute(inv *invocation, cfg *config.Config) error {
	switch inv.Command {
	case cmdCertInfo:
		return a.certInfo(cfg)
	case cmdInit:
		return a.initServer(inv, cfg)
	case cmdResetPassword:
		return a.resetPassword(inv, cfg)
	case cmdGC:
		return a.gc(cfg)
	case cmdFsck:
		return a.fsck(inv, cfg)
	case cmdBackup:
		return a.backup(inv, cfg)
	case cmdRun:
		return a.runService(cfg, inv)
	case cmdInstall, cmdUninstall, cmdStart, cmdStop:
		return a.control(inv)
	}
	return errNotImplemented{command: inv.Command}
}

// errorf prints an error to stderr. There is nothing to do if stderr is closed.
func (a *app) errorf(format string, args ...any) {
	_, _ = fmt.Fprintf(a.stderr, "ошибка: "+format+"\n", args...)
}

func (a *app) printf(w io.Writer, format string, args ...any) int {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return exitError
	}
	return exitOK
}
