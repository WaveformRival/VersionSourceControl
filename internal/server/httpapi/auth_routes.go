package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"avcs/internal/server/auth"
	"avcs/internal/server/users"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// authBodyLimit is the largest body of the requests with passwords: they are
// small, and a password is hashed with a costly function.
const authBodyLimit = 64 << 10

// NewAuthenticator makes the Authenticator of the server out of the
// authentication service.
func NewAuthenticator(svc *auth.Service) Authenticator {
	return authenticator{svc}
}

type authenticator struct{ svc *auth.Service }

func (a authenticator) Authenticate(ctx context.Context, token string) (*Principal, error) {
	id, err := a.svc.Authenticate(ctx, token)
	if err != nil {
		return nil, err
	}
	return &Principal{UserID: id.UserID, TokenID: id.TokenID, IsAdmin: id.IsAdmin, MustChangePassword: id.MustChangePassword}, nil
}

func (p *Principal) identity() auth.Identity {
	return auth.Identity{UserID: p.UserID, TokenID: p.TokenID, IsAdmin: p.IsAdmin, MustChangePassword: p.MustChangePassword}
}

// principal returns the user of an authenticated route.
func principal(r *http.Request) (*Principal, error) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		return nil, apierr.NewUnauthenticated()
	}
	return p, nil
}

// requireAdmin returns the user of the request if they are an administrator.
func requireAdmin(r *http.Request) (*Principal, error) {
	p, err := principal(r)
	if err != nil {
		return nil, err
	}
	if !p.IsAdmin {
		return nil, apierr.NewForbidden(api.RoleAdmin)
	}
	return p, nil
}

func noContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func userID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, apierr.NewValidationFailed("id", "идентификатор пользователя должен быть положительным числом")
	}
	return id, nil
}

// RegisterAuthRoutes registers the endpoints of 03 §4–§5: login, logout, /me,
// the change of the own password, the list of users and the administration of
// users. The routes that a user with a temporary password may call are marked
// AllowPasswordChange: all the others answer PASSWORD_CHANGE_REQUIRED.
func (s *Server) RegisterAuthRoutes(a *auth.Service, u *users.Service) error {
	own := Opts{BodyLimit: authBodyLimit, AllowPasswordChange: true}
	normal := Opts{BodyLimit: authBodyLimit}
	routes := []struct {
		pattern string
		opts    Opts
		h       Handler
	}{
		{"POST /api/v1/auth/login", Opts{Public: true, BodyLimit: authBodyLimit}, func(w http.ResponseWriter, r *http.Request) error {
			var req api.LoginRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			resp, err := a.Login(r.Context(), req, remoteHost(r.RemoteAddr))
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
		}},
		{"POST /api/v1/auth/logout", own, func(w http.ResponseWriter, r *http.Request) error {
			p, err := principal(r)
			if err != nil {
				return err
			}
			if err := a.Logout(r.Context(), p.TokenID); err != nil {
				return err
			}
			return noContent(w)
		}},
		{"GET /api/v1/me", own, func(w http.ResponseWriter, r *http.Request) error {
			p, err := principal(r)
			if err != nil {
				return err
			}
			me, err := u.Get(r.Context(), p.UserID)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, me)
		}},
		{"POST /api/v1/me/password", own, func(w http.ResponseWriter, r *http.Request) error {
			p, err := principal(r)
			if err != nil {
				return err
			}
			var req api.ChangePasswordRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			if err := a.ChangePassword(r.Context(), p.identity(), req); err != nil {
				return err
			}
			return noContent(w)
		}},
		{"GET /api/v1/users", normal, func(w http.ResponseWriter, r *http.Request) error {
			list, err := u.ListShort(r.Context())
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.UsersShortResponse{Users: api.List[api.UserShort](list)})
		}},
		{"GET /api/v1/admin/users", normal, func(w http.ResponseWriter, r *http.Request) error {
			if _, err := requireAdmin(r); err != nil {
				return err
			}
			list, err := u.List(r.Context())
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.UsersResponse{Users: api.List[api.User](list)})
		}},
		{"POST /api/v1/admin/users", normal, func(w http.ResponseWriter, r *http.Request) error {
			if _, err := requireAdmin(r); err != nil {
				return err
			}
			var req api.CreateUserRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			created, err := u.Create(r.Context(), req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusCreated, created)
		}},
		{"PATCH /api/v1/admin/users/{id}", normal, func(w http.ResponseWriter, r *http.Request) error {
			p, err := requireAdmin(r)
			if err != nil {
				return err
			}
			id, err := userID(r)
			if err != nil {
				return err
			}
			var req api.UpdateUserRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			updated, err := u.Update(r.Context(), p.UserID, id, req)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, updated)
		}},
		{"POST /api/v1/admin/users/{id}/password", normal, func(w http.ResponseWriter, r *http.Request) error {
			if _, err := requireAdmin(r); err != nil {
				return err
			}
			id, err := userID(r)
			if err != nil {
				return err
			}
			var req api.SetPasswordRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			if err := u.SetPassword(r.Context(), id, req); err != nil {
				return err
			}
			return noContent(w)
		}},
	}
	for _, rt := range routes {
		if err := s.Handle(rt.pattern, rt.opts, rt.h); err != nil {
			return err
		}
	}
	return nil
}
