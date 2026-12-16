//go:build windows && integration

package workspace_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/creds"
	"avcs/internal/testutil"
	"avcs/pkg/rpcproto"
)

// A21 and A24 (08): the agent catches up on what happened while it was
// disconnected, and reloads the head of a server restored from a backup.
func TestA21A24ServerTracking(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	proxy := testutil.NewFlakyProxy(t, srv.Addr)
	url := "https://" + proxy.Addr()
	home, tokens := t.TempDir(), creds.NewMemory()

	c, cfg, stop := startAgent(t, home, tokens)
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: srv.Pin}, nil, nil))
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: url, Login: "admin", Password: testutil.TestPassword}, nil, nil))
	stop()
	st := newStore(t, cfg.DBPath())
	row, w := add(t, st, "Villa")
	require.NoError(t, w.Close(t.Context()))
	_, err := st.DB().ExecContext(t.Context(), `UPDATE workspaces SET server_url = ?`, url)
	require.NoError(t, err)
	// add() records the address of the unit tests in state.db as well
	setServerURL(t, row.RootPath, url)

	c, _, _ = startAgent(t, home, tokens)
	info := func() (out rpcproto.WorkspaceInfo) {
		require.NoError(t, c.Call(t.Context(), rpcproto.MethodWorkspaceInfo, rpcproto.WorkspaceIDParams{WorkspaceID: row.ID}, &out, nil))
		return out
	}
	until := func(what string, ok func(rpcproto.WorkspaceInfo) bool) {
		require.Eventually(t, func() bool { return ok(info()) }, 30*time.Second, 50*time.Millisecond, what)
	}
	head := func(id int64, incoming int) func(rpcproto.WorkspaceInfo) bool {
		return func(i rpcproto.WorkspaceInfo) bool {
			return i.HeadCommit != nil && *i.HeadCommit == id && i.IncomingCount == incoming
		}
	}
	until("the head of the new working copy", head(0, 0))

	proxy.SetEnabled(false)
	until("offline", func(i rpcproto.WorkspaceInfo) bool { return i.Connection == rpcproto.ConnOffline })
	a, b := "a", "b"
	srv.Commit(t, "villa", "one", testutil.Change{Path: "Content/a.uasset", New: &a})
	backup := srv.Backup(t)
	srv.Commit(t, "villa", "two", testutil.Change{Path: "Content/b.uasset", New: &b})
	last := srv.Commit(t, "villa", "three", testutil.Change{Path: "Content/c.uasset", New: &a})
	proxy.SetEnabled(true)
	until("A21: three commits caught up", head(last, 3))

	srv.Restore(t, backup)
	until("A24: the restored server", head(1, 1))

	// The server goes on from the restored state.
	next := srv.Commit(t, "villa", "again", testutil.Change{Path: "Content/a.uasset", Old: &a, New: &b},
		testutil.Change{Path: "Content/d.uasset", New: &b})
	until("after the restore", head(next, 2))
}
