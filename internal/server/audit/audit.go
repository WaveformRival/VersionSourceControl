// Package audit writes and reads the audit log of the server
// (docs/plan/07-security-deploy.md §1.4, 03 §12). A record is written inside
// the transaction of the action it describes, so an action and its record
// stand or fall together.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// The actions of the log (07 §1.4). Only the ones that the server can do now
// are used; the others join with the tasks that add the actions.
const (
	UserLoginFailed    = "user.login_failed"
	UserCreate         = "user.create"
	UserUpdate         = "user.update"
	UserPasswordReset  = "user.password_reset"
	UserPasswordChange = "user.password_change"
	RepoCreate         = "repo.create"
	RepoUpdate         = "repo.update"
	RepoArchive        = "repo.archive"
	RepoDelete         = "repo.delete"
	MemberSet          = "member.set"
	MemberRemove       = "member.remove"
	BranchCreate       = "branch.create"
	BranchDelete       = "branch.delete"
	BranchProtect      = "branch.protect"
	LockForceRelease   = "lock.force_release"
	JobStart           = "job.start"
	ServerStart        = "server.start"
)

// Actions lists every action of 07 §1.4.
func Actions() []string {
	return []string{
		UserLoginFailed, UserCreate, UserUpdate, UserPasswordReset, UserPasswordChange,
		RepoCreate, RepoUpdate, RepoArchive, RepoDelete, MemberSet, MemberRemove,
		BranchCreate, BranchDelete, BranchProtect, LockForceRelease, JobStart, ServerStart,
	}
}

// Target helpers: the form of audit_log.target (the plan leaves it open).

// UserTarget is the target of an action on a user.
func UserTarget(id int64) string { return fmt.Sprintf("user:%d", id) }

// RepoTarget is the target of an action on a repository.
func RepoTarget(name string) string { return "repo:" + name }

type ctxKey int

const (
	actorKey ctxKey = iota
	ipKey
)

// WithActor returns ctx that remembers the user who does the actions.
func WithActor(ctx context.Context, userID int64) context.Context {
	return context.WithValue(ctx, actorKey, userID)
}

// WithIP returns ctx that remembers the address (without the port) of the client.
func WithIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, ipKey, ip)
}

// Entry is a record to write. A zero UserID takes the user of ctx (WithActor),
// and with none the record has no user (the command line, a failed login).
type Entry struct {
	UserID  int64
	Action  string
	Target  string
	Details api.Object
}

// Record writes the entry inside tx. The address comes from ctx (WithIP).
func Record(ctx context.Context, tx *sql.Tx, now time.Time, e Entry) error {
	if e.Action == "" {
		return fmt.Errorf("audit: the action is empty")
	}
	uid := e.UserID
	if uid == 0 {
		uid, _ = ctx.Value(actorKey).(int64)
	}
	var user any
	if uid != 0 {
		user = uid
	}
	ip, _ := ctx.Value(ipKey).(string)
	details, err := json.Marshal(e.Details)
	if err != nil {
		return fmt.Errorf("audit: encode the details of %s: %w", e.Action, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO audit_log (user_id, action, target, details, ip, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		user, e.Action, e.Target, string(details), ip, db.FormatTime(now)); err != nil {
		return fmt.Errorf("audit: write %s: %w", e.Action, err)
	}
	return nil
}

const (
	// DefaultLimit is the size of a page when the request names none.
	DefaultLimit = 100
	// MaxLimit is the largest page.
	MaxLimit = 500
)

// List returns a page of the log, the newest first. before (0 for none) keeps
// only the records with a smaller id; limit is DefaultLimit when 0 and at most
// MaxLimit. NextBefore of the result is nil on the last page, and otherwise it
// is the id to pass as before to get the next page.
func List(ctx context.Context, d *db.DB, before int64, limit int) (*api.AuditResponse, error) {
	if before < 0 {
		return nil, apierr.NewValidationFailed("before", "before должен быть положительным числом")
	}
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit < 0 || limit > MaxLimit {
		return nil, apierr.NewValidationFailed("limit", fmt.Sprintf("limit: от 1 до %d", MaxLimit))
	}
	bound := int64(1<<63 - 1)
	if before > 0 {
		bound = before
	}
	rows, err := d.Read(ctx).QueryContext(ctx,
		`SELECT a.id, a.user_id, u.login, u.display_name, a.action, a.target, a.details, a.ip, a.created_at
		   FROM audit_log a LEFT JOIN users u ON u.id = a.user_id
		  WHERE a.id < ? ORDER BY a.id DESC LIMIT ?`, bound, limit+1)
	if err != nil {
		return nil, fmt.Errorf("read the audit log: %w", err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	resp := &api.AuditResponse{Entries: api.List[api.AuditEntry]{}}
	for rows.Next() {
		var (
			e              api.AuditEntry
			uid            sql.NullInt64
			login, display sql.NullString
			details, at    string
		)
		if err := rows.Scan(&e.ID, &uid, &login, &display, &e.Action, &e.Target, &details, &e.IP, &at); err != nil {
			return nil, fmt.Errorf("read the audit log: %w", err)
		}
		if uid.Valid && login.Valid {
			e.User = &api.UserShort{ID: uid.Int64, Login: login.String, DisplayName: display.String}
		}
		if err := json.Unmarshal([]byte(details), &e.Details); err != nil {
			return nil, fmt.Errorf("decode the details of audit record %d: %w", e.ID, err)
		}
		if e.CreatedAt, err = db.ParseTime(at); err != nil {
			return nil, err
		}
		resp.Entries = append(resp.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the audit log: %w", err)
	}
	if len(resp.Entries) > limit {
		resp.Entries = resp.Entries[:limit]
		next := resp.Entries[limit-1].ID
		resp.NextBefore = &next
	}
	return resp, nil
}
