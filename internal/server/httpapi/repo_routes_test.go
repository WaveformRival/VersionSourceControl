package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// repoEnv is a server with the repository "villa" that has a member of each
// role, a repository "other" that only the administrator sees, and a user who
// is a member of nothing.
type repoEnv struct {
	*authEnv
	tokens map[string]string // role name → token
	spare  *api.User         // somebody to add to and to remove from the repository
}

func newRepoEnv(t *testing.T) *repoEnv {
	t.Helper()
	e := &repoEnv{authEnv: newAuthEnv(t), tokens: map[string]string{}}
	for _, u := range []struct {
		login string
		admin bool
	}{{"root", true}, {"reader", false}, {"writer", false}, {"maint", false}, {"stranger", false}} {
		e.seed(t, u.login, u.login+"-password", u.admin, false)
		e.tokens[u.login] = e.token(t, u.login, u.login+"-password")
	}
	e.spare = e.seed(t, "spare", "spare-password", false, false)

	for _, name := range []string{"villa", "other"} {
		r := e.call(t, http.MethodPost, "/api/v1/repos", e.tokens["root"], api.CreateRepoRequest{Name: name})
		require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	}
	for login, role := range map[string]api.Role{"reader": api.RoleReader, "writer": api.RoleWriter, "maint": api.RoleMaintainer} {
		e.setMember(t, "villa", login, role)
	}
	return e
}

func (e *repoEnv) userID(t *testing.T, login string) int64 {
	t.Helper()
	list, err := e.users.ListShort(t.Context())
	require.NoError(t, err)
	for _, u := range list {
		if u.Login == login {
			return u.ID
		}
	}
	require.FailNow(t, "no such user", login)
	return 0
}

func (e *repoEnv) setMember(t *testing.T, repo, login string, role api.Role) {
	t.Helper()
	r := e.call(t, http.MethodPut, fmt.Sprintf("/api/v1/repos/%s/members/%d", repo, e.userID(t, login)), e.tokens["root"], api.SetMemberRequest{Role: role})
	require.Equal(t, http.StatusNoContent, r.StatusCode, string(r.body))
}

// S19 for the endpoints of 03 §6: every endpoint × every role, as in the
// matrix of 03 §15. A repository that the user cannot see is a 404, a missing
// right is a 403 with the required role.
func TestRepoPermissionMatrix(t *testing.T) {
	e := newRepoEnv(t)
	spareID := e.spare.ID

	const (
		anon, stranger, reader, writer, maint, admin = "", "stranger", "reader", "writer", "maint", "root"
	)
	roles := []string{anon, stranger, reader, writer, maint, admin}

	type want = map[string]int
	ok := func(status int) want {
		return want{anon: 401, stranger: status, reader: status, writer: status, maint: status, admin: status}
	}
	cases := []struct {
		name         string
		method, path string
		body         any
		prepare      func() // runs before each call
		want         want
	}{
		{"list repositories", "GET", "/api/v1/repos", nil, nil, ok(200)},
		{"create repository", "POST", "/api/v1/repos", api.CreateRepoRequest{Name: "fresh"}, func() {
			// The administrator creates it once; the others are refused before the name matters.
			e.call(t, http.MethodDelete, "/api/v1/repos/fresh?confirm=fresh", e.tokens["root"], nil)
		}, want{anon: 401, stranger: 403, reader: 403, writer: 403, maint: 403, admin: 201}},
		{"read repository", "GET", "/api/v1/repos/villa", nil, nil, want{anon: 401, stranger: 404, reader: 200, writer: 200, maint: 200, admin: 200}},
		{"read a repository of nobody", "GET", "/api/v1/repos/other", nil, nil, want{anon: 401, stranger: 404, reader: 404, writer: 404, maint: 404, admin: 200}},
		{"read a missing repository", "GET", "/api/v1/repos/nope", nil, nil, want{anon: 401, stranger: 404, reader: 404, writer: 404, maint: 404, admin: 404}},
		{"change description", "PATCH", "/api/v1/repos/villa", api.UpdateRepoRequest{Description: ptr("x")}, nil,
			want{anon: 401, stranger: 404, reader: 403, writer: 403, maint: 200, admin: 200}},
		{"change default branch", "PATCH", "/api/v1/repos/villa", api.UpdateRepoRequest{DefaultBranch: ptr("main")}, nil,
			want{anon: 401, stranger: 404, reader: 403, writer: 403, maint: 403, admin: 200}},
		{"archive", "POST", "/api/v1/repos/villa/archive", api.ArchiveRequest{Archived: false}, nil,
			want{anon: 401, stranger: 404, reader: 403, writer: 403, maint: 403, admin: 200}},
		// The administrator's confirmation is wrong on purpose: nothing is deleted.
		{"delete", "DELETE", "/api/v1/repos/villa?confirm=wrong", nil, nil,
			want{anon: 401, stranger: 404, reader: 403, writer: 403, maint: 403, admin: 400}},
		{"list members", "GET", "/api/v1/repos/villa/members", nil, nil,
			want{anon: 401, stranger: 404, reader: 403, writer: 403, maint: 200, admin: 200}},
		{"set a role", "PUT", fmt.Sprintf("/api/v1/repos/villa/members/%d", spareID), api.SetMemberRequest{Role: api.RoleReader}, nil,
			want{anon: 401, stranger: 404, reader: 403, writer: 403, maint: 204, admin: 204}},
		{"remove a member", "DELETE", fmt.Sprintf("/api/v1/repos/villa/members/%d", spareID), nil, func() {
			e.setMember(t, "villa", "spare", api.RoleReader)
		}, want{anon: 401, stranger: 404, reader: 403, writer: 403, maint: 204, admin: 204}},
	}
	for _, tc := range cases {
		for _, role := range roles {
			t.Run(tc.name+"/"+displayRole(role), func(t *testing.T) {
				if tc.prepare != nil {
					tc.prepare()
				}
				token := ""
				if role != anon {
					token = e.tokens[role]
				}
				r := e.call(t, tc.method, tc.path, token, tc.body)
				require.Equal(t, tc.want[role], r.StatusCode, string(r.body))
				if r.StatusCode == http.StatusForbidden {
					er := errorOf(t, r, apierr.Forbidden)
					require.NotEmpty(t, er.Details["required_role"])
				}
				if r.StatusCode == http.StatusNotFound {
					er := errorOf(t, r, apierr.NotFound)
					require.Equal(t, "repo", er.Details["kind"])
				}
			})
		}
	}
}

func displayRole(r string) string {
	if r == "" {
		return "anonymous"
	}
	return r
}

func ptr[T any](v T) *T { return &v }

func TestForbiddenNamesTheRequiredRole(t *testing.T) {
	e := newRepoEnv(t)
	for _, tc := range []struct {
		method, path, token string
		body                any
		role                api.Role
	}{
		{"GET", "/api/v1/repos/villa/members", "reader", nil, api.RoleMaintainer},
		{"PATCH", "/api/v1/repos/villa", "writer", api.UpdateRepoRequest{}, api.RoleMaintainer},
		{"PATCH", "/api/v1/repos/villa", "maint", api.UpdateRepoRequest{DefaultBranch: ptr("main")}, api.RoleAdmin},
		{"POST", "/api/v1/repos", "maint", api.CreateRepoRequest{Name: "zzz"}, api.RoleAdmin},
		{"DELETE", "/api/v1/repos/villa?confirm=villa", "maint", nil, api.RoleAdmin},
	} {
		er := errorOf(t, e.call(t, tc.method, tc.path, e.tokens[tc.token], tc.body), apierr.Forbidden)
		require.EqualValues(t, tc.role, er.Details["required_role"], "%s %s", tc.method, tc.path)
	}
}

// S4 over HTTP: the answer to the creation, the list and the read.
func TestCreateAndReadRepository(t *testing.T) {
	e := newRepoEnv(t)
	root := e.tokens["root"]

	r := e.call(t, http.MethodPost, "/api/v1/repos", root, api.CreateRepoRequest{Name: "fresh", Description: "Новый"})
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	require.Equal(t, "application/json; charset=utf-8", r.Header.Get("Content-Type"))
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(r.body, &keys))
	for _, k := range []string{"id", "name", "description", "default_branch", "archived", "created_at", "my_role", "settings"} {
		require.Contains(t, keys, k)
	}
	require.NotContains(t, keys, "stats", "the statistics are only in GET /repos/{repo}")
	var created api.Repo
	require.NoError(t, json.Unmarshal(r.body, &created))
	require.Equal(t, "main", created.DefaultBranch)
	require.Equal(t, api.RoleAdmin, created.MyRole)

	r = e.call(t, http.MethodGet, "/api/v1/repos/fresh", root, nil)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	var got api.Repo
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.NotNil(t, got.Stats)
	require.EqualValues(t, 0, got.Stats.CommitCount)
	require.Equal(t, created.Settings, got.Settings)

	// A member sees the repository with their own role.
	r = e.call(t, http.MethodGet, "/api/v1/repos", e.tokens["writer"], nil)
	require.Equal(t, http.StatusOK, r.StatusCode)
	var list api.ReposResponse
	require.NoError(t, json.Unmarshal(r.body, &list))
	require.Len(t, list.Repos, 1)
	require.Equal(t, "villa", list.Repos[0].Name)
	require.Equal(t, api.RoleWriter, list.Repos[0].MyRole)

	// A user without repositories gets [], not null.
	r = e.call(t, http.MethodGet, "/api/v1/repos", e.tokens["stranger"], nil)
	require.JSONEq(t, `{"repos":[]}`, string(r.body))

	// Lists in the settings are arrays, also when the request omits them.
	r = e.call(t, http.MethodPost, "/api/v1/repos", root, `{"name":"bare","settings":{"enforce_readonly":true,"max_file_size_mb":10}}`)
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	require.Contains(t, string(r.body), `"lockable_patterns":[]`)
	require.Contains(t, string(r.body), `"text_patterns":[]`)

	wantError(t, e.call(t, http.MethodPost, "/api/v1/repos", root, api.CreateRepoRequest{Name: "fresh"}), apierr.AlreadyExists)
	wantError(t, e.call(t, http.MethodPost, "/api/v1/repos", root, api.CreateRepoRequest{Name: "Bad Name"}), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPost, "/api/v1/repos", root, "not json"), apierr.ValidationFailed)
}

func TestUpdateRepositoryOverHTTP(t *testing.T) {
	e := newRepoEnv(t)
	r := e.call(t, http.MethodPatch, "/api/v1/repos/villa", e.tokens["maint"],
		api.UpdateRepoRequest{Description: ptr("Фасады"), Settings: &api.RepoSettings{LockablePatterns: []string{"*.psd"}, EnforceReadonly: true, MaxFileSizeMB: 7}})
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	var got api.Repo
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.Equal(t, "Фасады", got.Description)
	require.Equal(t, api.RoleMaintainer, got.MyRole)
	require.EqualValues(t, 7, got.Settings.MaxFileSizeMB)
	require.Equal(t, api.List[string]{"*.psd"}, got.Settings.LockablePatterns)

	er := errorOf(t, e.call(t, http.MethodPatch, "/api/v1/repos/villa", e.tokens["root"], api.UpdateRepoRequest{DefaultBranch: ptr("nope")}), apierr.ValidationFailed)
	require.Equal(t, "default_branch", er.Details["field"])

	// An archived repository is still read and managed, it is only not written to (03 §6).
	r = e.call(t, http.MethodPost, "/api/v1/repos/villa/archive", e.tokens["root"], api.ArchiveRequest{Archived: true})
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.True(t, got.Archived)
	r = e.call(t, http.MethodGet, "/api/v1/repos/villa", e.tokens["reader"], nil)
	require.Equal(t, http.StatusOK, r.StatusCode)
}

func TestMembersOverHTTP(t *testing.T) {
	e := newRepoEnv(t)
	maint := e.tokens["maint"]
	members := func() []api.Member {
		r := e.call(t, http.MethodGet, "/api/v1/repos/villa/members", maint, nil)
		require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
		var resp api.MembersResponse
		require.NoError(t, json.Unmarshal(r.body, &resp))
		return resp.Members
	}
	require.Len(t, members(), 3)

	path := fmt.Sprintf("/api/v1/repos/villa/members/%d", e.spare.ID)
	require.Equal(t, http.StatusNoContent, e.call(t, http.MethodPut, path, maint, api.SetMemberRequest{Role: api.RoleWriter}).StatusCode)
	got := members()
	require.Len(t, got, 4)
	require.Equal(t, api.Member{User: e.spare.Short(), Role: api.RoleWriter}, got[3])

	// The new member can read what they were given.
	e.token(t, "spare", "spare-password")
	spareToken := e.token(t, "spare", "spare-password")
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/repos/villa", spareToken, nil).StatusCode)

	// Removed, the repository disappears for them.
	require.Equal(t, http.StatusNoContent, e.call(t, http.MethodDelete, path, maint, nil).StatusCode)
	wantError(t, e.call(t, http.MethodGet, "/api/v1/repos/villa", spareToken, nil), apierr.NotFound)
	er := errorOf(t, e.call(t, http.MethodDelete, path, maint, nil), apierr.NotFound)
	require.Equal(t, "member", er.Details["kind"])

	for _, role := range []api.Role{api.RoleAdmin, "owner", ""} {
		er := errorOf(t, e.call(t, http.MethodPut, path, maint, api.SetMemberRequest{Role: role}), apierr.ValidationFailed)
		require.Equal(t, "role", er.Details["field"])
	}
	er = errorOf(t, e.call(t, http.MethodPut, "/api/v1/repos/villa/members/99999", maint, api.SetMemberRequest{Role: api.RoleReader}), apierr.NotFound)
	require.Equal(t, "user", er.Details["kind"])
	for _, bad := range []string{"abc", "0", "-1"} {
		er := errorOf(t, e.call(t, http.MethodPut, "/api/v1/repos/villa/members/"+bad, maint, api.SetMemberRequest{Role: api.RoleReader}), apierr.ValidationFailed)
		require.Equal(t, "user_id", er.Details["field"])
	}
}

// S24 over HTTP: the repository, its rows and its directory go, the name is free.
func TestDeleteRepositoryOverHTTP(t *testing.T) {
	e := newRepoEnv(t)
	root := e.tokens["root"]

	entries, err := os.ReadDir(e.objects)
	require.NoError(t, err)
	require.Len(t, entries, 2, "a directory per repository")
	var villaUUID string
	require.NoError(t, e.db.Read(t.Context()).QueryRow(`SELECT uuid FROM repos WHERE name = 'villa'`).Scan(&villaUUID))

	er := errorOf(t, e.call(t, http.MethodDelete, "/api/v1/repos/villa", root, nil), apierr.ValidationFailed)
	require.Equal(t, "confirm", er.Details["field"])
	wantError(t, e.call(t, http.MethodDelete, "/api/v1/repos/villa?confirm=other", root, nil), apierr.ValidationFailed)

	r := e.call(t, http.MethodDelete, "/api/v1/repos/villa?confirm=villa", root, nil)
	require.Equal(t, http.StatusNoContent, r.StatusCode, string(r.body))
	e.repos.Wait()

	wantError(t, e.call(t, http.MethodGet, "/api/v1/repos/villa", root, nil), apierr.NotFound)
	_, err = os.Stat(filepath.Join(e.objects, villaUUID))
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/repos/other", root, nil).StatusCode, "the other repository stays")

	r = e.call(t, http.MethodPost, "/api/v1/repos", root, api.CreateRepoRequest{Name: "villa"})
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	// The members of the old repository did not move to the new one.
	wantError(t, e.call(t, http.MethodGet, "/api/v1/repos/villa", e.tokens["reader"], nil), apierr.NotFound)
}

func TestRepoRoutesNeedAPasswordChange(t *testing.T) {
	e := newRepoEnv(t)
	e.seed(t, "temp", "temp-password", false, true)
	token := e.token(t, "temp", "temp-password")
	wantError(t, e.call(t, http.MethodGet, "/api/v1/repos", token, nil), apierr.PasswordChangeRequired)
	wantError(t, e.call(t, http.MethodGet, "/api/v1/repos/villa", token, nil), apierr.PasswordChangeRequired)
}
