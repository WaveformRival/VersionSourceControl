package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/testhooks"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

const maxMessage = 10_000

// commitPlan is what the paths of a commit hold.
type commitPlan struct {
	changes []api.CommitChange // sorted by path
	// The paths that stop the commit.
	conflicted, outdated, locked, tooLarge, unread []string
	// myLocks are the locked paths of the scope that may be released.
	myLocks []string
}

// Commit sends the changes of the paths to the server (commit.create, 04 §6.3).
func (r *Registry) Commit(ctx context.Context, p rpcproto.CommitParams, opID string, progress func(rpcproto.Progress)) (rpcproto.CommitResult, error) {
	res := rpcproto.CommitResult{ReleasedLocks: api.List[string]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	release, err := w.Begin(rpcproto.MethodCommitCreate, opID)
	if err != nil {
		return res, err
	}
	defer release()
	if progress == nil {
		progress = func(rpcproto.Progress) {}
	}
	if strings.TrimSpace(p.Message) == "" || utf8.RuneCountInString(p.Message) > maxMessage {
		return res, rpcproto.NewError(rpcproto.CodeInvalidParams, "message: от 1 до 10 000 символов")
	}
	if len(p.Paths) == 0 {
		return res, rpcproto.NewError(rpcproto.CodeInvalidParams, "paths: не указано, что коммитить")
	}
	var scopes []string
	for _, one := range p.Paths {
		rel, err := w.repoPath(one)
		if err != nil {
			return res, err
		}
		scopes = append(scopes, diskSpelling(w.root, rel))
	}
	keep := map[string]bool{}
	keepPaths := api.List[string]{}
	for _, one := range p.KeepLocks {
		rel, err := w.repoPath(one)
		if err != nil {
			return res, err
		}
		keep[paths.PathKey(rel)] = true
		keepPaths = append(keepPaths, rel)
	}

	meta := w.Meta()
	userID, err := r.currentUser(ctx, meta.ServerURL)
	if err != nil {
		return res, err
	}
	c, err := r.o.Servers.Client(ctx, meta.ServerURL)
	if err != nil {
		return res, err
	}
	if !c.Authenticated() {
		return res, rpcproto.NewError(rpcproto.CodeAuthRequired, "Войдите на сервер "+meta.ServerURL)
	}
	repoPath := "/api/v1/repos/" + url.PathEscape(meta.Repo)
	// A commit whose outcome is unknown is settled first.
	if err := r.settlePending(ctx, p.WorkspaceID, w, c); err != nil {
		return res, err
	}

	// 1–2. What is on the disk now.
	if err := w.scanPaths(ctx, scopes, progress, scanSpelled); err != nil {
		return res, err
	}
	plan := w.planCommit(scopes, keep, userID)
	refuse := func(code, message string, list []string) error {
		return rpcproto.NewError(code, message).WithDetails(map[string]any{"paths": list})
	}
	if len(plan.conflicted) > 0 {
		return res, refuse(rpcproto.CodeConflictsPresent, "Сначала разрешите конфликты", plan.conflicted)
	}

	// 3. Nothing changed: the locks of the paths are released.
	if len(plan.changes) == 0 && len(plan.unread) == 0 {
		if len(plan.myLocks) == 0 {
			return res, rpcproto.NewError(rpcproto.CodeNothingToCommit, "Нет изменений для коммита")
		}
		var out api.ReleaseLocksResponse
		if err := c.JSON(ctx, serverclient.Request{
			Method: http.MethodPost, Path: repoPath + "/locks/release", Idempotent: true,
			Body: api.ReleaseLocksRequest{Paths: plan.myLocks},
		}, &out); err != nil {
			return res, err
		}
		w.applyReadOnly(w.dropLocks(out.Released), userID)
		res.ReleasedLocks = append(res.ReleasedLocks, out.Released...)
		r.changed(ctx, p.WorkspaceID, out.Released, rpcproto.ReasonCommit)
		return res, nil
	}

	// 4. The checks, each with every path that fails it.
	switch {
	case len(plan.outdated) > 0:
		return res, refuse(string(apierr.OutOfDate), "Файлы на сервере изменились: сначала получите последние изменения", plan.outdated)
	case len(plan.locked) > 0:
		return res, refuse(string(apierr.LockedByOther), "Файлы заблокированы другим пользователем", plan.locked)
	case len(plan.tooLarge) > 0:
		return res, refuse(string(apierr.FileTooLarge), "Файлы больше допустимого размера", plan.tooLarge)
	case len(plan.unread) > 0:
		return res, refuse(rpcproto.CodeFileInUse, "Файлы заняты другой программой", plan.unread)
	}

	// 6. The content.
	settings, err := r.o.Store.Settings(ctx)
	if err != nil {
		settings = rpcproto.DefaultSettings()
	}
	var files []*upFile
	var at []int // the change of each file
	for i, ch := range plan.changes {
		if ch.NewBlob != nil {
			files = append(files, &upFile{path: ch.Path, abs: paths.ToOS(w.root, ch.Path), blob: *ch.NewBlob, size: ch.Size})
			at = append(at, i)
		}
	}
	up := &uploader{c: c, repoPath: repoPath, parallel: settings.TransferParallel, progress: progress}
	dedup, err := up.run(ctx, files)
	if err != nil {
		return res, err
	}
	res.UploadedBytes, res.DedupBytes = up.sentWire, dedup
	for n, f := range files {
		ch := &plan.changes[at[n]]
		if *ch.NewBlob != f.blob { // it changed after the scan
			blob := f.blob
			ch.NewBlob, ch.Size = &blob, f.size
			w.rehashed(ch.Path, blob, f.size)
		}
	}
	// 5. The renames, by what is really sent.
	detectMoves(plan.changes)

	// 7–8. The journal, then the commit.
	if err := ctx.Err(); err != nil {
		return res, err
	}
	progress(rpcproto.Progress{Stage: rpcproto.StageCommit, Message: "Создание коммита"})
	req := api.CreateCommitRequest{
		RequestID: uuid.NewString(), Branch: meta.Branch, WorkspaceID: meta.WorkspaceID, Message: p.Message,
		ReleaseLocks: true, KeepLocks: keepPaths, Changes: plan.changes,
	}
	data, err := json.Marshal(req)
	if err != nil {
		return res, fmt.Errorf("encode the commit: %w", err)
	}
	journal, err := w.addJournal(ctx, data)
	if err != nil {
		return res, err
	}
	out, err := r.post(ctx, p.WorkspaceID, w, c, journal, req)
	if err != nil {
		return res, err
	}
	res.Commit = &out.Commit
	res.ReleasedLocks = append(res.ReleasedLocks, out.ReleasedLocks...)
	return res, nil
}

// planCommit sorts out the paths of the scopes.
func (w *Workspace) planCommit(scopes []string, keep map[string]bool, userID int64) commitPlan {
	var p commitPlan
	in := newScopeSet(scopes)
	w.mu.RLock()
	defer w.mu.RUnlock()
	limit := w.repo.Settings.MaxFileSizeMB << 20
	w.eachLocked(func(key string) {
		if !in.covers(key) {
			return
		}
		e := w.entryLocked(key)
		var action api.ChangeAction
		switch e.local {
		case rpcproto.LocalConflicted:
			p.conflicted = append(p.conflicted, e.path())
			return
		case rpcproto.LocalAdded:
			action = api.ActionAdd
		case rpcproto.LocalModified:
			action = api.ActionModify
		case rpcproto.LocalDeleted:
			action = api.ActionDelete
		default:
			return
		}
		ch := api.CommitChange{Path: e.path(), Action: action}
		// An added file that the head has already would be refused by the server
		// after everything was uploaded.
		if e.remote != rpcproto.RemoteCurrent && e.remote != rpcproto.RemoteNone && e.remote != rpcproto.RemoteUnknown {
			p.outdated = append(p.outdated, ch.Path)
		}
		if l, ok := w.locks[key]; ok && l.Owner.ID != userID {
			p.locked = append(p.locked, ch.Path)
		}
		if action != api.ActionAdd {
			have := *e.f.HaveBlob
			ch.BaseBlob = &have
		}
		if action != api.ActionDelete {
			if e.f.DiskBlob == nil {
				p.unread = append(p.unread, ch.Path)
				return
			}
			blob := *e.f.DiskBlob
			ch.NewBlob, ch.Size = &blob, *e.f.DiskSize
			if limit > 0 && ch.Size > limit {
				p.tooLarge = append(p.tooLarge, ch.Path)
			}
		}
		p.changes = append(p.changes, ch)
	})
	for key, l := range w.locks {
		if userID != 0 && l.Owner.ID == userID && in.covers(key) && !keep[key] {
			p.myLocks = append(p.myLocks, l.Path)
		}
	}
	sort.Slice(p.changes, func(i, j int) bool { return p.changes[i].Path < p.changes[j].Path })
	for _, list := range [][]string{p.conflicted, p.outdated, p.locked, p.tooLarge, p.unread, p.myLocks} {
		sort.Strings(list)
	}
	return p
}

// detectMoves sets moved_from of an added file that has the content of a
// deleted one (04 §6.3 step 5): the only pair of that content, or else the
// only pair of that content and file name.
func detectMoves(changes []api.CommitChange) {
	type pair struct{ deleted, added []int }
	taken := map[string]bool{}
	match := func(group func(name string, blob hash.Hash) string) {
		groups := map[string]*pair{}
		at := func(k string) *pair {
			if groups[k] == nil {
				groups[k] = &pair{}
			}
			return groups[k]
		}
		for i, ch := range changes {
			switch {
			case ch.Action == api.ActionDelete && !taken[ch.Path]:
				p := at(group(ch.Path, *ch.BaseBlob))
				p.deleted = append(p.deleted, i)
			case ch.Action == api.ActionAdd && ch.MovedFrom == nil:
				p := at(group(ch.Path, *ch.NewBlob))
				p.added = append(p.added, i)
			}
		}
		for _, p := range groups {
			if len(p.deleted) == 1 && len(p.added) == 1 {
				from := changes[p.deleted[0]].Path
				changes[p.added[0]].MovedFrom = &from
				taken[from] = true
			}
		}
	}
	match(func(_ string, blob hash.Hash) string { return blob.String() })
	match(func(name string, blob hash.Hash) string { return blob.String() + "/" + paths.PathKey(path.Base(name)) })
}

// rehashed records the content a file turned out to have while it was uploaded.
func (w *Workspace) rehashed(path string, blob hash.Hash, size int64) {
	w.Update(func(tx *Tx) {
		if rec, ok := tx.File(path); ok {
			rec.DiskBlob, rec.DiskSize, rec.DiskRacy = &blob, &size, true
			tx.PutFile(rec)
		}
	})
}

// dropLocks removes released locks from the cache and returns their keys.
func (w *Workspace) dropLocks(list []string) []string {
	keys := make([]string, len(list))
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, p := range list {
		keys[i] = paths.PathKey(p)
		delete(w.locks, keys[i])
	}
	return keys
}

// post sends a journaled commit and records what came of it. When the outcome
// stays unknown (no answer, a failure of the server, no login) the journal
// keeps the commit, to be sent again with the same request_id.
func (r *Registry) post(ctx context.Context, id string, w *Workspace, c *serverclient.Client, journal int64,
	req api.CreateCommitRequest,
) (api.CreateCommitResponse, error) {
	var out api.CreateCommitResponse
	call := serverclient.Request{
		Method: http.MethodPost, Path: "/api/v1/repos/" + url.PathEscape(w.Meta().Repo) + "/commits",
		Body: req, Idempotent: true, Timeout: serverclient.CommitTimeout,
	}
	resp, err := c.Do(ctx, call)
	if err != nil {
		return out, err
	}
	if resp.Status != http.StatusOK && resp.Status != http.StatusCreated {
		answer := c.Error(call, resp)
		if resp.Status >= 400 && resp.Status < 500 && resp.Status != http.StatusUnauthorized {
			// Refused: the commit did not happen.
			w.Update(func(tx *Tx) { tx.DropJournal(journal) })
			if err := w.Flush(context.WithoutCancel(ctx)); err != nil {
				return out, err
			}
			if resp.Status == http.StatusConflict {
				// What refused it is not in the model yet.
				r.update(ctx, target{id: id, w: w}, staleHead|staleLocks)
			}
		}
		return out, answer
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return out, fmt.Errorf("decode the commit: %w", err)
	}
	if testhooks.AfterCommitPost != nil {
		if err := testhooks.AfterCommitPost(); err != nil {
			return out, err
		}
	}
	return out, r.applyCommit(context.WithoutCancel(ctx), id, w, journal, req, out)
}

// applyCommit records an accepted commit in one transaction (04 §6.3 step 9).
// The head_commit of the model stays: the event of the commit brings it, with
// what others committed, by a diff.
func (r *Registry) applyCommit(ctx context.Context, id string, w *Workspace, journal int64,
	req api.CreateCommitRequest, out api.CreateCommitResponse,
) error {
	commit := out.Commit.ID
	list := make([]string, 0, len(req.Changes))
	keys := make([]string, 0, len(req.Changes))
	// The deletions first: a rename of the case only has one key for both.
	changes := slices.Clone(req.Changes)
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].Action == api.ActionDelete && changes[j].Action != api.ActionDelete
	})
	w.headMu.Lock() // no update of the head in between
	w.Update(func(tx *Tx) {
		// An update that passed the commit knows better what the head holds.
		passed := w.meta.HeadCommit != nil && *w.meta.HeadCommit >= commit
		for _, ch := range changes {
			list = append(list, ch.Path)
			keys = append(keys, paths.PathKey(ch.Path))
			rec, ok := tx.File(ch.Path)
			// A later version may have been received since the commit was sent.
			newer := ok && rec.HaveBlob != nil && rec.HaveCommit > commit
			if ch.Action == api.ActionDelete {
				if !passed {
					tx.DeleteHead(ch.Path)
				}
				if ok && !newer {
					rec.HaveBlob, rec.HaveSize, rec.HaveCommit, rec.Conflict = nil, 0, 0, nil
					tx.PutFile(rec)
				}
				continue
			}
			if !passed {
				tx.PutHead(HeadRec{Path: ch.Path, Blob: *ch.NewBlob, Size: ch.Size, Commit: commit})
			}
			if !newer {
				blob := *ch.NewBlob
				rec.Path, rec.HaveBlob, rec.HaveSize, rec.HaveCommit, rec.Excluded = ch.Path, &blob, ch.Size, commit, false
				tx.PutFile(rec)
			}
		}
		tx.DropJournal(journal)
	})
	w.headMu.Unlock()
	if err := w.Flush(ctx); err != nil {
		return err
	}
	keys = append(keys, w.dropLocks(out.ReleasedLocks)...)
	userID, err := r.currentUser(ctx, w.Meta().ServerURL)
	if err != nil {
		return err
	}
	w.applyReadOnly(keys, userID)
	r.changed(ctx, id, list, rpcproto.ReasonCommit)
	return nil
}

// settlePending sends again a journaled commit whose outcome is unknown
// (04 §6.6). While it stays unknown no new commit goes, or the same changes
// could reach the server twice. When the server cannot be reached, wants a
// login or its certificate is not trusted, the error is returned as it is: the
// commit goes again when that passes. Any other failure is PENDING_COMMIT, out
// of which the user gets by commit.discard_pending. The caller holds the heavy
// operation.
func (r *Registry) settlePending(ctx context.Context, id string, w *Workspace, c *serverclient.Client) error {
	journal, data, ok, err := w.pendingJournal(ctx)
	if err != nil || !ok {
		return err
	}
	var req api.CreateCommitRequest
	if err := json.Unmarshal(data, &req); err != nil {
		r.o.Options.Logger.Warn("the journal of the commit cannot be read", "workspace", id, "error", err)
		return pendingCommit(api.CreateCommitRequest{}, "запись журнала повреждена")
	}
	if _, err := r.post(ctx, id, w, c, journal, req); err != nil {
		_, _, still, jerr := w.pendingJournal(ctx)
		switch {
		case jerr != nil || still && unsettled(ctx, err):
			return err
		case still:
			reason := "внутренняя ошибка агента, подробности в его журнале"
			var e *rpcproto.Error
			if errors.As(err, &e) {
				reason = e.Message
			}
			r.o.Options.Logger.Warn("the interrupted commit is not confirmed", "workspace", id, "error", err)
			return pendingCommit(req, reason)
		}
		r.o.Options.Logger.Warn("the interrupted commit was refused", "workspace", id, "error", err)
	}
	return nil
}

// unsettled reports whether a failure to send a journaled commit passes by
// itself: no connection, no login, a certificate to trust, a cancel.
func unsettled(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return true
	}
	switch rpcproto.CodeOf(err) {
	case rpcproto.CodeServerUnreachable, rpcproto.CodeAuthRequired, rpcproto.CodeCertUntrusted,
		rpcproto.CodeCertChanged, rpcproto.CodeCanceled:
		return true
	}
	return false
}

// pendingCommit is the PENDING_COMMIT of the journaled commit req.
func pendingCommit(req api.CreateCommitRequest, reason string) error {
	list := api.List[string]{}
	seen := map[string]bool{}
	for _, ch := range req.Changes {
		if !seen[ch.Path] {
			seen[ch.Path] = true
			list = append(list, ch.Path)
		}
	}
	return rpcproto.NewError(rpcproto.CodePendingCommit, "Предыдущий коммит не подтверждён сервером ("+reason+
		"). Новый коммит не отправлен. Откройте AVCS Desktop, чтобы повторить или забыть неподтверждённый коммит").
		WithDetails(map[string]any{"message": req.Message, "paths": list, "reason": reason})
}

// DiscardPending forgets the journaled commit whose outcome is unknown, as the
// user decides (commit.discard_pending, 04 §6.6). The files and the model stay:
// the changes go with a new commit, and if the server took the commit after
// all, its event brings it as incoming and the scan takes the files as
// received (§4.1 step 6).
func (r *Registry) DiscardPending(ctx context.Context, p rpcproto.WorkspaceIDParams) (rpcproto.DiscardPendingResult, error) {
	var res rpcproto.DiscardPendingResult
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	release, err := w.Begin(rpcproto.MethodCommitDiscardPending, uuid.NewString())
	if err != nil {
		return res, err
	}
	defer release()
	journal, data, ok, err := w.pendingJournal(ctx)
	if err != nil || !ok {
		return res, err
	}
	w.Update(func(tx *Tx) { tx.DropJournal(journal) })
	if err := w.Flush(context.WithoutCancel(ctx)); err != nil {
		return res, err
	}
	var req api.CreateCommitRequest
	if json.Unmarshal(data, &req) != nil {
		req.RequestID = "unreadable"
	}
	r.o.Options.Logger.Warn("the unconfirmed commit is forgotten", "workspace", p.WorkspaceID, "request_id", req.RequestID)
	res.Discarded = true
	return res, nil
}

// recoverPending is settlePending when the server answers again.
func (r *Registry) recoverPending(ctx context.Context, t target, c *serverclient.Client) {
	if _, _, ok, err := t.w.pendingJournal(ctx); err != nil || !ok {
		return // a broken state.db shows itself elsewhere
	}
	release, err := t.w.Begin(rpcproto.MethodCommitCreate, uuid.NewString())
	if err != nil {
		return // the running commit settles it
	}
	defer release()
	if err := r.settlePending(ctx, t.id, t.w, c); err != nil {
		r.o.Options.Logger.Warn("finish the interrupted commit", "workspace", t.id, "error", err)
	}
}
