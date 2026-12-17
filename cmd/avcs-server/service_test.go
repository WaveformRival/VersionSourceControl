package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/require"
)

// controlApp makes an app whose service manager and netsh are fakes.
func controlApp(t *testing.T, defaultConfig string, ctlErr error) (a *app, actions *[]string, netsh *[][]string, out *bytes.Buffer) {
	t.Helper()
	out = &bytes.Buffer{}
	actions, netsh = &[]string{}, &[][]string{}
	a = &app{
		stdout: out, stderr: &bytes.Buffer{},
		defaultConfigPath: func() (string, error) { return defaultConfig, nil },
		serviceControl: func(_ service.Service, action string) error {
			*actions = append(*actions, action)
			return ctlErr
		},
		runCommand: func(name string, args ...string) (string, error) {
			*netsh = append(*netsh, append([]string{name}, args...))
			return "Ok.", nil
		},
	}
	return a, actions, netsh, out
}

func TestServiceCommandsReachTheServiceManager(t *testing.T) {
	path := writeConfig(t, "[server]\nlisten = \"0.0.0.0:8443\"\n")
	for cmd, want := range map[string]string{cmdUninstall: "uninstall", cmdStart: "start", cmdStop: "stop"} {
		a, actions, netsh, out := controlApp(t, "", nil) // the default path is "": the config must not be read
		require.Equal(t, 0, a.run([]string{cmd}), cmd)
		require.Equal(t, []string{want}, *actions)
		require.Empty(t, *netsh)
		require.Contains(t, out.String(), "Служба")
	}

	a, actions, netsh, out := controlApp(t, "", nil)
	require.Equal(t, 0, a.run([]string{cmdInstall, "--config", path}))
	require.Equal(t, []string{"install"}, *actions)
	if runtime.GOOS == "windows" {
		require.Equal(t, [][]string{append([]string{"netsh"}, firewallArgs(8443)...)}, *netsh)
		require.Contains(t, out.String(), "порт 8443")
	} else {
		require.Empty(t, *netsh, "only Windows has this firewall")
	}
}

func TestInstallNeedsAnAbsoluteConfigPath(t *testing.T) {
	a, actions, _, _ := controlApp(t, "", nil)
	var stderr bytes.Buffer
	a.stderr = &stderr
	require.Equal(t, 1, a.run([]string{cmdInstall}))
	require.Contains(t, stderr.String(), "--config")
	stderr.Reset()
	require.Equal(t, 1, a.run([]string{cmdInstall, "--config", "relative.toml"}))
	require.Contains(t, stderr.String(), "абсолютным")
	require.Empty(t, *actions)
}

func TestServiceErrorIsReportedAndFirewallIsNotTouched(t *testing.T) {
	path := writeConfig(t, "")
	a, _, netsh, _ := controlApp(t, "", os.ErrPermission)
	var stderr bytes.Buffer
	a.stderr = &stderr
	require.Equal(t, 1, a.run([]string{cmdInstall, "--config", path}))
	require.Contains(t, stderr.String(), "от имени администратора")
	require.Empty(t, *netsh)
}

func TestFirewallFailureIsReported(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the firewall rule exists on Windows only")
	}
	path := writeConfig(t, "")
	a, _, _, _ := controlApp(t, "", nil)
	a.runCommand = func(string, ...string) (string, error) { return "access denied", errors.New("exit status 1") }
	var stderr bytes.Buffer
	a.stderr = &stderr
	require.Equal(t, 1, a.run([]string{cmdInstall, "--config", path}))
	require.Contains(t, stderr.String(), "правило брандмауэра не добавлено")
	require.Contains(t, stderr.String(), "access denied")
}

func TestServiceConfig(t *testing.T) {
	c := serviceConfig(`C:\AVCS\avcs-server.toml`)
	if runtime.GOOS == "windows" {
		require.Equal(t, "AVCSServer", c.Name)
	} else {
		require.Equal(t, "avcs-server", c.Name)
	}
	require.Equal(t, "AVCS Server", c.DisplayName)
	require.Equal(t, []string{"run", "--config", `C:\AVCS\avcs-server.toml`}, c.Arguments)
	require.Equal(t, []string{"run"}, serviceConfig("").Arguments)
	// The unit of Linux runs as the user of 07 §4.2; Windows keeps the local system.
	user := "avcs"
	if runtime.GOOS == "windows" {
		user = ""
	}
	require.Equal(t, user, c.UserName)
}

func TestListenPort(t *testing.T) {
	for in, want := range map[string]int{"0.0.0.0:7443": 7443, "[::]:80": 80, "host:65535": 65535} {
		n, err := listenPort(in)
		require.NoError(t, err, in)
		require.Equal(t, want, n)
	}
	for _, in := range []string{"7443", "host:", "host:0", "host:70000", "host:abc"} {
		_, err := listenPort(in)
		require.Error(t, err, in)
	}
}

func TestFirewallRuleText(t *testing.T) {
	args := strings.Join(firewallArgs(7443), " ")
	require.Equal(t, "advfirewall firewall add rule name=AVCS Server dir=in action=allow protocol=TCP localport=7443", args)
}

func TestProgramStopsTheServer(t *testing.T) {
	started := make(chan struct{})
	p := &program{run: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return nil
	}}
	require.NoError(t, p.Stop(nil), "stop before start does nothing")
	require.NoError(t, p.Start(nil))
	<-started
	require.NoError(t, p.Stop(nil))
}
