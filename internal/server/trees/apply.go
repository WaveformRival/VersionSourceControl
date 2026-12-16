package trees

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
)

// Change is a change of one file of a commit.
type Change struct {
	Path   string
	Action api.ChangeAction
	// BaseBlob is the blob the client based the change on (modify, delete).
	BaseBlob hash.Hash
	// NewBlob is the new content (add, modify).
	NewBlob hash.Hash
	Size    int64
	// MovedFrom is the old path of a move. It is bookkeeping of the commit and
	// does not change how the tree is built.
	MovedFrom string
}

// Result is the outcome of Apply. With conflicts the new root is not set and
// nothing was written.
type Result struct {
	Root      hash.Hash
	Conflicts []api.Conflict
}

// node is a folder of the tree of the changes (02 §6, step 2).
type node struct {
	files   map[string]*fileChange
	dirs    map[string]*node
	dirName map[string]string
}

type fileChange struct {
	name string
	ch   Change
}

func newNode() *node {
	return &node{files: map[string]*fileChange{}, dirs: map[string]*node{}, dirName: map[string]string{}}
}

// buildNodes validates the changes and groups them by folder (steps 1 and 2).
func buildNodes(changes []Change) (*node, error) {
	root := newNode()
	seen := map[string]bool{}
	for _, ch := range changes {
		if err := paths.Validate(ch.Path); err != nil {
			var ip *paths.InvalidPathError
			if errors.As(err, &ip) {
				return nil, apierr.FromInvalidPathError(ip)
			}
			return nil, err
		}
		switch ch.Action {
		case api.ActionAdd, api.ActionModify:
			if ch.NewBlob.IsZero() {
				return nil, apierr.NewValidationFailed("changes", "у изменения «"+ch.Path+"» не задан new_blob")
			}
		case api.ActionDelete:
		default:
			return nil, apierr.NewValidationFailed("changes", "действие изменения: add, modify или delete")
		}
		if ch.Action != api.ActionAdd && ch.BaseBlob.IsZero() {
			return nil, apierr.NewValidationFailed("changes", "у изменения «"+ch.Path+"» не задан base_blob")
		}
		key := paths.PathKey(ch.Path)
		if seen[key] {
			return nil, apierr.NewValidationFailed("changes", "путь повторяется в запросе: "+ch.Path)
		}
		seen[key] = true

		segs := strings.Split(ch.Path, "/")
		n := root
		for _, seg := range segs[:len(segs)-1] {
			ln := strings.ToLower(seg)
			sub := n.dirs[ln]
			if sub == nil {
				sub = newNode()
				n.dirs[ln] = sub
			}
			// Spellings of a new folder may differ; the smallest one wins, so
			// the result does not depend on the order of the changes.
			if cur, ok := n.dirName[ln]; !ok || seg < cur {
				n.dirName[ln] = seg
			}
			n = sub
		}
		name := segs[len(segs)-1]
		n.files[strings.ToLower(name)] = &fileChange{name: name, ch: ch}
	}
	return root, nil
}

// applier holds the state of one Apply.
type applier struct {
	s         *Store
	q         Querier
	repoID    int64
	commit    int64
	conflicts []api.Conflict
	pending   []pendingTree
}

type pendingTree struct {
	h    hash.Hash
	data []byte
}

func actionRank(a api.ChangeAction) int {
	switch a {
	case api.ActionDelete:
		return 0
	case api.ActionModify:
		return 1
	}
	return 2
}

func (a *applier) conflict(path string, kind api.ConflictKind, head *Entry) error {
	c := api.Conflict{Path: path, Kind: kind}
	if head != nil && head.Type == TypeFile {
		h, err := parseHash(*head)
		if err != nil {
			return err
		}
		c.HeadBlob = &h
		commit := head.Commit
		c.HeadCommit = &commit
	}
	a.conflicts = append(a.conflicts, c)
	return nil
}

// conflictAll reports a conflict for every change below n.
func (a *applier) conflictAll(n *node, kind api.ConflictKind, head *Entry) error {
	var all []string
	var walk func(*node)
	walk = func(n *node) {
		for _, f := range n.files {
			all = append(all, f.ch.Path)
		}
		for _, d := range n.dirs {
			walk(d)
		}
	}
	walk(n)
	sort.Strings(all)
	for _, p := range all {
		if err := a.conflict(p, kind, head); err != nil {
			return err
		}
	}
	return nil
}

// apply is step 3 of 02 §6 for one folder. h is the current tree (zero for
// none). It returns the new tree, whether it is empty and the sum of the sizes
// of its files.
func (a *applier) apply(ctx context.Context, h hash.Hash, n *node) (hash.Hash, bool, int64, error) {
	loaded, err := a.s.Load(ctx, a.q, a.repoID, h)
	if err != nil {
		return hash.Hash{}, false, 0, err
	}
	entries := append([]Entry(nil), loaded...) // the loaded slice belongs to the cache
	idx := make(map[string]int, len(entries))
	for i := range entries {
		idx[strings.ToLower(entries[i].Name)] = i
	}
	removed := map[int]bool{}
	var added []Entry
	find := func(ln string) *Entry {
		if i, ok := idx[ln]; ok {
			if removed[i] {
				return nil
			}
			return &entries[i]
		}
		for i := range added {
			if strings.ToLower(added[i].Name) == ln {
				return &added[i]
			}
		}
		return nil
	}
	del := func(ln string) {
		if i, ok := idx[ln]; ok {
			removed[i] = true
			return
		}
		for i := range added {
			if strings.ToLower(added[i].Name) == ln {
				added = append(added[:i], added[i+1:]...)
				return
			}
		}
	}

	// 3a. files: delete, then modify, then add.
	lnames := make([]string, 0, len(n.files))
	for ln := range n.files {
		lnames = append(lnames, ln)
	}
	sort.Slice(lnames, func(i, j int) bool {
		ri, rj := actionRank(n.files[lnames[i]].ch.Action), actionRank(n.files[lnames[j]].ch.Action)
		if ri != rj {
			return ri < rj
		}
		return lnames[i] < lnames[j]
	})
	for _, ln := range lnames {
		fc := n.files[ln]
		ch, e := fc.ch, find(ln)
		switch ch.Action {
		case api.ActionDelete:
			switch {
			case e == nil:
			case e.Type != TypeFile:
				err = a.conflict(ch.Path, api.ConflictTypeConflict, e)
			case e.Hash != ch.BaseBlob.String():
				err = a.conflict(ch.Path, api.ConflictOutOfDate, e)
			default:
				del(ln)
			}
		case api.ActionModify:
			switch {
			case e == nil:
				err = a.conflict(ch.Path, api.ConflictDeletedOnServer, nil)
			case e.Type != TypeFile:
				err = a.conflict(ch.Path, api.ConflictTypeConflict, e)
			case e.Hash != ch.BaseBlob.String():
				err = a.conflict(ch.Path, api.ConflictOutOfDate, e)
			default:
				e.Hash, e.Size, e.Commit = ch.NewBlob.String(), ch.Size, a.commit
			}
		case api.ActionAdd:
			switch {
			case e == nil:
				added = append(added, Entry{Name: fc.name, Type: TypeFile, Hash: ch.NewBlob.String(), Size: ch.Size, Commit: a.commit})
			case e.Type == TypeFile && e.Hash == ch.NewBlob.String() && e.Name == fc.name:
				// The same file is already there: adding it again changes nothing.
			case e.Type == TypeFile && e.Name != fc.name:
				err = a.conflict(ch.Path, api.ConflictPathCaseConflict, e)
			case e.Type == TypeDir:
				err = a.conflict(ch.Path, api.ConflictTypeConflict, e)
			default:
				err = a.conflict(ch.Path, api.ConflictAlreadyExists, e)
			}
		}
		if err != nil {
			return hash.Hash{}, false, 0, err
		}
	}

	// 3b. subfolders.
	dnames := make([]string, 0, len(n.dirs))
	for ln := range n.dirs {
		dnames = append(dnames, ln)
	}
	sort.Strings(dnames)
	for _, ln := range dnames {
		sub := n.dirs[ln]
		e := find(ln)
		if e != nil && e.Type == TypeFile {
			if err := a.conflictAll(sub, api.ConflictTypeConflict, e); err != nil {
				return hash.Hash{}, false, 0, err
			}
			continue
		}
		var cur hash.Hash
		if e != nil {
			if cur, err = parseHash(*e); err != nil {
				return hash.Hash{}, false, 0, err
			}
		}
		h2, empty, size, err := a.apply(ctx, cur, sub)
		if err != nil {
			return hash.Hash{}, false, 0, err
		}
		switch {
		case empty:
			if e != nil {
				del(ln)
			}
		case e == nil:
			added = append(added, Entry{Name: n.dirName[ln], Type: TypeDir, Hash: h2.String(), Size: size})
		default:
			e.Hash, e.Size = h2.String(), size
		}
	}

	out := make([]Entry, 0, len(entries)+len(added))
	for i := range entries {
		if !removed[i] {
			out = append(out, entries[i])
		}
	}
	out = append(out, added...)
	if len(out) == 0 {
		return hash.Hash{}, true, 0, nil
	}
	var size int64
	for _, e := range out {
		size += e.Size
	}
	data, nh, err := Encode(out)
	if err != nil {
		return hash.Hash{}, false, 0, err
	}
	a.pending = append(a.pending, pendingTree{nh, data})
	return nh, false, size, nil
}

// Apply applies the changes of commit number commit to the tree root inside
// the transaction tx (02 §6). Without conflicts it writes the new trees and
// returns the new root; with conflicts it writes nothing and returns them, in
// a deterministic order. The result does not depend on the order of changes.
func (s *Store) Apply(ctx context.Context, tx *sql.Tx, repoID int64, root hash.Hash, commit int64, changes []Change) (*Result, error) {
	top, err := buildNodes(changes)
	if err != nil {
		return nil, err
	}
	a := &applier{s: s, q: tx, repoID: repoID, commit: commit}
	newRoot, empty, _, err := a.apply(ctx, root, top)
	if err != nil {
		return nil, err
	}
	if len(a.conflicts) > 0 {
		return &Result{Conflicts: a.conflicts}, nil
	}
	if empty {
		data, h, err := Encode(nil)
		if err != nil {
			return nil, err
		}
		a.pending = append(a.pending, pendingTree{h, data})
		newRoot = h
	}
	for _, p := range a.pending {
		if err := put(ctx, tx, repoID, p.h, p.data); err != nil {
			return nil, err
		}
	}
	if newRoot.IsZero() {
		return nil, fmt.Errorf("trees: Apply produced no root")
	}
	return &Result{Root: newRoot}, nil
}
