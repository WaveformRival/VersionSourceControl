package rpc

import (
	"errors"

	"avcs/internal/agent/store"
	"avcs/pkg/rpcproto"
)

// registerBuiltin adds the methods that belong to the skeleton of the agent.
func (s *Server) registerBuiltin() {
	s.Handle(rpcproto.MethodAgentHello, func(c *Call) (any, error) {
		var p rpcproto.HelloParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		if !p.Client.Valid() {
			return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "client: desktop, ue-plugin или dev")
		}
		c.SetClient(p.Client)
		return rpcproto.HelloResult{AgentVersion: s.o.Version, Protocol: Protocol, PID: s.o.PID}, nil
	})

	s.Handle(rpcproto.MethodAgentShutdown, func(c *Call) (any, error) {
		if s.o.Shutdown != nil {
			c.After(s.o.Shutdown)
		}
		return rpcproto.Empty{}, nil
	})

	s.Handle(rpcproto.MethodAgentSettingsGet, func(c *Call) (any, error) {
		return s.o.Settings.Settings(c.Context)
	})
	s.Handle(rpcproto.MethodAgentSettingsSet, func(c *Call) (any, error) {
		var p rpcproto.SettingsPatch
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		cur, err := s.o.Settings.Patch(c.Context, p)
		var ve *store.ValidationError
		if errors.As(err, &ve) {
			return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "Настройка "+ve.Field+": "+ve.Reason)
		}
		if err != nil {
			return nil, err
		}
		if s.o.ApplySettings != nil {
			if err := s.o.ApplySettings(cur); err != nil {
				s.log.Warn("apply the settings", "error", err)
				return nil, rpcproto.NewError(rpcproto.CodeInternal,
					"Настройки сохранены, но автозапуск изменить не удалось")
			}
		}
		return cur, nil
	})

	s.Handle(rpcproto.MethodOpsCancel, func(c *Call) (any, error) {
		var p rpcproto.OpCancelParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		if p.OpID == "" {
			return nil, rpcproto.NewError(rpcproto.CodeInvalidParams, "Не указан op_id")
		}
		// An operation that has just ended is not an error: the caller wanted it stopped, and it is.
		s.o.Ops.Cancel(p.OpID)
		return rpcproto.Empty{}, nil
	})
	s.Handle(rpcproto.MethodOpsList, func(*Call) (any, error) {
		return rpcproto.OpsResult{Ops: s.o.Ops.List()}, nil
	})

	s.Handle(rpcproto.MethodEventsSubscribe, func(c *Call) (any, error) {
		var p rpcproto.SubscribeParams
		if err := c.Params(&p); err != nil {
			return nil, err
		}
		c.Stream(s.o.Hub.Subscribe(p.WorkspaceIDs))
		return rpcproto.Empty{}, nil
	})
}
