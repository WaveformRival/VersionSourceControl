package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/audit"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

func (e *authEnv) branchList(t *testing.T, token string) []api.Branch {
	t.Helper()
	r := e.call(t, "GET", repoBase+"/branches", token, nil)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var resp api.BranchesResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	return resp.Branches
}

func (e *authEnv) historyIDs(t *testing.T, token, branch string) []int64 {
	t.Helper()
	r := e.call(t, "GET", repoBase+"/commits?branch="+url.QueryEscape(branch), token, nil)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var resp api.CommitsResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	ids := []int64{}
	for _, c := range resp.Commits {
		ids = append(ids, c.ID)
	}
	return ids
}

// S17: a branch from commit 1 keeps its own history.
func TestBranchesS17(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	a, b, c := e.file(t, w, "a"), e.file(t, w, "b"), e.file(t, w, "c")
	e.commit(t, w, addC("a.txt", a)) // 1
	e.commit(t, w, addC("b.txt", b)) // 2

	r := e.call(t, "POST", repoBase+"/branches", w, api.CreateBranchRequest{Name: "feature", FromCommitID: 1})
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	var created api.Branch
	require.NoError(t, json.Unmarshal(r.body, &created))
	require.Equal(t, "feature", created.Name)
	require.Equal(t, int64(1), created.HeadCommitID)
	require.False(t, created.Protected)
	require.False(t, created.IsDefault)
	require.Equal(t, "writer", created.CreatedBy.Login)
	require.Equal(t, e.clk.Now().UTC(), created.CreatedAt.UTC())

	req := commitReq(addC("c.txt", c))
	req.Branch = "feature"
	r = e.call(t, "POST", repoBase+"/commits", w, req)
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	var resp api.CreateCommitResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	require.Equal(t, int64(3), resp.Commit.ID)
	require.Equal(t, []int64{1}, []int64(resp.Commit.Parents))

	require.Equal(t, []int64{2, 1, 0}, e.historyIDs(t, w, "main"))
	require.Equal(t, []int64{3, 1, 0}, e.historyIDs(t, w, "feature"))
	require.Equal(t, []int64{3, 1, 0}, e.historyIDs(t, w, "FEATURE"), "names are not case sensitive")

	_, files := e.snapshot(t, w, "?commit=3")
	require.Len(t, files, 2, "the branch has a.txt and c.txt but not b.txt")

	list := e.branchList(t, e.tokens["reader"])
	require.Len(t, list, 2)
	require.Equal(t, "main", list[0].Name, "the default branch is first")
	require.True(t, list[0].IsDefault)
	require.Equal(t, int64(2), list[0].HeadCommitID)
	require.Equal(t, "feature", list[1].Name)
	require.Equal(t, int64(3), list[1].HeadCommitID)
}

func TestBranchRules(t *testing.T) {
	e := newRepoEnv(t)
	w, m := e.tokens["writer"], e.tokens["maint"]
	create := func(token, name string, from int64) reply {
		return e.call(t, "POST", repoBase+"/branches", token, api.CreateBranchRequest{Name: name, FromCommitID: from})
	}

	t.Run("names", func(t *testing.T) {
		for _, bad := range []string{"", "-x", ".x", "a b", "a/b", "ы\u0000", string(make([]byte, 65))} {
			wantError(t, create(w, bad, 0), apierr.ValidationFailed)
		}
		for _, good := range []string{"Релиз-1", "v1.2_3", "0"} {
			require.Equal(t, 201, create(w, good, 0).StatusCode, good)
		}
	})
	t.Run("duplicates ignore the case", func(t *testing.T) {
		require.Equal(t, 201, create(w, "Alpha", 0).StatusCode)
		err := errorOf(t, create(w, "alpha", 0), apierr.AlreadyExists)
		require.Equal(t, "branch", err.Details["kind"])
		wantError(t, create(w, "MAIN", 0), apierr.AlreadyExists)
	})
	t.Run("the commit must exist", func(t *testing.T) {
		wantError(t, create(w, "ghost", 99), apierr.ValidationFailed)
		wantError(t, create(w, "ghost", -1), apierr.ValidationFailed)
	})
	t.Run("rights", func(t *testing.T) {
		wantError(t, create(e.tokens["reader"], "r1", 0), apierr.Forbidden)
		wantError(t, create(e.tokens["stranger"], "r1", 0), apierr.NotFound)
		wantError(t, create("", "r1", 0), apierr.Unauthenticated)
		wantError(t, e.call(t, "GET", repoBase+"/branches", e.tokens["stranger"], nil), apierr.NotFound)
		wantError(t, e.call(t, "PATCH", repoBase+"/branches/Alpha", w, api.UpdateBranchRequest{Protected: true}), apierr.Forbidden)
		wantError(t, e.call(t, "DELETE", repoBase+"/branches/Alpha", w, nil), apierr.Forbidden)
	})
	t.Run("protection", func(t *testing.T) {
		before := e.auditCount(t)
		r := e.call(t, "PATCH", repoBase+"/branches/alpha", m, api.UpdateBranchRequest{Protected: true})
		require.Equal(t, 200, r.StatusCode, string(r.body))
		var b api.Branch
		require.NoError(t, json.Unmarshal(r.body, &b))
		require.Equal(t, "Alpha", b.Name)
		require.True(t, b.Protected)

		last, n := e.latest(t, e.tokens["root"])
		require.Equal(t, before+1, n)
		require.Equal(t, audit.BranchProtect, last.Action)
		require.Equal(t, "branch:villa/Alpha", last.Target)

		// the same value again is not a change: no new record
		require.Equal(t, 200, e.call(t, "PATCH", repoBase+"/branches/alpha", m, api.UpdateBranchRequest{Protected: true}).StatusCode)
		require.Equal(t, before+1, e.auditCount(t))

		req := commitReq(addC("p.txt", e.file(t, w, "p")))
		req.Branch = "Alpha"
		wantError(t, e.call(t, "POST", repoBase+"/commits", w, req), apierr.BranchProtected)

		require.Equal(t, 200, e.call(t, "PATCH", repoBase+"/branches/alpha", m, api.UpdateBranchRequest{Protected: false}).StatusCode)
		req.RequestID = commitReq().RequestID
		require.Equal(t, 201, e.call(t, "POST", repoBase+"/commits", w, req).StatusCode)

		wantError(t, e.call(t, "PATCH", repoBase+"/branches/nope", m, api.UpdateBranchRequest{Protected: true}), apierr.NotFound)
	})
	t.Run("delete is soft and frees the name", func(t *testing.T) {
		wantError(t, e.call(t, "DELETE", repoBase+"/branches/main", m, nil), apierr.ValidationFailed)
		wantError(t, e.call(t, "DELETE", repoBase+"/branches/MAIN", m, nil), apierr.ValidationFailed)

		before := e.auditCount(t)
		require.Equal(t, 204, e.call(t, "DELETE", repoBase+"/branches/alpha", m, nil).StatusCode)
		last, n := e.latest(t, e.tokens["root"])
		require.Equal(t, before+1, n)
		require.Equal(t, audit.BranchDelete, last.Action)
		require.Equal(t, "branch:villa/Alpha", last.Target)

		wantError(t, e.call(t, "DELETE", repoBase+"/branches/alpha", m, nil), apierr.NotFound)
		for _, b := range e.branchList(t, w) {
			require.NotEqual(t, "Alpha", b.Name)
		}
		// the commit made on it stays in the repository
		var count int
		require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM commits c JOIN branches b ON b.id = c.branch_id WHERE b.name = 'Alpha' AND b.deleted_at IS NOT NULL`).Scan(&count))
		require.Equal(t, 1, count)
		// the name can be taken again, now from commit 1
		require.Equal(t, 201, create(w, "alpha", 1).StatusCode)
		require.Equal(t, []int64{1, 0}, e.historyIDs(t, w, "alpha"))
	})
	t.Run("archived repository", func(t *testing.T) {
		require.Equal(t, 200, e.call(t, "POST", repoBase+"/archive", e.tokens["root"], api.ArchiveRequest{Archived: true}).StatusCode)
		wantError(t, create(w, "late", 0), apierr.RepoArchived)
		wantError(t, e.call(t, "PATCH", repoBase+"/branches/alpha", m, api.UpdateBranchRequest{Protected: true}), apierr.RepoArchived)
		wantError(t, e.call(t, "DELETE", repoBase+"/branches/alpha", m, nil), apierr.RepoArchived)
		require.Equal(t, 200, e.call(t, "GET", repoBase+"/branches", w, nil).StatusCode)
	})
}

func (e *repoEnv) auditCount(t *testing.T) int {
	t.Helper()
	return len(e.auditPage(t, e.tokens["root"], "?limit=500").Entries)
}
