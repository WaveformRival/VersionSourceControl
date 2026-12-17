package admin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"avcs/internal/server/db"
	"avcs/pkg/api"
)

// Status builds the answer of GET /admin/status (03 §12).
func (s *Service) Status(ctx context.Context) (*api.AdminStatus, error) {
	st := &api.AdminStatus{
		Version:   s.version,
		UptimeSec: int64(s.clk.Now().Sub(s.started).Seconds()),
		DataDir:   s.cfg.Storage.DataDir,

		BackupEnabled: s.cfg.Backup.Dest != "",
	}
	// The database with its log: the files that grow with it.
	for _, suffix := range []string{"", "-wal"} {
		if fi, err := os.Stat(filepath.Join(s.cfg.Storage.DataDir, db.FileName+suffix)); err == nil {
			st.DBSizeBytes += fi.Size()
		}
	}
	free, total, err := diskSpace(s.cfg.Storage.DataDir)
	if err != nil {
		s.log.Warn("status: disk space is unknown", "error", err)
	}
	st.DiskFreeBytes, st.DiskTotalBytes = free, total

	q := s.db.Read(ctx)
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&st.Users); err != nil {
		return nil, fmt.Errorf("count users: %w", err)
	}
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(stored_size), 0) FROM chunks`).Scan(&st.ObjectsBytes); err != nil {
		return nil, fmt.Errorf("sum chunks: %w", err)
	}
	rows, err := q.QueryContext(ctx,
		`SELECT r.name,
		        (SELECT COUNT(*) FROM commits c WHERE c.repo_id = r.id AND c.id > 0),
		        (SELECT COALESCE(SUM(stored_size), 0) FROM chunks k WHERE k.repo_id = r.id),
		        (SELECT COUNT(*) FROM locks l WHERE l.repo_id = r.id)
		   FROM repos r ORDER BY r.name_key`)
	if err != nil {
		return nil, fmt.Errorf("repository status: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor: Err reports failures
	st.Repos = api.List[api.AdminRepoStatus]{}
	for rows.Next() {
		var r api.AdminRepoStatus
		if err := rows.Scan(&r.Name, &r.CommitCount, &r.StorageBytes, &r.Locks); err != nil {
			return nil, fmt.Errorf("scan repository status: %w", err)
		}
		st.Repos = append(st.Repos, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository status: %w", err)
	}
	if st.JobsRunning, err = s.Running(ctx); err != nil {
		return nil, err
	}
	return st, nil
}
