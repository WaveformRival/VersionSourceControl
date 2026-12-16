package services

import (
	"bytes"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/rpcproto"
)

func TestTrayState(t *testing.T) {
	ws := func(c rpcproto.Connection, incoming int) rpcproto.WorkspaceInfo {
		return rpcproto.WorkspaceInfo{Connection: c, IncomingCount: incoming}
	}
	online, incoming, offline := ws(rpcproto.ConnOnline, 0), ws(rpcproto.ConnOnline, 2), ws(rpcproto.ConnOffline, 1)
	busy := online
	busy.BusyOp = &rpcproto.BusyOp{}
	for name, c := range map[string]struct {
		list    []rpcproto.WorkspaceInfo
		syncing bool
		want    TrayState
	}{
		"no working copies":            {nil, false, TrayNormal},
		"all received":                 {[]rpcproto.WorkspaceInfo{online}, false, TrayNormal},
		"incoming":                     {[]rpcproto.WorkspaceInfo{online, incoming}, false, TrayIncoming},
		"an error outweighs incoming":  {[]rpcproto.WorkspaceInfo{offline, incoming}, false, TrayError},
		"a sync outweighs an error":    {[]rpcproto.WorkspaceInfo{offline}, true, TraySyncing},
		"a busy copy is synchronizing": {[]rpcproto.WorkspaceInfo{busy}, false, TraySyncing},
	} {
		require.Equal(t, c.want, trayState(c.list, c.syncing), name)
	}
}

func TestTrayObserve(t *testing.T) {
	tray := NewTray(TrayDeps{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	event := func(name, data string) {
		tray.Observe(EventAgent, AgentEvent{Event: name, Data: []byte(data)})
	}
	due := func() bool {
		select {
		case <-tray.dirty:
			return true
		default:
			return false
		}
	}

	event(rpcproto.EventOpProgress, `{"op_id":"a"}`)
	require.True(t, due())
	event(rpcproto.EventOpProgress, `{"op_id":"a"}`)
	require.False(t, due(), "progress of a known operation changes nothing")
	require.Len(t, tray.running, 1)
	event(rpcproto.EventOpFinished, `{"op_id":"a"}`)
	require.True(t, due())
	require.Empty(t, tray.running)

	event(rpcproto.EventOpProgress, `{"op_id":"b"}`)
	tray.Observe(EventReconnected, nil)
	require.Empty(t, tray.running)

	event(rpcproto.EventNotification, `{"kind":"commit","title":"t","workspace_id":"w"}`)
	require.Equal(t, "w", (<-tray.notifications).WorkspaceID)
}

func TestReadUISettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop.json")
	got, err := ReadUISettings(path)
	require.NoError(t, err)
	require.True(t, got.MinimizeToTray)

	require.NoError(t, os.WriteFile(path, []byte(`{"language":"en"}`), 0o600))
	got, err = ReadUISettings(path)
	require.NoError(t, err)
	require.True(t, got.MinimizeToTray)

	require.NoError(t, os.WriteFile(path, []byte(`{"minimize_to_tray":false}`), 0o600))
	got, err = ReadUISettings(path)
	require.NoError(t, err)
	require.False(t, got.MinimizeToTray)

	require.NoError(t, os.WriteFile(path, []byte(`{`), 0o600))
	got, err = ReadUISettings(path)
	require.Error(t, err)
	require.True(t, got.MinimizeToTray)
}

func TestTrayIcons(t *testing.T) {
	source, err := os.ReadFile("../build/appicon.png")
	require.NoError(t, err)
	icons, err := TrayIcons(source)
	require.NoError(t, err)
	require.Len(t, icons, 4)
	for state, raw := range icons {
		img, err := png.Decode(bytes.NewReader(raw))
		require.NoError(t, err)
		require.Equal(t, trayIconSize, img.Bounds().Dx())
		if state != TrayNormal {
			require.NotEqual(t, icons[TrayNormal], raw)
		}
	}
}
