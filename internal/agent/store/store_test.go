package store_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/store"
	"avcs/internal/clock"
	"avcs/pkg/rpcproto"
)

func open(t *testing.T, path string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), path, clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() }) // a second Close in a test is harmless
	return s
}

func TestSchemaOfSpec(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "agent.db"))
	rows, err := s.DB().QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	require.NoError(t, err)
	var names []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		names = append(names, n)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Equal(t, []string{"schema_migrations", "servers", "settings", "workspaces"}, names)

	// root_path is unique without regard to case (04 §2.1)
	_, err = s.DB().ExecContext(t.Context(), `INSERT INTO servers (url, added_at) VALUES ('https://a:7443', 'x')`)
	require.NoError(t, err)
	_, err = s.DB().ExecContext(t.Context(), `INSERT INTO workspaces (id, root_path, server_url, repo, name, created_at) VALUES ('1', 'D:\Villa', 'https://a:7443', 'r', 'n', 'x')`)
	require.NoError(t, err)
	_, err = s.DB().ExecContext(t.Context(), `INSERT INTO workspaces (id, root_path, server_url, repo, name, created_at) VALUES ('2', 'd:\villa', 'https://a:7443', 'r', 'n', 'x')`)
	require.Error(t, err)
	// and the server must exist
	_, err = s.DB().ExecContext(t.Context(), `INSERT INTO workspaces (id, root_path, server_url, repo, name, created_at) VALUES ('3', 'E:\x', 'https://none', 'r', 'n', 'x')`)
	require.Error(t, err)
}

func TestReopenKeepsDataAndMigratesOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	s := open(t, path)
	_, err := s.Patch(t.Context(), rpcproto.SettingsPatch{TransferParallel: ptr(4)})
	require.NoError(t, err)
	require.NoError(t, s.Close())

	s = open(t, path)
	got, err := s.Settings(t.Context())
	require.NoError(t, err)
	require.Equal(t, 4, got.TransferParallel)
	var n int
	require.NoError(t, s.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM schema_migrations`).Scan(&n))
	require.Equal(t, 1, n)
}

func ptr[T any](v T) *T { return &v }

func TestSettingsDefaults(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "agent.db"))
	got, err := s.Settings(t.Context())
	require.NoError(t, err)
	require.Equal(t, rpcproto.Settings{Autostart: true, TransferParallel: 8, BandwidthLimitMbps: 0, FullRescanMinutes: 10, Notifications: true}, got)
}

func TestSettingsPatch(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "agent.db"))
	got, err := s.Patch(t.Context(), rpcproto.SettingsPatch{Autostart: ptr(false), BandwidthLimitMbps: ptr(50)})
	require.NoError(t, err)
	require.False(t, got.Autostart)
	require.Equal(t, 50, got.BandwidthLimitMbps)
	require.Equal(t, 8, got.TransferParallel, "the fields that are not set stay")
	again, err := s.Settings(t.Context())
	require.NoError(t, err)
	require.Equal(t, got, again)
}

func TestSettingsRanges(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "agent.db"))
	for name, p := range map[string]rpcproto.SettingsPatch{
		"transfer_parallelism": {TransferParallel: ptr(0)},
		"full_rescan_minutes":  {FullRescanMinutes: ptr(121)},
		"bandwidth_limit_mbps": {BandwidthLimitMbps: ptr(-1)},
	} {
		_, err := s.Patch(t.Context(), p)
		var ve *store.ValidationError
		require.ErrorAs(t, err, &ve, name)
		require.Equal(t, name, ve.Field)
	}
	for _, p := range []rpcproto.SettingsPatch{
		{TransferParallel: ptr(1)}, {TransferParallel: ptr(32)}, {FullRescanMinutes: ptr(1)}, {FullRescanMinutes: ptr(120)},
	} {
		_, err := s.Patch(t.Context(), p)
		require.NoError(t, err)
	}
	// a rejected patch changes nothing
	_, err := s.Patch(t.Context(), rpcproto.SettingsPatch{Autostart: ptr(false), TransferParallel: ptr(99)})
	require.Error(t, err)
	got, err := s.Settings(t.Context())
	require.NoError(t, err)
	require.True(t, got.Autostart)
}

func TestUnreadableValueKeepsTheDefault(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "agent.db"))
	_, err := s.DB().ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES ('transfer_parallelism', 'many'), ('unknown_key', '1')`)
	require.NoError(t, err)
	got, err := s.Settings(t.Context())
	require.NoError(t, err)
	require.Equal(t, 8, got.TransferParallel)
}
