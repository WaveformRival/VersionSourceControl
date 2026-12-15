package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/internal/server/httpapi"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

// syncBuffer is a log sink that several goroutines can write.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// lines returns the log records as maps.
func (b *syncBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if l == "" {
			continue
		}
		m := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(l), &m), l)
		out = append(out, m)
	}
	return out
}

// find waits for a log record with the message and the request id.
func (b *syncBuffer) find(t *testing.T, msg, requestID string) map[string]any {
	t.Helper()
	var found map[string]any
	require.Eventually(t, func() bool {
		for _, m := range b.lines(t) {
			if m["msg"] == msg && m["request_id"] == requestID {
				found = m
				return true
			}
		}
		return false
	}, 5*time.Second, time.Millisecond, "no log record %q for request %s in:\n%s", msg, requestID, b.String())
	return found
}

// fakeAuth knows a few tokens and counts its calls.
type fakeAuth struct{ calls atomic.Int32 }

func (f *fakeAuth) Authenticate(_ context.Context, token string) (*httpapi.Principal, error) {
	f.calls.Add(1)
	switch token {
	case "avcs_good":
		return &httpapi.Principal{UserID: 7}, nil
	case "avcs_admin":
		return &httpapi.Principal{UserID: 1, IsAdmin: true}, nil
	case "avcs_expired":
		return nil, apierr.NewTokenExpired()
	case "avcs_disabled":
		return nil, apierr.NewAccountDisabled()
	case "avcs_broken":
		return nil, errors.New("database is on fire")
	case "avcs_nobody":
		return nil, nil
	}
	return nil, apierr.NewUnauthenticated()
}

type env struct {
	srv  *httpapi.Server
	ts   *httptest.Server
	logs *syncBuffer
	clk  *clock.Fake
	auth *fakeAuth
	cfg  *config.Config
}

func testConfig() *config.Config {
	cfg := config.Default()
	cfg.Server.MinClientVersion = "1.2.0"
	cfg.Server.Name = "Тестовая студия"
	return &cfg
}

func newDeps(cfg *config.Config, logs *syncBuffer, clk clock.Clock, auth httpapi.Authenticator) httpapi.Deps {
	return httpapi.Deps{
		Logger: slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Clock:  clk, Config: cfg, ServerID: "11111111-2222-3333-4444-555555555555", Version: "1.0.0-test", Auth: auth,
	}
}

func newEnv(t *testing.T, mutate ...func(*config.Config)) *env {
	t.Helper()
	cfg := testConfig()
	for _, m := range mutate {
		m(cfg)
	}
	e := &env{logs: &syncBuffer{}, clk: clock.NewFake(t0), auth: &fakeAuth{}, cfg: cfg}
	srv, err := httpapi.New(newDeps(cfg, e.logs, e.clk, e.auth))
	require.NoError(t, err)
	e.srv = srv
	e.routes(t)
	e.ts = httptest.NewServer(srv)
	t.Cleanup(e.ts.Close)
	return e
}

func (e *env) routes(t *testing.T) {
	t.Helper()
	handle := func(pattern string, o httpapi.Opts, h httpapi.Handler) {
		require.NoError(t, e.srv.Handle(pattern, o, h))
	}
	ok := func(w http.ResponseWriter, _ *http.Request) error {
		return httpapi.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
	handle("GET /t/public", httpapi.Opts{Public: true}, ok)
	handle("GET /t/private", httpapi.Opts{}, func(w http.ResponseWriter, r *http.Request) error {
		p, found := httpapi.PrincipalFrom(r.Context())
		if !found {
			return errors.New("no principal in the context")
		}
		return httpapi.WriteJSON(w, http.StatusOK, map[string]any{"user_id": p.UserID, "is_admin": p.IsAdmin})
	})
	handle("GET /t/panic", httpapi.Opts{Public: true}, func(http.ResponseWriter, *http.Request) error {
		panic("secret-boom: password=hunter2")
	})
	handle("GET /t/panic-after-write", httpapi.Opts{Public: true}, func(w http.ResponseWriter, _ *http.Request) error {
		_, _ = w.Write([]byte("partial"))
		http.NewResponseController(w).Flush() //nolint:errcheck // a test route: the panic follows anyway
		panic("late boom")
	})
	handle("GET /t/abort", httpapi.Opts{Public: true}, func(http.ResponseWriter, *http.Request) error {
		panic(http.ErrAbortHandler)
	})
	handle("GET /t/not-found", httpapi.Opts{Public: true}, func(http.ResponseWriter, *http.Request) error {
		return apierr.NewNotFound("repo")
	})
	handle("GET /t/wrapped", httpapi.Opts{Public: true}, func(http.ResponseWriter, *http.Request) error {
		return fmt.Errorf("load the repo: %w", apierr.NewAlreadyExists("branch"))
	})
	handle("GET /t/rate", httpapi.Opts{Public: true}, func(http.ResponseWriter, *http.Request) error {
		return apierr.NewRateLimited(15 * time.Minute)
	})
	handle("GET /t/plain-error", httpapi.Opts{Public: true}, func(http.ResponseWriter, *http.Request) error {
		return errors.New("connect to db with password=hunter2 failed")
	})
	handle("POST /t/echo", httpapi.Opts{Public: true}, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Name string `json:"name"`
			N    int    `json:"n"`
		}
		if err := httpapi.DecodeJSON(r, &in); err != nil {
			return err
		}
		return httpapi.WriteJSON(w, http.StatusOK, in)
	})
	count := func(w http.ResponseWriter, r *http.Request) error {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			return err
		}
		return httpapi.WriteJSON(w, http.StatusOK, map[string]int64{"bytes": n})
	}
	handle("POST /t/count", httpapi.Opts{Public: true}, count)
	handle("POST /t/small", httpapi.Opts{Public: true, BodyLimit: 100}, count)
	handle("POST /t/nolimit", httpapi.Opts{Public: true, BodyLimit: -1}, count)
}

type reply struct {
	*http.Response
	body []byte
}

func (e *env) do(t *testing.T, method, path string, header map[string]string, body io.Reader) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, e.ts.URL+path, body)
	require.NoError(t, err)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := e.ts.Client().Do(req)
	require.NoError(t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return reply{Response: resp, body: data}
}

func (e *env) get(t *testing.T, path string, header map[string]string) reply {
	t.Helper()
	return e.do(t, http.MethodGet, path, header, nil)
}

// apiError decodes the error body of a reply.
func apiError(t *testing.T, r reply) *apierr.Error {
	t.Helper()
	require.Equal(t, "application/json; charset=utf-8", r.Header.Get("Content-Type"))
	var resp apierr.Response
	require.NoError(t, json.Unmarshal(r.body, &resp), string(r.body))
	require.NotNil(t, resp.Error, string(r.body))
	require.Equal(t, resp.Error.Status(), r.StatusCode, "the status follows the code")
	return resp.Error
}

func TestHealthz(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/healthz", nil)
	require.Equal(t, 200, r.StatusCode)
	require.Equal(t, "ok", string(r.body))
	require.Equal(t, "text/plain; charset=utf-8", r.Header.Get("Content-Type"))
}

func TestServerInfo(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/api/v1/server/info", nil)
	require.Equal(t, 200, r.StatusCode)
	var info api.ServerInfo
	require.NoError(t, json.Unmarshal(r.body, &info))
	require.Equal(t, api.ServerInfo{
		Product: "AVCS", Version: "1.0.0-test", APIVersion: 1, MinClientVersion: "1.2.0",
		ServerID: "11111111-2222-3333-4444-555555555555", ServerName: "Тестовая студия", Time: t0,
	}, info)

	// The keys of 03 §4, exactly.
	var keys map[string]any
	require.NoError(t, json.Unmarshal(r.body, &keys))
	require.Len(t, keys, 7)
	for _, k := range []string{"product", "version", "api_version", "min_client_version", "server_id", "server_name", "time"} {
		require.Contains(t, keys, k)
	}

	e.clk.Advance(time.Hour)
	require.NoError(t, json.Unmarshal(e.get(t, "/api/v1/server/info", nil).body, &info))
	require.Equal(t, t0.Add(time.Hour), info.Time, "the time comes from the clock")
}

func TestHealthAndInfoNeedNeitherTokenNorCurrentClient(t *testing.T) {
	e := newEnv(t)
	old := map[string]string{api.HeaderClient: "avcs-agent/0.0.1 windows"}
	require.Equal(t, 200, e.get(t, "/healthz", old).StatusCode)
	require.Equal(t, 200, e.get(t, "/api/v1/server/info", old).StatusCode,
		"an old client must be able to read min_client_version")
}

func TestUnknownRouteIsAJSON404(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/nope"}, {"GET", "/api/v1/nothing"}, {"POST", "/healthz"}, {"DELETE", "/api/v1/server/info"}, {"GET", "/"},
	} {
		r := e.do(t, c.method, c.path, nil, nil)
		require.Equal(t, 404, r.StatusCode, c.method+" "+c.path)
		ae := apiError(t, r)
		require.Equal(t, apierr.NotFound, ae.Code)
		require.Equal(t, "route", ae.Details["kind"])
		require.NotEmpty(t, r.Header.Get(api.HeaderRequestID))
	}
}

func TestEveryResponseHasARequestID(t *testing.T) {
	e := newEnv(t)
	good := map[string]string{"Authorization": "Bearer avcs_good"}
	old := map[string]string{api.HeaderClient: "avcs-agent/1.0.0 windows"}
	for _, c := range []struct {
		name, method, path string
		header             map[string]string
		want               int
	}{
		{"ok", "GET", "/healthz", nil, 200},
		{"json ok", "GET", "/t/public", nil, 200},
		{"private ok", "GET", "/t/private", good, 200},
		{"404", "GET", "/missing", nil, 404},
		{"401", "GET", "/t/private", nil, 401},
		{"426", "GET", "/t/public", old, 426},
		{"500 panic", "GET", "/t/panic", nil, 500},
		{"500 plain error", "GET", "/t/plain-error", nil, 500},
		{"api error", "GET", "/t/not-found", nil, 404},
		{"429", "GET", "/t/rate", nil, 429},
		{"400 body", "POST", "/t/echo", nil, 400},
		{"413", "POST", "/t/small", nil, 413},
	} {
		t.Run(c.name, func(t *testing.T) {
			var body io.Reader
			if c.method == "POST" {
				body = strings.NewReader(strings.Repeat("x", 500))
				if c.want == 400 {
					body = strings.NewReader("{")
				}
			}
			r := e.do(t, c.method, c.path, c.header, body)
			require.Equal(t, c.want, r.StatusCode)
			_, err := uuid.Parse(r.Header.Get(api.HeaderRequestID))
			require.NoError(t, err, "a generated id is a UUID")
		})
	}

	e.srv.SetDraining(true)
	r := e.get(t, "/healthz", nil)
	require.Equal(t, 503, r.StatusCode)
	require.NotEmpty(t, r.Header.Get(api.HeaderRequestID), "also while the server stops")
}

func TestRequestIDOfTheClientIsKept(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/t/public", map[string]string{api.HeaderRequestID: "my-request_1.2"})
	require.Equal(t, "my-request_1.2", r.Header.Get(api.HeaderRequestID))

	// The id of the client is what the log and the INTERNAL error carry.
	r = e.get(t, "/t/panic", map[string]string{api.HeaderRequestID: "trace-42"})
	require.Equal(t, "trace-42", r.Header.Get(api.HeaderRequestID))
	require.Equal(t, "trace-42", apiError(t, r).Details["request_id"])
	e.logs.find(t, "request", "trace-42")
}

func TestUnusableRequestIDIsReplaced(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []string{"has space", "кириллица", strings.Repeat("a", 129), "a/b", "<script>"} {
		r := e.get(t, "/t/public", map[string]string{api.HeaderRequestID: bad})
		got := r.Header.Get(api.HeaderRequestID)
		require.NotEqual(t, bad, got, bad)
		_, err := uuid.Parse(got)
		require.NoError(t, err, "replaced by a UUID: %q", bad)
	}
	r := e.get(t, "/t/public", map[string]string{api.HeaderRequestID: strings.Repeat("a", 128)})
	require.Equal(t, strings.Repeat("a", 128), r.Header.Get(api.HeaderRequestID), "128 characters are allowed")
}

func TestGeneratedRequestIDsAreUnique(t *testing.T) {
	e := newEnv(t)
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		id := e.get(t, "/healthz", nil).Header.Get(api.HeaderRequestID)
		require.False(t, seen[id])
		seen[id] = true
	}
}

func TestOldClientGets426(t *testing.T) {
	e := newEnv(t) // min_client_version = 1.2.0
	for _, h := range []string{
		"avcs-agent/1.0.0 windows", "avcs-agent/1.1.9 windows", "avcs-agent/0.9.9", "avcs-agent/1.1.99-beta", "avcs-agent/0.0.0-dev",
	} {
		r := e.get(t, "/t/public", map[string]string{api.HeaderClient: h})
		require.Equal(t, 426, r.StatusCode, h)
		ae := apiError(t, r)
		require.Equal(t, apierr.ClientTooOld, ae.Code, h)
		require.Equal(t, "1.2.0", ae.Details["min_client_version"], h)
		require.NotEmpty(t, ae.Message)
	}
}

func TestCurrentClientIsAccepted(t *testing.T) {
	e := newEnv(t)
	for _, h := range []string{
		"avcs-agent/1.2.0 windows", "avcs-agent/1.2.0", "avcs-agent/1.2.1 windows", "avcs-agent/1.10.0 windows",
		"avcs-agent/2.0.0 windows", "avcs-agent/1.2.0-dev windows", "avcs-agent/1.2.0+build5", "avcs-plugin/9.0.0 windows",
		"", // not an agent: a monitor, curl
	} {
		r := e.get(t, "/t/public", map[string]string{api.HeaderClient: h})
		require.Equal(t, 200, r.StatusCode, "%q: %s", h, r.body)
	}

	// 1.9.0 against 1.10.0: numbers are compared as numbers, not as text.
	e2 := newEnv(t, func(c *config.Config) { c.Server.MinClientVersion = "1.10.0" })
	require.Equal(t, 426, e2.get(t, "/t/public", map[string]string{api.HeaderClient: "avcs-agent/1.9.0"}).StatusCode)
	require.Equal(t, 200, e2.get(t, "/t/public", map[string]string{api.HeaderClient: "avcs-agent/1.10.0"}).StatusCode)
}

func TestUnreadableClientHeaderIs400(t *testing.T) {
	e := newEnv(t)
	for _, h := range []string{"hello", "avcs-agent", "avcs-agent/1.2", "avcs-agent/x.y.z", "avcs-agent/99999999999.0.0", "/1.2.3", "avcs-agent/ 1.2.3"} {
		r := e.get(t, "/t/public", map[string]string{api.HeaderClient: h})
		require.Equal(t, 400, r.StatusCode, h)
		ae := apiError(t, r)
		require.Equal(t, apierr.ValidationFailed, ae.Code)
		require.Equal(t, api.HeaderClient, ae.Details["field"])
	}
}

func TestVersionIsCheckedBeforeAuthentication(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/t/private", map[string]string{api.HeaderClient: "avcs-agent/1.0.0"})
	require.Equal(t, 426, r.StatusCode, "an old client learns it first, with or without a token")
	require.Zero(t, e.auth.calls.Load(), "the token is not even looked at")
}

func TestAuthentication(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name   string
		header string
		want   apierr.Code
	}{
		{"no header", "", apierr.Unauthenticated},
		{"basic scheme", "Basic dXNlcjpwYXNz", apierr.Unauthenticated},
		{"no token", "Bearer", apierr.Unauthenticated},
		{"empty token", "Bearer ", apierr.Unauthenticated},
		{"wrong prefix", "Bearer secret_good", apierr.Unauthenticated},
		{"unknown token", "Bearer avcs_unknown", apierr.Unauthenticated},
		{"expired", "Bearer avcs_expired", apierr.TokenExpired},
		{"disabled", "Bearer avcs_disabled", apierr.AccountDisabled},
		{"too long", "Bearer avcs_" + strings.Repeat("a", 300), apierr.Unauthenticated},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := map[string]string{}
			if c.header != "" {
				h["Authorization"] = c.header
			}
			r := e.get(t, "/t/private", h)
			require.Equal(t, c.want.Status(), r.StatusCode)
			require.Equal(t, c.want, apiError(t, r).Code)
		})
	}

	t.Run("the token is checked by the authenticator", func(t *testing.T) {
		r := e.get(t, "/t/private", map[string]string{"Authorization": "Bearer avcs_good"})
		require.Equal(t, 200, r.StatusCode)
		require.JSONEq(t, `{"user_id":7,"is_admin":false}`, string(r.body))
		r = e.get(t, "/t/private", map[string]string{"Authorization": "bearer avcs_admin"})
		require.Equal(t, 200, r.StatusCode, "the scheme is case-insensitive")
		require.JSONEq(t, `{"user_id":1,"is_admin":true}`, string(r.body))
	})

	t.Run("a token that is malformed never reaches the authenticator", func(t *testing.T) {
		before := e.auth.calls.Load()
		e.get(t, "/t/private", map[string]string{"Authorization": "Bearer nonsense"})
		e.get(t, "/t/private", nil)
		require.Equal(t, before, e.auth.calls.Load())
	})

	t.Run("a failing authenticator is a 500 that tells nothing", func(t *testing.T) {
		r := e.get(t, "/t/private", map[string]string{"Authorization": "Bearer avcs_broken"})
		require.Equal(t, 500, r.StatusCode)
		require.Equal(t, apierr.Internal, apiError(t, r).Code)
		require.NotContains(t, string(r.body), "fire")
	})

	t.Run("an authenticator without a principal is a 500, not a pass", func(t *testing.T) {
		r := e.get(t, "/t/private", map[string]string{"Authorization": "Bearer avcs_nobody"})
		require.Equal(t, 500, r.StatusCode)
	})

	t.Run("public routes need no token and ignore a bad one", func(t *testing.T) {
		require.Equal(t, 200, e.get(t, "/t/public", nil).StatusCode)
		require.Equal(t, 200, e.get(t, "/t/public", map[string]string{"Authorization": "Bearer avcs_expired"}).StatusCode)
	})
}

func TestServerWithoutAnAuthenticatorRejectsEveryToken(t *testing.T) {
	cfg := testConfig()
	logs := &syncBuffer{}
	srv, err := httpapi.New(newDeps(cfg, logs, clock.NewFake(t0), nil))
	require.NoError(t, err)
	require.NoError(t, srv.Handle("GET /t/private", httpapi.Opts{}, func(http.ResponseWriter, *http.Request) error { return nil }))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/t/private", nil)
	req.Header.Set("Authorization", "Bearer avcs_good")
	srv.ServeHTTP(rec, req)
	require.Equal(t, 401, rec.Code)
}

func TestPanicBecomes500InternalWithTheRequestID(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/t/panic", nil)
	require.Equal(t, 500, r.StatusCode)
	ae := apiError(t, r)
	require.Equal(t, apierr.Internal, ae.Code)
	id := r.Header.Get(api.HeaderRequestID)
	require.NotEmpty(t, id)
	require.Equal(t, id, ae.Details["request_id"], "the user can quote the id to the administrator")
	require.NotContains(t, string(r.body), "secret-boom", "the details of a panic are only in the log")
	require.NotContains(t, string(r.body), "hunter2")
	require.NotContains(t, string(r.body), "goroutine")

	rec := e.logs.find(t, "panic in a handler", id)
	require.Equal(t, "ERROR", rec["level"])
	require.Contains(t, rec["panic"], "secret-boom")
	require.Contains(t, rec["stack"], "httpapi_test", "the stack points at the handler")

	// The server goes on.
	require.Equal(t, 200, e.get(t, "/healthz", nil).StatusCode)
	require.Equal(t, 500, e.get(t, "/t/panic", nil).StatusCode)
}

func TestPanicIsLoggedAsAFailedRequest(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/t/panic", nil)
	line := e.logs.find(t, "request", r.Header.Get(api.HeaderRequestID))
	require.EqualValues(t, 500, line["status"])
	require.Equal(t, "ERROR", line["level"])
}

func TestPanicAfterTheResponseStartedBreaksTheConnection(t *testing.T) {
	e := newEnv(t)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, e.ts.URL+"/t/panic-after-write", nil)
	require.NoError(t, err)
	resp, err := e.ts.Client().Do(req)
	require.NoError(t, err, "the headers had already gone out")
	id := resp.Header.Get(api.HeaderRequestID)
	_, err = io.ReadAll(resp.Body)
	require.Error(t, err, "the client must see that the body is not complete")
	require.NoError(t, resp.Body.Close())
	e.logs.find(t, "panic in a handler", id)
}

func TestAbortHandlerPanicIsNotAnError(t *testing.T) {
	e := newEnv(t)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, e.ts.URL+"/t/abort", nil)
	require.NoError(t, err)
	resp, err := e.ts.Client().Do(req)
	if err == nil {
		_ = resp.Body.Close() // the connection must have been cut; this is only to not leak if it was not
	}
	require.Error(t, err)
	require.NotContains(t, e.logs.String(), "panic in a handler", "http.ErrAbortHandler is a deliberate cut")
	require.Equal(t, 200, e.get(t, "/healthz", nil).StatusCode)
}

func TestErrorsAreWrittenAsInThePlan(t *testing.T) {
	e := newEnv(t)

	r := e.get(t, "/t/not-found", nil)
	ae := apiError(t, r)
	require.Equal(t, apierr.NotFound, ae.Code)
	require.Equal(t, "repo", ae.Details["kind"])
	require.Equal(t, apierr.NotFound.DefaultMessage(), ae.Message)

	// An error wrapped by the handler is still the same API error.
	r = e.get(t, "/t/wrapped", nil)
	require.Equal(t, 409, r.StatusCode)
	require.Equal(t, apierr.AlreadyExists, apiError(t, r).Code)

	// details is {} and not null when there is nothing to say.
	var raw map[string]map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(e.get(t, "/t/rate", nil).body, &raw))
	require.JSONEq(t, `{}`, string(raw["error"]["details"]))
}

func TestRateLimitedHasRetryAfter(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/t/rate", nil)
	require.Equal(t, 429, r.StatusCode)
	require.Equal(t, "900", r.Header.Get("Retry-After"))
	require.Equal(t, apierr.RateLimited, apiError(t, r).Code)
}

func TestUnknownErrorIs500AndNothingLeaks(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/t/plain-error", nil)
	require.Equal(t, 500, r.StatusCode)
	ae := apiError(t, r)
	require.Equal(t, apierr.Internal, ae.Code)
	id := r.Header.Get(api.HeaderRequestID)
	require.Equal(t, id, ae.Details["request_id"])
	require.NotContains(t, string(r.body), "hunter2")

	rec := e.logs.find(t, "handler failed", id)
	require.Contains(t, rec["error"], "connect to db", "the cause is in the log")
}

func TestRequestLogLine(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/t/private?secret=query-secret-value", map[string]string{
		"Authorization": "Bearer avcs_good", api.HeaderRequestID: "log-1", "Cookie": "session=cookie-secret",
	})
	require.Equal(t, 200, r.StatusCode)
	line := e.logs.find(t, "request", "log-1")
	require.Equal(t, "INFO", line["level"])
	require.Equal(t, "GET", line["method"])
	require.Equal(t, "/t/private", line["path"], "the path without the query")
	require.EqualValues(t, 200, line["status"])
	require.EqualValues(t, len(r.body), line["bytes"])
	require.EqualValues(t, 7, line["user_id"], "who made the request")
	require.Equal(t, "127.0.0.1", line["remote"], "the address without the port")
	require.Contains(t, line, "duration_ms")

	for _, secret := range []string{"avcs_good", "query-secret-value", "cookie-secret", "Bearer"} {
		require.NotContains(t, e.logs.String(), secret, "no secret in the log")
	}

	// A failed request and a request of nobody.
	r = e.get(t, "/t/not-found", map[string]string{api.HeaderRequestID: "log-2"})
	line = e.logs.find(t, "request", "log-2")
	require.EqualValues(t, 404, line["status"])
	require.NotContains(t, line, "user_id")
	require.Equal(t, "INFO", line["level"], "a 4xx is the business of the client, not an error of the server")
}

func TestHealthCheckIsLoggedQuietly(t *testing.T) {
	e := newEnv(t)
	r := e.get(t, "/healthz", map[string]string{api.HeaderRequestID: "hc-1"})
	require.Equal(t, 200, r.StatusCode)
	require.Equal(t, "DEBUG", e.logs.find(t, "request", "hc-1")["level"])
}

func TestDurationUsesTheClock(t *testing.T) {
	cfg := testConfig()
	logs := &syncBuffer{}
	clk := clock.NewFake(t0)
	srv, err := httpapi.New(newDeps(cfg, logs, clk, nil))
	require.NoError(t, err)
	require.NoError(t, srv.Handle("GET /t/slow", httpapi.Opts{Public: true}, func(w http.ResponseWriter, _ *http.Request) error {
		clk.Advance(1500 * time.Millisecond)
		_, err := w.Write([]byte("x"))
		return err
	}))
	req := httptest.NewRequest(http.MethodGet, "/t/slow", nil)
	req.Header.Set(api.HeaderRequestID, "dur-1")
	srv.ServeHTTP(httptest.NewRecorder(), req)
	require.EqualValues(t, 1500, logs.find(t, "request", "dur-1")["duration_ms"])
}

func TestStoppingServerAnswers503(t *testing.T) {
	e := newEnv(t)
	e.srv.SetDraining(true)
	r := e.get(t, "/t/public", nil)
	require.Equal(t, 503, r.StatusCode)
	require.Equal(t, apierr.Unavailable, apiError(t, r).Code)
	require.True(t, r.Close, "the connection is closed after the answer")
	e.srv.SetDraining(false)
	require.Equal(t, 200, e.get(t, "/t/public", nil).StatusCode)
}

func TestBodyLimitOfARoute(t *testing.T) {
	e := newEnv(t)

	// 100 bytes is the limit of /t/small.
	r := e.do(t, "POST", "/t/small", nil, strings.NewReader(strings.Repeat("x", 100)))
	require.Equal(t, 200, r.StatusCode, "exactly the limit passes")
	require.JSONEq(t, `{"bytes":100}`, string(r.body))

	r = e.do(t, "POST", "/t/small", nil, strings.NewReader(strings.Repeat("x", 101)))
	require.Equal(t, 413, r.StatusCode)
	ae := apiError(t, r)
	require.Equal(t, apierr.PayloadTooLarge, ae.Code)
	require.EqualValues(t, 100, ae.Details["limit_bytes"])

	// The body of unknown length is cut while it is read.
	r = e.do(t, "POST", "/t/small", nil, io.NopCloser(strings.NewReader(strings.Repeat("x", 5000))))
	require.Equal(t, 413, r.StatusCode)
	require.EqualValues(t, 100, apiError(t, r).Details["limit_bytes"])

	// A route may have no limit at all.
	r = e.do(t, "POST", "/t/nolimit", nil, strings.NewReader(strings.Repeat("x", 3<<20)))
	require.Equal(t, 200, r.StatusCode)
	require.JSONEq(t, fmt.Sprintf(`{"bytes":%d}`, 3<<20), string(r.body))
}

// post calls the server without a network, so that a body larger than the
// limit is not a race between the answer and the upload.
func post(srv *httpapi.Server, path string, body io.Reader, contentLength int64) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.ContentLength = contentLength
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestDefaultBodyLimitIsMaxJSONBodyMB(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Limits.MaxJSONBodyMB = 1 })
	limit := int64(1 << 20)

	rec := post(e.srv, "/t/count", bytes.NewReader(make([]byte, limit)), limit)
	require.Equal(t, 200, rec.Code)
	require.JSONEq(t, fmt.Sprintf(`{"bytes":%d}`, limit), rec.Body.String())

	// Content-Length says it at once, without reading.
	rec = post(e.srv, "/t/count", bytes.NewReader(make([]byte, limit+1)), limit+1)
	require.Equal(t, 413, rec.Code)
	var resp apierr.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, apierr.PayloadTooLarge, resp.Error.Code)
	require.EqualValues(t, limit, resp.Error.Details["limit_bytes"])

	// Without Content-Length (chunked) the limit is found while reading.
	rec = post(e.srv, "/t/count", io.NopCloser(bytes.NewReader(make([]byte, limit+1))), -1)
	require.Equal(t, 413, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.EqualValues(t, limit, resp.Error.Details["limit_bytes"])
}

func TestDecodeJSON(t *testing.T) {
	e := newEnv(t)
	echo := func(body string) reply {
		return e.do(t, "POST", "/t/echo", nil, strings.NewReader(body))
	}

	r := echo(`{"name":"Вилла","n":5}`)
	require.Equal(t, 200, r.StatusCode)
	require.JSONEq(t, `{"name":"Вилла","n":5}`, string(r.body))

	require.Equal(t, 200, echo(`{"name":"a","unknown_field":1}`).StatusCode, "new fields of a newer client are ignored")
	require.Equal(t, 200, echo("{\"name\":\"a\"}\n").StatusCode, "a trailing newline is fine")

	for _, c := range []struct{ name, body, field string }{
		{"empty", ``, "body"},
		{"truncated", `{"name":`, "body"},
		{"syntax", `{name: 1}`, "body"},
		{"wrong type", `{"name":"a","n":"five"}`, "n"},
		{"wrong type of the whole", `[1,2]`, "body"},
		{"trailing data", `{"name":"a"} {"name":"b"}`, "body"},
		{"trailing garbage", `{"name":"a"} xyz`, "body"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := echo(c.body)
			require.Equal(t, 400, r.StatusCode, string(r.body))
			ae := apiError(t, r)
			require.Equal(t, apierr.ValidationFailed, ae.Code)
			require.Equal(t, c.field, ae.Details["field"])
			require.NotEmpty(t, ae.Details["reason"])
		})
	}
}

func TestHandleRejectsBadPatternsWithoutPanicking(t *testing.T) {
	e := newEnv(t)
	h := func(http.ResponseWriter, *http.Request) error { return nil }
	require.Error(t, e.srv.Handle("GET /t/public", httpapi.Opts{}, h), "a pattern that is taken")
	require.Error(t, e.srv.Handle("GET /t/{a", httpapi.Opts{}, h), "a broken wildcard")
	require.Error(t, e.srv.Handle("", httpapi.Opts{}, h))
	require.NoError(t, e.srv.Handle("GET /t/new/{id}", httpapi.Opts{Public: true}, h))
}

func TestNewChecksItsDependencies(t *testing.T) {
	good := newDeps(testConfig(), &syncBuffer{}, clock.NewFake(t0), nil)
	for name, mutate := range map[string]func(*httpapi.Deps){
		"logger": func(d *httpapi.Deps) { d.Logger = nil },
		"clock":  func(d *httpapi.Deps) { d.Clock = nil },
		"config": func(d *httpapi.Deps) { d.Config = nil },
	} {
		d := good
		mutate(&d)
		_, err := httpapi.New(d)
		require.Error(t, err, name)
		require.Contains(t, err.Error(), "Deps.", name)
	}
	_, err := httpapi.New(good)
	require.NoError(t, err)
}

func TestPathValuesAreDecoded(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.srv.Handle("GET /t/branch/{branch}", httpapi.Opts{Public: true},
		func(w http.ResponseWriter, r *http.Request) error {
			return httpapi.WriteJSON(w, 200, map[string]string{"branch": r.PathValue("branch")})
		}))
	r := e.get(t, "/t/branch/feature%2Fnew%20look", nil)
	require.Equal(t, 200, r.StatusCode)
	require.JSONEq(t, `{"branch":"feature/new look"}`, string(r.body))
}
