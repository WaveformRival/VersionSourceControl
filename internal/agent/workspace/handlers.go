package workspace

import (
	"avcs/internal/agent/rpc"
	"avcs/pkg/rpcproto"
)

// RegisterMethods adds the methods about working copies to the pipe server.
func (r *Registry) RegisterMethods(s *rpc.Server) {
	s.Handle(rpcproto.MethodWorkspaceList, func(c *rpc.Call) (any, error) {
		list, err := r.List(c.Context)
		if err != nil {
			return nil, err
		}
		return rpcproto.WorkspacesResult{Workspaces: list}, nil
	})
	s.Handle(rpcproto.MethodWorkspaceAdoptPrev, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceCreateParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		var progress ScanProgress
		if c.Op != nil {
			progress = c.Op.Report
		}
		return r.AdoptPreview(c.Context, p, progress)
	})
	s.Handle(rpcproto.MethodWorkspaceCreate, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceCreateParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		opID, progress := p.OpID, func(rpcproto.Progress) {}
		if c.Op != nil {
			opID, progress = c.Op.ID, c.Op.Report
		}
		return r.CreateCopy(c.Context, p, opID, progress)
	})
	s.Handle(rpcproto.MethodWorkspaceInfo, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceIDParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.Info(c.Context, p.WorkspaceID)
	})
	s.Handle(rpcproto.MethodWorkspaceFind, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceFindParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.Find(c.Context, p.Path)
	})
	s.Handle(rpcproto.MethodWorkspaceRefresh, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceRefreshParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		var progress ScanProgress
		if c.Op != nil {
			progress = c.Op.Report
		}
		return rpcproto.Empty{}, r.Refresh(c.Context, p.WorkspaceID, p.Paths, p.Rehash, progress)
	})
	s.Handle(rpcproto.MethodStatusGet, func(c *rpc.Call) (any, error) {
		var p rpcproto.StatusParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.Status(c.Context, p)
	})
	s.Handle(rpcproto.MethodChangesList, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceIDParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.Changes(c.Context, p.WorkspaceID)
	})
	s.Handle(rpcproto.MethodIncomingList, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceIDParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.Incoming(p.WorkspaceID)
	})
	s.Handle(rpcproto.MethodSyncRun, func(c *rpc.Call) (any, error) {
		var p rpcproto.SyncParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		opID, progress := p.OpID, func(rpcproto.Progress) {}
		if c.Op != nil {
			opID, progress = c.Op.ID, c.Op.Report
		}
		return r.Sync(c.Context, p, opID, progress)
	})
	s.Handle(rpcproto.MethodCommitCreate, func(c *rpc.Call) (any, error) {
		var p rpcproto.CommitParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		opID, progress := p.OpID, func(rpcproto.Progress) {}
		if c.Op != nil {
			opID, progress = c.Op.ID, c.Op.Report
		}
		return r.Commit(c.Context, p, opID, progress)
	})
	s.Handle(rpcproto.MethodCommitDiscardPending, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceIDParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.DiscardPending(c.Context, p)
	})
	s.Handle(rpcproto.MethodLocksList, func(c *rpc.Call) (any, error) {
		var p rpcproto.LocksListParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.Locks(c.Context, p)
	})
	s.Handle(rpcproto.MethodLocksAcquire, func(c *rpc.Call) (any, error) {
		var p rpcproto.LocksAcquireParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.AcquireLocks(c.Context, p)
	})
	s.Handle(rpcproto.MethodLocksRelease, func(c *rpc.Call) (any, error) {
		var p rpcproto.LocksReleaseParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.ReleaseLocks(c.Context, p)
	})
	s.Handle(rpcproto.MethodChangesRevert, func(c *rpc.Call) (any, error) {
		var p rpcproto.RevertParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		opID, progress := p.OpID, func(rpcproto.Progress) {}
		if c.Op != nil {
			opID, progress = c.Op.ID, c.Op.Report
		}
		return r.Revert(c.Context, p, opID, progress)
	})
	for method, exclude := range map[string]bool{rpcproto.MethodChangesExclude: true, rpcproto.MethodChangesInclude: false} {
		s.Handle(method, func(c *rpc.Call) (any, error) {
			var p rpcproto.PathsParams
			if err := c.Params(&p); err != nil {
				return nil, err
			}
			return rpcproto.Empty{}, r.Exclude(c.Context, p, exclude)
		})
	}
	s.Handle(rpcproto.MethodConflictsResolve, func(c *rpc.Call) (any, error) {
		var p rpcproto.ResolveParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		opID, progress := p.OpID, func(rpcproto.Progress) {}
		if c.Op != nil {
			opID, progress = c.Op.ID, c.Op.Report
		}
		return r.Resolve(c.Context, p, opID, progress)
	})
	s.Handle(rpcproto.MethodHistoryList, func(c *rpc.Call) (any, error) {
		var p rpcproto.HistoryListParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.History(c.Context, p)
	})
	s.Handle(rpcproto.MethodHistoryCommit, func(c *rpc.Call) (any, error) {
		var p rpcproto.HistoryCommitParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.HistoryCommit(c.Context, p)
	})
	s.Handle(rpcproto.MethodFilesExportRevision, func(c *rpc.Call) (any, error) {
		var p rpcproto.ExportRevisionParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		var progress func(rpcproto.Progress)
		if c.Op != nil {
			progress = c.Op.Report
		}
		return r.ExportRevision(c.Context, p, progress)
	})
	s.Handle(rpcproto.MethodBranchesList, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceIDParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.Branches(c.Context, p.WorkspaceID)
	})
	s.Handle(rpcproto.MethodBranchesCreate, func(c *rpc.Call) (any, error) {
		var p rpcproto.BranchesCreateParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return r.CreateBranch(c.Context, p)
	})
	s.Handle(rpcproto.MethodBranchesSwitch, func(c *rpc.Call) (any, error) {
		var p rpcproto.BranchesSwitchParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		opID, progress := p.OpID, func(rpcproto.Progress) {}
		if c.Op != nil {
			opID, progress = c.Op.ID, c.Op.Report
		}
		return r.SwitchBranch(c.Context, p, opID, progress)
	})
	s.Handle(rpcproto.MethodWorkspaceRemove, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceRemoveParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return rpcproto.Empty{}, r.Remove(c.Context, p.WorkspaceID, p.DeleteFiles)
	})
}
