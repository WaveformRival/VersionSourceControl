//go:build windows

// Command avcs-agent is the background AVCS agent (Windows only).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"avcs/internal/agent/app"
	"avcs/internal/agent/autostart"
	"avcs/internal/agent/config"
	"avcs/pkg/agentclient"
	"avcs/pkg/brand"
	"avcs/pkg/rpcproto"
)

// shutdownWait is how long --shutdown waits for the process to end (04 §1).
const shutdownWait = 15 * time.Second

// dialTimeout bounds the connection of --shutdown to the pipe.
const dialTimeout = 5 * time.Second

// gcPercent makes the collector run more often than by default: the model of a
// large working copy lives in memory, and twice its size is too much (08 §6.3).
const gcPercent = 50

func main() {
	if os.Getenv("GOGC") == "" { // a developer may choose another value
		debug.SetGCPercent(gcPercent)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// deps are the parts of the process that tests replace.
type deps struct {
	env config.Env
	// runAgent works until ctx ends.
	runAgent func(ctx context.Context, cfg *config.Config) error
	// waitExit waits until the process pid ends or the time is out; it tells whether it ended.
	waitExit func(pid int, timeout time.Duration) (bool, error)
}

func realDeps() deps {
	return deps{
		runAgent: func(ctx context.Context, cfg *config.Config) error {
			o := app.Options{Config: cfg, Version: brand.Version}
			if !cfg.NoAutostart { // tests do not touch the registry of the user
				o.Autostart = autostart.Default()
			}
			return app.Run(ctx, o)
		},
		waitExit: waitProcessExit,
	}
}

// run executes the command line and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	return runWith(realDeps(), args, stdout, stderr)
}

func runWith(d deps, args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 0:
		return runAgent(d, stderr)
	case len(args) == 1 && (args[0] == "version" || args[0] == "--version"):
		if _, err := fmt.Fprintln(stdout, brand.VersionString(brand.AgentName)); err != nil {
			return 1
		}
		return 0
	case len(args) == 1 && args[0] == "--shutdown":
		return shutdown(d, stdout, stderr)
	}
	// The usage text is best effort: there is nothing to do if stderr is closed.
	_, _ = fmt.Fprintf(stderr, "usage: %s [--version | --shutdown]\n", brand.AgentName)
	return 2
}

// runAgent is the start without flags. A second instance ends with code 0 (04 §1).
func runAgent(d deps, stderr io.Writer) int {
	cfg, err := config.Load(d.env)
	if err != nil {
		return fail(stderr, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch err := d.runAgent(ctx, cfg); {
	case err == nil, errors.Is(err, app.ErrAlreadyRunning):
		return 0
	default:
		return fail(stderr, err)
	}
}

// shutdown is --shutdown: it asks the running agent to stop and waits until
// the process is gone, for the installer (04 §1, 07 §6).
func shutdown(d deps, stdout, stderr io.Writer) int {
	cfg, err := config.Load(d.env)
	if err != nil {
		return fail(stderr, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	c, err := agentclient.Dial(ctx, cfg.PipeName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return say(stdout, "Агент не запущен.\n")
		}
		return fail(stderr, fmt.Errorf("connect to the agent: %w", err))
	}
	defer func() { _ = c.Close() }() // the agent closes its side when it stops

	var hello rpcproto.HelloResult
	if err := c.Call(ctx, rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: rpcproto.ClientDev, ClientVersion: brand.Version}, &hello, nil); err != nil {
		return fail(stderr, fmt.Errorf("agent.hello: %w", err))
	}
	if err := c.Call(ctx, rpcproto.MethodAgentShutdown, nil, nil, nil); err != nil {
		return fail(stderr, fmt.Errorf("agent.shutdown: %w", err))
	}
	ended, err := d.waitExit(hello.PID, shutdownWait)
	if err != nil {
		return fail(stderr, err)
	}
	if !ended {
		return fail(stderr, fmt.Errorf("the agent did not stop in %s", shutdownWait))
	}
	return say(stdout, "Агент остановлен.\n")
}

func say(w io.Writer, text string) int {
	// Best effort, as in fail: the installer starts the agent without an output,
	// and the work is done whether or not it can be told.
	_, _ = fmt.Fprint(w, text)
	return 0
}

func fail(w io.Writer, err error) int {
	// Best effort: the agent has no console (windowsgui), so stderr may not exist.
	_, _ = fmt.Fprintf(w, "ошибка: %v\n", err)
	return 1
}
