// Package workspaces keeps the registry of working copies on the server
// (docs/plan/03-server-api.md §8, 02 §5.6).
package workspaces

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"avcs/internal/clock"
	"avcs/internal/server/authz"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

const (
	maxName     = 100
	maxHostName = 255
	maxRootPath = 1024
)

// Service works with the registry.
type Service struct {
	db  *db.DB
	clk clock.Clock
}

// New creates the Service.
func New(d *db.DB, clk clock.Clock) *Service { return &Service{db: d, clk: clk} }

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const selectWS = `SELECT w.id, w.name, w.host_name, w.root_path, w.branch, w.created_at, w.last_seen_at, u.id, u.login, u.display_name
	FROM workspaces w JOIN users u ON u.id = w.user_id WHERE w.repo_id = ? AND w.deleted_at IS NULL`

type rowScanner interface{ Scan(dest ...any) error }

func scan(row rowScanner) (api.Workspace, error) {
	var (
		w                api.Workspace
		created, lastSee string
	)
	if err := row.Scan(&w.ID, &w.Name, &w.HostName, &w.RootPath, &w.Branch, &created, &lastSee,
		&w.Owner.ID, &w.Owner.Login, &w.Owner.DisplayName); err != nil {
		return w, err
	}
	var err error
	if w.CreatedAt, err = db.ParseTime(created); err != nil {
		return w, fmt.Errorf("parse created_at of %s: %w", w.ID, err)
	}
	if w.LastSeenAt, err = db.ParseTime(lastSee); err != nil {
		return w, fmt.Errorf("parse last_seen_at of %s: %w", w.ID, err)
	}
	return w, nil
}

func validText(field, v string, limit int) (string, error) {
	v = strings.TrimSpace(v)
	if n := utf8.RuneCountInString(v); n == 0 || n > limit || strings.ContainsRune(v, 0) {
		return "", apierr.NewValidationFailed(field, fmt.Sprintf("поле %s: от 1 до %d символов", field, limit))
	}
	return v, nil
}

// branchName returns the spelling of the live branch.
func branchName(ctx context.Context, q querier, repoID int64, name string) (string, error) {
	var out string
	err := q.QueryRowContext(ctx, `SELECT name FROM branches WHERE repo_id = ? AND name_key = ? AND deleted_at IS NULL`,
		repoID, authz.Key(name)).Scan(&out)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apierr.NewValidationFailed("branch", "такой ветки в репозитории нет")
	}
	if err != nil {
		return "", fmt.Errorf("find the branch %q: %w", name, err)
	}
	return out, nil
}

func get(ctx context.Context, q querier, repoID int64, id string) (api.Workspace, int64, error) {
	w, err := scan(q.QueryRowContext(ctx, selectWS+` AND w.id = ?`, repoID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return w, 0, apierr.NewNotFound("workspace")
	}
	if err != nil {
		return w, 0, fmt.Errorf("read the workspace %s: %w", id, err)
	}
	return w, w.Owner.ID, nil
}

// Register adds the workspace or, for the same owner and id, updates it.
// created reports a new registration (201); a repeat answers 200.
func (s *Service) Register(ctx context.Context, acc *authz.Access, userID int64, req api.RegisterWorkspaceRequest) (w *api.Workspace, created bool, err error) {
	if _, err := uuid.Parse(req.ID); err != nil {
		return nil, false, apierr.NewValidationFailed("id", "идентификатор рабочей копии должен быть UUID")
	}
	name, err := validText("name", req.Name, maxName)
	if err != nil {
		return nil, false, err
	}
	host, err := validText("host_name", req.HostName, maxHostName)
	if err != nil {
		return nil, false, err
	}
	root, err := validText("root_path", req.RootPath, maxRootPath)
	if err != nil {
		return nil, false, err
	}
	var out api.Workspace
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		branch, err := branchName(ctx, tx, acc.RepoID, req.Branch)
		if err != nil {
			return err
		}
		now := db.FormatTime(s.clk.Now())
		var repoID, owner int64
		err = tx.QueryRowContext(ctx, `SELECT repo_id, user_id FROM workspaces WHERE id = ?`, req.ID).Scan(&repoID, &owner)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			created = true
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO workspaces (id, repo_id, user_id, name, host_name, root_path, branch, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				req.ID, acc.RepoID, userID, name, host, root, branch, now, now); err != nil {
				return fmt.Errorf("insert the workspace: %w", err)
			}
		case err != nil:
			return fmt.Errorf("find the workspace %s: %w", req.ID, err)
		case repoID != acc.RepoID || owner != userID:
			// The id belongs to somebody else: it is not revealed whose.
			return apierr.NewAlreadyExists("workspace")
		default:
			// A repeat (also of a deleted workspace) updates the fields and revives it.
			if _, err := tx.ExecContext(ctx,
				`UPDATE workspaces SET name = ?, host_name = ?, root_path = ?, branch = ?, last_seen_at = ?, deleted_at = NULL WHERE id = ?`,
				name, host, root, branch, now, req.ID); err != nil {
				return fmt.Errorf("update the workspace: %w", err)
			}
		}
		out, _, err = get(ctx, tx, acc.RepoID, req.ID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return &out, created, nil
}

// List returns the workspaces of the user, or of everybody with all.
func (s *Service) List(ctx context.Context, acc *authz.Access, userID int64, all bool) ([]api.Workspace, error) {
	if all && authz.Rank(acc.Role) < authz.Rank(api.RoleMaintainer) {
		return nil, apierr.NewForbidden(api.RoleMaintainer)
	}
	q, args := selectWS, []any{acc.RepoID}
	if !all {
		q += ` AND w.user_id = ?`
		args = append(args, userID)
	}
	rows, err := s.db.Read(ctx).QueryContext(ctx, q+` ORDER BY w.created_at, w.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor: Err reports failures
	out := []api.Workspace{}
	for rows.Next() {
		w, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("scan a workspace: %w", err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	return out, nil
}

// Update changes the name or the branch. Only the owner may; for others the
// workspace does not exist.
func (s *Service) Update(ctx context.Context, acc *authz.Access, userID int64, id string, req api.UpdateWorkspaceRequest) (*api.Workspace, error) {
	var out api.Workspace
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, owner, err := get(ctx, tx, acc.RepoID, id)
		if err != nil {
			return err
		}
		if owner != userID {
			return apierr.NewNotFound("workspace")
		}
		if req.Name != nil {
			if cur.Name, err = validText("name", *req.Name, maxName); err != nil {
				return err
			}
		}
		if req.Branch != nil {
			if cur.Branch, err = branchName(ctx, tx, acc.RepoID, *req.Branch); err != nil {
				return err
			}
		}
		now := s.clk.Now()
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET name = ?, branch = ?, last_seen_at = ? WHERE id = ?`,
			cur.Name, cur.Branch, db.FormatTime(now), id); err != nil {
			return fmt.Errorf("update the workspace %s: %w", id, err)
		}
		cur.LastSeenAt = now.UTC()
		out = cur
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete marks the workspace deleted. The owner and a server administrator may;
// its locks stay (03 §8).
func (s *Service) Delete(ctx context.Context, acc *authz.Access, userID int64, id string) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, owner, err := get(ctx, tx, acc.RepoID, id)
		if err != nil {
			return err
		}
		if owner != userID {
			if acc.Role != api.RoleAdmin {
				return apierr.NewNotFound("workspace")
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET deleted_at = ? WHERE id = ?`, db.FormatTime(s.clk.Now()), id); err != nil {
			return fmt.Errorf("delete the workspace %s: %w", id, err)
		}
		return nil
	})
}

// MaxTouch is the most workspaces that one events connection may name.
const MaxTouch = 100

// Touch sets last_seen_at of the live workspaces of the user among ids, in
// every repository (a connection is per server, 03 §14).
func (s *Service) Touch(ctx context.Context, userID int64, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > MaxTouch {
		ids = ids[:MaxTouch]
	}
	now := db.FormatTime(s.clk.Now())
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET last_seen_at = ? WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
				now, id, userID); err != nil {
				return fmt.Errorf("touch the workspace %s: %w", id, err)
			}
		}
		return nil
	})
}
