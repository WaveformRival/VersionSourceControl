package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"avcs/internal/server/events"
	"avcs/pkg/api"
)

type wsConn struct {
	t    *testing.T
	conn *websocket.Conn
}

// dialEvents opens the events connection of the token.
func (e *authEnv) dialEvents(t *testing.T, token, query string, header http.Header) *wsConn {
	t.Helper()
	if header == nil {
		header = http.Header{}
	}
	header.Set("Authorization", "Bearer "+token)
	header.Set(api.HeaderClient, clientHeader)
	conn, resp, err := websocket.Dial(t.Context(), e.ts.URL+"/api/v1/events"+query, &websocket.DialOptions{HTTPHeader: header})
	if resp != nil && resp.Body != nil {
		require.NoError(t, resp.Body.Close())
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() }) // the test may have closed it already
	return &wsConn{t: t, conn: conn}
}

// next reads the next message as a generic map.
func (c *wsConn) next() map[string]json.RawMessage {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 5*time.Second)
	defer cancel()
	_, data, err := c.conn.Read(ctx)
	require.NoError(c.t, err)
	var m map[string]json.RawMessage
	require.NoError(c.t, json.Unmarshal(data, &m), string(data))
	return m
}

func (c *wsConn) typ(m map[string]json.RawMessage) string {
	var s string
	require.NoError(c.t, json.Unmarshal(m["type"], &s))
	return s
}

func (c *wsConn) hello() int64 {
	c.t.Helper()
	m := c.next()
	require.Equal(c.t, "hello", c.typ(m))
	var id int64
	require.NoError(c.t, json.Unmarshal(m["last_id"], &id))
	return id
}

// event reads the next message, which must be an event of the type.
func (c *wsConn) event(typ string) api.Event {
	c.t.Helper()
	m := c.next()
	require.Equal(c.t, typ, c.typ(m))
	raw, err := json.Marshal(m)
	require.NoError(c.t, err)
	var ev api.Event
	require.NoError(c.t, json.Unmarshal(raw, &ev))
	return ev
}

// silent checks that nothing arrives within a short time.
func (c *wsConn) silent() {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 300*time.Millisecond)
	defer cancel()
	_, data, err := c.conn.Read(ctx)
	require.Error(c.t, err, "unexpected message: %s", data)
}

// S20.
func TestEventsLive(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	c := e.dialEvents(t, e.tokens["reader"], "", nil)
	last := c.hello()
	f := e.file(t, w, "x")
	e.commit(t, w, addC("a.txt", f))
	ev := c.event("commit.created")
	require.Greater(t, ev.ID, last)
	require.Equal(t, "villa", ev.Repo)
	require.Equal(t, e.clk.Now().UTC(), ev.At.UTC())
	var d api.CommitCreatedData
	require.NoError(t, ev.DecodeData(&d))
	require.Equal(t, api.CommitCreatedData{Branch: "main", CommitID: 1, Author: d.Author, Message: "тест", ChangeCount: 1}, d)
	require.Equal(t, "writer", d.Author.Login)

	// locks and branches reach the connection too
	require.Equal(t, 200, e.acquire(w, e.lockReq(api.LockItem{Path: "z.bin"}), t).StatusCode)
	var la api.LocksAcquiredData
	require.NoError(t, c.event("locks.acquired").DecodeData(&la))
	require.Equal(t, []string{"z.bin"}, []string(la.Paths))
	require.Equal(t, 201, e.call(t, "POST", repoBase+"/branches", w, api.CreateBranchRequest{Name: "dev", FromCommitID: 1}).StatusCode)
	var bc api.BranchCreatedData
	require.NoError(t, c.event("branch.created").DecodeData(&bc))
	require.Equal(t, "dev", bc.Branch)
	require.Equal(t, int64(1), bc.HeadCommitID)
	require.Equal(t, 204, e.call(t, "DELETE", repoBase+"/branches/dev", e.tokens["maint"], nil).StatusCode)
	var bd api.BranchDeletedData
	require.NoError(t, c.event("branch.deleted").DecodeData(&bd))
	require.Equal(t, "dev", bd.Branch)
	desc := "новое"
	require.Equal(t, 200, e.call(t, "PATCH", repoBase, e.tokens["maint"], api.UpdateRepoRequest{Description: &desc}).StatusCode)
	c.event("repo.updated")
}

func TestEventsReconnectWithSince(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	f := e.file(t, w, "x")
	c := e.dialEvents(t, e.tokens["reader"], "", nil)
	last := c.hello()
	require.NoError(t, c.conn.Close(websocket.StatusNormalClosure, ""))

	e.commit(t, w, addC("a.txt", f))
	e.commit(t, w, addC("b.txt", f))

	c = e.dialEvents(t, e.tokens["reader"], "?since="+itoa(last), nil)
	newLast := c.hello()
	require.Greater(t, newLast, last)
	first := c.event("commit.created")
	second := c.event("commit.created")
	require.Less(t, first.ID, second.ID)
	require.Equal(t, newLast, second.ID)
	e.commit(t, w, addC("c.txt", f))
	third := c.event("commit.created")
	require.Greater(t, third.ID, second.ID)
	c.silent()
}

func TestEventsTooOldSince(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	f := e.file(t, w, "x")
	e.commit(t, w, addC("a.txt", f))
	c := e.dialEvents(t, w, "", nil)
	c.hello()
	require.NoError(t, c.conn.Close(websocket.StatusNormalClosure, ""))

	// a week later the old events are deleted, a new one is written
	e.clk.Advance(8 * 24 * time.Hour)
	e.commit(t, w, addC("b.txt", f))
	n, err := events.Cleanup(t.Context(), e.db, e.clk.Now(), e.cfg.EventRetention())
	require.NoError(t, err)
	require.Positive(t, n)

	c = e.dialEvents(t, w, "?since=1", nil)
	require.Positive(t, c.hello())
	require.Equal(t, "resync_required", c.typ(c.next()))
	e.commit(t, w, addC("c.txt", f))
	c.event("commit.created") // then live

	// a fresh id from the future is also a resync
	c = e.dialEvents(t, w, "?since=999999", nil)
	c.hello()
	require.Equal(t, "resync_required", c.typ(c.next()))

	// the current id is not
	c = e.dialEvents(t, w, "?since="+itoa(e.lastEvent(t)), nil)
	c.hello()
	c.silent()

	r := e.call(t, "GET", "/api/v1/events?since=abc", w, nil)
	require.Equal(t, 400, r.StatusCode)
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func (e *authEnv) lastEvent(t *testing.T) int64 {
	t.Helper()
	n, err := e.hub.LastID(t.Context())
	require.NoError(t, err)
	return n
}

func TestEventsAccess(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	f := e.file(t, w, "x")
	stranger := e.dialEvents(t, e.tokens["stranger"], "", nil)
	stranger.hello()
	admin := e.dialEvents(t, e.tokens["root"], "", nil)
	admin.hello()

	e.commit(t, w, addC("a.txt", f))
	admin.event("commit.created") // an administrator sees every repository

	// the stranger gets a server event about themselves, and not the commit before it
	name := "Чужак"
	_, err := e.users.Update(t.Context(), e.userID(t, "root"), e.userID(t, "stranger"), api.UpdateUserRequest{DisplayName: &name})
	require.NoError(t, err)
	var ud api.UserUpdatedData
	require.NoError(t, stranger.event("user.updated").DecodeData(&ud))
	require.Equal(t, e.userID(t, "stranger"), ud.UserID)
	require.Equal(t, "user.updated", admin.typ(admin.next()), "an administrator sees it too")

	// somebody else's user.updated is not for the stranger
	other := "Писатель"
	_, err = e.users.Update(t.Context(), e.userID(t, "root"), e.userID(t, "writer"), api.UpdateUserRequest{DisplayName: &other})
	require.NoError(t, err)
	stranger.silent()
	admin.event("user.updated")

	// the backlog is filtered the same way
	c := e.dialEvents(t, e.tokens["stranger"], "?since=0", nil)
	hdr := c.hello()
	require.Positive(t, hdr)
	for {
		m := c.next()
		require.NotEqual(t, "commit.created", c.typ(m))
		if c.typ(m) == "user.updated" {
			break
		}
	}
}

func TestEventsAccessChangedReachesTheRemovedUser(t *testing.T) {
	e := newRepoEnv(t)
	root := e.tokens["root"]
	spareTok := e.token(t, "spare", "spare-password")
	e.setMember(t, "villa", "spare", api.RoleReader)

	c := e.dialEvents(t, spareTok, "", nil)
	c.hello()
	r := e.call(t, "DELETE", repoBase+"/members/"+itoa(e.spare.ID), root, nil)
	require.Equal(t, 204, r.StatusCode, string(r.body))
	var d api.RepoAccessChangedData
	require.NoError(t, c.event("repo.access_changed").DecodeData(&d))
	require.Equal(t, e.spare.ID, d.UserID)
	// from now on the repository is closed to them
	e.commit(t, e.tokens["writer"], addC("a.txt", e.file(t, e.tokens["writer"], "x")))
	c.silent()
}

func TestEventsTouchWorkspaces(t *testing.T) {
	e := newRepoEnv(t)
	rd := e.tokens["reader"]
	req := wsReq("main")
	require.Equal(t, 201, e.call(t, "POST", repoBase+"/workspaces", rd, req).StatusCode)
	mine := e.wsList(t, rd, "")[0]
	e.clk.Advance(time.Hour)
	h := http.Header{}
	h.Set(api.HeaderWorkspaces, req.ID+", "+"not-mine,")
	e.dialEvents(t, rd, "", h).hello()
	got := e.wsList(t, rd, "")[0]
	require.Equal(t, mine.LastSeenAt.Add(time.Hour), got.LastSeenAt)
}

func TestEventsRequireAuth(t *testing.T) {
	e := newRepoEnv(t)
	r := e.call(t, "GET", "/api/v1/events", "", nil)
	require.Equal(t, 401, r.StatusCode)
}

// A subscriber that does not read is dropped (03 §14).
func TestHubOverflow(t *testing.T) {
	e := newRepoEnv(t)
	sub := e.hub.Subscribe(events.Subject{UserID: 1, IsAdmin: true})
	defer e.hub.Unsubscribe(sub)
	require.NoError(t, e.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
		for range events.SubscriberBuffer + 10 {
			if err := events.InsertServer(t.Context(), tx, e.clk.Now(), api.EventRepoUpdated, api.RepoUpdatedData{}); err != nil {
				return err
			}
		}
		return nil
	}))
	select {
	case <-sub.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the slow subscriber was not dropped")
	}
	require.True(t, sub.Overflowed())
}

func TestEventsCleanup(t *testing.T) {
	e := newRepoEnv(t)
	require.NoError(t, e.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
		return events.InsertServer(t.Context(), tx, e.clk.Now(), api.EventUserUpdated, api.UserUpdatedData{UserID: 1})
	}))
	before := e.lastEvent(t)
	n, err := events.Cleanup(t.Context(), e.db, e.clk.Now(), e.cfg.EventRetention())
	require.NoError(t, err)
	require.Zero(t, n, "nothing is old yet")
	e.clk.Advance(e.cfg.EventRetention() + time.Second)
	n, err = events.Cleanup(t.Context(), e.db, e.clk.Now(), e.cfg.EventRetention())
	require.NoError(t, err)
	require.Positive(t, n)
	require.Equal(t, before, e.lastEvent(t), "the last id does not fall back")
}
