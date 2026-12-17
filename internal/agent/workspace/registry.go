package workspace

import (
	"cmp"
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
	"time"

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
	// Revisions is the folder of the exported revisions (04 §6.8).
	Revisions string
	// Events receives workspace_changed (may be nil).
	Events Publisher
	// RescanEvery overrides the setting full_rescan_minutes (tests).
	RescanEvery time.Duration
	// WatchQuiet, WatchMax, WatchBuffer and PollEvery override the debounce,
	// the buffer of the watcher and the pause between scans without one (tests).
	WatchQuiet, WatchMax time.Duration
	WatchBuffer          int
	PollEvery            time.Duration

	watch watchFunc // watchDir, replaced in tests
}

// Publisher delivers events to the subscribers of the pipe.
type Publisher interface {
	Publish(workspaceID, event string, data any)
}

// Registry holds the working copies of the user.
type Registry struct {
	o RegistryOptions

	mu    sync.RWMutex
	items map[string]*item
	ctx   context.Context // of the background scans; nil before Start
	// claimed are the folders of the working copies that are being created.
	claimed map[string]struct{}
}

// item is a working copy of agent.db; ws is nil when it could not be opened
// (its drive is away, state.db is broken): it stays listed and removable.
type item struct {
	row store.Workspace
	ws  *Workspace

	stopScans context.CancelFunc
	scansDone chan struct{}

	sent counters // of the last workspace_info (under the mu of the registry)
}

// counters are what workspace_info is sent for when they change (04 §11.4).
type counters struct {
	incoming, changes, conflicts, excluded, locks int
	head                                          int64
}

// NewRegistry returns a Registry; Open fills it.
func NewRegistry(o RegistryOptions) *Registry {
	o.Options = o.Options.withDefaults()
	o.WatchQuiet = cmp.Or(o.WatchQuiet, watchQuiet)
	o.WatchMax = cmp.Or(o.WatchMax, watchMax)
	o.WatchBuffer = cmp.Or(o.WatchBuffer, watchBuffer)
	o.PollEvery = cmp.Or(o.PollEvery, pollEvery)
	if o.watch == nil {
		o.watch = watchDir
	}
	return &Registry{o: o, items: map[string]*item{}, claimed: map[string]struct{}{}}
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

// Start scans every open working copy now and then every
// full_rescan_minutes, until ctx ends or Close (04 §4.1).
func (r *Registry) Start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ctx = ctx
	for _, it := range r.items {
		r.startScansLocked(it)
	}
}

func (r *Registry) startScansLocked(it *item) {
	if r.ctx == nil || it.ws == nil || it.stopScans != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	it.stopScans, it.scansDone = cancel, make(chan struct{})
	go r.scanLoop(ctx, it.row.ID, it.ws, it.scansDone)
}

// stopScans ends the background scans of a working copy and waits for them.
func (r *Registry) stopScans(it *item) {
	r.mu.Lock()
	stop, done := it.stopScans, it.scansDone
	it.stopScans, it.scansDone = nil, nil
	r.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
}

// scanLoop keeps the model of one working copy in step with its disk: it scans
// at the start and then periodically, and handles what the watcher reports
// (04 §4). Without a watcher it scans every minute instead.
func (r *Registry) scanLoop(ctx context.Context, id string, w *Workspace, done chan struct{}) {
	defer close(done)
	log := r.o.Options.Logger.With("root", w.Root())
	p := newPending()
	var stop func()
	warned := false
	watch := func() {
		var err error
		if stop, err = r.o.watch(w.Root(), r.o.WatchBuffer, p); err != nil && !warned {
			warned = true
			log.Warn("the working copy is not watched, it is scanned periodically", "error", err)
		}
	}
	unwatch := func() {
		if stop != nil {
			stop()
			stop = nil
		}
	}
	defer unwatch()

	run := func(scopes []string) {
		if err := r.scan(ctx, id, w, scopes, nil, scanSpelled); err != nil && ctx.Err() == nil {
			log.Warn("scan the working copy", "error", err)
		}
	}
	periodic := time.NewTimer(0)
	defer periodic.Stop()
	debounce := time.NewTimer(time.Hour)
	debounce.Stop()
	defer debounce.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-periodic.C:
			// The watch starts before the scan, so that nothing falls between them.
			if stop == nil {
				watch()
			}
			p.take() // the full scan sees all that was reported
			run(nil)
			every := r.rescanEvery(ctx)
			if stop == nil {
				every = min(every, r.o.PollEvery)
			}
			periodic.Reset(every)
		case <-p.notify:
			if err := p.failure(); err != nil {
				log.Warn("the watcher has ended", "error", err)
				unwatch()
				periodic.Reset(r.o.PollEvery)
			}
			if at, ok := p.due(r.o.WatchQuiet, r.o.WatchMax); ok {
				debounce.Reset(time.Until(at))
			}
		case <-debounce.C:
			list, all := p.take()
			if all {
				run(nil)
				continue
			}
			scopes, full := w.dirtyScopes(list)
			switch {
			case full:
				run(nil)
			case len(scopes) > 0:
				run(scopes)
			}
		}
	}
}

func (r *Registry) rescanEvery(ctx context.Context) time.Duration {
	if r.o.RescanEvery > 0 {
		return r.o.RescanEvery
	}
	s, err := r.o.Store.Settings(ctx)
	if err != nil {
		s = rpcproto.DefaultSettings()
	}
	return time.Duration(s.FullRescanMinutes) * time.Minute
}

// scan runs one scan and tells the subscribers that the files may have changed.
func (r *Registry) scan(ctx context.Context, id string, w *Workspace, scopes []string, progress ScanProgress, how scanHow) error {
	if err := w.scanPaths(ctx, scopes, progress, how); err != nil {
		return err
	}
	r.changed(ctx, id, scopes, rpcproto.ReasonScan)
	return nil
}

// changed tells the subscribers that files may have another status, and, when
// the counters of the working copy changed, its new description.
func (r *Registry) changed(ctx context.Context, id string, list []string, reason string) {
	if r.o.Events == nil {
		return
	}
	r.publish(id, rpcproto.EventWorkspaceChanged, rpcproto.WorkspaceChanged{WorkspaceID: id, Paths: list, Reason: reason})
	info, err := r.Info(ctx, id)
	if err != nil {
		if ctx.Err() == nil {
			r.o.Options.Logger.Warn("describe the working copy", "workspace", id, "error", err)
		}
		return
	}
	now := counters{incoming: info.IncomingCount, changes: info.ChangeCount, conflicts: info.ConflictCount,
		excluded: info.ExcludedCount, locks: info.MyLocksCount}
	if info.HeadCommit != nil {
		now.head = *info.HeadCommit + 1
	}
	r.mu.Lock()
	it := r.items[id]
	differs := it != nil && it.sent != now
	if differs {
		it.sent = now
	}
	r.mu.Unlock()
	if differs {
		r.publish(id, rpcproto.EventWorkspaceInfo, info)
	}
}

// Refresh scans a working copy, or the given paths of it, which may be
// absolute or repository paths (workspace.refresh, 04 §10). With rehash every
// file is hashed again, whatever its size and mtime (04 §4.1 step 3).
func (r *Registry) Refresh(ctx context.Context, id string, list []string, rehash bool, progress ScanProgress) error {
	w, err := r.Get(id)
	if err != nil {
		return err
	}
	var scopes []string
	for _, p := range list {
		rel, err := w.repoPath(p)
		if err != nil {
			return err
		}
		if rel == "" { // the root: everything
			scopes = nil
			break
		}
		scopes = append(scopes, rel)
	}
	how := scanHow(0)
	if rehash {
		how = scanRehash
	}
	return r.scan(ctx, id, w, scopes, progress, how)
}

// repoPath brings a path of a client to the form of the repository; "" is the root.
func (w *Workspace) repoPath(p string) (string, error) {
	outside := rpcproto.NewError(rpcproto.CodePathOutsideWorkspace, "Путь вне рабочей копии: "+p).
		WithDetails(map[string]any{"paths": []string{p}})
	if filepath.IsAbs(p) {
		if !inside(w.root, p) {
			return "", outside
		}
		if inside(p, w.root) {
			return "", nil
		}
		rel, err := paths.FromOS(w.root, p)
		if err != nil {
			return "", rpcproto.NewError(rpcproto.CodeInvalidParams, "Недопустимый путь: "+p)
		}
		return rel, nil
	}
	rel := strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
	if rel == "" || rel == "." {
		return "", nil
	}
	if err := paths.Validate(rel); err != nil {
		return "", rpcproto.NewError(rpcproto.CodeInvalidParams, "Недопустимый путь: "+p)
	}
	return rel, nil
}

// Add puts a working copy that was just created into the registry.
func (r *Registry) Add(row store.Workspace, w *Workspace) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it := &item{row: row, ws: w}
	r.items[row.ID] = it
	r.startScansLocked(it)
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
	r.ctx = nil
	items := make([]*item, 0, len(r.items))
	for _, it := range r.items {
		items = append(items, it)
	}
	r.mu.Unlock()
	for _, it := range items {
		r.stopScans(it)
	}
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

// info builds WorkspaceInfo.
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
	out.IncomingCount, out.ChangeCount = s.IncomingCount, s.ChangeCount
	if s.NoAccess {
		out.Connection = rpcproto.ConnNoAccess
	}
	out.BusyOp = it.ws.Busy()
	if s.Scanning {
		out.ScanState = rpcproto.ScanScanning
	}
	out.LastScanAt = s.LastScanAt
	out.Problems = append(out.Problems, s.Problems...)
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
		r.stopScans(it)
		defer func() { // a removal that failed leaves a working copy that is scanned again
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.items[id] == it {
				r.startScansLocked(it)
			}
		}()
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
