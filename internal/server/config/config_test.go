package config_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/config"
)

// planTOML returns the TOML block of 07 §2, so that the defaults are checked
// against the plan itself and not against a copy of it.
func planTOML(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "plan", "07-security-deploy.md"))
	require.NoError(t, err)
	m := regexp.MustCompile("(?s)```toml\r?\n(.*?)```").FindSubmatch(raw)
	require.NotNil(t, m, "07 §2 has no toml block")
	return string(m[1])
}

func TestDefaultsAreTheValuesOfThePlan(t *testing.T) {
	want := config.Default()
	got, err := config.Parse([]byte(planTOML(t)))
	require.NoError(t, err, "the example of 07 §2 must be a valid configuration")
	require.Equal(t, want, got, "the example of 07 §2 lists the default values")
}

func TestDefaultValues(t *testing.T) {
	c := config.Default()
	require.Equal(t, "0.0.0.0:7443", c.Server.Listen)
	require.Equal(t, "https://vcs.studio.local:7443", c.Server.PublicURL)
	require.Equal(t, "Studio VCS", c.Server.Name)
	require.Equal(t, "1.0.0", c.Server.MinClientVersion)
	require.Equal(t, "self-signed", c.TLS.Mode)
	require.Empty(t, c.TLS.CertFile)
	require.Empty(t, c.TLS.KeyFile)
	require.NotNil(t, c.TLS.ExtraSANs)
	require.Empty(t, c.TLS.ExtraSANs)
	require.Equal(t, "C:/AVCSData", c.Storage.DataDir)
	require.Equal(t, 64, c.Limits.MaxJSONBodyMB)
	require.Equal(t, 64, c.Limits.MaxConcurrentChunkUploads)
	require.Equal(t, 90, c.Security.TokenTTLDays)
	require.Equal(t, 5, c.Security.LoginMaxFailures)
	require.Equal(t, 15, c.Security.LoginLockoutMinutes)
	require.Equal(t, 20, c.Security.LoginMaxFailuresPerIP)
	require.Equal(t, "0 3 * * 0", c.GC.Schedule)
	require.Empty(t, c.Backup.Dest)
	require.Empty(t, c.Backup.Schedule)
	require.Equal(t, 14, c.Backup.Keep)
	require.Equal(t, 7, c.Events.RetentionDays)
	require.Equal(t, "info", c.Log.Level)
	require.NoError(t, c.Validate(), "the defaults must be valid")
}

func TestEmptyFileGivesDefaults(t *testing.T) {
	for _, src := range []string{"", "\n", "# only a comment\n", "[server]\n"} {
		got, err := config.Parse([]byte(src))
		require.NoError(t, err, "%q", src)
		require.Equal(t, config.Default(), got, "%q", src)
	}
}

func TestPartialFileKeepsOtherDefaults(t *testing.T) {
	got, err := config.Parse([]byte(`
[server]
listen = "127.0.0.1:9000"
name = "Моя студия"

[tls]
extra_sans = ["vcs.local", "10.0.0.5"]

[security]
token_ttl_days = 30

[log]
level = "debug"
`))
	require.NoError(t, err)

	want := config.Default()
	want.Server.Listen = "127.0.0.1:9000"
	want.Server.Name = "Моя студия"
	want.TLS.ExtraSANs = []string{"vcs.local", "10.0.0.5"}
	want.Security.TokenTTLDays = 30
	want.Log.Level = "debug"
	require.Equal(t, want, got)
}

func TestUnknownKeysAreErrorsThatNameTheKey(t *testing.T) {
	cases := map[string]string{
		"server.lisen":         "[server]\nlisen = \"x\"\n",
		"toplevel":             "toplevel = 1\n",
		"unknown_table":        "[unknown_table]\na = 1\n",
		"limits.max_json_body": "[limits]\nmax_json_body = 1\n",
		"tls.extra_sans_x":     "[tls]\nextra_sans_x = []\n",
	}
	for key, src := range cases {
		t.Run(key, func(t *testing.T) {
			_, err := config.Parse([]byte(src))
			var ce *config.Error
			require.ErrorAs(t, err, &ce)
			require.True(t, ce.HasKey(key), "problems: %v", ce.Problems)
			require.Contains(t, err.Error(), key)
			require.Contains(t, err.Error(), "неизвестный ключ")
		})
	}
}

func TestAllUnknownKeysAreReported(t *testing.T) {
	_, err := config.Parse([]byte("[server]\nlisen = \"x\"\n[log]\nlevl = \"info\"\n"))
	var ce *config.Error
	require.ErrorAs(t, err, &ce)
	require.True(t, ce.HasKey("server.lisen"))
	require.True(t, ce.HasKey("log.levl"))
}

func TestWrongTypesNameTheKey(t *testing.T) {
	cases := []struct{ key, src, want string }{
		{"server.listen", "[server]\nlisten = 5\n", "целое число"},
		{"limits.max_json_body_mb", "[limits]\nmax_json_body_mb = \"много\"\n", "строка"},
		{"limits.max_concurrent_chunk_uploads", "[limits]\nmax_concurrent_chunk_uploads = true\n", "логическое значение"},
		{"security.token_ttl_days", "[security]\ntoken_ttl_days = 1.5\n", "дробное число"},
		{"tls.extra_sans", "[tls]\nextra_sans = \"a\"\n", "строка"},
		{"log.level", "[log]\nlevel = 3\n", "целое число"},
		{"backup.keep", "[backup]\nkeep = \"14\"\n", "строка"},
	}
	for _, c := range cases {
		t.Run(c.key, func(t *testing.T) {
			_, err := config.Parse([]byte(c.src))
			var ce *config.Error
			require.ErrorAs(t, err, &ce)
			require.True(t, ce.HasKey(c.key), "problems: %v", ce.Problems)
			require.Contains(t, err.Error(), c.key)
			require.Contains(t, err.Error(), "неверный тип")
			require.Contains(t, err.Error(), c.want)
		})
	}
}

func TestSyntaxErrorsShowTheLine(t *testing.T) {
	_, err := config.Parse([]byte("[server]\nlisten = \"a\"\n[log\nlevel = \"info\"\n"))
	var ce *config.Error
	require.ErrorAs(t, err, &ce)
	require.Regexp(t, `синтаксическая ошибка около строки [34]`, err.Error(), "the line is near the mistake")

	// A repeated key: the message of the decoder names the key.
	_, err = config.Parse([]byte("[server]\nname = \"a\"\nname = \"b\"\n"))
	require.ErrorAs(t, err, &ce)
	require.Contains(t, err.Error(), "server.name")
	require.Contains(t, err.Error(), "около строки 3")
}

func TestValidation(t *testing.T) {
	cases := []struct{ key, src string }{
		{"server.listen", "[server]\nlisten = \"7443\"\n"},
		{"server.listen", "[server]\nlisten = \"host:0\"\n"},
		{"server.listen", "[server]\nlisten = \"host:70000\"\n"},
		{"server.listen", "[server]\nlisten = \"host:http\"\n"},
		{"server.listen", "[server]\nlisten = \"\"\n"},
		{"server.public_url", "[server]\npublic_url = \"vcs.local:7443\"\n"},
		{"server.public_url", "[server]\npublic_url = \"\"\n"},
		{"server.public_url", "[server]\npublic_url = \"http://vcs.local:7443\"\n"},
		{"server.public_url", "[server]\npublic_url = \"https://vcs.local:7443/api\"\n"},
		{"server.public_url", "[server]\npublic_url = \"https://user@vcs.local\"\n"},
		{"server.public_url", "[tls]\nmode = \"none\"\n[server]\npublic_url = \"ftp://vcs.local\"\n"},
		{"server.name", "[server]\nname = \"  \"\n"},
		{"server.min_client_version", "[server]\nmin_client_version = \"1.0\"\n"},
		{"server.min_client_version", "[server]\nmin_client_version = \"v1.0.0\"\n"},
		{"server.min_client_version", "[server]\nmin_client_version = \"1.0.0-beta\"\n"},
		{"tls.mode", "[tls]\nmode = \"letsencrypt\"\n"},
		{"tls.cert_file", "[tls]\nmode = \"files\"\nkey_file = \"/k.pem\"\n"},
		{"tls.key_file", "[tls]\nmode = \"files\"\ncert_file = \"/c.pem\"\n"},
		{"tls.extra_sans", "[tls]\nextra_sans = [\"\"]\n"},
		{"tls.extra_sans", "[tls]\nextra_sans = [\"bad name\"]\n"},
		{"storage.data_dir", "[storage]\ndata_dir = \"\"\n"},
		{"limits.max_json_body_mb", "[limits]\nmax_json_body_mb = 0\n"},
		{"limits.max_json_body_mb", "[limits]\nmax_json_body_mb = 100000\n"},
		{"limits.max_concurrent_chunk_uploads", "[limits]\nmax_concurrent_chunk_uploads = 0\n"},
		{"limits.max_concurrent_chunk_uploads", "[limits]\nmax_concurrent_chunk_uploads = 5000\n"},
		{"security.token_ttl_days", "[security]\ntoken_ttl_days = 0\n"},
		{"security.token_ttl_days", "[security]\ntoken_ttl_days = 4000\n"},
		{"security.login_max_failures", "[security]\nlogin_max_failures = 0\n"},
		{"security.login_lockout_minutes", "[security]\nlogin_lockout_minutes = -1\n"},
		{"security.login_max_failures_per_ip", "[security]\nlogin_max_failures_per_ip = 0\n"},
		{"gc.schedule", "[gc]\nschedule = \"every day\"\n"},
		{"gc.schedule", "[gc]\nschedule = \"0 3 * *\"\n"},
		{"gc.schedule", "[gc]\nschedule = \"0 3 * * * *\"\n"},
		{"backup.schedule", "[backup]\ndest = \"/b\"\nschedule = \"61 * * * *\"\n"},
		{"backup.schedule", "[backup]\nschedule = \"0 4 * * *\"\n"},
		{"backup.dest", "[backup]\ndest = \"relative\"\n"}, // Parse keeps relative paths: they are an error here
		{"backup.keep", "[backup]\nkeep = 0\n"},
		{"events.retention_days", "[events]\nretention_days = 0\n"},
		{"log.level", "[log]\nlevel = \"trace\"\n"},
		{"log.level", "[log]\nlevel = \"INFO\"\n"},
	}
	for _, c := range cases {
		t.Run(c.key+"/"+strings.ReplaceAll(strings.TrimSpace(c.src), "\n", ";"), func(t *testing.T) {
			_, err := config.Parse([]byte(c.src))
			var ce *config.Error
			require.ErrorAs(t, err, &ce)
			require.True(t, ce.HasKey(c.key), "problems: %v", ce.Problems)
			require.Contains(t, err.Error(), c.key)
		})
	}
}

func TestValidValues(t *testing.T) {
	good := []string{
		"[server]\nlisten = \"127.0.0.1:1\"\n",
		"[server]\nlisten = \"[::1]:7443\"\n",
		"[server]\nlisten = \":7443\"\n",
		"[server]\nlisten = \"vcs.local:65535\"\n",
		"[server]\npublic_url = \"https://10.0.0.5:7443\"\n",
		"[server]\npublic_url = \"https://vcs.local\"\n",
		"[server]\npublic_url = \"https://vcs.local:7443/\"\n",
		"[server]\npublic_url = \"https://[::1]:7443\"\n",
		"[server]\nmin_client_version = \"12.0.345\"\n",
		"[tls]\nmode = \"none\"\n[server]\npublic_url = \"http://localhost:7443\"\n",
		"[tls]\nmode = \"none\"\n[server]\npublic_url = \"https://vcs.local\"\n",
		"[tls]\nmode = \"files\"\ncert_file = \"C:\\\\tls\\\\c.pem\"\nkey_file = \"/etc/avcs/k.pem\"\n",
		"[storage]\ndata_dir = \"/var/lib/avcs\"\n",
		"[storage]\ndata_dir = \"D:\\\\AVCS\\\\data\"\n",
		"[storage]\ndata_dir = \"\\\\\\\\nas\\\\avcs\"\n",
		"[gc]\nschedule = \"\"\n",
		"[gc]\nschedule = \"*/15 0-5 1,15 * 1-5\"\n",
		"[backup]\ndest = \"E:/backup\"\nschedule = \"30 2 * * *\"\nkeep = 1\n",
		"[backup]\ndest = \"E:/backup\"\n",
		"[limits]\nmax_json_body_mb = 1024\nmax_concurrent_chunk_uploads = 1\n",
		"[log]\nlevel = \"error\"\n",
	}
	for _, src := range good {
		_, err := config.Parse([]byte(src))
		require.NoError(t, err, "%q", src)
	}
}

func TestAllProblemsAreReportedTogether(t *testing.T) {
	_, err := config.Parse([]byte(`
[server]
listen = "nope"
min_client_version = "x"
[log]
level = "loud"
[security]
token_ttl_days = 0
`))
	var ce *config.Error
	require.ErrorAs(t, err, &ce)
	require.Len(t, ce.Problems, 4)
	for _, k := range []string{"server.listen", "server.min_client_version", "log.level", "security.token_ttl_days"} {
		require.True(t, ce.HasKey(k), k)
	}
	require.Equal(t, 4, strings.Count(err.Error(), "\n  - "))
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(dir, "missing.toml")
		_, err := config.Load(path)
		require.ErrorContains(t, err, "файл конфигурации не найден")
		require.ErrorContains(t, err, path)
		require.ErrorContains(t, err, "--config")
	})

	t.Run("valid file", func(t *testing.T) {
		path := filepath.Join(dir, "ok.toml")
		require.NoError(t, os.WriteFile(path, []byte("[server]\nname = \"Тест\"\n"), 0o600))
		c, err := config.Load(path)
		require.NoError(t, err)
		require.Equal(t, "Тест", c.Server.Name)
	})

	t.Run("errors carry the path", func(t *testing.T) {
		path := filepath.Join(dir, "bad.toml")
		require.NoError(t, os.WriteFile(path, []byte("[server]\nlisen = 1\n"), 0o600))
		_, err := config.Load(path)
		var ce *config.Error
		require.ErrorAs(t, err, &ce)
		require.Equal(t, path, ce.Path)
		require.ErrorContains(t, err, path)
		require.ErrorContains(t, err, "server.lisen")
	})

	t.Run("relative paths are resolved against the file", func(t *testing.T) {
		path := filepath.Join(dir, "rel.toml")
		src := "[storage]\ndata_dir = \"data\"\n[tls]\nmode = \"files\"\ncert_file = \"tls/c.pem\"\nkey_file = \"/abs/k.pem\"\n" +
			"[backup]\ndest = \"..\\\\backups\"\n"
		require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
		c, err := config.Load(path)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(dir, "data"), c.Storage.DataDir)
		require.Equal(t, filepath.Join(dir, "tls", "c.pem"), c.TLS.CertFile)
		require.Equal(t, "/abs/k.pem", c.TLS.KeyFile, "an absolute path stays as it is")
		require.True(t, config.IsAbsolute(c.Backup.Dest))
	})

	t.Run("a directory is not a config", func(t *testing.T) {
		_, err := config.Load(dir)
		require.Error(t, err)
	})
}

func TestIsAbsolute(t *testing.T) {
	for p, want := range map[string]bool{
		"C:/AVCSData": true, `C:\AVCS`: true, "d:/x": true, "/var/lib/avcs": true, `\\nas\share`: true, `\rooted`: true,
		"": false, "data": false, "./data": false, `..\x`: false, "C:": false, "C:data": false, "1:/x": false,
	} {
		require.Equal(t, want, config.IsAbsolute(p), p)
	}
}

func TestParseSchedule(t *testing.T) {
	s, err := config.ParseSchedule("")
	require.NoError(t, err)
	require.Nil(t, s, "an empty schedule is switched off")
	s, err = config.ParseSchedule("   ")
	require.NoError(t, err)
	require.Nil(t, s)

	s, err = config.ParseSchedule("0 3 * * 0") // Sundays at 03:00
	require.NoError(t, err)
	next := s.Next(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)) // a Tuesday
	require.Equal(t, time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC), next)

	_, err = config.ParseSchedule("0 3 * *")
	require.Error(t, err)
}

func TestAccessors(t *testing.T) {
	c := config.Default()
	require.Equal(t, 90*24*time.Hour, c.TokenTTL())
	require.Equal(t, 15*time.Minute, c.LoginLockout())
	require.Equal(t, 7*24*time.Hour, c.EventRetention())
	require.Equal(t, int64(64<<20), c.MaxJSONBodyBytes())
	c.Limits.MaxJSONBodyMB = 1024
	require.Equal(t, int64(1<<30), c.MaxJSONBodyBytes())
}

func TestDefaultPathIsNextToTheExecutable(t *testing.T) {
	p, err := config.DefaultPath()
	require.NoError(t, err)
	exe, err := os.Executable()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(filepath.Dir(exe), "avcs-server.toml"), p)
}

func TestErrorTextIsRussianAndListsEveryProblem(t *testing.T) {
	e := &config.Error{Path: "C:/AVCS/avcs-server.toml", Problems: []config.Problem{
		{Key: "log.level", Message: "плохое значение"},
		{Message: "общая ошибка"},
	}}
	require.Equal(t, "ошибка в конфигурации C:/AVCS/avcs-server.toml:\n  - ключ \"log.level\": плохое значение\n  - общая ошибка", e.Error())
	require.False(t, e.HasKey("server.name"))
}
