// Package workspace is the model of a working copy: the records of its files
// and of the head of its branch in memory, their storage in .avcs\state.db,
// and the pipe methods about working copies (docs/plan/04-agent.md §2.2, §3).
package workspace

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"avcs/internal/clock"
	"avcs/pkg/api"
	"avcs/pkg/brand"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/ignore"
	"avcs/pkg/core/lockpolicy"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// DefaultFlushDelay is how long changes stay in memory only (04 §3.1).
const DefaultFlushDelay = 500 * time.Millisecond

// FileRec mirrors a row of the files table. The values behind the pointers
// are never changed in place: a change puts a new record.
type FileRec struct {
	Path                 string
	HaveBlob             *hash.Hash // nil: not tracked
	HaveSize, HaveCommit int64
	DiskSize             *int64 // nil: not on disk
	DiskMtime            int64  // ModTime().UnixNano()
	DiskBlob             *hash.Hash
	// DiskRacy means that DiskBlob may be stale: the file was written too
	// shortly before it was hashed (04 §4.1).
	DiskRacy bool
	Excluded bool
	Conflict *rpcproto.ConflictInfo
}

// empty reports whether the row carries nothing and is removed (04 §2.2).
func (f FileRec) empty() bool { return f.HaveBlob == nil && f.DiskSize == nil && f.Conflict == nil }

// HeadRec is a file of the head of the branch.
type HeadRec struct {
	Path         string
	Blob         hash.Hash
	Size, Commit int64
}

// Meta identifies a working copy (the meta table).
type Meta struct {
	WorkspaceID string
	ServerURL   string
	Repo        string
	Branch      string
	// HeadCommit is the commit up to which the head table is current; nil: unknown.
	HeadCommit *int64
}

// serviceKey is the key of the service folder.
var serviceKey = paths.PathKey(brand.WorkspaceDir)

// Options are the dependencies of a Workspace.
type Options struct {
	Clock  clock.Clock
	Logger *slog.Logger
	// FlushDelay overrides DefaultFlushDelay.
	FlushDelay time.Duration
}

func (o Options) withDefaults() Options {
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.FlushDelay == 0 {
		o.FlushDelay = DefaultFlushDelay
	}
	return o
}

// Workspace is an open working copy. All reads of the status work from the
// memory under mu; changes go to the memory first and to state.db in batches.
type Workspace struct {
	root string
	o    Options
	db   *sql.DB

	mu      sync.RWMutex // guards everything below up to flushMu
	meta    Meta
	files   map[string]*FileRec // by PathKey
	head    map[string]*HeadRec // by PathKey
	locks   map[string]api.Lock // of the whole repository, by PathKey
	repo    api.Repo
	lockM   *lockpolicy.Matcher
	textM   *lockpolicy.Matcher
	ignoreM *ignore.Matcher

	dirtyFiles map[string]struct{}
	dirtyHead  map[string]struct{}
	clearHead  bool
	dirtyMeta  bool
	// journalDone are rows of the journal to delete with the next flush.
	journalDone []int64
	timer       *time.Timer
	closed      bool

	// The state of the scanner (under mu) and the one scan at a time.
	scanning bool
	lastScan *time.Time
	problems []rpcproto.Problem
	scanMu   sync.Mutex

	flushMu sync.Mutex // one flush at a time, so that rows are written in order

	// What the server has to be asked again (04 §9), and whether it refused.
	stale    staleSet
	noAccess bool

	headMu sync.Mutex // one update of the head at a time
	lockMu sync.Mutex // orders what is read from the server into locks

	// roKnown and roSettings are the settings the read-only attributes of all
	// files were last applied with (under mu).
	roKnown    bool
	roSettings api.RepoSettings

	opMu sync.Mutex // one heavy operation at a time (04 §3.1)
	busy atomic.Pointer[rpcproto.BusyOp]
}

// Root is the folder of the working copy.
func (w *Workspace) Root() string { return w.root }

// Meta returns what identifies the working copy.
func (w *Workspace) Meta() Meta {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.meta
}

// File returns the record of the path.
func (w *Workspace) File(path string) (FileRec, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	f, ok := w.files[paths.PathKey(path)]
	if !ok {
		return FileRec{}, false
	}
	return *f, true
}

// Head returns the file of the head of the branch with the path.
func (w *Workspace) Head(path string) (HeadRec, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	h, ok := w.head[paths.PathKey(path)]
	if !ok {
		return HeadRec{}, false
	}
	return *h, true
}

// Files returns a copy of all records, in no particular order.
func (w *Workspace) Files() []FileRec {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]FileRec, 0, len(w.files))
	for _, f := range w.files {
		out = append(out, *f)
	}
	return out
}

// HeadLen is the number of files of the head.
func (w *Workspace) HeadLen() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return len(w.head)
}

// Ignored reports whether .avcsignore selects the path.
func (w *Workspace) Ignored(path string, isDir bool) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.ignoreM.Ignored(path, isDir)
}

// Lockable reports whether the path is lockable in the repository.
func (w *Workspace) Lockable(path string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.lockM.Match(path)
}

// Text reports whether the path is a text file by the settings of the repository.
func (w *Workspace) Text(path string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.textM.Match(path)
}

// SetRepo records the repository and rebuilds the matchers of its settings.
func (w *Workspace) SetRepo(r api.Repo) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.repo = r
	w.lockM = lockpolicy.New(r.Settings.LockablePatterns)
	w.textM = lockpolicy.New(r.Settings.TextPatterns)
}

// SetIgnore replaces the rules of .avcsignore.
func (w *Workspace) SetIgnore(text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ignoreM = ignore.New(text)
}

// SetLocks replaces the locks of the repository and returns the keys of the
// files whose lock or its owner changed.
func (w *Workspace) SetLocks(locks []api.Lock) (changed []string) {
	m := make(map[string]api.Lock, len(locks))
	for _, l := range locks {
		m[paths.PathKey(l.Path)] = l
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, l := range m {
		if old, ok := w.locks[k]; !ok || old.Owner.ID != l.Owner.ID {
			changed = append(changed, k)
		}
	}
	for k := range w.locks {
		if _, ok := m[k]; !ok {
			changed = append(changed, k)
		}
	}
	w.locks = m
	return changed
}

// Summary is the part of WorkspaceInfo that the model knows.
type Summary struct {
	Meta            Meta
	ConflictCount   int
	ExcludedCount   int
	MyLocksCount    int
	EnforceReadonly bool
	Lockable        []string
	IncomingCount   int
	ChangeCount     int
	NoAccess        bool
	Scanning        bool
	LastScanAt      *time.Time
	Problems        []rpcproto.Problem
}

// Summary counts the model for the user with the given id (0: nobody).
func (w *Workspace) Summary(userID int64) Summary {
	w.mu.RLock()
	defer w.mu.RUnlock()
	s := Summary{Meta: w.meta, EnforceReadonly: w.repo.Settings.EnforceReadonly, Lockable: w.repo.Settings.LockablePatterns,
		NoAccess: w.noAccess, IncomingCount: w.incomingLocked(),
		Scanning: w.scanning, LastScanAt: w.lastScan, Problems: slices.Clone(w.problems)}
	for _, f := range w.files {
		switch w.localStateLocked(f) {
		case rpcproto.LocalModified, rpcproto.LocalAdded, rpcproto.LocalDeleted:
			s.ChangeCount++
		case rpcproto.LocalExcluded:
			s.ExcludedCount++
		case rpcproto.LocalConflicted:
			s.ConflictCount++
		}
	}
	for _, l := range w.locks {
		if userID != 0 && l.Owner.ID == userID {
			s.MyLocksCount++
		}
	}
	return s
}

// incomingLocked counts the files that differ between the head and what was
// received (the remote states outdated, new and deleted of 04 §5.2); mu is held.
func (w *Workspace) incomingLocked() int {
	if w.meta.HeadCommit == nil {
		return 0
	}
	n := 0
	for k, h := range w.head {
		if f := w.files[k]; f == nil || f.HaveBlob == nil || *f.HaveBlob != h.Blob {
			n++
		}
	}
	for k, f := range w.files {
		if f.HaveBlob != nil && w.head[k] == nil {
			n++
		}
	}
	return n
}

// Begin takes the place of the one heavy operation. While another one runs it
// returns WORKSPACE_BUSY with the running operation (04 §3.1).
func (w *Workspace) Begin(kind, opID string) (release func(), err error) {
	if !w.opMu.TryLock() {
		e := rpcproto.NewError(rpcproto.CodeWorkspaceBusy, "Рабочая копия занята другой операцией")
		if b := w.busy.Load(); b != nil {
			e = e.WithDetails(map[string]any{"op_id": b.OpID, "kind": b.Kind})
		}
		return nil, e
	}
	w.busy.Store(&rpcproto.BusyOp{OpID: opID, Kind: kind})
	var once sync.Once
	return func() {
		once.Do(func() {
			w.busy.Store(nil)
			w.opMu.Unlock()
		})
	}, nil
}

// Busy returns the running heavy operation, or nil.
func (w *Workspace) Busy() *rpcproto.BusyOp { return w.busy.Load() }

// Tx changes the model; it is only valid inside Update.
type Tx struct{ w *Workspace }

// Update runs fn with the model locked; what it changes is written to state.db
// after FlushDelay, or by Flush.
func (w *Workspace) Update(fn func(tx *Tx)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fn(&Tx{w: w})
	w.scheduleLocked()
}

// File returns the record of the path.
func (t *Tx) File(path string) (FileRec, bool) {
	f, ok := t.w.files[paths.PathKey(path)]
	if !ok {
		return FileRec{}, false
	}
	return *f, true
}

// PutFile stores the record; a record that carries nothing is removed.
func (t *Tx) PutFile(f FileRec) {
	key := paths.PathKey(f.Path)
	if f.empty() {
		delete(t.w.files, key)
	} else {
		t.w.files[key] = &f
	}
	t.w.dirtyFiles[key] = struct{}{}
}

// PutHead stores a file of the head.
func (t *Tx) PutHead(h HeadRec) {
	key := paths.PathKey(h.Path)
	t.w.head[key] = &h
	t.w.dirtyHead[key] = struct{}{}
}

// DeleteHead removes a file from the head.
func (t *Tx) DeleteHead(path string) {
	key := paths.PathKey(path)
	delete(t.w.head, key)
	t.w.dirtyHead[key] = struct{}{}
}

// ResetHead empties the head, before a whole snapshot is loaded.
func (t *Tx) ResetHead() {
	t.w.head = map[string]*HeadRec{}
	t.w.dirtyHead = map[string]struct{}{}
	t.w.clearHead = true
}

// DropJournal deletes a row of the journal in the transaction that writes the
// other changes.
func (t *Tx) DropJournal(id int64) { t.w.journalDone = append(t.w.journalDone, id) }

// SetHeadCommit records the commit the head is current to; nil: unknown.
func (t *Tx) SetHeadCommit(id *int64) {
	t.w.meta.HeadCommit = id
	t.w.dirtyMeta = true
}

// SetBranch records the branch of the working copy.
func (t *Tx) SetBranch(branch string) {
	t.w.meta.Branch = branch
	t.w.dirtyMeta = true
}

func (w *Workspace) dirtyLocked() bool {
	return len(w.dirtyFiles) > 0 || len(w.dirtyHead) > 0 || w.clearHead || w.dirtyMeta || len(w.journalDone) > 0
}

func (w *Workspace) scheduleLocked() {
	if w.closed || w.timer != nil || !w.dirtyLocked() {
		return
	}
	w.timer = time.AfterFunc(w.o.FlushDelay, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := w.Flush(ctx); err != nil {
			w.o.Logger.Error("write state.db", "root", w.root, "error", err)
		}
	})
}
