package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"avcs/pkg/api"
)

// ErrServerNotFound means that the server is not in agent.db.
var ErrServerNotFound = errors.New("server not found")

// ErrServerHasWorkspaces means that a server with workspaces cannot be removed (04 §12).
var ErrServerHasWorkspaces = errors.New("server has workspaces")

// Server is a row of the servers table (04 §2.1).
type Server struct {
	URL         string
	ServerID    string
	Name        string
	Login       string
	User        *api.User // nil before the first login
	CertPin     string    // lower case hex of SHA-256 of the certificate; empty = system roots
	LastEventID int64
	AddedAt     time.Time
}

const serverColumns = `url, server_id, name, login, user_json, cert_pin, last_event_id, added_at`

type scanner interface{ Scan(dest ...any) error }

func scanServer(r scanner) (Server, error) {
	var s Server
	var userJSON, added string
	if err := r.Scan(&s.URL, &s.ServerID, &s.Name, &s.Login, &userJSON, &s.CertPin, &s.LastEventID, &added); err != nil {
		return Server{}, err //nolint:wrapcheck // wrapped by the callers
	}
	if userJSON != "" && userJSON != "{}" {
		var u api.User
		if err := json.Unmarshal([]byte(userJSON), &u); err != nil {
			return Server{}, fmt.Errorf("decode the user of %s: %w", s.URL, err)
		}
		s.User = &u
	}
	t, err := time.Parse(time.RFC3339Nano, added)
	if err != nil {
		return Server{}, fmt.Errorf("decode added_at of %s: %w", s.URL, err)
	}
	s.AddedAt = t
	return s, nil
}

// Server returns the server with the URL, or ErrServerNotFound.
func (s *Store) Server(ctx context.Context, url string) (Server, error) {
	srv, err := scanServer(s.db.QueryRowContext(ctx, `SELECT `+serverColumns+` FROM servers WHERE url = ?`, url))
	if errors.Is(err, sql.ErrNoRows) {
		return Server{}, ErrServerNotFound
	}
	if err != nil {
		return Server{}, fmt.Errorf("read the server %s: %w", url, err)
	}
	return srv, nil
}

// Servers returns all servers, the oldest first.
func (s *Store) Servers(ctx context.Context) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+serverColumns+` FROM servers ORDER BY added_at, url`)
	if err != nil {
		return nil, fmt.Errorf("list the servers: %w", err)
	}
	defer func() { _ = rows.Close() }() // a read-only cursor: the error of Err is checked below
	var out []Server
	for rows.Next() {
		srv, err := scanServer(rows)
		if err != nil {
			return nil, fmt.Errorf("list the servers: %w", err)
		}
		out = append(out, srv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the servers: %w", err)
	}
	return out, nil
}

// EnsureServer adds the server if it is not there yet.
func (s *Store) EnsureServer(ctx context.Context, url string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO servers(url, added_at) VALUES(?, ?) ON CONFLICT(url) DO NOTHING`,
		url, s.clk.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("add the server %s: %w", url, err)
	}
	return nil
}

func (s *Store) updateServer(ctx context.Context, url, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, append(args, url)...)
	if err != nil {
		return fmt.Errorf("update the server %s: %w", url, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrServerNotFound
	}
	return nil
}

// SetServerInfo records what GET /server/info said.
func (s *Store) SetServerInfo(ctx context.Context, url string, info api.ServerInfo) error {
	return s.updateServer(ctx, url, `UPDATE servers SET server_id = ?, name = ? WHERE url = ?`, info.ServerID, info.ServerName)
}

// SetCertPin records the trusted fingerprint of the server (TOFU, 04 §8.1).
func (s *Store) SetCertPin(ctx context.Context, url, pin string) error {
	return s.updateServer(ctx, url, `UPDATE servers SET cert_pin = ? WHERE url = ?`, pin)
}

// SetServerUser records the user of the last login; nil clears it (logout).
func (s *Store) SetServerUser(ctx context.Context, url, login string, user *api.User) error {
	raw := "{}"
	if user != nil {
		b, err := json.Marshal(user)
		if err != nil {
			return fmt.Errorf("encode the user: %w", err)
		}
		raw = string(b)
	}
	return s.updateServer(ctx, url, `UPDATE servers SET login = ?, user_json = ? WHERE url = ?`, login, raw)
}

// SetLastEventID records the id of the last processed event of the server.
func (s *Store) SetLastEventID(ctx context.Context, url string, id int64) error {
	return s.updateServer(ctx, url, `UPDATE servers SET last_event_id = ? WHERE url = ?`, id)
}

// RemoveServer deletes the server; it fails with ErrServerHasWorkspaces while a workspace uses it.
func (s *Store) RemoveServer(ctx context.Context, url string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("remove the server %s: %w", url, err)
	}
	defer func() { _ = tx.Rollback() }() // after a commit it does nothing; before, the error is already reported
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspaces WHERE server_url = ?`, url).Scan(&n); err != nil {
		return fmt.Errorf("count the workspaces of %s: %w", url, err)
	}
	if n > 0 {
		return ErrServerHasWorkspaces
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM servers WHERE url = ?`, url); err != nil {
		return fmt.Errorf("delete the server %s: %w", url, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("remove the server %s: %w", url, err)
	}
	return nil
}
