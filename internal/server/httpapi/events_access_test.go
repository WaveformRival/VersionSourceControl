package httpapi_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// closed checks that the server closes the connection with no message before
// it, and returns the close.
func (c *wsConn) closed() websocket.CloseError {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 5*time.Second)
	defer cancel()
	_, data, err := c.conn.Read(ctx)
	require.Error(c.t, err, "unexpected message: %s", data)
	var ce websocket.CloseError
	require.True(c.t, errors.As(err, &ce), "want a close from the server, got %v", err)
	return ce
}

// dialRefused checks that the events connection of the token is refused with the code.
func (e *authEnv) dialRefused(t *testing.T, token string, want apierr.Code) {
	t.Helper()
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	h.Set(api.HeaderClient, clientHeader)
	conn, resp, err := websocket.Dial(t.Context(), e.ts.URL+"/api/v1/events", &websocket.DialOptions{HTTPHeader: h})
	require.Error(t, err)
	if conn != nil {
		_ = conn.CloseNow() // not expected; the check above has failed already
	}
	require.NotNil(t, resp)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	wantError(t, reply{Response: resp, body: data}, want)
}

// Review V2: a disabled user loses the events at once. A change of the profile
// alone keeps the connection.
func TestEventsEndWhenTheUserIsDisabled(t *testing.T) {
	e := newRepoEnv(t)
	w, rootID, readerID := e.tokens["writer"], e.userID(t, "root"), e.userID(t, "reader")
	c := e.dialEvents(t, e.tokens["reader"], "", nil)
	c.hello()

	name := "Читатель"
	_, err := e.users.Update(t.Context(), rootID, readerID, api.UpdateUserRequest{DisplayName: &name})
	require.NoError(t, err)
	c.event("user.updated")
	e.commit(t, w, addC("a.txt", e.file(t, w, "a")))
	c.event("commit.created")

	off := true
	_, err = e.users.Update(t.Context(), rootID, readerID, api.UpdateUserRequest{Disabled: &off})
	require.NoError(t, err)
	e.commit(t, w, addC("b.txt", e.file(t, w, "b")))
	c.event("user.updated") // the change itself still reaches the user
	ce := c.closed()
	require.Equal(t, websocket.StatusTryAgainLater, ce.Code)
	e.dialRefused(t, e.tokens["reader"], apierr.AccountDisabled)
}

// An administrator who loses the flag stops getting the events of the
// repositories they are not a member of.
func TestEventsEndWhenTheAdministratorFlagIsTaken(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	boss := e.seed(t, "boss", "boss-password", true, false)
	tok := e.token(t, "boss", "boss-password")
	c := e.dialEvents(t, tok, "", nil)
	c.hello()
	e.commit(t, w, addC("a.txt", e.file(t, w, "a")))
	c.event("commit.created") // villa, where boss is not a member

	no := false
	_, err := e.users.Update(t.Context(), e.userID(t, "root"), boss.ID, api.UpdateUserRequest{IsAdmin: &no})
	require.NoError(t, err)
	c.event("user.updated")
	require.Equal(t, websocket.StatusTryAgainLater, c.closed().Code)

	again := e.dialEvents(t, tok, "", nil) // the token is still good
	again.hello()
	e.commit(t, w, addC("b.txt", e.file(t, w, "b")))
	again.silent()
}

// A token revoked without an event (the password changed on another device)
// ends the connection at the next ping.
func TestEventsEndWhenTheTokenIsRevoked(t *testing.T) {
	e := newAuthEnv(t)
	e.srv.SetPingEvery(50 * time.Millisecond)
	e.seed(t, "ivan", "ivan-password", false, false)
	here, elsewhere := e.token(t, "ivan", "ivan-password"), e.token(t, "ivan", "ivan-password")
	c := e.dialEvents(t, elsewhere, "", nil)
	c.hello()

	r := e.call(t, http.MethodPost, "/api/v1/me/password", here,
		api.ChangePasswordRequest{OldPassword: "ivan-password", NewPassword: "another-password"})
	require.Equal(t, http.StatusNoContent, r.StatusCode, string(r.body))
	ce := c.closed()
	require.Equal(t, websocket.StatusPolicyViolation, ce.Code)
	require.Equal(t, string(apierr.TokenExpired), ce.Reason)
}
