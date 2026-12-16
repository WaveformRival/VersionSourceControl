package store

import (
	"context"
	"fmt"
	"time"
)

// Workspace is a row of the workspaces table (04 §2.1).
type Workspace struct {
	ID        string
	RootPath  string
	ServerURL string
	Repo      string
	Name      string
	CreatedAt time.Time
}

// AddWorkspace records a working copy; its server has to be in the servers table.
func (s *Store) AddWorkspace(ctx context.Context, w Workspace) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO workspaces(id, root_path, server_url, repo, name, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
		w.ID, w.RootPath, w.ServerURL, w.Repo, w.Name, s.clk.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("add the workspace %s: %w", w.RootPath, err)
	}
	return nil
}

// Workspaces returns the working copies, the oldest first.
func (s *Store) Workspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, root_path, server_url, repo, name, created_at FROM workspaces ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list the workspaces: %w", err)
	}
	defer func() { _ = rows.Close() }() // a read-only cursor: Err is checked below
	var out []Workspace
	for rows.Next() {
		var w Workspace
		var created string
		if err := rows.Scan(&w.ID, &w.RootPath, &w.ServerURL, &w.Repo, &w.Name, &created); err != nil {
			return nil, fmt.Errorf("list the workspaces: %w", err)
		}
		if w.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, fmt.Errorf("decode created_at of %s: %w", w.RootPath, err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the workspaces: %w", err)
	}
	return out, nil
}

// RemoveWorkspace forgets a working copy; a missing one is not an error.
func (s *Store) RemoveWorkspace(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM workspaces WHERE id = ?`, id); err != nil {
		return fmt.Errorf("remove the workspace %s: %w", id, err)
	}
	return nil
}
