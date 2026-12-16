// Package repos manages the repositories of the server and their members
// (docs/plan/03-server-api.md §6): create, read, change, archive, delete.
// The rights are checked by package authz before the methods are called.
package repos

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"

	"avcs/internal/clock"
	"avcs/internal/server/audit"
	"avcs/internal/server/authz"
	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/lockpolicy"
)

const (
	// FirstCommitMessage is the message of commit 0 (02 §5.4).
	FirstCommitMessage = "Repository created"
	// DefaultBranchName is the default branch when the request names none.
	DefaultBranchName = "main"

	maxDescriptionRunes = 2000
	maxPatterns         = 1000
	maxPatternLen       = 256
	// maxFileSizeMB is the largest allowed max_file_size_mb (1 TiB).
	maxFileSizeMB = 1 << 20

	// emptyTree is the canonical encoding of the empty tree (02 §5.3).
	emptyTree = "[]"
)

var (
	repoNamePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	branchNamePattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,63}$`)
)

// Options are the dependencies of New.
type Options struct {
	DB    *db.DB
	Clock clock.Clock
	// ObjectsDir is <data_dir>/objects: the directory of the chunks, with a
	// subdirectory per repository.
	ObjectsDir string
	Logger     *slog.Logger
}

// Service works with the repositories.
type Service struct {
	db         *db.DB
	clk        clock.Clock
	objectsDir string
	log        *slog.Logger
	removals   sync.WaitGroup
}

// New creates the Service.
func New(o Options) (*Service, error) {
	switch {
	case o.DB == nil:
		return nil, errors.New("repos: Options.DB is required")
	case o.Clock == nil:
		return nil, errors.New("repos: Options.Clock is required")
	case o.ObjectsDir == "":
		return nil, errors.New("repos: Options.ObjectsDir is required")
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: o.DB, clk: o.Clock, objectsDir: o.ObjectsDir, log: log.With("component", "repos")}, nil
}

// Wait blocks until the removal of the directories of the deleted repositories
// (they run in the background) has finished. The server calls it on shutdown.
func (s *Service) Wait() { s.removals.Wait() }

// DefaultSettings returns the settings of a new repository (02 §8.1).
func DefaultSettings() api.RepoSettings {
	return api.RepoSettings{
		LockablePatterns: lockpolicy.DefaultLockablePatterns(),
		TextPatterns:     lockpolicy.DefaultTextPatterns(),
		EnforceReadonly:  true,
		MaxFileSizeMB:    51200,
	}
}

// ValidateRepoName checks the name of a repository: [a-z0-9][a-z0-9._-]{0,63}.
func ValidateRepoName(name string) error {
	if !repoNamePattern.MatchString(name) {
		return apierr.NewValidationFailed("name",
			"имя репозитория: от 1 до 64 символов, строчные латинские буквы, цифры, «.», «_» и «-», первый символ — буква или цифра")
	}
	return nil
}

// ValidateBranchName checks the name of a branch (02 §5.5): 1–64 characters,
// Unicode letters and digits and ". _ -", the first one a letter or a digit.
func ValidateBranchName(field, name string) error {
	if !branchNamePattern.MatchString(name) {
		return apierr.NewValidationFailed(field,
			"имя ветки: от 1 до 64 символов, буквы, цифры, «.», «_» и «-», первый символ — буква или цифра")
	}
	return nil
}

func validateDescription(d string) error {
	if utf8.RuneCountInString(d) > maxDescriptionRunes {
		return apierr.NewValidationFailed("description", fmt.Sprintf("описание длиннее %d символов", maxDescriptionRunes))
	}
	return nil
}

// ValidateSettings checks the settings of a repository.
func ValidateSettings(st api.RepoSettings) error {
	for _, l := range []struct {
		field    string
		patterns []string
	}{{"settings.lockable_patterns", st.LockablePatterns}, {"settings.text_patterns", st.TextPatterns}} {
		if len(l.patterns) > maxPatterns {
			return apierr.NewValidationFailed(l.field, fmt.Sprintf("не больше %d шаблонов", maxPatterns))
		}
		for _, p := range l.patterns {
			if strings.TrimSpace(p) == "" || len(p) > maxPatternLen || strings.ContainsAny(p, "\r\n\x00") {
				return apierr.NewValidationFailed(l.field,
					fmt.Sprintf("шаблон не должен быть пустым, длиннее %d байт или содержать перевод строки", maxPatternLen))
			}
		}
	}
	if st.MaxFileSizeMB < 1 || st.MaxFileSizeMB > maxFileSizeMB {
		return apierr.NewValidationFailed("settings.max_file_size_mb",
			fmt.Sprintf("предельный размер файла: от 1 до %d МБ", maxFileSizeMB))
	}
	return nil
}

// objectsPath returns the directory of the chunks of a repository.
func (s *Service) objectsPath(repoUUID string) string {
	return filepath.Join(s.objectsDir, repoUUID)
}

const selectRepo = `SELECT id, name, description, default_branch, archived, created_at, settings_json FROM repos`

type scanner interface{ Scan(dest ...any) error }

func scanRepo(row scanner) (api.Repo, error) {
	var (
		r        api.Repo
		archived int
		created  string
		settings string
	)
	if err := row.Scan(&r.ID, &r.Name, &r.Description, &r.DefaultBranch, &archived, &created, &settings); err != nil {
		return api.Repo{}, err
	}
	r.Archived = archived == 1
	var err error
	if r.CreatedAt, err = db.ParseTime(created); err != nil {
		return api.Repo{}, err
	}
	if err := json.Unmarshal([]byte(settings), &r.Settings); err != nil {
		return api.Repo{}, fmt.Errorf("decode the settings of repository %d: %w", r.ID, err)
	}
	return r, nil
}

// Create makes a repository, its branch with commit 0 and the directory of its
// chunks (03 §6). The caller must be an administrator.
func (s *Service) Create(ctx context.Context, actorID int64, req api.CreateRepoRequest) (*api.Repo, error) {
	if err := ValidateRepoName(req.Name); err != nil {
		return nil, err
	}
	if err := validateDescription(req.Description); err != nil {
		return nil, err
	}
	branch := req.DefaultBranch
	if branch == "" {
		branch = DefaultBranchName
	}
	if err := ValidateBranchName("default_branch", branch); err != nil {
		return nil, err
	}
	settings := DefaultSettings()
	if req.Settings != nil {
		if err := ValidateSettings(*req.Settings); err != nil {
			return nil, err
		}
		settings = *req.Settings
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("encode the settings: %w", err)
	}
	emptyHash := hash.Sum([]byte(emptyTree))
	emptyData, err := compress.EncodeZstd([]byte(emptyTree))
	if err != nil {
		return nil, fmt.Errorf("compress the empty tree: %w", err)
	}

	repoUUID := uuid.NewString()
	dir := s.objectsPath(repoUUID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create the directory of repository %q: %w", req.Name, err)
	}

	now := db.FormatTime(s.clk.Now())
	var id int64
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO repos (uuid, name, name_key, description, default_branch, settings_json, next_commit_id, archived, created_by, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, 1, 0, ?, ?)
			 ON CONFLICT (name_key) DO NOTHING`,
			repoUUID, req.Name, authz.Key(req.Name), req.Description, branch, string(settingsJSON), actorID, now)
		if err != nil {
			return fmt.Errorf("insert the repository: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("insert the repository: %w", err)
		} else if n == 0 {
			return apierr.NewAlreadyExists("repo")
		}
		if id, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("read the id of the new repository: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO trees (repo_id, hash, data) VALUES (?, ?, ?)`, id, emptyHash[:], emptyData); err != nil {
			return fmt.Errorf("store the empty tree: %w", err)
		}
		res, err = tx.ExecContext(ctx,
			`INSERT INTO branches (repo_id, name, name_key, head_commit_id, protected, created_by, created_at) VALUES (?, ?, ?, 0, 0, ?, ?)`,
			id, branch, authz.Key(branch), actorID, now)
		if err != nil {
			return fmt.Errorf("insert the default branch: %w", err)
		}
		branchID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("read the id of the default branch: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO commits (repo_id, id, branch_id, first_parent_id, second_parent_id, root_tree, author_id, message, workspace_id, request_id, change_count, created_at)
			 VALUES (?, 0, ?, NULL, NULL, ?, ?, ?, NULL, NULL, 0, ?)`,
			id, branchID, emptyHash[:], actorID, FirstCommitMessage, now); err != nil {
			return fmt.Errorf("insert commit 0: %w", err)
		}
		return audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			UserID: actorID, Action: audit.RepoCreate, Target: audit.RepoTarget(req.Name),
			Details: api.Object{"repo_id": id, "default_branch": branch},
		})
	})
	if err != nil {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			s.log.Warn("remove the directory of a repository that was not created", "dir", dir, "error", rmErr)
		}
		return nil, err
	}
	s.log.Info("repository created", "repo", req.Name, "repo_id", id)
	r, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	r.MyRole = api.RoleAdmin
	return r, nil
}

func (s *Service) read(ctx context.Context, id int64) (*api.Repo, error) {
	r, err := scanRepo(s.db.Read(ctx).QueryRowContext(ctx, selectRepo+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NewNotFound("repo")
	}
	if err != nil {
		return nil, fmt.Errorf("read repository %d: %w", id, err)
	}
	return &r, nil
}

// List returns the repositories that the user is a member of; an
// administrator gets all of them.
func (s *Service) List(ctx context.Context, who authz.Subject) ([]api.Repo, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if who.IsAdmin {
		rows, err = s.db.Read(ctx).QueryContext(ctx, selectRepo+` ORDER BY name_key`)
	} else {
		rows, err = s.db.Read(ctx).QueryContext(ctx,
			`SELECT r.id, r.name, r.description, r.default_branch, r.archived, r.created_at, r.settings_json, m.role
			   FROM repos r JOIN repo_members m ON m.repo_id = r.id AND m.user_id = ?
			  ORDER BY r.name_key`, who.UserID)
	}
	if err != nil {
		return nil, fmt.Errorf("list the repositories: %w", err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	var out []api.Repo
	for rows.Next() {
		var r api.Repo
		if who.IsAdmin {
			if r, err = scanRepo(rows); err != nil {
				return nil, fmt.Errorf("list the repositories: %w", err)
			}
			r.MyRole = api.RoleAdmin
		} else {
			var role string
			if r, err = scanRepo(roleScanner{rows, &role}); err != nil {
				return nil, fmt.Errorf("list the repositories: %w", err)
			}
			r.MyRole = api.Role(role)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the repositories: %w", err)
	}
	return out, nil
}

// roleScanner reads the columns of scanRepo and one more, the role.
type roleScanner struct {
	row  scanner
	role *string
}

func (r roleScanner) Scan(dest ...any) error { return r.row.Scan(append(dest, r.role)...) }

// Get returns the repository with its statistics.
func (s *Service) Get(ctx context.Context, acc *authz.Access) (*api.Repo, error) {
	r, err := s.read(ctx, acc.RepoID)
	if err != nil {
		return nil, err
	}
	r.MyRole = acc.Role
	var st api.RepoStats
	if err := s.db.Read(ctx).QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM commits WHERE repo_id = ? AND id > 0),
		        (SELECT COALESCE(SUM(stored_size), 0) FROM chunks WHERE repo_id = ?)`, acc.RepoID, acc.RepoID).
		Scan(&st.CommitCount, &st.StorageBytes); err != nil {
		return nil, fmt.Errorf("read the statistics of repository %d: %w", acc.RepoID, err)
	}
	r.Stats = &st
	return r, nil
}

// Update changes the fields that the request carries. The caller has checked
// that the user is a maintainer and, for default_branch, an administrator.
func (s *Service) Update(ctx context.Context, acc *authz.Access, req api.UpdateRepoRequest) (*api.Repo, error) {
	if req.Description != nil {
		if err := validateDescription(*req.Description); err != nil {
			return nil, err
		}
	}
	if req.Settings != nil {
		if err := ValidateSettings(*req.Settings); err != nil {
			return nil, err
		}
	}
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanRepo(tx.QueryRowContext(ctx, selectRepo+` WHERE id = ?`, acc.RepoID))
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.NewNotFound("repo")
		}
		if err != nil {
			return fmt.Errorf("read repository %d: %w", acc.RepoID, err)
		}
		if req.Description != nil {
			cur.Description = *req.Description
		}
		if req.Settings != nil {
			cur.Settings = *req.Settings
		}
		if req.DefaultBranch != nil {
			// The name goes in the spelling of the branch itself.
			err := tx.QueryRowContext(ctx,
				`SELECT name FROM branches WHERE repo_id = ? AND name_key = ? AND deleted_at IS NULL`,
				acc.RepoID, authz.Key(*req.DefaultBranch)).Scan(&cur.DefaultBranch)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.NewValidationFailed("default_branch", "такой ветки в репозитории нет")
			}
			if err != nil {
				return fmt.Errorf("find the branch %q: %w", *req.DefaultBranch, err)
			}
		}
		settingsJSON, err := json.Marshal(cur.Settings)
		if err != nil {
			return fmt.Errorf("encode the settings: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE repos SET description = ?, default_branch = ?, settings_json = ? WHERE id = ?`,
			cur.Description, cur.DefaultBranch, string(settingsJSON), acc.RepoID); err != nil {
			return fmt.Errorf("update repository %d: %w", acc.RepoID, err)
		}
		changed := []string{}
		if req.Description != nil {
			changed = append(changed, "description")
		}
		if req.Settings != nil {
			changed = append(changed, "settings")
		}
		if req.DefaultBranch != nil {
			changed = append(changed, "default_branch")
		}
		if err := audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			Action: audit.RepoUpdate, Target: audit.RepoTarget(acc.Name), Details: api.Object{"fields": changed},
		}); err != nil {
			return err
		}
		return events.Insert(ctx, tx, s.clk.Now(), acc.RepoID, api.EventRepoUpdated, api.RepoUpdatedData{})
	})
	if err != nil {
		return nil, err
	}
	r, err := s.read(ctx, acc.RepoID)
	if err != nil {
		return nil, err
	}
	r.MyRole = acc.Role
	return r, nil
}

// SetArchived archives or restores the repository. It is idempotent.
func (s *Service) SetArchived(ctx context.Context, acc *authz.Access, archived bool) (*api.Repo, error) {
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE repos SET archived = ? WHERE id = ?`, b2i(archived), acc.RepoID); err != nil {
			return fmt.Errorf("archive repository %d: %w", acc.RepoID, err)
		}
		if err := audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			Action: audit.RepoArchive, Target: audit.RepoTarget(acc.Name), Details: api.Object{"archived": archived},
		}); err != nil {
			return err
		}
		return events.Insert(ctx, tx, s.clk.Now(), acc.RepoID, api.EventRepoUpdated, api.RepoUpdatedData{})
	})
	if err != nil {
		return nil, err
	}
	r, err := s.read(ctx, acc.RepoID)
	if err != nil {
		return nil, err
	}
	r.MyRole = acc.Role
	return r, nil
}

// deleteStatements remove the rows of a repository, in this order: commits go
// before branches, which they refer to.
var deleteStatements = []string{
	`DELETE FROM commit_changes WHERE repo_id = ?`,
	`DELETE FROM commits WHERE repo_id = ?`,
	`DELETE FROM trees WHERE repo_id = ?`,
	`DELETE FROM blob_chunks WHERE repo_id = ?`,
	`DELETE FROM blobs WHERE repo_id = ?`,
	`DELETE FROM chunks WHERE repo_id = ?`,
	`DELETE FROM locks WHERE repo_id = ?`,
	`DELETE FROM workspaces WHERE repo_id = ?`,
	`DELETE FROM events WHERE repo_id = ?`,
	`DELETE FROM repo_members WHERE repo_id = ?`,
	`DELETE FROM branches WHERE repo_id = ?`,
}

// Delete removes the repository. confirm must be its name. The rows go in one
// transaction; the directory of its chunks is removed in the background (Wait
// waits for it), so a failure of the removal only leaves garbage on the disk.
func (s *Service) Delete(ctx context.Context, acc *authz.Access, confirm string) error {
	if confirm != acc.Name {
		return apierr.NewValidationFailed("confirm", "для удаления укажите имя репозитория в параметре confirm")
	}
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		for _, stmt := range deleteStatements {
			if _, err := tx.ExecContext(ctx, stmt, acc.RepoID); err != nil {
				return fmt.Errorf("delete the rows of repository %d (%s): %w", acc.RepoID, stmt, err)
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM repos WHERE id = ?`, acc.RepoID)
		if err != nil {
			return fmt.Errorf("delete repository %d: %w", acc.RepoID, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("delete repository %d: %w", acc.RepoID, err)
		} else if n == 0 {
			return apierr.NewNotFound("repo")
		}
		return audit.Record(ctx, tx, s.clk.Now(), audit.Entry{
			Action: audit.RepoDelete, Target: audit.RepoTarget(acc.Name), Details: api.Object{"repo_id": acc.RepoID},
		})
	})
	if err != nil {
		return err
	}
	s.log.Info("repository deleted", "repo", acc.Name, "repo_id", acc.RepoID)
	dir := s.objectsPath(acc.UUID)
	s.removals.Add(1)
	go func() {
		defer s.removals.Done()
		if err := os.RemoveAll(dir); err != nil {
			s.log.Warn("remove the directory of a deleted repository", "dir", dir, "error", err)
		}
	}()
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
