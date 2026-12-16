package httpapi

import (
	"net/http"

	"avcs/internal/server/authz"
	"avcs/internal/server/branches"
	"avcs/pkg/api"
)

// RegisterBranchRoutes registers the endpoints of 03 §7.
func (s *Server) RegisterBranchRoutes(bs *branches.Service, az *authz.Service) error {
	type route struct {
		pattern string
		role    api.Role
		h       func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error
	}
	routes := []route{
		{"GET /api/v1/repos/{repo}/branches", api.RoleReader, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			list, err := bs.List(r.Context(), acc)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.BranchesResponse{Branches: list})
		}},
		{"POST /api/v1/repos/{repo}/branches", api.RoleWriter, func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			var req api.CreateBranchRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			b, err := bs.Create(r.Context(), acc, p.UserID, req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusCreated, b)
		}},
		{"PATCH /api/v1/repos/{repo}/branches/{branch}", api.RoleMaintainer, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			var req api.UpdateBranchRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			b, err := bs.SetProtected(r.Context(), acc, r.PathValue("branch"), req.Protected)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, b)
		}},
		{"DELETE /api/v1/repos/{repo}/branches/{branch}", api.RoleMaintainer, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			if err := bs.Delete(r.Context(), acc, r.PathValue("branch")); err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}},
	}
	for _, rt := range routes {
		err := s.Handle(rt.pattern, Opts{}, func(w http.ResponseWriter, r *http.Request) error {
			p, acc, err := require(r, az, rt.role)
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
