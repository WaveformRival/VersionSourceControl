package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"avcs/internal/agent/serverclient"
	"avcs/internal/agent/store"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/ignore"
	"avcs/pkg/rpcproto"
)

const (
	ignoreFile = ".avcsignore"
	// undoTimeout limits the clean-up of a creation that failed or was canceled.
	undoTimeout = 15 * time.Second
)

// origin is what a new working copy is made from, as the server has it now.
type origin struct {
	serverURL string
	c         *serverclient.Client
	repoPath  string
	repo      api.Repo
	head      int64 // of the branch
}

// lookUp asks the server about the repository and the branch of p, before
// anything is made.
func (r *Registry) lookUp(ctx context.Context, p rpcproto.WorkspaceCreateParams) (origin, error) {
	var o origin
	u, err := serverclient.NormalizeURL(p.ServerURL)
	if err != nil {
		return o, rpcproto.NewError(rpcproto.CodeInvalidParams, "server_url: "+err.Error())
	}
	if p.Repo == "" || strings.ContainsAny(p.Repo, "/\\?#") || p.Repo == "." || p.Repo == ".." {
		return o, rpcproto.NewError(rpcproto.CodeInvalidParams, "repo: имя репозитория")
	}
	if p.Branch == "" {
		return o, rpcproto.NewError(rpcproto.CodeInvalidParams, "branch: имя ветки")
	}
	noLogin := rpcproto.NewError(rpcproto.CodeAuthRequired, "Войдите на сервер "+u)
	if _, err := r.o.Store.Server(ctx, u); errors.Is(err, store.ErrServerNotFound) {
		return o, noLogin
	} else if err != nil {
		return o, err
	}
	c, err := r.o.Servers.Client(ctx, u)
	if err != nil {
		return o, err
	}
	if !c.Authenticated() {
		return o, noLogin
	}
	o = origin{serverURL: u, c: c, repoPath: "/api/v1/repos/" + url.PathEscape(p.Repo)}
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: o.repoPath}, &o.repo); err != nil {
		return o, err
	}
	var branches api.BranchesResponse
	if err := c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: o.repoPath + "/branches"}, &branches); err != nil {
		return o, err
	}
	for _, b := range branches.Branches {
		if b.Name == p.Branch {
			o.head = b.HeadCommitID
			return o, nil
		}
	}
	return o, rpcproto.NewError(string(apierr.NotFound), "Ветка «"+p.Branch+"» не найдена на сервере")
}

// checkRoot validates the folder of a new working copy (04 §6.1 step 1) and
// claims it until release, so that two creations cannot take the same place.
// existed tells whether the folder is there already.
func (r *Registry) checkRoot(root string, mode rpcproto.WorkspaceMode) (clean string, existed bool, release func(), err error) {
	fail := func(code, message string) (string, bool, func(), error) {
		return "", false, nil, rpcproto.NewError(code, message)
	}
	if !filepath.IsAbs(root) {
		return fail(rpcproto.CodeInvalidParams, "root_path: нужен полный путь")
	}
	root = filepath.Clean(root)
	overlaps := func() (string, bool, func(), error) {
		return fail(rpcproto.CodeRootOverlaps, "Папка пересекается с другой рабочей копией")
	}

	r.mu.Lock()
	var others []string
	for _, it := range r.items {
		others = append(others, it.row.RootPath)
	}
	for c := range r.claimed {
		others = append(others, c)
	}
	for _, other := range others {
		if inside(other, root) || inside(root, other) {
			r.mu.Unlock()
			return overlaps()
		}
	}
	r.claimed[root] = struct{}{}
	r.mu.Unlock()
	unclaim := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.claimed, root)
	}
	done := false
	defer func() {
		if !done {
			unclaim()
		}
	}()

	// A working copy of another user or agent is not in agent.db.
	for dir := filepath.Dir(root); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Stat(StatePath(dir)); err == nil {
			return overlaps()
		}
	}
	info, err := os.Stat(root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if mode == rpcproto.ModeAdopt {
			return fail(rpcproto.CodeInvalidParams, "Папка не найдена: "+root)
		}
	case err != nil:
		return fail(rpcproto.CodeInvalidParams, "Папка недоступна: "+root)
	case !info.IsDir():
		if mode == rpcproto.ModeAdopt {
			return fail(rpcproto.CodeInvalidParams, "Это не папка: "+root)
		}
		return fail(rpcproto.CodeRootNotEmpty, "По этому пути находится файл")
	default:
		existed = true
		if mode == rpcproto.ModeClone {
			empty, err := emptyDir(root)
			if err != nil {
				return fail(rpcproto.CodeInvalidParams, "Папка недоступна: "+root)
			}
			if !empty {
				return fail(rpcproto.CodeRootNotEmpty, "Папка не пуста: для клонирования выберите пустую или новую")
			}
		} else if _, err := os.Stat(StatePath(root)); err == nil {
			return overlaps()
		}
	}
	done = true
	return root, existed, unclaim, nil
}

func emptyDir(path string) (empty bool, err error) {
	f, err := os.Open(path) //nolint:gosec // G304: the folder the user chose
	if err != nil {
		return false, err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	if _, err := f.Readdirnames(1); errors.Is(err, io.EOF) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	return false, nil
}

// needsTemplate reports whether an adopted folder gets the .avcsignore of
// Unreal Engine: the branch has no files and the folder no rules of its own.
func needsTemplate(root string, head map[string]*HeadRec) (bool, error) {
	if len(head) > 0 {
		return false, nil
	}
	_, err := os.Lstat(filepath.Join(root, ignoreFile))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// AdoptPreview compares a folder with the head of a branch without changing
// anything (workspace.adopt_preview, 04 §6.1 step 6).
func (r *Registry) AdoptPreview(ctx context.Context, p rpcproto.WorkspaceCreateParams, progress ScanProgress) (rpcproto.AdoptPreviewResult, error) {
	var res rpcproto.AdoptPreviewResult
	root, _, release, err := r.checkRoot(p.RootPath, rpcproto.ModeAdopt)
	if err != nil {
		return res, err
	}
	defer release()
	from, err := r.lookUp(ctx, p)
	if err != nil {
		return res, err
	}
	w := newWorkspace(root, nil, r.o.Options) // a model in memory only
	if w.head, err = w.snapshot(ctx, from.c, from.repoPath, from.head); err != nil {
		return res, err
	}
	if err := w.loadIgnore(); err != nil {
		return res, err
	}
	if template, err := needsTemplate(root, w.head); err != nil {
		return res, err
	} else if template {
		w.SetIgnore(ignore.DefaultUETemplate)
	}
	s := w.newScan()
	if err := s.walk(ctx, ""); err != nil {
		return res, err
	}
	if err := s.hashAll(ctx, progress); err != nil {
		return res, err
	}
	for key, f := range s.found {
		switch h := w.head[key]; {
		case h == nil:
			res.LocalOnly++
			res.UploadBytesEstimate += f.size
		case f.blob != nil && *f.blob == h.Blob:
			res.Matching++
		default:
			res.Differing++
			res.UploadBytesEstimate += f.size
		}
	}
	for key := range w.head {
		if s.found[key] == nil {
			res.ServerOnly++
		}
	}
	return res, nil
}

// CreateCopy clones a branch into a folder, or makes a working copy of a folder
// that has the files already (workspace.create, 04 §6.1).
//
// A failure or a cancellation before the files of a clone are fetched leaves
// nothing behind. After that the working copy stays, and sync.run finishes it.
func (r *Registry) CreateCopy(ctx context.Context, p rpcproto.WorkspaceCreateParams, opID string,
	progress func(rpcproto.Progress),
) (_ rpcproto.WorkspaceCreateResult, err error) {
	var res rpcproto.WorkspaceCreateResult
	if p.Mode != rpcproto.ModeClone && p.Mode != rpcproto.ModeAdopt {
		return res, rpcproto.NewError(rpcproto.CodeInvalidParams, "mode: clone или adopt")
	}
	if progress == nil {
		progress = func(rpcproto.Progress) {}
	}
	root, existed, release, err := r.checkRoot(p.RootPath, p.Mode)
	if err != nil {
		return res, err
	}
	defer release()
	from, err := r.lookUp(ctx, p)
	if err != nil {
		return res, err
	}
	host, err := os.Hostname()
	if err != nil {
		return res, fmt.Errorf("the name of the computer: %w", err)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = filepath.Base(root)
	}

	// Everything that is made is undone, last first, until keep is set.
	var undo []func(context.Context) error
	keep := false
	defer func() {
		if keep {
			return
		}
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
		defer cancel()
		for i := len(undo) - 1; i >= 0; i-- {
			if uerr := undo[i](uctx); uerr != nil {
				r.o.Options.Logger.Warn("undo the creation of a working copy", "root", root, "error", uerr)
			}
		}
	}()

	// 2. The service folder, state.db, agent.db and the server.
	row := store.Workspace{ID: uuid.NewString(), RootPath: root, ServerURL: from.serverURL, Repo: from.repo.Name, Name: name,
		CreatedAt: r.o.Options.Clock.Now().UTC()} // the order of the list; agent.db keeps its own
	if !existed {
		undo = append(undo, func(context.Context) error { return os.Remove(root) })
	}
	undo = append(undo, func(context.Context) error { return os.RemoveAll(ServiceDir(root)) })
	w, err := Create(ctx, root, Meta{WorkspaceID: row.ID, ServerURL: row.ServerURL, Repo: row.Repo, Branch: p.Branch}, r.o.Options)
	if err != nil {
		return res, err
	}
	undo = append(undo, w.Close)
	if err := r.o.Store.AddWorkspace(ctx, row); err != nil {
		return res, err
	}
	undo = append(undo, func(ctx context.Context) error { return r.o.Store.RemoveWorkspace(ctx, row.ID) })
	// The undo is set first: a request that failed may still have reached the server.
	undo = append(undo, func(ctx context.Context) error { r.unregister(ctx, row); return nil })
	err = from.c.JSON(ctx, serverclient.Request{
		Method: http.MethodPost, Path: from.repoPath + "/workspaces",
		Body: api.RegisterWorkspaceRequest{ID: row.ID, Name: name, HostName: host, RootPath: root, Branch: p.Branch},
	}, nil)
	if err != nil {
		return res, err
	}

	// 3. The settings of the repository and the head of the branch.
	w.SetRepo(from.repo)
	progress(rpcproto.Progress{Stage: "snapshot", Message: "Получение состояния сервера"})
	if _, err := w.updateHead(ctx, from.c, from.repoPath); err != nil {
		return res, err
	}
	if w.Meta().HeadCommit == nil {
		return res, rpcproto.NewError(string(apierr.NotFound), "Ветка «"+p.Branch+"» не найдена на сервере")
	}

	// 5. adopt: the files of the folder become the received versions.
	if p.Mode == rpcproto.ModeAdopt {
		template, err := needsTemplate(root, w.head)
		if err != nil {
			return res, err
		}
		if template {
			undo = append(undo, func(context.Context) error { return os.Remove(filepath.Join(root, ignoreFile)) })
			if err := writeIgnore(root); err != nil {
				return res, err
			}
		}
		if err := w.scanPaths(ctx, nil, progress, false); err != nil {
			return res, err
		}
		w.takeHead()
		if err := w.Flush(ctx); err != nil {
			return res, err
		}
	}

	// The heavy operation is taken before anyone can see the working copy.
	done, err := w.Begin(rpcproto.MethodWorkspaceCreate, opID)
	if err != nil {
		return res, err
	}
	defer done()
	keep = true
	r.Add(row, w)
	// The locks, and the read-only rule with them.
	r.update(ctx, target{id: row.ID, name: row.Name, w: w}, staleAll)

	// 4. clone: everything is fetched.
	if p.Mode == rpcproto.ModeClone {
		if _, err := r.syncHeld(ctx, w, rpcproto.SyncParams{WorkspaceID: row.ID}, progress); err != nil {
			return res, err
		}
	}
	r.changed(ctx, row.ID, nil, rpcproto.ReasonScan)
	done() // the answer does not show the operation that made it
	if res.WorkspaceInfo, err = r.Info(ctx, row.ID); err != nil {
		return res, err
	}
	if networkPath(root) {
		res.Warnings = api.List[string]{rpcproto.WarningNetworkDrive}
	}
	return res, nil
}

// takeHead makes the head the received version of every file of the disk that
// the head has (04 §6.1 step 5): those that differ become modified.
func (w *Workspace) takeHead() {
	w.Update(func(tx *Tx) {
		for key, h := range w.head {
			cur := w.files[key]
			if cur == nil || cur.DiskSize == nil {
				continue // not on disk: the next sync fetches it
			}
			rec, blob := *cur, h.Blob
			rec.Path, rec.HaveBlob, rec.HaveSize, rec.HaveCommit = h.Path, &blob, h.Size, h.Commit
			tx.PutFile(rec)
		}
	})
}

// writeIgnore puts the .avcsignore of Unreal Engine into the root (02 §12).
func writeIgnore(root string) error {
	tmp := filepath.Join(TmpDir(root), uuid.NewString())
	if err := os.WriteFile(tmp, []byte(ignore.DefaultUETemplate), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", ignoreFile, err)
	}
	if err := os.Rename(tmp, filepath.Join(root, ignoreFile)); err != nil {
		_ = os.Remove(tmp) // the error of the rename is the one to report
		return fmt.Errorf("write %s: %w", ignoreFile, err)
	}
	return nil
}
