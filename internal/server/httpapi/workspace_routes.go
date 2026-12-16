package httpapi

import (
	"net/http"

	"avcs/internal/server/authz"
	"avcs/internal/server/workspaces"
	"avcs/pkg/api"
)

// RegisterWorkspaceRoutes registers the endpoints of 03 §8.
func (s *Server) RegisterWorkspaceRoutes(ws *workspaces.Service, az *authz.Service) error {
	type route struct {
		pattern string
		h       func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error
	}
	routes := []route{
		{"POST /api/v1/repos/{repo}/workspaces", func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			var req api.RegisterWorkspaceRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			res, created, err := ws.Register(r.Context(), acc, p.UserID, req)
			if err != nil {
				return err
			}
			status := http.StatusOK
			if created {
				status = http.StatusCreated
			}
			return WriteJSON(w, status, res)
		}},
		{"GET /api/v1/repos/{repo}/workspaces", func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			list, err := ws.List(r.Context(), acc, p.UserID, r.URL.Query().Get("all") == "1")
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.WorkspacesResponse{Workspaces: list})
		}},
		{"PATCH /api/v1/repos/{repo}/workspaces/{id}", func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			var req api.UpdateWorkspaceRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			res, err := ws.Update(r.Context(), acc, p.UserID, r.PathValue("id"), req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, res)
		}},
		{"DELETE /api/v1/repos/{repo}/workspaces/{id}", func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			if err := ws.Delete(r.Context(), acc, p.UserID, r.PathValue("id")); err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}},
	}
	for _, rt := range routes {
		err := s.Handle(rt.pattern, Opts{}, func(w http.ResponseWriter, r *http.Request) error {
			p, acc, err := require(r, az, api.RoleReader)
			if err != nil {
				return err
			}
			return rt.h(w, r, p, acc)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
