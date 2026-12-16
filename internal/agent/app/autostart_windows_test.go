//go:build windows

package app_test

import (
	"archive/zip"
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"

	"avcs/internal/agent/app"
	"avcs/internal/agent/autostart"
	"avcs/pkg/rpcproto"
)

// testRunKeys returns registry keys of this test with the agent "installed";
// the real Run key is never touched.
func testRunKeys(t *testing.T) autostart.Run {
	t.Helper()
	base := `Software\AVCS-test-` + uuid.NewString()
	r := autostart.Run{RunKey: base + `\Run`, InstallKey: base + `\Install`}
	t.Cleanup(func() {
		for _, k := range []string{r.RunKey, r.InstallKey, base} {
			_ = registry.DeleteKey(registry.CURRENT_USER, k) // a key the test did not create is absent
		}
	})
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.InstallKey, registry.SET_VALUE)
	require.NoError(t, err)
	require.NoError(t, k.SetStringValue("InstallDir", `C:\AVCS`))
	require.NoError(t, k.Close())
	return r
}

func runValueExists(t *testing.T, r autostart.Run) bool {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, r.RunKey, registry.QUERY_VALUE)
	require.NoError(t, err)
	defer func() { require.NoError(t, k.Close()) }()
	_, _, err = k.GetStringValue(autostart.ValueName)
	if err != nil {
		require.ErrorIs(t, err, fs.ErrNotExist)
		return false
	}
	return true
}

// T3.14: the start puts the setting into effect, and agent.settings.set changes it.
func TestAutostartFollowsTheSetting(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	keys := testRunKeys(t)
	ctx, cancel := context.WithCancel(t.Context())
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- app.Run(ctx, app.Options{Config: cfg, Version: "1", Autostart: keys,
			Ready: func(rpcproto.Endpoint) { close(ready) }})
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	select {
	case <-ready:
	case <-time.After(15 * time.Second):
		t.Fatal("the agent did not start")
	}
	require.True(t, runValueExists(t, keys), "autostart is on by default")

	c := (&agent{cfg: cfg}).client(t, rpcproto.ClientDesktop)
	for _, on := range []bool{false, true} {
		require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentSettingsSet, rpcproto.SettingsPatch{Autostart: &on}, nil, nil))
		require.Equal(t, on, runValueExists(t, keys))
	}
}

func TestDiagnosticsZip(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	a := start(t, cfg, nil)
	c := a.client(t, rpcproto.ClientDesktop)
	dest := filepath.Join(t.TempDir(), "diag.zip")

	for range 2 { // the second time it replaces the file
		var res rpcproto.WrittenPathResult
		require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentDiagnostics, rpcproto.DiagnosticsParams{DestPath: dest}, &res, nil))
		require.Equal(t, dest, res.WrittenPath)
	}
	z, err := zip.OpenReader(dest)
	require.NoError(t, err)
	defer func() { require.NoError(t, z.Close()) }()
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	require.ElementsMatch(t, []string{"agent.db", "logs/agent.log"}, names)

	leftovers, err := filepath.Glob(filepath.Join(cfg.Home, "diag-*"))
	require.NoError(t, err)
	require.Empty(t, leftovers)

	for _, bad := range []string{"", "diag.zip", filepath.Join(cfg.Home, "agent.db"), filepath.Join(t.TempDir(), "no", "diag.zip")} {
		err := c.Call(t.Context(), rpcproto.MethodAgentDiagnostics, rpcproto.DiagnosticsParams{DestPath: bad}, nil, nil)
		require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams), "%q: %v", bad, err)
	}
}
