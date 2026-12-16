package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"avcs/internal/server/admin"
	"avcs/internal/server/chunks"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/internal/server/setup"
	"avcs/pkg/api"
	"avcs/pkg/brand"
)

// maintain opens the database of the configuration and runs fn with the admin
// service. The commands work while the server runs (WAL; one job at a time is
// kept by the jobs table).
func (a *app) maintain(cfg *config.Config, fn func(ctx context.Context, svc *admin.Service) error) (err error) {
	ctx := context.Background()
	env := a.env()
	path := setup.DBPath(cfg)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w (%s)", setup.ErrNotInitialized, path)
	}
	d, err := db.Open(ctx, path, db.Options{Clock: env.Clock, Logger: env.Logger})
	if err != nil {
		return err
	}
	defer func() {
		if cerr := d.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close the database: %w", cerr)
		}
	}()
	store, err := chunks.New(chunks.Options{
		DB: d, Clock: env.Clock, ObjectsDir: filepath.Join(cfg.Storage.DataDir, "objects"),
		TmpDir: filepath.Join(cfg.Storage.DataDir, "tmp"), Logger: env.Logger,
	})
	if err != nil {
		return err
	}
	svc := admin.New(admin.Options{DB: d, Clock: env.Clock, Logger: env.Logger, Config: cfg, Chunks: store, Version: brand.Version})
	return fn(ctx, svc)
}

// gc is the command gc (07 §3).
func (a *app) gc(cfg *config.Config) error {
	return a.maintain(cfg, func(ctx context.Context, svc *admin.Service) error {
		j, err := svc.Run(ctx, api.JobGC, 0)
		if err != nil {
			return err
		}
		return a.report("Сборка мусора", j)
	})
}

// fsck is the command fsck (07 §3).
func (a *app) fsck(inv *invocation, cfg *config.Config) error {
	return a.maintain(cfg, func(ctx context.Context, svc *admin.Service) error {
		j, err := svc.RunFsck(ctx, admin.FsckOptions{Deep: inv.Deep, Fix: inv.Fix}, 0)
		if err != nil {
			return err
		}
		return a.report("Проверка целостности", j)
	})
}

// backup is the command backup (07 §3, §5): --dest replaces backup.dest.
func (a *app) backup(inv *invocation, cfg *config.Config) error {
	c := *cfg
	if inv.Dest != "" {
		c.Backup.Dest = inv.Dest
	}
	if c.Backup.Dest == "" {
		return errors.New("не задан каталог резервных копий: укажите --dest или backup.dest")
	}
	return a.maintain(&c, func(ctx context.Context, svc *admin.Service) error {
		j, err := svc.Run(ctx, api.JobBackup, 0)
		if err != nil {
			return err
		}
		return a.report("Резервное копирование", j)
	})
}

// report prints the result of a job and fails when the job did.
func (a *app) report(title string, j *api.Job) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (задача %d): %s\n", title, j.ID, statusText(j.Status))
	keys := make([]string, 0, len(j.Result))
	for k := range j.Result {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "  %s: %v\n", k, j.Result[k])
	}
	if _, err := fmt.Fprint(a.stdout, b.String()); err != nil {
		return err
	}
	if j.Status == api.JobFailed {
		if msg, ok := j.Result["error"].(string); ok {
			return errors.New(msg)
		}
		return errors.New("найдены проблемы, см. отчёт выше")
	}
	return nil
}

func statusText(s api.JobStatus) string {
	switch s {
	case api.JobSucceeded:
		return "выполнена"
	case api.JobFailed:
		return "завершилась с ошибкой"
	default:
		return string(s)
	}
}
