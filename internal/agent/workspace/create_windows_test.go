//go:build windows

package workspace_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/workspace"
	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

type creating struct {
	env
	srv *fakeServer
	r   *workspace.Registry
}

// newCreating is a registry without working copies and a fake server with the
// files of its head.
func newCreating(t *testing.T, files map[string]string) creating {
	t.Helper()
	srv := &fakeServer{head: 1, files: files, settings: api.RepoSettings{LockablePatterns: []string{"*.uasset"}}}
	web := httptest.NewServer(srv)
	t.Cleanup(web.Close)
	e := newEnv(t)
	require.NoError(t, e.st.EnsureServer(t.Context(), serverURL))
	require.NoError(t, e.st.SetServerUser(t.Context(), serverURL, "me", &api.User{ID: me}))
	client := serverclient.New(serverclient.Config{
		URL: web.URL, Token: func() string { return "t" }, RetryPauses: []time.Duration{},
	})
	r := workspace.NewRegistry(workspace.RegistryOptions{Store: e.st, Servers: fakeServers{client}})
	require.NoError(t, r.Open(t.Context()))
	r.Start(t.Context())
	t.Cleanup(func() { r.Close(context.Background()) })
	return creating{env: e, srv: srv, r: r}
}

func params(mode rpcproto.WorkspaceMode, root string) rpcproto.WorkspaceCreateParams {
	return rpcproto.WorkspaceCreateParams{ServerURL: serverURL, Repo: "villa", Branch: "main", RootPath: root, Mode: mode}
}

func (c creating) create(ctx context.Context, p rpcproto.WorkspaceCreateParams,
	progress func(rpcproto.Progress),
) (rpcproto.WorkspaceCreateResult, error) {
	return c.r.CreateCopy(ctx, p, uuid.NewString(), progress)
}

func (c creating) copies(t *testing.T) int {
	t.Helper()
	rows, err := c.st.Workspaces(t.Context())
	require.NoError(t, err)
	return len(rows)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestCreateChecksTheFolder(t *testing.T) {
	c := newCreating(t, map[string]string{"a.uasset": "a"})
	base := t.TempDir()
	first := filepath.Join(base, "projects", "Villa")
	res, err := c.create(t.Context(), params(rpcproto.ModeClone, first), nil)
	require.NoError(t, err)
	require.Equal(t, "Villa", res.Name, "the name of the folder")
	require.Empty(t, res.Warnings)

	full := filepath.Join(base, "full")
	write(t, filepath.Join(full, "x.txt"), "x")
	foreign := filepath.Join(base, "foreign")
	write(t, filepath.Join(foreign, ".avcs", "state.db"), "")
	for name, tc := range map[string]struct {
		mode rpcproto.WorkspaceMode
		root string
		code string
	}{
		"relative":          {rpcproto.ModeClone, `projects\x`, rpcproto.CodeInvalidParams},
		"mode":              {"copy", filepath.Join(base, "x"), rpcproto.CodeInvalidParams},
		"nothing to adopt":  {rpcproto.ModeAdopt, filepath.Join(base, "none"), rpcproto.CodeInvalidParams},
		"not empty":         {rpcproto.ModeClone, full, rpcproto.CodeRootNotEmpty},
		"a file":            {rpcproto.ModeClone, filepath.Join(full, "x.txt"), rpcproto.CodeRootNotEmpty},
		"the same":          {rpcproto.ModeAdopt, first, rpcproto.CodeRootOverlaps},
		"inside":            {rpcproto.ModeClone, filepath.Join(first, "sub"), rpcproto.CodeRootOverlaps},
		"around":            {rpcproto.ModeAdopt, filepath.Join(base, "PROJECTS"), rpcproto.CodeRootOverlaps},
		"unknown to agent":  {rpcproto.ModeAdopt, foreign, rpcproto.CodeRootOverlaps},
		"inside an unknown": {rpcproto.ModeClone, filepath.Join(foreign, "sub"), rpcproto.CodeRootOverlaps},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.create(t.Context(), params(tc.mode, tc.root), nil)
			require.True(t, rpcproto.IsCode(err, tc.code), "%v", err)
		})
	}
	require.Equal(t, 1, c.copies(t))

	p := params(rpcproto.ModeClone, filepath.Join(base, "x"))
	p.Branch = "gone"
	_, err = c.create(t.Context(), p, nil)
	require.True(t, rpcproto.IsCode(err, "NOT_FOUND"), "%v", err)
	p = params(rpcproto.ModeClone, filepath.Join(base, "x"))
	p.ServerURL = "https://other:7443"
	_, err = c.create(t.Context(), p, nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeAuthRequired), "%v", err)
	require.NoDirExists(t, filepath.Join(base, "x"))
}

func TestCreateThatFailsLeavesNothing(t *testing.T) {
	c := newCreating(t, map[string]string{})
	root := filepath.Join(t.TempDir(), "new")

	c.srv.set(func() { c.srv.noSnapshot = true })
	_, err := c.create(t.Context(), params(rpcproto.ModeClone, root), nil)
	require.Error(t, err)
	require.NoDirExists(t, root)
	require.Zero(t, c.copies(t))
	require.Contains(t, c.srv.requests(), "workspaces", "it was registered and is removed again")
	c.srv.set(func() { c.srv.noSnapshot = false })

	// Canceled while the folder is scanned: the template is taken back as well.
	write(t, filepath.Join(root, "Content", "a.uasset"), "a")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = c.create(ctx, params(rpcproto.ModeAdopt, root), func(p rpcproto.Progress) {
		if p.Stage == "scan" {
			cancel()
		}
	})
	require.ErrorIs(t, err, context.Canceled)
	require.NoFileExists(t, filepath.Join(root, ".avcsignore"))
	require.NoDirExists(t, filepath.Join(root, ".avcs"))
	require.FileExists(t, filepath.Join(root, "Content", "a.uasset"))
	require.Zero(t, c.copies(t))

	// Nothing keeps the folder claimed.
	res, err := c.create(t.Context(), params(rpcproto.ModeAdopt, root), nil)
	require.NoError(t, err)
	require.Equal(t, 2, res.ChangeCount, "the file and .avcsignore")
}

// A clone that stops while the files are fetched leaves a working copy that
// sync.run finishes.
func TestCanceledCloneStays(t *testing.T) {
	c := newCreating(t, map[string]string{"a.uasset": "a", "b.uasset": "b"})
	root := filepath.Join(t.TempDir(), "clone")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.srv.set(func() { c.srv.onDownload = cancel })
	_, err := c.create(ctx, params(rpcproto.ModeClone, root), nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, c.copies(t))

	c.srv.set(func() { c.srv.onDownload = nil })
	list, err := c.r.List(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Nil(t, list[0].BusyOp)
	res, err := c.r.Sync(t.Context(), rpcproto.SyncParams{WorkspaceID: list[0].ID}, uuid.NewString(), nil)
	require.NoError(t, err)
	require.True(t, res.UpToDate)
	require.FileExists(t, filepath.Join(root, "b.uasset"))
}
