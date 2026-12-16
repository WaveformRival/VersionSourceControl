package workspace

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"avcs/internal/agent/serverclient"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

const (
	// inUseRetries and inUsePause: a file held by another program (04 §6.2 step 3.6).
	inUseRetries = 3
	inUsePause   = 200 * time.Millisecond
	// maxEventPaths is how many paths workspace_changed lists before it says "everything".
	maxEventPaths = 1000
)

// syncItem is one path of a sync with everything that was known when it was planned.
type syncItem struct {
	key      string
	path     string   // the spelling of the target, or of the record
	rec      FileRec  // the record; Path is "" when there is none
	target   *HeadRec // the version to reach; nil: no file
	decision syncDecision
}

type syncRun struct {
	w        *Workspace
	userID   int64
	progress func(rpcproto.Progress)
	res      rpcproto.SyncResult
	touched  []string // paths whose record or file changed
}

// Sync brings the files of the scope to the head, or to the given commit
// (sync.run, 04 §6.2).
func (r *Registry) Sync(ctx context.Context, p rpcproto.SyncParams, opID string, progress func(rpcproto.Progress)) (rpcproto.SyncResult, error) {
	res := rpcproto.SyncResult{Conflicts: api.List[string]{}, Failed: api.List[rpcproto.Failure]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	release, err := w.Begin(rpcproto.MethodSyncRun, opID)
	if err != nil {
		return res, err
	}
	defer release()
	return r.syncHeld(ctx, w, p, progress)
}

// syncHeld is Sync for a caller that already holds the heavy operation.
func (r *Registry) syncHeld(ctx context.Context, w *Workspace, p rpcproto.SyncParams, progress func(rpcproto.Progress)) (rpcproto.SyncResult, error) {
	res := rpcproto.SyncResult{Conflicts: api.List[string]{}, Failed: api.List[rpcproto.Failure]{}}
	if progress == nil {
		progress = func(rpcproto.Progress) {}
	}
	var scopes []string
	for _, path := range p.Paths {
		rel, err := w.repoPath(path)
		if err != nil {
			return res, err
		}
		if rel == "" {
			scopes = nil
			break
		}
		scopes = append(scopes, diskSpelling(w.root, rel))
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
	repoPath := "/api/v1/repos/" + url.PathEscape(meta.Repo)
	s := &syncRun{w: w, userID: userID, progress: progress, res: res}

	// 1. The head, and the target.
	progress(rpcproto.Progress{Stage: "snapshot", Message: "Получение состояния сервера"})
	moved, err := w.updateHead(ctx, c, repoPath)
	if err != nil {
		return s.res, err
	}
	if moved {
		r.changed(ctx, p.WorkspaceID, nil, rpcproto.ReasonServer)
	}
	if w.Meta().HeadCommit == nil {
		return s.res, rpcproto.NewError(string(apierr.NotFound), "Ветка «"+meta.Branch+"» не найдена на сервере")
	}
	var target map[string]*HeadRec // nil: the head
	if p.ToCommit != nil {
		if target, err = w.snapshot(ctx, c, repoPath, *p.ToCommit); err != nil {
			return s.res, err
		}
	}

	// What is on the disk now decides what may be overwritten.
	if err := w.scanPaths(ctx, scopes, progress, true); err != nil {
		return s.res, err
	}
	items := w.planItems(scopes, target)

	err = s.apply(ctx, r, c, repoPath, items)

	// Whatever was done is kept and announced, also after a failure or a cancellation.
	if ferr := w.Flush(context.WithoutCancel(ctx)); ferr != nil && err == nil {
		err = ferr
	}
	s.res.HeadCommit = w.Meta().HeadCommit
	s.res.UpToDate = w.upToDate(scopes)
	sort.Strings(s.res.Conflicts)
	sort.Slice(s.res.Failed, func(i, j int) bool { return s.res.Failed[i].Path < s.res.Failed[j].Path })
	if len(s.touched) > 0 {
		list := s.touched
		if len(list) > maxEventPaths {
			list = nil
		}
		r.changed(context.WithoutCancel(ctx), p.WorkspaceID, list, rpcproto.ReasonSync)
	}
	if n := len(s.res.Failed); n > 0 {
		r.publish(p.WorkspaceID, rpcproto.EventNotification, rpcproto.Notification{
			Kind: rpcproto.NotifySyncFailed, WorkspaceID: p.WorkspaceID, Title: "Не все файлы получены",
			Text: "Не удалось обновить файлов: " + strconv.Itoa(n) + ". Закройте программы, которые их используют, и повторите.",
		})
	}
	return s.res, err
}

// planItems decides about every path of the scope: of the target, of the
// records and, through the scan, of the disk. A nil target means the head.
func (w *Workspace) planItems(scopes []string, target map[string]*HeadRec) []syncItem {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if target == nil {
		target = w.head
	}
	in := newScopeSet(scopes)
	if len(scopes) == 0 {
		in = newScopeSet([]string{""})
	}
	var items []syncItem
	add := func(key string) {
		if !in.covers(key) {
			return
		}
		f, h := w.files[key], target[key]
		it := syncItem{key: key}
		var have, disk, want *hash.Hash
		if f != nil {
			it.rec, it.path, have, disk = *f, f.Path, f.HaveBlob, f.DiskBlob
		}
		if h != nil {
			c := *h
			it.target, it.path, want = &c, h.Path, &c.Blob
		}
		it.decision = planSync(w.localStateLocked(f), have, disk, want)
		if it.decision.action != syncNone {
			items = append(items, it)
		}
	}
	for key := range w.files {
		add(key)
	}
	for key := range target {
		if w.files[key] == nil {
			add(key)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	return items
}

// apply does what was planned: first what needs no data, then the deletions
// (a folder may take the place of a file), then the downloads.
func (s *syncRun) apply(ctx context.Context, r *Registry, c *serverclient.Client, repoPath string, items []syncItem) error {
	var deletions, downloads []syncItem
	for _, it := range items {
		switch it.decision.action {
		case syncDelete:
			deletions = append(deletions, it)
		case syncDownload:
			downloads = append(downloads, it)
		default:
			s.settle(it, it.decision)
		}
	}
	for i, it := range deletions {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.delete(ctx, it)
		s.progress(rpcproto.Progress{Stage: "delete", Message: "Удаление: " + it.path, FilesDone: i + 1, FilesTotal: len(deletions)})
	}

	settings, err := r.o.Store.Settings(ctx)
	if err != nil {
		settings = rpcproto.DefaultSettings()
	}
	d := &downloader{c: c, repoPath: repoPath, tmpDir: TmpDir(s.w.root), parallel: settings.TransferParallel}
	var total int64
	for _, it := range downloads {
		total += it.target.Size
	}
	done, bytes := 0, int64(0)
	// A file whose content did not match is fetched once more (04 §6.2 step 3.4).
	for attempt := 0; len(downloads) > 0; attempt++ {
		files := make([]wanted, len(downloads))
		for i, it := range downloads {
			files[i] = wanted{blob: it.target.Blob, size: it.target.Size}
		}
		var again []syncItem
		err := d.run(ctx, files, func(i int, tmp string, ferr error) {
			it := downloads[i]
			switch {
			case errors.Is(ferr, errBadContent) && attempt == 0:
				again = append(again, it)
				return
			case errors.Is(ferr, errBadContent):
				s.fail(it.path, string(apierr.HashMismatch), "Содержимое, полученное с сервера, повреждено")
			case ferr != nil:
				s.fail(it.path, rpcproto.CodeInternal, "Не удалось записать временный файл")
				s.w.o.Logger.Warn("write a temporary file", "path", it.path, "error", ferr)
			default:
				s.install(ctx, it, tmp)
			}
			done++
			bytes += it.target.Size
			s.progress(rpcproto.Progress{Stage: "download", Message: "Получение: " + it.path,
				FilesDone: done, FilesTotal: done + len(downloads) - i - 1 + len(again), BytesDone: bytes, BytesTotal: total})
		})
		if err != nil {
			return err
		}
		downloads = again
	}
	return ctx.Err()
}

func (s *syncRun) fail(path, code, message string) {
	s.res.Failed = append(s.res.Failed, rpcproto.Failure{Path: path, Code: code, Message: message})
}

// failDisk reports a failure to change a file of the working copy.
func (s *syncRun) failDisk(path string, err error) {
	if inUse(err) {
		s.fail(path, rpcproto.CodeFileInUse, "Файл занят другой программой")
		return
	}
	s.w.o.Logger.Warn("change a file", "path", path, "error", err)
	s.fail(path, rpcproto.CodeInternal, "Не удалось изменить файл")
}

// settle records a decision that needs no data.
func (s *syncRun) settle(it syncItem, d syncDecision) {
	w := s.w
	w.Update(func(tx *Tx) {
		rec, ok := tx.File(it.path)
		if !ok {
			rec = FileRec{Path: it.path}
		}
		switch d.action {
		case syncTake:
			blob := it.target.Blob
			rec.Path, rec.HaveBlob, rec.HaveSize, rec.HaveCommit, rec.Excluded =
				it.target.Path, &blob, it.target.Size, it.target.Commit, false
		case syncForget:
			rec.HaveBlob, rec.HaveSize, rec.HaveCommit = nil, 0, 0
		case syncConflict:
			info := &rpcproto.ConflictInfo{Kind: d.conflict, BaseBlob: rec.HaveBlob}
			if it.target != nil {
				blob, commit := it.target.Blob, it.target.Commit
				info.ServerBlob, info.ServerCommit = &blob, &commit
			}
			rec.Conflict = info
		default:
			return
		}
		tx.PutFile(rec)
	})
	if d.action == syncConflict {
		s.res.Conflicts = append(s.res.Conflicts, it.path)
	} else {
		w.applyReadOnly([]string{it.key}, s.userID)
	}
	s.touched = append(s.touched, it.path)
}

// verify looks at the disk again right before a file is replaced or removed:
// what the user changed since the scan must not be lost. It returns what to do
// now; the download or deletion goes on only when the decision stays the same.
func (s *syncRun) verify(ctx context.Context, it syncItem) (bool, error) {
	abs := paths.ToOS(s.w.root, it.path)
	info, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if it.rec.DiskSize == nil {
			return true, nil
		}
	case err != nil:
		return false, err
	case !info.Mode().IsRegular():
		return false, errors.New("something that is not a file takes its place")
	case it.rec.DiskSize != nil && *it.rec.DiskSize == info.Size() && it.rec.DiskMtime == info.ModTime().UnixNano():
		return true, nil
	}

	// It changed: decide again from what is there now.
	now := FileRec{Path: it.path, HaveBlob: it.rec.HaveBlob, HaveSize: it.rec.HaveSize, HaveCommit: it.rec.HaveCommit,
		Excluded: it.rec.Excluded}
	if err == nil {
		h, info, herr := hashFile(ctx, abs, make([]byte, hashBufSize))
		if herr != nil {
			return false, herr
		}
		size := info.Size()
		now.DiskSize, now.DiskMtime, now.DiskBlob = &size, info.ModTime().UnixNano(), &h
	}
	var want *hash.Hash
	if it.target != nil {
		want = &it.target.Blob
	}
	s.w.mu.RLock()
	local := s.w.localStateLocked(&now)
	s.w.mu.RUnlock()
	d := planSync(local, now.HaveBlob, now.DiskBlob, want)
	s.w.Update(func(tx *Tx) { tx.PutFile(now) })
	if d.action == it.decision.action {
		return true, nil
	}
	s.settle(it, d)
	return false, nil
}

// delete removes a file that the target does not have (04 §6.2 step 4).
func (s *syncRun) delete(ctx context.Context, it syncItem) {
	if viaLink(s.w.root, it.path) {
		s.fail(it.path, string(apierr.InvalidPath), "Путь проходит через ссылку")
		return
	}
	ok, err := s.verify(ctx, it)
	if err != nil {
		s.failDisk(it.path, err)
		return
	}
	if !ok {
		return
	}
	abs := paths.ToOS(s.w.root, it.path)
	err = retryInUse(ctx, func() error {
		if err := makeWritable(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		s.failDisk(it.path, err)
		s.w.applyReadOnly([]string{it.key}, s.userID)
		return
	}
	// The folders that became empty go too; .avcs and the root stay.
	for dir := filepath.Dir(abs); len(dir) > len(s.w.root) && inside(s.w.root, dir); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break // not empty
		}
	}
	s.w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: it.path, Conflict: it.rec.Conflict})
	})
	s.res.Deleted++
	s.touched = append(s.touched, it.path)
}

// install moves the downloaded file to its place (04 §6.2 steps 3.5–3.7).
func (s *syncRun) install(ctx context.Context, it syncItem, tmp string) {
	if viaLink(s.w.root, it.path) {
		s.fail(it.path, string(apierr.InvalidPath), "Путь проходит через ссылку")
		return
	}
	ok, err := s.verify(ctx, it)
	if err != nil {
		s.failDisk(it.path, err)
		return
	}
	if !ok {
		return
	}
	abs := paths.ToOS(s.w.root, it.path)
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		s.failDisk(it.path, err)
		return
	}
	err = retryInUse(ctx, func() error {
		if err := makeWritable(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return replaceFile(tmp, abs)
	})
	if err != nil {
		s.failDisk(it.path, err)
		s.w.applyReadOnly([]string{it.key}, s.userID)
		return
	}
	info, err := os.Stat(abs)
	if err != nil {
		s.failDisk(it.path, err)
		return
	}
	blob, size := it.target.Blob, info.Size()
	s.w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{
			Path: it.target.Path, HaveBlob: &blob, HaveSize: it.target.Size, HaveCommit: it.target.Commit,
			DiskSize: &size, DiskMtime: info.ModTime().UnixNano(), DiskBlob: &blob,
		})
	})
	s.w.applyReadOnly([]string{it.key}, s.userID)
	s.res.Downloaded++
	s.res.Bytes += size
	s.touched = append(s.touched, it.path)
}

// retryInUse repeats a change of a file that another program holds.
func retryInUse(ctx context.Context, change func() error) error {
	for attempt := 0; ; attempt++ {
		err := change()
		if err == nil || !inUse(err) || attempt >= inUseRetries {
			return err
		}
		t := time.NewTimer(inUsePause)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// upToDate reports whether nothing of the scope is outdated or new on the server.
func (w *Workspace) upToDate(scopes []string) bool {
	if len(scopes) == 0 {
		scopes = []string{""}
	}
	in := newScopeSet(scopes)
	w.mu.RLock()
	defer w.mu.RUnlock()
	for key := range w.head {
		if !in.covers(key) {
			continue
		}
		if r := w.entryLocked(key).remote; r == rpcproto.RemoteOutdated || r == rpcproto.RemoteNewOnServer {
			return false
		}
	}
	return true
}
