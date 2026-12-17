// Package app assembles the agent process: the single instance, the log,
// agent.db, the pipe server and the endpoint file, and stops them in order
// (docs/plan/04-agent.md §1).
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"gopkg.in/natefinch/lumberjack.v2"

	"avcs/internal/agent/config"
	"avcs/internal/agent/creds"
	"avcs/internal/agent/ops"
	"avcs/internal/agent/rpc"
	"avcs/internal/agent/servers"
	"avcs/internal/agent/store"
	"avcs/internal/agent/workspace"
	"avcs/internal/clock"
	"avcs/pkg/rpcproto"
)

// Limits of the process.
const (
	// StopTimeout is how long the operations get to end when the agent stops (04 §1).
	StopTimeout = 10 * time.Second
	// RevisionsMaxAge is the age after which an exported revision is removed at the start.
	RevisionsMaxAge = 7 * 24 * time.Hour

	logMaxSizeMB  = 20
	logMaxBackups = 5
)

// ErrAlreadyRunning means that another agent of this user holds the mutex.
// The process then ends with code 0 (04 §1).
var ErrAlreadyRunning = errors.New("another instance of the agent is running")

// Platform is what depends on Windows; tests of the logic replace it.
type Platform struct {
	// Acquire takes the single-instance mutex. It returns ErrAlreadyRunning
	// when it is taken, and the function that releases it otherwise.
	Acquire func(name string) (release func(), err error)
	// Listen opens the pipe, closed to the user with the given SID.
	Listen func(pipeName, sid string) (net.Listener, error)
}

// Options are the dependencies of Run.
type Options struct {
	Config   *config.Config
	Clock    clock.Clock
	Version  string
	Platform Platform
	// Creds keeps the tokens; by default Credential Manager (memory with AVCS_CREDS=memory).
	Creds creds.Store
	// Servers shortens the pauses of the server connections in tests.
	Servers servers.Tuning
	// Extra registers more methods on the server; the later tasks of the plan do it.
	Extra func(s *rpc.Server)
	// Autostart turns the start with Windows on and off; nil leaves it alone
	// (tests, AVCS_NO_AUTOSTART).
	Autostart interface{ Apply(enabled bool) error }
	// Ready is called with the endpoint once the pipe is open and the file is written.
	Ready func(rpcproto.Endpoint)
}

// Run starts the agent and works until ctx ends or a client calls agent.shutdown.
func Run(ctx context.Context, o Options) (err error) {
	cfg := o.Config
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	if o.Platform.Acquire == nil || o.Platform.Listen == nil {
		o.Platform = DefaultPlatform()
	}

	release, err := o.Platform.Acquire(cfg.InstanceName)
	if err != nil {
		return err
	}
	defer release()

	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	logFile := &lumberjack.Logger{Filename: cfg.LogPath(), MaxSize: logMaxSizeMB, MaxBackups: logMaxBackups}
	defer func() {
		if cerr := logFile.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close the log: %w", cerr)
		}
	}()
	log := slog.New(slog.NewJSONHandler(logFile, &slog.HandlerOptions{Level: slog.LevelInfo})).With("component", "agent")
	log.Info("agent starting", "version", o.Version, "home", cfg.Home, "pipe", cfg.PipeName)

	st, err := store.Open(ctx, cfg.DBPath(), o.Clock)
	if err != nil {
		log.Error("open agent.db", "error", err)
		return err
	}
	defer func() {
		if cerr := st.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close agent.db: %w", cerr)
		}
	}()

	if n, cerr := CleanRevisions(cfg.RevisionsPath(), o.Clock.Now().Add(-RevisionsMaxAge)); cerr != nil {
		log.Warn("clean the revisions", "error", cerr) // old files stay; not worth stopping the agent
	} else if n > 0 {
		log.Info("old revisions removed", "files", n)
	}

	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	hub := rpc.NewHub()
	reg := ops.New(o.Clock, hub)
	var manager *servers.Manager
	apply := func(s rpcproto.Settings) error {
		manager.SetBandwidth(s.BandwidthLimitMbps)
		if o.Autostart == nil {
			return nil
		}
		return o.Autostart.Apply(s.Autostart)
	}
	srv := rpc.New(rpc.Options{
		Logger: log, Version: o.Version, PID: os.Getpid(), Ops: reg, Hub: hub, Settings: st,
		ApplySettings: apply, Shutdown: stop,
	})
	if o.Creds == nil {
		o.Creds = creds.New(cfg.MemoryCreds)
	}
	host, err := os.Hostname()
	if err != nil {
		log.Warn("read the host name", "error", err) // the device name of the login is less helpful
		host = "windows"
	}
	manager = servers.New(servers.Options{
		Store: st, Creds: o.Creds, Events: hub, Logger: log, Version: o.Version,
		DeviceName: host + " / avcs-agent", Tuning: o.Servers,
	})
	manager.Register(srv)
	settings, err := st.Settings(ctx)
	if err != nil {
		log.Error("read the settings", "error", err)
		return err
	}
	if settings, err = takeChoice(ctx, st, o.Autostart, settings); err != nil {
		log.Warn("take the choice of the installer", "error", err) // the setting stays as it was
	}
	if aerr := apply(settings); aerr != nil {
		log.Warn("apply the settings", "error", aerr) // the agent works without the autostart
	}
	registerDiagnostics(srv, cfg, st)
	workspaces := workspace.NewRegistry(workspace.RegistryOptions{
		Store: st, Servers: manager, Events: hub, Revisions: cfg.RevisionsPath(), Options: workspace.Options{Clock: o.Clock, Logger: log},
	})
	if err := workspaces.Open(runCtx); err != nil {
		log.Error("open the working copies", "error", err)
		return err
	}
	defer func() { // writes what is pending, before agent.db closes
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
		defer cancel()
		workspaces.Close(cctx)
	}()
	workspaces.RegisterMethods(srv)
	manager.Listen(workspaces)
	if err := manager.Start(runCtx); err != nil {
		log.Error("connect to the servers", "error", err)
		return err
	}
	defer manager.Stop() // the events end before the working copies close
	workspaces.Start(runCtx)
	if o.Extra != nil {
		o.Extra(srv)
	}

	ln, err := o.Platform.Listen(cfg.PipeName, cfg.SID)
	if err != nil {
		log.Error("open the pipe", "error", err)
		return fmt.Errorf("open the pipe %s: %w", cfg.PipeName, err)
	}
	ep := rpcproto.Endpoint{Pipe: cfg.PipeName, PID: os.Getpid(), Version: o.Version, Protocol: rpc.Protocol, StartedAt: o.Clock.Now().UTC()}
	if err := WriteEndpoint(cfg.EndpointPath(), ep); err != nil {
		_ = ln.Close() // the failure of the start is the error to report
		return err
	}
	defer func() {
		// The file says "an agent runs here": it must go with the agent.
		if rerr := os.Remove(cfg.EndpointPath()); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			log.Warn("remove the endpoint file", "error", rerr)
		}
	}()

	served := make(chan error, 1)
	go func() { served <- srv.Serve(runCtx, ln) }()
	log.Info("agent started")
	if o.Ready != nil {
		o.Ready(ep)
	}

	var serveErr error
	select {
	case <-runCtx.Done():
	case serveErr = <-served:
		stop()
	}

	// Stop (04 §1): cancel the operations, wait up to StopTimeout, then close everything.
	log.Info("agent stopping")
	reg.CancelAll()
	waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
	defer cancel()
	if !reg.Wait(waitCtx) {
		log.Warn("operations did not end in time")
	}
	if serveErr == nil {
		select {
		case serveErr = <-served:
		case <-waitCtx.Done():
			log.Warn("the pipe server did not stop in time")
		}
	}
	log.Info("agent stopped")
	return serveErr
}

// WriteEndpoint writes agent-endpoint.json atomically (04 §2).
func WriteEndpoint(path string, ep rpcproto.Endpoint) error {
	raw, err := json.Marshal(ep)
	if err != nil {
		return fmt.Errorf("encode the endpoint: %w", err)
	}
	tmp := path + "." + uuid.NewString() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp) // the error of the rename is the one to report
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

// ReadEndpoint reads agent-endpoint.json.
func ReadEndpoint(path string) (rpcproto.Endpoint, error) {
	var ep rpcproto.Endpoint
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the file of the agent home
	if err != nil {
		return ep, err
	}
	if err := json.Unmarshal(raw, &ep); err != nil {
		return ep, fmt.Errorf("decode %s: %w", path, err)
	}
	return ep, nil
}

// CleanRevisions removes the files of dir that were last changed before
// cutoff, and the directories that became empty (04 §1, step 3). It tells how
// many files it removed.
func CleanRevisions(dir string, cutoff time.Time) (int, error) {
	var old []string
	var dirs []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir {
				dirs = append(dirs, path)
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.ModTime().Before(cutoff) {
			old = append(old, path)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("walk %s: %w", dir, err)
	}
	removed := 0
	for _, p := range old { // removed after the walk, not inside it
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, fmt.Errorf("remove %s: %w", p, err)
		}
		removed++
	}
	for i := len(dirs) - 1; i >= 0; i-- { // the deepest first
		if err := os.Remove(dirs[i]); err != nil {
			continue // not empty (or in use): it stays
		}
	}
	return removed, nil
}

// installerChoice is the autostart that can also tell what the installer asked
// for (07 §6).
type installerChoice interface {
	Choice() (*bool, error)
	ClearChoice() error
}

// takeChoice moves the choice of the installer into the settings, once. On a
// failure the settings it was given are returned.
func takeChoice(ctx context.Context, st *store.Store, autostart any, have rpcproto.Settings) (rpcproto.Settings, error) {
	from, ok := autostart.(installerChoice)
	if !ok {
		return have, nil
	}
	choice, err := from.Choice()
	if err != nil || choice == nil {
		return have, err
	}
	stored, err := st.Patch(ctx, rpcproto.SettingsPatch{Autostart: choice})
	if err != nil {
		return have, err
	}
	return stored, from.ClearChoice()
}
