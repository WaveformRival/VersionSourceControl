package main

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/tlsutil"
)

var passwordLine = regexp.MustCompile(`(?m)^Пароль:\s+(\S+)$`)

func TestInitPrintsWhatTheOperatorNeeds(t *testing.T) {
	path, cfg := certConfig(t, "")
	r := exec(t, "", cmdInit, "--admin-login", "admin", "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Empty(t, r.stderr)

	m := passwordLine.FindStringSubmatch(r.stdout)
	require.NotNil(t, m, "a generated password is printed:\n%s", r.stdout)
	require.Len(t, m[1], 16)
	require.Contains(t, r.stdout, "нужно сменить")

	info, err := tlsutil.Inspect(cfg)
	require.NoError(t, err)
	require.Contains(t, r.stdout, "Отпечаток SHA-256:    "+info.Fingerprint)
	require.Regexp(t, `Отпечаток SHA-256:    ([0-9A-F]{2}:){31}[0-9A-F]{2}\n`, r.stdout)
	require.Contains(t, r.stdout, "Администратор:        admin")
	require.Contains(t, r.stdout, cfg.Server.PublicURL)
}

func TestInitWithAGivenPasswordDoesNotPrintIt(t *testing.T) {
	path, _ := certConfig(t, "")
	r := exec(t, "", cmdInit, "--admin-login", "admin", "--admin-password", "my-own-password", "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.NotContains(t, r.stdout+r.stderr, "my-own-password")
	require.False(t, passwordLine.MatchString(r.stdout))
}

func TestInitWithTLSOffSaysSo(t *testing.T) {
	path, _ := certConfig(t, "[tls]\nmode = \"none\"\n")
	r := exec(t, "", cmdInit, "--admin-login", "admin", "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Contains(t, r.stdout, "TLS выключен")
	require.NotContains(t, r.stdout, "Отпечаток")
}

func TestSecondInitFails(t *testing.T) {
	path, _ := certConfig(t, "")
	require.Equal(t, 0, exec(t, "", cmdInit, "--admin-login", "admin", "--config", path).code)
	r := exec(t, "", cmdInit, "--admin-login", "admin", "--config", path)
	require.Equal(t, 1, r.code)
	require.Empty(t, r.stdout)
	require.Contains(t, r.stderr, "ошибка: база данных уже существует")
}

func TestInitRejectsABadLogin(t *testing.T) {
	path, _ := certConfig(t, "")
	r := exec(t, "", cmdInit, "--admin-login", "bad login", "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "логин")
	require.Empty(t, r.stdout)
}

func TestResetPasswordCommand(t *testing.T) {
	path, _ := certConfig(t, "")
	r := exec(t, "", cmdResetPassword, "--login", "admin", "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "сначала выполните init")

	first := exec(t, "", cmdInit, "--admin-login", "admin", "--config", path)
	require.Equal(t, 0, first.code, first.stderr)

	r = exec(t, "", cmdResetPassword, "--login", "Admin", "--config", path)
	require.Equal(t, 0, r.code, r.stderr)
	require.Empty(t, r.stderr)
	m := regexp.MustCompile(`Новый пароль пользователя Admin: (\S+)\n`).FindStringSubmatch(r.stdout)
	require.NotNil(t, m, r.stdout)
	require.Len(t, m[1], 16)
	require.NotEqual(t, passwordLine.FindStringSubmatch(first.stdout)[1], m[1], "a new password")
	require.Contains(t, r.stdout, "токены пользователя отозваны")

	r = exec(t, "", cmdResetPassword, "--login", "nobody", "--config", path)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "пользователь не найден")
	require.Contains(t, r.stderr, "nobody")
}
