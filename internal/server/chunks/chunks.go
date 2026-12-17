// Package chunks is the storage of the chunks of a repository
// (docs/plan/02-storage-model.md §5.1, §9, §10): a file per chunk in
// objects/<repo_uuid>/<hh>/<hh>/<hash> and a row in the table chunks.
package chunks

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/google/uuid"

	"avcs/internal/clock"
	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/frames"
	"avcs/pkg/core/hash"
)

const (
	// MaxRawSize is the largest uncompressed chunk (02 §10).
	MaxRawSize = frames.MaxRawSize
	// MaxStoredSize is the largest body of a chunk upload (03 §9: 9 MiB).
	MaxStoredSize = 9 << 20
	// MaxHashes is the most hashes in chunks/missing.
	MaxHashes = 10000
	// MaxDownloadHashes is the most hashes in batch-download.
	MaxDownloadHashes = 4096
	// MaxDownloadBytes is the most stored bytes in one batch-download.
	MaxDownloadBytes = 128 << 20

	stripes = 256
	// batchWriters is how many chunks of batch-upload are written at once, in all
	// requests together: each write ends with a flush to the disk, and the disk
	// serves many of them in the time of one.
	batchWriters = 32
)

// Repo names the repository whose chunks are used.
type Repo struct {
	ID   int64
	UUID string
}

// Options are the dependencies of New.
type Options struct {
	DB    *db.DB
	Clock clock.Clock
	// ObjectsDir is <data_dir>/objects and TmpDir is <data_dir>/tmp; they must
	// be on the same volume, because a chunk is renamed from the one into the other.
	ObjectsDir string
	TmpDir     string
	// MaxConcurrentUploads is limits.max_concurrent_chunk_uploads.
	MaxConcurrentUploads int
	Logger               *slog.Logger
}

// Store reads and writes chunks.
type Store struct {
	db      *db.DB
	clk     clock.Clock
	objects string
	tmp     string
	log     *slog.Logger
	sem     chan struct{}
	writers chan struct{}       // the slots of batchWriters
	locks   [stripes]sync.Mutex // one per first byte of the hash: they serialize the rename of one chunk

	beforeInsert func() // a test hook: runs after the files are written, before their rows
}

// New creates the Store and the temporary directory.
func New(o Options) (*Store, error) {
	switch {
	case o.DB == nil:
		return nil, errors.New("chunks: Options.DB is required")
	case o.Clock == nil:
		return nil, errors.New("chunks: Options.Clock is required")
	case o.ObjectsDir == "" || o.TmpDir == "":
		return nil, errors.New("chunks: Options.ObjectsDir and Options.TmpDir are required")
	}
	if o.MaxConcurrentUploads <= 0 {
		o.MaxConcurrentUploads = 64
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if err := os.MkdirAll(o.TmpDir, 0o750); err != nil {
		return nil, fmt.Errorf("create the temporary directory: %w", err)
	}
	return &Store{db: o.DB, clk: o.Clock, objects: o.ObjectsDir, tmp: o.TmpDir, log: log.With("component", "chunks"),
		sem: make(chan struct{}, o.MaxConcurrentUploads), writers: make(chan struct{}, batchWriters)}, nil
}

// Path returns the file of a chunk. It is built only from the hex hash and the
// uuid of the repository, never from client text (07 §1.1).
func (s *Store) Path(repoUUID string, h hash.Hash) string {
	x := h.String()
	return filepath.Join(s.objects, repoUUID, x[:2], x[2:4], x)
}

// ObjectsDir is the directory with the folders of the repositories.
func (s *Store) ObjectsDir() string { return s.objects }

// Info describes a stored chunk.
type Info struct {
	Hash        hash.Hash
	RawSize     int
	StoredSize  int
	Compression int
}

func (s *Store) acquire(ctx context.Context) error {
	select {
	case s.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) release() { <-s.sem }

// check verifies a chunk as it arrives (02 §10): the sizes, the unpacking and
// the BLAKE3 hash of the raw bytes.
func check(h hash.Hash, code, rawSize int, stored []byte) error {
	switch {
	case code != 0 && code != 1:
		return apierr.NewValidationFailed(api.HeaderCompression, "код сжатия: 0 или 1")
	case rawSize < 0 || rawSize > MaxRawSize:
		return apierr.NewValidationFailed(api.HeaderRawSize, fmt.Sprintf("размер чанка: от 0 до %d байт", MaxRawSize))
	case len(stored) > rawSize+frames.MaxOverhead:
		return apierr.NewValidationFailed("body", "сохранённый размер чанка слишком велик")
	}
	raw, err := compress.Decode(stored, code, rawSize)
	if err != nil {
		return apierr.NewValidationFailed("body", "чанк не распаковывается или его длина не совпадает с "+api.HeaderRawSize)
	}
	if hash.Sum(raw) != h {
		return apierr.NewHashMismatch(h)
	}
	return nil
}

// have reports whether the chunk has a row and a file.
func (s *Store) have(ctx context.Context, repo Repo, h hash.Hash) (bool, error) {
	var one int
	err := s.db.Read(ctx).QueryRowContext(ctx, `SELECT 1 FROM chunks WHERE repo_id = ? AND hash = ?`, repo.ID, h[:]).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up chunk %s: %w", h, err)
	}
	if _, err := os.Stat(s.Path(repo.UUID, h)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil // the file is gone: the upload puts it back
		}
		return false, fmt.Errorf("stat chunk %s: %w", h, err)
	}
	return true, nil
}

// writeFile puts the stored bytes at the place of the chunk: a temporary file,
// fsync, rename (02 §9). A chunk that has its row and its file is left alone,
// so that a reader that has the file open is never disturbed.
func (s *Store) writeFile(ctx context.Context, repo Repo, h hash.Hash, stored []byte) error {
	tmp := filepath.Join(s.tmp, uuid.NewString())
	if err := writeSynced(tmp, stored); err != nil {
		return fmt.Errorf("write the temporary file of chunk %s: %w", h, err)
	}
	dest := s.Path(repo.UUID, h)
	lock := &s.locks[h[0]]
	lock.Lock()
	defer lock.Unlock()
	if ok, err := s.have(ctx, repo, h); err != nil || ok {
		return errors.Join(err, removeQuiet(tmp))
	}
	// fsck --fix removes empty directories: one may go between MkdirAll and
	// Rename, and then both are done again.
	for try := 0; ; try++ {
		if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
			return errors.Join(fmt.Errorf("create the directory of chunk %s: %w", h, err), removeQuiet(tmp))
		}
		err := os.Rename(tmp, dest)
		if err == nil {
			return nil
		}
		if try == 0 && errors.Is(err, fs.ErrNotExist) {
			if _, serr := os.Stat(tmp); serr == nil {
				continue
			}
		}
		return errors.Join(fmt.Errorf("move chunk %s into place: %w", h, err), removeQuiet(tmp))
	}
}

func removeQuiet(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

func writeSynced(path string, data []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the path is <tmp>/<random uuid>, never client text
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path) // best effort: the error that matters is returned
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// insert adds the rows of the chunks whose files are in place and returns how
// many were new. The files are checked under the write lock, the lock under
// which GC and fsck --fix remove files (02 §11): so a row never goes without
// its file. A file removed after it was written leaves no row, and the upload
// ends with UNAVAILABLE, which the client repeats; the other rows stay.
func (s *Store) insert(ctx context.Context, repo Repo, infos []Info) (int, error) {
	if s.beforeInsert != nil {
		s.beforeInsert()
	}
	created := 0
	var lost []hash.Hash
	err := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		created, lost = 0, lost[:0]
		now := db.FormatTime(s.clk.Now())
		for _, in := range infos {
			switch _, err := os.Stat(s.Path(repo.UUID, in.Hash)); {
			case errors.Is(err, fs.ErrNotExist):
				lost = append(lost, in.Hash)
				continue
			case err != nil:
				return fmt.Errorf("stat chunk %s: %w", in.Hash, err)
			}
			res, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO chunks (repo_id, hash, raw_size, stored_size, compression, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
				repo.ID, in.Hash[:], in.RawSize, in.StoredSize, in.Compression, now)
			if err != nil {
				return fmt.Errorf("insert chunk %s: %w", in.Hash, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("insert chunk %s: %w", in.Hash, err)
			}
			created += int(n)
		}
		return nil
	})
	if err == nil && len(lost) > 0 {
		err = fmt.Errorf("the file of chunk %s (and %d more) was removed by a maintenance job during the upload: %w",
			lost[0], len(lost)-1, apierr.NewUnavailable())
	}
	return created, err
}

// Put stores one chunk. created is false when the chunk was there already.
func (s *Store) Put(ctx context.Context, repo Repo, h hash.Hash, code, rawSize int, stored []byte) (created bool, err error) {
	if err := s.acquire(ctx); err != nil {
		return false, err
	}
	defer s.release()
	if err := check(h, code, rawSize, stored); err != nil {
		return false, err
	}
	if err := s.writeFile(ctx, repo, h, stored); err != nil {
		return false, err
	}
	n, err := s.insert(ctx, repo, []Info{{Hash: h, RawSize: rawSize, StoredSize: len(stored), Compression: code}})
	return n == 1, err
}

// PutFrames stores the chunks of a stream of frames (03 §9 batch-upload). The
// frames are checked as they arrive and written several at a time; the rows go
// in one transaction at the end. A bad frame or a failed write stops the
// stream, but the chunks written before stay: the operation is idempotent, the
// client just repeats it.
func (s *Store) PutFrames(ctx context.Context, repo Repo, r io.Reader) (*api.BatchUploadResponse, error) {
	if err := s.acquire(ctx); err != nil {
		return nil, err
	}
	defer s.release()
	var (
		fr     = frames.NewReader(r)
		w      = batchWrite{s: s, repo: repo}
		seen   = map[hash.Hash]bool{}
		total  int
		runErr error
	)
	for !w.failed() {
		f, err := fr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, frames.ErrInvalidFrame) {
				err = apierr.NewValidationFailed("body", "поток кадров оборван или повреждён")
			}
			runErr = err // anything else, such as a body over the limit, goes to the error writer as it is
			break
		}
		total++
		if err := check(f.Hash, f.Compression, f.RawSize, f.Data); err != nil {
			runErr = err
			break
		}
		if seen[f.Hash] {
			continue
		}
		seen[f.Hash] = true
		if err := w.start(ctx, Info{Hash: f.Hash, RawSize: f.RawSize, StoredSize: len(f.Data), Compression: f.Compression}, f.Data); err != nil {
			runErr = err
			break
		}
	}
	infos, err := w.wait()
	if runErr == nil {
		runErr = err
	}
	created, err := s.insert(ctx, repo, infos)
	if err != nil {
		return nil, errors.Join(runErr, err)
	}
	if runErr != nil {
		return nil, runErr
	}
	return &api.BatchUploadResponse{Created: created, Existed: total - created}, nil
}

// batchWrite writes the chunks of one batch in parallel.
type batchWrite struct {
	s    *Store
	repo Repo
	wg   sync.WaitGroup

	mu    sync.Mutex
	infos []Info // of the chunks that are written
	err   error  // the first failure
}

func (w *batchWrite) failed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err != nil
}

// start writes a chunk when there is a free slot; data is copied, the caller
// reuses it.
func (w *batchWrite) start(ctx context.Context, in Info, data []byte) error {
	select {
	case w.s.writers <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	stored := bytes.Clone(data)
	w.wg.Go(func() {
		defer func() { <-w.s.writers }()
		err := w.s.writeFile(ctx, w.repo, in.Hash, stored)
		w.mu.Lock()
		defer w.mu.Unlock()
		switch {
		case err == nil:
			w.infos = append(w.infos, in)
		case w.err == nil:
			w.err = err
		}
	})
	return nil
}

func (w *batchWrite) wait() ([]Info, error) {
	w.wg.Wait()
	return w.infos, w.err
}

// Missing returns the hashes that have no chunk, in the order of the request
// and without repeats.
func (s *Store) Missing(ctx context.Context, repo Repo, hashes []hash.Hash) ([]hash.Hash, error) {
	if len(hashes) > MaxHashes {
		return nil, apierr.NewValidationFailed("hashes", fmt.Sprintf("не больше %d хешей", MaxHashes))
	}
	out := []hash.Hash{}
	seen := map[hash.Hash]bool{}
	conn := s.db.Read(ctx)
	stmt, err := conn.PrepareContext(ctx, `SELECT 1 FROM chunks WHERE repo_id = ? AND hash = ?`)
	if err != nil {
		return nil, fmt.Errorf("prepare the lookup of chunks: %w", err)
	}
	defer stmt.Close() //nolint:errcheck // a read-only statement
	for _, h := range hashes {
		if seen[h] {
			continue
		}
		seen[h] = true
		var one int
		switch err := stmt.QueryRowContext(ctx, repo.ID, h[:]).Scan(&one); {
		case errors.Is(err, sql.ErrNoRows):
			out = append(out, h)
		case err != nil:
			return nil, fmt.Errorf("look up chunk %s: %w", h, err)
		}
	}
	return out, nil
}

// Info returns the description of a chunk, or NOT_FOUND (kind chunk).
func (s *Store) Info(ctx context.Context, repo Repo, h hash.Hash) (Info, error) {
	in := Info{Hash: h}
	err := s.db.Read(ctx).QueryRowContext(ctx,
		`SELECT raw_size, stored_size, compression FROM chunks WHERE repo_id = ? AND hash = ?`, repo.ID, h[:]).
		Scan(&in.RawSize, &in.StoredSize, &in.Compression)
	if errors.Is(err, sql.ErrNoRows) {
		return Info{}, apierr.NewNotFound("chunk")
	}
	if err != nil {
		return Info{}, fmt.Errorf("read chunk %s: %w", h, err)
	}
	return in, nil
}

// Open returns the description and the open file of a chunk.
func (s *Store) Open(ctx context.Context, repo Repo, h hash.Hash) (Info, *os.File, error) {
	in, err := s.Info(ctx, repo, h)
	if err != nil {
		return Info{}, nil, err
	}
	f, err := os.Open(s.Path(repo.UUID, h))
	if err != nil {
		return Info{}, nil, fmt.Errorf("open the file of chunk %s (the row exists): %w", h, err)
	}
	return in, f, nil
}

// PlanDownload checks a batch-download request and returns the chunks in the
// order of the request: CHUNK_MISSING for absent ones, 413 for too much data.
func (s *Store) PlanDownload(ctx context.Context, repo Repo, hashes []hash.Hash) ([]Info, error) {
	if len(hashes) > MaxDownloadHashes {
		return nil, apierr.NewValidationFailed("hashes", fmt.Sprintf("не больше %d хешей", MaxDownloadHashes))
	}
	infos := make([]Info, 0, len(hashes))
	var missing []hash.Hash
	var total int64
	for _, h := range hashes {
		in, err := s.Info(ctx, repo, h)
		if err != nil {
			var ae *apierr.Error
			if errors.As(err, &ae) && ae.Code == apierr.NotFound {
				missing = append(missing, h)
				continue
			}
			return nil, err
		}
		total += int64(in.StoredSize)
		infos = append(infos, in)
	}
	if len(missing) > 0 {
		return nil, apierr.NewChunkMissing(missing)
	}
	if total > MaxDownloadBytes {
		return nil, apierr.NewPayloadTooLarge(MaxDownloadBytes)
	}
	return infos, nil
}

// WriteFrames writes the chunks of a plan as a stream of frames.
func (s *Store) WriteFrames(ctx context.Context, repo Repo, w io.Writer, infos []Info) error {
	fw := frames.NewWriter(w)
	for _, in := range infos {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := os.ReadFile(s.Path(repo.UUID, in.Hash))
		if err != nil {
			return fmt.Errorf("read the file of chunk %s (the row exists): %w", in.Hash, err)
		}
		if len(data) != in.StoredSize {
			return fmt.Errorf("chunk %s: the file has %d bytes, the row says %d", in.Hash, len(data), in.StoredSize)
		}
		if err := fw.WriteFrame(in.Hash, in.Compression, in.RawSize, data); err != nil {
			return fmt.Errorf("write the frame of chunk %s: %w", in.Hash, err)
		}
	}
	return nil
}

// ReadRaw reads the chunk of the description and returns its uncompressed
// bytes. The stored bytes are not hashed again here: they were checked when
// they arrived (02 §10).
func (s *Store) ReadRaw(repo Repo, in Info) ([]byte, error) {
	stored, err := os.ReadFile(s.Path(repo.UUID, in.Hash))
	if err != nil {
		return nil, fmt.Errorf("read the file of chunk %s (the row exists): %w", in.Hash, err)
	}
	if len(stored) != in.StoredSize {
		return nil, fmt.Errorf("chunk %s: the file has %d bytes, the row says %d", in.Hash, len(stored), in.StoredSize)
	}
	raw, err := compress.Decode(stored, in.Compression, in.RawSize)
	if err != nil {
		return nil, fmt.Errorf("unpack chunk %s: %w", in.Hash, err)
	}
	return raw, nil
}
