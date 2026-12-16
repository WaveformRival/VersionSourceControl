package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"strconv"

	"avcs/internal/server/authz"
	"avcs/internal/server/chunks"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
)

const (
	// putChunkLimit is the largest body of PUT chunks/{hash} (03 §9).
	putChunkLimit = chunks.MaxStoredSize
	// batchUploadLimit is the largest body of chunks/batch-upload (03 §9).
	batchUploadLimit = 64 << 20
)

func repoOf(acc *authz.Access) chunks.Repo { return chunks.Repo{ID: acc.RepoID, UUID: acc.UUID} }

func pathHash(r *http.Request) (hash.Hash, error) {
	h, err := hash.Parse(r.PathValue("hash"))
	if err != nil {
		return hash.Hash{}, apierr.NewValidationFailed("hash", "хеш: 64 шестнадцатеричных символа")
	}
	return h, nil
}

func headerInt(r *http.Request, name string) (int, error) {
	n, err := strconv.Atoi(r.Header.Get(name))
	if err != nil {
		return 0, apierr.NewValidationFailed(name, "заголовок обязателен и должен быть целым числом")
	}
	return n, nil
}

// RegisterChunkRoutes registers the chunk endpoints of 03 §9.
func (s *Server) RegisterChunkRoutes(cs *chunks.Store, az *authz.Service) error {
	routes := []struct {
		pattern string
		opts    Opts
		h       Handler
	}{
		{"POST /api/v1/repos/{repo}/chunks/missing", Opts{}, func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleWriter)
			if err != nil {
				return err
			}
			var req api.HashesRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			missing, err := cs.Missing(r.Context(), repoOf(acc), req.Hashes)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, api.MissingResponse{Missing: api.List[hash.Hash](missing)})
		}},
		{"PUT /api/v1/repos/{repo}/chunks/{hash}", Opts{BodyLimit: putChunkLimit}, func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleWriter)
			if err != nil {
				return err
			}
			h, err := pathHash(r)
			if err != nil {
				return err
			}
			code, err := headerInt(r, api.HeaderCompression)
			if err != nil {
				return err
			}
			raw, err := headerInt(r, api.HeaderRawSize)
			if err != nil {
				return err
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			created, err := cs.Put(r.Context(), repoOf(acc), h, code, raw, body)
			if err != nil {
				return err
			}
			status := http.StatusOK
			if created {
				status = http.StatusCreated
			}
			return WriteJSON(w, status, api.PutChunkResponse{Hash: h, Created: created})
		}},
		{"POST /api/v1/repos/{repo}/chunks/batch-upload", Opts{BodyLimit: batchUploadLimit}, func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleWriter)
			if err != nil {
				return err
			}
			resp, err := cs.PutFrames(r.Context(), repoOf(acc), r.Body)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
		}},
		{"GET /api/v1/repos/{repo}/chunks/{hash}", Opts{}, func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleReader)
			if err != nil {
				return err
			}
			h, err := pathHash(r)
			if err != nil {
				return err
			}
			info, f, err := cs.Open(r.Context(), repoOf(acc), h)
			if err != nil {
				return err
			}
			defer f.Close() //nolint:errcheck // a file opened for reading
			etag := `"` + h.String() + `"`
			hd := w.Header()
			hd.Set("ETag", etag)
			hd.Set("Cache-Control", "private, max-age=31536000, immutable")
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return nil
			}
			hd.Set("Content-Type", "application/octet-stream")
			hd.Set(api.HeaderCompression, strconv.Itoa(info.Compression))
			hd.Set(api.HeaderRawSize, strconv.Itoa(info.RawSize))
			hd.Set("Content-Length", strconv.Itoa(info.StoredSize))
			if _, err := io.Copy(w, f); err != nil {
				return fmt.Errorf("send chunk %s: %w", h, err)
			}
			return nil
		}},
		{"POST /api/v1/repos/{repo}/chunks/batch-download", Opts{}, func(w http.ResponseWriter, r *http.Request) error {
			_, acc, err := require(r, az, api.RoleReader)
			if err != nil {
				return err
			}
			var req api.HashesRequest
			if err := DecodeJSON(r, &req); err != nil {
				return err
			}
			plan, err := cs.PlanDownload(r.Context(), repoOf(acc), req.Hashes)
			if err != nil {
				return err
			}
			w.Header().Set("Content-Type", frames.ContentType)
			w.WriteHeader(http.StatusOK)
			if err := cs.WriteFrames(r.Context(), repoOf(acc), w, plan); err != nil {
				// The answer has begun: the only honest way to tell is a broken connection.
				s.d.Logger.Error("batch-download failed", "request_id", RequestID(r.Context()), "error", err)
				panic(http.ErrAbortHandler)
			}
			return nil
		}},
	}
	for _, rt := range routes {
		if err := s.Handle(rt.pattern, rt.opts, rt.h); err != nil {
			return err
		}
	}
	return nil
}
