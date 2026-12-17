package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"avcs/internal/server/db"
	"avcs/internal/server/events"
	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

// Ages of the things that GC deletes (02 §11).
const (
	UncommittedBlobAge = 7 * 24 * time.Hour
	OrphanChunkAge     = 24 * time.Hour
	LoginAttemptsAge   = 30 * 24 * time.Hour
	ExpiredTokenAge    = 30 * 24 * time.Hour
	gcBatch            = 1000
	// gcFileBatch is how many chunk files one write transaction removes: the
	// writers of the server wait for it.
	gcFileBatch = 100
)

type chunkRef struct {
	repoID int64
	uuid   string
	hash   hash.Hash
	size   int64
}

// GC collects the garbage (02 §11) and returns the counts for jobs.result_json.
func (s *Service) GC(ctx context.Context) (api.Object, error) {
	now := s.clk.Now()
	res := api.Object{}

	// 1. Blobs that nobody committed for a week.
	var blobs int64
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		cut := db.FormatTime(now.Add(-UncommittedBlobAge))
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM blob_chunks WHERE EXISTS (SELECT 1 FROM blobs b WHERE b.repo_id = blob_chunks.repo_id AND b.hash = blob_chunks.blob_hash
			   AND b.committed = 0 AND b.created_at < ?)`, cut); err != nil {
			return fmt.Errorf("delete the chunk lists of old blobs: %w", err)
		}
		r, err := tx.ExecContext(ctx, `DELETE FROM blobs WHERE committed = 0 AND created_at < ?`, cut)
		if err != nil {
			return fmt.Errorf("delete old blobs: %w", err)
		}
		blobs, err = r.RowsAffected()
		return err
	})
	if err != nil {
		return res, err
	}
	res["blobs_deleted"] = blobs

	// 2. Chunks without a blob, a day old: rows first, files after.
	var chunkCount, freed, fileErrors int64
	cut := now.Add(-OrphanChunkAge)
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		batch, err := s.orphanChunks(ctx, cut)
		if err != nil {
			return res, err
		}
		if len(batch) == 0 {
			break
		}
		gone, err := s.deleteChunkRows(ctx, batch, cut)
		if err != nil {
			return res, err
		}
		for part := range slices.Chunk(gone, gcFileBatch) {
			n, size, errs, err := s.removeChunkFiles(ctx, part)
			chunkCount, freed, fileErrors = chunkCount+n, freed+size, fileErrors+errs
			if err != nil {
				return res, err
			}
		}
	}
	res["chunks_deleted"] = chunkCount
	res["bytes_freed"] = freed
	res["file_errors"] = fileErrors

	// 4. The tables that only grow.
	evs, err := events.Cleanup(ctx, s.db, now, s.cfg.EventRetention())
	if err != nil {
		return res, err
	}
	res["events_deleted"] = evs
	var attempts, tokens int64
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM login_attempts WHERE at < ?`, db.FormatTime(now.Add(-LoginAttemptsAge)))
		if err != nil {
			return fmt.Errorf("delete old login attempts: %w", err)
		}
		if attempts, err = r.RowsAffected(); err != nil {
			return err
		}
		r, err = tx.ExecContext(ctx, `DELETE FROM tokens WHERE expires_at < ?`, db.FormatTime(now.Add(-ExpiredTokenAge)))
		if err != nil {
			return fmt.Errorf("delete expired tokens: %w", err)
		}
		tokens, err = r.RowsAffected()
		return err
	})
	if err != nil {
		return res, err
	}
	res["login_attempts_deleted"] = attempts
	res["tokens_deleted"] = tokens
	return res, nil
}

func (s *Service) orphanChunks(ctx context.Context, before time.Time) ([]chunkRef, error) {
	rows, err := s.db.Read(ctx).QueryContext(ctx,
		`SELECT c.repo_id, r.uuid, c.hash, c.stored_size FROM chunks c JOIN repos r ON r.id = c.repo_id
		  WHERE c.created_at < ? AND NOT EXISTS (SELECT 1 FROM blob_chunks b WHERE b.repo_id = c.repo_id AND b.chunk_hash = c.hash)
		  LIMIT ?`, db.FormatTime(before), gcBatch)
	if err != nil {
		return nil, fmt.Errorf("find orphan chunks: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor: Err reports failures
	var out []chunkRef
	for rows.Next() {
		var (
			c   chunkRef
			raw []byte
		)
		if err := rows.Scan(&c.repoID, &c.uuid, &raw, &c.size); err != nil {
			return nil, fmt.Errorf("scan an orphan chunk: %w", err)
		}
		if c.hash, err = toHash(raw); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("find orphan chunks: %w", err)
	}
	return out, nil
}

// deleteChunkRows deletes the rows that are still old orphans and returns them.
func (s *Service) deleteChunkRows(ctx context.Context, batch []chunkRef, before time.Time) ([]chunkRef, error) {
	var gone []chunkRef
	cut := db.FormatTime(before)
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		gone = gone[:0]
		for _, c := range batch {
			// The check again: a blob may have been registered since the SELECT.
			r, err := tx.ExecContext(ctx,
				`DELETE FROM chunks WHERE repo_id = ? AND hash = ? AND created_at < ? AND NOT EXISTS
				   (SELECT 1 FROM blob_chunks b WHERE b.repo_id = chunks.repo_id AND b.chunk_hash = chunks.hash)`, c.repoID, c.hash[:], cut)
			if err != nil {
				return fmt.Errorf("delete the row of chunk %s: %w", c.hash, err)
			}
			if n, err := r.RowsAffected(); err != nil {
				return err
			} else if n > 0 {
				gone = append(gone, c)
			}
		}
		return nil
	})
	return gone, err
}

// removeChunkFiles removes the files of chunks whose rows are deleted. It
// holds the write lock, shared by all processes, and checks each row again
// under it (02 §11): a chunk uploaded since has its row back and keeps its
// file, and an upload that has written the file but not yet its row finds
// the file gone when it inserts the row, and is repeated. n counts the
// chunks that stay deleted.
func (s *Service) removeChunkFiles(ctx context.Context, part []chunkRef) (n, freed, fileErrors int64, err error) {
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		n, freed, fileErrors = 0, 0, 0
		for _, c := range part {
			var one int
			switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM chunks WHERE repo_id = ? AND hash = ?`, c.repoID, c.hash[:]).Scan(&one); {
			case err == nil:
				continue // uploaded again meanwhile
			case !errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf("check the row of chunk %s: %w", c.hash, err)
			}
			if err := os.Remove(s.chunks.Path(c.uuid, c.hash)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				fileErrors++
				s.log.Warn("gc: a chunk file was not removed (fsck --fix removes it)", "chunk", c.hash.String(), "error", err)
			}
			n++
			freed += c.size
		}
		return nil
	})
	return n, freed, fileErrors, err
}

func toHash(b []byte) (hash.Hash, error) {
	var h hash.Hash
	if len(b) != len(h) {
		return h, fmt.Errorf("a hash of %d bytes, want %d", len(b), len(h))
	}
	copy(h[:], b)
	return h, nil
}
