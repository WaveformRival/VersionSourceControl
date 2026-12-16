package commits

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"avcs/internal/server/authz"
	"avcs/internal/server/trees"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
)

// DefaultHead returns the head of the default branch.
func (s *Service) DefaultHead(ctx context.Context, acc *authz.Access) (int64, error) {
	var head int64
	err := s.db.Read(ctx).QueryRowContext(ctx,
		`SELECT head_commit_id FROM branches WHERE repo_id = ? AND name_key = ? AND deleted_at IS NULL`,
		acc.RepoID, authz.Key(acc.DefaultBranch)).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, apierr.NewNotFound("branch")
	}
	if err != nil {
		return 0, fmt.Errorf("read the default branch: %w", err)
	}
	return head, nil
}

func (s *Service) rootOf(ctx context.Context, repoID, commitID int64) (hash.Hash, error) {
	var raw []byte
	err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT root_tree FROM commits WHERE repo_id = ? AND id = ?`, repoID, commitID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return hash.Hash{}, apierr.NewNotFound("commit")
	}
	if err != nil {
		return hash.Hash{}, fmt.Errorf("read commit %d: %w", commitID, err)
	}
	return toHash(raw)
}

func checkPrefix(prefix string) (string, error) {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return "", nil
	}
	if err := paths.Validate(prefix); err != nil {
		var ip *paths.InvalidPathError
		if errors.As(err, &ip) {
			return "", apierr.FromInvalidPathError(ip)
		}
		return "", err
	}
	return prefix, nil
}

// Snapshot returns the header of the snapshot of a commit and a walk that
// calls emit for every file in depth-first order (02 §7), below prefix when
// it is not empty. The walk may be started after the answer began.
func (s *Service) Snapshot(ctx context.Context, acc *authz.Access, commitID int64, prefix string) (api.SnapshotHeader, func(func(api.SnapshotEntry) error) error, error) {
	prefix, err := checkPrefix(prefix)
	if err != nil {
		return api.SnapshotHeader{}, nil, err
	}
	root, err := s.rootOf(ctx, acc.RepoID, commitID)
	if err != nil {
		return api.SnapshotHeader{}, nil, err
	}
	walk := func(emit func(api.SnapshotEntry) error) error {
		return s.trees.DiffUnder(ctx, nil, acc.RepoID, hash.Hash{}, root, prefix, func(d trees.DiffEntry) error {
			return emit(api.SnapshotEntry{Path: d.Path, Blob: d.NewBlob, Size: d.Size, Commit: d.Commit})
		})
	}
	return api.SnapshotHeader{CommitID: commitID, RootTree: root}, walk, nil
}

// Diff returns the header of the difference between two commits and a walk
// over it (03 §10). from may be larger than to.
func (s *Service) Diff(ctx context.Context, acc *authz.Access, from, to int64, prefix string) (api.DiffHeader, func(func(api.DiffEntry) error) error, error) {
	prefix, err := checkPrefix(prefix)
	if err != nil {
		return api.DiffHeader{}, nil, err
	}
	a, err := s.rootOf(ctx, acc.RepoID, from)
	if err != nil {
		return api.DiffHeader{}, nil, err
	}
	b, err := s.rootOf(ctx, acc.RepoID, to)
	if err != nil {
		return api.DiffHeader{}, nil, err
	}
	walk := func(emit func(api.DiffEntry) error) error {
		return s.trees.DiffUnder(ctx, nil, acc.RepoID, a, b, prefix, func(d trees.DiffEntry) error {
			e := api.DiffEntry{Path: d.Path, Action: d.Action, Size: d.Size, Commit: d.Commit}
			if d.Action != api.ActionAdd {
				old := d.OldBlob
				e.OldBlob = &old
			}
			if d.Action != api.ActionDelete {
				nb := d.NewBlob
				e.NewBlob = &nb
			} else {
				e.Size, e.Commit = 0, 0
			}
			return emit(e)
		})
	}
	return api.DiffHeader{From: from, To: to}, walk, nil
}

// Tree lists one folder of a commit.
func (s *Service) Tree(ctx context.Context, acc *authz.Access, commitID int64, path string) (*api.TreeResponse, error) {
	path, err := checkPrefix(path)
	if err != nil {
		return nil, err
	}
	root, err := s.rootOf(ctx, acc.RepoID, commitID)
	if err != nil {
		return nil, err
	}
	h, _, found, err := s.trees.Resolve(ctx, nil, acc.RepoID, root, path)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, apierr.NewNotFound("path")
	}
	entries, err := s.trees.Load(ctx, nil, acc.RepoID, h)
	if err != nil {
		return nil, err
	}
	resp := &api.TreeResponse{Entries: api.List[api.TreeItem]{}}
	for _, e := range entries {
		item := api.TreeItem{Name: e.Name, Size: e.Size}
		if e.Type == trees.TypeDir {
			item.Type = api.TreeItemDir
		} else {
			item.Type = api.TreeItemFile
			b, err := hash.Parse(e.Hash)
			if err != nil {
				return nil, fmt.Errorf("entry %q has a bad hash: %w", e.Name, err)
			}
			item.Blob, item.Commit = &b, e.Commit
		}
		resp.Entries = append(resp.Entries, item)
	}
	return resp, nil
}
