package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	osexec "os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/kardianos/service"

	"avcs/internal/server/config"
)

// Names of the service (07 §3).
const (
	serviceName        = "AVCSServer"
	serviceDisplayName = "AVCS Server"
	serviceDescription = "Сервер контроля версий AVCS"
	// systemdName is the unit of Linux: avcs-server.service.
	systemdName = "avcs-server"
	// systemdUser is who runs the unit of Linux (07 §4.2).
	systemdUser = "avcs"
)

// serviceConfig describes the service. The path of the configuration is
// absolute: the service manager starts the program elsewhere.
func serviceConfig(configPath string) *service.Config {
	name, user := serviceName, ""
	if runtime.GOOS != "windows" {
		name, user = systemdName, systemdUser
	}
	args := []string{cmdRun}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	return &service.Config{Name: name, DisplayName: serviceDisplayName, Description: serviceDescription, Arguments: args,
		UserName: user}
}

// program is the body of the service: the service manager starts and stops it.
type program struct {
	run func(ctx context.Context) error

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan error
}

// Start begins the server in the background, as the service manager requires.
func (p *program) Start(service.Service) error {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	p.mu.Lock()
	p.cancel, p.done = cancel, done
	p.mu.Unlock()
	go func() { done <- p.run(ctx) }()
	return nil
}

// Stop ends the server and waits for the graceful stop.
func (p *program) Stop(service.Service) error {
	p.mu.Lock()
	cancel, done := p.cancel, p.done
	p.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	return <-done
}

// runService is the command run: the service manager or the console runs the server.
func (a *app) runService(cfg *config.Config, inv *invocation) error {
	log, closer, err := newLogger(cfg, a.stdout)
	if err != nil {
		return err
	}
	defer func() { _ = closer.Close() }() // the log is flushed on every write; nothing to report at exit

	exited := make(chan error, 1)
	p := &program{}
	p.run = func(ctx context.Context) error {
		err := serve(ctx, cfg, log, serveOptions{Clock: a.clock})
		if err != nil {
			log.Error("avcs-server failed", "error", err)
		}
		exited <- err
		return err
	}
	svc, err := service.New(p, serviceConfig(inv.ConfigPath))
	if err != nil {
		return fmt.Errorf("service: %w", err)
	}
	// Run blocks until the service manager (or Ctrl+C) stops the program.
	runErr := make(chan error, 1)
	go func() { runErr <- svc.Run() }()
	select {
	case err := <-exited:
		// The server stopped by itself: a start error or a crash.
		return err
	case err := <-runErr:
		select {
		case serr := <-exited:
			if serr != nil {
				return serr
			}
		default:
		}
		return err
	}
}

// control is the commands install, uninstall, start and stop.
func (a *app) control(inv *invocation) error {
	path := inv.ConfigPath
	svc, err := service.New(&program{}, serviceConfig(path))
	if err != nil {
		return fmt.Errorf("service: %w", err)
	}
	action := map[string]string{cmdInstall: "install", cmdUninstall: "uninstall", cmdStart: "start", cmdStop: "stop"}[inv.Command]
	ctl := a.serviceControl
	if ctl == nil {
		ctl = service.Control
	}
	if err := ctl(svc, action); err != nil {
		return fmt.Errorf("служба: %w", describeServiceError(err))
	}
	switch inv.Command {
	case cmdInstall:
		if runtime.GOOS == "windows" {
			if err := a.addFirewallRule(inv); err != nil {
				return err
			}
		}
		return a.say("Служба %s установлена. Запустите её командой: avcs-server start\n", svc.String())
	case cmdUninstall:
		return a.say("Служба %s удалена.\n", svc.String())
	case cmdStart:
		return a.say("Служба %s запущена.\n", svc.String())
	default:
		return a.say("Служба %s остановлена.\n", svc.String())
	}
}

func (a *app) say(format string, args ...any) error {
	_, err := fmt.Fprintf(a.stdout, format, args...)
	return err
}

func describeServiceError(err error) error {
	if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "access is denied") {
		return fmt.Errorf("%w (запустите команду от имени администратора)", err)
	}
	return err
}

// firewallArgs is the rule of the Windows firewall for the port of the server (07 §3).
func firewallArgs(port int) []string {
	return []string{"advfirewall", "firewall", "add", "rule", "name=AVCS Server", "dir=in", "action=allow", "protocol=TCP",
		"localport=" + strconv.Itoa(port)}
}

// addFirewallRule opens the port of server.listen for incoming connections.
func (a *app) addFirewallRule(inv *invocation) error {
	cfg, err := a.loadConfig(inv)
	if err != nil {
		return err
	}
	port, err := listenPort(cfg.Server.Listen)
	if err != nil {
		return err
	}
	run := a.runCommand
	if run == nil {
		run = execCommand
	}
	if out, err := run("netsh", firewallArgs(port)...); err != nil {
		return fmt.Errorf("правило брандмауэра не добавлено (%w): %s", err, strings.TrimSpace(out))
	}
	return a.say("Правило брандмауэра «AVCS Server» разрешает входящие TCP-подключения на порт %d.\n", port)
}

func execCommand(name string, args ...string) (string, error) {
	out, err := osexec.CommandContext(context.Background(), name, args...).CombinedOutput() //nolint:gosec // G204: fixed program and arguments built from the configured port
	return string(out), err
}

// listenPort is the port of a listen address such as "0.0.0.0:7443".
func listenPort(listen string) (int, error) {
	_, p, err := net.SplitHostPort(listen)
	if err != nil {
		return 0, fmt.Errorf("server.listen %q: %w", listen, err)
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("server.listen %q: неверный порт", listen)
	}
	return n, nil
}
