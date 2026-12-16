package admin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"avcs/pkg/api"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

// FsckOptions are the flags of fsck.
type FsckOptions struct {
	// Deep reads every chunk and checks its hash.
	Deep bool
	// Fix removes the files that have no row.
	Fix bool
}

// maxListed bounds the lists in the result of fsck.
const maxListed = 100

// Fsck compares the chunks table with the files in objects/ (02 §11). The
// result lists what is wrong; ErrProblems is returned when a chunk is missing
// or corrupt, or an extra file stays (without Fix).
func (s *Service) Fsck(ctx context.Context, o FsckOptions) (api.Object, error) {
	type repo struct {
		id   int64
		uuid string
	}
	rows, err := s.db.Read(ctx).QueryContext(ctx, `SELECT id, uuid FROM repos ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	var repos []repo
	for rows.Next() {
		var r repo
		if err := rows.Scan(&r.id, &r.uuid); err != nil {
			_ = rows.Close() // already failing
			return nil, fmt.Errorf("scan a repository: %w", err)
		}
		repos = append(repos, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close() // already failing
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}

	var (
		checked                      int64
		missing, corrupt, extraFiles []string
		extraCount, removed          int64
		strays                       []string
		known                        = map[string]map[string]struct{}{} // uuid → hex of the chunks that have a row
	)
	add := func(list *[]string, v string) {
		if len(*list) < maxListed {
			*list = append(*list, v)
		}
	}
	for _, r := range repos {
		known[r.uuid] = map[string]struct{}{}
		crows, err := s.db.Read(ctx).QueryContext(ctx, `SELECT hash, raw_size, stored_size, compression FROM chunks WHERE repo_id = ?`, r.id)
		if err != nil {
			return nil, fmt.Errorf("list chunks of repository %d: %w", r.id, err)
		}
		for crows.Next() {
			var (
				raw                  []byte
				rawSize, stored, cod int
			)
			if err := crows.Scan(&raw, &rawSize, &stored, &cod); err != nil {
				_ = crows.Close() // already failing
				return nil, fmt.Errorf("scan a chunk: %w", err)
			}
			if err := ctx.Err(); err != nil {
				_ = crows.Close() // already failing
				return nil, err
			}
			h, err := toHash(raw)
			if err != nil {
				_ = crows.Close() // already failing
				return nil, err
			}
			known[r.uuid][h.String()] = struct{}{}
			checked++
			name := r.uuid + "/" + h.String()
			path := s.chunks.Path(r.uuid, h)
			data, err := readChunk(path, o.Deep, stored)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				add(&missing, name)
			case err != nil:
				add(&corrupt, name)
			case o.Deep:
				if bad := verify(h, data, cod, rawSize); bad != nil {
					add(&corrupt, name)
				}
			}
		}
		if err := crows.Err(); err != nil {
			_ = crows.Close() // already failing
			return nil, fmt.Errorf("list chunks of repository %d: %w", r.id, err)
		}
		if err := crows.Close(); err != nil {
			return nil, err
		}
	}
	// Files without a row.
	objects := s.chunks.ObjectsDir()
	err = filepath.WalkDir(objects, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == objects {
				return nil
			}
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(objects, p)
		if rerr != nil {
			return rerr
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) == 4 {
			if _, ok := known[parts[0]][parts[3]]; ok {
				return nil
			}
		}
		extraCount++
		add(&extraFiles, filepath.ToSlash(rel))
		strays = append(strays, p)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", objects, err)
	}
	if o.Fix {
		// Removed after the walk: the walk must not change the tree it reads.
		for _, p := range strays {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("remove %s: %w", p, err)
			}
			removed++
		}
		pruneEmptyDirs(objects)
	}

	sort.Strings(missing)
	sort.Strings(corrupt)
	sort.Strings(extraFiles)
	res := api.Object{
		"deep": o.Deep, "fix": o.Fix, "chunks_checked": checked,
		"missing": nonNil(missing), "corrupt": nonNil(corrupt),
		"extra_files": extraCount, "extra_files_list": nonNil(extraFiles), "extra_files_removed": removed,
	}
	if len(missing) > 0 || len(corrupt) > 0 || extraCount > removed {
		return res, ErrProblems
	}
	return res, nil
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// readChunk checks that the file is there with the stored size and, when deep,
// returns its bytes.
func readChunk(path string, deep bool, storedSize int) ([]byte, error) {
	if !deep {
		st, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if st.Size() != int64(storedSize) {
			return nil, fmt.Errorf("the file has %d bytes, the row says %d", st.Size(), storedSize)
		}
		return nil, nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // the path is built from a repository uuid and a hash of our own tables
	if err != nil {
		return nil, err
	}
	if len(data) != storedSize {
		return nil, fmt.Errorf("the file has %d bytes, the row says %d", len(data), storedSize)
	}
	return data, nil
}

func verify(h hash.Hash, stored []byte, code, rawSize int) error {
	raw, err := compress.Decode(stored, code, rawSize)
	if err != nil {
		return err
	}
	if hash.Sum(raw) != h {
		return errors.New("hash mismatch")
	}
	return nil
}

// pruneEmptyDirs removes the empty folders under root (not root itself).
func pruneEmptyDirs(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { //nolint:errcheck // best effort: an empty folder is harmless
		if err == nil && d.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // fails when the folder is not empty, which is fine
	}
}
