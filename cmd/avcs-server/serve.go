package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"

	"avcs/internal/clock"
	"avcs/internal/server/admin"
	"avcs/internal/server/auth"
	"avcs/internal/server/authz"
	"avcs/internal/server/blobs"
	"avcs/internal/server/branches"
	"avcs/internal/server/chunks"
	"avcs/internal/server/commits"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/internal/server/httpapi"
	"avcs/internal/server/locks"
	"avcs/internal/server/repos"
	"avcs/internal/server/setup"
	"avcs/internal/server/tlsutil"
	"avcs/internal/server/trees"
	"avcs/internal/server/users"
	"avcs/internal/server/workspaces"
	"avcs/pkg/brand"
)

// Rotation of the server log (07 §8).
const (
	logFileName   = "avcs-server.log"
	logMaxSizeMB  = 100
	logMaxBackups = 10
	// checkpointEvery moves the WAL into the database file (02 §1).
	checkpointEvery = time.Hour
)

// serveOptions are the hooks of serve for the tests.
type serveOptions struct {
	// Logger replaces the logger of the configuration.
	Logger *slog.Logger
	// Clock is the source of time; nil is the system clock.
	Clock clock.Clock
	// OnListen is called with the address once the port is open.
	OnListen func(addr net.Addr)
}

// ignoreErrors makes a writer that never fails: the console of a service does not exist.
type ignoreErrors struct{ w io.Writer }

func (i ignoreErrors) Write(p []byte) (int, error) {
	_, _ = i.w.Write(p) // a missing console must not stop the log file
	return len(p), nil
}

// newLogger writes the log of the server to <data_dir>/logs and to console.
func newLogger(cfg *config.Config, console io.Writer) (*slog.Logger, io.Closer, error) {
	dir := filepath.Join(cfg.Storage.DataDir, "logs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, nil, fmt.Errorf("create %s: %w", dir, err)
	}
	file := &lumberjack.Logger{Filename: filepath.Join(dir, logFileName), MaxSize: logMaxSizeMB, MaxBackups: logMaxBackups}
	level := slog.LevelInfo
	switch cfg.Log.Level {
	case config.LogDebug:
		level = slog.LevelDebug
	case config.LogWarn:
		level = slog.LevelWarn
	case config.LogError:
		level = slog.LevelError
	}
	w := io.MultiWriter(file, ignoreErrors{console})
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})), file, nil
}

// serve is the command run: it assembles the server and works until ctx ends.
func serve(ctx context.Context, cfg *config.Config, log *slog.Logger, o serveOptions) (err error) {
	if o.Logger != nil {
		log = o.Logger
	}
	var clk clock.Clock = clock.Real{}
	if o.Clock != nil {
		clk = o.Clock
	}
	path := setup.DBPath(cfg)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w (%s)", setup.ErrNotInitialized, path)
	}

	var tlsCfg *tls.Config
	if cfg.TLS.Mode != config.TLSNone {
		loaded, err := tlsutil.Load(cfg)
		if err != nil {
			return fmt.Errorf("TLS: %w", err)
		}
		tlsCfg = tlsutil.ServerConfig(loaded)
		log.Info("tls certificate", "sha256", loaded.Info.Fingerprint, "not_after", loaded.Info.NotAfter)
	}

	d, err := db.Open(ctx, path, db.Options{Clock: clk, Logger: log})
	if err != nil {
		return err
	}
	defer func() {
		if cerr := d.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close the database: %w", cerr)
		}
	}()
	var serverID string
	if err := d.Read(ctx).QueryRowContext(ctx, `SELECT value FROM server_meta WHERE key = 'server_id'`).Scan(&serverID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read the id of the server: %w", err)
	}

	// bg ends the background parts when the server stops serving.
	bg, stop := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	defer func() { stop(); wg.Wait() }()
	goRun := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}

	hasher := auth.NewHasher(runtime.NumCPU())
	authSvc, err := auth.New(auth.Options{DB: d, Clock: clk, Config: cfg, Logger: log, Hasher: hasher})
	if err != nil {
		return err
	}
	objects := filepath.Join(cfg.Storage.DataDir, "objects")
	repoSvc, err := repos.New(repos.Options{DB: d, Clock: clk, ObjectsDir: objects, Logger: log})
	if err != nil {
		return err
	}
	defer repoSvc.Wait()
	store, err := chunks.New(chunks.Options{DB: d, Clock: clk, ObjectsDir: objects, TmpDir: filepath.Join(cfg.Storage.DataDir, "tmp"), Logger: log})
	if err != nil {
		return err
	}
	hub, err := events.NewHub(bg, d, clk, log, cfg.EventRetention())
	if err != nil {
		return err
	}
	adm := admin.New(admin.Options{DB: d, Clock: clk, Logger: log, Config: cfg, Chunks: store, Version: brand.Version, BaseContext: bg})
	// Jobs that the previous process left running will never finish.
	if err := adm.Recover(ctx); err != nil {
		return err
	}
	defer adm.Wait()
	sched, err := admin.NewScheduler(adm, cfg)
	if err != nil {
		return err
	}

	srv, err := httpapi.New(httpapi.Deps{
		Logger: log, Clock: clk, Config: cfg, ServerID: serverID, Version: brand.Version, Auth: httpapi.NewAuthenticator(authSvc),
	})
	if err != nil {
		return err
	}
	az := authz.New(d)
	treeStore := trees.New(d, 0)
	wsSvc := workspaces.New(d, clk)
	for _, reg := range []func() error{
		func() error { return srv.RegisterAuthRoutes(authSvc, users.New(d, clk, hasher)) },
		func() error { return srv.RegisterRepoRoutes(repoSvc, az) },
		func() error { return srv.RegisterAdminRoutes(d) },
		func() error { return srv.RegisterChunkRoutes(store, az) },
		func() error { return srv.RegisterBlobRoutes(blobs.New(d, clk, store), az) },
		func() error { return srv.RegisterCommitRoutes(commits.New(d, clk, treeStore), az) },
		func() error { return srv.RegisterLockRoutes(locks.New(d, clk, treeStore), az) },
		func() error { return srv.RegisterBranchRoutes(branches.New(d, clk), az) },
		func() error { return srv.RegisterWorkspaceRoutes(wsSvc, az) },
		func() error { return srv.RegisterEventRoutes(hub, wsSvc) },
		func() error { return srv.RegisterJobRoutes(adm, cfg) },
	} {
		if err := reg(); err != nil {
			return err
		}
	}

	ln, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Server.Listen, err)
	}
	goRun(func() { hub.Run(bg) })
	goRun(func() { sched.Run(bg) })
	goRun(func() { d.RunCheckpoints(bg, checkpointEvery) })
	log.Info("avcs-server started", "version", brand.Version, "listen", ln.Addr().String(), "data_dir", cfg.Storage.DataDir, "tls", cfg.TLS.Mode)
	if o.OnListen != nil {
		o.OnListen(ln.Addr())
	}
	err = srv.Serve(ctx, ln, tlsCfg)
	log.Info("avcs-server stopped")
	return err
}
