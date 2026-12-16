package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/audit"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

const wsA = "6f1c0000-0000-4000-8000-00000000000a"

func (e *authEnv) lockReq(items ...api.LockItem) api.AcquireLocksRequest {
	return api.AcquireLocksRequest{WorkspaceID: wsA, Branch: "main", Comment: "правлю", Items: items}
}

func (e *authEnv) acquire(token string, req api.AcquireLocksRequest, t *testing.T) reply {
	t.Helper()
	return e.call(t, "POST", repoBase+"/locks", token, req)
}

func (e *authEnv) lockList(t *testing.T, token, query string) []api.Lock {
	t.Helper()
	r := e.call(t, "GET", repoBase+"/locks"+query, token, nil)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var resp api.LocksResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	return resp.Locks
}

// eventsOf returns the stored events of the type (oldest first).
func (e *authEnv) eventsOf(t *testing.T, typ string) []json.RawMessage {
	t.Helper()
	rows, err := e.db.Read(t.Context()).QueryContext(t.Context(), `SELECT data FROM events WHERE type = ? ORDER BY id`, typ)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var out []json.RawMessage
	for rows.Next() {
		var d string
		require.NoError(t, rows.Scan(&d))
		out = append(out, json.RawMessage(d))
	}
	require.NoError(t, rows.Err())
	return out
}

func lockedBy(t *testing.T, r reply) []api.Lock {
	t.Helper()
	err := errorOf(t, r, apierr.LockedByOther)
	var d apierr.LockedByOtherDetails
	require.NoError(t, err.DecodeDetails(&d))
	return d.Locks
}

// S14.
func TestLocksS14(t *testing.T) {
	e := newRepoEnv(t)
	a, b := e.tokens["writer"], e.tokens["maint"]
	f1, f2 := e.file(t, a, "v1"), e.file(t, a, "v2")
	e.commit(t, a, addC("Content/F.uasset", f1)) // 1

	r := e.acquire(a, e.lockReq(api.LockItem{Path: "Content/F.uasset", BaseBlob: &f1.Hash}), t)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var got api.LocksResponse
	require.NoError(t, json.Unmarshal(r.body, &got))
	require.Len(t, got.Locks, 1)
	l := got.Locks[0]
	require.Equal(t, "Content/F.uasset", l.Path)
	require.Equal(t, "writer", l.Owner.Login)
	require.Equal(t, "main", l.Branch)
	require.Equal(t, "правлю", l.Comment)
	require.Equal(t, wsA, l.WorkspaceID)

	// B cannot lock, and cannot commit the file (the path in other case too).
	owners := lockedBy(t, e.acquire(b, e.lockReq(api.LockItem{Path: "content/f.uasset", BaseBlob: &f1.Hash}), t))
	require.Len(t, owners, 1)
	require.Equal(t, "writer", owners[0].Owner.Login)
	r = e.call(t, "POST", repoBase+"/commits", b, commitReq(modC("Content/F.uasset", f1, f2)))
	require.Equal(t, "writer", lockedBy(t, r)[0].Owner.Login)
	require.Equal(t, int64(2), e.nextCommitID(t), "no commit was made")

	// A commits with release_locks.
	req := commitReq(modC("Content/F.uasset", f1, f2))
	req.ReleaseLocks = true
	r = e.call(t, "POST", repoBase+"/commits", a, req)
	require.Equal(t, 201, r.StatusCode, string(r.body))
	var resp api.CreateCommitResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.Equal(t, []string{"Content/F.uasset"}, []string(resp.ReleasedLocks))
	require.Empty(t, e.lockList(t, a, ""))

	evs := e.eventsOf(t, api.EventLocksReleased)
	require.Len(t, evs, 1)
	var rel api.LocksReleasedData
	require.NoError(t, json.Unmarshal(evs[0], &rel))
	require.Equal(t, "writer", rel.Owner.Login)
	require.Equal(t, []string{"Content/F.uasset"}, []string(rel.Paths))
	require.Nil(t, rel.ForcedBy)
	require.Len(t, e.eventsOf(t, api.EventCommitCreated), 2)
	require.Len(t, e.eventsOf(t, api.EventLocksAcquired), 1)

	// the same request again is answered with no released locks
	r = e.call(t, "POST", repoBase+"/commits", a, req)
	require.Equal(t, 200, r.StatusCode)
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.Empty(t, resp.ReleasedLocks)
}

func TestLocksKeepAndOwnCommit(t *testing.T) {
	e := newRepoEnv(t)
	a := e.tokens["writer"]
	x, y, z := e.file(t, a, "x"), e.file(t, a, "y"), e.file(t, a, "z")
	e.commit(t, a, addC("x.txt", x), addC("y.txt", y))
	require.Equal(t, 200, e.acquire(a, e.lockReq(
		api.LockItem{Path: "x.txt", BaseBlob: &x.Hash}, api.LockItem{Path: "y.txt", BaseBlob: &y.Hash}, api.LockItem{Path: "new.txt"}), t).StatusCode)
	req := commitReq(modC("x.txt", x, z), modC("y.txt", y, z))
	req.ReleaseLocks, req.KeepLocks = true, []string{"Y.TXT"}
	r := e.call(t, "POST", repoBase+"/commits", a, req)
	require.Equal(t, 201, r.StatusCode, string(r.body))
	var resp api.CreateCommitResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.Equal(t, []string{"x.txt"}, []string(resp.ReleasedLocks))
	left := e.lockList(t, a, "")
	require.Len(t, left, 2, "y.txt is kept, new.txt was not committed")

	// without release_locks nothing is released, own locks never block
	req2 := commitReq(addC("new.txt", z))
	r = e.call(t, "POST", repoBase+"/commits", a, req2)
	require.Equal(t, 201, r.StatusCode, string(r.body))
	require.Len(t, e.lockList(t, a, ""), 2)
}

// S15 and the other rules of acquiring.
func TestLocksAcquire(t *testing.T) {
	e := newRepoEnv(t)
	a, b := e.tokens["writer"], e.tokens["maint"]
	v1, v2 := e.file(t, a, "v1"), e.file(t, a, "v2")
	e.commit(t, a, addC("d/F.bin", v1)) // 1
	e.commit(t, a, modC("d/F.bin", v1, v2))

	t.Run("S15 stale base_blob", func(t *testing.T) {
		r := e.acquire(a, e.lockReq(api.LockItem{Path: "D/f.bin", BaseBlob: &v1.Hash}), t)
		err := errorOf(t, r, apierr.NotAtHead)
		var d apierr.NotAtHeadDetails
		require.NoError(t, err.DecodeDetails(&d))
		require.Len(t, d.Items, 1)
		require.Equal(t, "D/f.bin", d.Items[0].Path)
		require.Equal(t, v2.Hash, *d.Items[0].HeadBlob)
		require.Equal(t, int64(2), *d.Items[0].HeadCommit)
		require.Empty(t, e.lockList(t, a, ""))
	})
	t.Run("a file that does not exist yet needs a null base_blob", func(t *testing.T) {
		wantError(t, e.acquire(a, e.lockReq(api.LockItem{Path: "none.bin", BaseBlob: &v1.Hash}), t), apierr.NotAtHead)
		wantError(t, e.acquire(a, e.lockReq(api.LockItem{Path: "d/F.bin"}), t), apierr.NotAtHead)
		require.Equal(t, 200, e.acquire(a, e.lockReq(api.LockItem{Path: "none.bin"}), t).StatusCode)
	})
	t.Run("all or nothing, and LOCKED_BY_OTHER wins", func(t *testing.T) {
		before := len(e.lockList(t, a, ""))
		r := e.acquire(b, e.lockReq(api.LockItem{Path: "free.bin"}, api.LockItem{Path: "none.bin"}, api.LockItem{Path: "d/F.bin", BaseBlob: &v1.Hash}), t)
		require.Len(t, lockedBy(t, r), 1)
		require.Len(t, e.lockList(t, a, ""), before)
	})
	t.Run("own lock is renewed", func(t *testing.T) {
		req := e.lockReq(api.LockItem{Path: "none.bin"})
		req.WorkspaceID, req.Comment = "other-ws", "новый"
		require.Equal(t, 200, e.acquire(a, req, t).StatusCode)
		ls := e.lockList(t, a, "?prefix=NONE")
		require.Len(t, ls, 1)
		require.Equal(t, "other-ws", ls[0].WorkspaceID)
		require.Equal(t, "новый", ls[0].Comment)
	})
	t.Run("list filters", func(t *testing.T) {
		require.Equal(t, 200, e.acquire(b, e.lockReq(api.LockItem{Path: "d/G.bin"}), t).StatusCode)
		require.Len(t, e.lockList(t, a, "?prefix=d/"), 1)
		require.Len(t, e.lockList(t, a, "?user=maint"), 1)
		require.Len(t, e.lockList(t, a, "?user=writer"), 1)
		require.Len(t, e.lockList(t, e.tokens["reader"], ""), 2)
	})
	t.Run("validation, rights, branch, archive", func(t *testing.T) {
		wantError(t, e.acquire(a, e.lockReq(), t), apierr.ValidationFailed)
		wantError(t, e.acquire(a, e.lockReq(api.LockItem{Path: "../x"}), t), apierr.InvalidPath)
		bad := e.lockReq(api.LockItem{Path: "ok.bin"})
		bad.WorkspaceID = ""
		wantError(t, e.acquire(a, bad, t), apierr.ValidationFailed)
		bad = e.lockReq(api.LockItem{Path: "ok.bin"})
		bad.Comment = string(make([]rune, 501))
		wantError(t, e.acquire(a, bad, t), apierr.ValidationFailed)
		bad = e.lockReq(api.LockItem{Path: "ok.bin"})
		bad.Branch = "ghost"
		wantError(t, e.acquire(a, bad, t), apierr.NotFound)
		wantError(t, e.acquire(e.tokens["reader"], e.lockReq(api.LockItem{Path: "ok.bin"}), t), apierr.Forbidden)
		wantError(t, e.acquire(e.tokens["stranger"], e.lockReq(api.LockItem{Path: "ok.bin"}), t), apierr.NotFound)
		wantError(t, e.call(t, "GET", repoBase+"/locks", e.tokens["stranger"], nil), apierr.NotFound)

		require.Equal(t, 200, e.call(t, "POST", repoBase+"/archive", e.tokens["root"], api.ArchiveRequest{Archived: true}).StatusCode)
		wantError(t, e.acquire(a, e.lockReq(api.LockItem{Path: "ok.bin"}), t), apierr.RepoArchived)
		wantError(t, e.call(t, "POST", repoBase+"/locks/release", a, api.ReleaseLocksRequest{Paths: []string{"none.bin"}}), apierr.RepoArchived)
		require.Equal(t, 200, e.call(t, "GET", repoBase+"/locks", a, nil).StatusCode)
	})
}

// S16 and the release rules.
func TestLocksRelease(t *testing.T) {
	e := newRepoEnv(t)
	a, m, root := e.tokens["writer"], e.tokens["maint"], e.tokens["root"]
	release := func(token string, force bool, ps ...string) reply {
		return e.call(t, "POST", repoBase+"/locks/release", token, api.ReleaseLocksRequest{Paths: ps, Force: force})
	}
	require.Equal(t, 200, e.acquire(a, e.lockReq(api.LockItem{Path: "a.bin"}, api.LockItem{Path: "b.bin"}), t).StatusCode)
	require.Equal(t, 200, e.acquire(m, e.lockReq(api.LockItem{Path: "m.bin"}), t).StatusCode)

	t.Run("own, foreign and absent paths", func(t *testing.T) {
		r := release(a, false, "A.bin", "m.bin", "zzz.bin")
		require.Equal(t, 200, r.StatusCode, string(r.body))
		var resp api.ReleaseLocksResponse
		require.NoError(t, json.Unmarshal(r.body, &resp))
		require.Equal(t, []string{"a.bin"}, []string(resp.Released))
		require.Equal(t, []string{"m.bin"}, []string(resp.NotOwned))
		require.Len(t, e.lockList(t, a, ""), 2)
	})
	t.Run("force needs the maintainer role", func(t *testing.T) {
		wantError(t, release(a, true, "m.bin"), apierr.Forbidden)
		wantError(t, release(e.tokens["reader"], false, "m.bin"), apierr.Forbidden)
		wantError(t, release(a, false), apierr.ValidationFailed)
		wantError(t, release(a, false, "../x"), apierr.InvalidPath)
		require.Len(t, e.lockList(t, a, ""), 2)
	})
	t.Run("S16 a maintainer releases the lock of somebody else", func(t *testing.T) {
		before := e.auditCount(t)
		r := release(m, true, "B.BIN")
		require.Equal(t, 200, r.StatusCode, string(r.body))
		var resp api.ReleaseLocksResponse
		require.NoError(t, json.Unmarshal(r.body, &resp))
		require.Equal(t, []string{"b.bin"}, []string(resp.Released))
		require.Empty(t, resp.NotOwned)

		evs := e.eventsOf(t, api.EventLocksReleased)
		require.Len(t, evs, 2) // the first one is the release of a.bin above
		var d api.LocksReleasedData
		require.NoError(t, json.Unmarshal(evs[1], &d))
		require.Equal(t, "writer", d.Owner.Login)
		require.Equal(t, []string{"b.bin"}, []string(d.Paths))
		require.NotNil(t, d.ForcedBy)
		require.Equal(t, "maint", d.ForcedBy.Login)

		last, n := e.latest(t, root)
		require.Equal(t, before+1, n)
		require.Equal(t, audit.LockForceRelease, last.Action)
		require.Equal(t, "repo:villa", last.Target)
		require.Equal(t, []any{"b.bin"}, last.Details["paths"])
	})
	t.Run("force on own locks is a plain release", func(t *testing.T) {
		before := e.auditCount(t)
		r := release(m, true, "m.bin")
		require.Equal(t, http.StatusOK, r.StatusCode, string(r.body))
		require.Equal(t, before, e.auditCount(t), "no audit record: nobody else's lock")
		var d api.LocksReleasedData
		evs := e.eventsOf(t, api.EventLocksReleased)
		require.NoError(t, json.Unmarshal(evs[len(evs)-1], &d))
		require.Nil(t, d.ForcedBy)
	})
	t.Run("nothing to release writes nothing", func(t *testing.T) {
		n := len(e.eventsOf(t, api.EventLocksReleased))
		require.Equal(t, 200, release(a, false, "none.bin").StatusCode)
		require.Len(t, e.eventsOf(t, api.EventLocksReleased), n)
	})
}
