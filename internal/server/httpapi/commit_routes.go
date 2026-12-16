package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	"avcs/internal/server/authz"
	"avcs/internal/server/commits"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// commitBodyLimit is the largest body of POST commits (03 §10).
const commitBodyLimit = 64 << 20

// flushEvery is how many NDJSON lines go out between two flushes (03 §10).
const flushEvery = 1000

func commitID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 0 {
		return 0, apierr.NewValidationFailed("id", "номер коммита должен быть неотрицательным числом")
	}
	return id, nil
}

// ndjson writes the lines of a stream. Once the first line is out the status
// cannot change, so a failure of the walk breaks the connection.
type ndjson struct {
	w   http.ResponseWriter
	enc *json.Encoder
	n   int
}

func newNDJSON(w http.ResponseWriter) *ndjson {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	return &ndjson{w: w, enc: json.NewEncoder(w)}
}

func (n *ndjson) line(v any) error {
	if err := n.enc.Encode(v); err != nil {
		return err
	}
	n.n++
	if n.n%flushEvery == 0 {
		return http.NewResponseController(n.w).Flush()
	}
	return nil
}

func (s *Server) streamFailed(r *http.Request, what string, err error) {
	s.d.Logger.Error(what+" failed", "request_id", RequestID(r.Context()), "error", err)
	panic(http.ErrAbortHandler)
}

// RegisterCommitRoutes registers the endpoints of 03 §10.
func (s *Server) RegisterCommitRoutes(cs *commits.Service, az *authz.Service) error {
	type route struct {
		pattern string
		role    api.Role
		opts    Opts
		h       func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error
	}
	routes := []route{
		{"POST /api/v1/repos/{repo}/commits", api.RoleWriter, Opts{BodyLimit: commitBodyLimit}, func(w http.ResponseWriter, r *http.Request, p *Principal, acc *authz.Access) error {
			var req api.CreateCommitRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			resp, created, err := cs.Create(r.Context(), acc, p.UserID, req)
			if err != nil {
				return err
			}
			status := http.StatusOK
			if created {
				status = http.StatusCreated
			}
			return WriteJSON(w, status, resp)
		}},
		{"GET /api/v1/repos/{repo}/commits", api.RoleReader, Opts{}, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			var before *int64
			if r.URL.Query().Has("before") {
				b, err := queryInt(r, "before")
				if err != nil {
					return err
				}
				if b < 0 {
					return apierr.NewValidationFailed("before", "before должен быть номером коммита")
				}
				before = &b
			}
			limit, err := queryInt(r, "limit")
			if err != nil {
				return err
			}
			if limit < 0 || limit > commits.MaxHistoryLimit {
				limit = -1 // rejected by the service with the name of the field
			}
			q := r.URL.Query()
			resp, err := cs.List(r.Context(), acc, commits.HistoryQuery{Branch: q.Get("branch"), Before: before, Limit: int(limit), Path: q.Get("path")})
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
		}},
		{"GET /api/v1/repos/{repo}/commits/{id}", api.RoleReader, Opts{}, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			id, err := commitID(r)
			if err != nil {
				return err
			}
			c, err := cs.Get(r.Context(), acc, id)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, c)
		}},
		{"GET /api/v1/repos/{repo}/commits/{id}/changes", api.RoleReader, Opts{}, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			id, err := commitID(r)
			if err != nil {
				return err
			}
			offset, err := queryInt(r, "offset")
			if err != nil {
				return err
			}
			limit, err := queryInt(r, "limit")
			if err != nil {
				return err
			}
			if limit < 0 || limit > commits.MaxChangesLimit {
				limit = -1
			}
			resp, err := cs.Changes(r.Context(), acc, id, int(offset), int(limit))
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
		}},
		{"GET /api/v1/repos/{repo}/snapshot", api.RoleReader, Opts{}, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			id, err := s.commitParam(r, cs, acc, "commit")
			if err != nil {
				return err
			}
			hdr, walk, err := cs.Snapshot(r.Context(), acc, id, r.URL.Query().Get("prefix"))
			if err != nil {
				return err
			}
			out := newNDJSON(w)
			if err := out.line(hdr); err != nil {
				s.streamFailed(r, "snapshot", err)
			}
			if err := walk(func(e api.SnapshotEntry) error { return out.line(e) }); err != nil {
				s.streamFailed(r, "snapshot", err)
			}
			return nil
		}},
		{"GET /api/v1/repos/{repo}/diff", api.RoleReader, Opts{}, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			from, err := requiredCommit(r, "from")
			if err != nil {
				return err
			}
			to, err := requiredCommit(r, "to")
			if err != nil {
				return err
			}
			hdr, walk, err := cs.Diff(r.Context(), acc, from, to, r.URL.Query().Get("prefix"))
			if err != nil {
				return err
			}
			out := newNDJSON(w)
			if err := out.line(hdr); err != nil {
				s.streamFailed(r, "diff", err)
			}
			if err := walk(func(e api.DiffEntry) error { return out.line(e) }); err != nil {
				s.streamFailed(r, "diff", err)
			}
			return nil
		}},
		{"GET /api/v1/repos/{repo}/tree", api.RoleReader, Opts{}, func(w http.ResponseWriter, r *http.Request, _ *Principal, acc *authz.Access) error {
			id, err := s.commitParam(r, cs, acc, "commit")
			if err != nil {
				return err
			}
			resp, err := cs.Tree(r.Context(), acc, id, r.URL.Query().Get("path"))
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
		}},
	}
	for _, rt := range routes {
		err := s.Handle(rt.pattern, rt.opts, func(w http.ResponseWriter, r *http.Request) error {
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

func requiredCommit(r *http.Request, name string) (int64, error) {
	v := r.URL.Query().Get(name)
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 0 {
		return 0, apierr.NewValidationFailed(name, "параметр "+name+" обязателен: номер коммита")
	}
	return id, nil
}

// commitParam reads the commit of the query; without it the head of the
// default branch is taken.
func (s *Server) commitParam(r *http.Request, cs *commits.Service, acc *authz.Access, name string) (int64, error) {
	if r.URL.Query().Get(name) == "" {
		return cs.DefaultHead(r.Context(), acc)
	}
	return requiredCommit(r, name)
}
