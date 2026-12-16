package httpapi

import (
	"net/http"
	"strconv"

	"avcs/internal/server/admin"
	"avcs/internal/server/audit"
	"avcs/internal/server/config"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// queryInt reads an optional integer parameter of the query; 0 when absent.
func queryInt(r *http.Request, name string) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, apierr.NewValidationFailed(name, "параметр "+name+" должен быть целым числом")
	}
	return n, nil
}

// RegisterAdminRoutes registers the endpoints of 03 §12 that exist so far:
// GET /admin/audit. The status and the jobs come with T2.9.
func (s *Server) RegisterAdminRoutes(d *db.DB) error {
	return s.Handle("GET /api/v1/admin/audit", Opts{}, func(w http.ResponseWriter, r *http.Request) error {
		if _, err := requireAdmin(r); err != nil {
			return err
		}
		before, err := queryInt(r, "before")
		if err != nil {
			return err
		}
		limit, err := queryInt(r, "limit")
		if err != nil {
			return err
		}
		if limit < 0 || limit > audit.MaxLimit {
			limit = -1 // rejected by audit.List with the field name
		}
		resp, err := audit.List(r.Context(), d, before, int(limit))
		if err != nil {
			return err
		}
		return WriteJSON(w, http.StatusOK, resp)
	})
}

// maxJobsLimit is the largest page of GET /admin/jobs.
const maxJobsLimit = 100

// RegisterJobRoutes registers GET /admin/status and the endpoints of the jobs
// (03 §12). All of them are for administrators.
func (s *Server) RegisterJobRoutes(svc *admin.Service, cfg *config.Config) error {
	routes := []struct {
		pattern string
		h       func(w http.ResponseWriter, r *http.Request, p *Principal) error
	}{
		{"GET /api/v1/admin/status", func(w http.ResponseWriter, r *http.Request, _ *Principal) error {
			st, err := svc.Status(r.Context())
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, st)
		}},
		{"POST /api/v1/admin/jobs", func(w http.ResponseWriter, r *http.Request, p *Principal) error {
			var req api.CreateJobRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			switch req.Kind {
			case api.JobGC, api.JobFsck:
			case api.JobBackup:
				if cfg.Backup.Dest == "" {
					return apierr.NewValidationFailed("kind", "резервное копирование выключено: не задан backup.dest")
				}
			default:
				return apierr.NewValidationFailed("kind", "вид задачи: gc, fsck или backup")
			}
			j, err := svc.Start(r.Context(), req.Kind, p.UserID)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusAccepted, j)
		}},
		{"GET /api/v1/admin/jobs", func(w http.ResponseWriter, r *http.Request, _ *Principal) error {
			limit, err := queryInt(r, "limit")
			if err != nil {
				return err
			}
			if limit == 0 {
				limit = 20
			}
			if limit < 1 || limit > maxJobsLimit {
				return apierr.NewValidationFailed("limit", "limit: от 1 до 100")
			}
			jobs, err := svc.List(r.Context(), int(limit))
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.JobsResponse{Jobs: jobs})
		}},
		{"GET /api/v1/admin/jobs/{id}", func(w http.ResponseWriter, r *http.Request, _ *Principal) error {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil || id < 1 {
				return apierr.NewNotFound("job")
			}
			j, err := svc.Get(r.Context(), id)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, j)
		}},
	}
	for _, rt := range routes {
		err := s.Handle(rt.pattern, Opts{}, func(w http.ResponseWriter, r *http.Request) error {
			p, err := requireAdmin(r)
			if err != nil {
				return err
			}
			return rt.h(w, r, p)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
