// Package users is the administration of the users of the server
// (docs/plan/03-server-api.md §5): create, list, change, set the password.
// The rules of the passwords and the tokens live in package auth.
package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"avcs/internal/clock"
	"avcs/internal/server/audit"
	"avcs/internal/server/auth"
	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

const (
	maxDisplayNameLen = 100
	maxEmailLen       = 254
)

// loginPattern is the form of a login (03 §5).
var loginPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,31}$`)

// Service works with the users table.
type Service struct {
	db     *db.DB
	clk    clock.Clock
	hasher *auth.Hasher
}

// New creates the Service. The Hasher is shared with package auth.
func New(d *db.DB, clk clock.Clock, hasher *auth.Hasher) *Service {
	return &Service{db: d, clk: clk, hasher: hasher}
}

// ValidateLogin checks the form of a login.
func ValidateLogin(login string) error {
	if !loginPattern.MatchString(login) {
		return apierr.NewValidationFailed("login",
			"логин: от 2 до 32 символов, латинские буквы, цифры, «.», «_» и «-», первый символ — буква или цифра")
	}
	return nil
}

func validateProfile(displayName, email string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(displayName)); n == 0 || n > maxDisplayNameLen {
		return apierr.NewValidationFailed("display_name", fmt.Sprintf("имя должно быть от 1 до %d символов", maxDisplayNameLen))
	}
	if len(email) > maxEmailLen {
		return apierr.NewValidationFailed("email", fmt.Sprintf("адрес длиннее %d символов", maxEmailLen))
	}
	return nil
}

const selectUser = `SELECT id, login, display_name, email, is_admin, disabled, must_change_password, created_at FROM users`

type scanner interface{ Scan(dest ...any) error }

func scanUser(row scanner) (api.User, error) {
	var (
		u              api.User
		admin, off, mc int
		created        string
	)
	if err := row.Scan(&u.ID, &u.Login, &u.DisplayName, &u.Email, &admin, &off, &mc, &created); err != nil {
		return api.User{}, err
	}
	u.IsAdmin, u.Disabled, u.MustChangePassword = admin == 1, off == 1, mc == 1
	var err error
	if u.CreatedAt, err = db.ParseTime(created); err != nil {
		return api.User{}, err
	}
	return u, nil
}

// Get returns a user, or NOT_FOUND.
func (s *Service) Get(ctx context.Context, id int64) (*api.User, error) {
	u, err := scanUser(s.db.Read(ctx).QueryRowContext(ctx, selectUser+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NewNotFound("user")
	}
	if err != nil {
		return nil, fmt.Errorf("read user %d: %w", id, err)
	}
	return &u, nil
}

// List returns every user (the administrators' view).
func (s *Service) List(ctx context.Context) ([]api.User, error) {
	return s.list(ctx, selectUser+` ORDER BY id`)
}

// ListShort returns the users that are not disabled, in their public form.
func (s *Service) ListShort(ctx context.Context) ([]api.UserShort, error) {
	list, err := s.list(ctx, selectUser+` WHERE disabled = 0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out := make([]api.UserShort, len(list))
	for i, u := range list {
		out[i] = u.Short()
	}
	return out, nil
}

func (s *Service) list(ctx context.Context, query string) ([]api.User, error) {
	rows, err := s.db.Read(ctx).QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list the users: %w", err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	var out []api.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("list the users: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the users: %w", err)
	}
	return out, nil
}

// Create adds a user. The login is unique without regard to the case.
func (s *Service) Create(ctx context.Context, req api.CreateUserRequest) (*api.User, error) {
	if err := ValidateLogin(req.Login); err != nil {
		return nil, err
	}
	if err := validateProfile(req.DisplayName, req.Email); err != nil {
		return nil, err
	}
	if err := auth.ValidatePassword("password", req.Password); err != nil {
		return nil, err
	}
	hash, err := s.hasher.Hash(ctx, req.Password)
	if err != nil {
		return nil, err
	}
	now := db.FormatTime(s.clk.Now())
	var id int64
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE login_key = ?`, auth.LoginKey(req.Login)).Scan(&exists); {
		case err == nil:
			return apierr.NewAlreadyExists("user")
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("check the login: %w", err)
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO users (login, login_key, display_name, email, password_hash, is_admin, disabled, must_change_password, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			req.Login, auth.LoginKey(req.Login), strings.TrimSpace(req.DisplayName), req.Email, hash,
			b2i(req.IsAdmin), b2i(req.MustChangePassword), now, now)
		if err != nil {
			return fmt.Errorf("insert the user: %w", err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("read the id of the new user: %w", err)
		}
		return audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			Action: audit.UserCreate, Target: audit.UserTarget(id),
			Details: api.Object{"login": req.Login, "is_admin": req.IsAdmin},
		})
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Update changes the fields of a user that the request carries. actorID is the
// administrator who asks: they cannot disable themselves or take their own
// administrator rights away. Disabling a user revokes all their tokens; their
// locks stay (03 §5).
func (s *Service) Update(ctx context.Context, actorID, id int64, req api.UpdateUserRequest) (*api.User, error) {
	if id == actorID {
		if req.Disabled != nil && *req.Disabled {
			return nil, apierr.NewValidationFailed("disabled", "нельзя отключить самого себя")
		}
		if req.IsAdmin != nil && !*req.IsAdmin {
			return nil, apierr.NewValidationFailed("is_admin", "нельзя снять права администратора с самого себя")
		}
	}
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanUser(tx.QueryRowContext(ctx, selectUser+` WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.NewNotFound("user")
		}
		if err != nil {
			return fmt.Errorf("read user %d: %w", id, err)
		}
		changed := api.Object{}
		if req.DisplayName != nil {
			changed["display_name"] = *req.DisplayName
		}
		if req.Email != nil {
			changed["email"] = *req.Email
		}
		if req.IsAdmin != nil {
			changed["is_admin"] = *req.IsAdmin
		}
		if req.Disabled != nil {
			changed["disabled"] = *req.Disabled
		}
		if req.DisplayName != nil {
			cur.DisplayName = *req.DisplayName
		}
		if req.Email != nil {
			cur.Email = *req.Email
		}
		if req.IsAdmin != nil {
			cur.IsAdmin = *req.IsAdmin
		}
		if req.Disabled != nil {
			cur.Disabled = *req.Disabled
		}
		if err := validateProfile(cur.DisplayName, cur.Email); err != nil {
			return err
		}
		now := s.clk.Now()
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET display_name = ?, email = ?, is_admin = ?, disabled = ?, updated_at = ? WHERE id = ?`,
			strings.TrimSpace(cur.DisplayName), cur.Email, b2i(cur.IsAdmin), b2i(cur.Disabled), db.FormatTime(now), id); err != nil {
			return fmt.Errorf("update user %d: %w", id, err)
		}
		if err := audit.Record(ctx, tx, now, audit.Entry{Action: audit.UserUpdate, Target: audit.UserTarget(id), Details: changed}); err != nil {
			return err
		}
		if err := events.InsertServer(ctx, tx, now, api.EventUserUpdated, api.UserUpdatedData{UserID: id}); err != nil {
			return err
		}
		if cur.Disabled {
			return auth.RevokeUserTokens(ctx, tx, id, 0, now)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// SetPassword sets a password for a user (the reset by an administrator) and
// revokes all their tokens.
func (s *Service) SetPassword(ctx context.Context, id int64, req api.SetPasswordRequest) error {
	if err := auth.ValidatePassword("new_password", req.NewPassword); err != nil {
		return err
	}
	hash, err := s.hasher.Hash(ctx, req.NewPassword)
	if err != nil {
		return err
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error { return s.setPassword(ctx, tx, id, hash, req.MustChangePassword) })
}

// ResetPassword gives the user with the login a new random password that must
// be changed at the next login, and revokes all their tokens. It is what the
// command reset-password does; it works while the server runs. It returns the
// password; showing it to the operator is the caller's job.
func (s *Service) ResetPassword(ctx context.Context, login string) (password string, err error) {
	password, err = auth.GeneratePassword()
	if err != nil {
		return "", err
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return "", err
	}
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var id int64
		switch err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE login_key = ?`, auth.LoginKey(login)).Scan(&id); {
		case errors.Is(err, sql.ErrNoRows):
			return apierr.NewNotFound("user")
		case err != nil:
			return fmt.Errorf("find the user: %w", err)
		}
		return s.setPassword(ctx, tx, id, hash, true)
	})
	if err != nil {
		return "", err
	}
	return password, nil
}

func (s *Service) setPassword(ctx context.Context, tx *sql.Tx, id int64, hash string, mustChange bool) error {
	now := s.clk.Now()
	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, must_change_password = ?, updated_at = ? WHERE id = ?`,
		hash, b2i(mustChange), db.FormatTime(now), id)
	if err != nil {
		return fmt.Errorf("store the password of user %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("store the password of user %d: %w", id, err)
	} else if n == 0 {
		return apierr.NewNotFound("user")
	}
	if err := audit.Record(ctx, tx, now, audit.Entry{
		Action: audit.UserPasswordReset, Target: audit.UserTarget(id), Details: api.Object{"must_change_password": mustChange},
	}); err != nil {
		return err
	}
	return auth.RevokeUserTokens(ctx, tx, id, 0, now)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
