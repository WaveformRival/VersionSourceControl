package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/brand"
)

// result is what a run of the command line produced.
type result struct {
	code           int
	stdout, stderr string
}

// exec runs the command line with the given default config path.
func exec(t *testing.T, defaultConfig string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	a := &app{
		stdout: &out, stderr: &errOut,
		defaultConfigPath: func() (string, error) {
			if defaultConfig == "" {
				return "", errors.New("the default path must not be used")
			}
			return defaultConfig, nil
		},
	}
	code := a.run(args)
	return result{code: code, stdout: out.String(), stderr: errOut.String()}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "avcs-server.toml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func TestVersion(t *testing.T) {
	want := brand.ServerName + " " + brand.Version + "\n"
	for _, args := range [][]string{{"version"}, {"--version"}} {
		r := exec(t, "", args...)
		require.Equal(t, 0, r.code, args)
		require.Equal(t, want, r.stdout)
		require.Empty(t, r.stderr)
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}, {"run", "--help"}, {"init", "-h"}} {
		r := exec(t, "", args...)
		require.Equal(t, 0, r.code, args)
		require.Empty(t, r.stderr)
		for _, c := range commands {
			require.Contains(t, r.stdout, c.name, "every command is in the help")
		}
	}
}

func TestUsageErrorsExitWithOneAndPrintUsage(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no command", nil, "не указана команда"},
		{"unknown command", []string{"bogus"}, `неизвестная команда "bogus"`},
		{"unknown flag", []string{"run", "--nope"}, "неизвестный флаг -nope"},
		{"flag without value", []string{"run", "--config"}, "у флага нет значения: -config"},
		{"bad bool", []string{"fsck", "--deep=maybe"}, "неверное значение флага"},
		{"extra arguments", []string{"gc", "now", "please"}, "лишние аргументы: now please"},
		{"flag of another command", []string{"gc", "--deep"}, "неизвестный флаг -deep"},
		{"flag on a command without flags", []string{"stop", "--config", "x"}, "неизвестный флаг -config"},
		{"init without login", []string{"init"}, "--admin-login"},
		{"init with short password", []string{"init", "--admin-login", "a", "--admin-password", "short"}, "от 8 до 128"},
		{"init with long password", []string{"init", "--admin-login", "a", "--admin-password", strings.Repeat("x", 129)}, "от 8 до 128"},
		{"install without config", []string{"install"}, "--config"},
		{"install with a relative config", []string{"install", "--config", "avcs-server.toml"}, "абсолютным"},
		{"reset-password without login", []string{"reset-password"}, "--login"},
		{"version with an argument", []string{"version", "now"}, "лишние аргументы"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := exec(t, "", c.args...)
			require.Equal(t, 1, r.code)
			require.Empty(t, r.stdout)
			require.Contains(t, r.stderr, "ошибка: ")
			require.Contains(t, r.stderr, c.want)
			require.Contains(t, r.stderr, "Использование:", "the usage follows the error")
		})
	}
}

func TestPasswordWithMultibyteCharactersIsCountedInCharacters(t *testing.T) {
	// 8 characters, 16 bytes: valid.
	inv, err := parseArgs([]string{"init", "--admin-login", "admin", "--admin-password", "пароль12"})
	require.NoError(t, err)
	require.Equal(t, "пароль12", inv.AdminPassword)
	// 7 characters, 14 bytes: too short.
	_, err = parseArgs([]string{"init", "--admin-login", "admin", "--admin-password", "пароль1"})
	require.Error(t, err)
}

func TestParseArgs(t *testing.T) {
	abs := `C:\AVCS\avcs-server.toml`
	cases := []struct {
		name string
		args []string
		want invocation
	}{
		{"run", []string{"run"}, invocation{Command: "run"}},
		{"run with config", []string{"run", "--config", "a.toml"}, invocation{Command: "run", ConfigPath: "a.toml"}},
		{"single dash", []string{"run", "-config", "a.toml"}, invocation{Command: "run", ConfigPath: "a.toml"}},
		{"config with equals", []string{"run", "--config=a.toml"}, invocation{Command: "run", ConfigPath: "a.toml"}},
		{"init", []string{"init", "--admin-login", "admin"}, invocation{Command: "init", AdminLogin: "admin"}},
		{"init full", []string{"init", "--admin-login", "admin", "--admin-password", "s3cret-pass", "--config", "c.toml"},
			invocation{Command: "init", AdminLogin: "admin", AdminPassword: "s3cret-pass", ConfigPath: "c.toml"}},
		{"install", []string{"install", "--config", abs}, invocation{Command: "install", ConfigPath: abs}},
		{"install unix", []string{"install", "--config", "/etc/avcs/avcs-server.toml"},
			invocation{Command: "install", ConfigPath: "/etc/avcs/avcs-server.toml"}},
		{"uninstall", []string{"uninstall"}, invocation{Command: "uninstall"}},
		{"start", []string{"start"}, invocation{Command: "start"}},
		{"stop", []string{"stop"}, invocation{Command: "stop"}},
		{"backup", []string{"backup"}, invocation{Command: "backup"}},
		{"backup dest", []string{"backup", "--dest", `E:\backup`}, invocation{Command: "backup", Dest: `E:\backup`}},
		{"fsck", []string{"fsck"}, invocation{Command: "fsck"}},
		{"fsck deep fix", []string{"fsck", "--deep", "--fix"}, invocation{Command: "fsck", Deep: true, Fix: true}},
		{"fsck bool value", []string{"fsck", "--deep=false", "--fix=true"}, invocation{Command: "fsck", Fix: true}},
		{"gc", []string{"gc"}, invocation{Command: "gc"}},
		{"cert-info", []string{"cert-info", "--config", "c.toml"}, invocation{Command: "cert-info", ConfigPath: "c.toml"}},
		{"reset-password", []string{"reset-password", "--login", "ivan"}, invocation{Command: "reset-password", Login: "ivan"}},
		{"version", []string{"version"}, invocation{Command: "version"}},
		{"--version", []string{"--version"}, invocation{Command: "version"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseArgs(c.args)
			require.NoError(t, err)
			require.Equal(t, c.want, *got)
		})
	}
}

func TestEveryCommandOfThePlanExists(t *testing.T) {
	// The table of 07 §3.
	want := []string{"run", "init", "install", "uninstall", "start", "stop", "backup", "fsck", "gc", "cert-info", "reset-password", "version"}
	var got []string
	for _, c := range commands {
		got = append(got, c.name)
	}
	require.Equal(t, want, got)
}

func TestCommandsThatNeedAConfigReadIt(t *testing.T) {
	good := writeConfig(t, "")
	bad := writeConfig(t, "[server]\nlisen = \"x\"\n")
	for _, c := range commands {
		if !c.usesConfig || c.name == cmdCertInfo { // cert-info is a real command: see certinfo_test.go
			continue
		}
		args := map[string][]string{
			"init":           {"init", "--admin-login", "admin"},
			"reset-password": {"reset-password", "--login", "ivan"},
		}[c.name]
		if args == nil {
			args = []string{c.name}
		}
		t.Run(c.name+" with a broken config", func(t *testing.T) {
			// install wants an absolute path: the temp dir is absolute.
			r := exec(t, "", append(args, "--config", bad)...)
			require.Equal(t, 1, r.code)
			require.Contains(t, r.stderr, "server.lisen")
			require.Contains(t, r.stderr, "неизвестный ключ")
			require.NotContains(t, r.stderr, "ещё не реализована", "the config is checked first")
		})
		if c.name == cmdInit || c.name == cmdResetPassword || c.name == cmdGC || c.name == cmdFsck {
			continue // real commands: see setup_test.go and maintenance_test.go (the default data_dir must not be touched by a test)
		}
		t.Run(c.name+" with a good config reaches the command", func(t *testing.T) {
			r := exec(t, "", append(args, "--config", good)...)
			require.Equal(t, 1, r.code)
			require.Contains(t, r.stderr, "команда "+`"`+c.name+`"`+" ещё не реализована")
		})
	}
}

func TestMissingConfigFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.toml")
	r := exec(t, "", "run", "--config", missing)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "файл конфигурации не найден")
	require.Contains(t, r.stderr, missing)
}

func TestDefaultConfigIsUsedWithoutTheFlag(t *testing.T) {
	bad := writeConfig(t, "[log]\nlevel = \"loud\"\n")
	r := exec(t, bad, "backup")
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "log.level")

	good := writeConfig(t, "")
	r = exec(t, good, "backup") // a command that is still a stub: gc and fsck would open the default data_dir
	require.Contains(t, r.stderr, "ещё не реализована")
}

func TestDefaultConfigPathFailure(t *testing.T) {
	r := exec(t, "", "gc") // the helper's default path returns an error
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "the default path must not be used")
}

func TestServiceCommandsDoNotReadTheConfig(t *testing.T) {
	for _, name := range []string{"uninstall", "start", "stop"} {
		r := exec(t, "", name) // the default path is an error: it must not be asked
		require.Equal(t, 1, r.code)
		require.Contains(t, r.stderr, "ещё не реализована", name)
		require.NotContains(t, r.stderr, "the default path")
	}
}

func TestPasswordIsNotEchoed(t *testing.T) {
	good, _ := certConfig(t, "") // data_dir is a temporary directory
	r := exec(t, "", "init", "--admin-login", "admin", "--admin-password", "very-secret-pass", "--config", good)
	require.Equal(t, 0, r.code, r.stderr)
	require.NotContains(t, r.stdout+r.stderr, "very-secret-pass")
}

func TestInstallNeedsTheConfigToBeValid(t *testing.T) {
	bad := writeConfig(t, "[tls]\nmode = \"letsencrypt\"\n")
	r := exec(t, "", "install", "--config", bad)
	require.Equal(t, 1, r.code)
	require.Contains(t, r.stderr, "tls.mode")
}
