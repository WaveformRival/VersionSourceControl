package workspace

import (
	"context"
	"errors"
	"net/url"
	"sort"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// scopesOf brings the paths of a client to scopes of the model, as the disk
// spells them, and scans them.
func (w *Workspace) scopesOf(ctx context.Context, list []string, progress ScanProgress) (scopeSet, error) {
	if len(list) == 0 {
		return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "paths: не указаны файлы")
	}
	var scopes []string
	for _, one := range list {
		rel, err := w.repoPath(one)
		if err != nil {
			return nil, err
		}
		scopes = append(scopes, diskSpelling(w.root, rel))
	}
	if err := w.scanPaths(ctx, scopes, progress, scanSpelled); err != nil {
		return nil, err
	}
	return newScopeSet(scopes), nil
}

// entries are the paths of the records and of the head in the scopes, sorted.
func (w *Workspace) entries(in scopeSet, keep func(e entry) bool) []entry {
	w.mu.RLock()
	defer w.mu.RUnlock()
	var out []entry
	w.eachLocked(func(key string) {
		if !in.covers(key) {
			return
		}
		e := w.entryLocked(key)
		// The records are copied: the caller works without the lock.
		if e.f != nil {
			f := *e.f
			e.f = &f
		}
		if e.h != nil {
			h := *e.h
			e.h = &h
		}
		if keep(e) {
			out = append(out, e)
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// restore is a version of a file to write.
type restore struct {
	path string
	blob hash.Hash
	size int64
}

// fetchFiles downloads the versions and puts them in place; done is called
// after each file that was written, fail for each that was not.
func (r *Registry) fetchFiles(ctx context.Context, w *Workspace, list []restore, progress func(rpcproto.Progress),
	done func(i int, size, mtime int64), fail func(path, code, message string),
) error {
	if len(list) == 0 {
		return nil
	}
	meta := w.Meta()
	c, _, err := r.lockClient(ctx, w)
	if err != nil {
		return err
	}
	settings, err := r.o.Store.Settings(ctx)
	if err != nil {
		settings = rpcproto.DefaultSettings()
	}
	d := &downloader{c: c, repoPath: "/api/v1/repos/" + url.PathEscape(meta.Repo), tmpDir: TmpDir(w.root),
		parallel: settings.TransferParallel}
	todo := make([]int, len(list))
	for i := range todo {
		todo[i] = i
	}
	count := 0
	// A file whose content did not match is fetched once more (04 §6.2 step 3.4).
	for attempt := 0; len(todo) > 0; attempt++ {
		files := make([]wanted, len(todo))
		for n, i := range todo {
			files[n] = wanted{blob: list[i].blob, size: list[i].size}
		}
		var again []int
		err := d.run(ctx, files, func(n int, tmp string, ferr error) {
			i := todo[n]
			path := list[i].path
			switch {
			case errors.Is(ferr, errBadContent) && attempt == 0:
				again = append(again, i)
				return
			case errors.Is(ferr, errBadContent):
				fail(path, string(apierr.HashMismatch), "Содержимое, полученное с сервера, повреждено")
			case ferr != nil:
				fail(path, rpcproto.CodeInternal, "Не удалось записать временный файл")
				w.o.Logger.Warn("write a temporary file", "path", path, "error", ferr)
			case viaLink(w.root, path):
				fail(path, string(apierr.InvalidPath), "Путь проходит через ссылку")
			default:
				info, err := placeFile(ctx, w.root, path, tmp)
				if err != nil {
					w.failDisk(path, err, fail)
					break
				}
				done(i, info.Size(), info.ModTime().UnixNano())
			}
			count++
			progress(rpcproto.Progress{Stage: "download", Message: "Восстановление: " + path,
				FilesDone: count, FilesTotal: len(list)})
		})
		if err != nil {
			return err
		}
		todo = again
	}
	return ctx.Err()
}

// failDisk reports a failure to change a file of the working copy.
func (w *Workspace) failDisk(path string, err error, fail func(path, code, message string)) {
	if inUse(err) {
		fail(path, rpcproto.CodeFileInUse, "Файл занят другой программой")
		return
	}
	w.o.Logger.Warn("change a file", "path", path, "error", err)
	fail(path, rpcproto.CodeInternal, "Не удалось изменить файл")
}

// Revert undoes the local changes of the paths (changes.revert, 04 §6.5).
func (r *Registry) Revert(ctx context.Context, p rpcproto.RevertParams, opID string, progress func(rpcproto.Progress)) (rpcproto.RevertResult, error) {
	res := rpcproto.RevertResult{Reverted: api.List[string]{}, Failed: api.List[rpcproto.Failure]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	release, err := w.Begin(rpcproto.MethodChangesRevert, opID)
	if err != nil {
		return res, err
	}
	defer release()
	if progress == nil {
		progress = func(rpcproto.Progress) {}
	}
	in, err := w.scopesOf(ctx, p.Paths, progress)
	if err != nil {
		return res, err
	}
	userID, err := r.currentUser(ctx, w.Meta().ServerURL)
	if err != nil {
		return res, err
	}
	failed := map[string]bool{}
	fail := func(path, code, message string) {
		failed[paths.PathKey(path)] = true
		res.Failed = append(res.Failed, rpcproto.Failure{Path: path, Code: code, Message: message})
	}
	var download []restore
	var added []entry
	for _, e := range w.entries(in, func(e entry) bool {
		switch e.local {
		case rpcproto.LocalModified, rpcproto.LocalDeleted, rpcproto.LocalConflicted, rpcproto.LocalAdded:
			return true
		}
		return false
	}) {
		if e.f.HaveBlob == nil {
			added = append(added, e)
		} else {
			download = append(download, restore{path: e.f.Path, blob: *e.f.HaveBlob, size: e.f.HaveSize})
		}
	}

	var keys []string
	reverted := func(path string) {
		res.Reverted = append(res.Reverted, path)
		keys = append(keys, paths.PathKey(path))
	}
	// First what needs the server: without it nothing is changed.
	err = r.fetchFiles(ctx, w, download, progress, func(i int, size, mtime int64) {
		f := download[i]
		w.Update(func(tx *Tx) {
			rec, _ := tx.File(f.path)
			blob := f.blob
			rec.DiskSize, rec.DiskMtime, rec.DiskBlob, rec.DiskRacy, rec.Conflict = &size, mtime, &blob, false, nil
			tx.PutFile(rec)
		})
		reverted(f.path)
	}, fail)
	if err == nil {
		for _, e := range added {
			path := e.f.Path
			if p.DeleteAdded && e.f.DiskSize != nil {
				if viaLink(w.root, path) {
					fail(path, string(apierr.InvalidPath), "Путь проходит через ссылку")
					continue
				}
				if err := removeFile(ctx, w.root, path); err != nil {
					w.failDisk(path, err, fail)
					continue
				}
			}
			w.Update(func(tx *Tx) {
				rec, ok := tx.File(path)
				if !ok {
					return
				}
				rec.Conflict = nil
				if p.DeleteAdded {
					rec.DiskSize, rec.DiskMtime, rec.DiskBlob, rec.DiskRacy, rec.Excluded = nil, 0, nil, false, false
				} else {
					rec.Excluded = rec.DiskSize != nil
				}
				tx.PutFile(rec)
			})
			reverted(path)
		}
	}

	// Whatever was done is kept and announced, also after a failure.
	after := context.WithoutCancel(ctx)
	if ferr := w.Flush(after); ferr != nil && err == nil {
		err = ferr
	}
	if err == nil && (p.ReleaseLocks == nil || *p.ReleaseLocks) {
		r.releaseReverted(ctx, w, in, userID, failed, fail, &keys)
	}
	w.applyReadOnly(keys, userID)
	sort.Strings(res.Reverted)
	sort.Slice(res.Failed, func(i, j int) bool { return res.Failed[i].Path < res.Failed[j].Path })
	if len(keys) > 0 {
		list := []string(res.Reverted)
		if len(list) > maxEventPaths || len(list) == 0 {
			list = nil
		}
		r.changed(after, p.WorkspaceID, list, rpcproto.ReasonRevert)
	}
	return res, err
}

// releaseReverted releases my locks of the scopes; a file that could not be
// reverted keeps its lock.
func (r *Registry) releaseReverted(ctx context.Context, w *Workspace, in scopeSet, userID int64, failed map[string]bool,
	fail func(path, code, message string), keys *[]string,
) {
	var mine []string
	w.mu.RLock()
	for key, l := range w.locks {
		if userID != 0 && l.Owner.ID == userID && in.covers(key) && !failed[key] {
			mine = append(mine, l.Path)
		}
	}
	w.mu.RUnlock()
	if len(mine) == 0 {
		return
	}
	sort.Strings(mine)
	c, _, err := r.lockClient(ctx, w)
	if err == nil {
		var out api.ReleaseLocksResponse
		if out, err = w.releaseLocks(ctx, c, mine, false); err == nil {
			for _, path := range out.Released {
				*keys = append(*keys, paths.PathKey(path))
			}
			return
		}
	}
	code, message := rpcproto.CodeInternal, "Не удалось снять блокировку"
	var e *rpcproto.Error
	if errors.As(err, &e) {
		code, message = e.Code, "Не удалось снять блокировку: "+e.Message
	}
	for _, path := range mine {
		fail(path, code, message)
	}
}

// Exclude and Include answer changes.exclude and changes.include: whether an
// untracked file takes part in commits (04 §6.5).
func (r *Registry) Exclude(ctx context.Context, p rpcproto.PathsParams, exclude bool) error {
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return err
	}
	in, err := w.scopesOf(ctx, p.Paths, nil)
	if err != nil {
		return err
	}
	// A tracked file that is named itself is refused; those of a folder are passed over.
	var tracked []string
	for _, one := range p.Paths {
		rel, err := w.repoPath(one)
		if err != nil {
			return err
		}
		if rec, ok := w.File(rel); ok && rec.HaveBlob != nil {
			tracked = append(tracked, rec.Path)
		}
	}
	if len(tracked) > 0 {
		return rpcproto.NewError(rpcproto.CodeInvalidParams, "Исключить можно только новые файлы").
			WithDetails(map[string]any{"paths": tracked})
	}
	want := rpcproto.LocalAdded
	if !exclude {
		want = rpcproto.LocalExcluded
	}
	list := w.entries(in, func(e entry) bool { return e.local == want })
	if len(list) == 0 {
		return nil
	}
	changed := make([]string, len(list))
	w.Update(func(tx *Tx) {
		for i, e := range list {
			changed[i] = e.f.Path
			if rec, ok := tx.File(e.f.Path); ok {
				rec.Excluded = exclude
				tx.PutFile(rec)
			}
		}
	})
	if err := w.Flush(ctx); err != nil {
		return err
	}
	if len(changed) > maxEventPaths {
		changed = nil
	}
	r.changed(ctx, p.WorkspaceID, changed, rpcproto.ReasonScan)
	return nil
}
