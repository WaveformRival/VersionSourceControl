// Package locks manages the file locks of a repository
// (docs/plan/03-server-api.md §11, 02 §5.6).
package locks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"

	"avcs/internal/clock"
	"avcs/internal/server/audit"
	"avcs/internal/server/authz"
	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/internal/server/trees"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
)

const (
	// MaxItems is the most paths in one request.
	MaxItems = 10000
	// MaxCommentRunes is the longest comment of a lock.
	MaxCommentRunes = 500
	maxWorkspaceID  = 64
)

// Service works with locks.
type Service struct {
	db    *db.DB
	clk   clock.Clock
	trees *trees.Store
}

// New creates the Service.
func New(d *db.DB, clk clock.Clock, ts *trees.Store) *Service {
	return &Service{db: d, clk: clk, trees: ts}
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const selectLock = `SELECT l.path, u.id, u.login, u.display_name, l.workspace_id, COALESCE(w.name, ''), COALESCE(w.host_name, ''),
	l.branch, l.comment, l.created_at
	FROM locks l JOIN users u ON u.id = l.user_id LEFT JOIN workspaces w ON w.id = l.workspace_id AND w.repo_id = l.repo_id
	WHERE l.repo_id = ?`

func query(ctx context.Context, q querier, where string, args ...any) ([]api.Lock, error) {
	rows, err := q.QueryContext(ctx, selectLock+where+` ORDER BY l.path_key`, args...)
	if err != nil {
		return nil, fmt.Errorf("read locks: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor: Err reports failures
	out := []api.Lock{}
	for rows.Next() {
		var (
			l       api.Lock
			created string
		)
		if err := rows.Scan(&l.Path, &l.Owner.ID, &l.Owner.Login, &l.Owner.DisplayName, &l.WorkspaceID, &l.WorkspaceName,
			&l.HostName, &l.Branch, &l.Comment, &created); err != nil {
			return nil, fmt.Errorf("scan a lock: %w", err)
		}
		if l.CreatedAt, err = db.ParseTime(created); err != nil {
			return nil, fmt.Errorf("parse the time of the lock %q: %w", l.Path, err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read locks: %w", err)
	}
	return out, nil
}

// Key is the path key of a path (02 §3).
func Key(path string) string { return paths.PathKey(path) }

// LockedByOthers returns the locks of other users on the path keys.
func LockedByOthers(ctx context.Context, q querier, repoID, userID int64, keys map[string]struct{}) ([]api.Lock, error) {
	all, err := query(ctx, q, ` AND l.user_id <> ?`, repoID, userID)
	if err != nil {
		return nil, err
	}
	out := []api.Lock{}
	for _, l := range all {
		if _, ok := keys[Key(l.Path)]; ok {
			out = append(out, l)
		}
	}
	return out, nil
}

// ReleaseOwn deletes the locks of the user on the path keys and returns their
// paths. The locks must be read in the same transaction.
func ReleaseOwn(ctx context.Context, tx *sql.Tx, repoID, userID int64, keys map[string]struct{}) ([]string, error) {
	mine, err := query(ctx, tx, ` AND l.user_id = ?`, repoID, userID)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, l := range mine {
		if _, ok := keys[Key(l.Path)]; !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM locks WHERE repo_id = ? AND path_key = ?`, repoID, Key(l.Path)); err != nil {
			return nil, fmt.Errorf("release the lock %q: %w", l.Path, err)
		}
		out = append(out, l.Path)
	}
	return out, nil
}

// List returns the locks, optionally below a path prefix and of one user.
func (s *Service) List(ctx context.Context, acc *authz.Access, prefix, login string) ([]api.Lock, error) {
	where, args := "", []any{acc.RepoID}
	if prefix != "" {
		where += ` AND substr(l.path_key, 1, ?) = ?`
		k := Key(prefix)
		args = append(args, utf8.RuneCountInString(k), k)
	}
	if login != "" {
		where += ` AND u.login = ?`
		args = append(args, login)
	}
	return query(ctx, s.db.Read(ctx), where, args...)
}

func checkPath(p string) error {
	if err := paths.Validate(p); err != nil {
		var ip *paths.InvalidPathError
		if errors.As(err, &ip) {
			return apierr.FromInvalidPathError(ip)
		}
		return err
	}
	return nil
}

// Acquire locks the files, all or none (03 §11).
func (s *Service) Acquire(ctx context.Context, acc *authz.Access, userID int64, req api.AcquireLocksRequest) ([]api.Lock, error) {
	if n := len(req.Items); n < 1 || n > MaxItems {
		return nil, apierr.NewValidationFailed("items", fmt.Sprintf("элементов: от 1 до %d", MaxItems))
	}
	if n := len(req.WorkspaceID); n < 1 || n > maxWorkspaceID {
		return nil, apierr.NewValidationFailed("workspace_id", "не задан идентификатор рабочей копии")
	}
	if utf8.RuneCountInString(req.Comment) > MaxCommentRunes {
		return nil, apierr.NewValidationFailed("comment", fmt.Sprintf("комментарий: не больше %d символов", MaxCommentRunes))
	}
	keys := map[string]struct{}{}
	items := make([]api.LockItem, 0, len(req.Items))
	for _, it := range req.Items {
		if err := checkPath(it.Path); err != nil {
			return nil, err
		}
		if _, dup := keys[Key(it.Path)]; dup {
			continue
		}
		keys[Key(it.Path)] = struct{}{}
		items = append(items, it)
	}
	if err := acc.RequireWritable(); err != nil {
		return nil, err
	}
	branch := req.Branch
	if branch == "" {
		branch = acc.DefaultBranch
	}

	var out []api.Lock
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var (
			branchName string
			root       []byte
		)
		err := tx.QueryRowContext(ctx,
			`SELECT b.name, c.root_tree FROM branches b JOIN commits c ON c.repo_id = b.repo_id AND c.id = b.head_commit_id
			  WHERE b.repo_id = ? AND b.name_key = ? AND b.deleted_at IS NULL`, acc.RepoID, authz.Key(branch)).Scan(&branchName, &root)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.NewNotFound("branch")
		}
		if err != nil {
			return fmt.Errorf("read the branch %q: %w", branch, err)
		}
		rootHash, err := ToHash(root)
		if err != nil {
			return fmt.Errorf("root tree of branch %q: %w", branch, err)
		}
		// 1. Locks of others come first.
		others, err := LockedByOthers(ctx, tx, acc.RepoID, userID, keys)
		if err != nil {
			return err
		}
		if len(others) > 0 {
			return apierr.NewLockedByOther(others)
		}
		// 2. The version the client has must be the head.
		var stale []api.NotAtHeadItem
		for _, it := range items {
			e, err := s.trees.Lookup(ctx, tx, acc.RepoID, rootHash, it.Path)
			if err != nil {
				return fmt.Errorf("look up %q: %w", it.Path, err)
			}
			var headBlob *hash.Hash
			var headCommit *int64
			if e != nil {
				h, err := hash.Parse(e.Hash)
				if err != nil {
					return fmt.Errorf("blob of %q: %w", it.Path, err)
				}
				c := e.Commit
				headBlob, headCommit = &h, &c
			}
			if !sameBlob(headBlob, it.BaseBlob) {
				stale = append(stale, api.NotAtHeadItem{Path: it.Path, HeadBlob: headBlob, HeadCommit: headCommit})
			}
		}
		if len(stale) > 0 {
			return apierr.NewNotAtHead(stale)
		}
		// 3. Take them (a lock of the same user is renewed).
		now := s.clk.Now()
		for _, it := range items {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR REPLACE INTO locks (repo_id, path_key, path, user_id, workspace_id, branch, comment, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				acc.RepoID, Key(it.Path), it.Path, userID, req.WorkspaceID, branchName, req.Comment, db.FormatTime(now)); err != nil {
				return fmt.Errorf("lock %q: %w", it.Path, err)
			}
		}
		// 4. The answer and the event.
		out = make([]api.Lock, 0, len(items))
		all, err := query(ctx, tx, ` AND l.user_id = ?`, acc.RepoID, userID)
		if err != nil {
			return err
		}
		pathsOut := []string{}
		for _, l := range all {
			if _, ok := keys[Key(l.Path)]; ok {
				out = append(out, l)
				pathsOut = append(pathsOut, l.Path)
			}
		}
		owner, err := events.User(ctx, tx, userID)
		if err != nil {
			return err
		}
		host := ""
		if len(out) > 0 {
			host = out[0].HostName
		}
		return events.Insert(ctx, tx, now, acc.RepoID, api.EventLocksAcquired, api.LocksAcquiredData{
			Owner: owner, WorkspaceID: req.WorkspaceID, HostName: host, Paths: pathsOut,
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func sameBlob(a, b *hash.Hash) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Release removes locks. A user releases their own; with force a maintainer
// also releases those of others. A path without a lock is skipped.
func (s *Service) Release(ctx context.Context, acc *authz.Access, userID int64, req api.ReleaseLocksRequest) (*api.ReleaseLocksResponse, error) {
	if req.Force && !authz.Allows(acc.Role, api.RoleMaintainer) {
		return nil, apierr.NewForbidden(api.RoleMaintainer)
	}
	if n := len(req.Paths); n < 1 || n > MaxItems {
		return nil, apierr.NewValidationFailed("paths", fmt.Sprintf("путей: от 1 до %d", MaxItems))
	}
	keys := map[string]struct{}{}
	for _, p := range req.Paths {
		if err := checkPath(p); err != nil {
			return nil, err
		}
		keys[Key(p)] = struct{}{}
	}
	if err := acc.RequireWritable(); err != nil {
		return nil, err
	}
	resp := &api.ReleaseLocksResponse{Released: api.List[string]{}, NotOwned: api.List[string]{}}
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		all, err := query(ctx, tx, ``, acc.RepoID)
		if err != nil {
			return err
		}
		byOwner := map[int64]*api.LocksReleasedData{}
		var order []int64
		forced := false
		for _, l := range all {
			if _, ok := keys[Key(l.Path)]; !ok {
				continue
			}
			if l.Owner.ID != userID && !req.Force {
				resp.NotOwned = append(resp.NotOwned, l.Path)
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM locks WHERE repo_id = ? AND path_key = ?`, acc.RepoID, Key(l.Path)); err != nil {
				return fmt.Errorf("release the lock %q: %w", l.Path, err)
			}
			resp.Released = append(resp.Released, l.Path)
			d := byOwner[l.Owner.ID]
			if d == nil {
				d = &api.LocksReleasedData{Owner: l.Owner, Paths: api.List[string]{}}
				byOwner[l.Owner.ID] = d
				order = append(order, l.Owner.ID)
			}
			d.Paths = append(d.Paths, l.Path)
			forced = forced || l.Owner.ID != userID
		}
		if len(resp.Released) == 0 {
			return nil
		}
		now := s.clk.Now()
		var actor *api.UserShort
		if forced {
			u, err := events.User(ctx, tx, userID)
			if err != nil {
				return err
			}
			actor = &u
		}
		sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
		var forcedPaths []string
		for _, id := range order {
			d := byOwner[id]
			if id != userID {
				d.ForcedBy = actor
				forcedPaths = append(forcedPaths, d.Paths...)
			}
			if err := events.Insert(ctx, tx, now, acc.RepoID, api.EventLocksReleased, d); err != nil {
				return err
			}
		}
		if forced {
			return audit.Record(ctx, tx, now, audit.Entry{
				Action: audit.LockForceRelease, Target: audit.RepoTarget(acc.Name), Details: api.Object{"paths": forcedPaths},
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// ToHash converts the bytes of a hash column.
func ToHash(b []byte) (hash.Hash, error) {
	var h hash.Hash
	if len(b) != len(h) {
		return h, fmt.Errorf("a hash of %d bytes, want %d", len(b), len(h))
	}
	copy(h[:], b)
	return h, nil
}
