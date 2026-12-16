package httpapi_test

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
)

const repoBase = "/api/v1/repos/villa"

// file uploads the content as a blob and returns it.
func (e *authEnv) file(t *testing.T, token, content string) api.Blob {
	t.Helper()
	b := e.uploadParts(t, token, []byte(content))
	r := e.call(t, "POST", blobBase, token, api.RegisterBlobsRequest{Blobs: []api.Blob{b}})
	require.Equal(t, 200, r.StatusCode, string(r.body))
	return b
}

func addC(path string, b api.Blob) api.CommitChange {
	return api.CommitChange{Path: path, Action: api.ActionAdd, NewBlob: &b.Hash, Size: b.Size}
}
func modC(path string, base, b api.Blob) api.CommitChange {
	return api.CommitChange{Path: path, Action: api.ActionModify, BaseBlob: &base.Hash, NewBlob: &b.Hash, Size: b.Size}
}
func delC(path string, base api.Blob) api.CommitChange {
	return api.CommitChange{Path: path, Action: api.ActionDelete, BaseBlob: &base.Hash}
}

func commitReq(changes ...api.CommitChange) api.CreateCommitRequest {
	return api.CreateCommitRequest{RequestID: uuid.NewString(), Branch: "main", Message: "тест", Changes: changes}
}

func (e *authEnv) commit(t *testing.T, token string, changes ...api.CommitChange) api.CreateCommitResponse {
	t.Helper()
	r := e.call(t, "POST", repoBase+"/commits", token, commitReq(changes...))
	require.Equal(t, http.StatusCreated, r.StatusCode, string(r.body))
	var resp api.CreateCommitResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	return resp
}

// ndjson reads the lines of a streamed answer.
func ndjsonLines(t *testing.T, r reply) [][]byte {
	t.Helper()
	require.Equal(t, 200, r.StatusCode, string(r.body))
	require.Equal(t, "application/x-ndjson", r.Header.Get("Content-Type"))
	var out [][]byte
	sc := bufio.NewScanner(bytes.NewReader(r.body))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		out = append(out, append([]byte(nil), sc.Bytes()...))
	}
	require.NoError(t, sc.Err())
	return out
}

func (e *authEnv) snapshot(t *testing.T, token, query string) (api.SnapshotHeader, []api.SnapshotEntry) {
	t.Helper()
	lines := ndjsonLines(t, e.call(t, "GET", repoBase+"/snapshot"+query, token, nil))
	require.NotEmpty(t, lines)
	var hdr api.SnapshotHeader
	require.NoError(t, json.Unmarshal(lines[0], &hdr))
	var out []api.SnapshotEntry
	for _, l := range lines[1:] {
		var en api.SnapshotEntry
		require.NoError(t, json.Unmarshal(l, &en))
		out = append(out, en)
	}
	return hdr, out
}

func (e *authEnv) diffLines(t *testing.T, token, query string) (api.DiffHeader, []api.DiffEntry) {
	t.Helper()
	lines := ndjsonLines(t, e.call(t, "GET", repoBase+"/diff"+query, token, nil))
	var hdr api.DiffHeader
	require.NoError(t, json.Unmarshal(lines[0], &hdr))
	var out []api.DiffEntry
	for _, l := range lines[1:] {
		var en api.DiffEntry
		require.NoError(t, json.Unmarshal(l, &en))
		out = append(out, en)
	}
	return hdr, out
}

func (e *authEnv) nextCommitID(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT next_commit_id FROM repos WHERE name = 'villa'`).Scan(&n))
	return n
}

func conflictsOf(t *testing.T, r reply) []api.Conflict {
	t.Helper()
	wantError(t, r, apierr.OutOfDate)
	var body struct {
		Error struct {
			Details struct {
				Conflicts []api.Conflict `json:"conflicts"`
			} `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(r.body, &body))
	return body.Error.Details.Conflicts
}

// S8, and the reading endpoints around it.
func TestCommitThreeFiles(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	a, b, c := e.file(t, w, "alpha"), e.file(t, w, "bravo"), e.file(t, w, "charlie")
	resp := e.commit(t, w, addC("Content/A.uasset", a), addC("Content/Sub/B.uasset", b), addC("readme.txt", c))
	cm := resp.Commit
	require.Equal(t, int64(1), cm.ID)
	require.Equal(t, "main", cm.Branch)
	require.Equal(t, []int64{0}, []int64(cm.Parents))
	require.Equal(t, "writer", cm.Author.Login)
	require.Equal(t, "тест", cm.Message)
	require.Equal(t, int64(3), cm.ChangeCount)
	require.Equal(t, e.clk.Now().UTC(), cm.CreatedAt.UTC())
	require.Empty(t, resp.ReleasedLocks)
	require.Equal(t, int64(2), e.nextCommitID(t))

	hdr, files := e.snapshot(t, w, "?commit=1")
	require.Equal(t, int64(1), hdr.CommitID)
	require.Len(t, files, 3)
	got := map[string]api.SnapshotEntry{}
	for _, f := range files {
		require.Equal(t, int64(1), f.Commit)
		got[f.Path] = f
	}
	require.Equal(t, a.Hash, got["Content/A.uasset"].Blob)
	require.Equal(t, int64(len("bravo")), got["Content/Sub/B.uasset"].Size)
	// depth first order: Content/A.uasset, Content/Sub/B.uasset, readme.txt
	require.Equal(t, []string{"Content/A.uasset", "Content/Sub/B.uasset", "readme.txt"}, []string{files[0].Path, files[1].Path, files[2].Path})

	// snapshot(0) is only the header; no commit means the head
	_, none := e.snapshot(t, w, "?commit=0")
	require.Empty(t, none)
	_, atHead := e.snapshot(t, w, "")
	require.Len(t, atHead, 3)
	_, under := e.snapshot(t, w, "?commit=1&prefix=content/sub")
	require.Len(t, under, 1)
	require.Equal(t, "Content/Sub/B.uasset", under[0].Path)
	_, nowhere := e.snapshot(t, w, "?commit=1&prefix=nothing")
	require.Empty(t, nowhere)
	wantError(t, e.call(t, "GET", repoBase+"/snapshot?commit=99", w, nil), apierr.NotFound)

	// diff(0, 1) is three adds; diff(1, 0) three deletes
	dh, adds := e.diffLines(t, w, "?from=0&to=1")
	require.Equal(t, api.DiffHeader{From: 0, To: 1}, dh)
	require.Len(t, adds, 3)
	for _, d := range adds {
		require.Equal(t, api.ActionAdd, d.Action)
		require.Nil(t, d.OldBlob)
		require.NotNil(t, d.NewBlob)
		require.Equal(t, int64(1), d.Commit)
	}
	_, dels := e.diffLines(t, w, "?from=1&to=0")
	require.Len(t, dels, 3)
	for _, d := range dels {
		require.Equal(t, api.ActionDelete, d.Action)
		require.NotNil(t, d.OldBlob)
		require.Nil(t, d.NewBlob)
		require.Zero(t, d.Commit)
	}
	_, same := e.diffLines(t, w, "?from=1&to=1&prefix=Content")
	require.Empty(t, same)
	wantError(t, e.call(t, "GET", repoBase+"/diff?from=1", w, nil), apierr.ValidationFailed)

	// the commit, its changes, the folder
	r := e.call(t, "GET", repoBase+"/commits/1", e.tokens["reader"], nil)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var got1 api.Commit
	require.NoError(t, json.Unmarshal(r.body, &got1))
	require.Equal(t, cm.ID, got1.ID)
	wantError(t, e.call(t, "GET", repoBase+"/commits/77", w, nil), apierr.NotFound)

	r = e.call(t, "GET", repoBase+"/commits/1/changes?limit=2", w, nil)
	var ch api.ChangesResponse
	require.NoError(t, json.Unmarshal(r.body, &ch))
	require.Equal(t, int64(3), ch.Total)
	require.Len(t, ch.Changes, 2)
	require.Equal(t, "Content/A.uasset", ch.Changes[0].Path)
	require.Equal(t, api.ActionAdd, ch.Changes[0].Action)
	require.Nil(t, ch.Changes[0].OldBlob)
	r = e.call(t, "GET", repoBase+"/commits/1/changes?offset=2", w, nil)
	require.NoError(t, json.Unmarshal(r.body, &ch))
	require.Len(t, ch.Changes, 1)
	require.Equal(t, "readme.txt", ch.Changes[0].Path)
	wantError(t, e.call(t, "GET", repoBase+"/commits/1/changes?limit=5001", w, nil), apierr.ValidationFailed)

	r = e.call(t, "GET", repoBase+"/tree?commit=1&path=Content", w, nil)
	var tr api.TreeResponse
	require.NoError(t, json.Unmarshal(r.body, &tr))
	require.Len(t, tr.Entries, 2)
	require.Equal(t, api.TreeItemFile, tr.Entries[0].Type)
	require.Equal(t, "A.uasset", tr.Entries[0].Name)
	require.Equal(t, a.Hash, *tr.Entries[0].Blob)
	require.Equal(t, int64(1), tr.Entries[0].Commit)
	require.Equal(t, api.TreeItemDir, tr.Entries[1].Type)
	require.Nil(t, tr.Entries[1].Blob)
	wantError(t, e.call(t, "GET", repoBase+"/tree?commit=1&path=readme.txt", w, nil), apierr.NotFound)
	r = e.call(t, "GET", repoBase+"/tree", w, nil)
	require.Contains(t, string(r.body), `"readme.txt"`)

	// repository statistics count the commit
	rr := e.call(t, "GET", repoBase, w, nil)
	require.Contains(t, string(rr.body), `"commit_count":1`)
}

// S9, S10, S11, S12, S13 and the other refusals.
func TestCommitRules(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	a1, a2, b1 := e.file(t, w, "a1"), e.file(t, w, "a2"), e.file(t, w, "b1")
	e.commit(t, w, addC("Content/A.uasset", a1)) // commit 1

	t.Run("S9 stale base", func(t *testing.T) {
		next := e.nextCommitID(t)
		stale := e.file(t, w, "stale")
		cs := conflictsOf(t, e.call(t, "POST", repoBase+"/commits", w, commitReq(modC("Content/A.uasset", stale, a2))))
		require.Len(t, cs, 1)
		require.Equal(t, api.ConflictOutOfDate, cs[0].Kind)
		require.Equal(t, "Content/A.uasset", cs[0].Path)
		require.NotNil(t, cs[0].HeadCommit)
		require.Equal(t, int64(1), *cs[0].HeadCommit)
		require.Equal(t, a1.Hash, *cs[0].HeadBlob)
		require.NotNil(t, cs[0].HeadAuthor)
		require.Equal(t, "writer", cs[0].HeadAuthor.Login)
		require.Equal(t, next, e.nextCommitID(t), "no commit was made")
		var n int
		require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM commits c JOIN repos r ON r.id = c.repo_id WHERE r.name = 'villa'`).Scan(&n))
		require.Equal(t, 2, n, "commit 0 and commit 1")
	})

	t.Run("S10 two writers, different files", func(t *testing.T) {
		e.commit(t, e.tokens["maint"], addC("a.txt", a2)) // commit 2 by A
		resp := e.commit(t, w, addC("b.txt", b1))         // B, based on commit 1 (it adds, so it has no base)
		require.Equal(t, int64(3), resp.Commit.ID)
		_, files := e.snapshot(t, w, "")
		paths := map[string]bool{}
		for _, f := range files {
			paths[f.Path] = true
		}
		require.True(t, paths["a.txt"] && paths["b.txt"] && paths["Content/A.uasset"])
	})

	t.Run("S11 one request_id twice", func(t *testing.T) {
		req := commitReq(addC("idem.txt", a1))
		r1 := e.call(t, "POST", repoBase+"/commits", w, req)
		require.Equal(t, 201, r1.StatusCode, string(r1.body))
		next := e.nextCommitID(t)
		r2 := e.call(t, "POST", repoBase+"/commits", w, req)
		require.Equal(t, 200, r2.StatusCode, string(r2.body))
		var c1, c2 api.CreateCommitResponse
		require.NoError(t, json.Unmarshal(r1.body, &c1))
		require.NoError(t, json.Unmarshal(r2.body, &c2))
		require.Equal(t, c1.Commit.ID, c2.Commit.ID)
		require.Empty(t, c2.ReleasedLocks)
		require.Equal(t, next, e.nextCommitID(t))
	})

	t.Run("S12 case conflict", func(t *testing.T) {
		cs := conflictsOf(t, e.call(t, "POST", repoBase+"/commits", w, commitReq(addC("content/a.uasset", a1))))
		require.Equal(t, api.ConflictPathCaseConflict, cs[0].Kind)
	})

	t.Run("S13 file and folder", func(t *testing.T) {
		e.commit(t, w, addC("X", a1))
		cs := conflictsOf(t, e.call(t, "POST", repoBase+"/commits", w, commitReq(addC("X/y.txt", a1))))
		require.Equal(t, api.ConflictTypeConflict, cs[0].Kind)
	})

	t.Run("modify and delete go through", func(t *testing.T) {
		resp := e.commit(t, w, modC("Content/A.uasset", a1, a2), delC("a.txt", a2))
		require.Equal(t, int64(2), resp.Commit.ChangeCount)
		_, ds := e.diffLines(t, w, fmt.Sprintf("?from=%d&to=%d", resp.Commit.ID-1, resp.Commit.ID))
		require.Len(t, ds, 2)
		require.Equal(t, api.ActionModify, ds[0].Action)
		require.Equal(t, a1.Hash, *ds[0].OldBlob)
		require.Equal(t, resp.Commit.ID, ds[0].Commit)
		require.Equal(t, api.ActionDelete, ds[1].Action)
	})

	t.Run("a moved file keeps moved_from", func(t *testing.T) {
		from := "Content/A.uasset"
		mv := addC("Content/Moved.uasset", a2)
		mv.MovedFrom = &from
		resp := e.commit(t, w, delC(from, a2), mv)
		r := e.call(t, "GET", fmt.Sprintf("%s/commits/%d/changes", repoBase, resp.Commit.ID), w, nil)
		var ch api.ChangesResponse
		require.NoError(t, json.Unmarshal(r.body, &ch))
		require.Equal(t, from, *ch.Changes[1].MovedFrom)
	})

	t.Run("validation", func(t *testing.T) {
		bad := func(mut func(*api.CreateCommitRequest)) {
			req := commitReq(addC("v.txt", a1))
			mut(&req)
			wantError(t, e.call(t, "POST", repoBase+"/commits", w, req), apierr.ValidationFailed)
		}
		bad(func(r *api.CreateCommitRequest) { r.RequestID = "nope" })
		bad(func(r *api.CreateCommitRequest) { r.Message = "   " })
		bad(func(r *api.CreateCommitRequest) { r.Changes = nil })
		bad(func(r *api.CreateCommitRequest) { r.Changes[0].BaseBlob = &a1.Hash })
		bad(func(r *api.CreateCommitRequest) { r.Changes[0].NewBlob = nil })
		bad(func(r *api.CreateCommitRequest) { r.Changes[0].Size++ }) // not the size of the blob
		bad(func(r *api.CreateCommitRequest) { r.Changes[0].Action = "rename" })
		bad(func(r *api.CreateCommitRequest) { r.Changes = append(r.Changes, addC("V.TXT", a1)) })
		wantError(t, e.call(t, "POST", repoBase+"/commits", w, commitReq(addC("con.txt", a1))), apierr.InvalidPath)
	})

	t.Run("missing blob, branch, rights", func(t *testing.T) {
		ghost := api.Blob{Hash: hash.Sum([]byte("ghost")), Size: 5}
		r := e.call(t, "POST", repoBase+"/commits", w, commitReq(addC("g.txt", ghost)))
		wantError(t, r, apierr.BlobMissing)
		require.Contains(t, string(r.body), ghost.Hash.String())

		req := commitReq(addC("br.txt", a1))
		req.Branch = "nope"
		wantError(t, e.call(t, "POST", repoBase+"/commits", w, req), apierr.NotFound)
		wantError(t, e.call(t, "POST", repoBase+"/commits", e.tokens["reader"], commitReq(addC("r.txt", a1))), apierr.Forbidden)
		wantError(t, e.call(t, "POST", repoBase+"/commits", e.tokens["stranger"], commitReq(addC("r.txt", a1))), apierr.NotFound)
		wantError(t, e.call(t, "POST", repoBase+"/commits", "", commitReq(addC("r.txt", a1))), apierr.Unauthenticated)
	})

	t.Run("protected branch and archived repository", func(t *testing.T) {
		setProtected(t, e.authEnv, 1)
		wantError(t, e.call(t, "POST", repoBase+"/commits", w, commitReq(addC("p.txt", a1))), apierr.BranchProtected)
		require.Equal(t, 201, e.call(t, "POST", repoBase+"/commits", e.tokens["maint"], commitReq(addC("p.txt", a1))).StatusCode)
		setProtected(t, e.authEnv, 0)

		r := e.call(t, "POST", repoBase+"/archive", e.tokens["root"], api.ArchiveRequest{Archived: true})
		require.Equal(t, 200, r.StatusCode, string(r.body))
		wantError(t, e.call(t, "POST", repoBase+"/commits", w, commitReq(addC("z.txt", a1))), apierr.RepoArchived)
		// reading still works
		require.Equal(t, 200, e.call(t, "GET", repoBase+"/commits", w, nil).StatusCode)
	})
}

// S18.
func TestCommitHistory(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	f := e.file(t, w, "same content")
	for i := 1; i <= 120; i++ {
		e.commit(t, w, addC(fmt.Sprintf("d/f%d.txt", i), f))
	}
	page := func(query string) api.CommitsResponse {
		r := e.call(t, "GET", repoBase+"/commits"+query, e.tokens["reader"], nil)
		require.Equal(t, 200, r.StatusCode, string(r.body))
		var resp api.CommitsResponse
		require.NoError(t, json.Unmarshal(r.body, &resp))
		return resp
	}
	var ids []int64
	query, pages := "?limit=50", 0
	for {
		p := page(query)
		pages++
		for _, c := range p.Commits {
			ids = append(ids, c.ID)
		}
		if p.NextBefore == nil {
			break
		}
		require.Len(t, p.Commits, 50)
		query = fmt.Sprintf("?limit=50&before=%d", *p.NextBefore)
	}
	require.Equal(t, 3, pages)
	require.Len(t, ids, 121) // 120 commits and commit 0
	for i, id := range ids {
		require.Equal(t, int64(120-i), id)
	}
	// the default page is 50
	require.Len(t, page("").Commits, 50)

	p := page("?path=d/F7.txt")
	require.Len(t, p.Commits, 1)
	require.Equal(t, int64(7), p.Commits[0].ID)
	require.NotNil(t, p.Commits[0].PathChange)
	require.Equal(t, "d/f7.txt", p.Commits[0].PathChange.Path)
	require.Equal(t, api.ActionAdd, p.Commits[0].PathChange.Action)
	require.Nil(t, p.NextBefore)
	require.Empty(t, page("?path=none.txt").Commits)

	wantError(t, e.call(t, "GET", repoBase+"/commits?before=9999", w, nil), apierr.ValidationFailed)
	wantError(t, e.call(t, "GET", repoBase+"/commits?limit=501", w, nil), apierr.ValidationFailed)
	wantError(t, e.call(t, "GET", repoBase+"/commits?branch=nope", w, nil), apierr.NotFound)
	// before = 0 is the first commit: nothing is older
	require.Empty(t, page("?before=0").Commits)
}

// S23.
func TestCommitParallel(t *testing.T) {
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	f := e.file(t, w, "payload")
	const n = 20
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		ids []int64
	)
	statuses := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := e.call(t, "POST", repoBase+"/commits", w, commitReq(addC(fmt.Sprintf("p/file%02d.txt", i), f)))
			statuses[i] = r.StatusCode
			var resp api.CreateCommitResponse
			if r.StatusCode == http.StatusCreated {
				require.NoError(t, json.Unmarshal(r.body, &resp))
				mu.Lock()
				ids = append(ids, resp.Commit.ID)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	for _, s := range statuses {
		require.Equal(t, http.StatusCreated, s)
	}
	require.ElementsMatch(t, func() []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = int64(i + 1)
		}
		return out
	}(), ids)
	_, files := e.snapshot(t, w, "")
	require.Len(t, files, n)
}

// T2.4: a snapshot of 100 000 files is sent in 3 seconds or less.
func TestSnapshot100kFiles(t *testing.T) {
	if testing.Short() {
		t.Skip("large")
	}
	e := newRepoEnv(t)
	w := e.tokens["writer"]
	const n = 100_000
	var repoID int64
	require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(), `SELECT id FROM repos WHERE name = 'villa'`).Scan(&repoID))
	// The blobs are put into the table directly: registering 100 000 of them one by one is not what is measured.
	require.NoError(t, e.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(t.Context(), `INSERT INTO blobs (repo_id, hash, size, chunk_count, committed, created_at) VALUES (?, ?, 10, 1, 0, 'x')`)
		if err != nil {
			return err
		}
		defer stmt.Close() //nolint:errcheck // test
		for i := range n {
			h := hash.Sum([]byte(fmt.Sprintf("blob %d", i)))
			if _, err := stmt.ExecContext(t.Context(), repoID, h[:]); err != nil {
				return err
			}
		}
		return nil
	}))
	changes := make([]api.CommitChange, n)
	for i := range n {
		h := hash.Sum([]byte(fmt.Sprintf("blob %d", i)))
		changes[i] = api.CommitChange{Path: fmt.Sprintf("Content/__ExternalActors__/%02d/%02d/actor%d.uasset", i%97, i%89, i), Action: api.ActionAdd, NewBlob: &h, Size: 10}
	}
	r := e.call(t, "POST", repoBase+"/commits", w, commitReq(changes...))
	require.Equal(t, 201, r.StatusCode, string(r.body[:min(len(r.body), 300)]))

	start := time.Now()
	req, err := http.NewRequestWithContext(t.Context(), "GET", e.ts.URL+repoBase+"/snapshot?commit=1", nil)
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, clientHeader)
	req.Header.Set("Authorization", "Bearer "+w)
	resp, err := e.ts.Client().Do(req)
	require.NoError(t, err)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	lines := 0
	for sc.Scan() {
		lines++
	}
	require.NoError(t, sc.Err())
	require.NoError(t, resp.Body.Close())
	elapsed := time.Since(start)
	require.Equal(t, n+1, lines)
	t.Logf("snapshot of %d files: %v", n, elapsed)
	require.Less(t, elapsed, 3*time.Second)
}

func setProtected(t *testing.T, e *authEnv, v int) {
	t.Helper()
	require.NoError(t, e.db.WriteTx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE branches SET protected = ?`, v)
		return err
	}))
}
