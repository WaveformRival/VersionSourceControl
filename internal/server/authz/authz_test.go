package authz_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/authz"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

func TestRank(t *testing.T) {
	order := []api.Role{api.RoleReader, api.RoleWriter, api.RoleMaintainer, api.RoleAdmin}
	for i, have := range order {
		for j, need := range order {
			require.Equal(t, i >= j, authz.Allows(have, need), "%s needs %s", have, need)
		}
	}
	require.False(t, authz.Allows("", api.RoleReader))
	require.False(t, authz.Allows("owner", api.RoleReader))
	require.False(t, authz.Allows(api.RoleAdmin, "owner"), "an unknown required role is never satisfied")
}

func TestKeyIgnoresCase(t *testing.T) {
	require.Equal(t, authz.Key("Villa"), authz.Key("vILLA"))
}

func TestRequire(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName), db.Options{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })

	now := db.FormatTime(clk.Now())
	require.NoError(t, d.WriteTx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO users (id, login, login_key, display_name, password_hash, created_at, updated_at)
			 VALUES (1, 'reader', 'reader', 'r', 'x', '` + now + `', '` + now + `'),
			        (2, 'writer', 'writer', 'w', 'x', '` + now + `', '` + now + `'),
			        (3, 'maint', 'maint', 'm', 'x', '` + now + `', '` + now + `'),
			        (4, 'stranger', 'stranger', 's', 'x', '` + now + `', '` + now + `')`,
			`INSERT INTO repos (id, uuid, name, name_key, default_branch, settings_json, archived, created_at)
			 VALUES (1, 'u1', 'Villa', 'villa', 'main', '{}', 1, '` + now + `')`,
			`INSERT INTO repo_members (repo_id, user_id, role) VALUES (1, 1, 'reader'), (1, 2, 'writer'), (1, 3, 'maintainer')`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	}))
	svc := authz.New(d)

	reader, writer, maint := authz.Subject{UserID: 1}, authz.Subject{UserID: 2}, authz.Subject{UserID: 3}
	stranger, admin := authz.Subject{UserID: 4}, authz.Subject{UserID: 4, IsAdmin: true}

	tests := []struct {
		name string
		who  authz.Subject
		repo string
		need api.Role
		role api.Role    // the effective role when allowed
		code apierr.Code // otherwise
		req  api.Role    // required_role of FORBIDDEN
	}{
		{"reader reads", reader, "villa", api.RoleReader, api.RoleReader, "", ""},
		{"name without regard to case", reader, "VILLA", api.RoleReader, api.RoleReader, "", ""},
		{"reader cannot write", reader, "villa", api.RoleWriter, "", apierr.Forbidden, api.RoleWriter},
		{"writer writes", writer, "villa", api.RoleWriter, api.RoleWriter, "", ""},
		{"writer cannot maintain", writer, "villa", api.RoleMaintainer, "", apierr.Forbidden, api.RoleMaintainer},
		{"maintainer maintains", maint, "villa", api.RoleMaintainer, api.RoleMaintainer, "", ""},
		{"maintainer is not admin", maint, "villa", api.RoleAdmin, "", apierr.Forbidden, api.RoleAdmin},
		{"stranger sees nothing", stranger, "villa", api.RoleReader, "", apierr.NotFound, ""},
		{"stranger with a high bar too", stranger, "villa", api.RoleAdmin, "", apierr.NotFound, ""},
		{"admin is everywhere", admin, "villa", api.RoleMaintainer, api.RoleAdmin, "", ""},
		{"admin passes the admin bar", admin, "villa", api.RoleAdmin, api.RoleAdmin, "", ""},
		{"no such repository", reader, "nope", api.RoleReader, "", apierr.NotFound, ""},
		{"no such repository for admin", admin, "nope", api.RoleReader, "", apierr.NotFound, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			acc, err := svc.Require(ctx, tc.who, tc.repo, tc.need)
			if tc.code == "" {
				require.NoError(t, err)
				require.Equal(t, tc.role, acc.Role)
				require.EqualValues(t, 1, acc.RepoID)
				require.Equal(t, "u1", acc.UUID)
				require.Equal(t, "Villa", acc.Name)
				require.Equal(t, "main", acc.DefaultBranch)
				return
			}
			e, ok := apierr.From(err)
			require.True(t, ok, "%v", err)
			require.Equal(t, tc.code, e.Code)
			if tc.req != "" {
				require.EqualValues(t, tc.req, e.Details["required_role"])
			}
			if tc.code == apierr.NotFound {
				require.Equal(t, "repo", e.Details["kind"])
			}
		})
	}

	// The repository is archived: writes are refused, reads are not.
	acc, err := svc.Require(ctx, writer, "villa", api.RoleWriter)
	require.NoError(t, err)
	require.True(t, acc.Archived)
	e, _ := apierr.From(acc.RequireWritable())
	require.Equal(t, apierr.RepoArchived, e.Code)
}
