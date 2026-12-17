// Package blobs registers and describes the blobs of a repository: a blob is a
// whole file as an ordered list of chunks (docs/plan/02-storage-model.md §5.2,
// 03 §9).
package blobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"avcs/internal/clock"
	"avcs/internal/server/chunks"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
)

const (
	// MaxMissingHashes is the most hashes in blobs/missing.
	MaxMissingHashes = 10000
	// MaxBlobs is the most blobs in one registration request.
	MaxBlobs = 1000
	// MaxChunkRefs is the most chunk references in one registration request.
	MaxChunkRefs = 200000
	// MaxManifests is the most hashes in blobs/manifests.
	MaxManifests = 1000

	// readAhead is how many unpacked chunks the reader may run ahead of the hash.
	readAhead = 4
)

// Service works with blobs.
type Service struct {
	db     *db.DB
	clk    clock.Clock
	chunks *chunks.Store

	beforeInsert func() // a test hook: runs after the hash, before the transaction
}

// New creates the Service.
func New(d *db.DB, clk clock.Clock, cs *chunks.Store) *Service {
	return &Service{db: d, clk: clk, chunks: cs}
}

// Missing returns the hashes that are not blobs of the repository, in the
// order of the request and without repeats.
func (s *Service) Missing(ctx context.Context, repo chunks.Repo, hashes []hash.Hash) ([]hash.Hash, error) {
	if len(hashes) > MaxMissingHashes {
		return nil, apierr.NewValidationFailed("hashes", fmt.Sprintf("не больше %d хешей", MaxMissingHashes))
	}
	out := []hash.Hash{}
	seen := map[hash.Hash]bool{}
	for _, h := range hashes {
		if seen[h] {
			continue
		}
		seen[h] = true
		ok, err := s.exists(ctx, repo, h)
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, h)
		}
	}
	return out, nil
}

func (s *Service) exists(ctx context.Context, repo chunks.Repo, h hash.Hash) (bool, error) {
	var one int
	err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT 1 FROM blobs WHERE repo_id = ? AND hash = ?`, repo.ID, h[:]).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up blob %s: %w", h, err)
	}
	return true, nil
}

// maxFileSizeMB reads the limit of the repository (02 §8.1).
func (s *Service) maxFileSizeMB(ctx context.Context, repo chunks.Repo) (int64, error) {
	var raw string
	if err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT settings_json FROM repos WHERE id = ?`, repo.ID).Scan(&raw); err != nil {
		return 0, fmt.Errorf("read the settings of repository %d: %w", repo.ID, err)
	}
	var st api.RepoSettings
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return 0, fmt.Errorf("decode the settings of repository %d: %w", repo.ID, err)
	}
	return st.MaxFileSizeMB, nil
}

// Register registers the blobs one after another (03 §9). A blob that exists
// is reported as existed. For the others the chunks must exist, the sizes must
// add up, the file must fit the limit of the repository and the BLAKE3 of the
// unpacked chunks in order must be the hash of the blob. The first blob that
// fails ends the request; the blobs before it stay registered.
func (s *Service) Register(ctx context.Context, repo chunks.Repo, blobs []api.Blob) (*api.RegisterBlobsResponse, error) {
	if len(blobs) > MaxBlobs {
		return nil, apierr.NewValidationFailed("blobs", fmt.Sprintf("не больше %d blob в запросе", MaxBlobs))
	}
	refs := 0
	for _, b := range blobs {
		refs += len(b.Chunks)
	}
	if refs > MaxChunkRefs {
		return nil, apierr.NewValidationFailed("blobs", fmt.Sprintf("не больше %d ссылок на чанки в запросе", MaxChunkRefs))
	}
	limitMB, err := s.maxFileSizeMB(ctx, repo)
	if err != nil {
		return nil, err
	}
	resp := &api.RegisterBlobsResponse{Created: api.List[hash.Hash]{}, Existed: api.List[hash.Hash]{}}
	for _, b := range blobs {
		created, err := s.register(ctx, repo, b, limitMB)
		if err != nil {
			return nil, err
		}
		if created {
			resp.Created = append(resp.Created, b.Hash)
		} else {
			resp.Existed = append(resp.Existed, b.Hash)
		}
	}
	return resp, nil
}

func (s *Service) register(ctx context.Context, repo chunks.Repo, b api.Blob, limitMB int64) (bool, error) {
	if ok, err := s.exists(ctx, repo, b.Hash); err != nil || ok {
		return false, err
	}
	if b.Size < 0 || b.Size > limitMB<<20 {
		return false, apierr.NewFileTooLarge(limitMB)
	}
	var sum int64
	for _, c := range b.Chunks {
		if c.Size <= 0 || c.Size > chunks.MaxRawSize {
			return false, apierr.NewValidationFailed("chunks", fmt.Sprintf("размер чанка: от 1 до %d байт", chunks.MaxRawSize))
		}
		sum += c.Size
	}
	if sum != b.Size {
		return false, apierr.NewValidationFailed("size", fmt.Sprintf("сумма размеров чанков (%d) не равна size (%d)", sum, b.Size))
	}

	infos := make([]chunks.Info, len(b.Chunks))
	var missing []hash.Hash
	known := map[hash.Hash]*chunks.Info{}
	for i, c := range b.Chunks {
		if in, ok := known[c.Hash]; ok {
			infos[i] = *in
			continue
		}
		in, err := s.chunks.Info(ctx, repo, c.Hash)
		if err != nil {
			var ae *apierr.Error
			if errors.As(err, &ae) && ae.Code == apierr.NotFound {
				missing = append(missing, c.Hash)
				known[c.Hash] = &chunks.Info{}
				continue
			}
			return false, err
		}
		known[c.Hash] = &in
		infos[i] = in
	}
	if len(missing) > 0 {
		return false, apierr.NewChunkMissing(missing)
	}
	for i, c := range b.Chunks {
		if int64(infos[i].RawSize) != c.Size {
			return false, apierr.NewValidationFailed("chunks", fmt.Sprintf("размер чанка %s не совпадает с сохранённым (%d)", c.Hash, infos[i].RawSize))
		}
	}

	got, err := s.hashChunks(ctx, repo, infos)
	if err != nil {
		return false, err
	}
	if got != b.Hash {
		return false, apierr.NewHashMismatch(b.Hash)
	}

	if s.beforeInsert != nil {
		s.beforeInsert()
	}
	created := false
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO blobs (repo_id, hash, size, chunk_count, committed, created_at) VALUES (?, ?, ?, ?, 0, ?)`,
			repo.ID, b.Hash[:], b.Size, len(b.Chunks), db.FormatTime(s.clk.Now()))
		if err != nil {
			return fmt.Errorf("insert blob %s: %w", b.Hash, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("insert blob %s: %w", b.Hash, err)
		}
		if n == 0 {
			return nil // somebody registered it while we were hashing
		}
		created = true
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO blob_chunks (repo_id, blob_hash, idx, chunk_hash, raw_size) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return fmt.Errorf("prepare the chunks of blob %s: %w", b.Hash, err)
		}
		defer stmt.Close() //nolint:errcheck // closed with the transaction as well
		for i, c := range b.Chunks {
			if _, err := stmt.ExecContext(ctx, repo.ID, b.Hash[:], i, c.Hash[:], c.Size); err != nil {
				return fmt.Errorf("insert chunk %d of blob %s: %w", i, b.Hash, err)
			}
		}
		// GC may have deleted a chunk since the check above: under the write
		// lock its row is checked again, so blob_chunks never names a chunk
		// that is gone (02 §11).
		return lostChunks(ctx, tx, repo, b.Hash)
	})
	return created, err
}

// lostChunksQuery lists the chunks of a blob that have no row. It has no
// DISTINCT: with it SQLite reads the rows through blob_chunks_by_chunk, every
// row of the repository for each blob, and a first commit of many files slows
// down with its square; without it the primary key gives the rows of the blob.
const lostChunksQuery = `SELECT bc.chunk_hash FROM blob_chunks bc
  WHERE bc.repo_id = ? AND bc.blob_hash = ?
    AND NOT EXISTS (SELECT 1 FROM chunks c WHERE c.repo_id = bc.repo_id AND c.hash = bc.chunk_hash)`

// lostChunks returns CHUNK_MISSING when a chunk of the blob has no row.
func lostChunks(ctx context.Context, tx *sql.Tx, repo chunks.Repo, blob hash.Hash) error {
	rows, err := tx.QueryContext(ctx, lostChunksQuery, repo.ID, blob[:])
	if err != nil {
		return fmt.Errorf("check the chunks of blob %s: %w", blob, err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	var lost []hash.Hash
	seen := map[hash.Hash]bool{} // a chunk may repeat in a blob
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return fmt.Errorf("check the chunks of blob %s: %w", blob, err)
		}
		var h hash.Hash
		if len(raw) != len(h) {
			return fmt.Errorf("blob %s names a chunk hash of %d bytes", blob, len(raw))
		}
		copy(h[:], raw)
		if !seen[h] {
			seen[h] = true
			lost = append(lost, h)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("check the chunks of blob %s: %w", blob, err)
	}
	if len(lost) > 0 {
		return apierr.NewChunkMissing(lost)
	}
	return nil
}

// hashChunks returns the BLAKE3 of the unpacked chunks one after another. A
// reader goroutine unpacks the next chunks while this one hashes.
func (s *Service) hashChunks(ctx context.Context, repo chunks.Repo, infos []chunks.Info) (hash.Hash, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type item struct {
		raw []byte
		err error
	}
	ch := make(chan item, readAhead)
	go func() {
		defer close(ch)
		for _, in := range infos {
			raw, err := s.chunks.ReadRaw(repo, in)
			if errors.Is(err, fs.ErrNotExist) {
				// GC removed it after the check: the client uploads it again.
				err = apierr.NewChunkMissing([]hash.Hash{in.Hash})
			}
			select {
			case ch <- item{raw, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	hr := hash.NewHasher()
	for it := range ch {
		if it.err != nil {
			return hash.Hash{}, it.err
		}
		if _, err := hr.Write(it.raw); err != nil {
			return hash.Hash{}, fmt.Errorf("hash a chunk: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return hash.Hash{}, err
	}
	return hr.Sum(), nil
}

// Manifests returns the chunks of the blobs in order; BLOB_MISSING lists every
// blob that is not there.
func (s *Service) Manifests(ctx context.Context, repo chunks.Repo, hashes []hash.Hash) ([]api.Manifest, error) {
	if len(hashes) > MaxManifests {
		return nil, apierr.NewValidationFailed("hashes", fmt.Sprintf("не больше %d хешей", MaxManifests))
	}
	out := make([]api.Manifest, 0, len(hashes))
	var missing []hash.Hash
	for _, h := range hashes {
		m := api.Manifest{Hash: h, Chunks: api.List[api.ManifestChunk]{}}
		err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT size FROM blobs WHERE repo_id = ? AND hash = ?`, repo.ID, h[:]).Scan(&m.Size)
		if errors.Is(err, sql.ErrNoRows) {
			missing = append(missing, h)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read blob %s: %w", h, err)
		}
		if len(missing) == 0 {
			if m.Chunks, err = s.manifestChunks(ctx, repo, h); err != nil {
				return nil, err
			}
			out = append(out, m)
		}
	}
	if len(missing) > 0 {
		return nil, apierr.NewBlobMissing(missing)
	}
	return out, nil
}

func (s *Service) manifestChunks(ctx context.Context, repo chunks.Repo, h hash.Hash) (api.List[api.ManifestChunk], error) {
	rows, err := s.db.Read(ctx).QueryContext(ctx,
		`SELECT bc.chunk_hash, bc.raw_size, c.stored_size, c.compression
		   FROM blob_chunks bc JOIN chunks c ON c.repo_id = bc.repo_id AND c.hash = bc.chunk_hash
		  WHERE bc.repo_id = ? AND bc.blob_hash = ? ORDER BY bc.idx`, repo.ID, h[:])
	if err != nil {
		return nil, fmt.Errorf("read the chunks of blob %s: %w", h, err)
	}
	defer rows.Close() //nolint:errcheck // a read-only cursor; the error of the iteration is checked below
	list := api.List[api.ManifestChunk]{}
	for rows.Next() {
		var (
			c  api.ManifestChunk
			ch []byte
		)
		if err := rows.Scan(&ch, &c.Size, &c.StoredSize, &c.Compression); err != nil {
			return nil, fmt.Errorf("read the chunks of blob %s: %w", h, err)
		}
		copy(c.Hash[:], ch)
		list = append(list, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the chunks of blob %s: %w", h, err)
	}
	return list, nil
}
