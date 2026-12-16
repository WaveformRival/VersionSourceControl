package repos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"avcs/internal/server/audit"
	"avcs/internal/server/authz"
	"avcs/internal/server/events"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// Members returns the participants of the repository ordered by user id.
// Administrators are not listed unless they were added as members.
func (s *Service) Members(ctx context.Context, acc *authz.Access) ([]api.Member, error) {
	rows, err := s.db.Read(ctx).QueryContext(ctx,
		`SELECT u.id, u.login, u.display_name, m.role
		   FROM repo_members m JOIN users u ON u.id = m.user_id
		  WHERE m.repo_id = ? ORDER BY u.id`, acc.RepoID)
	if err != nil {
		return nil, fmt.Errorf("list the members of repository %d: %w", acc.RepoID, err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	var out []api.Member
	for rows.Next() {
		var m api.Member
		var role string
		if err := rows.Scan(&m.User.ID, &m.User.Login, &m.User.DisplayName, &role); err != nil {
			return nil, fmt.Errorf("list the members of repository %d: %w", acc.RepoID, err)
		}
		m.Role = api.Role(role)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the members of repository %d: %w", acc.RepoID, err)
	}
	return out, nil
}

// SetMember gives the user the role in the repository, adding them if they are
// not a member yet. Only reader, writer and maintainer can be given: the admin
// role comes from the user, not from the repository.
func (s *Service) SetMember(ctx context.Context, acc *authz.Access, userID int64, role api.Role) error {
	switch role {
	case api.RoleReader, api.RoleWriter, api.RoleMaintainer:
	default:
		return apierr.NewValidationFailed("role", "роль: reader, writer или maintainer")
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ?`, userID).Scan(&exists); {
		case errors.Is(err, sql.ErrNoRows):
			return apierr.NewNotFound("user")
		case err != nil:
			return fmt.Errorf("find user %d: %w", userID, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO repo_members (repo_id, user_id, role) VALUES (?, ?, ?)
			 ON CONFLICT (repo_id, user_id) DO UPDATE SET role = excluded.role`,
			acc.RepoID, userID, string(role)); err != nil {
			return fmt.Errorf("set the role of user %d in repository %d: %w", userID, acc.RepoID, err)
		}
		if err := audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			Action: audit.MemberSet, Target: audit.RepoTarget(acc.Name), Details: api.Object{"user_id": userID, "role": string(role)},
		}); err != nil {
			return err
		}
		return events.Insert(ctx, tx, s.clk.Now(), acc.RepoID, api.EventRepoAccessChanged, api.RepoAccessChangedData{UserID: userID})
	})
}

// RemoveMember takes the user out of the repository. Their locks stay: a
// maintainer releases them (03 §5).
func (s *Service) RemoveMember(ctx context.Context, acc *authz.Access, userID int64) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM repo_members WHERE repo_id = ? AND user_id = ?`, acc.RepoID, userID)
		if err != nil {
			return fmt.Errorf("remove user %d from repository %d: %w", userID, acc.RepoID, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("remove user %d from repository %d: %w", userID, acc.RepoID, err)
		} else if n == 0 {
			return apierr.NewNotFound("member")
		}
		if err := audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			Action: audit.MemberRemove, Target: audit.RepoTarget(acc.Name), Details: api.Object{"user_id": userID},
		}); err != nil {
			return err
		}
		return events.Insert(ctx, tx, s.clk.Now(), acc.RepoID, api.EventRepoAccessChanged, api.RepoAccessChangedData{UserID: userID})
	})
}
