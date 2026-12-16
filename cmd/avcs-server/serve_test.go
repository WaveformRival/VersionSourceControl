package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/config"
	"avcs/internal/server/setup"
	"avcs/pkg/api"
)

const adminPassword = "admin-password-1"

// initPlain initializes a server without TLS and returns its configuration.
func initPlain(t *testing.T) (string, *config.Config) {
	t.Helper()
	path, cfg := certConfig(t, "[tls]\nmode = \"none\"\n")
	r := exec(t, "", cmdInit, "--admin-login", "admin", "--admin-password", adminPassword, "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	cfg.Server.Listen = "127.0.0.1:0"
	return path, cfg
}

func get(t *testing.T, url, token string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, "avcs-agent/1.0.0 windows")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp.StatusCode, body
}

func TestServeAnswersAndStopsGracefully(t *testing.T) {
	_, cfg := initPlain(t)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	addrs := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, cfg, log, serveOptions{OnListen: func(a net.Addr) { addrs <- a }})
	}()
	var base string
	select {
	case a := <-addrs:
		base = "http://" + a.String()
	case err := <-done:
		require.NoError(t, err)
		t.Fatal("serve ended before it listened")
	}

	code, body := get(t, base+"/healthz", "")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, string(body), "ok")

	// The services are wired: a login works and the administrator reads the status.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/api/v1/auth/login",
		bytes.NewReader([]byte(`{"login":"admin","password":"`+adminPassword+`","device_name":"test"}`)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.HeaderClient, "avcs-agent/1.0.0 windows")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	var login api.LoginResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&login))
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotEmpty(t, login.Token)
	code, _ = get(t, base+"/api/v1/admin/status", login.Token)
	require.Equal(t, http.StatusOK, code)

	cancel()
	require.NoError(t, <-done)
	require.Contains(t, logs.String(), "avcs-server stopped")
	require.NotContains(t, logs.String(), login.Token)
	require.NotContains(t, logs.String(), adminPassword)
}

func TestServeNeedsAnInitializedServer(t *testing.T) {
	_, cfg := certConfig(t, "[tls]\nmode = \"none\"\n")
	err := serve(t.Context(), cfg, slog.New(slog.DiscardHandler), serveOptions{})
	require.ErrorIs(t, err, setup.ErrNotInitialized)
}

func TestServeFailsWithoutTheCertificate(t *testing.T) {
	path, cfg := certConfig(t, "")
	require.Equal(t, 0, exec(t, "", cmdInit, "--admin-login", "admin", "--config", path).code)
	require.NoError(t, os.Remove(filepath.Join(cfg.Storage.DataDir, "tls", "server.key")))
	cfg.Server.Listen = "127.0.0.1:0"
	err := serve(t.Context(), cfg, slog.New(slog.DiscardHandler), serveOptions{})
	require.ErrorContains(t, err, "TLS")
}

func TestServeReportsABusyPort(t *testing.T) {
	_, cfg := initPlain(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ln.Close()) })
	cfg.Server.Listen = ln.Addr().String()
	err = serve(t.Context(), cfg, slog.New(slog.DiscardHandler), serveOptions{})
	require.ErrorContains(t, err, "listen on")
}

func TestLoggerWritesTheRotatingFile(t *testing.T) {
	_, cfg := certConfig(t, "[log]\nlevel = \"warn\"\n")
	var console bytes.Buffer
	log, closer, err := newLogger(cfg, &console)
	require.NoError(t, err)
	log.Info("not written")
	log.Warn("a warning", "k", "v")
	require.NoError(t, closer.Close())
	require.Contains(t, console.String(), "a warning")
	require.NotContains(t, console.String(), "not written")
	require.FileExists(t, filepath.Join(cfg.Storage.DataDir, "logs", logFileName))
}

func TestLoggerSurvivesAMissingConsole(t *testing.T) {
	_, cfg := certConfig(t, "")
	log, closer, err := newLogger(cfg, failingWriter{})
	require.NoError(t, err)
	log.Error("still written")
	require.NoError(t, closer.Close())
	raw, err := os.ReadFile(filepath.Join(cfg.Storage.DataDir, "logs", logFileName))
	require.NoError(t, err)
	require.Contains(t, string(raw), "still written")
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
