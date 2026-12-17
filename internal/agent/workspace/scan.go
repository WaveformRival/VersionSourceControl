package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

const (
	// racyWindow: a file written less than this before it is hashed may change
	// again within the resolution of its mtime (04 §4.1 step 4).
	racyWindow  = 2 * time.Second
	maxHashers  = 4
	hashBufSize = 1 << 20
)

// ScanProgress receives how much of the hashing of a scan is done.
type ScanProgress func(rpcproto.Progress)

// scanHow changes how a scan goes.
type scanHow uint8

const (
	// scanSpelled: the scopes are already written as on disk, which saves
	// looking it up for each of the many paths of a watcher.
	scanSpelled scanHow = 1 << iota
	// scanRehash: every file is hashed, whatever its size and mtime (04 §4.1 step 3).
	scanRehash
)

// found is a file that the walk of the disk met.
type found struct {
	path        string // repository path, as spelled on disk
	abs         string
	size, mtime int64
	blob        *hash.Hash
	racy        bool
	done        bool // nothing is left to compute
}

type scan struct {
	w      *Workspace
	rehash bool
	snap   map[string]*FileRec // the records when the scan started
	have   []string            // sorted keys of the tracked files
	head   map[string]struct{}
	heads  []string // sorted keys of the head
	found  map[string]*found
	bad    []rpcproto.Problem
	unread []string // keys of the folders that could not be read
}

// Scan compares the disk with the model (04 §4.1). The scopes are repository
// paths of files or folders; none means the whole working copy. Scans of one
// working copy run one at a time, beside its heavy operation.
func (w *Workspace) Scan(ctx context.Context, scopes []string, progress ScanProgress) error {
	return w.scanPaths(ctx, scopes, progress, 0)
}

// scanPaths is Scan, done as how says.
func (w *Workspace) scanPaths(ctx context.Context, scopes []string, progress ScanProgress, how scanHow) error {
	full := len(scopes) == 0 || slices.Contains(scopes, "")
	if full {
		scopes = []string{""}
	}
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	if w.isClosed() {
		return errors.New("the working copy is closed")
	}
	w.setScanning(true)
	defer w.setScanning(false)

	// A root that is away (an unplugged drive) must not look like a deletion of everything.
	info, err := os.Stat(w.root)
	if err != nil {
		return fmt.Errorf("scan %s: %w", w.root, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("scan %s: not a folder", w.root)
	}
	if err := w.loadIgnore(); err != nil {
		return err
	}

	s := w.newScan()
	s.rehash = how&scanRehash != 0
	if how&scanSpelled == 0 {
		on := make([]string, len(scopes))
		for i, scope := range scopes {
			on[i] = diskSpelling(w.root, scope)
		}
		scopes = on
	}
	for _, scope := range scopes {
		if err := s.walk(ctx, scope); err != nil {
			return err
		}
	}
	err = s.hashAll(ctx, progress)
	// Even a canceled scan keeps what it has hashed; only a whole one may tell what is gone.
	s.apply(scopes, full, err == nil)
	if ferr := w.Flush(ctx); ferr != nil && err == nil {
		err = ferr
	}
	return err
}

func (w *Workspace) newScan() *scan {
	s := &scan{w: w, snap: map[string]*FileRec{}, head: map[string]struct{}{}, found: map[string]*found{}}
	w.mu.RLock()
	defer w.mu.RUnlock()
	for k, f := range w.files {
		s.snap[k] = f
		if f.HaveBlob != nil {
			s.have = append(s.have, k)
		}
	}
	for k := range w.head {
		s.head[k] = struct{}{}
		s.heads = append(s.heads, k)
	}
	sort.Strings(s.have)
	sort.Strings(s.heads)
	return s
}

// knownUnder reports whether a tracked file or a file of the head lies below
// the folder: an ignored folder is entered only for those.
func (s *scan) knownUnder(dirKey string) bool {
	prefix := dirKey + "/"
	under := func(keys []string) bool {
		i := sort.SearchStrings(keys, prefix)
		return i < len(keys) && strings.HasPrefix(keys[i], prefix)
	}
	return under(s.have) || under(s.heads)
}

func (s *scan) walk(ctx context.Context, scope string) error {
	start := paths.ToOS(s.w.root, scope)
	if scope != "" && viaLink(s.w.root, scope) {
		s.problem(scope, rpcproto.ProblemSymlink)
		return nil
	}
	rootLen := len(paths.ToOS(s.w.root, ""))
	err := filepath.WalkDir(start, func(abs string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel := ""
		if len(abs) > rootLen {
			rel = strings.TrimPrefix(filepath.ToSlash(abs[rootLen:]), "/")
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // gone meanwhile
			}
			if rel == "" {
				return err
			}
			// What is below is unknown, not deleted.
			s.w.o.Logger.Warn("scan", "path", rel, "error", err)
			s.unread = append(s.unread, paths.PathKey(rel))
			return nil
		}
		if rel == "" {
			return nil
		}
		return s.visit(rel, abs, d)
	})
	if err != nil {
		return fmt.Errorf("scan %s: %w", start, err)
	}
	return nil
}

// diskSpelling returns scope with the names as the disk spells them: a path of
// a client may differ in case, and new files take the spelling of the disk.
// What does not exist is returned as it was given.
func diskSpelling(root, scope string) string {
	if scope == "" {
		return ""
	}
	segs := strings.Split(scope, "/")
	dir := paths.ToOS(root, "")
	for i, seg := range segs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			break
		}
		key := paths.PathKey(seg)
		j := slices.IndexFunc(entries, func(e fs.DirEntry) bool { return paths.PathKey(e.Name()) == key })
		if j < 0 {
			break
		}
		segs[i] = entries[j].Name()
		dir = filepath.Join(dir, segs[i])
	}
	return strings.Join(segs, "/")
}

func (s *scan) visit(rel, abs string, d fs.DirEntry) error {
	key := paths.PathKey(rel)
	skip := func() error {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	first, _, _ := strings.Cut(key, "/")
	if first == serviceKey {
		return skip()
	}
	if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		s.problem(rel, rpcproto.ProblemSymlink)
		return skip()
	}
	if err := paths.Validate(rel); err != nil {
		if !s.w.Ignored(rel, d.IsDir()) {
			s.problem(rel, rpcproto.ProblemInvalidPath)
		}
		return skip()
	}
	if d.IsDir() {
		if s.w.Ignored(rel, true) && !s.knownUnder(key) {
			return filepath.SkipDir
		}
		return nil
	}
	if !d.Type().IsRegular() {
		return nil
	}
	// An ignored file is only of interest when the server or the model knows it.
	if rec := s.snap[key]; (rec == nil || rec.HaveBlob == nil) && s.w.Ignored(rel, false) {
		if _, ok := s.head[key]; !ok {
			return nil
		}
	}
	info, err := d.Info()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		s.unread = append(s.unread, key)
		return nil //nolint:nilerr // one file that cannot be read does not end the scan
	}
	f := &found{path: rel, abs: abs, size: info.Size(), mtime: info.ModTime().UnixNano()}
	if rec := s.snap[key]; !s.rehash && rec != nil && rec.DiskSize != nil && *rec.DiskSize == f.size && rec.DiskMtime == f.mtime &&
		rec.DiskBlob != nil && !rec.DiskRacy {
		f.blob, f.done = rec.DiskBlob, true
	}
	s.found[key] = f
	return nil
}

func (s *scan) problem(path string, kind rpcproto.ProblemKind) {
	msg := "Недопустимое имя файла: он не версионируется"
	if kind == rpcproto.ProblemSymlink {
		msg = "Ссылки и точки повторной обработки не версионируются"
	}
	s.bad = append(s.bad, rpcproto.Problem{Path: path, Kind: kind, Message: msg})
}

// hashAll computes the hashes that are missing, several files at a time.
func (s *scan) hashAll(ctx context.Context, progress ScanProgress) error {
	var todo []*found
	var total int64
	for _, f := range s.found {
		if !f.done {
			todo = append(todo, f)
			total += f.size
		}
	}
	if len(todo) == 0 {
		return ctx.Err()
	}
	var (
		mu        sync.Mutex
		doneFiles int
		doneBytes int64
		wg        sync.WaitGroup
	)
	jobs := make(chan *found)
	for range min(maxHashers, runtime.NumCPU()) {
		wg.Go(func() {
			buf := make([]byte, hashBufSize)
			for f := range jobs {
				s.hashOne(ctx, f, buf)
				mu.Lock()
				doneFiles++
				doneBytes += f.size
				if progress != nil {
					progress(rpcproto.Progress{Stage: "scan", FilesDone: doneFiles, FilesTotal: len(todo), BytesDone: doneBytes, BytesTotal: total})
				}
				mu.Unlock()
			}
		})
	}
feed:
	for _, f := range todo {
		select {
		case jobs <- f:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return ctx.Err()
}

// hashOne fills the hash of f. A file that cannot be read (held by another
// program) keeps the hash it had and is marked racy, to be hashed again.
func (s *scan) hashOne(ctx context.Context, f *found, buf []byte) {
	h, info, err := hashFile(ctx, f.abs, buf)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, fs.ErrNotExist) {
			s.w.o.Logger.Warn("hash a file", "path", f.path, "error", err)
		}
		if rec := s.snap[paths.PathKey(f.path)]; rec != nil {
			f.blob = rec.DiskBlob
		}
		f.racy, f.done = true, true
		return
	}
	f.blob, f.done = &h, true
	mtime := info.ModTime()
	// Changed while it was read, or written too shortly before: not to be trusted.
	f.racy = info.Size() != f.size || mtime.UnixNano() != f.mtime || s.w.o.Clock.Now().Sub(mtime) < racyWindow
}

// hashFile returns the hash of the content and the state of the file after reading it.
func hashFile(ctx context.Context, abs string, buf []byte) (_ hash.Hash, _ fs.FileInfo, err error) {
	var zero hash.Hash
	f, err := os.Open(abs) //nolint:gosec // G304: a file of the working copy
	if err != nil {
		return zero, nil, err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close %s: %w", abs, cerr)
		}
	}()
	h := hash.NewHasher()
	for {
		if ctx.Err() != nil {
			return zero, nil, ctx.Err()
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n]) // a hasher never fails
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return zero, nil, rerr
		}
	}
	info, err := f.Stat()
	if err != nil {
		return zero, nil, err
	}
	return h.Sum(), info, nil
}

// scopeSet holds the keys of files and folders.
type scopeSet map[string]struct{}

func newScopeSet(list []string) scopeSet {
	s := make(scopeSet, len(list))
	for _, p := range list {
		s[paths.PathKey(p)] = struct{}{}
	}
	return s
}

// covers reports whether the key is one of the set or lies below one; "" covers all.
func (s scopeSet) covers(key string) bool {
	if _, ok := s[""]; ok {
		return true
	}
	for {
		if _, ok := s[key]; ok {
			return true
		}
		i := strings.LastIndexByte(key, '/')
		if i < 0 {
			return false
		}
		key = key[:i]
	}
}

// apply writes the result into the model. A record that somebody changed since
// the scan started is left alone: the writer knows better than the older read.
func (s *scan) apply(scopes []string, full, complete bool) {
	w := s.w
	w.Update(func(tx *Tx) {
		for key, f := range s.found {
			cur := w.files[key]
			if !f.done || cur != s.snap[key] {
				continue
			}
			rec := FileRec{Path: f.path}
			if cur != nil {
				rec = *cur
				if rec.HaveBlob == nil {
					rec.Path = f.path // only a tracked file keeps the spelling of the server
				}
			}
			size := f.size
			rec.DiskSize, rec.DiskMtime, rec.DiskBlob, rec.DiskRacy = &size, f.mtime, f.blob, f.racy
			w.heal(key, &rec)
			if cur == nil || !sameRec(*cur, rec) {
				tx.PutFile(rec)
			}
		}
		if !complete {
			return
		}
		scoped, unread := newScopeSet(scopes), newScopeSet(s.unread)
		for key, old := range s.snap {
			if old.DiskSize == nil || s.found[key] != nil || w.files[key] != old || !scoped.covers(key) || unread.covers(key) {
				continue
			}
			rec := *old
			rec.DiskSize, rec.DiskMtime, rec.DiskBlob, rec.DiskRacy = nil, 0, nil, false
			tx.PutFile(rec)
		}
		s.setProblemsLocked(scoped, full)
	})
}

// heal takes the head as the received version of a file that already has its
// content, after a crash between the write of a file and of state.db, or when
// the same file was added here and on the server (04 §4.1 step 6, §5.2).
func (w *Workspace) heal(key string, f *FileRec) {
	h := w.head[key]
	if h == nil || f.Conflict != nil || f.DiskBlob == nil || *f.DiskBlob != h.Blob {
		return
	}
	if f.HaveBlob != nil && *f.HaveBlob == *f.DiskBlob {
		return
	}
	blob := h.Blob
	f.Path, f.HaveBlob, f.HaveSize, f.HaveCommit, f.Excluded = h.Path, &blob, h.Size, h.Commit, false
}

func sameRec(a, b FileRec) bool {
	eq := func(x, y *hash.Hash) bool { return x == y || x != nil && y != nil && *x == *y }
	eqSize := a.DiskSize == b.DiskSize || a.DiskSize != nil && b.DiskSize != nil && *a.DiskSize == *b.DiskSize
	return a.Path == b.Path && eq(a.HaveBlob, b.HaveBlob) && a.HaveSize == b.HaveSize && a.HaveCommit == b.HaveCommit &&
		eqSize && a.DiskMtime == b.DiskMtime && eq(a.DiskBlob, b.DiskBlob) && a.DiskRacy == b.DiskRacy &&
		a.Excluded == b.Excluded && a.Conflict == b.Conflict
}

// setProblemsLocked replaces the problems of the scanned scopes; mu is held.
func (s *scan) setProblemsLocked(scoped scopeSet, full bool) {
	var list []rpcproto.Problem
	if !full {
		for _, p := range s.w.problems {
			if !scoped.covers(paths.PathKey(p.Path)) {
				list = append(list, p)
			}
		}
	}
	list = append(list, s.bad...)
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	s.w.problems = list
	if full {
		now := s.w.o.Clock.Now()
		s.w.lastScan = &now
	}
}

func (w *Workspace) setScanning(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.scanning = on
}

func (w *Workspace) isClosed() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.closed
}
