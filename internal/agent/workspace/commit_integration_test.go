//go:build windows && integration

package workspace_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/creds"
	"avcs/internal/agent/testhooks"
	"avcs/internal/agent/workspace"
	"avcs/internal/testutil"
	"avcs/pkg/api"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

func (s synced) tryCommit(message string, paths ...string) (rpcproto.CommitResult, error) {
	if len(paths) == 0 {
		paths = []string{s.root}
	}
	var res rpcproto.CommitResult
	err := s.c.Call(s.t.Context(), rpcproto.MethodCommitCreate,
		rpcproto.CommitParams{WorkspaceID: s.id, Paths: paths, Message: message, OpID: uuid.NewString()}, &res, nil)
	return res, err
}

func (s synced) commit(message string, paths ...string) rpcproto.CommitResult {
	s.t.Helper()
	res, err := s.tryCommit(message, paths...)
	require.NoError(s.t, err)
	require.NotNil(s.t, res.Commit)
	return res
}

// overwrite changes a file the way a user does who removed the read-only attribute.
func (s synced) overwrite(path, content string) {
	s.t.Helper()
	if err := os.Chmod(s.abs(path), 0o600); err != nil {
		require.ErrorIs(s.t, err, os.ErrNotExist)
	}
	write(s.t, s.abs(path), content)
}

func (s synced) serverChanges(commit int64) map[string]api.Change {
	s.t.Helper()
	var raw rpcproto.ServerCallResult
	s.call(rpcproto.MethodServerCall, rpcproto.ServerCallParams{
		ServerURL: s.srv.URL, Method: "GET", Path: "/api/v1/repos/villa/commits/" + strconv.FormatInt(commit, 10) + "/changes",
	}, &raw)
	var res api.ChangesResponse
	require.NoError(s.t, json.Unmarshal(raw.Body, &res))
	out := map[string]api.Change{}
	for _, c := range res.Changes {
		out[c.Path] = c
	}
	return out
}

func (s synced) requireClean() {
	s.t.Helper()
	require.Empty(s.t, s.changes().Changes)
	require.Eventually(s.t, func() bool { return s.info().IncomingCount == 0 }, 10*time.Second, 20*time.Millisecond)
}

// A2 (08): adopting 1000 files into an empty repository and the first commit.
func TestA2InitialImport(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	root := filepath.Join(t.TempDir(), "Project")
	disk := map[string]hash.Hash{}
	for i := range 1000 {
		path := "Content/d" + strconv.Itoa(i%10) + "/f" + strconv.Itoa(i) + ".uasset"
		content := noise(uint64(i), 2000+i)
		write(t, filepath.Join(root, path), content)
		disk[path] = hash.Sum([]byte(content))
	}
	large := noise(5000, 3<<20) // several chunks
	write(t, filepath.Join(root, "Content", "large.uasset"), large)
	disk["Content/large.uasset"] = hash.Sum([]byte(large))

	s := loggedIn(t, srv)
	s, _ = s.create(s.params(rpcproto.ModeAdopt, "villa", root))
	for _, f := range s.changes().Changes {
		require.Equal(t, rpcproto.LocalAdded, f.Local, f.Path)
	}
	require.Equal(t, len(disk)+1, s.info().ChangeCount, "and .avcsignore")

	res := s.commit("Initial import")
	require.Equal(t, int64(1), res.Commit.ID)
	require.Equal(t, int64(len(disk)+1), res.Commit.ChangeCount)
	require.Positive(t, res.UploadedBytes)
	got := srv.Snapshot(t, "villa", res.Commit.ID)
	require.Len(t, got, len(disk)+1)
	for path, h := range disk {
		require.Equal(t, h, got[path], path)
	}
	s.requireClean()
	require.Equal(t, res.Commit.ID, *s.status("Content/large.uasset").HaveCommit)
	require.True(t, s.readOnly("Content/large.uasset"), "committed without a lock: read-only")

	_, err := s.tryCommit("again")
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeNothingToCommit), "%v", err)
}

// A9 (08), and the other kinds of changes: a renamed file is sent without its
// content; a modification and a deletion are recorded.
func TestCommitChangesAndA9Rename(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	moved := noise(1, 3<<20)
	first := srv.Commit(t, "villa", "initial",
		added("Content/Old/Lamp.uasset", moved), added("Content/a.uasset", "a"), added("Config/x.ini", "1"),
		added("Content/b.uasset", "b"))
	s := loggedIn(t, srv)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))
	require.Equal(t, first, *s.info().HeadCommit)

	// A9.
	require.NoError(t, os.MkdirAll(s.abs("Content/New"), 0o750))
	require.NoError(t, os.Rename(s.abs("Content/Old/Lamp.uasset"), s.abs("Content/New/Lamp.uasset")))
	res := s.commit("rename")
	require.Zero(t, res.UploadedBytes)
	require.Equal(t, int64(len(moved)), res.DedupBytes)
	got := s.serverChanges(res.Commit.ID)
	require.Len(t, got, 2)
	require.Equal(t, api.ActionDelete, got["Content/Old/Lamp.uasset"].Action)
	require.Equal(t, api.ActionAdd, got["Content/New/Lamp.uasset"].Action)
	require.Equal(t, "Content/Old/Lamp.uasset", *got["Content/New/Lamp.uasset"].MovedFrom)
	s.requireClean()

	// Only the paths given are committed.
	s.overwrite("Content/a.uasset", "a2")
	s.overwrite("Config/x.ini", "2")
	require.NoError(t, os.Chmod(s.abs("Content/b.uasset"), 0o600))
	require.NoError(t, os.Remove(s.abs("Content/b.uasset")))
	res = s.commit("content only", "Content")
	got = s.serverChanges(res.Commit.ID)
	require.Len(t, got, 2)
	require.Equal(t, api.ActionModify, got["Content/a.uasset"].Action)
	require.Equal(t, api.ActionDelete, got["Content/b.uasset"].Action)
	s.call(rpcproto.MethodWorkspaceRefresh, rpcproto.WorkspaceRefreshParams{WorkspaceID: s.id}, nil) // the watcher takes a moment
	left := s.changes().Changes
	require.Len(t, left, 1)
	require.Equal(t, "Config/x.ini", left[0].Path)
	require.NoFileExists(t, s.abs("Content/b.uasset"))

	// A file that was changed elsewhere stops the commit before anything is sent.
	srv.Commit(t, "villa", "theirs", edit("Config/x.ini", "1", "theirs"))
	require.Eventually(t, func() bool { return s.info().IncomingCount == 1 }, 10*time.Second, 20*time.Millisecond)
	_, err := s.tryCommit("late")
	require.True(t, rpcproto.IsCode(err, "OUT_OF_DATE"), "%v", err)
	require.Equal(t, "2", s.content("Config/x.ini"))
}

// The locks of others stop a commit; unchanged files that are locked by me are
// released by it; a locked file of the commit is released unless it is kept.
func TestCommitAndLocks(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	srv.Commit(t, "villa", "initial", added("Content/a.uasset", "a"), added("Content/b.uasset", "b"))
	bob := srv.CreateUser(t, "bob", false)
	srv.AddMember(t, "villa", bob.ID, api.RoleWriter)

	c, _, _ := startAgent(t, t.TempDir(), creds.NewMemory())
	s := synced{t: t, c: c, srv: srv}
	s.call(rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: srv.URL, Fingerprint: srv.Pin}, nil)
	s.call(rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: srv.URL, Login: "bob", Password: testutil.TestPassword}, nil)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))

	srv.Lock(t, "villa", "Content/a.uasset", "a")
	require.Eventually(t, func() bool { return s.status("Content/a.uasset").Lock != nil }, 10*time.Second, 20*time.Millisecond)
	s.overwrite("Content/a.uasset", "mine")
	_, err := s.tryCommit("locked")
	require.True(t, rpcproto.IsCode(err, "LOCKED_BY_OTHER"), "%v", err)
	require.Equal(t, "mine", s.content("Content/a.uasset"))

	// A lock of my own, on a file that did not change.
	var raw rpcproto.ServerCallResult
	base := hash.Sum([]byte("b"))
	body, err := json.Marshal(api.AcquireLocksRequest{WorkspaceID: s.id, Branch: "main",
		Items: api.List[api.LockItem]{{Path: "Content/b.uasset", BaseBlob: &base}}})
	require.NoError(t, err)
	lock := func() {
		s.call(rpcproto.MethodServerCall, rpcproto.ServerCallParams{
			ServerURL: srv.URL, Method: "POST", Path: "/api/v1/repos/villa/locks", Body: body,
		}, &raw)
		require.Eventually(t, func() bool { return s.info().MyLocksCount == 1 }, 10*time.Second, 20*time.Millisecond)
	}
	lock()
	require.False(t, s.readOnly("Content/b.uasset"))
	res, err := s.tryCommit("nothing but a lock", "Content/b.uasset")
	require.NoError(t, err)
	require.Nil(t, res.Commit)
	require.Equal(t, []string{"Content/b.uasset"}, []string(res.ReleasedLocks))
	require.Zero(t, s.info().MyLocksCount)
	require.True(t, s.readOnly("Content/b.uasset"))

	lock()
	s.overwrite("Content/b.uasset", "b2")
	res = s.commit("with a lock", "Content/b.uasset")
	require.Equal(t, []string{"Content/b.uasset"}, []string(res.ReleasedLocks))
	require.Zero(t, s.info().MyLocksCount)
	require.True(t, s.readOnly("Content/b.uasset"))
}

// A file that changes while it is uploaded is sent as it is then; one that
// keeps changing fails.
func TestCommitOfAChangingFile(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	s := loggedIn(t, srv)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))
	s.overwrite("f.uasset", "version 0")

	reads := 0
	testhooks.BeforeUploadRead = func(abs string) {
		reads++
		require.NoError(t, os.WriteFile(abs, []byte("version "+strconv.Itoa(reads)), 0o600))
	}
	t.Cleanup(func() { testhooks.BeforeUploadRead = nil })
	_, err := s.tryCommit("moving")
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeFileChangedDuringSend), "%v", err)
	require.Equal(t, 3, reads)

	reads = 0
	testhooks.BeforeUploadRead = func(abs string) {
		if reads++; reads == 1 {
			require.NoError(t, os.WriteFile(abs, []byte("changed once"), 0o600))
		}
	}
	res := s.commit("once")
	require.Equal(t, hash.Sum([]byte("changed once")), srv.Snapshot(t, "villa", res.Commit.ID)["f.uasset"])
	s.requireClean()
}

// A15 (08): the agent "crashes" after the server accepted the commit; the
// journal sends it again after a restart and there is one commit on the server.
func TestA15CrashAfterCommit(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	home, tokens := t.TempDir(), creds.NewMemory()
	c, _, stop := startAgent(t, home, tokens)
	s := synced{t: t, c: c, srv: srv}
	s.call(rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: srv.URL, Fingerprint: srv.Pin}, nil)
	s.call(rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: srv.URL, Login: "admin", Password: testutil.TestPassword}, nil)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))
	s.overwrite("Content/a.uasset", "a")

	testhooks.AfterCommitPost = func() error { return errors.New("the agent crashes here") }
	t.Cleanup(func() { testhooks.AfterCommitPost = nil })
	_, err := s.tryCommit("lost answer")
	require.Error(t, err)
	require.False(t, s.status("Content/a.uasset").Tracked, "state.db has not learned of the commit")
	stop()
	testhooks.AfterCommitPost = nil

	s.c, _, _ = startAgent(t, home, tokens)
	require.Eventually(t, func() bool { return s.status("Content/a.uasset").Tracked }, 20*time.Second, 50*time.Millisecond)
	require.Equal(t, int64(1), *s.status("Content/a.uasset").HaveCommit)
	s.requireClean()
	require.Equal(t, int64(1), *s.info().HeadCommit)

	// The next commit follows it, so the journal is empty and nothing was doubled.
	s.overwrite("Content/a.uasset", "b")
	require.Equal(t, int64(2), s.commit("next").Commit.ID)
}

// A25 (08): a journaled commit that the server never confirms does not block
// the working copy for ever: commit.create says so and the user forgets it.
func TestA25UnconfirmedCommit(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	s := loggedIn(t, srv)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))
	s.overwrite("Content/a.uasset", "a")

	// Every answer of the server is lost, whatever comes of the request.
	testhooks.AfterCommitPost = func() error { return errors.New("the answer is lost") }
	t.Cleanup(func() { testhooks.AfterCommitPost = nil })
	_, err := s.tryCommit("lost answer")
	require.Error(t, err)

	// An event of the server makes the agent send the journaled commit again,
	// which holds the working copy for a moment.
	notBusy := func(call func() error) error {
		t.Helper()
		var err error
		require.Eventually(t, func() bool {
			err = call()
			return !rpcproto.IsCode(err, rpcproto.CodeWorkspaceBusy)
		}, 10*time.Second, 20*time.Millisecond)
		return err
	}
	pending := func() rpcproto.PendingCommitDetails {
		t.Helper()
		err := notBusy(func() error { _, err := s.tryCommit("next"); return err })
		var e *rpcproto.Error
		require.ErrorAs(t, err, &e)
		require.Equal(t, rpcproto.CodePendingCommit, e.Code, e.Message)
		var d rpcproto.PendingCommitDetails
		require.NoError(t, e.DecodeDetails(&d))
		return d
	}
	d := pending()
	require.Equal(t, "lost answer", d.Message)
	require.Equal(t, api.List[string]{"Content/a.uasset"}, d.Paths)
	require.NotEmpty(t, d.Reason)

	discard := func() bool {
		t.Helper()
		var res rpcproto.DiscardPendingResult
		require.NoError(t, notBusy(func() error {
			return s.c.Call(t.Context(), rpcproto.MethodCommitDiscardPending, rpcproto.WorkspaceIDParams{WorkspaceID: s.id}, &res, nil)
		}))
		return res.Discarded
	}
	require.True(t, discard())
	require.False(t, discard(), "nothing is left to forget")
	testhooks.AfterCommitPost = nil

	// The server took the first commit: its event brings it and the file is taken as received.
	require.Eventually(t, func() bool {
		s.call(rpcproto.MethodWorkspaceRefresh, rpcproto.WorkspaceRefreshParams{WorkspaceID: s.id}, nil)
		f := s.status("Content/a.uasset")
		return f.Tracked && f.HaveCommit != nil && *f.HaveCommit == 1
	}, 20*time.Second, 50*time.Millisecond)
	s.requireClean()
	s.overwrite("Content/a.uasset", "b")
	require.Equal(t, int64(2), s.commit("next").Commit.ID, "nothing was doubled")

	// A record of the journal that cannot be read.
	db, err := sql.Open("sqlite", workspace.StatePath(s.root)+"?_pragma=busy_timeout(10000)")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.ExecContext(t.Context(), `INSERT INTO journal(op, data, created_at) VALUES('commit', '{broken', '2026-12-17T00:00:00Z')`)
	require.NoError(t, err)
	s.overwrite("Content/a.uasset", "c")
	d = pending()
	require.Empty(t, d.Message)
	require.Empty(t, d.Paths)
	require.NotEmpty(t, d.Reason)
	require.True(t, discard())
	require.Equal(t, int64(3), s.commit("after the broken record").Commit.ID)
}

// 02 §4: a .png is sent as it is, the same content elsewhere is compressed.
func TestCommitSendsCompressedFormatsAsIs(t *testing.T) {
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	s := loggedIn(t, srv)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))

	text := strings.Repeat("compressible ", 10_000)
	write(t, s.abs("a.png"), text)
	s.call(rpcproto.MethodWorkspaceRefresh, rpcproto.WorkspaceRefreshParams{WorkspaceID: s.id}, nil)
	res := s.commit("picture", "a.png")
	require.Equal(t, int64(len(text))+frames.HeaderSize, res.UploadedBytes)

	write(t, s.abs("b.txt"), "."+text)
	s.call(rpcproto.MethodWorkspaceRefresh, rpcproto.WorkspaceRefreshParams{WorkspaceID: s.id}, nil)
	res = s.commit("text", "b.txt")
	require.Less(t, res.UploadedBytes, int64(len(text))/10)
}
