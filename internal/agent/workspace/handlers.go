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
	s.Handle(rpcproto.MethodWorkspaceRemove, func(c *rpc.Call) (any, error) {
		var p rpcproto.WorkspaceRemoveParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		return rpcproto.Empty{}, r.Remove(c.Context, p.WorkspaceID, p.DeleteFiles)
	})
}
