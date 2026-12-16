// Package branches manages the branches of a repository
// (docs/plan/03-server-api.md §7, 02 §5.5).
package branches

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"avcs/internal/clock"
	"avcs/internal/server/audit"
	"avcs/internal/server/authz"
	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/internal/server/repos"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// Service works with branches.
type Service struct {
	db  *db.DB
	clk clock.Clock
}

// New creates the Service.
func New(d *db.DB, clk clock.Clock) *Service {
	return &Service{db: d, clk: clk}
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const selectBranch = `SELECT b.name, b.head_commit_id, b.protected, b.name_key = lower(r.default_branch),
	b.created_at, u.id, u.login, u.display_name
	FROM branches b JOIN repos r ON r.id = b.repo_id LEFT JOIN users u ON u.id = b.created_by
	WHERE b.repo_id = ? AND b.deleted_at IS NULL`

type rowScanner interface{ Scan(dest ...any) error }

func scanBranch(row rowScanner) (api.Branch, error) {
	var (
		b       api.Branch
		created string
		uid     sql.NullInt64
		login   sql.NullString
		display sql.NullString
	)
	if err := row.Scan(&b.Name, &b.HeadCommitID, &b.Protected, &b.IsDefault, &created, &uid, &login, &display); err != nil {
		return b, err
	}
	t, err := db.ParseTime(created)
	if err != nil {
		return b, fmt.Errorf("parse the time of the branch %q: %w", b.Name, err)
	}
	b.CreatedAt = t
	b.CreatedBy = api.UserShort{ID: uid.Int64, Login: login.String, DisplayName: display.String}
	return b, nil
}

func get(ctx context.Context, q querier, repoID int64, name string) (api.Branch, error) {
	b, err := scanBranch(q.QueryRowContext(ctx, selectBranch+` AND b.name_key = ?`, repoID, authz.Key(name)))
	if errors.Is(err, sql.ErrNoRows) {
		return b, apierr.NewNotFound("branch")
	}
	if err != nil {
		return b, fmt.Errorf("read the branch %q: %w", name, err)
	}
	return b, nil
}

// List returns the live branches, the default one first, then by name.
func (s *Service) List(ctx context.Context, acc *authz.Access) ([]api.Branch, error) {
	rows, err := s.db.Read(ctx).QueryContext(ctx, selectBranch+` ORDER BY 4 DESC, b.name_key`, acc.RepoID)
	if err != nil {
		return nil, fmt.Errorf("list branches: %w", err)
	}
	defer func() { _ = rows.Close() }() // a read-only cursor: Err below reports the failures
	out := []api.Branch{}
	for rows.Next() {
		b, err := scanBranch(rows)
		if err != nil {
			return nil, fmt.Errorf("scan a branch: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list branches: %w", err)
	}
	return out, nil
}

// Create makes a branch that starts at an existing commit (any branch's).
func (s *Service) Create(ctx context.Context, acc *authz.Access, actorID int64, req api.CreateBranchRequest) (*api.Branch, error) {
	if err := repos.ValidateBranchName("name", req.Name); err != nil {
		return nil, err
	}
	if req.FromCommitID < 0 {
		return nil, apierr.NewValidationFailed("from_commit_id", "номер коммита не может быть отрицательным")
	}
	if err := acc.RequireWritable(); err != nil {
		return nil, err
	}
	var out api.Branch
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM commits WHERE repo_id = ? AND id = ?`, acc.RepoID, req.FromCommitID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.NewValidationFailed("from_commit_id", "такого коммита в репозитории нет")
		}
		if err != nil {
			return fmt.Errorf("find the commit %d: %w", req.FromCommitID, err)
		}
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM branches WHERE repo_id = ? AND name_key = ? AND deleted_at IS NULL`,
			acc.RepoID, authz.Key(req.Name)).Scan(&one)
		if err == nil {
			return apierr.NewAlreadyExists("branch")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check the name %q: %w", req.Name, err)
		}
		now := s.clk.Now()
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO branches (repo_id, name, name_key, head_commit_id, protected, created_by, created_at) VALUES (?, ?, ?, ?, 0, ?, ?)`,
			acc.RepoID, req.Name, authz.Key(req.Name), req.FromCommitID, actorID, db.FormatTime(now)); err != nil {
			return fmt.Errorf("insert the branch %q: %w", req.Name, err)
		}
		if out, err = get(ctx, tx, acc.RepoID, req.Name); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, now, audit.Entry{
			Action: audit.BranchCreate, Target: target(acc.Name, req.Name),
			Details: api.Object{"from_commit_id": req.FromCommitID},
		}); err != nil {
			return err
		}
		creator, err := events.User(ctx, tx, actorID)
		if err != nil {
			return err
		}
		return events.Insert(ctx, tx, now, acc.RepoID, api.EventBranchCreated,
			api.BranchCreatedData{Branch: out.Name, HeadCommitID: out.HeadCommitID, CreatedBy: creator})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetProtected turns the protection on or off. It is idempotent.
func (s *Service) SetProtected(ctx context.Context, acc *authz.Access, name string, protected bool) (*api.Branch, error) {
	if err := acc.RequireWritable(); err != nil {
		return nil, err
	}
	var out api.Branch
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := get(ctx, tx, acc.RepoID, name)
		if err != nil {
			return err
		}
		out = cur
		if cur.Protected == protected {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE branches SET protected = ? WHERE repo_id = ? AND name_key = ? AND deleted_at IS NULL`,
			b2i(protected), acc.RepoID, authz.Key(name)); err != nil {
			return fmt.Errorf("protect the branch %q: %w", name, err)
		}
		out.Protected = protected
		return audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			Action: audit.BranchProtect, Target: target(acc.Name, cur.Name), Details: api.Object{"protected": protected},
		})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete removes the branch softly: its commits stay and the name is free again.
func (s *Service) Delete(ctx context.Context, acc *authz.Access, name string) error {
	if err := acc.RequireWritable(); err != nil {
		return err
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := get(ctx, tx, acc.RepoID, name)
		if err != nil {
			return err
		}
		if cur.IsDefault {
			return apierr.NewValidationFailed("branch", "ветку по умолчанию удалить нельзя")
		}
		now := s.clk.Now()
		if _, err := tx.ExecContext(ctx, `UPDATE branches SET deleted_at = ? WHERE repo_id = ? AND name_key = ? AND deleted_at IS NULL`,
			db.FormatTime(now), acc.RepoID, authz.Key(name)); err != nil {
			return fmt.Errorf("delete the branch %q: %w", name, err)
		}
		if err := audit.Record(ctx, tx, now, audit.Entry{
			Action: audit.BranchDelete, Target: target(acc.Name, cur.Name), Details: api.Object{"head_commit_id": cur.HeadCommitID},
		}); err != nil {
			return err
		}
		return events.Insert(ctx, tx, now, acc.RepoID, api.EventBranchDeleted, api.BranchDeletedData{Branch: cur.Name})
	})
}

func target(repo, branch string) string { return "branch:" + repo + "/" + branch }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
