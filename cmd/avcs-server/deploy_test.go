package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/config"
)

// The files of deploy/ are read by the server: a typo there must fail the build.
func TestShippedConfigsAreValid(t *testing.T) {
	example, err := config.Load(filepath.Join("..", "..", "deploy", "avcs-server.example.toml"))
	require.NoError(t, err)
	require.Equal(t, config.Default().Server.Listen, example.Server.Listen)
	require.Equal(t, config.Default().Backup.Keep, example.Backup.Keep)

	docker, err := config.Load(filepath.Join("..", "..", "deploy", "docker", "avcs-server.toml"))
	require.NoError(t, err)
	require.Equal(t, "0.0.0.0:7443", docker.Server.Listen)
	require.Equal(t, "/data", filepath.ToSlash(docker.Storage.DataDir))
}
