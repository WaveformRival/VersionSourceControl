//go:build windows && integration

package workspace_test

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/creds"
	"avcs/internal/testutil"
	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

const villa = "Content/Maps/Villa.umap"

// lockServer has "villa" with a map and a texture, and bob who may write to it.
func lockServer(t *testing.T) *testutil.TestServer {
	t.Helper()
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	srv.Commit(t, "villa", "initial", added(villa, "map"), added("Content/a.uasset", "a"))
	bob := srv.CreateUser(t, "bob", false)
	srv.AddMember(t, "villa", bob.ID, api.RoleWriter)
	return srv
}

// cloneAs is an agent of the user with a clone of "villa", talking to url.
func cloneAs(t *testing.T, srv *testutil.TestServer, login, url, pin string) synced {
	t.Helper()
	c, _, _ := startAgent(t, t.TempDir(), creds.NewMemory())
	at := *srv
	at.URL, at.Pin = url, pin
	s := synced{t: t, c: c, srv: &at}
	s.call(rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: pin}, nil)
	s.call(rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: url, Login: login, Password: testutil.TestPassword}, nil)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))
	return s
}

func (s synced) acquire(paths ...string) (api.LocksResponse, error) {
	var res api.LocksResponse
	err := s.c.Call(s.t.Context(), rpcproto.MethodLocksAcquire,
		rpcproto.LocksAcquireParams{WorkspaceID: s.id, Paths: paths, Comment: "light"}, &res, nil)
	return res, err
}

func (s synced) release(allowModified, force bool, paths ...string) (api.ReleaseLocksResponse, error) {
	var res api.ReleaseLocksResponse
	err := s.c.Call(s.t.Context(), rpcproto.MethodLocksRelease, rpcproto.LocksReleaseParams{
		WorkspaceID: s.id, Paths: paths, AllowModified: allowModified, ForceOthers: force,
	}, &res, nil)
	return res, err
}

func (s synced) locks(mine bool, prefix string) []api.Lock {
	s.t.Helper()
	var res api.LocksResponse
	s.call(rpcproto.MethodLocksList, rpcproto.LocksListParams{WorkspaceID: s.id, MineOnly: mine, Prefix: prefix}, &res)
	return res.Locks
}

func (s synced) eventually(path string, cond func(rpcproto.FileStatus) bool) {
	s.t.Helper()
	require.Eventually(s.t, func() bool { return cond(s.status(path)) }, 20*time.Second, 20*time.Millisecond)
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	require.True(t, rpcproto.IsCode(err, code), "want %s, got %v", code, err)
}

// A6 and A7 (08).
func TestA6A7Locks(t *testing.T) {
	srv := lockServer(t)
	a := cloneAs(t, srv, "admin", srv.URL, srv.Pin)
	b := cloneAs(t, srv, "bob", srv.URL, srv.Pin)
	require.True(t, a.readOnly(villa))

	res, err := a.acquire(a.abs(villa))
	require.NoError(t, err)
	require.Len(t, res.Locks, 1)
	require.Equal(t, villa, res.Locks[0].Path)
	require.Equal(t, "light", res.Locks[0].Comment)
	require.False(t, a.readOnly(villa))
	require.True(t, a.status(villa).Lock.IsMine, "without waiting for the event")
	require.Len(t, a.locks(true, "content/maps/"), 1)
	require.Empty(t, a.locks(false, "Content/a"))

	b.eventually(villa, func(f rpcproto.FileStatus) bool { return f.Lock != nil })
	require.Equal(t, "admin", b.status(villa).Lock.OwnerLogin)
	require.False(t, b.status(villa).Lock.IsMine)
	require.True(t, b.readOnly(villa))
	require.Len(t, b.locks(false, ""), 1)
	require.Empty(t, b.locks(true, ""))
	_, err = b.acquire(villa, "Content/a.uasset")
	requireCode(t, err, "LOCKED_BY_OTHER")
	require.Empty(t, b.locks(true, ""), "all or nothing")
	require.True(t, b.readOnly("Content/a.uasset"))

	// A7: B changes the file in spite of the lock.
	b.overwrite(villa, "B")
	_, err = b.tryCommit("in spite of the lock")
	requireCode(t, err, "LOCKED_BY_OTHER")
	require.Equal(t, "B", b.content(villa))
	require.False(t, b.readOnly(villa))

	// Releasing what is not mine changes nothing; force is for the maintainer.
	rel, err := b.release(true, false, villa)
	require.NoError(t, err)
	require.Equal(t, api.List[string]{villa}, rel.NotOwned)
	require.Empty(t, rel.Released)
	_, err = b.release(true, true, villa)
	requireCode(t, err, "FORBIDDEN")

	// A commits: the lock is gone, B is outdated until a sync.
	a.overwrite(villa, "A")
	commit := a.commit("light").Commit.ID
	require.Empty(t, a.locks(false, ""))
	require.True(t, a.readOnly(villa))
	b.waitFor(commit)
	b.eventually(villa, func(f rpcproto.FileStatus) bool { return f.Lock == nil })
	require.Equal(t, rpcproto.RemoteOutdated, b.status(villa).Remote)
	b.overwrite(villa, "map") // revert comes with T3.12
	require.Empty(t, b.sync().Failed)
	require.Equal(t, "A", b.content(villa))
	_, err = b.acquire(villa)
	require.NoError(t, err)
	require.False(t, b.readOnly(villa))
}

// Release: a changed file needs a confirmation; the maintainer releases the
// lock of another user.
func TestLocksRelease(t *testing.T) {
	srv := lockServer(t)
	a := cloneAs(t, srv, "admin", srv.URL, srv.Pin)
	b := cloneAs(t, srv, "bob", srv.URL, srv.Pin)

	_, err := b.acquire("Content/Maps")
	requireCode(t, err, rpcproto.CodeInvalidParams)

	_, err = b.acquire(villa, "Content/a.uasset", "Content/new.uasset")
	require.NoError(t, err)
	require.Len(t, b.locks(true, ""), 3, "a file that does not exist yet can be locked")
	b.overwrite(villa, "B")
	_, err = b.release(false, false, villa, "Content/a.uasset")
	requireCode(t, err, rpcproto.CodeLocalChangesPresent)
	require.Len(t, b.locks(true, ""), 3)

	rel, err := b.release(false, false, "Content/a.uasset")
	require.NoError(t, err)
	require.Equal(t, api.List[string]{"Content/a.uasset"}, rel.Released)
	require.True(t, b.readOnly("Content/a.uasset"))
	rel, err = b.release(true, false, villa)
	require.NoError(t, err)
	require.Equal(t, api.List[string]{villa}, rel.Released)
	require.False(t, b.readOnly(villa), "a changed file stays writable")

	require.Eventually(t, func() bool { return len(a.locks(false, "Content/new")) == 1 }, 20*time.Second, 20*time.Millisecond)
	rel, err = a.release(false, true, "Content/new.uasset")
	require.NoError(t, err)
	require.Equal(t, api.List[string]{"Content/new.uasset"}, rel.Released)
	require.Eventually(t, func() bool { return len(b.locks(false, "")) == 0 }, 20*time.Second, 20*time.Millisecond)
}

// A8 (08): an old version is not locked, and the server is not asked.
func TestA8LockOfAnOldVersion(t *testing.T) {
	srv := lockServer(t)
	proxy := testutil.NewCountingProxy(t, srv)
	b := cloneAs(t, srv, "bob", proxy.URL, proxy.Pin)
	const route = "/api/v1/repos/villa/locks"

	b.waitFor(srv.Commit(t, "villa", "theirs", edit(villa, "map", "newer")))
	_, err := b.acquire("Content/a.uasset", villa)
	requireCode(t, err, "NOT_AT_HEAD")
	var e *rpcproto.Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, []any{villa}, e.Details["paths"])
	require.Zero(t, proxy.Requests(http.MethodPost, route))

	// The counter does count: a current file goes to the server.
	_, err = b.acquire("Content/a.uasset")
	require.NoError(t, err)
	require.Equal(t, 1, proxy.Requests(http.MethodPost, route))
}

// A23 (08): without enforce_readonly no file is read-only.
func TestA23ReadOnlyNotEnforced(t *testing.T) {
	srv := lockServer(t)
	b := cloneAs(t, srv, "bob", srv.URL, srv.Pin)
	require.True(t, b.readOnly(villa))
	require.True(t, b.readOnly("Content/a.uasset"))

	srv.SetRepoSettings(t, "villa", func(s *api.RepoSettings) { s.EnforceReadonly = false })
	require.Eventually(t, func() bool { return !b.readOnly(villa) && !b.readOnly("Content/a.uasset") },
		20*time.Second, 20*time.Millisecond)

	srv.SetRepoSettings(t, "villa", func(s *api.RepoSettings) { s.EnforceReadonly = true })
	require.Eventually(t, func() bool { return b.readOnly(villa) }, 20*time.Second, 20*time.Millisecond)
}
