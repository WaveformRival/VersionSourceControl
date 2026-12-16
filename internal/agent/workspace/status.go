package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sort"
	"strings"

	"avcs/internal/agent/store"
	"avcs/pkg/api"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// localStateLocked is the table of 04 §5.1, from the top down. f is nil for a
// file that only the head has; mu is held.
func (w *Workspace) localStateLocked(f *FileRec) rpcproto.LocalState {
	switch {
	case f == nil:
		return rpcproto.LocalAbsent
	case f.Conflict != nil:
		return rpcproto.LocalConflicted
	case f.HaveBlob == nil:
		switch {
		case f.DiskSize == nil:
			return rpcproto.LocalAbsent
		case w.ignoreM.Ignored(f.Path, false):
			return rpcproto.LocalIgnored
		case f.Excluded:
			return rpcproto.LocalExcluded
		}
		return rpcproto.LocalAdded
	case f.DiskSize == nil:
		return rpcproto.LocalDeleted
	case f.DiskBlob != nil && *f.DiskBlob == *f.HaveBlob:
		return rpcproto.LocalUnchanged
	}
	return rpcproto.LocalModified
}

// remoteState is the table of 04 §5.2, from the top down.
func remoteState(headKnown bool, have *hash.Hash, h *HeadRec) rpcproto.RemoteState {
	switch {
	case !headKnown:
		return rpcproto.RemoteUnknown
	case h == nil && have == nil:
		return rpcproto.RemoteNone
	case have == nil:
		return rpcproto.RemoteNewOnServer
	case h == nil:
		return rpcproto.RemoteDeletedOnServer
	case h.Blob == *have:
		return rpcproto.RemoteCurrent
	}
	return rpcproto.RemoteOutdated
}

// entry is one path of the model with its two states; mu is held while it is used.
type entry struct {
	key    string
	f      *FileRec // nil: only in the head
	h      *HeadRec // nil: not in the head
	local  rpcproto.LocalState
	remote rpcproto.RemoteState
}

func (w *Workspace) entryLocked(key string) entry {
	e := entry{key: key, f: w.files[key], h: w.head[key]}
	var have *hash.Hash
	if e.f != nil {
		have = e.f.HaveBlob
	}
	e.local = w.localStateLocked(e.f)
	e.remote = remoteState(w.meta.HeadCommit != nil, have, e.h)
	return e
}

func (e entry) path() string {
	if e.f != nil {
		return e.f.Path
	}
	return e.h.Path
}

// eachLocked calls fn for every path of the head and of the records; mu is held.
func (w *Workspace) eachLocked(fn func(key string)) {
	for key := range w.files {
		fn(key)
	}
	for key := range w.head {
		if w.files[key] == nil {
			fn(key)
		}
	}
}

// interesting is what only_interesting keeps (04 §12).
func (w *Workspace) interesting(e entry) bool {
	if e.local != rpcproto.LocalUnchanged && e.local != rpcproto.LocalIgnored {
		return true
	}
	if e.remote != rpcproto.RemoteCurrent && e.remote != rpcproto.RemoteNone {
		return true
	}
	_, locked := w.locks[e.key]
	return locked
}

// statusLocked builds the FileStatus of an entry (04 §5.3); mu is held.
// userID is the current user of the server (0: nobody).
func (w *Workspace) statusLocked(e entry, userID int64) rpcproto.FileStatus {
	path := e.path()
	s := rpcproto.FileStatus{
		Path: path, AbsPath: paths.ToOS(w.root, path), Local: e.local, Remote: e.remote,
		Lockable: w.lockM.Match(path), Text: w.textM.Match(path), OFPA: ofpa(path),
	}
	if f := e.f; f != nil {
		s.Tracked = f.HaveBlob != nil
		if s.Tracked {
			s.HaveCommit, s.Size = ptrTo(f.HaveCommit), f.HaveSize
		}
		if f.Conflict != nil {
			c := *f.Conflict
			s.Conflict = &c
		}
	}
	if e.h != nil {
		s.HeadCommit, s.Size = ptrTo(e.h.Commit), e.h.Size
	}
	if e.f != nil && e.f.DiskSize != nil {
		s.Size = *e.f.DiskSize
	}
	if l, ok := w.locks[e.key]; ok {
		s.Lock = &rpcproto.FileLock{
			OwnerLogin: l.Owner.Login, OwnerName: l.Owner.DisplayName, IsMine: userID != 0 && l.Owner.ID == userID,
			WorkspaceID: l.WorkspaceID, HostName: l.HostName, Since: l.CreatedAt,
		}
	}
	// The rule of 04 §7, from the model: the disk is not asked for the attribute.
	s.Readonly = w.repo.Settings.EnforceReadonly && s.Tracked && s.Lockable &&
		e.local == rpcproto.LocalUnchanged && (s.Lock == nil || !s.Lock.IsMine)
	return s
}

func ptrTo[T any](v T) *T { return &v }

// ofpa recognizes the files of One File Per Actor (04 §5.4):
// Content/__ExternalActors__/<level>/<X>/<YY>/<name>.
func ofpa(path string) *rpcproto.OFPA {
	segs := strings.Split(path, "/")
	n := len(segs)
	if n < 6 || !strings.EqualFold(segs[0], "Content") ||
		!strings.EqualFold(segs[1], "__ExternalActors__") && !strings.EqualFold(segs[1], "__ExternalObjects__") {
		return nil
	}
	for _, s := range segs[n-3 : n-1] {
		if l := len([]rune(s)); l < 1 || l > 2 {
			return nil
		}
	}
	return &rpcproto.OFPA{Level: "/Game/" + strings.Join(segs[2:n-3], "/")}
}

// statusQuery is status.get with the paths in the form of the repository.
type statusQuery struct {
	rels            []string // "" is the root
	recursive       bool
	onlyInteresting bool
	userID          int64
}

// status collects the files of the query. A path of the model is a file; any
// other one is taken as a folder, and as a new file when the disk has one that
// is not in the model yet.
func (w *Workspace) status(q statusQuery) []rpcproto.FileStatus {
	// The disk is asked, without the lock, only about what the model does not know.
	var unknown []string
	w.mu.RLock()
	for _, rel := range q.rels {
		if key := paths.PathKey(rel); rel != "" && w.files[key] == nil && w.head[key] == nil {
			unknown = append(unknown, rel)
		}
	}
	w.mu.RUnlock()
	onDisk := map[string]rpcproto.FileStatus{}
	for _, rel := range unknown {
		if s, ok := w.unscanned(diskSpelling(w.root, rel), q.userID); ok {
			onDisk[paths.PathKey(rel)] = s
		}
	}

	w.mu.RLock()
	defer w.mu.RUnlock()
	out := []rpcproto.FileStatus{}
	seen := map[string]bool{}
	add := func(e entry, explicit bool) {
		if seen[e.key] || e.local == rpcproto.LocalIgnored && !explicit && !q.onlyInteresting {
			return
		}
		if q.onlyInteresting && !w.interesting(e) {
			return
		}
		seen[e.key] = true
		out = append(out, w.statusLocked(e, q.userID))
	}
	folders := scopeSet{}
	for _, rel := range q.rels {
		key := paths.PathKey(rel)
		switch {
		case rel != "" && (w.files[key] != nil || w.head[key] != nil):
			add(w.entryLocked(key), true)
		default:
			folders[key] = struct{}{}
			if s, ok := onDisk[key]; ok && (!q.onlyInteresting || s.Local != rpcproto.LocalIgnored) {
				seen[key] = true
				out = append(out, s)
			}
		}
	}
	if len(folders) > 0 {
		below := func(key string) bool {
			if q.recursive {
				return folders.covers(key)
			}
			_, ok := folders[key[:max(strings.LastIndexByte(key, '/'), 0)]]
			return ok
		}
		w.eachLocked(func(key string) {
			if below(key) {
				add(w.entryLocked(key), false)
			}
		})
	}
	sortStatuses(out)
	return out
}

func sortStatuses(list []rpcproto.FileStatus) {
	sort.Slice(list, func(i, j int) bool { return paths.PathKey(list[i].Path) < paths.PathKey(list[j].Path) })
}

// unscanned describes a file that is on disk and not in the model: it is
// ignored, or so new that no scan has met it.
func (w *Workspace) unscanned(rel string, userID int64) (rpcproto.FileStatus, bool) {
	var none rpcproto.FileStatus
	info, err := os.Lstat(paths.ToOS(w.root, rel))
	if err != nil || !info.Mode().IsRegular() || viaLink(w.root, rel) {
		return none, false
	}
	key := paths.PathKey(rel)
	if first, _, _ := strings.Cut(key, "/"); first == serviceKey {
		return none, false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	size := info.Size()
	f := &FileRec{Path: rel, DiskSize: &size}
	e := entry{key: key, f: f, local: w.localStateLocked(f), remote: remoteState(w.meta.HeadCommit != nil, nil, nil)}
	return w.statusLocked(e, userID), true
}

// dirs are the immediate subfolders of a folder: of the head, of the records
// and of the disk, without the ignored ones and .avcs (04 §12).
func (w *Workspace) dirs(dir string) []rpcproto.Dir {
	found := map[string]rpcproto.Dir{}
	prefix := ""
	if dir != "" {
		prefix = paths.PathKey(dir) + "/"
	}
	depth := strings.Count(prefix, "/")
	add := func(path string) {
		segs := strings.Split(path, "/")
		if len(segs) <= depth {
			return
		}
		p := strings.Join(segs[:depth+1], "/")
		if key := paths.PathKey(p); key != serviceKey {
			if _, ok := found[key]; !ok {
				found[key] = rpcproto.Dir{Path: p, Name: segs[depth]}
			}
		}
	}

	w.mu.RLock()
	// A folder of a known file is shown even when it is ignored: the file is versioned.
	w.eachLocked(func(key string) {
		if !strings.HasPrefix(key, prefix) || !strings.Contains(key[len(prefix):], "/") {
			return
		}
		e := w.entryLocked(key)
		if e.local != rpcproto.LocalIgnored {
			add(e.path())
		}
	})
	w.mu.RUnlock()

	rel := diskSpelling(w.root, dir)
	if rel == "" || !viaLink(w.root, rel) {
		entries, err := os.ReadDir(paths.ToOS(w.root, rel))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			w.o.Logger.Warn("list a folder", "path", rel, "error", err)
		}
		for _, d := range entries {
			if !d.IsDir() || d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
				continue
			}
			p := d.Name()
			if rel != "" {
				p = rel + "/" + p
			}
			if paths.Validate(p) == nil && !w.Ignored(p, true) {
				add(p)
			}
		}
	}

	out := make([]rpcproto.Dir, 0, len(found))
	for _, d := range found {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return paths.PathKey(out[i].Name) < paths.PathKey(out[j].Name) })
	return out
}

// changes are the local changes, the excluded files and the conflicts (changes.list).
func (w *Workspace) changes(userID int64) rpcproto.ChangesResult {
	w.mu.RLock()
	defer w.mu.RUnlock()
	res := rpcproto.ChangesResult{
		Changes: api.List[rpcproto.FileStatus]{}, Excluded: api.List[rpcproto.FileStatus]{}, Conflicts: api.List[rpcproto.FileStatus]{},
	}
	for key := range w.files { // a file that only the head has is no change
		e := w.entryLocked(key)
		switch e.local {
		case rpcproto.LocalModified, rpcproto.LocalAdded, rpcproto.LocalDeleted:
			res.Changes = append(res.Changes, w.statusLocked(e, userID))
		case rpcproto.LocalExcluded:
			res.Excluded = append(res.Excluded, w.statusLocked(e, userID))
		case rpcproto.LocalConflicted:
			res.Conflicts = append(res.Conflicts, w.statusLocked(e, userID))
		}
	}
	sortStatuses(res.Changes)
	sortStatuses(res.Excluded)
	sortStatuses(res.Conflicts)
	return res
}

// incoming is what sync would apply (incoming.list): the paths whose remote
// state is outdated, new_on_server or deleted_on_server.
func (w *Workspace) incoming() rpcproto.IncomingResult {
	w.mu.RLock()
	defer w.mu.RUnlock()
	res := rpcproto.IncomingResult{HeadCommit: w.meta.HeadCommit, Items: api.List[rpcproto.IncomingItem]{}}
	w.eachLocked(func(key string) {
		e := w.entryLocked(key)
		item := rpcproto.IncomingItem{}
		switch e.remote {
		case rpcproto.RemoteOutdated:
			item.Action = api.ActionModify
		case rpcproto.RemoteNewOnServer:
			item.Action = api.ActionAdd
		case rpcproto.RemoteDeletedOnServer:
			item.Action = api.ActionDelete
		default:
			return
		}
		item.Path, item.Conflict = e.path(), syncWouldConflict(e)
		if e.h != nil {
			item.Size, item.CommitID = e.h.Size, e.h.Commit
		} else {
			// The head does not know which commit deleted it: the one it is current to.
			item.CommitID = *w.meta.HeadCommit
		}
		res.Items = append(res.Items, item)
	})
	sort.Slice(res.Items, func(i, j int) bool { return paths.PathKey(res.Items[i].Path) < paths.PathKey(res.Items[j].Path) })
	return res
}

// syncWouldConflict follows the table of 04 §6.2 for a path whose target
// differs from what was received.
func syncWouldConflict(e entry) bool {
	sameAsTarget := e.h != nil && e.f != nil && e.f.DiskBlob != nil && *e.f.DiskBlob == e.h.Blob
	switch e.local {
	case rpcproto.LocalConflicted:
		return true
	case rpcproto.LocalModified:
		return !sameAsTarget
	case rpcproto.LocalDeleted:
		return e.h != nil
	case rpcproto.LocalAdded, rpcproto.LocalExcluded, rpcproto.LocalIgnored:
		return !sameAsTarget
	}
	return false
}

// currentUser is the id of the user of the server of the working copy; 0: nobody.
func (r *Registry) currentUser(ctx context.Context, serverURL string) (int64, error) {
	srv, err := r.o.Store.Server(ctx, serverURL)
	if err != nil && !errors.Is(err, store.ErrServerNotFound) {
		return 0, err
	}
	if srv.User == nil {
		return 0, nil
	}
	return srv.User.ID, nil
}

// Status answers status.get. The history of include_history needs the server:
// without it the statuses come without history (04 §8.4).
func (r *Registry) Status(ctx context.Context, p rpcproto.StatusParams) (rpcproto.StatusResult, error) {
	var res rpcproto.StatusResult
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	q := statusQuery{recursive: p.Recursive == nil || *p.Recursive, onlyInteresting: p.OnlyInteresting}
	if q.userID, err = r.currentUser(ctx, w.Meta().ServerURL); err != nil {
		return res, err
	}
	for _, path := range p.Paths {
		rel, err := w.repoPath(path)
		if err != nil {
			return res, err
		}
		q.rels = append(q.rels, rel)
	}
	if len(q.rels) == 0 {
		q.rels = []string{""}
	}
	res.Files = w.status(q)
	if !q.recursive && len(q.rels) == 1 && w.isFolder(q.rels[0]) {
		res.Dirs = w.dirs(q.rels[0])
	}
	if p.IncludeHistory {
		if res.History, err = r.revisions(ctx, w, res.Files, p.HistoryLimit); err != nil {
			r.o.Options.Logger.Warn("read the history", "workspace", p.WorkspaceID, "error", err)
		}
	}
	return res, nil
}

// isFolder reports whether the path names a folder: of the model or of the disk.
func (w *Workspace) isFolder(rel string) bool {
	if rel == "" {
		return true
	}
	if info, err := os.Stat(paths.ToOS(w.root, rel)); err == nil {
		return info.IsDir()
	}
	prefix := paths.PathKey(rel) + "/"
	w.mu.RLock()
	defer w.mu.RUnlock()
	for key := range w.files {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	for key := range w.head {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// Changes answers changes.list.
func (r *Registry) Changes(ctx context.Context, id string) (rpcproto.ChangesResult, error) {
	w, err := r.Get(id)
	if err != nil {
		return rpcproto.ChangesResult{}, err
	}
	userID, err := r.currentUser(ctx, w.Meta().ServerURL)
	if err != nil {
		return rpcproto.ChangesResult{}, err
	}
	return w.changes(userID), nil
}

// Incoming answers incoming.list.
func (r *Registry) Incoming(id string) (rpcproto.IncomingResult, error) {
	w, err := r.Get(id)
	if err != nil {
		return rpcproto.IncomingResult{}, err
	}
	return w.incoming(), nil
}
