package workspace

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"avcs/internal/agent/serverclient"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// defaultHistory is history_limit of status.get when it is 0.
const defaultHistory = 50

// remote is the connection of a working copy and the prefix of its requests.
func (r *Registry) remote(ctx context.Context, w *Workspace) (*serverclient.Client, string, error) {
	c, _, err := r.lockClient(ctx, w)
	if err != nil {
		return nil, "", err
	}
	return c, "/api/v1/repos/" + url.PathEscape(w.Meta().Repo), nil
}

func get(ctx context.Context, c *serverclient.Client, path string, query url.Values, out any) error {
	return c.JSON(ctx, serverclient.Request{Method: http.MethodGet, Path: path, Query: query}, out)
}

func commitsQuery(branch, path string, before *int64, limit int) url.Values {
	q := url.Values{"branch": {branch}}
	if path != "" {
		q.Set("path", path)
	}
	if before != nil {
		q.Set("before", strconv.FormatInt(*before, 10))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return q
}

// History lists the commits of a branch (history.list, 04 §6.8).
func (r *Registry) History(ctx context.Context, p rpcproto.HistoryListParams) (rpcproto.HistoryListResult, error) {
	res := rpcproto.HistoryListResult{Commits: api.List[api.Commit]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	var rel string
	if p.Path != "" {
		if rel, err = w.repoPath(p.Path); err != nil {
			return res, err
		}
		if rel != "" {
			rel = w.spelling(rel)
		}
	}
	c, repoPath, err := r.remote(ctx, w)
	if err != nil {
		return res, err
	}
	branch := p.Branch
	if branch == "" {
		branch = w.Meta().Branch
	}
	var out api.CommitsResponse
	if err := get(ctx, c, repoPath+"/commits", commitsQuery(branch, rel, p.Before, p.Limit), &out); err != nil {
		return res, err
	}
	res.Commits, res.NextBefore = out.Commits, out.NextBefore
	if rec, ok := w.File(rel); rel != "" && ok && rec.HaveBlob != nil {
		res.HaveCommit = ptrTo(rec.HaveCommit)
	}
	return res, nil
}

// HistoryCommit is one commit with a page of its changes (history.commit).
func (r *Registry) HistoryCommit(ctx context.Context, p rpcproto.HistoryCommitParams) (rpcproto.HistoryCommitResult, error) {
	res := rpcproto.HistoryCommitResult{Changes: api.List[api.Change]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	c, repoPath, err := r.remote(ctx, w)
	if err != nil {
		return res, err
	}
	commit := repoPath + "/commits/" + strconv.FormatInt(p.CommitID, 10)
	if err := get(ctx, c, commit, nil, &res.Commit); err != nil {
		return res, err
	}
	q := url.Values{}
	if p.Offset > 0 {
		q.Set("offset", strconv.Itoa(p.Offset))
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	var out api.ChangesResponse
	if err := get(ctx, c, commit+"/changes", q, &out); err != nil {
		return res, err
	}
	res.Changes, res.Total = out.Changes, out.Total
	return res, nil
}

// revisions is the history of the files for status.get (04 §12.2), by path.
func (r *Registry) revisions(ctx context.Context, w *Workspace, files []rpcproto.FileStatus, limit int) (map[string]api.List[rpcproto.Revision], error) {
	if limit <= 0 {
		limit = defaultHistory
	}
	c, repoPath, err := r.remote(ctx, w)
	if err != nil {
		return nil, err
	}
	branch := w.Meta().Branch
	history := map[string]api.List[rpcproto.Revision]{}
	for _, f := range files {
		if f.HaveCommit == nil && f.HeadCommit == nil {
			continue // never committed
		}
		var out api.CommitsResponse
		if err := get(ctx, c, repoPath+"/commits", commitsQuery(branch, f.Path, nil, limit), &out); err != nil {
			return nil, err
		}
		list := api.List[rpcproto.Revision]{}
		for _, cm := range out.Commits {
			if cm.PathChange == nil {
				continue
			}
			list = append(list, rpcproto.Revision{
				CommitID: cm.ID, AuthorLogin: cm.Author.Login, AuthorName: cm.Author.DisplayName, Message: cm.Message,
				CreatedAt: cm.CreatedAt, Action: cm.PathChange.Action, Blob: cm.PathChange.NewBlob, Size: cm.PathChange.Size,
				MovedFrom: cm.PathChange.MovedFrom,
			})
		}
		history[f.Path] = list
	}
	return history, nil
}

// revisionBlob is the version of a file at a commit.
func revisionBlob(ctx context.Context, c *serverclient.Client, repoPath, rel string, commit int64) (restore, error) {
	missing := rpcproto.NewError(string(apierr.NotFound), "В коммите нет такого файла: "+rel)
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	var tree api.TreeResponse
	q := url.Values{"commit": {strconv.FormatInt(commit, 10)}, "path": {dir}}
	if err := get(ctx, c, repoPath+"/tree", q, &tree); err != nil {
		return restore{}, err
	}
	name := paths.PathKey(path.Base(rel))
	for _, e := range tree.Entries {
		if e.Type == api.TreeItemFile && e.Blob != nil && paths.PathKey(e.Name) == name {
			return restore{path: rel, blob: *e.Blob, size: e.Size}, nil
		}
	}
	return restore{}, missing
}

// ExportRevision writes an old version of a file (files.export_revision,
// 04 §6.8). The written file is read-only, unless it replaces a versioned file
// of the working copy: that one is then a change the user can commit (05 §7).
func (r *Registry) ExportRevision(ctx context.Context, p rpcproto.ExportRevisionParams, progress func(rpcproto.Progress)) (rpcproto.WrittenPathResult, error) {
	var res rpcproto.WrittenPathResult
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	if progress == nil {
		progress = func(rpcproto.Progress) {}
	}
	rel, err := w.repoPath(p.Path)
	if err != nil {
		return res, err
	}
	if rel == "" || p.CommitID <= 0 {
		return res, rpcproto.NewError(rpcproto.CodeInvalidParams, "Укажите файл и номер коммита")
	}
	rel = w.spelling(rel)

	// The file of the working copy that the destination is, if it is one.
	var versioned string
	dest := filepath.Clean(p.DestPath)
	if p.DestPath != "" {
		if !filepath.IsAbs(dest) {
			return res, rpcproto.NewError(rpcproto.CodeInvalidParams, "dest_path: нужен полный путь")
		}
		if inside(w.root, dest) {
			target, err := paths.FromOS(w.root, dest)
			if err != nil {
				return res, rpcproto.NewError(rpcproto.CodeInvalidParams, "Недопустимый путь: "+dest)
			}
			if first, _, _ := strings.Cut(paths.PathKey(target), "/"); first == serviceKey || viaLink(w.root, target) {
				return res, rpcproto.NewError(rpcproto.CodeInvalidParams, "Сюда сохранить нельзя: "+dest)
			}
			if !w.Ignored(target, false) {
				versioned = target
			}
		}
	}

	c, repoPath, err := r.remote(ctx, w)
	if err != nil {
		return res, err
	}
	version, err := revisionBlob(ctx, c, repoPath, rel, p.CommitID)
	if err != nil {
		return res, err
	}
	if p.DestPath == "" {
		dest = filepath.Join(r.o.Revisions, version.blob.String(), path.Base(rel))
	}
	if same, err := sameContent(dest, version.blob); err != nil || !same {
		tmpDir := filepath.Dir(dest) // the rename must stay on one volume
		if inside(w.root, dest) {
			tmpDir = TmpDir(w.root)
		}
		settings, err := r.o.Store.Settings(ctx)
		if err != nil {
			settings = rpcproto.DefaultSettings()
		}
		d := &downloader{c: c, repoPath: repoPath, tmpDir: tmpDir, parallel: settings.TransferParallel}
		if err := writeVersion(ctx, d, version, dest); err != nil {
			return res, err
		}
		progress(rpcproto.Progress{Stage: "download", Message: "Получение: " + rel, FilesDone: 1, FilesTotal: 1,
			BytesDone: version.size, BytesTotal: version.size})
	}
	res.WrittenPath = dest
	if versioned == "" {
		return res, setReadOnly(dest, true)
	}
	if err := w.scanPaths(ctx, []string{diskSpelling(w.root, versioned)}, nil, scanSpelled); err != nil {
		return res, err
	}
	r.changed(ctx, p.WorkspaceID, []string{versioned}, rpcproto.ReasonRevert)
	return res, nil
}

// writeVersion downloads a version and puts it at dest atomically.
func writeVersion(ctx context.Context, d *downloader, version restore, dest string) error {
	var failed error
	// A file whose content did not match is fetched once more (04 §6.2 step 3.4).
	for range 2 {
		err := d.run(ctx, []wanted{{blob: version.blob, size: version.size}}, func(_ int, tmp string, ferr error) {
			if failed = ferr; ferr != nil {
				return
			}
			if failed = os.MkdirAll(filepath.Dir(dest), 0o750); failed != nil {
				return
			}
			failed = retryInUse(ctx, func() error {
				if err := makeWritable(dest); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				return replaceFile(tmp, dest)
			})
		})
		if err != nil {
			return err
		}
		if !errors.Is(failed, errBadContent) {
			break
		}
	}
	switch {
	case failed == nil:
		return nil
	case errors.Is(failed, errBadContent):
		return rpcproto.NewError(string(apierr.HashMismatch), "Содержимое, полученное с сервера, повреждено")
	case inUse(failed):
		return rpcproto.NewError(rpcproto.CodeFileInUse, "Файл занят другой программой: "+dest).
			WithDetails(map[string]any{"paths": []string{dest}})
	}
	return failed
}
