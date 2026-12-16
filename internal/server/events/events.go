// Package events writes the events of repositories into the events table
// (docs/plan/03-server-api.md §14, 02 §5.7). Only the write side lives here
// for now: the hub and the WebSocket endpoint are T2.8.
package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"avcs/internal/server/db"
	"avcs/pkg/api"
)

// Insert stores an event of the repository inside the transaction of the
// action that caused it. data is encoded as JSON.
func Insert(ctx context.Context, tx *sql.Tx, now time.Time, repoID int64, typ string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode the data of event %s: %w", typ, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (repo_id, type, data, created_at) VALUES (?, ?, ?, ?)`,
		repoID, typ, string(raw), db.FormatTime(now)); err != nil {
		return fmt.Errorf("insert event %s: %w", typ, err)
	}
	return nil
}

// User returns the short form of a user for the data of events.
func User(ctx context.Context, tx *sql.Tx, id int64) (api.UserShort, error) {
	u := api.UserShort{ID: id}
	if err := tx.QueryRowContext(ctx, `SELECT login, display_name FROM users WHERE id = ?`, id).Scan(&u.Login, &u.DisplayName); err != nil {
		return u, fmt.Errorf("read user %d: %w", id, err)
	}
	return u, nil
}

// InsertServer stores an event that belongs to no repository.
func InsertServer(ctx context.Context, tx *sql.Tx, now time.Time, typ string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode the data of event %s: %w", typ, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (repo_id, type, data, created_at) VALUES (NULL, ?, ?, ?)`,
		typ, string(raw), db.FormatTime(now)); err != nil {
		return fmt.Errorf("insert event %s: %w", typ, err)
	}
	return nil
}
