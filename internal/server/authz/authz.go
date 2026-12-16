// Package authz decides what a user may do in a repository
// (docs/plan/03-server-api.md §15). Every endpoint of a repository checks the
// rights through Service.Require, so the rules live in one place.
package authz

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// Subject is the user whose rights are checked.
type Subject struct {
	UserID  int64
	IsAdmin bool
}

// Access is the right of a user to one repository.
type Access struct {
	RepoID        int64
	UUID          string // the name of the directory in objects/
	Name          string
	DefaultBranch string
	Archived      bool
	// Role is the effective role: RoleAdmin for a server administrator (who has
	// the maintainer rights everywhere), otherwise the role of the membership.
	Role api.Role
}

// RequireWritable reports REPO_ARCHIVED when the repository is archived. The
// endpoints that write commits, locks and branches call it (03 §6).
func (a *Access) RequireWritable() error {
	if a.Archived {
		return apierr.NewRepoArchived()
	}
	return nil
}

// Rank orders the roles: reader < writer < maintainer < admin. An unknown role has rank 0.
func Rank(r api.Role) int {
	switch r {
	case api.RoleReader:
		return 1
	case api.RoleWriter:
		return 2
	case api.RoleMaintainer:
		return 3
	case api.RoleAdmin:
		return 4
	default:
		return 0
	}
}

// Allows tells whether the role has at least the rights of need.
func Allows(role, need api.Role) bool {
	return Rank(role) >= Rank(need) && Rank(need) > 0
}

// Service reads the memberships.
type Service struct {
	db *db.DB
}

// New creates the Service.
func New(d *db.DB) *Service { return &Service{db: d} }

// Key returns the form of a repository name that the database compares.
func Key(name string) string { return strings.ToLower(name) }

// Require returns the access of the user to the repository, or an error:
//   - NOT_FOUND (kind repo) when the repository does not exist or the user is
//     neither its member nor an administrator, so that the answer does not
//     reveal that the repository exists;
//   - FORBIDDEN with the required role when the role of the user is lower than need.
//
// The administrator is treated as the maintainer of every repository, and
// need = RoleAdmin means "the administrator only".
func (s *Service) Require(ctx context.Context, who Subject, repo string, need api.Role) (*Access, error) {
	acc, err := s.lookup(ctx, who, repo)
	if err != nil {
		return nil, err
	}
	if !Allows(acc.Role, need) {
		return nil, apierr.NewForbidden(need)
	}
	return acc, nil
}

// lookup finds the repository and the role of the user in it.
func (s *Service) lookup(ctx context.Context, who Subject, repo string) (*Access, error) {
	var (
		acc      Access
		archived int
		role     sql.NullString
	)
	err := s.db.Read(ctx).QueryRowContext(ctx,
		`SELECT r.id, r.uuid, r.name, r.default_branch, r.archived, m.role
		   FROM repos r LEFT JOIN repo_members m ON m.repo_id = r.id AND m.user_id = ?
		  WHERE r.name_key = ?`, who.UserID, Key(repo)).
		Scan(&acc.RepoID, &acc.UUID, &acc.Name, &acc.DefaultBranch, &archived, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NewNotFound("repo")
	}
	if err != nil {
		return nil, fmt.Errorf("read the access to repository %q: %w", repo, err)
	}
	acc.Archived = archived == 1
	switch {
	case who.IsAdmin:
		acc.Role = api.RoleAdmin
	case role.Valid:
		acc.Role = api.Role(role.String)
	default:
		return nil, apierr.NewNotFound("repo")
	}
	return &acc, nil
}
