package setup_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/auth"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/internal/server/setup"
	"avcs/internal/server/tlsutil"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func testEnv() setup.Env {
	return setup.Env{
		Clock:    clock.NewFake(t0),
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Hostname: func() (string, error) { return "SRV-01", nil },
	}
}

// testConfig has a data_dir that does not exist yet.
func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.Storage.DataDir = filepath.Join(t.TempDir(), "data")
	return &cfg
}

func openDB(t *testing.T, cfg *config.Config) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), setup.DBPath(cfg), db.Options{Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	return d
}

func login(t *testing.T, cfg *config.Config, d *db.DB, login, password string) (*api.LoginResponse, error) {
	t.Helper()
	svc, err := auth.New(auth.Options{
		DB: d, Clock: clock.NewFake(t0), Config: cfg, Hasher: auth.NewHasher(1),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	require.NoError(t, err)
	return svc.Login(context.Background(), api.LoginRequest{Login: login, Password: password}, "127.0.0.1")
}

func TestInitWithAGeneratedPassword(t *testing.T) {
	cfg := testConfig(t)
	res, err := setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "admin"}, testEnv())
	require.NoError(t, err)

	// The password is made by init, 16 characters, and must be changed (S1).
	require.Len(t, res.AdminPassword, 16)
	require.Equal(t, setup.DBPath(cfg), res.DBPath)
	require.FileExists(t, res.DBPath)

	d := openDB(t, cfg)
	resp, err := login(t, cfg, d, "admin", res.AdminPassword)
	require.NoError(t, err)
	require.True(t, resp.User.IsAdmin)
	require.True(t, resp.User.MustChangePassword)
	require.Equal(t, "admin", resp.User.DisplayName)

	// server_meta has the server id (a UUID) and the creation time.
	var id, created string
	require.NoError(t, d.Read(context.Background()).QueryRow(`SELECT value FROM server_meta WHERE key = 'server_id'`).Scan(&id))
	require.Equal(t, res.ServerID, id)
	require.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, id)
	require.NoError(t, d.Read(context.Background()).QueryRow(`SELECT value FROM server_meta WHERE key = 'created_at'`).Scan(&created))
	require.Equal(t, db.FormatTime(t0), created)

	// The certificate was made, and its fingerprint is the one that init reports.
	require.True(t, res.CertCreated)
	info, err := tlsutil.Inspect(cfg)
	require.NoError(t, err)
	require.Equal(t, info.Fingerprint, res.Fingerprint)
	require.Contains(t, info.DNSNames, "srv-01", "the host name goes into the certificate")
}

func TestInitWithAGivenPassword(t *testing.T) {
	cfg := testConfig(t)
	res, err := setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "Admin", AdminPassword: "my-own-password"}, testEnv())
	require.NoError(t, err)
	require.Empty(t, res.AdminPassword, "a password that the operator chose is not repeated")

	resp, err := login(t, cfg, openDB(t, cfg), "admin", "my-own-password")
	require.NoError(t, err)
	require.True(t, resp.User.IsAdmin)
	require.False(t, resp.User.MustChangePassword, "the operator chose it: no need to change")
	require.Equal(t, "Admin", resp.User.Login)
}

func TestInitRefusesASecondRun(t *testing.T) {
	cfg := testConfig(t)
	first, err := setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "admin"}, testEnv())
	require.NoError(t, err)
	cert, err := os.ReadFile(filepath.Join(cfg.Storage.DataDir, "tls", "server.crt"))
	require.NoError(t, err)

	_, err = setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "other"}, testEnv())
	require.ErrorIs(t, err, setup.ErrAlreadyInitialized)
	require.Contains(t, err.Error(), setup.DBPath(cfg))

	// Nothing changed: the same administrator, the same certificate, no new user.
	d := openDB(t, cfg)
	_, err = login(t, cfg, d, "admin", first.AdminPassword)
	require.NoError(t, err)
	var n int
	require.NoError(t, d.Read(context.Background()).QueryRow(`SELECT count(*) FROM users`).Scan(&n))
	require.Equal(t, 1, n)
	after, err := os.ReadFile(filepath.Join(cfg.Storage.DataDir, "tls", "server.crt"))
	require.NoError(t, err)
	require.Equal(t, cert, after)
}

func TestInitChecksTheArgumentsBeforeItCreatesAnything(t *testing.T) {
	for _, c := range []struct {
		name string
		opts setup.InitOptions
		want string
	}{
		{"a bad login", setup.InitOptions{AdminLogin: "bad login"}, "логин"},
		{"an empty login", setup.InitOptions{}, "логин"},
		{"a short password", setup.InitOptions{AdminLogin: "admin", AdminPassword: "short"}, "от 8 до 128"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := testConfig(t)
			_, err := setup.Init(context.Background(), cfg, c.opts, testEnv())
			require.ErrorContains(t, err, c.want)
			require.NoDirExists(t, cfg.Storage.DataDir, "nothing was made")
		})
	}
}

func TestInitWithTLSOff(t *testing.T) {
	cfg := testConfig(t)
	cfg.TLS.Mode = config.TLSNone
	res, err := setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "admin"}, testEnv())
	require.NoError(t, err)
	require.Empty(t, res.Fingerprint)
	require.False(t, res.CertCreated)
	require.NoDirExists(t, filepath.Join(cfg.Storage.DataDir, "tls"))
}

func TestInitWithMissingCertificateFilesLeavesNoDatabase(t *testing.T) {
	cfg := testConfig(t)
	cfg.TLS.Mode = config.TLSFiles
	cfg.TLS.CertFile = filepath.Join(cfg.Storage.DataDir, "missing.crt")
	cfg.TLS.KeyFile = filepath.Join(cfg.Storage.DataDir, "missing.key")
	_, err := setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "admin"}, testEnv())
	require.Error(t, err)
	require.NoFileExists(t, setup.DBPath(cfg), "a failed init can be run again")
}

func TestResetPassword(t *testing.T) { // S3 on the command line
	cfg := testConfig(t)
	res, err := setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "admin", AdminPassword: "first-password"}, testEnv())
	require.NoError(t, err)
	require.Empty(t, res.AdminPassword)

	d := openDB(t, cfg) // the server is running: its connection is open while the command works
	old, err := login(t, cfg, d, "admin", "first-password")
	require.NoError(t, err)

	pw, err := setup.ResetPassword(context.Background(), cfg, "ADMIN", testEnv())
	require.NoError(t, err)
	require.Len(t, pw, 16)

	_, err = login(t, cfg, d, "admin", "first-password")
	var ae *apierr.Error
	require.ErrorAs(t, err, &ae)
	require.Equal(t, apierr.Unauthenticated, ae.Code)
	resp, err := login(t, cfg, d, "admin", pw)
	require.NoError(t, err)
	require.True(t, resp.User.MustChangePassword)

	// The old token is revoked.
	svc, err := auth.New(auth.Options{DB: d, Clock: clock.NewFake(t0), Config: cfg, Hasher: auth.NewHasher(1), Logger: testEnv().Logger})
	require.NoError(t, err)
	_, err = svc.Authenticate(context.Background(), old.Token)
	require.ErrorAs(t, err, &ae)
	require.Equal(t, apierr.TokenExpired, ae.Code)
}

func TestResetPasswordErrors(t *testing.T) {
	cfg := testConfig(t)
	_, err := setup.ResetPassword(context.Background(), cfg, "admin", testEnv())
	require.ErrorIs(t, err, setup.ErrNotInitialized)
	require.NoDirExists(t, cfg.Storage.DataDir, "reset-password does not create a database")

	_, err = setup.Init(context.Background(), cfg, setup.InitOptions{AdminLogin: "admin"}, testEnv())
	require.NoError(t, err)
	_, err = setup.ResetPassword(context.Background(), cfg, "nobody", testEnv())
	require.ErrorIs(t, err, setup.ErrUserNotFound)
	require.ErrorContains(t, err, "nobody")
}
