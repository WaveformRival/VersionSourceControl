package workspace

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"

	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/store"
	"avcs/pkg/api"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// Servers is what the working copies need of the server connections.
type Servers interface {
	State(serverURL string) rpcproto.Connection
	Client(ctx context.Context, serverURL string) (*serverclient.Client, error)
}

// RegistryOptions are the dependencies of the Registry.
type RegistryOptions struct {
	Store   *store.Store
	Servers Servers
	Options Options
}

// Registry holds the working copies of the user.
type Registry struct {
	o RegistryOptions

	mu    sync.RWMutex
	items map[string]*item
}

// item is a working copy of agent.db; ws is nil when it could not be opened
// (its drive is away, state.db is broken): it stays listed and removable.
type item struct {
	row store.Workspace
	ws  *Workspace
}

// NewRegistry returns a Registry; Open fills it.
func NewRegistry(o RegistryOptions) *Registry {
	o.Options = o.Options.withDefaults()
	return &Registry{o: o, items: map[string]*item{}}
}

// Open opens every working copy of agent.db, in parallel (04 §1 step 6).
func (r *Registry) Open(ctx context.Context) error {
	rows, err := r.o.Store.Workspaces(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, row := range rows {
		wg.Go(func() {
			it := &item{row: row, ws: r.open(ctx, row)}
			r.mu.Lock()
			defer r.mu.Unlock()
			r.items[row.ID] = it
		})
	}
	wg.Wait()
	return nil
}

func (r *Registry) open(ctx context.Context, row store.Workspace) *Workspace {
	log := r.o.Options.Logger.With("workspace", row.ID, "root", row.RootPath)
	m, err := ReadMarker(row.RootPath)
	if err == nil && m.WorkspaceID != row.ID {
		err = errors.New("the folder belongs to another working copy")
	}
	var w *Workspace
	if err == nil {
		w, err = Open(ctx, row.RootPath, r.o.Options)
	}
	if err != nil {
		log.Warn("open the working copy", "error", err)
		return nil
	}
	return w
}

// Add puts a working copy that was just created into the registry.
func (r *Registry) Add(row store.Workspace, w *Workspace) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[row.ID] = &item{row: row, ws: w}
}

// Get returns the open working copy with the id.
func (r *Registry) Get(id string) (*Workspace, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	it := r.items[id]
	if it == nil || it.ws == nil {
		return nil, notFound()
	}
	return it.ws, nil
}

// Close writes and closes all working copies.
func (r *Registry) Close(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, it := range r.items {
		if it.ws == nil {
			continue
		}
		if err := it.ws.Close(ctx); err != nil {
			r.o.Options.Logger.Error("close the working copy", "root", it.row.RootPath, "error", err)
		}
	}
	r.items = map[string]*item{}
}

func notFound() *rpcproto.Error {
	return rpcproto.NewError(rpcproto.CodeWorkspaceNotFound, "Рабочая копия не найдена")
}

func (r *Registry) lookup(id string) (*item, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if it := r.items[id]; it != nil {
		return it, nil
	}
	return nil, notFound()
}

// List describes the working copies, the oldest first.
func (r *Registry) List(ctx context.Context) ([]rpcproto.WorkspaceInfo, error) {
	r.mu.RLock()
	items := make([]*item, 0, len(r.items))
	for _, it := range r.items {
		items = append(items, it)
	}
	r.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i].row, items[j].row
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	out := make([]rpcproto.WorkspaceInfo, 0, len(items))
	for _, it := range items {
		info, err := r.info(ctx, it)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

// Info describes the working copy with the id.
func (r *Registry) Info(ctx context.Context, id string) (rpcproto.WorkspaceInfo, error) {
	it, err := r.lookup(id)
	if err != nil {
		return rpcproto.WorkspaceInfo{}, err
	}
	return r.info(ctx, it)
}

// inside reports whether the absolute path p is root or lies below it, without regard to case.
func inside(root, p string) bool {
	norm := func(s string) string {
		return paths.PathKey(strings.TrimRight(strings.ReplaceAll(filepath.Clean(s), "\\", "/"), "/"))
	}
	r, q := norm(root), norm(p)
	return q == r || strings.HasPrefix(q, r+"/")
}

// Find describes the working copy that holds the absolute path (04 §10).
func (r *Registry) Find(ctx context.Context, path string) (rpcproto.WorkspaceInfo, error) {
	if !filepath.IsAbs(path) {
		return rpcproto.WorkspaceInfo{}, rpcproto.NewError(rpcproto.CodeInvalidParams, "path: нужен полный путь")
	}
	r.mu.RLock()
	var found *item
	for _, it := range r.items {
		if inside(it.row.RootPath, path) {
			found = it
			break // working copies do not nest
		}
	}
	r.mu.RUnlock()
	if found == nil {
		return rpcproto.WorkspaceInfo{}, notFound()
	}
	return r.info(ctx, found)
}

// info builds WorkspaceInfo. The counters of changes and of incoming files are
// filled by the status (T3.7); the scanner state comes with the scanner (T3.4).
func (r *Registry) info(ctx context.Context, it *item) (rpcproto.WorkspaceInfo, error) {
	row := it.row
	out := rpcproto.WorkspaceInfo{
		ID: row.ID, Name: row.Name, RootPath: row.RootPath, ServerURL: row.ServerURL, Repo: row.Repo,
		Connection: rpcproto.ConnOffline, ScanState: rpcproto.ScanIdle,
		LockablePatterns: api.List[string]{}, Problems: api.List[rpcproto.Problem]{},
	}
	var userID int64
	srv, err := r.o.Store.Server(ctx, row.ServerURL)
	if err != nil && !errors.Is(err, store.ErrServerNotFound) {
		return out, err
	}
	out.UserLogin = srv.Login
	if srv.User != nil {
		userID = srv.User.ID
	}
	if r.o.Servers != nil {
		out.Connection = r.o.Servers.State(row.ServerURL)
	}
	if it.ws == nil {
		return out, nil
	}
	s := it.ws.Summary(userID)
	out.Branch, out.HeadCommit = s.Meta.Branch, s.Meta.HeadCommit
	out.ConflictCount, out.ExcludedCount, out.MyLocksCount = s.ConflictCount, s.ExcludedCount, s.MyLocksCount
	out.EnforceReadonly = s.EnforceReadonly
	out.LockablePatterns = append(out.LockablePatterns, s.Lockable...)
	out.BusyOp = it.ws.Busy()
	return out, nil
}

// Remove forgets a working copy (workspace.remove): its service folder, its
// row of agent.db and its registration on the server. With deleteFiles the
// files that are unchanged since they were received are deleted too.
func (r *Registry) Remove(ctx context.Context, id string, deleteFiles bool) error {
	it, err := r.lookup(id)
	if err != nil {
		return err
	}
	root := it.row.RootPath
	if it.ws != nil {
		release, err := it.ws.Begin(rpcproto.MethodWorkspaceRemove, uuid.NewString())
		if err != nil {
			return err
		}
		defer release()
	} else if deleteFiles {
		return rpcproto.NewError(rpcproto.CodeInvalidParams,
			"Рабочая копия не открывается, поэтому файлы удалить нельзя. Удалите её без файлов.")
	}
	if deleteFiles {
		if failed := deleteUnchanged(root, it.ws.trackedFiles()); len(failed) > 0 {
			// The working copy stays, so that the removal can be repeated.
			return rpcproto.NewError(rpcproto.CodeFileInUse, "Не удалось удалить файлы: закройте программы, которые их используют").
				WithDetails(map[string]any{"paths": failed})
		}
	}
	if it.ws != nil {
		if err := it.ws.Close(ctx); err != nil {
			r.o.Options.Logger.Warn("close the working copy", "root", root, "error", err)
		}
	}
	// The folder is removed only if it is this working copy's: a different one may be there now.
	if m, err := ReadMarker(root); err == nil && m.WorkspaceID == id {
		if err := os.RemoveAll(ServiceDir(root)); err != nil {
			return rpcproto.NewError(rpcproto.CodeFileInUse, "Не удалось удалить служебную папку .avcs").
				WithDetails(map[string]any{"paths": []string{".avcs"}})
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.o.Options.Logger.Warn("read the marker", "root", root, "error", err)
	}
	if err := r.o.Store.RemoveWorkspace(ctx, id); err != nil {
		return err
	}
	r.mu.Lock()
	delete(r.items, id)
	r.mu.Unlock()
	r.unregister(ctx, it.row)
	return nil
}

// unregister tells the server that the working copy is gone. It is best
// effort: the locks stay on the server in any case (03 §10).
func (r *Registry) unregister(ctx context.Context, row store.Workspace) {
	if r.o.Servers == nil {
		return
	}
	c, err := r.o.Servers.Client(ctx, row.ServerURL)
	if err == nil && c.Authenticated() {
		err = c.JSON(ctx, serverclient.Request{
			Method: http.MethodDelete,
			Path:   "/api/v1/repos/" + url.PathEscape(row.Repo) + "/workspaces/" + url.PathEscape(row.ID),
		}, nil)
	}
	if err != nil {
		r.o.Options.Logger.Warn("unregister the working copy", "server", row.ServerURL, "workspace", row.ID, "error", err)
	}
}
