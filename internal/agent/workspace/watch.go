package workspace

import (
	"errors"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"avcs/pkg/brand"
	"avcs/pkg/core/paths"
)

const (
	// The dirty paths are handled after a second of quiet, but not later than
	// five seconds after the first of them (04 §4.2).
	watchQuiet = time.Second
	watchMax   = 5 * time.Second
	// pollEvery is the pause between scans when the disk cannot be watched.
	pollEvery   = time.Minute
	watchBuffer = 64 << 10
	// maxDirty: beyond this a full scan is cheaper than looking at every path.
	maxDirty = 1000
)

// errRemoteDrive: changes of a network drive are not delivered reliably.
var errRemoteDrive = errors.New("a network drive cannot be watched")

// fsChange is a path that the system reported as changed. Deep is false for a
// change of the content or of the times only: what lies below such a folder is
// reported on its own.
type fsChange struct {
	path string // relative to the root, with slashes
	deep bool
}

// watchSink receives the reports of a watcher, from its goroutine.
type watchSink interface {
	changed(list []fsChange)
	overflowed()
	failed(err error)
}

// watchFunc starts watching a folder; stop waits for the watcher to end.
type watchFunc func(root string, bufSize int, sink watchSink) (stop func(), err error)

// pending collects what a watcher reported until it is handled.
type pending struct {
	now    func() time.Time
	notify chan struct{} // receives after every report

	mu          sync.Mutex
	paths       map[string]fsChange // by PathKey
	all         bool                // only a full scan can tell what changed
	first, last time.Time
	err         error // the watcher has ended
}

func newPending() *pending {
	// The debounce measures real time: its timers do, whatever the clock of the model says.
	return &pending{now: time.Now, notify: make(chan struct{}, 1), paths: map[string]fsChange{}}
}

func (p *pending) changed(list []fsChange) {
	p.mu.Lock()
	added := false
	for _, c := range list {
		key := paths.PathKey(c.path)
		if first, _, _ := strings.Cut(key, "/"); first == serviceKey {
			continue
		}
		added = true
		if p.all {
			continue
		}
		// The latest spelling wins: a rename of the case only reports both.
		c.deep = c.deep || p.paths[key].deep
		p.paths[key] = c
		if len(p.paths) > maxDirty {
			p.all = true
			clear(p.paths)
		}
	}
	if added {
		p.touchLocked()
	}
	p.mu.Unlock()
	if added {
		p.signal()
	}
}

func (p *pending) overflowed() {
	p.mu.Lock()
	p.all = true
	clear(p.paths)
	p.touchLocked()
	p.mu.Unlock()
	p.signal()
}

func (p *pending) failed(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
	p.signal()
}

func (p *pending) touchLocked() {
	p.last = p.now()
	if p.first.IsZero() {
		p.first = p.last
	}
}

func (p *pending) signal() {
	select {
	case p.notify <- struct{}{}:
	default: // already signaled
	}
}

// due returns when the collected paths are to be handled; false: nothing is collected.
func (p *pending) due(quiet, maxWait time.Duration) (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.first.IsZero() {
		return time.Time{}, false
	}
	at := p.last.Add(quiet)
	if limit := p.first.Add(maxWait); limit.Before(at) {
		at = limit
	}
	return at, true
}

// take returns what was collected and starts anew.
func (p *pending) take() (list []fsChange, all bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.paths {
		list = append(list, c)
	}
	all = p.all
	clear(p.paths)
	p.all, p.first, p.last = false, time.Time{}, time.Time{}
	return list, all
}

// failure returns the error that ended the watcher, once.
func (p *pending) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.err
	p.err = nil
	return err
}

// dirtyScopes turns reported changes into the paths to scan; full means that
// the whole working copy has to be scanned.
func (w *Workspace) dirtyScopes(list []fsChange) (scopes []string, full bool) {
	ignoreKey := paths.PathKey(brand.IgnoreFile)
	for _, c := range list {
		if paths.PathKey(c.path) == ignoreKey {
			return nil, true // the rules changed: every file may be affected
		}
		// A short 8.3 name does not tell which file is meant: look at its folder.
		if i := strings.IndexByte(c.path, '~'); i >= 0 {
			cut := strings.LastIndexByte(c.path[:i], '/')
			if cut < 0 {
				return nil, true
			}
			c = fsChange{path: c.path[:cut], deep: true}
		}
		if !c.deep {
			if isDir(paths.ToOS(w.root, c.path)) {
				continue
			}
		}
		scopes = append(scopes, c.path)
	}
	scopes = w.relevant(scopes)
	sort.Strings(scopes)
	return slices.Compact(scopes), false
}

// relevant drops the ignored paths that neither the model nor the server knows,
// so that the logs and caches of Unreal cause no work.
func (w *Workspace) relevant(list []string) []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	var known []string // sorted keys, built for the first ignored path
	out := list[:0]
	for _, p := range list {
		// A rule for folders only ("Saved/") must not let the folder itself through.
		ignored := w.ignoreM.Ignored(p, false) || w.ignoreM.Ignored(p, true) && isDir(paths.ToOS(w.root, p))
		if !ignored {
			out = append(out, p)
			continue
		}
		if known == nil {
			known = []string{""}
			for k, f := range w.files {
				if f.HaveBlob != nil {
					known = append(known, k)
				}
			}
			for k := range w.head {
				known = append(known, k)
			}
			sort.Strings(known)
		}
		key := paths.PathKey(p)
		_, found := slices.BinarySearch(known, key)
		i := sort.SearchStrings(known, key+"/")
		if found || i < len(known) && strings.HasPrefix(known[i], key+"/") {
			out = append(out, p)
		}
	}
	return out
}

func isDir(abs string) bool {
	info, err := os.Lstat(abs)
	return err == nil && info.IsDir()
}
