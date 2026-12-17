package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/admin"
	"avcs/internal/server/auth"
	"avcs/internal/server/authz"
	"avcs/internal/server/blobs"
	"avcs/internal/server/branches"
	"avcs/internal/server/chunks"
	"avcs/internal/server/commits"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/internal/server/httpapi"
	"avcs/internal/server/locks"
	"avcs/internal/server/repos"
	"avcs/internal/server/trees"
	"avcs/internal/server/users"
	"avcs/internal/server/workspaces"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

const clientHeader = "avcs-agent/1.2.0 windows"

// authEnv is a server with the real authentication on a real database.
type authEnv struct {
	ts    *httptest.Server
	srv   *httpapi.Server
	clk   *clock.Fake
	db    *db.DB
	users *users.Service
	logs  *syncBuffer
	cfg   *config.Config
	repos *repos.Service
	// objects is the directory of the chunks of the repositories.
	objects string
	chunks  *chunks.Store
	blobs   *blobs.Service
	commits *commits.Service
	hub     *events.Hub
	admin   *admin.Service
	ws      *workspaces.Service
	tmpDir  string
}

func newAuthEnv(t *testing.T) *authEnv {
	t.Helper()
	cfg := testConfig()
	clk := clock.NewFake(t0)
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName), db.Options{Clock: clk, Logger: logger})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })

	hasher := auth.NewHasher(2)
	a, err := auth.New(auth.Options{DB: d, Clock: clk, Config: cfg, Logger: logger, Hasher: hasher})
	require.NoError(t, err)
	u := users.New(d, clk, hasher)
	objects := filepath.Join(t.TempDir(), "objects")
	rs, err := repos.New(repos.Options{DB: d, Clock: clk, ObjectsDir: objects, Logger: logger})
	require.NoError(t, err)
	t.Cleanup(rs.Wait)

	tmpDir := filepath.Join(t.TempDir(), "tmp")
	cs, err := chunks.New(chunks.Options{DB: d, Clock: clk, ObjectsDir: objects, TmpDir: tmpDir, Logger: logger})
	require.NoError(t, err)

	srv, err := httpapi.New(httpapi.Deps{
		Logger: logger, Clock: clk, Config: cfg, ServerID: "id", Version: "1.0.0-test", Auth: httpapi.NewAuthenticator(a),
	})
	require.NoError(t, err)
	require.NoError(t, srv.RegisterAuthRoutes(a, u))
	require.NoError(t, srv.RegisterRepoRoutes(rs, authz.New(d)))
	require.NoError(t, srv.RegisterAdminRoutes(d))
	bs := blobs.New(d, clk, cs)
	require.NoError(t, srv.RegisterChunkRoutes(cs, authz.New(d)))
	require.NoError(t, srv.RegisterBlobRoutes(bs, authz.New(d)))
	treeStore := trees.New(d, 0)
	cm := commits.New(d, clk, treeStore)
	require.NoError(t, srv.RegisterCommitRoutes(cm, authz.New(d)))
	require.NoError(t, srv.RegisterLockRoutes(locks.New(d, clk, treeStore), authz.New(d)))
	require.NoError(t, srv.RegisterBranchRoutes(branches.New(d, clk), authz.New(d)))
	wsSvc := workspaces.New(d, clk)
	require.NoError(t, srv.RegisterWorkspaceRoutes(wsSvc, authz.New(d)))
	hub, err := events.NewHub(context.Background(), d, clk, logger, cfg.EventRetention())
	require.NoError(t, err)
	hubCtx, stopHub := context.WithCancel(context.Background())
	hubDone := make(chan struct{})
	go func() { defer close(hubDone); hub.Run(hubCtx) }()
	t.Cleanup(func() { stopHub(); <-hubDone })
	require.NoError(t, srv.RegisterEventRoutes(hub, wsSvc))
	adm := admin.New(admin.Options{DB: d, Clock: clk, Logger: logger, Config: cfg, Chunks: cs, Version: "1.0.0-test"})
	t.Cleanup(adm.Wait)
	require.NoError(t, srv.RegisterJobRoutes(adm, cfg))
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &authEnv{ts: ts, srv: srv, clk: clk, db: d, users: u, logs: logs, cfg: cfg, repos: rs, objects: objects, chunks: cs, blobs: bs, commits: cm, hub: hub, ws: wsSvc, admin: adm, tmpDir: tmpDir}
}

func (e *authEnv) seed(t *testing.T, login, password string, admin, mustChange bool) *api.User {
	t.Helper()
	u, err := e.users.Create(context.Background(), api.CreateUserRequest{
		Login: login, DisplayName: "User " + login, Password: password, IsAdmin: admin, MustChangePassword: mustChange,
	})
	require.NoError(t, err)
	return u
}

// call sends a request; body is JSON-encoded unless it is nil, a string or bytes.
func (e *authEnv) call(t *testing.T, method, path, token string, body any) reply {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		data, err := json.Marshal(b)
		require.NoError(t, err)
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, e.ts.URL+path, rd)
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, clientHeader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.ts.Client().Do(req)
	require.NoError(t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return reply{Response: resp, body: data}
}

func (e *authEnv) login(t *testing.T, login, password string) reply {
	t.Helper()
	return e.call(t, http.MethodPost, "/api/v1/auth/login", "", api.LoginRequest{Login: login, Password: password, DeviceName: "PC-07 / avcs-agent"})
}

// token logs in and returns the token.
func (e *authEnv) token(t *testing.T, login, password string) string {
	t.Helper()
	r := e.login(t, login, password)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	var resp api.LoginResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	return resp.Token
}

// wantError checks that the reply is the error with the code.
func wantError(t *testing.T, r reply, want apierr.Code) {
	t.Helper()
	_ = errorOf(t, r, want) // only the check matters here, not the error itself
}

// errorOf is wantError that also returns the error, for its details.
func errorOf(t *testing.T, r reply, want apierr.Code) *apierr.Error {
	t.Helper()
	e := apiError(t, r)
	require.Equal(t, want, e.Code, string(r.body))
	return e
}

func TestLoginResponse(t *testing.T) {
	e := newAuthEnv(t)
	e.seed(t, "ivan", "ivan-password", false, false)

	r := e.login(t, "ivan", "ivan-password")
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	require.Equal(t, "application/json; charset=utf-8", r.Header.Get("Content-Type"))

	// 03 §4: exactly token, expires_at and user.
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(r.body, &keys))
	require.Len(t, keys, 3)
	var resp api.LoginResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.True(t, strings.HasPrefix(resp.Token, "avcs_"))
	require.Equal(t, t0.Add(90*24*time.Hour), resp.ExpiresAt)
	require.Equal(t, "ivan", resp.User.Login)
	require.NotContains(t, string(r.body), `"password`, "no password and no hash in the answer")
	require.NotContains(t, string(r.body), "argon2")
}

func TestLoginErrors(t *testing.T) {
	e := newAuthEnv(t)
	e.seed(t, "ivan", "ivan-password", false, false)

	wantError(t, e.login(t, "ivan", "wrong-password"), apierr.Unauthenticated)
	wantError(t, e.login(t, "nobody", "ivan-password"), apierr.Unauthenticated)
	wantError(t, e.login(t, "", "ivan-password"), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPost, "/api/v1/auth/login", "", "not json"), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPost, "/api/v1/auth/login", "", ""), apierr.ValidationFailed)

	// The body of a login is small: a big one is refused before it is read.
	big := fmt.Sprintf(`{"login":"ivan","password":%q}`, strings.Repeat("x", 70<<10))
	te := errorOf(t, e.call(t, http.MethodPost, "/api/v1/auth/login", "", big), apierr.PayloadTooLarge)
	require.EqualValues(t, 64<<10, te.Details["limit_bytes"])
}

func TestLoginRespectsTheClientVersion(t *testing.T) {
	e := newAuthEnv(t)
	e.seed(t, "ivan", "ivan-password", false, false)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.ts.URL+"/api/v1/auth/login",
		strings.NewReader(`{"login":"ivan","password":"ivan-password"}`))
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, "avcs-agent/1.1.0 windows") // the minimum of the test config is 1.2.0
	resp, err := e.ts.Client().Do(req)
	require.NoError(t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	wantError(t, reply{Response: resp, body: data}, apierr.ClientTooOld)
}

func TestMeLogoutAndTokenErrors(t *testing.T) {
	e := newAuthEnv(t)
	u := e.seed(t, "ivan", "ivan-password", false, false)
	tok := e.token(t, "ivan", "ivan-password")

	r := e.call(t, http.MethodGet, "/api/v1/me", tok, nil)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	var me api.User
	require.NoError(t, json.Unmarshal(r.body, &me))
	require.Equal(t, *u, me)

	wantError(t, e.call(t, http.MethodGet, "/api/v1/me", "", nil), apierr.Unauthenticated)
	wantError(t, e.call(t, http.MethodGet, "/api/v1/me", "avcs_made-up", nil), apierr.Unauthenticated)

	r = e.call(t, http.MethodPost, "/api/v1/auth/logout", tok, nil)
	require.Equal(t, http.StatusNoContent, r.StatusCode)
	require.Empty(t, r.body)
	wantError(t, e.call(t, http.MethodGet, "/api/v1/me", tok, nil), apierr.TokenExpired)
}

func TestMustChangePassword(t *testing.T) { // S1
	e := newAuthEnv(t)
	e.seed(t, "admin", "temporary-pass", true, true) // what init makes

	r := e.login(t, "admin", "temporary-pass")
	require.Equal(t, http.StatusOK, r.StatusCode, "the login itself works")
	var resp api.LoginResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.True(t, resp.User.MustChangePassword)
	tok := resp.Token

	// Everything is closed except /server/info, GET /me, POST /me/password and POST /auth/logout.
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/users"},
		{http.MethodGet, "/api/v1/admin/users"},
		{http.MethodPost, "/api/v1/admin/users"},
		{http.MethodPatch, "/api/v1/admin/users/1"},
		{http.MethodPost, "/api/v1/admin/users/1/password"},
	} {
		wantError(t, e.call(t, c.method, c.path, tok, nil), apierr.PasswordChangeRequired)
	}
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/server/info", "", nil).StatusCode)
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/server/info", tok, nil).StatusCode)
	r = e.call(t, http.MethodGet, "/api/v1/me", tok, nil)
	require.Equal(t, http.StatusOK, r.StatusCode)
	var me api.User
	require.NoError(t, json.Unmarshal(r.body, &me))
	require.True(t, me.MustChangePassword)

	// A wrong old password and a short new one are validation errors, and the flag stays.
	wantError(t, e.call(t, http.MethodPost, "/api/v1/me/password", tok,
		api.ChangePasswordRequest{OldPassword: "nope-nope", NewPassword: "brand-new-pass"}), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPost, "/api/v1/me/password", tok,
		api.ChangePasswordRequest{OldPassword: "temporary-pass", NewPassword: "short"}), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodGet, "/api/v1/users", tok, nil), apierr.PasswordChangeRequired)

	r = e.call(t, http.MethodPost, "/api/v1/me/password", tok,
		api.ChangePasswordRequest{OldPassword: "temporary-pass", NewPassword: "brand-new-pass"})
	require.Equal(t, http.StatusNoContent, r.StatusCode, string(r.body))

	// The same token now works everywhere.
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/users", tok, nil).StatusCode)
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/admin/users", tok, nil).StatusCode)
	r = e.call(t, http.MethodGet, "/api/v1/me", tok, nil)
	require.NoError(t, json.Unmarshal(r.body, &me))
	require.False(t, me.MustChangePassword)
	wantError(t, e.login(t, "admin", "temporary-pass"), apierr.Unauthenticated)
	require.Equal(t, http.StatusOK, e.login(t, "admin", "brand-new-pass").StatusCode)
}

func TestLogoutIsAllowedWithATemporaryPassword(t *testing.T) {
	e := newAuthEnv(t)
	e.seed(t, "ivan", "temporary-pass", false, true)
	tok := e.token(t, "ivan", "temporary-pass")
	require.Equal(t, http.StatusNoContent, e.call(t, http.MethodPost, "/api/v1/auth/logout", tok, nil).StatusCode)
}

func TestChangePasswordRevokesTheOtherTokens(t *testing.T) {
	e := newAuthEnv(t)
	e.seed(t, "ivan", "ivan-password", false, false)
	here, elsewhere := e.token(t, "ivan", "ivan-password"), e.token(t, "ivan", "ivan-password")

	r := e.call(t, http.MethodPost, "/api/v1/me/password", here,
		api.ChangePasswordRequest{OldPassword: "ivan-password", NewPassword: "another-password"})
	require.Equal(t, http.StatusNoContent, r.StatusCode, string(r.body))
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/me", here, nil).StatusCode)
	wantError(t, e.call(t, http.MethodGet, "/api/v1/me", elsewhere, nil), apierr.TokenExpired)
}

func TestLoginLockout(t *testing.T) { // S2
	e := newAuthEnv(t)
	e.seed(t, "ivan", "ivan-password", false, false)

	for range 5 {
		wantError(t, e.login(t, "ivan", "wrong-password"), apierr.Unauthenticated)
	}
	r := e.login(t, "ivan", "ivan-password") // the sixth attempt, with the right password
	wantError(t, r, apierr.RateLimited)
	require.Equal(t, http.StatusTooManyRequests, r.StatusCode)
	require.Equal(t, "900", r.Header.Get("Retry-After"))

	e.clk.Advance(15 * time.Minute)
	require.Equal(t, http.StatusOK, e.login(t, "ivan", "ivan-password").StatusCode, "15 minutes later by the fake clock")
}

func TestPasswordResetByAdminRevokesTheTokens(t *testing.T) { // S3
	e := newAuthEnv(t)
	e.seed(t, "boss", "boss-password", true, false)
	ivan := e.seed(t, "ivan", "ivan-password", false, false)
	adminTok := e.token(t, "boss", "boss-password")
	t1, t2 := e.token(t, "ivan", "ivan-password"), e.token(t, "ivan", "ivan-password")
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/me", t1, nil).StatusCode)

	r := e.call(t, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/password", ivan.ID), adminTok,
		api.SetPasswordRequest{NewPassword: "reset-by-boss", MustChangePassword: true})
	require.Equal(t, http.StatusNoContent, r.StatusCode, string(r.body))

	for _, tok := range []string{t1, t2} {
		r := e.call(t, http.MethodGet, "/api/v1/me", tok, nil)
		wantError(t, r, apierr.TokenExpired)
		require.Equal(t, http.StatusUnauthorized, r.StatusCode)
	}
	require.Equal(t, http.StatusOK, e.call(t, http.MethodGet, "/api/v1/me", adminTok, nil).StatusCode, "the administrator's own token is not touched")

	nt := e.token(t, "ivan", "reset-by-boss")
	wantError(t, e.call(t, http.MethodGet, "/api/v1/users", nt, nil), apierr.PasswordChangeRequired)
}

func TestAdminEndpointsNeedAnAdministrator(t *testing.T) {
	e := newAuthEnv(t)
	e.seed(t, "ivan", "ivan-password", false, false)
	tok := e.token(t, "ivan", "ivan-password")
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/users"},
		{http.MethodPost, "/api/v1/admin/users"},
		{http.MethodPatch, "/api/v1/admin/users/1"},
		{http.MethodPost, "/api/v1/admin/users/1/password"},
	} {
		fe := errorOf(t, e.call(t, c.method, c.path, tok, "{}"), apierr.Forbidden)
		require.Equal(t, "admin", fe.Details["required_role"], c.path)
		wantError(t, e.call(t, c.method, c.path, "", "{}"), apierr.Unauthenticated)
	}
}

func TestUserList(t *testing.T) {
	e := newAuthEnv(t)
	boss := e.seed(t, "boss", "boss-password", true, false)
	e.seed(t, "ivan", "ivan-password", false, false)
	olga := e.seed(t, "olga", "olga-password", false, false)
	adminTok, userTok := e.token(t, "boss", "boss-password"), e.token(t, "ivan", "ivan-password")

	// Disable Olga.
	r := e.call(t, http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", olga.ID), adminTok, `{"disabled":true}`)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))

	// Any user sees the short form without the disabled.
	r = e.call(t, http.MethodGet, "/api/v1/users", userTok, nil)
	require.Equal(t, http.StatusOK, r.StatusCode)
	var short struct {
		Users []map[string]any `json:"users"`
	}
	require.NoError(t, json.Unmarshal(r.body, &short))
	require.Len(t, short.Users, 2)
	for _, u := range short.Users {
		require.Len(t, u, 3, "id, login, display_name and nothing else")
	}
	require.EqualValues(t, boss.ID, short.Users[0]["id"])

	// The administrator sees everybody in the full form.
	r = e.call(t, http.MethodGet, "/api/v1/admin/users", adminTok, nil)
	require.Equal(t, http.StatusOK, r.StatusCode)
	var full api.UsersResponse
	require.NoError(t, json.Unmarshal(r.body, &full))
	require.Len(t, full.Users, 3)
	require.True(t, full.Users[2].Disabled)
	require.NotContains(t, string(r.body), `"password`, "no password and no hash in the answer")
	require.NotContains(t, string(r.body), "argon2")
	require.Contains(t, string(r.body), `"must_change_password":false`)
}

func TestAdminCreatesAndUpdatesUsers(t *testing.T) {
	e := newAuthEnv(t)
	boss := e.seed(t, "boss", "boss-password", true, false)
	adminTok := e.token(t, "boss", "boss-password")

	r := e.call(t, http.MethodPost, "/api/v1/admin/users", adminTok, api.CreateUserRequest{
		Login: "olga", DisplayName: "Ольга", Email: "olga@studio.local", Password: "olga-password", MustChangePassword: true,
	})
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	var created api.User
	require.NoError(t, json.Unmarshal(r.body, &created))
	require.Equal(t, "olga", created.Login)
	require.True(t, created.MustChangePassword)
	require.False(t, created.IsAdmin)

	r = e.call(t, http.MethodPost, "/api/v1/admin/users", adminTok, api.CreateUserRequest{Login: "OLGA", DisplayName: "x", Password: "olga-password"})
	ae := errorOf(t, r, apierr.AlreadyExists)
	require.Equal(t, "user", ae.Details["kind"])
	wantError(t, e.call(t, http.MethodPost, "/api/v1/admin/users", adminTok, api.CreateUserRequest{Login: "bad login", DisplayName: "x", Password: "olga-password"}),
		apierr.ValidationFailed)

	path := "/api/v1/admin/users/" + strconv.FormatInt(created.ID, 10)
	r = e.call(t, http.MethodPatch, path, adminTok, `{"display_name":"Ольга С.","is_admin":true}`)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	var updated api.User
	require.NoError(t, json.Unmarshal(r.body, &updated))
	require.Equal(t, "Ольга С.", updated.DisplayName)
	require.True(t, updated.IsAdmin)
	require.Equal(t, "olga@studio.local", updated.Email, "an absent field stays")

	wantError(t, e.call(t, http.MethodPatch, "/api/v1/admin/users/9999", adminTok, `{}`), apierr.NotFound)
	wantError(t, e.call(t, http.MethodPatch, "/api/v1/admin/users/abc", adminTok, `{}`), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPatch, "/api/v1/admin/users/0", adminTok, `{}`), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", boss.ID), adminTok, `{"disabled":true}`), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/password", created.ID), adminTok, `{"new_password":"x"}`), apierr.ValidationFailed)
	wantError(t, e.call(t, http.MethodPost, "/api/v1/admin/users/9999/password", adminTok, `{"new_password":"long-enough-pass"}`), apierr.NotFound)
}

func TestDisabledUserLosesAccessAtOnce(t *testing.T) {
	e := newAuthEnv(t)
	e.seed(t, "boss", "boss-password", true, false)
	ivan := e.seed(t, "ivan", "ivan-password", false, false)
	adminTok, tok := e.token(t, "boss", "boss-password"), e.token(t, "ivan", "ivan-password")

	r := e.call(t, http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", ivan.ID), adminTok, `{"disabled":true}`)
	require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
	wantError(t, e.call(t, http.MethodGet, "/api/v1/me", tok, nil), apierr.AccountDisabled)
	wantError(t, e.login(t, "ivan", "ivan-password"), apierr.AccountDisabled)
}

func TestNoSecretsInLogs(t *testing.T) {
	// 07 §1.1: the log holds no passwords and no tokens. The plan's test also runs
	// a commit; commits do not exist yet, and T2.4 adds that part here. The requests
	// with secrets that exist today (login, change and reset of a password, a
	// user created with a password, a malformed body) are all here.
	e := newAuthEnv(t)
	e.seed(t, "boss", "boss-secret-pass", true, false)
	e.seed(t, "ivan", "ivan-secret-pass", false, true)

	var tokens []string
	wrong := e.login(t, "ivan", "wrong-secret-pass")
	require.Equal(t, http.StatusUnauthorized, wrong.StatusCode)
	e.login(t, "nobody", "unknown-secret-pass")
	bossTok := e.token(t, "boss", "boss-secret-pass")
	ivanTok := e.token(t, "ivan", "ivan-secret-pass")
	tokens = append(tokens, bossTok, ivanTok)

	e.call(t, http.MethodGet, "/api/v1/me", ivanTok, nil)
	e.call(t, http.MethodGet, "/api/v1/users", ivanTok, nil) // PASSWORD_CHANGE_REQUIRED
	e.call(t, http.MethodPost, "/api/v1/me/password", ivanTok,
		api.ChangePasswordRequest{OldPassword: "ivan-secret-pass", NewPassword: "ivan-new-secret"})
	e.call(t, http.MethodPost, "/api/v1/me/password", ivanTok,
		api.ChangePasswordRequest{OldPassword: "bad-old-secret", NewPassword: "ivan-newer-secret"})
	r := e.call(t, http.MethodPost, "/api/v1/admin/users", bossTok,
		api.CreateUserRequest{Login: "olga", DisplayName: "Ольга", Password: "olga-secret-pass"})
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	r = e.call(t, http.MethodPost, "/api/v1/admin/users/1/password", bossTok, api.SetPasswordRequest{NewPassword: "boss-reset-secret"})
	require.Equal(t, http.StatusNoContent, r.StatusCode, string(r.body))
	e.call(t, http.MethodGet, "/api/v1/me", "avcs_not-a-real-token-xyz", nil)
	e.call(t, http.MethodPost, "/api/v1/auth/logout", ivanTok, nil)

	// A request that breaks inside: its error is logged, and must not carry the body.
	e.call(t, http.MethodPost, "/api/v1/auth/login", "", `{"login":"ivan","password":"broken-json-secret`)
	tokens = append(tokens, "avcs_not-a-real-token-xyz")

	out := e.logs.String()
	require.NotEmpty(t, out)
	require.Contains(t, out, `"msg":"request"`, "the log is not empty: the requests are logged")
	secrets := append([]string{
		"boss-secret-pass", "ivan-secret-pass", "wrong-secret-pass", "unknown-secret-pass", "ivan-new-secret",
		"bad-old-secret", "ivan-newer-secret", "olga-secret-pass", "boss-reset-secret", "broken-json-secret",
	}, tokens...)
	for _, tok := range tokens[:2] {
		// The hash of a token is the key of the database, not for the log either.
		secrets = append(secrets, fmt.Sprintf("%x", auth.HashToken(tok)))
	}
	for _, s := range secrets {
		require.NotContains(t, out, s)
	}
	require.NotContains(t, strings.ToLower(out), "authorization")
	require.NotContains(t, out, "argon2id", "password hashes stay in the database")
}
