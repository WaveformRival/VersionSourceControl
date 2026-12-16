package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/config"
	"avcs/pkg/rpcproto"
)

func env(vars map[string]string) config.Env {
	return config.Env{
		Getenv: func(k string) string { return vars[k] },
		SID:    func() (string, error) { return "S-1-5-21-1", nil },
	}
}

func TestProductionDefaults(t *testing.T) {
	home := t.TempDir()
	c, err := config.Load(env(map[string]string{"LOCALAPPDATA": home}))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, "AVCS"), c.Home)
	require.Equal(t, `\\.\pipe\avcs-agent-S-1-5-21-1`, c.PipeName)
	require.Equal(t, `Local\AVCS-Agent-S-1-5-21-1`, c.InstanceName)
	require.False(t, c.MemoryCreds)
	require.False(t, c.NoAutostart)
	require.Equal(t, filepath.Join(home, "AVCS", "agent.db"), c.DBPath())
	require.Equal(t, filepath.Join(home, "AVCS", "logs", "agent.log"), c.LogPath())
	require.Equal(t, filepath.Join(home, "AVCS", "agent-endpoint.json"), c.EndpointPath())
}

func TestTestVariablesOverride(t *testing.T) {
	home := t.TempDir()
	c, err := config.Load(env(map[string]string{
		rpcproto.EnvAgentHome: home, rpcproto.EnvPipeName: `\\.\pipe\avcs-test-1`,
		rpcproto.EnvCredsStorage: "memory", rpcproto.EnvNoAutostart: "1",
	}))
	require.NoError(t, err)
	require.Equal(t, home, c.Home)
	require.Equal(t, `\\.\pipe\avcs-test-1`, c.PipeName)
	require.Equal(t, `Local\AVCS-Agent-____pipe_avcs-test-1`, c.InstanceName, "two test agents of one user must not share the mutex")
	require.True(t, c.MemoryCreds)
	require.True(t, c.NoAutostart)
}

func TestBadEnvironment(t *testing.T) {
	_, err := config.Load(env(nil))
	require.ErrorContains(t, err, "LOCALAPPDATA")
	_, err = config.Load(env(map[string]string{rpcproto.EnvAgentHome: "relative"}))
	require.ErrorContains(t, err, "absolute")
}

func TestEnsureDirs(t *testing.T) {
	c, err := config.Load(env(map[string]string{rpcproto.EnvAgentHome: filepath.Join(t.TempDir(), "a", "b")}))
	require.NoError(t, err)
	require.NoError(t, c.EnsureDirs())
	require.DirExists(t, filepath.Join(c.Home, "logs"))
	require.DirExists(t, c.RevisionsPath())
	require.NoError(t, c.EnsureDirs(), "twice")
}
