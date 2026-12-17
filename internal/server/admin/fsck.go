package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
		strays                       []stray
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
		rel = filepath.ToSlash(rel)
		parts := strings.Split(rel, "/")
		if len(parts) == 4 {
			if _, ok := known[parts[0]][parts[3]]; ok {
				return nil
			}
		}
		strays = append(strays, stray{path: p, rel: rel})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", objects, err)
	}
	if s.afterWalk != nil {
		s.afterWalk()
	}
	// The server may be running: a chunk uploaded during the walk has its
	// row now. Each file is checked again, and --fix removes it under the
	// write lock, as GC does (02 §11).
	var extra []stray
	if o.Fix {
		// Removed after the walk: the walk must not change the tree it reads.
		if extra, removed, err = s.removeStrays(ctx, strays); err == nil {
			pruneEmptyDirs(objects)
		}
	} else {
		extra, err = s.keepStrays(ctx, s.db.Read(ctx), strays)
	}
	if err != nil {
		return nil, err
	}
	extraCount = int64(len(extra))
	for _, st := range extra {
		add(&extraFiles, st.rel)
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

// stray is a file in objects/ that had no row when it was seen.
type stray struct {
	path string
	rel  string // <uuid>/xx/yy/<hash> for a chunk
}

// rowQuerier is the read pool or a transaction.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// hasRow reports whether the file is a chunk whose row exists now, in any
// repository, one created during the walk too.
func hasRow(ctx context.Context, q rowQuerier, st stray) (bool, error) {
	repoUUID, h, ok := chunkName(st.rel)
	if !ok {
		return false, nil // no row can name it
	}
	var one int
	err := q.QueryRowContext(ctx,
		`SELECT 1 FROM chunks c JOIN repos r ON r.id = c.repo_id WHERE r.uuid = ? AND c.hash = ?`, repoUUID, h[:]).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check the row of %s: %w", st.rel, err)
	}
	return true, nil
}

// chunkName parses <uuid>/xx/yy/<hash>, the name of a chunk file.
func chunkName(rel string) (repoUUID string, h hash.Hash, ok bool) {
	parts := strings.Split(rel, "/")
	if len(parts) != 4 {
		return "", h, false
	}
	h, err := hash.Parse(parts[3])
	if err != nil || parts[1] != parts[3][:2] || parts[2] != parts[3][2:4] {
		return "", h, false
	}
	return parts[0], h, true
}

// keepStrays returns the files that still have no row.
func (s *Service) keepStrays(ctx context.Context, q rowQuerier, strays []stray) ([]stray, error) {
	var out []stray
	for _, st := range strays {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ok, err := hasRow(ctx, q, st)
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, st)
		}
	}
	return out, nil
}

// removeStrays removes the files that still have no row, gcFileBatch of them
// in one write transaction. It returns the files without a row and how many
// of them are gone.
func (s *Service) removeStrays(ctx context.Context, strays []stray) (extra []stray, removed int64, err error) {
	for part := range slices.Chunk(strays, gcFileBatch) {
		var gone []stray
		err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
			var err error
			if gone, err = s.keepStrays(ctx, tx, part); err != nil {
				return err
			}
			for _, st := range gone {
				if err := os.Remove(st.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return fmt.Errorf("remove %s: %w", st.path, err)
				}
			}
			return nil
		})
		if err != nil {
			return nil, removed, err
		}
		extra = append(extra, gone...)
		removed += int64(len(gone))
	}
	return extra, removed, nil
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
