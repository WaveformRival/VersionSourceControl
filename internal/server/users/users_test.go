package users_test

import (
	"context"
	"path/filepath"
	"strings"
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
	clk   *clock.Fake
	db    *db.DB
	users *users.Service
	auth  *auth.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clk := clock.NewFake(t0)
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName), db.Options{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	h := auth.NewHasher(2)
	cfg := config.Default()
	a, err := auth.New(auth.Options{DB: d, Clock: clk, Config: &cfg, Hasher: h, Logger: discard()})
	require.NoError(t, err)
	return &fixture{clk: clk, db: d, users: users.New(d, clk, h), auth: a}
}

func code(t *testing.T, err error) apierr.Code {
	t.Helper()
	var ae *apierr.Error
	require.ErrorAs(t, err, &ae)
	return ae.Code
}

func field(t *testing.T, err error) string {
	t.Helper()
	var ae *apierr.Error
	require.ErrorAs(t, err, &ae)
	require.Equal(t, apierr.ValidationFailed, ae.Code)
	f, _ := ae.Details["field"].(string)
	return f
}

func validRequest() api.CreateUserRequest {
	return api.CreateUserRequest{Login: "ivan", DisplayName: "Иван Петров", Email: "ivan@studio.local", Password: "ivan-password"}
}

func TestCreate(t *testing.T) {
	f := newFixture(t)
	u, err := f.users.Create(context.Background(), api.CreateUserRequest{
		Login: "Ivan", DisplayName: "  Иван Петров ", Email: "ivan@studio.local", Password: "ivan-password",
		IsAdmin: true, MustChangePassword: true,
	})
	require.NoError(t, err)
	require.Equal(t, api.User{
		ID: u.ID, Login: "Ivan", DisplayName: "Иван Петров", Email: "ivan@studio.local",
		IsAdmin: true, MustChangePassword: true, CreatedAt: t0,
	}, *u)

	// The password is stored as an argon2id hash, the login key in lower case.
	var hash, key string
	require.NoError(t, f.db.Read(context.Background()).QueryRow(`SELECT password_hash, login_key FROM users WHERE id = ?`, u.ID).Scan(&hash, &key))
	require.True(t, strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=4$"))
	require.NotContains(t, hash, "ivan-password")
	require.Equal(t, "ivan", key)
}

func TestCreateValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*api.CreateUserRequest)
		field  string
	}{
		{"empty login", func(r *api.CreateUserRequest) { r.Login = "" }, "login"},
		{"one character", func(r *api.CreateUserRequest) { r.Login = "a" }, "login"},
		{"33 characters", func(r *api.CreateUserRequest) { r.Login = strings.Repeat("a", 33) }, "login"},
		{"starts with a dot", func(r *api.CreateUserRequest) { r.Login = ".ivan" }, "login"},
		{"starts with a dash", func(r *api.CreateUserRequest) { r.Login = "-ivan" }, "login"},
		{"a space", func(r *api.CreateUserRequest) { r.Login = "iv an" }, "login"},
		{"Cyrillic", func(r *api.CreateUserRequest) { r.Login = "иван" }, "login"},
		{"a trailing newline", func(r *api.CreateUserRequest) { r.Login = "ivan\n" }, "login"},
		{"empty name", func(r *api.CreateUserRequest) { r.DisplayName = "  " }, "display_name"},
		{"101 characters of name", func(r *api.CreateUserRequest) { r.DisplayName = strings.Repeat("я", 101) }, "display_name"},
		{"long email", func(r *api.CreateUserRequest) { r.Email = strings.Repeat("a", 255) }, "email"},
		{"short password", func(r *api.CreateUserRequest) { r.Password = "1234567" }, "password"},
		{"long password", func(r *api.CreateUserRequest) { r.Password = strings.Repeat("x", 129) }, "password"},
	}
	f := newFixture(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := validRequest()
			c.mutate(&req)
			_, err := f.users.Create(context.Background(), req)
			require.Equal(t, c.field, field(t, err))
		})
	}
	list, err := f.users.List(context.Background())
	require.NoError(t, err)
	require.Empty(t, list, "nothing was created")

	// The edges that are valid.
	for _, login := range []string{"ab", "a.b-c_d", "7up", strings.Repeat("a", 32)} {
		req := validRequest()
		req.Login = login
		_, err := f.users.Create(context.Background(), req)
		require.NoError(t, err, login)
	}
}

func TestLoginIsUniqueWithoutRegardToCase(t *testing.T) {
	f := newFixture(t)
	_, err := f.users.Create(context.Background(), validRequest())
	require.NoError(t, err)
	for _, login := range []string{"ivan", "IVAN", "iVaN"} {
		req := validRequest()
		req.Login = login
		_, err := f.users.Create(context.Background(), req)
		var ae *apierr.Error
		require.ErrorAs(t, err, &ae)
		require.Equal(t, apierr.AlreadyExists, ae.Code, login)
		require.Equal(t, "user", ae.Details["kind"])
	}
}

func TestGetListAndListShort(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.users.Create(ctx, validRequest())
	require.NoError(t, err)
	req := validRequest()
	req.Login, req.DisplayName = "olga", "Ольга"
	b, err := f.users.Create(ctx, req)
	require.NoError(t, err)
	boss, err := f.users.Create(ctx, api.CreateUserRequest{Login: "boss", DisplayName: "Boss", Password: "boss-password", IsAdmin: true})
	require.NoError(t, err)

	got, err := f.users.Get(ctx, b.ID)
	require.NoError(t, err)
	require.Equal(t, b, got)
	_, err = f.users.Get(ctx, 999)
	require.Equal(t, apierr.NotFound, code(t, err))

	off := true
	_, err = f.users.Update(ctx, boss.ID, a.ID, api.UpdateUserRequest{Disabled: &off})
	require.NoError(t, err)

	all, err := f.users.List(ctx)
	require.NoError(t, err)
	require.Len(t, all, 3)
	require.True(t, all[0].Disabled)

	short, err := f.users.ListShort(ctx)
	require.NoError(t, err)
	require.Equal(t, []api.UserShort{{ID: b.ID, Login: "olga", DisplayName: "Ольга"}, {ID: boss.ID, Login: "boss", DisplayName: "Boss"}}, short,
		"the disabled user is not listed")
}

func TestUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	boss, err := f.users.Create(ctx, api.CreateUserRequest{Login: "boss", DisplayName: "Boss", Password: "boss-password", IsAdmin: true})
	require.NoError(t, err)
	u, err := f.users.Create(ctx, validRequest())
	require.NoError(t, err)

	name, mail, yes := "Иван П.", "", true
	got, err := f.users.Update(ctx, boss.ID, u.ID, api.UpdateUserRequest{DisplayName: &name, Email: &mail, IsAdmin: &yes})
	require.NoError(t, err)
	require.Equal(t, "Иван П.", got.DisplayName)
	require.Empty(t, got.Email)
	require.True(t, got.IsAdmin)
	require.Equal(t, "ivan", got.Login, "the login does not change")

	// An empty request changes nothing; a field that is absent stays.
	same, err := f.users.Update(ctx, boss.ID, u.ID, api.UpdateUserRequest{})
	require.NoError(t, err)
	require.Equal(t, got, same)

	empty := " "
	_, err = f.users.Update(ctx, boss.ID, u.ID, api.UpdateUserRequest{DisplayName: &empty})
	require.Equal(t, "display_name", field(t, err))
	_, err = f.users.Update(ctx, boss.ID, 999, api.UpdateUserRequest{DisplayName: &name})
	require.Equal(t, apierr.NotFound, code(t, err))
}

func TestAdministratorCannotDisableOrDemoteThemselves(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	boss, err := f.users.Create(ctx, api.CreateUserRequest{Login: "boss", DisplayName: "Boss", Password: "boss-password", IsAdmin: true})
	require.NoError(t, err)

	yes, no := true, false
	_, err = f.users.Update(ctx, boss.ID, boss.ID, api.UpdateUserRequest{Disabled: &yes})
	require.Equal(t, "disabled", field(t, err))
	_, err = f.users.Update(ctx, boss.ID, boss.ID, api.UpdateUserRequest{IsAdmin: &no})
	require.Equal(t, "is_admin", field(t, err))

	// Confirming what is already true, and changing other fields, is fine.
	name := "Начальник"
	got, err := f.users.Update(ctx, boss.ID, boss.ID, api.UpdateUserRequest{IsAdmin: &yes, Disabled: &no, DisplayName: &name})
	require.NoError(t, err)
	require.True(t, got.IsAdmin)
	require.False(t, got.Disabled)
	require.Equal(t, "Начальник", got.DisplayName)
}

func TestDisablingRevokesTheTokens(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	boss, err := f.users.Create(ctx, api.CreateUserRequest{Login: "boss", DisplayName: "Boss", Password: "boss-password", IsAdmin: true})
	require.NoError(t, err)
	u, err := f.users.Create(ctx, validRequest())
	require.NoError(t, err)
	tok, err := f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: "ivan-password"}, "10.0.0.5")
	require.NoError(t, err)

	yes, no := true, false
	_, err = f.users.Update(ctx, boss.ID, u.ID, api.UpdateUserRequest{Disabled: &yes})
	require.NoError(t, err)
	// Enabling the user again does not bring the token back.
	_, err = f.users.Update(ctx, boss.ID, u.ID, api.UpdateUserRequest{Disabled: &no})
	require.NoError(t, err)
	_, err = f.auth.Authenticate(ctx, tok.Token)
	require.Equal(t, apierr.TokenExpired, code(t, err))
	_, err = f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: "ivan-password"}, "10.0.0.5")
	require.NoError(t, err)
}

func TestSetPassword(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, err := f.users.Create(ctx, validRequest())
	require.NoError(t, err)
	old, err := f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: "ivan-password"}, "10.0.0.5")
	require.NoError(t, err)

	require.Equal(t, "new_password", field(t, f.users.SetPassword(ctx, u.ID, api.SetPasswordRequest{NewPassword: "short"})))
	require.Equal(t, apierr.NotFound, code(t, f.users.SetPassword(ctx, 999, api.SetPasswordRequest{NewPassword: "long-enough-pass"})))

	require.NoError(t, f.users.SetPassword(ctx, u.ID, api.SetPasswordRequest{NewPassword: "reset-by-admin", MustChangePassword: true}))
	_, err = f.auth.Authenticate(ctx, old.Token)
	require.Equal(t, apierr.TokenExpired, code(t, err), "all the tokens are revoked")
	_, err = f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: "ivan-password"}, "10.0.0.5")
	require.Equal(t, apierr.Unauthenticated, code(t, err))
	resp, err := f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: "reset-by-admin"}, "10.0.0.5")
	require.NoError(t, err)
	require.True(t, resp.User.MustChangePassword)

	// An administrator may also set a password that needs no change.
	require.NoError(t, f.users.SetPassword(ctx, u.ID, api.SetPasswordRequest{NewPassword: "final-password"}))
	resp, err = f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: "final-password"}, "10.0.0.5")
	require.NoError(t, err)
	require.False(t, resp.User.MustChangePassword)
}

func TestResetPassword(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.users.Create(ctx, validRequest())
	require.NoError(t, err)
	old, err := f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: "ivan-password"}, "10.0.0.5")
	require.NoError(t, err)

	pw, err := f.users.ResetPassword(ctx, "IVAN")
	require.NoError(t, err)
	require.Len(t, pw, 16)
	_, err = f.auth.Authenticate(ctx, old.Token)
	require.Equal(t, apierr.TokenExpired, code(t, err))
	resp, err := f.auth.Login(ctx, api.LoginRequest{Login: "ivan", Password: pw}, "10.0.0.5")
	require.NoError(t, err)
	require.True(t, resp.User.MustChangePassword)

	_, err = f.users.ResetPassword(ctx, "nobody")
	require.Equal(t, apierr.NotFound, code(t, err))
}
