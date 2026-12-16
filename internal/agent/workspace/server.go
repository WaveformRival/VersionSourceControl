package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"

	"avcs/internal/agent/serverclient"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// staleSet says which parts of what the server knows have to be read again.
type staleSet uint8

const (
	staleRepo  staleSet = 1 << iota // the settings and the access
	staleHead                       // the head table (04 §9.3)
	staleLocks                      // the locks of the repository

	staleAll = staleRepo | staleHead | staleLocks
)

// ServerConnected reads what is still outdated: everything after the start
// (04 §3.2 step 5), or what could not be read while the server was away.
func (r *Registry) ServerConnected(ctx context.Context, serverURL string) {
	for _, t := range r.ofServer(serverURL) {
		r.update(ctx, t, 0)
	}
}

// ServerResync reads everything again: events were lost (04 §9.1).
func (r *Registry) ServerResync(ctx context.Context, serverURL string) {
	for _, t := range r.ofServer(serverURL) {
		r.update(ctx, t, staleAll)
	}
}

// WorkspaceIDs lists the working copies of the server, for X-AVCS-Workspaces.
func (r *Registry) WorkspaceIDs(serverURL string) []string {
	var ids []string
	for _, t := range r.ofServer(serverURL) {
		ids = append(ids, t.id)
	}
	sort.Strings(ids)
	return ids
}

// ServerEvents handles what the server reports (04 §9.2). Events that arrived
// together lead to one reload of each part.
func (r *Registry) ServerEvents(ctx context.Context, serverURL string, events []api.Event) {
	targets := r.ofServer(serverURL)
	if len(targets) == 0 {
		return
	}
	var userID int64
	if srv, err := r.o.Store.Server(ctx, serverURL); err != nil {
		r.o.Options.Logger.Warn("read the server", "server", serverURL, "error", err)
	} else if srv.User != nil {
		userID = srv.User.ID
	}
	for _, t := range targets {
		var need staleSet
		var lockPaths []string
		meta := t.w.Meta()
		for _, ev := range events {
			if ev.Repo != meta.Repo {
				continue
			}
			n, locked, err := r.event(t, meta, userID, ev)
			if err != nil {
				r.o.Options.Logger.Warn("handle an event", "type", ev.Type, "id", ev.ID, "error", err)
				continue
			}
			need |= n
			lockPaths = append(lockPaths, locked...)
		}
		if need == 0 {
			continue
		}
		slices.Sort(lockPaths)
		r.update(ctx, t, need, slices.Compact(lockPaths)...)
	}
}

type target struct {
	id, name string
	w        *Workspace
}

func (r *Registry) ofServer(serverURL string) []target {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []target
	for id, it := range r.items {
		if it.ws != nil && it.row.ServerURL == serverURL {
			out = append(out, target{id: id, name: it.row.Name, w: it.ws})
		}
	}
	return out
}

// event tells what one event of the repository makes outdated, and the paths of
// a change of locks; it sends the notifications.
func (r *Registry) event(t target, meta Meta, userID int64, ev api.Event) (staleSet, []string, error) {
	notify := func(kind, title, text string) {
		r.publish(t.id, rpcproto.EventNotification, rpcproto.Notification{Kind: kind, Title: title, Text: text, WorkspaceID: t.id})
	}
	switch ev.Type {
	case api.EventCommitCreated:
		var d api.CommitCreatedData
		if err := ev.DecodeData(&d); err != nil {
			return 0, nil, err
		}
		if d.Branch != meta.Branch || meta.HeadCommit != nil && d.CommitID <= *meta.HeadCommit {
			return 0, nil, nil
		}
		if d.Author.ID != userID {
			notify(rpcproto.NotifyCommit, "Новый коммит в «"+t.name+"»", d.Author.DisplayName+": "+d.Message)
		}
		return staleHead, nil, nil
	case api.EventLocksAcquired:
		var d api.LocksAcquiredData
		if err := ev.DecodeData(&d); err != nil {
			return 0, nil, err
		}
		return staleLocks, d.Paths, nil
	case api.EventLocksReleased:
		var d api.LocksReleasedData
		if err := ev.DecodeData(&d); err != nil {
			return 0, nil, err
		}
		if d.ForcedBy != nil && d.Owner.ID == userID && d.ForcedBy.ID != userID {
			text := d.ForcedBy.DisplayName + " снял(а) вашу блокировку: " + strconv.Itoa(len(d.Paths)) + " файл(ов)"
			if len(d.Paths) == 1 {
				text = d.ForcedBy.DisplayName + " снял(а) вашу блокировку файла " + d.Paths[0]
			}
			notify(rpcproto.NotifyLockForced, "Блокировка снята", text)
		}
		return staleLocks, d.Paths, nil
	case api.EventRepoUpdated, api.EventRepoAccessChanged:
		return staleRepo, nil, nil
	case api.EventBranchDeleted:
		var d api.BranchDeletedData
		if err := ev.DecodeData(&d); err != nil {
			return 0, nil, err
		}
		if d.Branch == meta.Branch {
			notify(rpcproto.NotifyBranchDeleted, "Ветка удалена",
				"Ветка «"+d.Branch+"» рабочей копии «"+t.name+"» удалена на сервере. Закоммитить в неё не получится.")
		}
	}
	return 0, nil, nil // the subscribers get every event as server_event
}

func (r *Registry) publish(id, event string, data any) {
	if r.o.Events != nil {
		r.o.Events.Publish(id, event, data)
	}
}

// update marks parts of the working copy as outdated and reads all that are.
// What cannot be read stays marked for the next time.
func (r *Registry) update(ctx context.Context, t target, need staleSet, lockPaths ...string) {
	w := t.w
	w.mu.Lock()
	w.stale |= need
	need = w.stale
	closed := w.closed
	w.mu.Unlock()
	if closed || r.o.Servers == nil {
		return
	}
	log := r.o.Options.Logger.With("workspace", t.id)
	meta := w.Meta()
	c, err := r.o.Servers.Client(ctx, meta.ServerURL)
	if err != nil {
		log.Warn("connect to the server", "error", err)
		return
	}
	if !c.Authenticated() {
		return
	}
	r.recoverPending(ctx, t, c)
	if need == 0 {
		return
	}
	done := func(part staleSet) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.stale &^= part
	}
	changed := func(reason string, list []string) { r.changed(ctx, t.id, list, reason) }
	repoPath := "/api/v1/repos/" + url.PathEscape(meta.Repo)

	var relocked []string
	// The read-only rule (04 §7) is applied when the locks are known.
	defer func() { r.applyReadOnly(ctx, w, relocked) }()
	if need&staleRepo != 0 {
		var repo api.Repo
		err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: repoPath}, &repo)
		switch {
		case rpcproto.IsCode(err, string(apierr.NotFound)) || rpcproto.IsCode(err, string(apierr.Forbidden)):
			w.setNoAccess(true)
			done(staleAll) // nothing more can be read until the access changes
			changed(rpcproto.ReasonServer, nil)
			return
		case err != nil:
			log.Warn("read the repository", "error", err)
			return
		}
		w.SetRepo(repo)
		w.setNoAccess(false)
		done(staleRepo)
		changed(rpcproto.ReasonServer, nil)
	}
	if need&staleHead != 0 {
		moved, err := w.updateHead(ctx, c, repoPath)
		if err != nil {
			log.Warn("update the head", "error", err)
			return
		}
		done(staleHead)
		if moved {
			changed(rpcproto.ReasonServer, nil)
		}
	}
	if need&staleLocks != 0 {
		var err error
		if relocked, err = w.reloadLocks(ctx, c, repoPath); err != nil {
			log.Warn("read the locks", "error", err)
			return
		}
		done(staleLocks)
		if len(lockPaths) == 0 {
			lockPaths = nil // all of them
		}
		changed(rpcproto.ReasonLocks, lockPaths)
	}
}

// reloadLocks reads all locks of the repository into the cache and returns the
// keys of the files whose lock changed.
func (w *Workspace) reloadLocks(ctx context.Context, c *serverclient.Client, repoPath string) ([]string, error) {
	w.lockMu.Lock() // an answer read before locks.acquire must not replace its result
	defer w.lockMu.Unlock()
	var res api.LocksResponse
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: repoPath + "/locks"}, &res); err != nil {
		return nil, err
	}
	return w.SetLocks(res.Locks), nil
}

func (w *Workspace) setNoAccess(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.noAccess = on
}

// updateHead brings the head table to the head of the branch (04 §9.3) and
// tells whether it moved.
func (w *Workspace) updateHead(ctx context.Context, c *serverclient.Client, repoPath string) (bool, error) {
	w.headMu.Lock()
	defer w.headMu.Unlock()
	meta := w.Meta()
	var branches struct {
		Branches []api.Branch `json:"branches"`
	}
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: repoPath + "/branches"}, &branches); err != nil {
		return false, err
	}
	i := slices.IndexFunc(branches.Branches, func(b api.Branch) bool { return b.Name == meta.Branch })
	if i < 0 {
		return false, nil // deleted: the head stays as it was (04 §9.2)
	}
	head := branches.Branches[i].HeadCommitID
	switch cur := meta.HeadCommit; {
	case cur != nil && head == *cur:
		return false, nil
	case cur != nil && head > *cur:
		if err := w.applyDiff(ctx, c, repoPath, *cur, head); err != nil {
			return false, err
		}
	default:
		if cur != nil {
			w.o.Logger.Warn("the head of the server went back, the snapshot is read again",
				"root", w.root, "had", *cur, "head", head)
		}
		if err := w.loadSnapshot(ctx, c, repoPath, head); err != nil {
			return false, err
		}
	}
	if w.isClosed() {
		return false, nil
	}
	return true, w.Flush(ctx)
}

// readNDJSON reads the header line and then every entry of an answer.
func readNDJSON[H, E any](r io.Reader, header *H, add func(E) error) error {
	dec := json.NewDecoder(bufio.NewReaderSize(r, 64<<10))
	if err := dec.Decode(header); err != nil {
		return fmt.Errorf("read the header: %w", err)
	}
	for {
		var e E
		if err := dec.Decode(&e); err == io.EOF { //nolint:errorlint // the decoder returns it unwrapped
			return nil
		} else if err != nil {
			return fmt.Errorf("read an entry: %w", err)
		}
		if err := add(e); err != nil {
			return err
		}
	}
}

// snapshot reads the files of a commit, by PathKey.
func (w *Workspace) snapshot(ctx context.Context, c *serverclient.Client, repoPath string, commit int64) (map[string]*HeadRec, error) {
	entries := map[string]*HeadRec{}
	err := c.Stream(ctx, serverclient.Request{
		Method: http.MethodGet, Path: repoPath + "/snapshot",
		Query: url.Values{"commit": {strconv.FormatInt(commit, 10)}},
	}, func(r io.Reader) error {
		clear(entries)
		var header struct{}
		return readNDJSON(r, &header, func(e api.SnapshotEntry) error {
			if err := paths.Validate(e.Path); err != nil {
				return fmt.Errorf("a path of the server: %w", err)
			}
			entries[paths.PathKey(e.Path)] = &HeadRec{Path: e.Path, Blob: e.Blob, Size: e.Size, Commit: e.Commit}
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("read the snapshot %d: %w", commit, err)
	}
	return entries, nil
}

func (w *Workspace) loadSnapshot(ctx context.Context, c *serverclient.Client, repoPath string, commit int64) error {
	entries, err := w.snapshot(ctx, c, repoPath, commit)
	if err != nil {
		return err
	}
	w.Update(func(tx *Tx) {
		tx.ResetHead()
		for _, e := range entries {
			tx.PutHead(*e)
			w.healHead(tx, e.Path)
		}
		tx.SetHeadCommit(&commit)
	})
	return nil
}

func (w *Workspace) applyDiff(ctx context.Context, c *serverclient.Client, repoPath string, from, to int64) error {
	var entries []api.DiffEntry
	err := c.Stream(ctx, serverclient.Request{
		Method: http.MethodGet, Path: repoPath + "/diff",
		Query: url.Values{"from": {strconv.FormatInt(from, 10)}, "to": {strconv.FormatInt(to, 10)}},
	}, func(r io.Reader) error {
		entries = entries[:0]
		var header api.DiffHeader
		return readNDJSON(r, &header, func(e api.DiffEntry) error {
			if err := paths.Validate(e.Path); err != nil {
				return fmt.Errorf("a path of the server: %w", err)
			}
			if e.Action != api.ActionDelete && e.NewBlob == nil {
				return fmt.Errorf("no blob of %s", e.Path)
			}
			entries = append(entries, e)
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("read the changes %d..%d: %w", from, to, err)
	}
	w.Update(func(tx *Tx) {
		// The deletions first: a rename of the case only has one key for both.
		for _, e := range entries {
			if e.Action == api.ActionDelete {
				tx.DeleteHead(e.Path)
			}
		}
		for _, e := range entries {
			if e.Action != api.ActionDelete {
				tx.PutHead(HeadRec{Path: e.Path, Blob: *e.NewBlob, Size: e.Size, Commit: e.Commit})
				w.healHead(tx, e.Path)
			}
		}
		tx.SetHeadCommit(&to)
	})
	return nil
}

// healHead applies heal to the record of a new head entry; inside Update.
func (w *Workspace) healHead(tx *Tx, path string) {
	cur, ok := tx.File(path)
	if !ok {
		return
	}
	rec := cur
	w.heal(paths.PathKey(path), &rec)
	if !sameRec(cur, rec) {
		tx.PutFile(rec)
	}
}

// applyReadOnly brings the attributes in step after a change of the settings
// or of the locks (04 §7): all files when the settings differ from those of
// the last pass, else those whose locks changed.
func (r *Registry) applyReadOnly(ctx context.Context, w *Workspace, relocked []string) {
	w.mu.Lock()
	// Without the settings of the server nothing is known about what to protect.
	if w.closed || w.noAccess || w.repo.Name == "" || w.stale&(staleRepo|staleLocks) != 0 {
		w.mu.Unlock()
		return // the pass waits until both are read
	}
	s := w.repo.Settings
	all := !w.roKnown || w.roSettings.EnforceReadonly != s.EnforceReadonly ||
		!slices.Equal(w.roSettings.LockablePatterns, s.LockablePatterns)
	w.roKnown, w.roSettings = true, s
	server := w.meta.ServerURL
	w.mu.Unlock()
	if !all && len(relocked) == 0 {
		return
	}
	userID, err := r.currentUser(ctx, server)
	if err != nil {
		w.o.Logger.Warn("read the server", "server", server, "error", err)
		return
	}
	if all {
		relocked = nil
	}
	w.applyReadOnly(relocked, userID)
}
