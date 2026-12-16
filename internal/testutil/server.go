package testutil

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/internal/server/tlsutil"
	"avcs/pkg/api"
)

// TestPassword is the password of the administrator of a TestServer after the first change.
const TestPassword = "test-admin-password-1"

const initPassword = "test-init-password-1"

const clientHeader = "avcs-agent/1.0.0 windows"

// TestServer is a real avcs-server process with a self-signed certificate.
type TestServer struct {
	// URL is https://127.0.0.1:<port>.
	URL string
	// Addr is 127.0.0.1:<port>.
	Addr string
	// Pin is the lower case hex SHA-256 of the certificate.
	Pin string
	// AdminToken is a token of the user "admin" with the password TestPassword.
	AdminToken string

	bin, cfgPath string
	cfg          config.Config
	cmd          *exec.Cmd
	http         *http.Client
}

// StartServer builds avcs-server, initializes a data directory and runs the
// server; it stops with the test.
func StartServer(t *testing.T) *TestServer {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "avcs-server.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "avcs/cmd/avcs-server") //nolint:gosec // G204: fixed arguments
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))

	addr := freeAddr(t)
	cfgPath := filepath.Join(dir, "avcs-server.toml")
	require.NoError(t, os.WriteFile(cfgPath, fmt.Appendf(nil,
		"[server]\nlisten = %q\npublic_url = %q\n[storage]\ndata_dir = %q\n[gc]\nschedule = \"\"\n",
		addr, "https://"+addr, filepath.ToSlash(filepath.Join(dir, "data"))), 0o600))
	initCmd := exec.CommandContext(t.Context(), bin, "init", "--admin-login", "admin", "--admin-password", initPassword, "--config", cfgPath) //nolint:gosec // G204: the binary built above
	out, err = initCmd.CombinedOutput()
	require.NoError(t, err, string(out))
	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)

	s := &TestServer{URL: "https://" + addr, Addr: addr, bin: bin, cfgPath: cfgPath, cfg: cfg}
	s.loadPin(t)
	t.Cleanup(s.Stop)
	s.Start(t)

	// The temporary password must be changed before anything else (S1).
	var login api.LoginResponse
	s.do(t, "", http.MethodPost, "/api/v1/auth/login", api.LoginRequest{Login: "admin", Password: initPassword, DeviceName: "test"}, &login)
	s.do(t, login.Token, http.MethodPost, "/api/v1/me/password", api.ChangePasswordRequest{OldPassword: initPassword, NewPassword: TestPassword}, nil)
	s.do(t, "", http.MethodPost, "/api/v1/auth/login", api.LoginRequest{Login: "admin", Password: TestPassword, DeviceName: "test"}, &login)
	s.AdminToken = login.Token
	return s
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

// Start runs the server process and waits until it answers.
func (s *TestServer) Start(t *testing.T) {
	t.Helper()
	s.cmd = exec.CommandContext(context.Background(), s.bin, "run", "--config", s.cfgPath) //nolint:gosec // G204: the binary built by StartServer
	require.NoError(t, s.cmd.Start())
	s.http = &http.Client{
		Timeout: 30 * time.Second,
		// The certificate is the one the test has just generated; agents under test check it themselves.
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // G402: test helper for the local server
	}
	require.Eventually(t, func() bool {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, s.URL+"/healthz", nil)
		if err != nil {
			return false
		}
		resp, err := s.http.Do(req)
		if err != nil {
			return false
		}
		_ = resp.Body.Close() // the status is all that matters
		return resp.StatusCode == http.StatusOK
	}, 30*time.Second, 100*time.Millisecond, "the server did not start")
}

// Stop ends the server process; calling it again does nothing.
func (s *TestServer) Stop() {
	if s.cmd == nil {
		return
	}
	_ = s.cmd.Process.Kill() // the process of this test
	_, _ = s.cmd.Process.Wait()
	s.cmd = nil
	s.http.CloseIdleConnections()
}

// ReplaceCertificate restarts the server with a new self-signed certificate.
func (s *TestServer) ReplaceCertificate(t *testing.T) {
	t.Helper()
	s.Stop()
	p, err := tlsutil.PathsFor(&s.cfg)
	require.NoError(t, err)
	require.NoError(t, os.Remove(p.Cert))
	require.NoError(t, os.Remove(p.Key))
	created, err := tlsutil.EnsureSelfSigned(&s.cfg, os.Hostname, clock.Real{})
	require.NoError(t, err)
	require.True(t, created)
	s.loadPin(t)
	s.Start(t)
}

func (s *TestServer) loadPin(t *testing.T) {
	t.Helper()
	p, err := tlsutil.PathsFor(&s.cfg)
	require.NoError(t, err)
	raw, err := os.ReadFile(p.Cert)
	require.NoError(t, err)
	block, _ := pem.Decode(raw)
	require.NotNil(t, block)
	s.Pin = tlsutil.PinHex(block.Bytes)
}

func (s *TestServer) do(t *testing.T, token, method, path string, in, out any) {
	t.Helper()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, s.URL+path, body)
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, clientHeader)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.http.Do(req)
	require.NoError(t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Less(t, resp.StatusCode, 300, "%s %s: %s", method, path, data)
	if out != nil {
		require.NoError(t, json.Unmarshal(data, out))
	}
}

// CreateUser adds a user with the password TestPassword (nothing to change at the first login).
func (s *TestServer) CreateUser(t *testing.T, login string, admin bool) api.User {
	t.Helper()
	var u api.User
	s.do(t, s.AdminToken, http.MethodPost, "/api/v1/admin/users",
		api.CreateUserRequest{Login: login, DisplayName: login, Password: TestPassword, IsAdmin: admin}, &u)
	return u
}

// CreateRepo adds a repository.
func (s *TestServer) CreateRepo(t *testing.T, name string) {
	t.Helper()
	s.do(t, s.AdminToken, http.MethodPost, "/api/v1/repos", api.CreateRepoRequest{Name: name}, nil)
}

// AddMember gives the user a role in the repository.
func (s *TestServer) AddMember(t *testing.T, repo string, userID int64, role api.Role) {
	t.Helper()
	s.do(t, s.AdminToken, http.MethodPut, fmt.Sprintf("/api/v1/repos/%s/members/%d", repo, userID), api.SetMemberRequest{Role: role}, nil)
}
