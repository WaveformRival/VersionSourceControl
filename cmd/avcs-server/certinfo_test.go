package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/internal/server/tlsutil"
)

// certConfig writes a configuration whose data_dir is a new directory and returns its path and the parsed form.
func certConfig(t *testing.T, extra string) (string, *config.Config) {
	t.Helper()
	dir := t.TempDir()
	body := fmt.Sprintf("[storage]\ndata_dir = %q\n[server]\npublic_url = \"https://vcs.studio.local:7443\"\n%s", filepath.ToSlash(dir), extra)
	path := writeConfig(t, body)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	return path, &cfg
}

func TestCertInfoPrintsTheCertificate(t *testing.T) {
	path, cfg := certConfig(t, "[tls]\nextra_sans = [\"10.0.0.5\"]\n")
	_, err := tlsutil.EnsureSelfSigned(cfg, func() (string, error) { return "SRV-01", nil }, clock.Real{})
	require.NoError(t, err)
	info, err := tlsutil.Inspect(cfg)
	require.NoError(t, err)

	r := exec(t, "", cmdCertInfo, "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Empty(t, r.stderr)
	require.Contains(t, r.stdout, "Отпечаток SHA-256: "+info.Fingerprint)
	require.Regexp(t, regexp.MustCompile(`Отпечаток SHA-256: ([0-9A-F]{2}:){31}[0-9A-F]{2}\n`), r.stdout)
	require.Contains(t, r.stdout, "vcs.studio.local")
	require.Contains(t, r.stdout, "srv-01")
	require.Contains(t, r.stdout, "localhost")
	require.Contains(t, r.stdout, "127.0.0.1")
	require.Contains(t, r.stdout, "10.0.0.5")
	require.Contains(t, r.stdout, "Действует по:")
	require.Contains(t, r.stdout, info.NotAfter.Format("2006-01-02"))
	require.Contains(t, r.stdout, info.Path)
	require.NotContains(t, r.stdout, "Внимание")
}

func TestCertInfoWarnsAboutTheEndOfValidity(t *testing.T) {
	path, cfg := certConfig(t, "")
	_, err := tlsutil.EnsureSelfSigned(cfg, func() (string, error) { return "x", nil }, clock.Real{})
	require.NoError(t, err)
	info, err := tlsutil.Inspect(cfg)
	require.NoError(t, err)

	run := func(now time.Time) result {
		var out, errOut bytes.Buffer
		a := &app{stdout: &out, stderr: &errOut, clock: clock.NewFake(now),
			defaultConfigPath: func() (string, error) { return "", nil }}
		code := a.run([]string{cmdCertInfo, "--config", path})
		return result{code: code, stdout: out.String(), stderr: errOut.String()}
	}
	r := run(info.NotAfter.Add(-10 * 24 * time.Hour))
	require.Equal(t, 0, r.code)
	require.Contains(t, r.stdout, "меньше чем через 30 дней")
	r = run(info.NotAfter.Add(time.Hour))
	require.Equal(t, 0, r.code)
	require.Contains(t, r.stdout, "срок действия сертификата истёк")
	r = run(info.NotBefore.Add(-time.Hour))
	require.Contains(t, r.stdout, "ещё не наступил")
}

func TestCertInfoBeforeInit(t *testing.T) {
	path, _ := certConfig(t, "")
	r := exec(t, "", cmdCertInfo, "--config", path)
	require.Equal(t, 1, r.code)
	require.Empty(t, r.stdout)
	require.Contains(t, r.stderr, "сертификат не найден")
	require.Contains(t, r.stderr, "init")
}

func TestCertInfoWithTLSOff(t *testing.T) {
	path, _ := certConfig(t, "[tls]\nmode = \"none\"\n")
	r := exec(t, "", cmdCertInfo, "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "TLS выключен")
}

func TestCertInfoFilesMode(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Storage.DataDir = filepath.ToSlash(dir)
	g, err := tlsutil.GenerateSelfSigned(tlsutil.Options{
		PublicURL: cfg.Server.PublicURL, Hostname: func() (string, error) { return "h", nil }, Clock: clock.Real{},
	})
	require.NoError(t, err)
	crt, key := filepath.Join(dir, "own.pem"), filepath.Join(dir, "own.key")
	require.NoError(t, os.WriteFile(crt, g.CertPEM, 0o600))
	require.NoError(t, os.WriteFile(key, g.KeyPEM, 0o600))
	path := writeConfig(t, fmt.Sprintf("[storage]\ndata_dir = %q\n[tls]\nmode = \"files\"\ncert_file = %q\nkey_file = %q\n",
		filepath.ToSlash(dir), filepath.ToSlash(crt), filepath.ToSlash(key)))

	r := exec(t, "", cmdCertInfo, "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Contains(t, r.stdout, "Отпечаток SHA-256: ")
	require.Contains(t, r.stdout, "own.pem")

	// A missing file of the files mode does not say that init creates it.
	require.NoError(t, os.Remove(crt))
	r = exec(t, "", cmdCertInfo, "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "сертификат не найден")
	require.NotContains(t, r.stderr, "init")
}
