package httpapi

import (
	"net/http"
	"strconv"

	"avcs/internal/server/audit"
	"avcs/internal/server/db"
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
