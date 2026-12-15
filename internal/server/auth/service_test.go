package auth_test

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/auth"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/internal/server/users"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

type fixture struct {
	db    *db.DB
	clk   *clock.Fake
	cfg   *config.Config
	auth  *auth.Service
	users *users.Service
	logs  *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clk := clock.NewFake(t0)
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName), db.Options{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	cfg := config.Default()
	logs := &bytes.Buffer{}
	h := auth.NewHasher(2)
	svc, err := auth.New(auth.Options{
		DB: d, Clock: clk, Config: &cfg, Hasher: h,
		Logger: slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	require.NoError(t, err)
	return &fixture{db: d, clk: clk, cfg: &cfg, auth: svc, users: users.New(d, clk, h), logs: logs}
}

func (f *fixture) addUser(t *testing.T, login, password string, admin bool) *api.User {
	t.Helper()
	u, err := f.users.Create(context.Background(), api.CreateUserRequest{
		Login: login, DisplayName: "User " + login, Password: password, IsAdmin: admin,
	})
	require.NoError(t, err)
	return u
}

func (f *fixture) login(login, password, ip string) (*api.LoginResponse, error) {
	return f.auth.Login(context.Background(), api.LoginRequest{Login: login, Password: password, DeviceName: "PC-07 / avcs-agent"}, ip)
}

func code(t *testing.T, err error) apierr.Code {
	t.Helper()
	var ae *apierr.Error
	require.ErrorAs(t, err, &ae)
	return ae.Code
}

func (f *fixture) tokenRow(t *testing.T, token string) (lastUsed, expires time.Time, revoked bool) {
	t.Helper()
	var lu, ex string
	var rev sql.NullString
	require.NoError(t, f.db.Read(context.Background()).QueryRow(
		`SELECT last_used_at, expires_at, revoked_at FROM tokens WHERE token_hash = ?`, auth.HashToken(token)).Scan(&lu, &ex, &rev))
	var err error
	lastUsed, err = db.ParseTime(lu)
	require.NoError(t, err)
	expires, err = db.ParseTime(ex)
	require.NoError(t, err)
	return lastUsed, expires, rev.Valid
}

func TestLoginIssuesAToken(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)

	resp, err := f.login("Ivan", "ivan-password", "10.0.0.5") // the login is case-insensitive
	require.NoError(t, err)
	require.Regexp(t, `^avcs_[A-Za-z0-9_-]{43}$`, resp.Token)
	require.Equal(t, t0.Add(90*24*time.Hour), resp.ExpiresAt, "token_ttl_days = 90")
	require.Equal(t, "ivan", resp.User.Login)
	require.False(t, resp.User.MustChangePassword)

	// Only the hash is in the database.
	var n int
	require.NoError(t, f.db.Read(context.Background()).QueryRow(`SELECT count(*) FROM tokens WHERE token_hash = ?`, auth.HashToken(resp.Token)).Scan(&n))
	require.Equal(t, 1, n)
	var device string
	require.NoError(t, f.db.Read(context.Background()).QueryRow(`SELECT device_name FROM tokens`).Scan(&device))
	require.Equal(t, "PC-07 / avcs-agent", device)
	var stored []byte
	require.NoError(t, f.db.Read(context.Background()).QueryRow(`SELECT token_hash FROM tokens`).Scan(&stored))
	require.Len(t, stored, 32)
	require.NotContains(t, string(stored), resp.Token)
}

func TestLoginValidatesTheRequest(t *testing.T) {
	f := newFixture(t)
	for _, c := range []api.LoginRequest{
		{Login: "", Password: "x"},
		{Login: "   ", Password: "x"},
		{Login: "ivan", Password: ""},
		{Login: string(make([]byte, 300)), Password: "x"},
		{Login: "ivan", Password: string(bytes.Repeat([]byte("x"), auth.MaxPasswordBytes+1))},
	} {
		_, err := f.auth.Login(context.Background(), c, "10.0.0.5")
		require.Equal(t, apierr.ValidationFailed, code(t, err))
	}
}

func TestUnknownLoginAndWrongPasswordLookTheSame(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)

	_, wrong := f.login("ivan", "not-the-password", "10.0.0.5")
	_, unknown := f.login("nobody", "not-the-password", "10.0.0.6")
	var a, b *apierr.Error
	require.ErrorAs(t, wrong, &a)
	require.ErrorAs(t, unknown, &b)
	require.Equal(t, apierr.Unauthenticated, a.Code)
	require.Equal(t, a, b, "the same code, message and details")
}

func TestUnknownLoginCostsTheTimeOfAHash(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)
	// Warm up: the first unknown login makes the dummy hash.
	_, _ = f.login("nobody", "whatever-pass", "10.0.0.1")

	// The comparison must be of the same order, not of the same value: an unknown
	// login that skipped the hash would be hundreds of times faster.
	measure := func(login string) time.Duration {
		var best time.Duration
		for i := range 3 {
			start := time.Now()
			_, _ = f.login(login, "whatever-pass", "10.0.0.2")
			if d := time.Since(start); i == 0 || d < best {
				best = d
			}
		}
		return best
	}
	known, unknown := measure("ivan"), measure("nobody")
	require.Greater(t, unknown, known/4, "unknown=%s known=%s", unknown, known)
}

func TestDisabledUser(t *testing.T) {
	f := newFixture(t)
	u := f.addUser(t, "ivan", "ivan-password", false)
	resp, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)

	off := true
	admin := f.addUser(t, "boss", "boss-password", true)
	_, err = f.users.Update(context.Background(), admin.ID, u.ID, api.UpdateUserRequest{Disabled: &off})
	require.NoError(t, err)

	_, err = f.login("ivan", "ivan-password", "10.0.0.5")
	require.Equal(t, apierr.AccountDisabled, code(t, err))
	_, err = f.login("ivan", "wrong-password", "10.0.0.5")
	require.Equal(t, apierr.Unauthenticated, code(t, err), "a wrong password does not reveal that the user is disabled")
	_, err = f.auth.Authenticate(context.Background(), resp.Token)
	require.Equal(t, apierr.AccountDisabled, code(t, err))
}

func TestAuthenticate(t *testing.T) {
	f := newFixture(t)
	u := f.addUser(t, "ivan", "ivan-password", true)
	resp, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)

	id, err := f.auth.Authenticate(context.Background(), resp.Token)
	require.NoError(t, err)
	require.Equal(t, u.ID, id.UserID)
	require.True(t, id.IsAdmin)
	require.False(t, id.MustChangePassword)
	require.NotZero(t, id.TokenID)

	_, err = f.auth.Authenticate(context.Background(), "avcs_"+resp.Token[5:len(resp.Token)-1]+"A")
	require.Equal(t, apierr.Unauthenticated, code(t, err), "a token that was never issued")
	_, err = f.auth.Authenticate(context.Background(), "")
	require.Equal(t, apierr.Unauthenticated, code(t, err))
}

func TestTokenExpiresAndIsRenewedByUseAtMostOncePerHour(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)
	resp, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
	ctx := context.Background()

	// Used again within the hour: the database is not written.
	f.clk.Advance(59 * time.Minute)
	_, err = f.auth.Authenticate(ctx, resp.Token)
	require.NoError(t, err)
	lastUsed, expires, _ := f.tokenRow(t, resp.Token)
	require.Equal(t, t0, lastUsed)
	require.Equal(t, t0.Add(90*24*time.Hour), expires)

	// After an hour the use is recorded and the token lives 90 days from now.
	f.clk.Advance(time.Minute)
	_, err = f.auth.Authenticate(ctx, resp.Token)
	require.NoError(t, err)
	lastUsed, expires, _ = f.tokenRow(t, resp.Token)
	require.Equal(t, t0.Add(time.Hour), lastUsed)
	require.Equal(t, t0.Add(time.Hour+90*24*time.Hour), expires)

	// An unused token dies at its expires_at, to the nanosecond.
	f.clk.Set(expires.Add(-time.Nanosecond))
	_, err = f.auth.Authenticate(ctx, resp.Token)
	require.NoError(t, err)
	_, expires, _ = f.tokenRow(t, resp.Token)
	f.clk.Set(expires)
	_, err = f.auth.Authenticate(ctx, resp.Token)
	require.Equal(t, apierr.TokenExpired, code(t, err))
}

func TestLogoutRevokesOnlyThatToken(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)
	first, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
	second, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
	require.NotEqual(t, first.Token, second.Token)

	id, err := f.auth.Authenticate(context.Background(), first.Token)
	require.NoError(t, err)
	require.NoError(t, f.auth.Logout(context.Background(), id.TokenID))
	require.NoError(t, f.auth.Logout(context.Background(), id.TokenID), "a second logout is harmless")

	_, err = f.auth.Authenticate(context.Background(), first.Token)
	require.Equal(t, apierr.TokenExpired, code(t, err))
	_, err = f.auth.Authenticate(context.Background(), second.Token)
	require.NoError(t, err)
}

func TestChangePassword(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, err := f.users.Create(ctx, api.CreateUserRequest{Login: "ivan", DisplayName: "Иван", Password: "temporary-pass", MustChangePassword: true})
	require.NoError(t, err)
	require.True(t, u.MustChangePassword)
	here, err := f.login("ivan", "temporary-pass", "10.0.0.5")
	require.NoError(t, err)
	elsewhere, err := f.login("ivan", "temporary-pass", "10.0.0.6")
	require.NoError(t, err)
	who, err := f.auth.Authenticate(ctx, here.Token)
	require.NoError(t, err)
	require.True(t, who.MustChangePassword)

	// A wrong old password and a bad new one change nothing.
	err = f.auth.ChangePassword(ctx, *who, api.ChangePasswordRequest{OldPassword: "wrong-password", NewPassword: "brand-new-pass"})
	require.Equal(t, apierr.ValidationFailed, code(t, err))
	err = f.auth.ChangePassword(ctx, *who, api.ChangePasswordRequest{OldPassword: "temporary-pass", NewPassword: "short"})
	require.Equal(t, apierr.ValidationFailed, code(t, err))
	_, err = f.login("ivan", "temporary-pass", "10.0.0.5")
	require.NoError(t, err)

	require.NoError(t, f.auth.ChangePassword(ctx, *who, api.ChangePasswordRequest{OldPassword: "temporary-pass", NewPassword: "brand-new-pass"}))

	// The own token stays, the others are revoked, the flag is cleared.
	who, err = f.auth.Authenticate(ctx, here.Token)
	require.NoError(t, err)
	require.False(t, who.MustChangePassword)
	_, err = f.auth.Authenticate(ctx, elsewhere.Token)
	require.Equal(t, apierr.TokenExpired, code(t, err))
	_, err = f.login("ivan", "temporary-pass", "10.0.0.5")
	require.Equal(t, apierr.Unauthenticated, code(t, err), "the old password is gone")
	_, err = f.login("ivan", "brand-new-pass", "10.0.0.5")
	require.NoError(t, err)
}

// failures makes n wrong-password attempts of the login from the address and
// returns the code of the last answer.
func (f *fixture) failures(t *testing.T, login, ip string, n int) apierr.Code {
	t.Helper()
	var last error
	for range n {
		_, last = f.login(login, "wrong-password", ip)
	}
	return code(t, last)
}

func TestLoginLockoutByLogin(t *testing.T) { // S2
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)

	// Five wrong passwords: each is an ordinary 401.
	require.Equal(t, apierr.Unauthenticated, f.failures(t, "ivan", "10.0.0.5", 5))

	// The sixth attempt is refused, even with the right password, and says for how long.
	_, err := f.login("ivan", "ivan-password", "10.0.0.5")
	var ae *apierr.Error
	require.ErrorAs(t, err, &ae)
	require.Equal(t, apierr.RateLimited, ae.Code)
	require.Equal(t, 15*time.Minute, ae.RetryAfter)

	// The lock follows the login, not the address.
	_, err = f.login("ivan", "ivan-password", "10.0.0.99")
	require.Equal(t, apierr.RateLimited, code(t, err))

	// The refused attempts are not recorded, so they do not extend the lock.
	f.clk.Advance(10 * time.Minute)
	_, err = f.login("ivan", "ivan-password", "10.0.0.5")
	require.ErrorAs(t, err, &ae)
	require.Equal(t, 5*time.Minute, ae.RetryAfter)

	// 15 minutes after the last failure the login works again.
	f.clk.Advance(5*time.Minute - time.Nanosecond)
	_, err = f.login("ivan", "ivan-password", "10.0.0.5")
	require.Equal(t, apierr.RateLimited, code(t, err), "one nanosecond early")
	f.clk.Advance(time.Nanosecond)
	_, err = f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
}

func TestFourFailuresDoNotLockAndASuccessResetsTheCount(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)
	require.Equal(t, apierr.Unauthenticated, f.failures(t, "ivan", "10.0.0.5", 4))
	_, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
	// The right password cleared the four: four more still do not lock.
	require.Equal(t, apierr.Unauthenticated, f.failures(t, "ivan", "10.0.0.5", 4))
	_, err = f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
}

func TestFailuresSpreadOverTimeDoNotLock(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)
	for range 8 {
		require.Equal(t, apierr.Unauthenticated, f.failures(t, "ivan", "10.0.0.5", 1))
		f.clk.Advance(4 * time.Minute) // five failures never fit into 15 minutes
	}
	_, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
}

func TestLoginLockoutByAddress(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)

	// 20 failures from one address over different logins (4 each: no login is locked).
	for i := range 5 {
		login := string(rune('a'+i)) + "-user"
		require.Equal(t, apierr.Unauthenticated, f.failures(t, login, "10.0.0.5", 4))
	}
	_, err := f.login("ivan", "ivan-password", "10.0.0.5")
	var ae *apierr.Error
	require.ErrorAs(t, err, &ae)
	require.Equal(t, apierr.RateLimited, ae.Code, "the address is locked, whatever the login")
	require.Equal(t, 15*time.Minute, ae.RetryAfter)

	// Another address is not affected.
	_, err = f.login("ivan", "ivan-password", "10.0.0.6")
	require.NoError(t, err)

	f.clk.Advance(15 * time.Minute)
	_, err = f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)
}

func TestUnknownLoginsAreLockedLikeKnownOnes(t *testing.T) {
	f := newFixture(t)
	require.Equal(t, apierr.Unauthenticated, f.failures(t, "nobody", "10.0.0.5", 5))
	_, err := f.login("nobody", "whatever-pass", "10.0.0.6")
	require.Equal(t, apierr.RateLimited, code(t, err), "no difference between a login that exists and one that does not")
}

func TestOldAttemptsArePruned(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)
	require.Equal(t, apierr.Unauthenticated, f.failures(t, "ivan", "10.0.0.5", 3))
	f.clk.Advance(25 * time.Hour)
	require.Equal(t, apierr.Unauthenticated, f.failures(t, "ivan", "10.0.0.5", 1))
	var n int
	require.NoError(t, f.db.Read(context.Background()).QueryRow(`SELECT count(*) FROM login_attempts`).Scan(&n))
	require.Equal(t, 1, n, "the records older than a day are gone")
}

func TestLoginKeyIsBoundedInTheAttemptsTable(t *testing.T) {
	f := newFixture(t)
	long := string(bytes.Repeat([]byte("я"), 120)) // 240 bytes, valid UTF-8
	_, err := f.login(long, "whatever-pass", "10.0.0.5")
	require.Equal(t, apierr.Unauthenticated, code(t, err))
	var key string
	require.NoError(t, f.db.Read(context.Background()).QueryRow(`SELECT login_key FROM login_attempts`).Scan(&key))
	require.LessOrEqual(t, len(key), 128)
}

func TestLoginLogsDoNotContainSecrets(t *testing.T) {
	f := newFixture(t)
	f.addUser(t, "ivan", "ivan-password", false)
	_, err := f.login("ivan", "typed-by-mistake-in-the-login-pass", "10.0.0.5")
	require.Error(t, err)
	_, err = f.login("typed-by-mistake-in-the-login-pass", "x-password", "10.0.0.5")
	require.Error(t, err)
	resp, err := f.login("ivan", "ivan-password", "10.0.0.5")
	require.NoError(t, err)

	out := f.logs.String()
	require.NotEmpty(t, out)
	require.NotContains(t, out, resp.Token)
	require.NotContains(t, out, "ivan-password")
	require.NotContains(t, out, "typed-by-mistake-in-the-login-pass", "a password typed into the login field is not logged either")
}
