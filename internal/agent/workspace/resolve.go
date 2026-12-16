package workspace

import (
	"context"
	"sort"

	"avcs/pkg/api"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// resolveAction is what a resolution does to the file on disk.
type resolveAction uint8

const (
	resolveKeep     resolveAction = iota // the file stays as it is
	resolveDownload                      // write the version of the server
	resolveDelete                        // the server has no file
)

// planResolve is the table of 04 §6.5. In both resolutions Have becomes the
// version of the server (server, nil: the file is deleted there); "theirs"
// also brings the file to it.
func planResolve(rec FileRec, server *HeadRec, resolution rpcproto.Resolution) (FileRec, resolveAction) {
	rec.Conflict = nil
	if server == nil {
		rec.HaveBlob, rec.HaveSize, rec.HaveCommit = nil, 0, 0
	} else {
		blob := server.Blob
		rec.Path, rec.HaveBlob, rec.HaveSize, rec.HaveCommit, rec.Excluded = server.Path, &blob, server.Size, server.Commit, false
	}
	switch {
	case resolution == rpcproto.ResolveMine:
		return rec, resolveKeep
	case server == nil && rec.DiskSize != nil:
		return rec, resolveDelete
	case server == nil, rec.DiskBlob != nil && *rec.DiskBlob == server.Blob:
		return rec, resolveKeep
	}
	return rec, resolveDownload
}

// Resolve ends conflicts (conflicts.resolve, 04 §6.5). The version of the
// server is the one of the head.
func (r *Registry) Resolve(ctx context.Context, p rpcproto.ResolveParams, opID string, progress func(rpcproto.Progress)) (rpcproto.ResolveResult, error) {
	res := rpcproto.ResolveResult{Resolved: api.List[string]{}, Failed: api.List[rpcproto.Failure]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	if p.Resolution != rpcproto.ResolveMine && p.Resolution != rpcproto.ResolveTheirs {
		return res, rpcproto.NewError(rpcproto.CodeInvalidParams, `resolution: "mine" или "theirs"`)
	}
	release, err := w.Begin(rpcproto.MethodConflictsResolve, opID)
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

	var keys []string
	resolved := func(rec FileRec) {
		w.Update(func(tx *Tx) { tx.PutFile(rec) })
		res.Resolved = append(res.Resolved, rec.Path)
		keys = append(keys, paths.PathKey(rec.Path))
	}
	fail := func(path, code, message string) {
		res.Failed = append(res.Failed, rpcproto.Failure{Path: path, Code: code, Message: message})
	}
	var download []restore
	var records []FileRec // of the downloads
	for _, e := range w.entries(in, func(e entry) bool { return e.local == rpcproto.LocalConflicted }) {
		rec, action := planResolve(*e.f, e.h, p.Resolution)
		switch action {
		case resolveKeep:
			resolved(rec)
		case resolveDownload:
			download = append(download, restore{path: e.h.Path, blob: e.h.Blob, size: e.h.Size})
			records = append(records, rec)
		case resolveDelete:
			if err := removeFile(ctx, w.root, e.f.Path); err != nil {
				w.failDisk(e.f.Path, err, fail)
				continue
			}
			rec.DiskSize, rec.DiskMtime, rec.DiskBlob, rec.DiskRacy = nil, 0, nil, false
			resolved(rec)
		}
	}
	// A file that could not be written stays conflicted.
	err = r.fetchFiles(ctx, w, download, progress, func(i int, size, mtime int64) {
		rec, blob := records[i], download[i].blob
		rec.DiskSize, rec.DiskMtime, rec.DiskBlob, rec.DiskRacy = &size, mtime, &blob, false
		resolved(rec)
	}, fail)

	after := context.WithoutCancel(ctx)
	if ferr := w.Flush(after); ferr != nil && err == nil {
		err = ferr
	}
	w.applyReadOnly(keys, userID)
	sort.Strings(res.Resolved)
	sort.Slice(res.Failed, func(i, j int) bool { return res.Failed[i].Path < res.Failed[j].Path })
	if len(res.Resolved) > 0 {
		list := []string(res.Resolved)
		if len(list) > maxEventPaths {
			list = nil
		}
		r.changed(after, p.WorkspaceID, list, rpcproto.ReasonResolve)
	}
	return res, err
}
