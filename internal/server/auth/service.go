package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"avcs/internal/clock"
	"avcs/internal/server/audit"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

const (
	// touchInterval is how rarely the use of a token is written to the
	// database: at most once an hour per token (03 §4).
	touchInterval = time.Hour
	// attemptsKeep is how long the records of login attempts are kept.
	attemptsKeep = 24 * time.Hour
	// maxAttemptKeyLen bounds the login that is stored in login_attempts, which
	// anybody can fill with any text.
	maxAttemptKeyLen = 128
	maxLoginLen      = 256
	maxDeviceNameLen = 100
)

// Options are the dependencies of the Service.
type Options struct {
	DB     *db.DB
	Clock  clock.Clock
	Config *config.Config
	Logger *slog.Logger
	Hasher *Hasher
}

// Service is the login, the tokens and the change of the own password.
type Service struct {
	db     *db.DB
	clk    clock.Clock
	cfg    *config.Config
	log    *slog.Logger
	hasher *Hasher
}

// New creates the Service.
func New(o Options) (*Service, error) {
	switch {
	case o.DB == nil:
		return nil, errors.New("auth: Options.DB is required")
	case o.Clock == nil:
		return nil, errors.New("auth: Options.Clock is required")
	case o.Config == nil:
		return nil, errors.New("auth: Options.Config is required")
	case o.Logger == nil:
		return nil, errors.New("auth: Options.Logger is required")
	case o.Hasher == nil:
		return nil, errors.New("auth: Options.Hasher is required")
	}
	return &Service{db: o.DB, clk: o.Clock, cfg: o.Config, log: o.Logger, hasher: o.Hasher}, nil
}

// Identity is the user that a valid token belongs to.
type Identity struct {
	UserID             int64
	TokenID            int64
	IsAdmin            bool
	MustChangePassword bool
}

// LoginKey is the form of a login that is compared and stored in users.login_key.
func LoginKey(login string) string {
	return strings.ToLower(strings.TrimSpace(login))
}

func attemptKey(loginKey string) string {
	if len(loginKey) <= maxAttemptKeyLen {
		return loginKey
	}
	return strings.ToValidUTF8(loginKey[:maxAttemptKeyLen], "")
}

// Login checks the password and issues a token. ip is the address of the
// client without the port; it takes part in the limit of attempts.
//
// A wrong password and an unknown login give the same answer, and the unknown
// login costs the same time (03 §4). Neither the password nor the token is
// ever written to the log.
func (s *Service) Login(ctx context.Context, req api.LoginRequest, ip string) (*api.LoginResponse, error) {
	switch {
	case strings.TrimSpace(req.Login) == "":
		return nil, apierr.NewValidationFailed("login", "логин не задан")
	case len(req.Login) > maxLoginLen:
		return nil, apierr.NewValidationFailed("login", "логин слишком длинный")
	case req.Password == "":
		return nil, apierr.NewValidationFailed("password", "пароль не задан")
	case len(req.Password) > MaxPasswordBytes:
		return nil, apierr.NewValidationFailed("password", "пароль слишком длинный")
	}
	now := s.clk.Now()
	key := attemptKey(LoginKey(req.Login))

	retry, err := s.startAttempt(ctx, key, ip, now)
	if err != nil {
		return nil, err
	}
	if retry > 0 {
		s.log.Warn("login refused: too many failed attempts", "component", "auth", "remote", ip)
		return nil, apierr.NewRateLimited(retry)
	}

	u, hash, err := s.userByKey(ctx, LoginKey(req.Login))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := s.hasher.VerifyUnknown(ctx, req.Password); err != nil {
			return nil, err
		}
		return nil, s.failed(ctx, ip, 0, now)
	case err != nil:
		return nil, err
	}
	ok, err := s.hasher.Verify(ctx, req.Password, hash)
	if err != nil {
		return nil, fmt.Errorf("check the password of user %d: %w", u.ID, err)
	}
	if !ok {
		return nil, s.failed(ctx, ip, u.ID, now)
	}
	if u.Disabled {
		// The attempt stays a failure: the limit also bounds how often the
		// answer tells that the password of a disabled account is right.
		return nil, apierr.NewAccountDisabled()
	}

	token, err := NewToken()
	if err != nil {
		return nil, err
	}
	expires := now.Add(s.cfg.TokenTTL())
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO tokens (user_id, token_hash, device_name, created_at, last_used_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
			u.ID, HashToken(token), deviceName(req.DeviceName), db.FormatTime(now), db.FormatTime(now), db.FormatTime(expires)); err != nil {
			return fmt.Errorf("store a token: %w", err)
		}
		// A right password ends the series of failures of this login, the
		// record of this attempt included.
		if _, err := tx.ExecContext(ctx, `DELETE FROM login_attempts WHERE login_key = ? AND success = 0`, key); err != nil {
			return fmt.Errorf("clear the failed attempts: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("login", "component", "auth", "user_id", u.ID, "remote", ip)
	return &api.LoginResponse{Token: token, ExpiresAt: expires, User: u}, nil
}

func deviceName(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxDeviceNameLen {
		s = string([]rune(s)[:maxDeviceNameLen])
	}
	return s
}

// startAttempt checks the limit of attempts and, when it allows one, records
// the attempt as a failure; a right password deletes the record. The check and
// the record are one write transaction, so that parallel requests cannot all
// pass the check before any of them is recorded (03 §4). It returns how long
// the login or the address stays locked, or 0.
func (s *Service) startAttempt(ctx context.Context, key, ip string, now time.Time) (time.Duration, error) {
	var retry time.Duration
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		if retry, err = s.lockRemaining(ctx, tx, key, ip, now); err != nil || retry > 0 {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO login_attempts (login_key, ip, success, at) VALUES (?, ?, 0, ?)`, key, ip, db.FormatTime(now)); err != nil {
			return fmt.Errorf("record a login attempt: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM login_attempts WHERE at < ?`, db.FormatTime(now.Add(-attemptsKeep))); err != nil {
			return fmt.Errorf("prune the attempts: %w", err)
		}
		return nil
	})
	return retry, err
}

// failed audits a failed attempt (startAttempt has recorded it) and returns
// the answer to give. userID is the account that was tried, 0 for an unknown
// login. The audit record never carries the login text: people sometimes type
// a password into that field.
func (s *Service) failed(ctx context.Context, ip string, userID int64, now time.Time) error {
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		entry := audit.Entry{UserID: userID, Action: audit.UserLoginFailed}
		if userID != 0 {
			entry.Target = audit.UserTarget(userID)
		}
		return audit.Record(audit.WithIP(ctx, ip), tx, now, entry)
	})
	if err != nil {
		return err
	}
	s.log.Warn("login failed", "component", "auth", "remote", ip)
	return apierr.NewUnauthenticated()
}

// lockRemaining returns how long the login or the address stays locked, or 0.
// A lock is made by the limit of failures within the lockout time; it lasts
// the lockout time after the last failure (03 §4). Attempts that the lock
// refuses are not recorded, so they do not extend it.
func (s *Service) lockRemaining(ctx context.Context, tx *sql.Tx, key, ip string, now time.Time) (time.Duration, error) {
	byLogin, err := s.lockOf(ctx, tx, `SELECT at FROM login_attempts WHERE login_key = ? AND success = 0 ORDER BY id DESC LIMIT ?`,
		key, s.cfg.Security.LoginMaxFailures, now)
	if err != nil {
		return 0, err
	}
	byIP, err := s.lockOf(ctx, tx, `SELECT at FROM login_attempts WHERE ip = ? AND success = 0 ORDER BY id DESC LIMIT ?`,
		ip, s.cfg.Security.LoginMaxFailuresPerIP, now)
	if err != nil {
		return 0, err
	}
	return max(byLogin, byIP), nil
}

func (s *Service) lockOf(ctx context.Context, tx *sql.Tx, query, arg string, limit int, now time.Time) (time.Duration, error) {
	if limit <= 0 {
		return 0, nil
	}
	rows, err := tx.QueryContext(ctx, query, arg, limit)
	if err != nil {
		return 0, fmt.Errorf("read the failed attempts: %w", err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	var times []time.Time
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			return 0, fmt.Errorf("read the failed attempts: %w", err)
		}
		t, err := db.ParseTime(at)
		if err != nil {
			return 0, err
		}
		times = append(times, t)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read the failed attempts: %w", err)
	}
	if len(times) < limit {
		return 0, nil
	}
	newest, oldest := times[0], times[len(times)-1]
	lockout := s.cfg.LoginLockout()
	if newest.Sub(oldest) >= lockout {
		return 0, nil // the failures are too spread out to be an attack
	}
	until := newest.Add(lockout)
	if !now.Before(until) {
		return 0, nil
	}
	return until.Sub(now), nil
}

// userByKey returns the user and the password hash. sql.ErrNoRows means that
// there is no such user.
func (s *Service) userByKey(ctx context.Context, loginKey string) (api.User, string, error) {
	var (
		u              api.User
		hash, created  string
		admin, off, mc int
	)
	err := s.db.Read(ctx).QueryRowContext(ctx,
		`SELECT id, login, display_name, email, password_hash, is_admin, disabled, must_change_password, created_at
		   FROM users WHERE login_key = ?`, loginKey).
		Scan(&u.ID, &u.Login, &u.DisplayName, &u.Email, &hash, &admin, &off, &mc, &created)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return api.User{}, "", err
		}
		return api.User{}, "", fmt.Errorf("read the user: %w", err)
	}
	u.IsAdmin, u.Disabled, u.MustChangePassword = admin == 1, off == 1, mc == 1
	if u.CreatedAt, err = db.ParseTime(created); err != nil {
		return api.User{}, "", err
	}
	return u, hash, nil
}

// Authenticate checks a token of a request and returns its user. It returns
// UNAUTHENTICATED for a token that does not exist, ACCOUNT_DISABLED for a
// disabled user and TOKEN_EXPIRED for a token that is revoked or too old. A
// good token is renewed (expires_at = now + the lifetime); the database
// records that at most once an hour.
func (s *Service) Authenticate(ctx context.Context, token string) (*Identity, error) {
	var (
		id                          Identity
		lastUsed, expires           string
		revoked                     sql.NullString
		admin, disabled, mustChange int
	)
	err := s.db.Read(ctx).QueryRowContext(ctx,
		`SELECT t.id, t.user_id, t.last_used_at, t.expires_at, t.revoked_at, u.is_admin, u.disabled, u.must_change_password
		   FROM tokens t JOIN users u ON u.id = t.user_id WHERE t.token_hash = ?`, HashToken(token)).
		Scan(&id.TokenID, &id.UserID, &lastUsed, &expires, &revoked, &admin, &disabled, &mustChange)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NewUnauthenticated()
	}
	if err != nil {
		return nil, fmt.Errorf("read the token: %w", err)
	}
	if disabled == 1 {
		return nil, apierr.NewAccountDisabled()
	}
	now := s.clk.Now()
	expiresAt, err := db.ParseTime(expires)
	if err != nil {
		return nil, err
	}
	if revoked.Valid || !now.Before(expiresAt) {
		return nil, apierr.NewTokenExpired()
	}
	id.IsAdmin, id.MustChangePassword = admin == 1, mustChange == 1

	used, err := db.ParseTime(lastUsed)
	if err != nil {
		return nil, err
	}
	if now.Sub(used) >= touchInterval {
		s.touch(ctx, id.TokenID, now)
	}
	return &id, nil
}

// touch records the use of a token. Failing to do so does not fail the
// request: the token is still good, and the next request tries again.
func (s *Service) touch(ctx context.Context, tokenID int64, now time.Time) {
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE tokens SET last_used_at = ?, expires_at = ? WHERE id = ? AND revoked_at IS NULL`,
			db.FormatTime(now), db.FormatTime(now.Add(s.cfg.TokenTTL())), tokenID)
		return err
	})
	if err != nil {
		s.log.Warn("could not renew a token", "component", "auth", "token_id", tokenID, "error", err.Error())
	}
}

// Logout revokes the token.
func (s *Service) Logout(ctx context.Context, tokenID int64) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
			db.FormatTime(s.clk.Now()), tokenID); err != nil {
			return fmt.Errorf("revoke a token: %w", err)
		}
		return nil
	})
}

// ChangePassword sets a new password of the user after checking the old one,
// clears must_change_password and revokes every other token of the user.
func (s *Service) ChangePassword(ctx context.Context, who Identity, req api.ChangePasswordRequest) error {
	if err := ValidatePassword("new_password", req.NewPassword); err != nil {
		return err
	}
	if req.OldPassword == "" || len(req.OldPassword) > MaxPasswordBytes {
		return apierr.NewValidationFailed("old_password", "неверный текущий пароль")
	}
	var hash string
	err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, who.UserID).Scan(&hash)
	if err != nil {
		return fmt.Errorf("read the password hash of user %d: %w", who.UserID, err)
	}
	ok, err := s.hasher.Verify(ctx, req.OldPassword, hash)
	if err != nil {
		return fmt.Errorf("check the password of user %d: %w", who.UserID, err)
	}
	if !ok {
		return apierr.NewValidationFailed("old_password", "неверный текущий пароль")
	}
	newHash, err := s.hasher.Hash(ctx, req.NewPassword)
	if err != nil {
		return err
	}
	now := s.clk.Now()
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET password_hash = ?, must_change_password = 0, updated_at = ? WHERE id = ?`,
			newHash, db.FormatTime(now), who.UserID); err != nil {
			return fmt.Errorf("store the password of user %d: %w", who.UserID, err)
		}
		if err := audit.Record(ctx, tx, now, audit.Entry{
			UserID: who.UserID, Action: audit.UserPasswordChange, Target: audit.UserTarget(who.UserID),
		}); err != nil {
			return err
		}
		return RevokeUserTokens(ctx, tx, who.UserID, who.TokenID, now)
	})
}

// RevokeUserTokens revokes the tokens of the user that are still valid, except
// the one with id exceptTokenID (0 spares none), inside the transaction tx.
func RevokeUserTokens(ctx context.Context, tx *sql.Tx, userID, exceptTokenID int64, at time.Time) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE tokens SET revoked_at = ? WHERE user_id = ? AND id <> ? AND revoked_at IS NULL`,
		db.FormatTime(at), userID, exceptTokenID); err != nil {
		return fmt.Errorf("revoke the tokens of user %d: %w", userID, err)
	}
	return nil
}
