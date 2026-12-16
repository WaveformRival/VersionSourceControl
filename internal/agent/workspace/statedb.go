package workspace

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	_ "modernc.org/sqlite" // the driver of state.db

	"avcs/internal/server/db"
	"avcs/pkg/api"
	"avcs/pkg/brand"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/ignore"
	"avcs/pkg/core/lockpolicy"
	"avcs/pkg/rpcproto"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const pragmas = "_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(10000)"

func openDB(ctx context.Context, path string, o Options) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(path)}
	conn, err := sql.Open("sqlite", u.String()+"?"+pragmas)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	conn.SetMaxOpenConns(1)
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		_ = conn.Close() // the first error is reported
		return nil, err
	}
	if err := db.Migrate(ctx, conn, sub, o.Clock); err != nil {
		_ = conn.Close() // the first error is reported
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	return conn, nil
}

func newWorkspace(root string, conn *sql.DB, o Options) *Workspace {
	// Until the server tells the settings of the repository, the defaults hold.
	repo := api.Repo{Settings: api.RepoSettings{
		LockablePatterns: lockpolicy.DefaultLockablePatterns(), TextPatterns: lockpolicy.DefaultTextPatterns(),
	}}
	return &Workspace{
		root: root, o: o, db: conn, repo: repo, stale: staleAll,
		files: map[string]*FileRec{}, head: map[string]*HeadRec{},
		dirtyFiles: map[string]struct{}{}, dirtyHead: map[string]struct{}{},
		lockM:   lockpolicy.New(lockpolicy.DefaultLockablePatterns()),
		textM:   lockpolicy.New(lockpolicy.DefaultTextPatterns()),
		ignoreM: ignore.New(""),
	}
}

// Create makes the service folder of a new working copy in root (which is
// created if needed) and an empty state.db (04 §6.1 step 2).
func Create(ctx context.Context, root string, m Meta, o Options) (_ *Workspace, err error) {
	o = o.withDefaults()
	if _, err := os.Stat(StatePath(root)); err == nil {
		return nil, fmt.Errorf("%s already holds a working copy", root)
	}
	if err := createLayout(root, m); err != nil {
		return nil, err
	}
	conn, err := openDB(ctx, StatePath(root), o)
	if err != nil {
		return nil, err
	}
	w := newWorkspace(root, conn, o)
	w.meta = m
	w.dirtyMeta = true
	if err := w.Flush(ctx); err != nil {
		_ = conn.Close() // the first error is reported
		return nil, err
	}
	if err := w.loadIgnore(); err != nil {
		_ = conn.Close() // the first error is reported
		return nil, err
	}
	return w, nil
}

// ErrNoState means that the folder has no state.db: it is gone or not reachable.
var ErrNoState = errors.New("the folder holds no working copy")

// Open loads an existing working copy. It never creates anything: a missing
// folder (an unplugged drive) must not turn into an empty working copy.
func Open(ctx context.Context, root string, o Options) (_ *Workspace, err error) {
	o = o.withDefaults()
	if _, err := os.Stat(StatePath(root)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNoState, root)
		}
		return nil, err
	}
	conn, err := openDB(ctx, StatePath(root), o)
	if err != nil {
		return nil, err
	}
	w := newWorkspace(root, conn, o)
	defer func() {
		if err != nil {
			_ = conn.Close() // the first error is reported
		}
	}()
	if err := w.load(ctx); err != nil {
		return nil, fmt.Errorf("load %s: %w", StatePath(root), err)
	}
	if err := w.loadIgnore(); err != nil {
		return nil, err
	}
	w.cleanTmp()
	return w, nil
}

// cleanTmp removes what an interrupted download left (04 §6.6).
func (w *Workspace) cleanTmp() {
	entries, err := os.ReadDir(TmpDir(w.root))
	if err != nil {
		return // made again when it is needed
	}
	for _, e := range entries {
		if err := os.Remove(filepath.Join(TmpDir(w.root), e.Name())); err != nil {
			w.o.Logger.Warn("remove a temporary file", "root", w.root, "error", err)
		}
	}
}

func (w *Workspace) load(ctx context.Context) error {
	if err := w.loadMeta(ctx); err != nil {
		return err
	}
	if err := w.loadFiles(ctx); err != nil {
		return err
	}
	return w.loadHead(ctx)
}

func (w *Workspace) loadMeta(ctx context.Context) error {
	rows, err := w.db.QueryContext(ctx, `SELECT key, value FROM meta`)
	if err != nil {
		return fmt.Errorf("read meta: %w", err)
	}
	defer func() { _ = rows.Close() }() // a read-only cursor: Err is checked below
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return fmt.Errorf("read meta: %w", err)
		}
		switch k {
		case "workspace_id":
			w.meta.WorkspaceID = v
		case "server_url":
			w.meta.ServerURL = v
		case "repo":
			w.meta.Repo = v
		case "branch":
			w.meta.Branch = v
		case "head_commit":
			if v == "" {
				continue
			}
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return fmt.Errorf("meta head_commit %q: %w", v, err)
			}
			w.meta.HeadCommit = &id
		}
	}
	return rows.Err()
}

func toHash(b []byte) (*hash.Hash, error) {
	if b == nil {
		return nil, nil
	}
	var h hash.Hash
	if len(b) != len(h) {
		return nil, fmt.Errorf("a hash of %d bytes", len(b))
	}
	copy(h[:], b)
	return &h, nil
}

func hashBytes(h *hash.Hash) any {
	if h == nil {
		return nil
	}
	return h[:]
}

func (w *Workspace) loadFiles(ctx context.Context) error {
	rows, err := w.db.QueryContext(ctx, `SELECT path_key, path, have_blob, have_size, have_commit, disk_size, disk_mtime, disk_blob, excluded, conflict FROM files`)
	if err != nil {
		return fmt.Errorf("read files: %w", err)
	}
	defer func() { _ = rows.Close() }() // a read-only cursor: Err is checked below
	for rows.Next() {
		var key string
		var f FileRec
		var have, disk []byte
		var haveSize, haveCommit, diskSize, mtime sql.NullInt64
		var conflict sql.NullString
		if err := rows.Scan(&key, &f.Path, &have, &haveSize, &haveCommit, &diskSize, &mtime, &disk, &f.Excluded, &conflict); err != nil {
			return fmt.Errorf("read files: %w", err)
		}
		if f.HaveBlob, err = toHash(have); err != nil {
			return fmt.Errorf("have_blob of %s: %w", f.Path, err)
		}
		if f.DiskBlob, err = toHash(disk); err != nil {
			return fmt.Errorf("disk_blob of %s: %w", f.Path, err)
		}
		f.HaveSize, f.HaveCommit, f.DiskMtime = haveSize.Int64, haveCommit.Int64, mtime.Int64
		if diskSize.Valid {
			f.DiskSize = &diskSize.Int64
		}
		if conflict.Valid {
			f.Conflict = &rpcproto.ConflictInfo{}
			if err := json.Unmarshal([]byte(conflict.String), f.Conflict); err != nil {
				return fmt.Errorf("conflict of %s: %w", f.Path, err)
			}
		}
		w.files[key] = &f
	}
	return rows.Err()
}

func (w *Workspace) loadHead(ctx context.Context) error {
	rows, err := w.db.QueryContext(ctx, `SELECT path_key, path, blob, size, commit_id FROM head`)
	if err != nil {
		return fmt.Errorf("read head: %w", err)
	}
	defer func() { _ = rows.Close() }() // a read-only cursor: Err is checked below
	for rows.Next() {
		var key string
		var h HeadRec
		var blob []byte
		if err := rows.Scan(&key, &h.Path, &blob, &h.Size, &h.Commit); err != nil {
			return fmt.Errorf("read head: %w", err)
		}
		p, err := toHash(blob)
		if err != nil || p == nil {
			return fmt.Errorf("blob of %s: %w", h.Path, errors.Join(err, errors.New("no hash")))
		}
		h.Blob = *p
		w.head[key] = &h
	}
	return rows.Err()
}

func (w *Workspace) loadIgnore() error {
	raw, err := os.ReadFile(filepath.Join(w.root, brand.IgnoreFile)) //nolint:gosec // G304: a file of the working copy
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", brand.IgnoreFile, err)
	}
	w.SetIgnore(string(raw))
	return nil
}

// batch is what one flush writes, taken from the model under its lock.
type batch struct {
	files     map[string]*FileRec // nil value: delete the row
	head      map[string]*HeadRec // nil value: delete the row
	clearHead bool
	meta      *Meta
	journal   []int64 // rows to delete
}

// Flush writes the changes to state.db in one transaction. On a failure they
// stay pending and are written by the next flush.
func (w *Workspace) Flush(ctx context.Context) error {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()

	w.mu.Lock()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	if !w.dirtyLocked() {
		w.mu.Unlock()
		return nil
	}
	b := batch{files: map[string]*FileRec{}, head: map[string]*HeadRec{}, clearHead: w.clearHead}
	for k := range w.dirtyFiles {
		b.files[k] = w.files[k]
	}
	for k := range w.dirtyHead {
		b.head[k] = w.head[k]
	}
	if w.clearHead { // everything of the new head is written
		maps.Copy(b.head, w.head)
	}
	if w.dirtyMeta {
		m := w.meta
		b.meta = &m
	}
	w.dirtyFiles, w.dirtyHead = map[string]struct{}{}, map[string]struct{}{}
	w.clearHead, w.dirtyMeta = false, false
	b.journal, w.journalDone = w.journalDone, nil
	w.mu.Unlock()

	if err := w.write(ctx, b); err != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		for k := range b.files {
			w.dirtyFiles[k] = struct{}{}
		}
		for k := range b.head {
			w.dirtyHead[k] = struct{}{}
		}
		w.clearHead = w.clearHead || b.clearHead
		w.dirtyMeta = w.dirtyMeta || b.meta != nil
		w.journalDone = append(w.journalDone, b.journal...)
		w.scheduleLocked()
		return fmt.Errorf("write %s: %w", StatePath(w.root), err)
	}
	return nil
}

func (w *Workspace) write(ctx context.Context, b batch) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // after a commit it does nothing; before, the error is already reported

	for k, f := range b.files {
		if err := writeFile(ctx, tx, k, f); err != nil {
			return err
		}
	}
	if b.clearHead {
		if _, err := tx.ExecContext(ctx, `DELETE FROM head`); err != nil {
			return err
		}
	}
	for k, h := range b.head {
		if h == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM head WHERE path_key = ?`, k)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO head(path_key, path, blob, size, commit_id) VALUES(?, ?, ?, ?, ?)`,
				k, h.Path, h.Blob[:], h.Size, h.Commit)
		}
		if err != nil {
			return err
		}
	}
	if m := b.meta; m != nil {
		head := ""
		if m.HeadCommit != nil {
			head = strconv.FormatInt(*m.HeadCommit, 10)
		}
		for k, v := range map[string]string{
			"workspace_id": m.WorkspaceID, "server_url": m.ServerURL, "repo": m.Repo, "branch": m.Branch, "head_commit": head,
		} {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta(key, value) VALUES(?, ?)`, k, v); err != nil {
				return err
			}
		}
	}
	for _, id := range b.journal {
		if _, err := tx.ExecContext(ctx, `DELETE FROM journal WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// addJournal records a commit before it is sent (04 §6.3 step 7).
func (w *Workspace) addJournal(ctx context.Context, data []byte) (int64, error) {
	res, err := w.db.ExecContext(ctx, `INSERT INTO journal(op, data, created_at) VALUES('commit', ?, ?)`,
		string(data), w.o.Clock.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, fmt.Errorf("write the journal: %w", err)
	}
	return res.LastInsertId()
}

// pendingJournal returns the commit whose outcome is not recorded yet.
func (w *Workspace) pendingJournal(ctx context.Context) (id int64, data []byte, ok bool, err error) {
	var text string
	err = w.db.QueryRowContext(ctx, `SELECT id, data FROM journal ORDER BY id LIMIT 1`).Scan(&id, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, fmt.Errorf("read the journal: %w", err)
	}
	return id, []byte(text), true, nil
}

func writeFile(ctx context.Context, tx *sql.Tx, key string, f *FileRec) error {
	if f == nil {
		_, err := tx.ExecContext(ctx, `DELETE FROM files WHERE path_key = ?`, key)
		return err
	}
	var haveSize, haveCommit, diskSize, mtime, conflict any
	if f.HaveBlob != nil {
		haveSize, haveCommit = f.HaveSize, f.HaveCommit
	}
	if f.DiskSize != nil {
		diskSize, mtime = *f.DiskSize, f.DiskMtime
		if f.DiskRacy {
			mtime = int64(-1) // never equal to a real time: the next scan hashes the file again
		}
	}
	if f.Conflict != nil {
		raw, err := json.Marshal(f.Conflict)
		if err != nil {
			return err
		}
		conflict = string(raw)
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO files(path_key, path, have_blob, have_size, have_commit,
		disk_size, disk_mtime, disk_blob, excluded, conflict) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		key, f.Path, hashBytes(f.HaveBlob), haveSize, haveCommit, diskSize, mtime, hashBytes(f.DiskBlob), f.Excluded, conflict)
	return err
}

// Close waits for a running scan, writes what is pending and closes state.db.
func (w *Workspace) Close(ctx context.Context) error {
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.mu.Unlock()
	err := w.Flush(ctx)
	if cerr := w.db.Close(); cerr != nil && err == nil {
		err = fmt.Errorf("close %s: %w", StatePath(w.root), cerr)
	}
	return err
}
