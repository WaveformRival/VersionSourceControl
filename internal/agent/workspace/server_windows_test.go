//go:build windows

package workspace_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/workspace"
	"avcs/pkg/api"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

const me = 7

// fakeServer answers what the tracking of a repository asks for.
type fakeServer struct {
	mu       sync.Mutex
	head     int64
	files    map[string]string // of the head
	diff     []api.DiffEntry
	locks    []api.Lock
	settings api.RepoSettings
	gone     bool // the repository answers 404
	broken   bool // every request answers 500
	corrupt  int  // how many of the next chunk downloads send wrong bytes
	// onDownload runs while the chunks are being sent.
	onDownload func()
	asked      []string
	noSnapshot bool // the snapshot answers 500
}

func (f *fakeServer) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeServer) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.asked
	f.asked = nil
	return out
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	what := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v1/repos/villa"), "/")
	if what == "" {
		what = "repo"
	}
	f.asked = append(f.asked, what)
	enc := json.NewEncoder(w)
	switch {
	case f.broken || f.noSnapshot && what == "snapshot":
		w.WriteHeader(http.StatusInternalServerError)
	case f.gone:
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error":{"code":"NOT_FOUND","message":"gone"}}`)
	case what == "repo":
		_ = enc.Encode(api.Repo{Name: "villa", Settings: f.settings})
	case what == "branches":
		_ = enc.Encode(map[string]any{"branches": []api.Branch{{Name: "main", HeadCommitID: f.head}}})
	case what == "snapshot":
		_ = enc.Encode(map[string]any{"commit_id": f.head})
		for p, c := range f.files {
			_ = enc.Encode(api.SnapshotEntry{Path: p, Blob: hash.Sum([]byte(c)), Size: int64(len(c)), Commit: f.head})
		}
	case what == "diff":
		_ = enc.Encode(api.DiffHeader{To: f.head})
		for _, e := range f.diff {
			_ = enc.Encode(e)
		}
	case what == "blobs/manifests":
		var req api.HashesRequest
		_ = json.NewDecoder(r.Body).Decode(&req) // a test request
		var res api.ManifestsResponse
		for _, c := range f.files {
			h := hash.Sum([]byte(c))
			if slices.Contains(req.Hashes, h) {
				res.Manifests = append(res.Manifests, api.Manifest{Hash: h, Size: int64(len(c)),
					Chunks: []api.ManifestChunk{{Hash: h, Size: int64(len(c)), StoredSize: int64(len(c))}}})
			}
		}
		_ = enc.Encode(res)
	case what == "chunks/batch-download":
		var req api.HashesRequest
		_ = json.NewDecoder(r.Body).Decode(&req) // a test request
		if f.onDownload != nil {
			f.onDownload()
		}
		bad := f.corrupt > 0
		if bad {
			f.corrupt--
		}
		out := frames.NewWriter(w)
		for _, h := range req.Hashes {
			for _, c := range f.files {
				if hash.Sum([]byte(c)) == h {
					if bad {
						c = strings.ToUpper(c)
					}
					_ = out.WriteFrame(h, 0, len(c), []byte(c)) // the client checks what it gets
					break
				}
			}
		}
	case strings.HasPrefix(what, "workspaces"): // registration
		_, _ = fmt.Fprint(w, "{}")
	case what == "locks":
		_ = enc.Encode(api.LocksResponse{Locks: f.locks})
	}
}

// fakeServers gives the registry a client of the fake server.
type fakeServers struct{ client *serverclient.Client }

func (s fakeServers) State(string) rpcproto.Connection { return rpcproto.ConnOnline }

func (s fakeServers) Client(context.Context, string) (*serverclient.Client, error) {
	return s.client, nil
}

type published struct {
	mu            sync.Mutex
	notifications []string // kinds
	changes       []string // reasons with paths
}

func (p *published) Publish(_, _ string, data any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch d := data.(type) {
	case rpcproto.Notification:
		p.notifications = append(p.notifications, d.Kind)
	case rpcproto.WorkspaceChanged:
		p.changes = append(p.changes, strings.TrimSpace(d.Reason+" "+strings.Join(d.Paths, ",")))
	}
}

func (p *published) take() (notifications, changes []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	notifications, changes = p.notifications, p.changes
	p.notifications, p.changes = nil, nil
	return notifications, changes
}

type tracked struct {
	srv *fakeServer
	r   *workspace.Registry
	w   *workspace.Workspace
	out *published
	id  string
}

// track starts a registry whose working copy has read the fake server once.
func track(t *testing.T) tracked {
	t.Helper()
	srv := &fakeServer{head: 1, files: map[string]string{"a.uasset": "a"},
		settings: api.RepoSettings{LockablePatterns: []string{"*.uasset"}}}
	web := httptest.NewServer(srv)
	t.Cleanup(web.Close)
	e := newEnv(t)
	require.NoError(t, e.st.SetServerUser(t.Context(), serverURL, "me", &api.User{ID: me}))
	row, w := add(t, e.st, "Tracked")
	require.NoError(t, w.Close(t.Context()))
	out := &published{}
	client := serverclient.New(serverclient.Config{URL: web.URL, Token: func() string { return "t" }})
	r := workspace.NewRegistry(workspace.RegistryOptions{Store: e.st, Servers: fakeServers{client}, Events: out})
	require.NoError(t, r.Open(t.Context()))
	t.Cleanup(func() { r.Close(context.Background()) })
	ws, err := r.Get(row.ID)
	require.NoError(t, err)

	require.Equal(t, []string{row.ID}, r.WorkspaceIDs(serverURL))
	r.ServerConnected(t.Context(), serverURL)
	require.Equal(t, []string{"repo", "branches", "snapshot", "locks"}, srv.requests())
	_, ok := ws.Head("a.uasset")
	require.True(t, ok)
	out.take()
	return tracked{srv: srv, r: r, w: ws, out: out, id: row.ID}
}

func (tr tracked) info(t *testing.T) rpcproto.WorkspaceInfo {
	t.Helper()
	info, err := tr.r.Info(t.Context(), tr.id)
	require.NoError(t, err)
	return info
}

func event(t *testing.T, typ string, data any) api.Event {
	t.Helper()
	raw, err := json.Marshal(data)
	require.NoError(t, err)
	return api.Event{ID: 1, Type: typ, Repo: "villa", Data: raw}
}

// Every type of event of 03 §14 and what the agent does with it (04 §9.2).
func TestServerEventTable(t *testing.T) {
	other := api.UserShort{ID: 8, DisplayName: "Ivan"}
	mine := api.UserShort{ID: me}
	released := func(owner api.UserShort, by *api.UserShort) api.LocksReleasedData {
		return api.LocksReleasedData{Owner: owner, ForcedBy: by, Paths: []string{"a.uasset"}}
	}
	cases := []struct {
		name                            string
		typ                             string
		data                            any
		asked, notifications, published []string
	}{
		{"commit of another user", api.EventCommitCreated, api.CommitCreatedData{Branch: "main", CommitID: 2, Author: other},
			[]string{"branches", "diff"}, []string{rpcproto.NotifyCommit}, []string{"server"}},
		{"own commit", api.EventCommitCreated, api.CommitCreatedData{Branch: "main", CommitID: 2, Author: mine},
			[]string{"branches", "diff"}, nil, []string{"server"}},
		{"commit already known", api.EventCommitCreated, api.CommitCreatedData{Branch: "main", CommitID: 1, Author: other}, nil, nil, nil},
		{"commit of another branch", api.EventCommitCreated, api.CommitCreatedData{Branch: "dev", CommitID: 2, Author: other}, nil, nil, nil},
		{"locks acquired", api.EventLocksAcquired, api.LocksAcquiredData{Owner: other, Paths: []string{"a.uasset"}},
			[]string{"locks"}, nil, []string{"locks a.uasset"}},
		{"locks released", api.EventLocksReleased, released(mine, nil), []string{"locks"}, nil, []string{"locks a.uasset"}},
		{"my lock forced", api.EventLocksReleased, released(mine, &other),
			[]string{"locks"}, []string{rpcproto.NotifyLockForced}, []string{"locks a.uasset"}},
		{"a lock of another forced", api.EventLocksReleased, released(other, &mine), []string{"locks"}, nil, []string{"locks a.uasset"}},
		{"repo updated", api.EventRepoUpdated, api.RepoUpdatedData{}, []string{"repo"}, nil, []string{"server"}},
		{"access changed", api.EventRepoAccessChanged, api.RepoAccessChangedData{UserID: me}, []string{"repo"}, nil, []string{"server"}},
		{"my branch deleted", api.EventBranchDeleted, api.BranchDeletedData{Branch: "main"}, nil, []string{rpcproto.NotifyBranchDeleted}, nil},
		{"another branch deleted", api.EventBranchDeleted, api.BranchDeletedData{Branch: "dev"}, nil, nil, nil},
		{"branch created", api.EventBranchCreated, api.BranchCreatedData{Branch: "dev"}, nil, nil, nil},
		{"user updated", api.EventUserUpdated, api.UserUpdatedData{UserID: me}, nil, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := track(t)
			tr.srv.set(func() { tr.srv.head = 2 })
			tr.r.ServerEvents(t.Context(), serverURL, []api.Event{event(t, c.typ, c.data)})
			require.Equal(t, c.asked, tr.srv.requests())
			notifications, changes := tr.out.take()
			require.Equal(t, c.notifications, notifications)
			require.Equal(t, c.published, changes)
		})
	}
}

func TestServerStateInTheModel(t *testing.T) {
	tr := track(t)
	require.Equal(t, 1, tr.info(t).IncomingCount)

	// Events of another repository are not of interest.
	foreign := event(t, api.EventRepoUpdated, api.RepoUpdatedData{})
	foreign.Repo = "other"
	tr.r.ServerEvents(t.Context(), serverURL, []api.Event{foreign})
	require.Empty(t, tr.srv.requests())

	// Many events together are one reload; a change of the case only keeps the file.
	blob := hash.Sum([]byte("a2"))
	tr.srv.set(func() {
		tr.srv.head = 3
		tr.srv.diff = []api.DiffEntry{
			{Path: "A.uasset", Action: api.ActionAdd, NewBlob: &blob, Size: 2, Commit: 3},
			{Path: "a.uasset", Action: api.ActionDelete},
		}
		tr.srv.locks = []api.Lock{{Path: "A.uasset", Owner: api.UserShort{ID: me}}}
		tr.srv.settings.EnforceReadonly = true
	})
	commit := event(t, api.EventCommitCreated, api.CommitCreatedData{Branch: "main", CommitID: 2})
	lock := event(t, api.EventLocksAcquired, api.LocksAcquiredData{Paths: []string{"A.uasset"}})
	repo := event(t, api.EventRepoUpdated, api.RepoUpdatedData{})
	tr.r.ServerEvents(t.Context(), serverURL, []api.Event{repo, commit, commit, lock, lock})
	require.Equal(t, []string{"repo", "branches", "diff", "locks"}, tr.srv.requests())
	h, ok := tr.w.Head("a.uasset")
	require.True(t, ok)
	require.Equal(t, workspace.HeadRec{Path: "A.uasset", Blob: blob, Size: 2, Commit: 3}, h)
	info := tr.info(t)
	require.Equal(t, int64(3), *info.HeadCommit)
	require.Equal(t, 1, info.MyLocksCount)
	require.True(t, info.EnforceReadonly)

	// The server went back: the snapshot is read again (A24).
	tr.srv.set(func() { tr.srv.head, tr.srv.files = 2, map[string]string{"b.uasset": "b"} })
	tr.r.ServerResync(t.Context(), serverURL)
	require.Equal(t, []string{"repo", "branches", "snapshot", "locks"}, tr.srv.requests())
	require.Equal(t, 1, tr.w.HeadLen())
	require.Equal(t, int64(2), *tr.info(t).HeadCommit)
}

func TestServerFailuresAreRetriedAtTheNextConnection(t *testing.T) {
	tr := track(t)
	tr.srv.set(func() { tr.srv.head, tr.srv.broken = 2, true })
	tr.r.ServerEvents(t.Context(), serverURL, []api.Event{event(t, api.EventCommitCreated, api.CommitCreatedData{Branch: "main", CommitID: 2})})
	require.Equal(t, int64(1), *tr.info(t).HeadCommit)

	tr.srv.set(func() { tr.srv.broken = false })
	tr.srv.requests()
	tr.r.ServerConnected(t.Context(), serverURL)
	require.Equal(t, []string{"branches", "diff"}, tr.srv.requests(), "only what is missing")
	require.Equal(t, int64(2), *tr.info(t).HeadCommit)
	tr.r.ServerConnected(t.Context(), serverURL)
	require.Empty(t, tr.srv.requests(), "nothing is missing")
}

func TestNoAccessToTheRepository(t *testing.T) {
	tr := track(t)
	changed := []api.Event{event(t, api.EventRepoAccessChanged, api.RepoAccessChangedData{UserID: me})}
	tr.srv.set(func() { tr.srv.gone = true })
	tr.r.ServerEvents(t.Context(), serverURL, changed)
	info := tr.info(t)
	require.Equal(t, rpcproto.ConnNoAccess, info.Connection)
	require.False(t, slices.Contains(tr.srv.requests(), "branches"))

	tr.srv.set(func() { tr.srv.gone = false })
	tr.r.ServerEvents(t.Context(), serverURL, changed)
	require.Equal(t, rpcproto.ConnOnline, tr.info(t).Connection)
}
