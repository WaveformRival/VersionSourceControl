//go:build windows && integration

package servers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/app"
	"avcs/internal/agent/config"
	"avcs/internal/agent/creds"
	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/servers"
	"avcs/internal/agent/store"
	"avcs/internal/clock"
	"avcs/internal/testutil"
	"avcs/pkg/agentclient"
	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

type testAgent struct {
	cfg    *config.Config
	creds  *creds.Memory
	stop   context.CancelFunc
	done   chan error
	client *agentclient.Client
}

func startAgent(t *testing.T, home string, mem *creds.Memory) *testAgent {
	t.Helper()
	pipe := `\\.\pipe\avcs-test-` + uuid.NewString()
	cfg, err := config.Load(config.Env{Getenv: func(k string) string {
		return map[string]string{rpcproto.EnvAgentHome: home, rpcproto.EnvPipeName: pipe, rpcproto.EnvCredsStorage: "memory"}[k]
	}})
	require.NoError(t, err)
	a := &testAgent{cfg: cfg, creds: mem, done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	a.stop = cancel
	ready := make(chan struct{})
	go func() {
		a.done <- app.Run(ctx, app.Options{
			Config: cfg, Version: "1.0.0", Creds: mem,
			Servers: servers.Tuning{
				RetryPauses: []time.Duration{10 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 500 * time.Millisecond},
				MinBackoff:  50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
			},
			Ready: func(rpcproto.Endpoint) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-a.done:
		t.Fatalf("the agent did not start: %v", err)
	}
	t.Cleanup(func() { a.shutdown(t) })
	a.client, err = agentclient.Dial(t.Context(), pipe)
	require.NoError(t, err)
	require.NoError(t, a.call(t, rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: rpcproto.ClientDesktop, ClientVersion: "1"}, nil))
	return a
}

func (a *testAgent) shutdown(t *testing.T) {
	t.Helper()
	if a.stop == nil {
		return
	}
	a.stop()
	a.stop = nil
	_ = a.client.Close() // the agent may have closed it
	select {
	case err := <-a.done:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("the agent did not stop")
	}
}

func (a *testAgent) call(t *testing.T, method string, params, out any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	return a.client.Call(ctx, method, params, out, nil)
}

func (a *testAgent) server(t *testing.T, url string) rpcproto.AuthServer {
	t.Helper()
	var res rpcproto.AuthServersResult
	require.NoError(t, a.call(t, rpcproto.MethodAuthServers, rpcproto.Empty{}, &res))
	for _, s := range res.Servers {
		if s.URL == url {
			return s
		}
	}
	return rpcproto.AuthServer{}
}

func (a *testAgent) waitState(t *testing.T, url string, want rpcproto.Connection) {
	t.Helper()
	require.Eventually(t, func() bool { return a.server(t, url).State == want }, 20*time.Second, 50*time.Millisecond, "state %s", want)
}

// nextServerEvent reads events until a server event of the type arrives.
func nextServerEvent(t *testing.T, ch <-chan agentclient.Event, typ string) api.Event {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case e, open := <-ch:
			require.True(t, open, "the event connection closed")
			if e.Name != rpcproto.EventServerEvent {
				continue
			}
			var se rpcproto.ServerEvent
			require.NoError(t, e.Decode(&se))
			if se.Event.Type == typ {
				return se.Event
			}
		case <-deadline:
			t.Fatalf("no %s event", typ)
		}
	}
}

// The acceptance of T3.2: trust on first use, login, retries through a broken
// connection, the event stream that reconnects, a replaced certificate.
func TestServerConnection(t *testing.T) {
	srv := testutil.StartServer(t)
	user := srv.CreateUser(t, "ivan", false)
	srv.CreateRepo(t, "villa")
	proxy := testutil.NewFlakyProxy(t, srv.Addr)
	url := "https://" + proxy.Addr()

	home := t.TempDir()
	mem := creds.NewMemory()
	a := startAgent(t, home, mem)
	params := rpcproto.ServerParams{ServerURL: url}

	// probe -> not trusted -> login refused -> trust -> login
	var probe rpcproto.AuthProbeResult
	require.NoError(t, a.call(t, rpcproto.MethodAuthProbe, params, &probe))
	require.False(t, probe.Cert.Trusted)
	require.Equal(t, srv.Pin, serverclient.NormalizeFingerprint(probe.Cert.Fingerprint))
	require.NotEmpty(t, probe.ServerInfo.ServerID)

	login := rpcproto.AuthLoginParams{ServerURL: url, Login: "admin", Password: testutil.TestPassword}
	err := a.call(t, rpcproto.MethodAuthLogin, login, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeCertUntrusted), err)

	err = a.call(t, rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: strings.Repeat("0", 64)}, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeCertChanged), err)
	require.NoError(t, a.call(t, rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: probe.Cert.Fingerprint}, nil))
	require.NoError(t, a.call(t, rpcproto.MethodAuthProbe, params, &probe))
	require.True(t, probe.Cert.Trusted)

	bad := login
	bad.Password = "wrong-password-1"
	err = a.call(t, rpcproto.MethodAuthLogin, bad, nil)
	require.True(t, rpcproto.IsCode(err, "UNAUTHENTICATED"), err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events, err := a.client.Subscribe(ctx, nil)
	require.NoError(t, err)

	var res rpcproto.AuthLoginResult
	require.NoError(t, a.call(t, rpcproto.MethodAuthLogin, login, &res))
	require.Equal(t, "admin", res.User.Login)
	cred, err := mem.Get(url)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(cred.Token, "avcs_"))
	a.waitState(t, url, rpcproto.ConnOnline)
	got := a.server(t, url)
	require.Equal(t, "admin", got.Login)
	require.Equal(t, probe.ServerInfo.ServerID, got.ServerID)

	// repos and server.call
	var repos rpcproto.ReposResult
	require.NoError(t, a.call(t, rpcproto.MethodReposList, params, &repos))
	require.Len(t, repos.Repos, 1)
	var branches api.BranchesResponse
	require.NoError(t, a.call(t, rpcproto.MethodReposBranches, rpcproto.ReposBranchesParams{ServerURL: url, Repo: "villa"}, &branches))
	require.Len(t, branches.Branches, 1)
	var call rpcproto.ServerCallResult
	require.NoError(t, a.call(t, rpcproto.MethodServerCall, rpcproto.ServerCallParams{ServerURL: url, Method: http.MethodGet, Path: "/api/v1/me"}, &call))
	require.Equal(t, http.StatusOK, call.Status)
	require.Contains(t, string(call.Body), `"login":"admin"`)
	require.NoError(t, a.call(t, rpcproto.MethodServerCall, rpcproto.ServerCallParams{ServerURL: url, Method: http.MethodGet, Path: "/api/v1/repos/nope"}, &call))
	require.Equal(t, http.StatusNotFound, call.Status)
	for _, p := range []string{"/healthz", "/api/v1/../x", "/api/v1/me?x=1"} {
		err = a.call(t, rpcproto.MethodServerCall, rpcproto.ServerCallParams{ServerURL: url, Method: http.MethodGet, Path: p}, nil)
		require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams), "%s: %v", p, err)
	}

	// broken connections: idempotent requests succeed after retries
	proxy.Drop()
	proxy.BreakNext(2, 100)
	require.NoError(t, a.call(t, rpcproto.MethodReposList, params, &repos))

	// events: live, then the ones that happened while the connection was down
	srv.AddMember(t, "villa", user.ID, api.RoleReader)
	first := nextServerEvent(t, events, api.EventRepoAccessChanged)
	proxy.SetEnabled(false)
	a.waitState(t, url, rpcproto.ConnOffline)
	srv.AddMember(t, "villa", user.ID, api.RoleWriter)
	proxy.SetEnabled(true)
	second := nextServerEvent(t, events, api.EventRepoAccessChanged)
	require.Greater(t, second.ID, first.ID)
	var data map[string]any
	require.NoError(t, json.Unmarshal(second.Data, &data))
	a.waitState(t, url, rpcproto.ConnOnline)

	// a restart of the agent keeps the login and the position in the events
	cancel()
	a.shutdown(t)
	st, err := store.Open(t.Context(), a.cfg.DBPath(), clock.Real{})
	require.NoError(t, err)
	row, err := st.Server(t.Context(), url)
	require.NoError(t, err)
	require.Equal(t, second.ID, row.LastEventID)
	require.Equal(t, srv.Pin, row.CertPin)
	require.NoError(t, st.Close())
	raw, err := os.ReadFile(a.cfg.DBPath())
	require.NoError(t, err)
	require.NotContains(t, string(raw), cred.Token, "the token is never in agent.db")
	logs, err := os.ReadFile(a.cfg.LogPath())
	require.NoError(t, err)
	require.NotContains(t, string(logs), cred.Token)
	require.NotContains(t, string(logs), testutil.TestPassword)

	a = startAgent(t, home, mem)
	a.waitState(t, url, rpcproto.ConnOnline)

	// a replaced certificate is refused until the person trusts it again
	srv.ReplaceCertificate(t)
	err = a.call(t, rpcproto.MethodReposList, params, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeCertChanged), err)
	a.waitState(t, url, rpcproto.ConnCertChanged)
	require.NoError(t, a.call(t, rpcproto.MethodAuthProbe, params, &probe))
	require.False(t, probe.Cert.Trusted)
	require.NoError(t, a.call(t, rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: probe.Cert.Fingerprint}, nil))
	require.NoError(t, a.call(t, rpcproto.MethodReposList, params, &repos))

	// change the password, a revoked token, logout and removal
	require.NoError(t, a.call(t, rpcproto.MethodAuthChangePassword, rpcproto.AuthChangePasswordParams{
		ServerURL: url, OldPassword: testutil.TestPassword, NewPassword: "another-password-1"}, nil))
	err = a.call(t, rpcproto.MethodAuthChangePassword, rpcproto.AuthChangePasswordParams{
		ServerURL: url, OldPassword: "wrong-password-1", NewPassword: "another-password-2"}, nil)
	require.True(t, rpcproto.IsCode(err, "VALIDATION_FAILED"), err)

	require.NoError(t, a.call(t, rpcproto.MethodServerCall, rpcproto.ServerCallParams{ServerURL: url, Method: http.MethodPost, Path: "/api/v1/auth/logout"}, &call))
	require.Equal(t, http.StatusNoContent, call.Status)
	err = a.call(t, rpcproto.MethodReposList, params, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeAuthRequired), err)
	a.waitState(t, url, rpcproto.ConnAuthRequired)

	require.NoError(t, a.call(t, rpcproto.MethodAuthLogout, params, nil))
	_, err = mem.Get(url)
	require.ErrorIs(t, err, creds.ErrNotFound)
	require.Nil(t, a.server(t, url).User)
	require.Equal(t, "admin", a.server(t, url).Login, "the login stays to fill the form")

	require.NoError(t, a.call(t, rpcproto.MethodAuthRemoveServer, params, nil))
	require.Empty(t, a.server(t, url).URL)
	require.NoError(t, a.call(t, rpcproto.MethodAuthRemoveServer, params, nil), "removing twice is fine")
}
