package httpapi

import (
	"net/http"
	"strconv"

	"avcs/internal/server/authz"
	"avcs/internal/server/repos"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// require checks the right of the user of the request to the repository of the path.
func require(r *http.Request, az *authz.Service, need api.Role) (*Principal, *authz.Access, error) {
	p, err := principal(r)
	if err != nil {
		return nil, nil, err
	}
	acc, err := az.Require(r.Context(), authz.Subject{UserID: p.UserID, IsAdmin: p.IsAdmin}, r.PathValue("repo"), need)
	if err != nil {
		return nil, nil, err
	}
	return p, acc, nil
}

func memberUserID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("user_id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, apierr.NewValidationFailed("user_id", "идентификатор пользователя должен быть положительным числом")
	}
	return id, nil
}

// RegisterRepoRoutes registers the endpoints of 03 §6: the repositories and
// their members. The rights come from the matrix of 03 §15.
func (s *Server) RegisterRepoRoutes(rs *repos.Service, az *authz.Service) error {
	normal := Opts{}
	routes := []struct {
		pattern string
		h       Handler
	}{
		{"GET /api/v1/repos", func(w http.ResponseWriter, r *http.Request) error {
			p, err := principal(r)
			if err != nil {
				return err
			}
			list, err := rs.List(r.Context(), authz.Subject{UserID: p.UserID, IsAdmin: p.IsAdmin})
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.ReposResponse{Repos: api.List[api.Repo](list)})
		}},
		{"POST /api/v1/repos", func(w http.ResponseWriter, r *http.Request) error {
			p, err := requireAdmin(r)
			if err != nil {
				return err
			}
			var req api.CreateRepoRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			created, err := rs.Create(r.Context(), p.UserID, req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusCreated, created)
		}},
		{"GET /api/v1/repos/{repo}", func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleReader)
			if err != nil {
				return err
			}
			repo, err := rs.Get(r.Context(), acc)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, repo)
		}},
		{"PATCH /api/v1/repos/{repo}", func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleMaintainer)
			if err != nil {
				return err
			}
			var req api.UpdateRepoRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			// The default branch is changed by an administrator only (03 §6).
			if req.DefaultBranch != nil && !authz.Allows(acc.Role, api.RoleAdmin) {
				return apierr.NewForbidden(api.RoleAdmin)
			}
			repo, err := rs.Update(r.Context(), acc, req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, repo)
		}},
		{"POST /api/v1/repos/{repo}/archive", func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleAdmin)
			if err != nil {
				return err
			}
			var req api.ArchiveRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			repo, err := rs.SetArchived(r.Context(), acc, req.Archived)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, repo)
		}},
		{"DELETE /api/v1/repos/{repo}", func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleAdmin)
			if err != nil {
				return err
			}
			if err := rs.Delete(r.Context(), acc, r.URL.Query().Get("confirm")); err != nil {
				return err
			}
			return noContent(w)
		}},
		{"GET /api/v1/repos/{repo}/members", func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleMaintainer)
			if err != nil {
				return err
			}
			list, err := rs.Members(r.Context(), acc)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.MembersResponse{Members: api.List[api.Member](list)})
		}},
		{"PUT /api/v1/repos/{repo}/members/{user_id}", func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleMaintainer)
			if err != nil {
				return err
			}
			uid, err := memberUserID(r)
			if err != nil {
				return err
			}
			var req api.SetMemberRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			if err := rs.SetMember(r.Context(), acc, uid, req.Role); err != nil {
				return err
			}
			return noContent(w)
		}},
		{"DELETE /api/v1/repos/{repo}/members/{user_id}", func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleMaintainer)
			if err != nil {
				return err
			}
			uid, err := memberUserID(r)
			if err != nil {
				return err
			}
			if err := rs.RemoveMember(r.Context(), acc, uid); err != nil {
				return err
			}
			return noContent(w)
		}},
	}
	for _, rt := range routes {
		if err := s.Handle(rt.pattern, normal, rt.h); err != nil {
			return err
		}
	}
	return nil
}
