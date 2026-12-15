// Package setup holds the offline commands of the server that change the
// database without the HTTP API: init (create the data, the certificate and the
// first administrator) and reset-password (docs/plan/07-security-deploy.md §3).
package setup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"avcs/internal/clock"
	"avcs/internal/server/auth"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/internal/server/tlsutil"
	"avcs/internal/server/users"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// ErrAlreadyInitialized means that the database of the server exists.
var ErrAlreadyInitialized = errors.New("база данных уже существует: init выполняется один раз")

// ErrNotInitialized means that the database of the server does not exist.
var ErrNotInitialized = errors.New("база данных не найдена: сначала выполните init")

// ErrUserNotFound means that the login of reset-password is unknown.
var ErrUserNotFound = errors.New("пользователь не найден")

// Env are the dependencies that a test replaces.
type Env struct {
	Clock  clock.Clock
	Logger *slog.Logger
	// Hostname is os.Hostname in production; it goes into the certificate.
	Hostname func() (string, error)
}

func (e Env) withDefaults() Env {
	if e.Clock == nil {
		e.Clock = clock.Real{}
	}
	if e.Logger == nil {
		e.Logger = slog.New(slog.DiscardHandler)
	}
	if e.Hostname == nil {
		e.Hostname = os.Hostname
	}
	return e
}

// DBPath returns the file of the database of the configuration.
func DBPath(cfg *config.Config) string {
	return filepath.Join(cfg.Storage.DataDir, db.FileName)
}

// InitOptions are the arguments of Init.
type InitOptions struct {
	AdminLogin string
	// AdminPassword is optional. Without it a random password is made and the
	// administrator must change it at the first login.
	AdminPassword string
}

// InitResult is what init tells the operator.
type InitResult struct {
	DBPath   string
	ServerID string
	// AdminPassword is set only when init made the password itself.
	AdminPassword string
	// Fingerprint is the SHA-256 fingerprint of the certificate; "" when TLS is off.
	Fingerprint string
	// CertCreated is true when init made the self-signed certificate.
	CertCreated bool
}

// Init creates data_dir, the TLS certificate (mode self-signed), the database
// and the first administrator. It refuses to run when the database exists.
// When it fails after it began to create the database, it removes what it
// made, so that it can be run again.
func Init(ctx context.Context, cfg *config.Config, opts InitOptions, env Env) (res *InitResult, err error) {
	env = env.withDefaults()
	if err := users.ValidateLogin(opts.AdminLogin); err != nil {
		return nil, apiMessage(err)
	}
	password, generated := opts.AdminPassword, false
	if password == "" {
		if password, err = auth.GeneratePassword(); err != nil {
			return nil, err
		}
		generated = true
	} else if err := auth.ValidatePassword("admin-password", password); err != nil {
		return nil, apiMessage(err)
	}

	dbPath := DBPath(cfg)
	if _, err := os.Stat(dbPath); err == nil {
		return nil, fmt.Errorf("%w (%s)", ErrAlreadyInitialized, dbPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("check %s: %w", dbPath, err)
	}
	if err := os.MkdirAll(cfg.Storage.DataDir, 0o750); err != nil {
		return nil, fmt.Errorf("create the data directory: %w", err)
	}

	res = &InitResult{DBPath: dbPath}
	if cfg.TLS.Mode != config.TLSNone {
		if res.CertCreated, err = tlsutil.EnsureSelfSigned(cfg, env.Hostname, env.Clock); err != nil {
			return nil, fmt.Errorf("create the certificate: %w", err)
		}
		info, err := tlsutil.Inspect(cfg)
		if err != nil {
			return nil, fmt.Errorf("read the certificate: %w", err)
		}
		res.Fingerprint = info.Fingerprint
	}

	d, err := db.Open(ctx, dbPath, db.Options{Clock: env.Clock, Logger: env.Logger})
	if err != nil {
		removeDatabase(dbPath)
		return nil, err
	}
	defer func() {
		if cerr := d.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close the database: %w", cerr)
		}
		if err != nil {
			removeDatabase(dbPath)
		}
	}()

	res.ServerID = uuid.NewString()
	now := db.FormatTime(env.Clock.Now())
	if err = d.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO server_meta (key, value) VALUES ('server_id', ?), ('created_at', ?)`, res.ServerID, now)
		return err
	}); err != nil {
		return nil, fmt.Errorf("write server_meta: %w", err)
	}
	svc := users.New(d, env.Clock, auth.NewHasher(1))
	if _, err = svc.Create(ctx, api.CreateUserRequest{
		Login: opts.AdminLogin, DisplayName: opts.AdminLogin, Password: password,
		IsAdmin: true, MustChangePassword: generated,
	}); err != nil {
		return nil, fmt.Errorf("create the administrator: %w", apiMessage(err))
	}
	if generated {
		res.AdminPassword = password
	}
	return res, nil
}

// removeDatabase deletes the files of a database that init began to create.
func removeDatabase(path string) {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		// Nothing else can be done about a file that stays; the operator sees the error of init.
		_ = os.Remove(p)
	}
}

// ResetPassword gives the user with the login a new random password and
// returns it. The user must change it at the next login, and all their tokens
// are revoked. It works while the server runs (the database is in WAL mode).
func ResetPassword(ctx context.Context, cfg *config.Config, login string, env Env) (string, error) {
	env = env.withDefaults()
	dbPath := DBPath(cfg)
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w (%s)", ErrNotInitialized, dbPath)
	} else if err != nil {
		return "", fmt.Errorf("check %s: %w", dbPath, err)
	}
	d, err := db.Open(ctx, dbPath, db.Options{Clock: env.Clock, Logger: env.Logger})
	if err != nil {
		return "", err
	}
	password, err := users.New(d, env.Clock, auth.NewHasher(1)).ResetPassword(ctx, login)
	if cerr := d.Close(); cerr != nil && err == nil {
		err = fmt.Errorf("close the database: %w", cerr)
	}
	var ae *apierr.Error
	if errors.As(err, &ae) && ae.Code == apierr.NotFound {
		return "", fmt.Errorf("%w: %q", ErrUserNotFound, login)
	}
	if err != nil {
		return "", err
	}
	return password, nil
}

// apiMessage turns an API error into a plain error with its Russian message,
// for a command line that has no JSON.
func apiMessage(err error) error {
	var ae *apierr.Error
	if !errors.As(err, &ae) {
		return err
	}
	if reason, ok := ae.Details["reason"].(string); ok {
		return errors.New(reason)
	}
	return errors.New(ae.Message)
}
