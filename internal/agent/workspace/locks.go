package workspace

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"avcs/internal/agent/serverclient"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// Locks answers locks.list from the cache (04 §6.4).
func (r *Registry) Locks(ctx context.Context, p rpcproto.LocksListParams) (api.LocksResponse, error) {
	res := api.LocksResponse{Locks: api.List[api.Lock]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	var userID int64
	if p.MineOnly {
		if userID, err = r.currentUser(ctx, w.Meta().ServerURL); err != nil {
			return res, err
		}
	}
	prefix := paths.PathKey(strings.ReplaceAll(p.Prefix, `\`, "/"))
	w.mu.RLock()
	defer w.mu.RUnlock()
	for key, l := range w.locks {
		if strings.HasPrefix(key, prefix) && (!p.MineOnly || userID != 0 && l.Owner.ID == userID) {
			res.Locks = append(res.Locks, l)
		}
	}
	sort.Slice(res.Locks, func(i, j int) bool { return paths.PathKey(res.Locks[i].Path) < paths.PathKey(res.Locks[j].Path) })
	return res, nil
}

// lockPaths brings the paths of locks.acquire and locks.release to the form of
// the repository; they name files, not folders (04 §6.4).
func (w *Workspace) lockPaths(list []string) ([]string, error) {
	if len(list) == 0 {
		return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "paths: не указаны файлы")
	}
	var out []string
	seen := map[string]bool{}
	for _, one := range list {
		rel, err := w.repoPath(one)
		if err != nil {
			return nil, err
		}
		if w.isFolder(rel) {
			return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "Блокируются только файлы, а это папка: "+one).
				WithDetails(map[string]any{"paths": []string{one}})
		}
		rel = w.spelling(rel)
		if key := paths.PathKey(rel); !seen[key] {
			seen[key] = true
			out = append(out, rel)
		}
	}
	return out, nil
}

// spelling is the path as the model knows it, or else as the disk spells it.
func (w *Workspace) spelling(rel string) string {
	key := paths.PathKey(rel)
	w.mu.RLock()
	f, h := w.files[key], w.head[key]
	w.mu.RUnlock()
	switch {
	case h != nil:
		return h.Path
	case f != nil:
		return f.Path
	}
	return diskSpelling(w.root, rel)
}

// AcquireLocks locks files on the server (locks.acquire, 04 §6.4): all of them
// or none.
func (r *Registry) AcquireLocks(ctx context.Context, p rpcproto.LocksAcquireParams) (api.LocksResponse, error) {
	res := api.LocksResponse{Locks: api.List[api.Lock]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	list, err := w.lockPaths(p.Paths)
	if err != nil {
		return res, err
	}

	// 1. The local check: an old version is refused without asking the server.
	meta := w.Meta()
	req := api.AcquireLocksRequest{WorkspaceID: meta.WorkspaceID, Branch: meta.Branch, Comment: p.Comment}
	var old []string
	w.mu.RLock()
	for _, path := range list {
		e := w.entryLocked(paths.PathKey(path))
		if e.remote != rpcproto.RemoteCurrent && e.remote != rpcproto.RemoteNone {
			old = append(old, path)
			continue
		}
		item := api.LockItem{Path: path}
		if e.f != nil && e.f.HaveBlob != nil {
			blob := *e.f.HaveBlob
			item.BaseBlob = &blob
		}
		req.Items = append(req.Items, item)
	}
	w.mu.RUnlock()
	if len(old) > 0 {
		return res, rpcproto.NewError(string(apierr.NotAtHead), "Сначала получите последние изменения этих файлов").
			WithDetails(map[string]any{"paths": old})
	}

	c, userID, err := r.lockClient(ctx, w)
	if err != nil {
		return res, err
	}
	// 2–3. The server, then the cache and the attribute.
	keys, err := w.acquire(ctx, c, req, &res)
	if err != nil {
		if rpcproto.IsCode(err, string(apierr.LockedByOther)) || rpcproto.IsCode(err, string(apierr.NotAtHead)) {
			// What refused it is not in the model yet.
			r.update(ctx, target{id: p.WorkspaceID, w: w}, staleHead|staleLocks)
		}
		return res, err
	}
	w.applyReadOnly(keys, userID)
	r.changed(ctx, p.WorkspaceID, list, rpcproto.ReasonLocks)
	return res, nil
}

func (w *Workspace) acquire(ctx context.Context, c *serverclient.Client, req api.AcquireLocksRequest,
	res *api.LocksResponse,
) ([]string, error) {
	w.lockMu.Lock() // no reload of the locks in between
	defer w.lockMu.Unlock()
	if err := c.JSON(ctx, serverclient.Request{
		Method: http.MethodPost, Path: "/api/v1/repos/" + url.PathEscape(w.Meta().Repo) + "/locks",
		Body: req, Idempotent: true,
	}, res); err != nil {
		return nil, err
	}
	keys := make([]string, len(res.Locks))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.locks == nil {
		w.locks = map[string]api.Lock{}
	}
	for i, l := range res.Locks {
		keys[i] = paths.PathKey(l.Path)
		w.locks[keys[i]] = l
	}
	return keys, nil
}

// ReleaseLocks releases locks (locks.release, 04 §6.4).
func (r *Registry) ReleaseLocks(ctx context.Context, p rpcproto.LocksReleaseParams) (api.ReleaseLocksResponse, error) {
	res := api.ReleaseLocksResponse{Released: api.List[string]{}, NotOwned: api.List[string]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	list, err := w.lockPaths(p.Paths)
	if err != nil {
		return res, err
	}

	// 1. What is on the disk now: the watcher may be behind.
	scopes := make([]string, len(list))
	copy(scopes, list)
	if err := w.scanPaths(ctx, scopes, func(rpcproto.Progress) {}, scanSpelled); err != nil {
		return res, err
	}
	if !p.AllowModified {
		var changed []string
		w.mu.RLock()
		for _, path := range list {
			switch w.localStateLocked(w.files[paths.PathKey(path)]) {
			case rpcproto.LocalModified, rpcproto.LocalDeleted:
				changed = append(changed, path)
			}
		}
		w.mu.RUnlock()
		if len(changed) > 0 {
			return res, rpcproto.NewError(rpcproto.CodeLocalChangesPresent, "В файлах есть несохранённые на сервере изменения").
				WithDetails(map[string]any{"paths": changed})
		}
	}

	c, userID, err := r.lockClient(ctx, w)
	if err != nil {
		return res, err
	}
	// 2–3. The server, then the cache and the attribute.
	if res, err = w.releaseLocks(ctx, c, list, p.ForceOthers); err != nil {
		return res, err
	}
	var keys []string
	// The paths that had no lock are included: their attribute may be stale.
	for _, path := range list {
		keys = append(keys, paths.PathKey(path))
	}
	w.applyReadOnly(keys, userID)
	r.changed(ctx, p.WorkspaceID, list, rpcproto.ReasonLocks)
	return res, nil
}

// releaseLocks releases the locks on the server and in the cache.
func (w *Workspace) releaseLocks(ctx context.Context, c *serverclient.Client, list []string, force bool) (api.ReleaseLocksResponse, error) {
	res := api.ReleaseLocksResponse{Released: api.List[string]{}, NotOwned: api.List[string]{}}
	w.lockMu.Lock() // no reload of the locks in between
	defer w.lockMu.Unlock()
	if err := c.JSON(ctx, serverclient.Request{
		Method: http.MethodPost, Path: "/api/v1/repos/" + url.PathEscape(w.Meta().Repo) + "/locks/release",
		Body: api.ReleaseLocksRequest{Paths: list, Force: force}, Idempotent: true,
	}, &res); err != nil {
		return res, err
	}
	w.dropLocks(res.Released)
	return res, nil
}

// lockClient is the connection and the user of the server of the working copy.
func (r *Registry) lockClient(ctx context.Context, w *Workspace) (*serverclient.Client, int64, error) {
	server := w.Meta().ServerURL
	userID, err := r.currentUser(ctx, server)
	if err != nil {
		return nil, 0, err
	}
	c, err := r.o.Servers.Client(ctx, server)
	if err != nil {
		return nil, 0, err
	}
	if !c.Authenticated() {
		return nil, 0, rpcproto.NewError(rpcproto.CodeAuthRequired, "Войдите на сервер "+server)
	}
	return c, userID, nil
}
