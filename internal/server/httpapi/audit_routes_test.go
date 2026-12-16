package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/audit"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// auditPage reads GET /admin/audit with the query.
func (e *authEnv) auditPage(t *testing.T, token, query string) api.AuditResponse {
	t.Helper()
	r := e.call(t, http.MethodGet, "/api/v1/admin/audit"+query, token, nil)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	var resp api.AuditResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	return resp
}

// latest returns the newest record, and the number of the records.
func (e *authEnv) latest(t *testing.T, token string) (api.AuditEntry, int) {
	t.Helper()
	all := e.auditPage(t, token, "?limit=500")
	require.NotEmpty(t, all.Entries)
	return all.Entries[0], len(all.Entries)
}

// T1.7: every action that exists writes exactly one record with the user, the
// target and the address; an action that fails writes none.
func TestAuditRecordsEveryAction(t *testing.T) {
	e := newRepoEnv(t)
	root := e.tokens["root"]
	spare := e.spare
	rootID := e.userID(t, "root")
	ownID := e.userID(t, "writer")
	spareTarget := fmt.Sprintf("user:%d", spare.ID)

	cases := []struct {
		name   string
		do     func() reply
		status int
		action string
		target string
		user   int64 // 0: the record has no user
		detail map[string]any
	}{
		{"failed login of a known user", func() reply { return e.login(t, "writer", "wrong-password") }, 401,
			audit.UserLoginFailed, fmt.Sprintf("user:%d", ownID), ownID, nil},
		{"failed login of an unknown user", func() reply { return e.login(t, "nobody", "wrong-password") }, 401,
			audit.UserLoginFailed, "", 0, nil},
		{"create a user", func() reply {
			return e.call(t, "POST", "/api/v1/admin/users", root, api.CreateUserRequest{Login: "newbie", DisplayName: "N", Password: "newbie-password"})
		}, 201, audit.UserCreate, "", rootID, map[string]any{"login": "newbie", "is_admin": false}},
		{"change a user", func() reply {
			return e.call(t, "PATCH", fmt.Sprintf("/api/v1/admin/users/%d", spare.ID), root, api.UpdateUserRequest{DisplayName: ptr("Spare Two")})
		}, 200, audit.UserUpdate, spareTarget, rootID, map[string]any{"display_name": "Spare Two"}},
		{"set a password", func() reply {
			return e.call(t, "POST", fmt.Sprintf("/api/v1/admin/users/%d/password", spare.ID), root, api.SetPasswordRequest{NewPassword: "another-password", MustChangePassword: true})
		}, 204, audit.UserPasswordReset, spareTarget, rootID, map[string]any{"must_change_password": true}},
		{"change the own password", func() reply {
			return e.call(t, "POST", "/api/v1/me/password", e.tokens["writer"], api.ChangePasswordRequest{OldPassword: "writer-password", NewPassword: "writer-password-2"})
		}, 204, audit.UserPasswordChange, fmt.Sprintf("user:%d", ownID), ownID, nil},
		{"create a repository", func() reply {
			return e.call(t, "POST", "/api/v1/repos", root, api.CreateRepoRequest{Name: "audited"})
		}, 201, audit.RepoCreate, "repo:audited", rootID, map[string]any{"default_branch": "main"}},
		{"change a repository", func() reply {
			return e.call(t, "PATCH", "/api/v1/repos/audited", root, api.UpdateRepoRequest{Description: ptr("d")})
		}, 200, audit.RepoUpdate, "repo:audited", rootID, map[string]any{"fields": []any{"description"}}},
		{"archive a repository", func() reply {
			return e.call(t, "POST", "/api/v1/repos/audited/archive", root, api.ArchiveRequest{Archived: true})
		}, 200, audit.RepoArchive, "repo:audited", rootID, map[string]any{"archived": true}},
		{"set a member", func() reply {
			return e.call(t, "PUT", fmt.Sprintf("/api/v1/repos/audited/members/%d", spare.ID), root, api.SetMemberRequest{Role: api.RoleWriter})
		}, 204, audit.MemberSet, "repo:audited", rootID, map[string]any{"role": "writer"}},
		{"remove a member", func() reply {
			return e.call(t, "DELETE", fmt.Sprintf("/api/v1/repos/audited/members/%d", spare.ID), root, nil)
		}, 204, audit.MemberRemove, "repo:audited", rootID, nil},
		{"delete a repository", func() reply {
			return e.call(t, "DELETE", "/api/v1/repos/audited?confirm=audited", root, nil)
		}, 204, audit.RepoDelete, "repo:audited", rootID, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, before := e.latest(t, root)
			r := tc.do()
			require.Equal(t, tc.status, r.StatusCode, string(r.body))
			got, after := e.latest(t, root)
			require.Equal(t, before+1, after, "exactly one record is written")
			require.Equal(t, tc.action, got.Action)
			if tc.target != "" {
				require.Equal(t, tc.target, got.Target)
			}
			if tc.user == 0 {
				require.Nil(t, got.User)
			} else {
				require.NotNil(t, got.User)
				require.Equal(t, tc.user, got.User.ID)
			}
			require.Equal(t, "127.0.0.1", got.IP)
			require.Equal(t, e.clk.Now().UTC(), got.CreatedAt.UTC())
			for k, v := range tc.detail {
				require.Equal(t, v, got.Details[k], k)
			}
		})
	}

	t.Run("the reset of the command line has no user", func(t *testing.T) {
		_, before := e.latest(t, root)
		_, err := e.users.ResetPassword(context.Background(), "spare")
		require.NoError(t, err)
		got, after := e.latest(t, root)
		require.Equal(t, before+1, after)
		require.Equal(t, audit.UserPasswordReset, got.Action)
		require.Nil(t, got.User)
		require.Equal(t, "", got.IP)
	})

	// What does not happen is not recorded: refusals, bad input and good logins.
	t.Run("failures and good logins write nothing", func(t *testing.T) {
		_, before := e.latest(t, root)
		for _, c := range []reply{
			e.call(t, "POST", "/api/v1/admin/users", root, api.CreateUserRequest{Login: "root", DisplayName: "dup", Password: "duplicate-password"}),
			e.call(t, "POST", "/api/v1/repos", e.tokens["reader"], api.CreateRepoRequest{Name: "denied"}),
			e.call(t, "PUT", "/api/v1/repos/villa/members/999999", root, api.SetMemberRequest{Role: api.RoleReader}),
			e.call(t, "DELETE", "/api/v1/repos/villa?confirm=wrong", root, nil),
			e.call(t, "PATCH", "/api/v1/repos/villa", e.tokens["reader"], api.UpdateRepoRequest{Description: ptr("x")}),
			e.login(t, "reader", "reader-password"),
		} {
			require.GreaterOrEqual(t, c.StatusCode, 200)
		}
		_, after := e.latest(t, root)
		require.Equal(t, before, after)
	})

	t.Run("no secrets in the log", func(t *testing.T) {
		r := e.call(t, "GET", "/api/v1/admin/audit?limit=500", root, nil)
		for _, secret := range []string{"newbie-password", "another-password", "writer-password", "wrong-password", "avcs_"} {
			require.NotContains(t, string(r.body), secret)
		}
	})
}

func TestAuditAdminOnly(t *testing.T) {
	e := newRepoEnv(t)
	for _, who := range []string{"reader", "writer", "maint", "stranger"} {
		wantError(t, e.call(t, "GET", "/api/v1/admin/audit", e.tokens[who], nil), apierr.Forbidden)
	}
	wantError(t, e.call(t, "GET", "/api/v1/admin/audit", "", nil), apierr.Unauthenticated)
}

func TestAuditPagination(t *testing.T) {
	e := newRepoEnv(t)
	root := e.tokens["root"]
	for i := range 25 {
		r := e.call(t, "PUT", fmt.Sprintf("/api/v1/repos/villa/members/%d", e.spare.ID), root, api.SetMemberRequest{Role: api.RoleReader})
		require.Equal(t, http.StatusNoContent, r.StatusCode, "round %d", i)
	}
	total := len(e.auditPage(t, root, "?limit=500").Entries)
	require.Greater(t, total, 25)

	var ids []int64
	query, pages := "?limit=10", 0
	for {
		page := e.auditPage(t, root, query)
		pages++
		require.NotEmpty(t, page.Entries)
		for _, en := range page.Entries {
			ids = append(ids, en.ID)
		}
		if page.NextBefore == nil {
			require.LessOrEqual(t, len(page.Entries), 10)
			break
		}
		require.Len(t, page.Entries, 10, "only the last page is short")
		require.Equal(t, page.Entries[9].ID, *page.NextBefore)
		query = fmt.Sprintf("?limit=10&before=%d", *page.NextBefore)
		require.Less(t, pages, 100)
	}
	require.Len(t, ids, total, "the pages cover the whole log")
	for i := 1; i < len(ids); i++ {
		require.Less(t, ids[i], ids[i-1], "newest first, no repeats")
	}
	require.Equal(t, (total+9)/10, pages)

	// A page that ends exactly with the log has no next page.
	exact := e.auditPage(t, root, fmt.Sprintf("?limit=%d", total))
	require.Nil(t, exact.NextBefore)

	// The default limit is 100; the empty page is an empty list, not null.
	require.Len(t, e.auditPage(t, root, "").Entries, total)
	empty := e.auditPage(t, root, "?before=1")
	require.NotNil(t, empty.Entries)
	require.Empty(t, empty.Entries)
	require.Nil(t, empty.NextBefore)

	for _, q := range []string{"?limit=0x", "?limit=-1", "?limit=501", "?before=abc", "?before=-5"} {
		wantError(t, e.call(t, "GET", "/api/v1/admin/audit"+q, root, nil), apierr.ValidationFailed)
	}
}
