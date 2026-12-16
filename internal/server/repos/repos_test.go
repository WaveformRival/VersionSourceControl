package repos_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/auth"
	"avcs/internal/server/authz"
	"avcs/internal/server/db"
	"avcs/internal/server/repos"
	"avcs/internal/server/users"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

type fixture struct {
	db      *db.DB
	clk     *clock.Fake
	repos   *repos.Service
	authz   *authz.Service
	users   *users.Service
	objects string
	admin   *api.User
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clk := clock.NewFake(t0)
	dir := t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(dir, db.FileName), db.Options{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	objects := filepath.Join(dir, "objects")
	rs, err := repos.New(repos.Options{DB: d, Clock: clk, ObjectsDir: objects})
	require.NoError(t, err)
	t.Cleanup(rs.Wait)
	f := &fixture{db: d, clk: clk, repos: rs, authz: authz.New(d), users: users.New(d, clk, auth.NewHasher(2)), objects: objects}
	f.admin = f.addUser(t, "root", true)
	return f
}

func (f *fixture) addUser(t *testing.T, login string, admin bool) *api.User {
	t.Helper()
	u, err := f.users.Create(context.Background(), api.CreateUserRequest{
		Login: login, DisplayName: "User " + login, Password: "password-" + login, IsAdmin: admin,
	})
	require.NoError(t, err)
	return u
}

func (f *fixture) create(t *testing.T, name string) *api.Repo {
	t.Helper()
	r, err := f.repos.Create(context.Background(), f.admin.ID, api.CreateRepoRequest{Name: name})
	require.NoError(t, err)
	return r
}

func (f *fixture) access(t *testing.T, name string) *authz.Access {
	t.Helper()
	acc, err := f.authz.Require(context.Background(), authz.Subject{UserID: f.admin.ID, IsAdmin: true}, name, api.RoleAdmin)
	require.NoError(t, err)
	return acc
}

func (f *fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.Read(context.Background()).QueryRow(query, args...).Scan(&n))
	return n
}

// wantCode checks the code of err; use codeOf when the details are needed too.
func wantCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	_ = codeOf(t, err, code) // only the check matters here
}

func codeOf(t *testing.T, err error, code apierr.Code) *apierr.Error {
	t.Helper()
	e, ok := apierr.From(err)
	require.True(t, ok, "want an API error, got %v", err)
	require.Equal(t, code, e.Code, e.Error())
	return e
}

// S4: a new repository has the branch main at commit 0 with the empty tree,
// the default settings and the directory of its chunks.
func TestCreateRepository(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r, err := f.repos.Create(ctx, f.admin.ID, api.CreateRepoRequest{Name: "villa-sochi", Description: "Вилла"})
	require.NoError(t, err)

	require.Equal(t, "villa-sochi", r.Name)
	require.Equal(t, "Вилла", r.Description)
	require.Equal(t, "main", r.DefaultBranch)
	require.False(t, r.Archived)
	require.Equal(t, t0, r.CreatedAt)
	require.Equal(t, api.RoleAdmin, r.MyRole)
	require.Nil(t, r.Stats, "statistics only come with Get")
	require.Equal(t, repos.DefaultSettings(), r.Settings)
	require.True(t, r.Settings.EnforceReadonly)
	require.EqualValues(t, 51200, r.Settings.MaxFileSizeMB)
	require.Contains(t, r.Settings.LockablePatterns, "*.uasset")
	require.Contains(t, r.Settings.TextPatterns, "*.ini")

	// The branch and commit 0.
	var headID int64
	var protected int
	require.NoError(t, f.db.Read(ctx).QueryRow(
		`SELECT head_commit_id, protected FROM branches WHERE repo_id = ? AND name = 'main' AND deleted_at IS NULL`, r.ID).Scan(&headID, &protected))
	require.Zero(t, headID)
	require.Zero(t, protected)

	var (
		message, created string
		author, changes  int64
		parent, second   sql.NullInt64
		root             []byte
		workspace, reqID sql.NullString
	)
	require.NoError(t, f.db.Read(ctx).QueryRow(
		`SELECT message, author_id, change_count, first_parent_id, second_parent_id, root_tree, workspace_id, request_id, created_at
		   FROM commits WHERE repo_id = ? AND id = 0`, r.ID).
		Scan(&message, &author, &changes, &parent, &second, &root, &workspace, &reqID, &created))
	require.Equal(t, "Repository created", message)
	require.Equal(t, f.admin.ID, author)
	require.Zero(t, changes)
	require.False(t, parent.Valid || second.Valid || workspace.Valid || reqID.Valid)
	require.Equal(t, db.FormatTime(t0), created)

	// The root tree is the empty tree "[]", stored in zstd (02 §5.3).
	want := hash.Sum([]byte("[]"))
	require.Equal(t, want[:], root)
	var data []byte
	require.NoError(t, f.db.Read(ctx).QueryRow(`SELECT data FROM trees WHERE repo_id = ? AND hash = ?`, r.ID, root).Scan(&data))
	raw, err := compress.Decode(data, compress.CodeZstd, 2)
	require.NoError(t, err)
	require.Equal(t, "[]", string(raw))

	// The counter of commits starts at 1, so the first real commit is #1.
	var next int64
	require.NoError(t, f.db.Read(ctx).QueryRow(`SELECT next_commit_id FROM repos WHERE id = ?`, r.ID).Scan(&next))
	require.EqualValues(t, 1, next)

	// The directory of the chunks is objects/<uuid>.
	var repoUUID string
	require.NoError(t, f.db.Read(ctx).QueryRow(`SELECT uuid FROM repos WHERE id = ?`, r.ID).Scan(&repoUUID))
	st, err := os.Stat(filepath.Join(f.objects, repoUUID))
	require.NoError(t, err)
	require.True(t, st.IsDir())

	got, err := f.repos.Get(ctx, f.access(t, "villa-sochi"))
	require.NoError(t, err)
	require.EqualValues(t, 0, got.Stats.CommitCount, "commit 0 is not counted")
	require.EqualValues(t, 0, got.Stats.StorageBytes)
}

func TestCreateWithOptions(t *testing.T) {
	f := newFixture(t)
	custom := api.RepoSettings{LockablePatterns: []string{"*.psd"}, TextPatterns: []string{}, EnforceReadonly: false, MaxFileSizeMB: 100}
	r, err := f.repos.Create(context.Background(), f.admin.ID, api.CreateRepoRequest{Name: "r1", DefaultBranch: "trunk", Settings: &custom})
	require.NoError(t, err)
	require.Equal(t, "trunk", r.DefaultBranch)
	require.Equal(t, custom, r.Settings)
	require.Equal(t, 1, f.count(t, `SELECT COUNT(*) FROM branches WHERE repo_id = ? AND name = 'trunk' AND head_commit_id = 0`, r.ID))
}

func TestCreateValidation(t *testing.T) {
	f := newFixture(t)
	good := repos.DefaultSettings()
	tooMany := make([]string, 1001)
	for i := range tooMany {
		tooMany[i] = "*.x"
	}
	tests := []struct {
		name string
		req  api.CreateRepoRequest
		want string // the field of VALIDATION_FAILED
	}{
		{"empty name", api.CreateRepoRequest{}, "name"},
		{"upper case", api.CreateRepoRequest{Name: "Villa"}, "name"},
		{"leading dash", api.CreateRepoRequest{Name: "-villa"}, "name"},
		{"space", api.CreateRepoRequest{Name: "my villa"}, "name"},
		{"slash", api.CreateRepoRequest{Name: "a/b"}, "name"},
		{"cyrillic", api.CreateRepoRequest{Name: "вилла"}, "name"},
		{"65 characters", api.CreateRepoRequest{Name: strings.Repeat("a", 65)}, "name"},
		{"long description", api.CreateRepoRequest{Name: "ok", Description: strings.Repeat("я", 2001)}, "description"},
		{"bad branch", api.CreateRepoRequest{Name: "ok", DefaultBranch: "-x"}, "default_branch"},
		{"branch with slash", api.CreateRepoRequest{Name: "ok", DefaultBranch: "a/b"}, "default_branch"},
		{"zero size limit", api.CreateRepoRequest{Name: "ok", Settings: &api.RepoSettings{MaxFileSizeMB: 0}}, "settings.max_file_size_mb"},
		{"huge size limit", api.CreateRepoRequest{Name: "ok", Settings: &api.RepoSettings{MaxFileSizeMB: 1<<20 + 1}}, "settings.max_file_size_mb"},
		{"empty pattern", api.CreateRepoRequest{Name: "ok", Settings: &api.RepoSettings{LockablePatterns: []string{" "}, MaxFileSizeMB: 1}}, "settings.lockable_patterns"},
		{"newline in pattern", api.CreateRepoRequest{Name: "ok", Settings: &api.RepoSettings{TextPatterns: []string{"a\nb"}, MaxFileSizeMB: 1}}, "settings.text_patterns"},
		{"too many patterns", api.CreateRepoRequest{Name: "ok", Settings: &api.RepoSettings{LockablePatterns: tooMany, MaxFileSizeMB: good.MaxFileSizeMB}}, "settings.lockable_patterns"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.repos.Create(context.Background(), f.admin.ID, tc.req)
			e := codeOf(t, err, apierr.ValidationFailed)
			require.Equal(t, tc.want, e.Details["field"])
		})
	}
	require.Zero(t, f.count(t, `SELECT COUNT(*) FROM repos`), "nothing was created")
	entries, err := os.ReadDir(f.objects)
	require.True(t, err == nil && len(entries) == 0 || os.IsNotExist(err), "no directory was created")
}

func TestCreateDuplicateName(t *testing.T) {
	f := newFixture(t)
	f.create(t, "villa")
	_, err := f.repos.Create(context.Background(), f.admin.ID, api.CreateRepoRequest{Name: "villa"})
	e := codeOf(t, err, apierr.AlreadyExists)
	require.Equal(t, "repo", e.Details["kind"])

	require.Equal(t, 1, f.count(t, `SELECT COUNT(*) FROM repos`))
	entries, err := os.ReadDir(f.objects)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the directory of the refused repository is removed")
}

func TestListShowsOnlyMemberRepositories(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b, c := f.create(t, "alpha"), f.create(t, "beta"), f.create(t, "gamma")
	ivan, petr := f.addUser(t, "ivan", false), f.addUser(t, "petr", false)
	require.NoError(t, f.repos.SetMember(ctx, f.access(t, "alpha"), ivan.ID, api.RoleWriter))
	require.NoError(t, f.repos.SetMember(ctx, f.access(t, "gamma"), ivan.ID, api.RoleReader))
	_ = b

	list, err := f.repos.List(ctx, authz.Subject{UserID: ivan.ID})
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, a.ID, list[0].ID)
	require.Equal(t, api.RoleWriter, list[0].MyRole)
	require.Equal(t, c.ID, list[1].ID)
	require.Equal(t, api.RoleReader, list[1].MyRole)
	require.Equal(t, repos.DefaultSettings(), list[0].Settings)

	list, err = f.repos.List(ctx, authz.Subject{UserID: petr.ID})
	require.NoError(t, err)
	require.Empty(t, list)

	list, err = f.repos.List(ctx, authz.Subject{UserID: f.admin.ID, IsAdmin: true})
	require.NoError(t, err)
	require.Len(t, list, 3)
	for _, r := range list {
		require.Equal(t, api.RoleAdmin, r.MyRole)
	}
}

func TestUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, "villa")
	acc := f.access(t, "villa")

	desc := "Новое описание"
	custom := api.RepoSettings{LockablePatterns: []string{"*.psd"}, TextPatterns: []string{"*.ini"}, EnforceReadonly: false, MaxFileSizeMB: 5}
	r, err := f.repos.Update(ctx, acc, api.UpdateRepoRequest{Description: &desc, Settings: &custom})
	require.NoError(t, err)
	require.Equal(t, desc, r.Description)
	require.Equal(t, custom, r.Settings)
	require.Equal(t, "main", r.DefaultBranch, "absent fields stay")

	// An empty request changes nothing.
	r, err = f.repos.Update(ctx, acc, api.UpdateRepoRequest{})
	require.NoError(t, err)
	require.Equal(t, desc, r.Description)
	require.Equal(t, custom, r.Settings)

	bad := api.RepoSettings{MaxFileSizeMB: 0}
	_, err = f.repos.Update(ctx, acc, api.UpdateRepoRequest{Settings: &bad})
	wantCode(t, err, apierr.ValidationFailed)
	tooLong := strings.Repeat("x", 2001)
	_, err = f.repos.Update(ctx, acc, api.UpdateRepoRequest{Description: &tooLong})
	wantCode(t, err, apierr.ValidationFailed)
}

func TestUpdateDefaultBranch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.create(t, "villa")
	acc := f.access(t, "villa")

	missing := "release"
	_, err := f.repos.Update(ctx, acc, api.UpdateRepoRequest{DefaultBranch: &missing})
	e := codeOf(t, err, apierr.ValidationFailed)
	require.Equal(t, "default_branch", e.Details["field"])

	// A live branch, found without regard to the case, is taken in its own spelling.
	require.NoError(t, f.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO branches (repo_id, name, name_key, head_commit_id, created_by, created_at) VALUES (?, 'Release', 'release', 0, ?, ?)`,
			r.ID, f.admin.ID, db.FormatTime(t0))
		return err
	}))
	got, err := f.repos.Update(ctx, acc, api.UpdateRepoRequest{DefaultBranch: &missing})
	require.NoError(t, err)
	require.Equal(t, "Release", got.DefaultBranch)

	// A deleted branch does not count.
	require.NoError(t, f.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE branches SET deleted_at = ? WHERE repo_id = ? AND name_key = 'release'`, db.FormatTime(t0), r.ID)
		return err
	}))
	_, err = f.repos.Update(ctx, acc, api.UpdateRepoRequest{DefaultBranch: &missing})
	wantCode(t, err, apierr.ValidationFailed)
}

func TestArchive(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, "villa")
	acc := f.access(t, "villa")

	r, err := f.repos.SetArchived(ctx, acc, true)
	require.NoError(t, err)
	require.True(t, r.Archived)
	again, err := f.repos.SetArchived(ctx, acc, true)
	require.NoError(t, err, "archiving twice is fine")
	require.True(t, again.Archived)

	acc = f.access(t, "villa")
	require.True(t, acc.Archived)
	wantCode(t, acc.RequireWritable(), apierr.RepoArchived)

	r, err = f.repos.SetArchived(ctx, acc, false)
	require.NoError(t, err)
	require.False(t, r.Archived)
	require.NoError(t, f.access(t, "villa").RequireWritable())
}

// S24: deleting a repository removes its rows from every table and its
// directory; the name can be used again.
func TestDeleteRepository(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	keep, doomed := f.create(t, "keep"), f.create(t, "doomed")
	ivan := f.addUser(t, "ivan", false)
	acc := f.access(t, "doomed")
	require.NoError(t, f.repos.SetMember(ctx, acc, ivan.ID, api.RoleWriter))
	require.NoError(t, f.repos.SetMember(ctx, f.access(t, "keep"), ivan.ID, api.RoleWriter))

	// Fill the tables that the later tasks write, for both repositories.
	now := db.FormatTime(t0)
	h := bytes32(1)
	for _, id := range []int64{doomed.ID, keep.ID} {
		id := id
		require.NoError(t, f.db.WriteTx(ctx, func(tx *sql.Tx) error {
			for _, q := range []struct {
				sql  string
				args []any
			}{
				{`INSERT INTO commit_changes (repo_id, commit_id, path_key, path, action, new_blob, size) VALUES (?, 0, 'a', 'A', 'add', ?, 1)`, []any{id, h}},
				{`INSERT INTO chunks (repo_id, hash, raw_size, stored_size, compression, created_at) VALUES (?, ?, 10, 7, 0, ?)`, []any{id, h, now}},
				{`INSERT INTO blobs (repo_id, hash, size, chunk_count, committed, created_at) VALUES (?, ?, 10, 1, 1, ?)`, []any{id, h, now}},
				{`INSERT INTO blob_chunks (repo_id, blob_hash, idx, chunk_hash, raw_size) VALUES (?, ?, 0, ?, 10)`, []any{id, h, h}},
				{`INSERT INTO workspaces (id, repo_id, user_id, name, host_name, root_path, branch, created_at, last_seen_at) VALUES (?, ?, ?, 'W', 'PC', 'D:\W', 'main', ?, ?)`,
					[]any{"ws-" + string(rune('0'+id)), id, ivan.ID, now, now}},
				{`INSERT INTO locks (repo_id, path_key, path, user_id, workspace_id, branch, created_at) VALUES (?, 'a', 'A', ?, 'ws', 'main', ?)`, []any{id, ivan.ID, now}},
				{`INSERT INTO events (repo_id, type, data, created_at) VALUES (?, 'commit.created', '{}', ?)`, []any{id, now}},
			} {
				if _, err := tx.Exec(q.sql, q.args...); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	var doomedUUID string
	require.NoError(t, f.db.Read(ctx).QueryRow(`SELECT uuid FROM repos WHERE id = ?`, doomed.ID).Scan(&doomedUUID))
	var keepUUID string
	require.NoError(t, f.db.Read(ctx).QueryRow(`SELECT uuid FROM repos WHERE id = ?`, keep.ID).Scan(&keepUUID))
	require.NoError(t, os.WriteFile(filepath.Join(f.objects, doomedUUID, "chunk"), []byte("x"), 0o600))

	// A wrong confirmation deletes nothing.
	for _, confirm := range []string{"", "keep", "DOOMED"} {
		e := codeOf(t, f.repos.Delete(ctx, acc, confirm), apierr.ValidationFailed)
		require.Equal(t, "confirm", e.Details["field"])
	}
	require.Equal(t, 1, f.count(t, `SELECT COUNT(*) FROM repos WHERE id = ?`, doomed.ID))

	require.NoError(t, f.repos.Delete(ctx, acc, "doomed"))
	f.repos.Wait()

	for _, table := range []string{"commit_changes", "commits", "trees", "blob_chunks", "blobs", "chunks", "locks", "workspaces", "events", "repo_members", "branches"} {
		require.Zero(t, f.count(t, `SELECT COUNT(*) FROM `+table+` WHERE repo_id = ?`, doomed.ID), table)
		require.NotZero(t, f.count(t, `SELECT COUNT(*) FROM `+table+` WHERE repo_id = ?`, keep.ID), table+" of the other repository stays")
	}
	require.Zero(t, f.count(t, `SELECT COUNT(*) FROM repos WHERE id = ?`, doomed.ID))
	_, err := os.Stat(filepath.Join(f.objects, doomedUUID))
	require.ErrorIs(t, err, os.ErrNotExist, "the directory of the deleted repository is gone")
	_, err = os.Stat(filepath.Join(f.objects, keepUUID))
	require.NoError(t, err, "the other directory stays")

	// The name is free again.
	// SQLite may give the new repository the id of the deleted one: nothing of the old one is left to mix in.
	again := f.create(t, "doomed")
	require.Zero(t, f.count(t, `SELECT COUNT(*) FROM blobs WHERE repo_id = ?`, again.ID))
	_, err = f.authz.Require(ctx, authz.Subject{UserID: ivan.ID}, "doomed", api.RoleReader)
	wantCode(t, err, apierr.NotFound)
}

func bytes32(b byte) []byte {
	h := make([]byte, 32)
	h[0] = b
	return h
}

func TestMembers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, "villa")
	acc := f.access(t, "villa")
	ivan, petr := f.addUser(t, "ivan", false), f.addUser(t, "petr", false)

	members, err := f.repos.Members(ctx, acc)
	require.NoError(t, err)
	require.Empty(t, members)

	require.NoError(t, f.repos.SetMember(ctx, acc, petr.ID, api.RoleMaintainer))
	require.NoError(t, f.repos.SetMember(ctx, acc, ivan.ID, api.RoleReader))
	require.NoError(t, f.repos.SetMember(ctx, acc, ivan.ID, api.RoleWriter), "the role is replaced")

	members, err = f.repos.Members(ctx, acc)
	require.NoError(t, err)
	require.Equal(t, []api.Member{
		{User: ivan.Short(), Role: api.RoleWriter},
		{User: petr.Short(), Role: api.RoleMaintainer},
	}, members, "ordered by user id")

	for _, role := range []api.Role{api.RoleAdmin, "owner", ""} {
		e := codeOf(t, f.repos.SetMember(ctx, acc, ivan.ID, role), apierr.ValidationFailed)
		require.Equal(t, "role", e.Details["field"])
	}
	e := codeOf(t, f.repos.SetMember(ctx, acc, 9999, api.RoleReader), apierr.NotFound)
	require.Equal(t, "user", e.Details["kind"])

	require.NoError(t, f.repos.RemoveMember(ctx, acc, ivan.ID))
	e = codeOf(t, f.repos.RemoveMember(ctx, acc, ivan.ID), apierr.NotFound)
	require.Equal(t, "member", e.Details["kind"])
	members, err = f.repos.Members(ctx, acc)
	require.NoError(t, err)
	require.Len(t, members, 1)
}

func TestNewRequiresDependencies(t *testing.T) {
	_, err := repos.New(repos.Options{})
	require.Error(t, err)
}
