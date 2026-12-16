//go:build windows && integration

package workspace_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/app"
	"avcs/internal/agent/config"
	"avcs/internal/agent/creds"
	"avcs/internal/testutil"
	"avcs/pkg/agentclient"
	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

// startAgent runs an agent in the process and returns a logged-in desktop client and its stop.
func startAgent(t *testing.T, home string, tokens *creds.Memory) (*agentclient.Client, *config.Config, func()) {
	t.Helper()
	pipe := `\\.\pipe\avcs-test-` + uuid.NewString()
	cfg, err := config.Load(config.Env{Getenv: func(k string) string {
		return map[string]string{rpcproto.EnvAgentHome: home, rpcproto.EnvPipeName: pipe, rpcproto.EnvCredsStorage: "memory"}[k]
	}})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() {
		done <- app.Run(ctx, app.Options{Config: cfg, Version: "1.0.0", Creds: tokens, Ready: func(rpcproto.Endpoint) { close(ready) }})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("the agent did not start: %v", err)
	}
	c, err := agentclient.Dial(t.Context(), pipe)
	require.NoError(t, err)
	require.NoError(t, c.Call(t.Context(), rpcproto.MethodAgentHello, rpcproto.HelloParams{Client: rpcproto.ClientDesktop}, nil, nil))
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		_ = c.Close() // the agent may have closed it
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(20 * time.Second):
			t.Fatal("the agent did not stop")
		}
	}
	t.Cleanup(stop)
	return c, cfg, stop
}

// T3.3: the agent opens the working copies of agent.db; list, find, info and
// remove work over the pipe, and remove unregisters on the server.
func TestWorkspaceMethodsOverThePipe(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	home, tokens := t.TempDir(), creds.NewMemory()

	c, cfg, stop := startAgent(t, home, tokens)
	call := func(method string, params, out any) error { return c.Call(t.Context(), method, params, out, nil) }
	require.NoError(t, call(rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: srv.URL, Fingerprint: srv.Pin}, nil))
	require.NoError(t, call(rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: srv.URL, Login: "admin", Password: testutil.TestPassword}, nil))
	stop()

	// A working copy, as workspace.create (T3.9) will leave it.
	st := newStore(t, cfg.DBPath())
	row, w := add(t, st, "Villa")
	require.NoError(t, w.Close(t.Context()))
	_, err := st.DB().ExecContext(t.Context(), `UPDATE workspaces SET server_url = ?`, srv.URL)
	require.NoError(t, err)

	c, _, _ = startAgent(t, home, tokens)
	call = func(method string, params, out any) error { return c.Call(t.Context(), method, params, out, nil) }
	body, err := json.Marshal(map[string]string{"id": row.ID, "name": "Villa", "host_name": "PC", "root_path": row.RootPath, "branch": "main"})
	require.NoError(t, err)
	var res rpcproto.ServerCallResult
	require.NoError(t, call(rpcproto.MethodServerCall, rpcproto.ServerCallParams{
		ServerURL: srv.URL, Method: http.MethodPost, Path: "/api/v1/repos/villa/workspaces", Body: body}, &res))
	require.Equal(t, http.StatusCreated, res.Status, string(res.Body))

	var list rpcproto.WorkspacesResult
	require.NoError(t, call(rpcproto.MethodWorkspaceList, rpcproto.Empty{}, &list))
	require.Len(t, list.Workspaces, 1)
	require.Equal(t, "admin", list.Workspaces[0].UserLogin)
	var info rpcproto.WorkspaceInfo
	require.NoError(t, call(rpcproto.MethodWorkspaceFind, rpcproto.WorkspaceFindParams{Path: filepath.ToSlash(row.RootPath) + "/Content/a.uasset"}, &info))
	require.Equal(t, row.ID, info.ID)
	require.Eventually(t, func() bool {
		require.NoError(t, call(rpcproto.MethodWorkspaceInfo, rpcproto.WorkspaceIDParams{WorkspaceID: row.ID}, &info))
		return info.Connection == rpcproto.ConnOnline
	}, 20*time.Second, 50*time.Millisecond)

	// the files are scanned in the background and on workspace.refresh
	require.NoError(t, os.WriteFile(filepath.Join(row.RootPath, "new.txt"), []byte("new"), 0o600))
	require.NoError(t, call(rpcproto.MethodWorkspaceRefresh, rpcproto.WorkspaceRefreshParams{WorkspaceID: row.ID, OpID: uuid.NewString()}, nil))
	require.NoError(t, call(rpcproto.MethodWorkspaceInfo, rpcproto.WorkspaceIDParams{WorkspaceID: row.ID}, &info))
	require.NotNil(t, info.LastScanAt)
	require.Equal(t, 1, info.ChangeCount)

	var status rpcproto.StatusResult
	require.NoError(t, call(rpcproto.MethodStatusGet, rpcproto.StatusParams{WorkspaceID: row.ID, Paths: []string{row.RootPath}}, &status))
	require.Len(t, status.Files, 1)
	require.Equal(t, rpcproto.LocalAdded, status.Files[0].Local)
	var changes rpcproto.ChangesResult
	require.NoError(t, call(rpcproto.MethodChangesList, rpcproto.WorkspaceIDParams{WorkspaceID: row.ID}, &changes))
	require.Len(t, changes.Changes, 1)
	var incoming rpcproto.IncomingResult
	require.NoError(t, call(rpcproto.MethodIncomingList, rpcproto.WorkspaceIDParams{WorkspaceID: row.ID}, &incoming))
	require.Empty(t, incoming.Items)

	err = call(rpcproto.MethodAuthRemoveServer, rpcproto.ServerParams{ServerURL: srv.URL}, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeInvalidParams), "a server with a working copy stays: %v", err)

	require.NoError(t, call(rpcproto.MethodWorkspaceRemove, rpcproto.WorkspaceRemoveParams{WorkspaceID: row.ID}, nil))
	require.NoError(t, call(rpcproto.MethodWorkspaceList, rpcproto.Empty{}, &list))
	require.Empty(t, list.Workspaces)
	require.NoError(t, call(rpcproto.MethodServerCall, rpcproto.ServerCallParams{
		ServerURL: srv.URL, Method: http.MethodGet, Path: "/api/v1/repos/villa/workspaces"}, &res))
	var registered struct{ Workspaces []api.Workspace }
	require.NoError(t, json.Unmarshal(res.Body, &registered))
	require.Empty(t, registered.Workspaces, "the registration is removed on the server")
}
