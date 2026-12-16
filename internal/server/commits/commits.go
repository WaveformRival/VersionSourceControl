// Package commits creates the commits of a repository and reads its history,
// snapshots and diffs (docs/plan/03-server-api.md §10, 02 §5.4).
package commits

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"

	"avcs/internal/clock"
	"avcs/internal/server/authz"
	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/internal/server/locks"
	"avcs/internal/server/trees"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
)

const (
	// MaxChanges is the most changes in one commit.
	MaxChanges = 200000
	// MaxMessageRunes is the longest message.
	MaxMessageRunes = 10000
	maxWorkspaceID  = 64
)

// Service works with commits.
type Service struct {
	db    *db.DB
	clk   clock.Clock
	trees *trees.Store
	locks sync.Map // repo id → *sync.Mutex
}

// New creates the Service.
func New(d *db.DB, clk clock.Clock, ts *trees.Store) *Service {
	return &Service{db: d, clk: clk, trees: ts}
}

// repoLock serializes the commits of one repository inside the process (03 §10).
func (s *Service) repoLock(repoID int64) *sync.Mutex {
	m, _ := s.locks.LoadOrStore(repoID, &sync.Mutex{})
	mu, _ := m.(*sync.Mutex)
	return mu
}

type parsed struct {
	req     api.CreateCommitRequest
	message string
	changes []trees.Change
	blobs   map[hash.Hash]int64 // new blob → size announced by the client
	moved   map[string]*string  // path key → moved_from
}

func validate(req api.CreateCommitRequest) (*parsed, error) {
	p := &parsed{req: req, blobs: map[hash.Hash]int64{}, moved: map[string]*string{}}
	p.message = strings.TrimSpace(req.Message)
	if n := utf8.RuneCountInString(p.message); n < 1 || n > MaxMessageRunes {
		return nil, apierr.NewValidationFailed("message", fmt.Sprintf("сообщение: от 1 до %d символов", MaxMessageRunes))
	}
	if n := len(req.Changes); n < 1 || n > MaxChanges {
		return nil, apierr.NewValidationFailed("changes", fmt.Sprintf("изменений: от 1 до %d", MaxChanges))
	}
	if len(req.WorkspaceID) > maxWorkspaceID {
		return nil, apierr.NewValidationFailed("workspace_id", "идентификатор рабочей копии слишком длинный")
	}
	for _, c := range req.Changes {
		tc := trees.Change{Path: c.Path, Action: c.Action, Size: c.Size}
		switch c.Action {
		case api.ActionAdd:
			if c.BaseBlob != nil {
				return nil, apierr.NewValidationFailed("changes", "у add base_blob должен быть null: "+c.Path)
			}
		case api.ActionModify, api.ActionDelete:
			if c.BaseBlob == nil {
				return nil, apierr.NewValidationFailed("changes", "не задан base_blob: "+c.Path)
			}
			tc.BaseBlob = *c.BaseBlob
		default:
			return nil, apierr.NewValidationFailed("changes", "действие изменения: add, modify или delete")
		}
		if c.Action != api.ActionDelete {
			if c.NewBlob == nil {
				return nil, apierr.NewValidationFailed("changes", "не задан new_blob: "+c.Path)
			}
			if c.Size < 0 {
				return nil, apierr.NewValidationFailed("changes", "размер не может быть отрицательным: "+c.Path)
			}
			tc.NewBlob = *c.NewBlob
			if prev, ok := p.blobs[*c.NewBlob]; ok && prev != c.Size {
				return nil, apierr.NewValidationFailed("changes", "один blob указан с разными размерами: "+c.Path)
			}
			p.blobs[*c.NewBlob] = c.Size
		}
		tc.MovedFrom = ""
		if c.MovedFrom != nil {
			tc.MovedFrom = *c.MovedFrom
		}
		p.changes = append(p.changes, tc)
	}
	return p, nil
}

// Create makes a commit (03 §10). created is false when the request_id was
// used already: the answer is then the old commit.
func (s *Service) Create(ctx context.Context, acc *authz.Access, authorID int64, req api.CreateCommitRequest) (resp *api.CreateCommitResponse, created bool, err error) {
	if _, err := uuid.Parse(req.RequestID); err != nil {
		return nil, false, apierr.NewValidationFailed("request_id", "request_id должен быть UUID")
	}
	mu := s.repoLock(acc.RepoID)
	mu.Lock()
	defer mu.Unlock()

	// 1. A request that was done is answered with its commit.
	if id, ok, err := s.byRequest(ctx, acc.RepoID, req.RequestID); err != nil {
		return nil, false, err
	} else if ok {
		c, err := s.getCommit(ctx, s.db.Read(ctx), acc.RepoID, id)
		if err != nil {
			return nil, false, err
		}
		return &api.CreateCommitResponse{Commit: *c, ReleasedLocks: api.List[string]{}}, false, nil
	}
	// 2. Fields.
	p, err := validate(req)
	if err != nil {
		return nil, false, err
	}
	if err := acc.RequireWritable(); err != nil {
		return nil, false, err
	}

	var (
		newID    int64
		released []string
	)
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		newID, released, err = s.create(ctx, tx, acc, authorID, p)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	c, err := s.getCommit(ctx, s.db.Read(ctx), acc.RepoID, newID)
	if err != nil {
		return nil, false, err
	}
	return &api.CreateCommitResponse{Commit: *c, ReleasedLocks: released}, true, nil
}

func (s *Service) byRequest(ctx context.Context, repoID int64, requestID string) (int64, bool, error) {
	var id int64
	err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT id FROM commits WHERE repo_id = ? AND request_id = ?`, repoID, requestID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("look up request %s: %w", requestID, err)
	}
	return id, true, nil
}

func (s *Service) create(ctx context.Context, tx *sql.Tx, acc *authz.Access, authorID int64, p *parsed) (int64, []string, error) {
	// 3. The new blobs exist and have the announced sizes.
	var missing []hash.Hash
	for h, size := range p.blobs {
		var have int64
		err := tx.QueryRowContext(ctx, `SELECT size FROM blobs WHERE repo_id = ? AND hash = ?`, acc.RepoID, h[:]).Scan(&have)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			missing = append(missing, h)
		case err != nil:
			return 0, nil, fmt.Errorf("look up blob %s: %w", h, err)
		case have != size:
			return 0, nil, apierr.NewValidationFailed("changes", fmt.Sprintf("размер blob %s: в запросе %d, на сервере %d", h, size, have))
		}
	}
	if len(missing) > 0 {
		sortHashes(missing)
		return 0, nil, apierr.NewBlobMissing(missing)
	}

	// 4. The branch and its protection.
	branch := p.req.Branch
	if branch == "" {
		branch = acc.DefaultBranch
	}
	var (
		branchID, head int64
		branchName     string
		protected      int
		root           []byte
		nextID         int64
	)
	err := tx.QueryRowContext(ctx,
		`SELECT b.id, b.name, b.head_commit_id, b.protected, c.root_tree
		   FROM branches b JOIN commits c ON c.repo_id = b.repo_id AND c.id = b.head_commit_id
		  WHERE b.repo_id = ? AND b.name_key = ? AND b.deleted_at IS NULL`, acc.RepoID, authz.Key(branch)).
		Scan(&branchID, &branchName, &head, &protected, &root)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, apierr.NewNotFound("branch")
	}
	if err != nil {
		return 0, nil, fmt.Errorf("read branch %q: %w", branch, err)
	}
	if protected == 1 && !authz.Allows(acc.Role, api.RoleMaintainer) {
		return 0, nil, apierr.NewBranchProtected()
	}
	// 5. Files locked by another user cannot be committed.
	keys := make(map[string]struct{}, len(p.changes))
	for _, c := range p.req.Changes {
		keys[locks.Key(c.Path)] = struct{}{}
	}
	if others, err := locks.LockedByOthers(ctx, tx, acc.RepoID, authorID, keys); err != nil {
		return 0, nil, err
	} else if len(others) > 0 {
		return 0, nil, apierr.NewLockedByOther(others)
	}
	if err := tx.QueryRowContext(ctx, `SELECT next_commit_id FROM repos WHERE id = ?`, acc.RepoID).Scan(&nextID); err != nil {
		return 0, nil, fmt.Errorf("read next_commit_id: %w", err)
	}

	// 5. (Locks of other users: T2.7.)
	// 6. The tree.
	rootHash, err := toHash(root)
	if err != nil {
		return 0, nil, fmt.Errorf("root tree of commit %d: %w", head, err)
	}
	res, err := s.trees.Apply(ctx, tx, acc.RepoID, rootHash, nextID, p.changes)
	if err != nil {
		return 0, nil, err
	}
	if len(res.Conflicts) > 0 {
		if err := s.fillAuthors(ctx, tx, acc.RepoID, res.Conflicts); err != nil {
			return 0, nil, err
		}
		return 0, nil, apierr.NewOutOfDate(res.Conflicts)
	}

	// 7. The rows.
	now := db.FormatTime(s.clk.Now())
	var ws any
	if p.req.WorkspaceID != "" {
		ws = p.req.WorkspaceID
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO commits (repo_id, id, branch_id, first_parent_id, second_parent_id, root_tree, author_id, message, workspace_id, request_id, change_count, created_at)
		 VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?)`,
		acc.RepoID, nextID, branchID, head, res.Root[:], authorID, p.message, ws, p.req.RequestID, len(p.changes), now); err != nil {
		return 0, nil, fmt.Errorf("insert commit %d: %w", nextID, err)
	}
	if ws != nil {
		// 03 §8: a commit counts as a sign of life of the workspace (if it is registered).
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET last_seen_at = ? WHERE id = ? AND repo_id = ? AND user_id = ? AND deleted_at IS NULL`,
			now, p.req.WorkspaceID, acc.RepoID, authorID); err != nil {
			return 0, nil, fmt.Errorf("touch the workspace: %w", err)
		}
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO commit_changes (repo_id, commit_id, path_key, path, action, old_blob, new_blob, size, moved_from) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, nil, fmt.Errorf("prepare the changes: %w", err)
	}
	defer stmt.Close() //nolint:errcheck // closed with the transaction as well
	for i, c := range p.req.Changes {
		var oldBlob, newBlob, moved any
		if c.BaseBlob != nil {
			oldBlob = c.BaseBlob[:]
		}
		if c.NewBlob != nil {
			newBlob = c.NewBlob[:]
		}
		if c.MovedFrom != nil {
			moved = *c.MovedFrom
		}
		if _, err := stmt.ExecContext(ctx, acc.RepoID, nextID, strings.ToLower(c.Path), c.Path, string(c.Action), oldBlob, newBlob, c.Size, moved); err != nil {
			return 0, nil, fmt.Errorf("insert change %d of commit %d: %w", i, nextID, err)
		}
	}
	for h := range p.blobs {
		if _, err := tx.ExecContext(ctx, `UPDATE blobs SET committed = 1 WHERE repo_id = ? AND hash = ?`, acc.RepoID, h[:]); err != nil {
			return 0, nil, fmt.Errorf("mark blob %s as committed: %w", h, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE branches SET head_commit_id = ? WHERE id = ?`, nextID, branchID); err != nil {
		return 0, nil, fmt.Errorf("move the head of branch %d: %w", branchID, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE repos SET next_commit_id = ? WHERE id = ?`, nextID+1, acc.RepoID); err != nil {
		return 0, nil, fmt.Errorf("update next_commit_id: %w", err)
	}
	// 8. The author's locks on the committed paths go, except keep_locks.
	released := []string{}
	if p.req.ReleaseLocks {
		rel := make(map[string]struct{}, len(keys))
		for k := range keys {
			rel[k] = struct{}{}
		}
		for _, k := range p.req.KeepLocks {
			delete(rel, locks.Key(k))
		}
		var err error
		if released, err = locks.ReleaseOwn(ctx, tx, acc.RepoID, authorID, rel); err != nil {
			return 0, nil, err
		}
	}
	// 9. Events (published by the hub after COMMIT: T2.8).
	author, err := events.User(ctx, tx, authorID)
	if err != nil {
		return 0, nil, err
	}
	at := s.clk.Now()
	if err := events.Insert(ctx, tx, at, acc.RepoID, api.EventCommitCreated, api.CommitCreatedData{
		Branch: branchName, CommitID: nextID, Author: author, Message: p.message, ChangeCount: int64(len(p.changes)),
	}); err != nil {
		return 0, nil, err
	}
	if len(released) > 0 {
		if err := events.Insert(ctx, tx, at, acc.RepoID, api.EventLocksReleased, api.LocksReleasedData{Owner: author, Paths: released}); err != nil {
			return 0, nil, err
		}
	}
	return nextID, released, nil
}

// fillAuthors sets head_author of the conflicts from the commit that made the
// file at the head.
func (s *Service) fillAuthors(ctx context.Context, tx *sql.Tx, repoID int64, conflicts []api.Conflict) error {
	for i := range conflicts {
		c := &conflicts[i]
		if c.HeadCommit == nil {
			continue
		}
		var u api.UserShort
		err := tx.QueryRowContext(ctx,
			`SELECT u.id, u.login, u.display_name FROM commits c JOIN users u ON u.id = c.author_id WHERE c.repo_id = ? AND c.id = ?`,
			repoID, *c.HeadCommit).Scan(&u.ID, &u.Login, &u.DisplayName)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read the author of commit %d: %w", *c.HeadCommit, err)
		}
		c.HeadAuthor = &u
	}
	return nil
}

func sortHashes(h []hash.Hash) {
	sort.Slice(h, func(i, j int) bool { return bytes.Compare(h[i][:], h[j][:]) < 0 })
}

// toHash converts the bytes of a BLOB column into a hash.
func toHash(b []byte) (hash.Hash, error) {
	var h hash.Hash
	if len(b) != len(h) {
		return h, fmt.Errorf("a hash of %d bytes in the database, want %d", len(b), len(h))
	}
	copy(h[:], b)
	return h, nil
}
