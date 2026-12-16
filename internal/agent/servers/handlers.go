package servers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"

	"avcs/internal/agent/creds"
	"avcs/internal/agent/rpc"
	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/store"
	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

// handle registers a method whose params are decoded into P.
func handle[P any](s *rpc.Server, method string, fn func(context.Context, P) (any, error)) {
	s.Handle(method, func(c *rpc.Call) (any, error) {
		var p P
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return fn(c.Context, p)
	})
}

// Register adds the methods of the servers to the pipe server.
func (m *Manager) Register(s *rpc.Server) {
	handle(s, rpcproto.MethodAuthServers, m.authServers)
	handle(s, rpcproto.MethodAuthProbe, m.probe)
	handle(s, rpcproto.MethodAuthTrustCert, m.trust)
	handle(s, rpcproto.MethodAuthLogin, m.login)
	handle(s, rpcproto.MethodAuthChangePassword, m.changePassword)
	handle(s, rpcproto.MethodAuthLogout, m.logout)
	handle(s, rpcproto.MethodAuthRemoveServer, m.removeServer)
	handle(s, rpcproto.MethodServerCall, m.serverCall)
	handle(s, rpcproto.MethodReposList, m.reposList)
	handle(s, rpcproto.MethodReposBranches, m.reposBranches)
}

func normalize(raw string) (string, error) {
	u, err := serverclient.NormalizeURL(raw)
	if err != nil {
		return "", rpcproto.NewError(rpcproto.CodeInvalidParams, err.Error())
	}
	return u, nil
}

// known returns the stored server; a server that is not stored has no fields.
func (m *Manager) known(ctx context.Context, u string) (store.Server, bool, error) {
	s, err := m.o.Store.Server(ctx, u)
	if errors.Is(err, store.ErrServerNotFound) {
		return store.Server{URL: u}, false, nil
	}
	return s, err == nil, err
}

func (m *Manager) authServers(ctx context.Context, _ rpcproto.Empty) (any, error) {
	list, err := m.o.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	out := rpcproto.AuthServersResult{Servers: api.List[rpcproto.AuthServer]{}}
	for _, s := range list {
		out.Servers = append(out.Servers, rpcproto.AuthServer{
			URL: s.URL, Name: s.Name, ServerID: s.ServerID, Login: s.Login, User: s.User, State: m.State(s.URL),
		})
	}
	return out, nil
}

func (m *Manager) probe(ctx context.Context, p rpcproto.ServerParams) (any, error) {
	u, err := normalize(p.ServerURL)
	if err != nil {
		return nil, err
	}
	s, ok, err := m.known(ctx, u)
	if err != nil {
		return nil, err
	}
	info, cert, err := serverclient.Probe(ctx, u, s.CertPin, m.o.Version)
	if err != nil {
		return nil, err
	}
	if ok && cert.Trusted {
		if err := m.o.Store.SetServerInfo(ctx, u, info); err != nil {
			return nil, err
		}
	}
	return rpcproto.AuthProbeResult{ServerInfo: info, Cert: cert}, nil
}

// trust pins the certificate that the person confirmed. It is read from the
// server again, so that what is pinned is what the server presents now.
func (m *Manager) trust(ctx context.Context, p rpcproto.TrustCertParams) (any, error) {
	u, err := normalize(p.ServerURL)
	if err != nil {
		return nil, err
	}
	want := serverclient.NormalizeFingerprint(p.Fingerprint)
	if len(want) != 64 {
		return nil, errf(rpcproto.CodeInvalidParams, "fingerprint: нужен отпечаток SHA-256")
	}
	info, cert, err := serverclient.Probe(ctx, u, "", m.o.Version)
	if err != nil {
		return nil, err
	}
	got := serverclient.NormalizeFingerprint(cert.Fingerprint)
	if got != want {
		return nil, errf(rpcproto.CodeCertChanged, "Сервер предъявляет другой сертификат. Сверьте отпечаток ещё раз.").
			WithDetails(map[string]any{"expected": want, "actual": got})
	}
	if err := m.o.Store.EnsureServer(ctx, u); err != nil {
		return nil, err
	}
	if err := m.o.Store.SetCertPin(ctx, u, got); err != nil {
		return nil, err
	}
	if err := m.o.Store.SetServerInfo(ctx, u, info); err != nil {
		return nil, err
	}
	m.drop(u) // the next client uses the new pin
	if m.token(u) != "" {
		if err := m.startWatch(ctx, u); err != nil {
			return nil, err
		}
	}
	return rpcproto.Empty{}, nil
}

func (m *Manager) login(ctx context.Context, p rpcproto.AuthLoginParams) (any, error) {
	u, err := normalize(p.ServerURL)
	if err != nil {
		return nil, err
	}
	if p.Login == "" || p.Password == "" {
		return nil, errf(rpcproto.CodeInvalidParams, "Укажите логин и пароль")
	}
	c, err := m.Client(ctx, u)
	if err != nil {
		return nil, err
	}
	var info api.ServerInfo
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: "/api/v1/server/info", NoAuth: true}, &info); err != nil {
		return nil, err
	}
	var res api.LoginResponse
	if err := c.JSON(ctx, serverclient.Request{
		Method: http.MethodPost, Path: "/api/v1/auth/login", NoAuth: true,
		Body: api.LoginRequest{Login: p.Login, Password: p.Password, DeviceName: m.o.DeviceName},
	}, &res); err != nil {
		return nil, err
	}
	if err := m.o.Store.EnsureServer(ctx, u); err != nil {
		return nil, err
	}
	if err := m.o.Store.SetServerInfo(ctx, u, info); err != nil {
		return nil, err
	}
	m.drop(u) // the old stream belongs to the old token
	if err := m.o.Creds.Set(u, creds.Credential{Login: res.User.Login, Token: res.Token}); err != nil {
		return nil, err
	}
	if err := m.o.Store.SetServerUser(ctx, u, res.User.Login, &res.User); err != nil {
		return nil, err
	}
	nc, err := m.Client(ctx, u)
	if err != nil {
		return nil, err
	}
	nc.SetState(rpcproto.ConnOnline)
	if err := m.startWatch(ctx, u); err != nil {
		return nil, err
	}
	return rpcproto.AuthLoginResult{User: res.User}, nil
}

// authenticated returns the client of a server the user is logged in to.
func (m *Manager) authenticated(ctx context.Context, raw string) (string, *serverclient.Client, error) {
	u, err := normalize(raw)
	if err != nil {
		return "", nil, err
	}
	if m.token(u) == "" {
		return "", nil, errf(rpcproto.CodeAuthRequired, "Требуется вход на сервер %s", u)
	}
	c, err := m.Client(ctx, u)
	return u, c, err
}

func (m *Manager) changePassword(ctx context.Context, p rpcproto.AuthChangePasswordParams) (any, error) {
	u, c, err := m.authenticated(ctx, p.ServerURL)
	if err != nil {
		return nil, err
	}
	if err := c.JSON(ctx, serverclient.Request{
		Method: http.MethodPost, Path: "/api/v1/me/password",
		Body: api.ChangePasswordRequest{OldPassword: p.OldPassword, NewPassword: p.NewPassword},
	}, nil); err != nil {
		return nil, err
	}
	// must_change_password is gone now: keep the stored user up to date.
	var me api.User
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: "/api/v1/me"}, &me); err != nil {
		m.o.Logger.Warn("read the user after the change of the password", "server", u, "error", err)
		return rpcproto.Empty{}, nil
	}
	if err := m.o.Store.SetServerUser(ctx, u, me.Login, &me); err != nil && !errors.Is(err, store.ErrServerNotFound) {
		return nil, err
	}
	return rpcproto.Empty{}, nil
}

// revoke asks the server to end the token and forgets it; an unreachable
// server does not stop the logout.
func (m *Manager) revoke(ctx context.Context, u string) error {
	if m.token(u) != "" {
		c, err := m.Client(ctx, u)
		if err != nil {
			return err
		}
		if err := c.JSON(ctx, serverclient.Request{Method: http.MethodPost, Path: "/api/v1/auth/logout"}, nil); err != nil {
			m.o.Logger.Warn("logout on the server", "server", u, "error", err)
		}
	}
	m.drop(u)
	return m.o.Creds.Delete(u)
}

func (m *Manager) logout(ctx context.Context, p rpcproto.ServerParams) (any, error) {
	u, err := normalize(p.ServerURL)
	if err != nil {
		return nil, err
	}
	if err := m.revoke(ctx, u); err != nil {
		return nil, err
	}
	s, ok, err := m.known(ctx, u)
	if err != nil {
		return nil, err
	}
	if ok {
		if err := m.o.Store.SetServerUser(ctx, u, s.Login, nil); err != nil {
			return nil, err
		}
		m.publish(rpcproto.EventConnection, rpcproto.ConnectionChanged{ServerURL: u, State: rpcproto.ConnAuthRequired})
	}
	return rpcproto.Empty{}, nil
}

func (m *Manager) removeServer(ctx context.Context, p rpcproto.ServerParams) (any, error) {
	u, err := normalize(p.ServerURL)
	if err != nil {
		return nil, err
	}
	s, ok, err := m.known(ctx, u)
	if err != nil || !ok {
		return rpcproto.Empty{}, err
	}
	// The row goes first: with workspaces nothing must change, not even the login.
	if err := m.o.Store.RemoveServer(ctx, u); err != nil {
		if errors.Is(err, store.ErrServerHasWorkspaces) {
			return nil, errf(rpcproto.CodeInvalidParams, "У сервера есть рабочие копии: сначала удалите их")
		}
		return nil, err
	}
	if m.token(u) != "" {
		// the client needs the pin that the removed row had
		m.mu.Lock()
		if m.entries[u] == nil {
			m.entries[u] = &entry{client: serverclient.New(serverclient.Config{
				URL: u, Pin: s.CertPin, Version: m.o.Version, RetryPauses: m.o.Tuning.RetryPauses,
				Token: func() string { return m.token(u) },
			})}
		}
		m.mu.Unlock()
	}
	return rpcproto.Empty{}, m.revoke(ctx, u)
}

var serverCallMethods = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true,
}

// serverCall passes a request of the desktop to the API with the token of the agent.
func (m *Manager) serverCall(ctx context.Context, p rpcproto.ServerCallParams) (any, error) {
	if !serverCallMethods[p.Method] {
		return nil, errf(rpcproto.CodeInvalidParams, "method: GET, POST, PUT, PATCH или DELETE")
	}
	if !strings.HasPrefix(p.Path, "/api/v1/") || path.Clean(p.Path) != p.Path || strings.ContainsAny(p.Path, "?#\\") {
		return nil, errf(rpcproto.CodeInvalidParams, "path: путь API вида /api/v1/…, параметры передаются в query")
	}
	_, c, err := m.authenticated(ctx, p.ServerURL)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	for k, v := range p.Query {
		q.Set(k, v)
	}
	resp, err := c.Do(ctx, serverclient.Request{Method: p.Method, Path: p.Path, Query: q, Raw: p.Body})
	if err != nil {
		return nil, err
	}
	body := json.RawMessage(resp.Body)
	switch {
	case len(resp.Body) == 0:
		body = json.RawMessage("null")
	case !json.Valid(resp.Body):
		s, err := json.Marshal(string(resp.Body))
		if err != nil {
			return nil, err
		}
		body = s
	}
	return rpcproto.ServerCallResult{Status: resp.Status, Body: body}, nil
}

func (m *Manager) reposList(ctx context.Context, p rpcproto.ServerParams) (any, error) {
	_, c, err := m.authenticated(ctx, p.ServerURL)
	if err != nil {
		return nil, err
	}
	var res api.ReposResponse
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: "/api/v1/repos"}, &res); err != nil {
		return nil, err
	}
	return rpcproto.ReposResult{Repos: res.Repos}, nil
}

func (m *Manager) reposBranches(ctx context.Context, p rpcproto.ReposBranchesParams) (any, error) {
	if p.Repo == "" || strings.ContainsAny(p.Repo, "/\\?#") || p.Repo == "." || p.Repo == ".." {
		return nil, errf(rpcproto.CodeInvalidParams, "repo: имя репозитория")
	}
	_, c, err := m.authenticated(ctx, p.ServerURL)
	if err != nil {
		return nil, err
	}
	var res api.BranchesResponse
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: "/api/v1/repos/" + url.PathEscape(p.Repo) + "/branches"}, &res); err != nil {
		return nil, err
	}
	return res, nil
}
