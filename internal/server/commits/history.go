package commits

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"avcs/internal/server/authz"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

const (
	// DefaultHistoryLimit and MaxHistoryLimit bound a page of the history.
	DefaultHistoryLimit = 50
	// MaxHistoryLimit is the largest page of the history.
	MaxHistoryLimit = 500
	// DefaultChangesLimit is the page of the changes of a commit when none is asked.
	DefaultChangesLimit = 1000
	// MaxChangesLimit is the largest page of the changes of a commit.
	MaxChangesLimit = 5000
)

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const (
	commitCols = `SELECT c.id, b.name, c.first_parent_id, c.second_parent_id, u.id, u.login, u.display_name,
	c.message, c.created_at, c.change_count, c.workspace_id`
	commitFrom   = ` FROM commits c JOIN branches b ON b.id = c.branch_id JOIN users u ON u.id = c.author_id`
	selectCommit = commitCols + commitFrom
)

type rowScanner interface{ Scan(dest ...any) error }

func scanCommit(row rowScanner, extra ...any) (*api.Commit, error) {
	var (
		c             api.Commit
		first, second sql.NullInt64
		created       string
		workspace     sql.NullString
	)
	dest := append([]any{&c.ID, &c.Branch, &first, &second, &c.Author.ID, &c.Author.Login, &c.Author.DisplayName,
		&c.Message, &created, &c.ChangeCount, &workspace}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	c.Parents = api.List[int64]{}
	if first.Valid {
		c.Parents = append(c.Parents, first.Int64)
	}
	if second.Valid {
		c.Parents = append(c.Parents, second.Int64)
	}
	if workspace.Valid {
		c.WorkspaceID = &workspace.String
	}
	t, err := parseTime(created)
	if err != nil {
		return nil, err
	}
	c.CreatedAt = t
	return &c, nil
}

func (s *Service) getCommit(ctx context.Context, q querier, repoID, id int64) (*api.Commit, error) {
	c, err := scanCommit(q.QueryRowContext(ctx, selectCommit+` WHERE c.repo_id = ? AND c.id = ?`, repoID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NewNotFound("commit")
	}
	if err != nil {
		return nil, fmt.Errorf("read commit %d: %w", id, err)
	}
	return c, nil
}

// Get returns a commit.
func (s *Service) Get(ctx context.Context, acc *authz.Access, id int64) (*api.Commit, error) {
	return s.getCommit(ctx, s.db.Read(ctx), acc.RepoID, id)
}

// HistoryQuery is the query of List.
type HistoryQuery struct {
	Branch string // "" is the default branch
	Before *int64 // nil for none; 0 is a commit like the others
	Limit  int    // 0 is DefaultHistoryLimit
	Path   string // "" for no filter
}

// List returns a page of the history along the first parents from the head of
// the branch (03 §10). With Before the page begins with the first parent of
// that commit, which must lie in the chain.
func (s *Service) List(ctx context.Context, acc *authz.Access, q HistoryQuery) (*api.CommitsResponse, error) {
	limit := q.Limit
	if limit == 0 {
		limit = DefaultHistoryLimit
	}
	if limit < 0 || limit > MaxHistoryLimit {
		return nil, apierr.NewValidationFailed("limit", fmt.Sprintf("limit: от 1 до %d", MaxHistoryLimit))
	}
	branch := q.Branch
	if branch == "" {
		branch = acc.DefaultBranch
	}
	conn := s.db.Read(ctx)
	var head int64
	err := conn.QueryRowContext(ctx, `SELECT head_commit_id FROM branches WHERE repo_id = ? AND name_key = ? AND deleted_at IS NULL`,
		acc.RepoID, authz.Key(branch)).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NewNotFound("branch")
	}
	if err != nil {
		return nil, fmt.Errorf("read branch %q: %w", branch, err)
	}

	start := sql.NullInt64{Int64: head, Valid: true}
	if q.Before != nil {
		before := *q.Before
		var in int
		err := conn.QueryRowContext(ctx,
			`WITH RECURSIVE chain(id) AS (
			   SELECT ? UNION ALL
			   SELECT c.first_parent_id FROM commits c JOIN chain ON c.repo_id = ? AND c.id = chain.id
			    WHERE c.first_parent_id IS NOT NULL AND chain.id > ?)
			 SELECT 1 FROM chain WHERE id = ?`, head, acc.RepoID, before, before).Scan(&in)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apierr.NewValidationFailed("before", "коммит before не лежит в истории ветки")
		}
		if err != nil {
			return nil, fmt.Errorf("check before=%d: %w", before, err)
		}
		if err := conn.QueryRowContext(ctx, `SELECT first_parent_id FROM commits WHERE repo_id = ? AND id = ?`, acc.RepoID, before).Scan(&start); err != nil {
			return nil, fmt.Errorf("read the parent of commit %d: %w", before, err)
		}
	}
	resp := &api.CommitsResponse{Commits: api.List[api.Commit]{}}
	if !start.Valid {
		return resp, nil
	}

	query := `WITH RECURSIVE chain(id) AS (
	            SELECT ? UNION ALL
	            SELECT c.first_parent_id FROM commits c JOIN chain ON c.repo_id = ? AND c.id = chain.id WHERE c.first_parent_id IS NOT NULL)
	          ` + selectCommit + ` JOIN chain ON chain.id = c.id WHERE c.repo_id = ? ORDER BY c.id DESC LIMIT ?`
	args := []any{start.Int64, acc.RepoID, acc.RepoID, limit + 1}
	var extra func() []any
	var pc *pathChange
	if q.Path != "" {
		pc = &pathChange{}
		extra = pc.dest
		query = `WITH RECURSIVE chain(id) AS (
		           SELECT ? UNION ALL
		           SELECT c.first_parent_id FROM commits c JOIN chain ON c.repo_id = ? AND c.id = chain.id WHERE c.first_parent_id IS NOT NULL)
		         ` + commitCols + `, x.path, x.action, x.old_blob, x.new_blob, x.size, x.moved_from` + commitFrom + ` JOIN chain ON chain.id = c.id
		           JOIN commit_changes x ON x.repo_id = c.repo_id AND x.commit_id = c.id AND x.path_key = ?
		          WHERE c.repo_id = ? ORDER BY c.id DESC LIMIT ?`
		args = []any{start.Int64, acc.RepoID, authz.Key(q.Path), acc.RepoID, limit + 1}
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read the history: %w", err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	for rows.Next() {
		var c *api.Commit
		if extra != nil {
			if c, err = scanCommit(rows, extra()...); err == nil {
				c.PathChange = pc.change()
			}
		} else {
			c, err = scanCommit(rows)
		}
		if err != nil {
			return nil, fmt.Errorf("read the history: %w", err)
		}
		resp.Commits = append(resp.Commits, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the history: %w", err)
	}
	if len(resp.Commits) > limit {
		resp.Commits = resp.Commits[:limit]
		next := resp.Commits[limit-1].ID
		resp.NextBefore = &next
	}
	return resp, nil
}

// Changes returns a page of the changes of a commit, sorted by path key, and
// their number.
func (s *Service) Changes(ctx context.Context, acc *authz.Access, id int64, offset, limit int) (*api.ChangesResponse, error) {
	if limit == 0 {
		limit = DefaultChangesLimit
	}
	if limit < 0 || limit > MaxChangesLimit {
		return nil, apierr.NewValidationFailed("limit", fmt.Sprintf("limit: от 1 до %d", MaxChangesLimit))
	}
	if offset < 0 {
		return nil, apierr.NewValidationFailed("offset", "offset не может быть отрицательным")
	}
	if _, err := s.getCommit(ctx, s.db.Read(ctx), acc.RepoID, id); err != nil {
		return nil, err
	}
	resp := &api.ChangesResponse{Changes: api.List[api.Change]{}}
	if err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT COUNT(*) FROM commit_changes WHERE repo_id = ? AND commit_id = ?`, acc.RepoID, id).Scan(&resp.Total); err != nil {
		return nil, fmt.Errorf("count the changes of commit %d: %w", id, err)
	}
	rows, err := s.db.Read(ctx).QueryContext(ctx,
		changeSelect+` WHERE x.repo_id = ? AND x.commit_id = ? ORDER BY x.path_key LIMIT ? OFFSET ?`, acc.RepoID, id, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("read the changes of commit %d: %w", id, err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	for rows.Next() {
		var pc pathChange
		if err := rows.Scan(pc.dest()...); err != nil {
			return nil, fmt.Errorf("read the changes of commit %d: %w", id, err)
		}
		resp.Changes = append(resp.Changes, *pc.change())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the changes of commit %d: %w", id, err)
	}
	return resp, nil
}
