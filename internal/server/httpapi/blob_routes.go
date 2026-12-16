package httpapi

import (
	"net/http"

	"avcs/internal/server/authz"
	"avcs/internal/server/blobs"
	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

// RegisterBlobRoutes registers the blob endpoints of 03 §9.
func (s *Server) RegisterBlobRoutes(bs *blobs.Service, az *authz.Service) error {
	routes := []struct {
		pattern string
		role    api.Role
		h       func(w http.ResponseWriter, r *http.Request, acc *authz.Access) error
	}{
		{"POST /api/v1/repos/{repo}/blobs/missing", api.RoleWriter, func(w http.ResponseWriter, r *http.Request, acc *authz.Access) error {
			var req api.HashesRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			missing, err := bs.Missing(r.Context(), repoOf(acc), req.Hashes)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.MissingResponse{Missing: api.List[hash.Hash](missing)})
		}},
		{"POST /api/v1/repos/{repo}/blobs", api.RoleWriter, func(w http.ResponseWriter, r *http.Request, acc *authz.Access) error {
			var req api.RegisterBlobsRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			resp, err := bs.Register(r.Context(), repoOf(acc), req.Blobs)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
		}},
		{"POST /api/v1/repos/{repo}/blobs/manifests", api.RoleReader, func(w http.ResponseWriter, r *http.Request, acc *authz.Access) error {
			var req api.HashesRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			list, err := bs.Manifests(r.Context(), repoOf(acc), req.Hashes)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.ManifestsResponse{Manifests: api.List[api.Manifest](list)})
		}},
	}
	for _, rt := range routes {
		err := s.Handle(rt.pattern, Opts{}, func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, rt.role)
			if err != nil {
				return err
			}
			return rt.h(w, r, acc)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
