package testutil

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/core/chunker"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

// RegisterWorkspace registers a working copy of the administrator.
func (s *TestServer) RegisterWorkspace(t *testing.T, repo, id string) {
	t.Helper()
	s.do(t, s.AdminToken, http.MethodPost, "/api/v1/repos/"+repo+"/workspaces",
		map[string]string{"id": id, "name": "second", "host_name": "PC-B", "root_path": `D:\copy-b`, "branch": "main"}, nil)
}

// Change is a change of a file of a commit: Old nil adds it, New nil deletes it.
type Change struct {
	Path     string
	Old, New *string
}

// Commit uploads the new contents and commits the changes to main from a new
// working copy; it returns the id of the commit.
func (s *TestServer) Commit(t *testing.T, repo, message string, changes ...Change) int64 {
	t.Helper()
	ws := uuid.NewString()
	s.RegisterWorkspace(t, repo, ws)
	req := api.CreateCommitRequest{RequestID: uuid.NewString(), Branch: "main", WorkspaceID: ws, Message: message}
	for _, c := range changes {
		cc := api.CommitChange{Path: c.Path, Action: api.ActionModify}
		if c.Old == nil {
			cc.Action = api.ActionAdd
		} else {
			h := hash.Sum([]byte(*c.Old))
			cc.BaseBlob = &h
		}
		if c.New == nil {
			cc.Action = api.ActionDelete
		} else {
			h := s.upload(t, repo, *c.New)
			cc.NewBlob, cc.Size = &h, int64(len(*c.New))
		}
		req.Changes = append(req.Changes, cc)
	}
	var res struct {
		Commit api.Commit `json:"commit"`
	}
	s.do(t, s.AdminToken, http.MethodPost, "/api/v1/repos/"+repo+"/commits", req, &res)
	return res.Commit.ID
}

// upload stores a content as a blob, chunked and compressed as the agent does it.
func (s *TestServer) upload(t *testing.T, repo, content string) hash.Hash {
	t.Helper()
	var chunks []map[string]any
	blob, _, err := chunker.Split(t.Context(), strings.NewReader(content), func(c chunker.Chunk, data []byte) error {
		stored, code := compress.Encode(data)
		s.putChunk(t, repo, c.Hash, code, len(data), stored)
		chunks = append(chunks, map[string]any{"h": c.Hash, "s": c.Size})
		return nil
	})
	require.NoError(t, err)
	if chunks == nil {
		chunks = []map[string]any{}
	}
	s.do(t, s.AdminToken, http.MethodPost, "/api/v1/repos/"+repo+"/blobs", map[string]any{"blobs": []map[string]any{{
		"hash": blob, "size": len(content), "chunks": chunks,
	}}}, nil)
	return blob
}

func (s *TestServer) putChunk(t *testing.T, repo string, h hash.Hash, code, size int, stored []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		s.URL+"/api/v1/repos/"+repo+"/chunks/"+h.String(), bytes.NewReader(stored))
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, clientHeader)
	req.Header.Set("Authorization", "Bearer "+s.AdminToken)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-AVCS-Compression", strconv.Itoa(code))
	req.Header.Set("X-AVCS-Raw-Size", strconv.Itoa(size))
	resp, err := s.http.Do(req)
	require.NoError(t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Less(t, resp.StatusCode, 300, "upload a chunk: %s", data)
}

// Lock locks a file of main for the administrator from a new working copy.
func (s *TestServer) Lock(t *testing.T, repo, path, content string) {
	t.Helper()
	ws := uuid.NewString()
	s.RegisterWorkspace(t, repo, ws)
	base := hash.Sum([]byte(content))
	s.do(t, s.AdminToken, http.MethodPost, "/api/v1/repos/"+repo+"/locks", api.AcquireLocksRequest{
		WorkspaceID: ws, Branch: "main", Items: api.List[api.LockItem]{{Path: path, BaseBlob: &base}},
	}, nil)
}

// Snapshot returns the blobs of the files of a commit, by path.
func (s *TestServer) Snapshot(t *testing.T, repo string, commit int64) map[string]hash.Hash {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		s.URL+"/api/v1/repos/"+repo+"/snapshot?commit="+strconv.FormatInt(commit, 10), nil)
	require.NoError(t, err)
	req.Header.Set(api.HeaderClient, clientHeader)
	req.Header.Set("Authorization", "Bearer "+s.AdminToken)
	resp, err := s.http.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	dec := json.NewDecoder(resp.Body)
	var header api.SnapshotHeader
	require.NoError(t, dec.Decode(&header))
	out := map[string]hash.Hash{}
	for dec.More() {
		var e api.SnapshotEntry
		require.NoError(t, dec.Decode(&e))
		out[e.Path] = e.Blob
	}
	return out
}

// Backup copies the data of the server, which is stopped meanwhile.
func (s *TestServer) Backup(t *testing.T) (dir string) {
	t.Helper()
	s.Stop()
	dir = filepath.Join(t.TempDir(), "backup")
	require.NoError(t, os.CopyFS(dir, os.DirFS(s.cfg.Storage.DataDir)))
	s.Start(t)
	return dir
}

// Restore replaces the data of the server with a Backup.
func (s *TestServer) Restore(t *testing.T, dir string) {
	t.Helper()
	s.Stop()
	require.NoError(t, os.RemoveAll(s.cfg.Storage.DataDir))
	require.NoError(t, os.CopyFS(s.cfg.Storage.DataDir, os.DirFS(dir)))
	s.Start(t)
}

// SetRepoSettings changes the settings of a repository.
func (s *TestServer) SetRepoSettings(t *testing.T, repo string, change func(*api.RepoSettings)) {
	t.Helper()
	var r api.Repo
	s.do(t, s.AdminToken, http.MethodGet, "/api/v1/repos/"+repo, nil, &r)
	change(&r.Settings)
	s.do(t, s.AdminToken, http.MethodPatch, "/api/v1/repos/"+repo, api.UpdateRepoRequest{Settings: &r.Settings}, nil)
}
