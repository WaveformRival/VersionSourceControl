// Package trees implements the Merkle trees of a repository
// (docs/plan/02-storage-model.md §5.3, §6, §7): the canonical encoding, the
// storage in the table trees with a memory-bound cache, the application of the
// changes of a commit (Apply) and the comparison of two trees (Diff).
package trees

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"avcs/internal/server/db"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

// Entry types.
const (
	TypeFile = "f"
	TypeDir  = "d"
)

// DefaultCacheBytes is the size of the cache of decoded trees (02 §5.3).
const DefaultCacheBytes = 128 << 20

// Entry is a record of a tree.
type Entry struct {
	// Name is the name of the segment in its original case.
	Name string `json:"n"`
	// Type is "f" for a file and "d" for a folder.
	Type string `json:"t"`
	// Hash is hex: the blob of a file or the tree of a folder.
	Hash string `json:"h"`
	// Size is the size of the file, or the sum of the sizes of all files below a folder.
	Size int64 `json:"s"`
	// Commit is, for a file, the commit in which this version appeared at this path; 0 for a folder.
	Commit int64 `json:"c"`
}

// Encode returns the canonical encoding of the entries (sorted by name,
// byte-wise, in standard encoding/json) and its BLAKE3 hash. The slice is
// sorted in place. The empty tree is "[]".
func Encode(entries []Entry) ([]byte, hash.Hash, error) {
	if entries == nil {
		entries = []Entry{}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	data, err := json.Marshal(entries)
	if err != nil {
		return nil, hash.Hash{}, fmt.Errorf("encode a tree: %w", err)
	}
	return data, hash.Sum(data), nil
}

// EmptyHash is the hash of the empty tree.
func EmptyHash() hash.Hash { return hash.Sum([]byte("[]")) }

// Querier is what Load needs: a transaction or a connection.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Store loads trees from the database, keeping decoded ones in a cache.
type Store struct {
	db    *db.DB
	cache *lru
}

// New creates the Store. cacheBytes bounds the memory of the cache by an
// estimate of the size of the decoded trees; zero means DefaultCacheBytes.
func New(d *db.DB, cacheBytes int64) *Store {
	if cacheBytes <= 0 {
		cacheBytes = DefaultCacheBytes
	}
	return &Store{db: d, cache: newLRU(cacheBytes)}
}

// CacheBytes returns the estimated size of the cache now.
func (s *Store) CacheBytes() int64 { return s.cache.size() }

// ErrTreeMissing means that a tree that is referred to is not in the database.
var ErrTreeMissing = errors.New("tree is missing")

// Load returns the entries of a tree. The zero hash is the empty tree. The
// result is shared with the cache and must not be changed. q may be nil, then
// the read connections are used.
func (s *Store) Load(ctx context.Context, q Querier, repoID int64, h hash.Hash) ([]Entry, error) {
	if h.IsZero() {
		return nil, nil
	}
	key := cacheKey{repoID, h}
	if e, ok := s.cache.get(key); ok {
		return e, nil
	}
	if q == nil {
		q = s.db.Read(ctx)
	}
	var data []byte
	err := q.QueryRowContext(ctx, `SELECT data FROM trees WHERE repo_id = ? AND hash = ?`, repoID, h[:]).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrTreeMissing, h)
	}
	if err != nil {
		return nil, fmt.Errorf("read tree %s: %w", h, err)
	}
	raw, err := compress.DecodeFrame(data)
	if err != nil {
		return nil, fmt.Errorf("unpack tree %s: %w", h, err)
	}
	var entries []Entry
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil {
		return nil, fmt.Errorf("decode tree %s: %w", h, err)
	}
	s.cache.add(key, entries)
	return entries, nil
}

// put stores an encoded tree in zstd (code 1 always, 02 §5.3).
func put(ctx context.Context, tx *sql.Tx, repoID int64, h hash.Hash, data []byte) error {
	packed, err := compress.EncodeZstd(data)
	if err != nil {
		return fmt.Errorf("compress tree %s: %w", h, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO trees (repo_id, hash, data) VALUES (?, ?, ?)`, repoID, h[:], packed); err != nil {
		return fmt.Errorf("store tree %s: %w", h, err)
	}
	return nil
}

func parseHash(e Entry) (hash.Hash, error) {
	h, err := hash.Parse(e.Hash)
	if err != nil {
		return hash.Hash{}, fmt.Errorf("entry %q of a tree has a bad hash: %w", e.Name, err)
	}
	return h, nil
}
