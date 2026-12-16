package httpapi

import (
	"net/http"

	"avcs/internal/server/authz"
	"avcs/internal/server/locks"
	"avcs/pkg/api"
)

// RegisterLockRoutes registers the endpoints of 03 §11.
func (s *Server) RegisterLockRoutes(ls *locks.Service, az *authz.Service) error {
	type route struct {
		pattern string
		role    api.Role
		h       func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error
	}
	routes := []route{
		{"GET /api/v1/repos/{repo}/locks", api.RoleReader, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			q := r.URL.Query()
			list, err := ls.List(r.Context(), acc, q.Get("prefix"), q.Get("user"))
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.LocksResponse{Locks: list})
		}},
		{"POST /api/v1/repos/{repo}/locks", api.RoleWriter, func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			var req api.AcquireLocksRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			list, err := ls.Acquire(r.Context(), acc, p.UserID, req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.LocksResponse{Locks: list})
		}},
		// force needs the maintainer role: the service checks it, the route needs the writer.
		{"POST /api/v1/repos/{repo}/locks/release", api.RoleWriter, func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			var req api.ReleaseLocksRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			resp, err := ls.Release(r.Context(), acc, p.UserID, req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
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
