package workspace

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strconv"

	"github.com/google/uuid"

	"avcs/internal/agent/serverclient"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/rpcproto"
)

// Branches lists the branches of the repository (branches.list, 04 §6.7).
func (r *Registry) Branches(ctx context.Context, id string) (rpcproto.BranchesResult, error) {
	res := rpcproto.BranchesResult{Branches: api.List[api.Branch]{}}
	w, err := r.Get(id)
	if err != nil {
		return res, err
	}
	c, repoPath, err := r.remote(ctx, w)
	if err != nil {
		return res, err
	}
	if err := get(ctx, c, repoPath+"/branches", nil, &res); err != nil {
		return res, err
	}
	res.Current = w.Meta().Branch
	return res, nil
}

// CreateBranch makes a branch and, if asked to, switches to it
// (branches.create). Nothing is made when the switch cannot happen.
func (r *Registry) CreateBranch(ctx context.Context, p rpcproto.BranchesCreateParams) (api.Branch, error) {
	var res api.Branch
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	if p.Switch {
		release, err := w.Begin(rpcproto.MethodBranchesSwitch, uuid.NewString())
		if err != nil {
			return res, err
		}
		defer release()
		if err := w.requireNoChanges(ctx, func(rpcproto.Progress) {}); err != nil {
			return res, err
		}
	}
	from := p.FromCommitID
	if from == nil {
		if from = w.Meta().HeadCommit; from == nil {
			return res, rpcproto.NewError(string(apierr.NotFound), "Состояние ветки на сервере ещё не получено")
		}
	}
	c, repoPath, err := r.remote(ctx, w)
	if err != nil {
		return res, err
	}
	if err := c.JSON(ctx, serverclient.Request{
		Method: http.MethodPost, Path: repoPath + "/branches",
		Body: api.CreateBranchRequest{Name: p.Name, FromCommitID: *from},
	}, &res); err != nil {
		return res, err
	}
	if p.Switch {
		_, err = r.switchHeld(ctx, w, p.WorkspaceID, res.Name, func(rpcproto.Progress) {})
	}
	return res, err
}

// SwitchBranch brings the working copy to another branch (branches.switch).
func (r *Registry) SwitchBranch(ctx context.Context, p rpcproto.BranchesSwitchParams, opID string, progress func(rpcproto.Progress)) (rpcproto.SyncResult, error) {
	res := rpcproto.SyncResult{Conflicts: api.List[string]{}, Failed: api.List[rpcproto.Failure]{}}
	w, err := r.Get(p.WorkspaceID)
	if err != nil {
		return res, err
	}
	release, err := w.Begin(rpcproto.MethodBranchesSwitch, opID)
	if err != nil {
		return res, err
	}
	defer release()
	if progress == nil {
		progress = func(rpcproto.Progress) {}
	}
	if p.Name == w.Meta().Branch {
		res.HeadCommit, res.UpToDate = w.Meta().HeadCommit, w.upToDate(nil)
		return res, nil
	}
	if err := w.requireNoChanges(ctx, progress); err != nil {
		return res, err
	}
	return r.switchHeld(ctx, w, p.WorkspaceID, p.Name, progress)
}

// requireNoChanges scans and refuses local changes; excluded files stay
// (04 §6.7 step 1).
func (w *Workspace) requireNoChanges(ctx context.Context, progress ScanProgress) error {
	if err := w.scanPaths(ctx, nil, progress, false); err != nil {
		return err
	}
	var list []string
	w.mu.RLock()
	for _, f := range w.files {
		switch w.localStateLocked(f) {
		case rpcproto.LocalModified, rpcproto.LocalAdded, rpcproto.LocalDeleted, rpcproto.LocalConflicted:
			list = append(list, f.Path)
		}
	}
	w.mu.RUnlock()
	if len(list) == 0 {
		return nil
	}
	sort.Strings(list)
	return rpcproto.NewError(rpcproto.CodeLocalChangesPresent, "Отправьте или отмените изменения перед переключением").
		WithDetails(map[string]any{"paths": list})
}

// switchHeld moves the model to the branch and then fetches its files. In this
// order a switch that was cut short is finished by sync.run: the files that
// were not reached are outdated, not modified. The caller holds the heavy
// operation and has checked that there are no local changes.
func (r *Registry) switchHeld(ctx context.Context, w *Workspace, id, name string, progress func(rpcproto.Progress)) (rpcproto.SyncResult, error) {
	res := rpcproto.SyncResult{Conflicts: api.List[string]{}, Failed: api.List[rpcproto.Failure]{}}
	c, repoPath, err := r.remote(ctx, w)
	if err != nil {
		return res, err
	}
	// A commit of the old branch whose outcome is unknown is settled first.
	if err := r.settlePending(ctx, id, w, c); err != nil {
		return res, err
	}
	progress(rpcproto.Progress{Stage: "snapshot", Message: "Получение ветки " + name})
	var branches rpcproto.BranchesResult
	if err := get(ctx, c, repoPath+"/branches", nil, &branches); err != nil {
		return res, err
	}
	i := slices.IndexFunc(branches.Branches, func(b api.Branch) bool { return b.Name == name })
	if i < 0 {
		return res, rpcproto.NewError(string(apierr.NotFound), "Ветка «"+name+"» не найдена на сервере")
	}
	head := branches.Branches[i].HeadCommitID
	if err := w.moveTo(ctx, c, repoPath, name, head); err != nil {
		return res, err
	}
	// The record on the server only informs the others.
	if err := c.JSON(ctx, serverclient.Request{
		Method: http.MethodPatch, Path: repoPath + "/workspaces/" + w.Meta().WorkspaceID,
		Body: api.UpdateWorkspaceRequest{Branch: &name},
	}, nil); err != nil {
		w.o.Logger.Warn("record the branch of the working copy", "workspace", id, "error", err)
	}
	r.changed(ctx, id, nil, rpcproto.ReasonServer)
	out, err := r.syncHeld(ctx, w, rpcproto.SyncParams{WorkspaceID: id}, progress)
	if err == nil {
		w.o.Logger.Info("switched the branch", "workspace", id, "branch", name, "head", strconv.FormatInt(head, 10))
	}
	return out, err
}

// moveTo replaces the head table by the snapshot of the branch.
func (w *Workspace) moveTo(ctx context.Context, c *serverclient.Client, repoPath, branch string, head int64) error {
	w.headMu.Lock()
	defer w.headMu.Unlock()
	entries, err := w.snapshot(ctx, c, repoPath, head)
	if err != nil {
		return err
	}
	w.Update(func(tx *Tx) {
		tx.ResetHead()
		for _, e := range entries {
			tx.PutHead(*e)
			w.healHead(tx, e.Path)
		}
		tx.SetHeadCommit(&head)
		tx.SetBranch(branch)
	})
	return w.Flush(ctx)
}
