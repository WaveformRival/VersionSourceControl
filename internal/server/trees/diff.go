package trees

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

// DiffEntry is one difference between two trees (02 §7).
type DiffEntry struct {
	Path   string
	Action api.ChangeAction
	// OldBlob is set for modify and delete, NewBlob for add and modify.
	OldBlob hash.Hash
	NewBlob hash.Hash
	// Size and Commit are those of the new file, or of the old one for delete.
	Size   int64
	Commit int64
}

// Diff walks the trees a and b depth first and calls emit for every
// difference; the zero hash is the empty tree, so Diff(zero, b) is the whole
// snapshot of b. The order is deterministic. A non-nil error of emit stops the
// walk and is returned.
func (s *Store) Diff(ctx context.Context, q Querier, repoID int64, a, b hash.Hash, emit func(DiffEntry) error) error {
	return s.diff(ctx, q, repoID, a, b, "", emit)
}

func (s *Store) diff(ctx context.Context, q Querier, repoID int64, a, b hash.Hash, prefix string, emit func(DiffEntry) error) error {
	if a == b {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ea, err := s.Load(ctx, q, repoID, a)
	if err != nil {
		return err
	}
	eb, err := s.Load(ctx, q, repoID, b)
	if err != nil {
		return err
	}
	byA := make(map[string]*Entry, len(ea))
	for i := range ea {
		byA[strings.ToLower(ea[i].Name)] = &ea[i]
	}
	byB := make(map[string]*Entry, len(eb))
	for i := range eb {
		byB[strings.ToLower(eb[i].Name)] = &eb[i]
	}
	type item struct {
		sortName string
		a, b     *Entry
	}
	var items []item
	for ln, y := range byB {
		items = append(items, item{y.Name, byA[ln], y})
	}
	for ln, x := range byA {
		if byB[ln] == nil {
			items = append(items, item{x.Name, x, nil})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].sortName < items[j].sortName })

	for _, it := range items {
		if err := s.diffEntry(ctx, q, repoID, prefix, it.a, it.b, emit); err != nil {
			return err
		}
	}
	return nil
}

func fileEvent(prefix string, e *Entry, action api.ChangeAction, oldBlob, newBlob hash.Hash) DiffEntry {
	return DiffEntry{Path: prefix + e.Name, Action: action, OldBlob: oldBlob, NewBlob: newBlob, Size: e.Size, Commit: e.Commit}
}

func (s *Store) diffEntry(ctx context.Context, q Querier, repoID int64, prefix string, ea, eb *Entry, emit func(DiffEntry) error) error {
	var ha, hb hash.Hash
	var err error
	if ea != nil {
		if ha, err = parseHash(*ea); err != nil {
			return err
		}
	}
	if eb != nil {
		if hb, err = parseHash(*eb); err != nil {
			return err
		}
	}
	isFile := func(e *Entry) bool { return e != nil && e.Type == TypeFile }
	isDir := func(e *Entry) bool { return e != nil && e.Type == TypeDir }

	switch {
	case ea == nil && isFile(eb):
		return emit(fileEvent(prefix, eb, api.ActionAdd, hash.Hash{}, hb))
	case isFile(ea) && eb == nil:
		return emit(fileEvent(prefix, ea, api.ActionDelete, ha, hash.Hash{}))
	case isFile(ea) && isFile(eb):
		switch {
		case ha != hb:
			return emit(fileEvent(prefix, eb, api.ActionModify, ha, hb))
		case ea.Name != eb.Name:
			if err := emit(fileEvent(prefix, ea, api.ActionDelete, ha, hash.Hash{})); err != nil {
				return err
			}
			return emit(fileEvent(prefix, eb, api.ActionAdd, hash.Hash{}, hb))
		}
		return nil
	case isDir(ea) && isDir(eb):
		return s.diff(ctx, q, repoID, ha, hb, prefix+eb.Name+"/", emit)
	case ea == nil && isDir(eb):
		return s.diff(ctx, q, repoID, hash.Hash{}, hb, prefix+eb.Name+"/", emit)
	case isDir(ea) && eb == nil:
		return s.diff(ctx, q, repoID, ha, hash.Hash{}, prefix+ea.Name+"/", emit)
	case isFile(ea) && isDir(eb):
		if err := emit(fileEvent(prefix, ea, api.ActionDelete, ha, hash.Hash{})); err != nil {
			return err
		}
		return s.diff(ctx, q, repoID, hash.Hash{}, hb, prefix+eb.Name+"/", emit)
	case isDir(ea) && isFile(eb):
		if err := s.diff(ctx, q, repoID, ha, hash.Hash{}, prefix+ea.Name+"/", emit); err != nil {
			return err
		}
		return emit(fileEvent(prefix, eb, api.ActionAdd, hash.Hash{}, hb))
	}
	return fmt.Errorf("tree entry of an unknown type: %v / %v", ea, eb)
}

// Resolve walks prefix ("" is the root, "A/b" a folder; case does not matter)
// from the tree root and returns the tree of that folder and its path with the
// names as the trees spell them. found is false when there is no such folder
// (a file on the way counts as none); the hash is then zero and the path is
// the prefix as given.
func (s *Store) Resolve(ctx context.Context, q Querier, repoID int64, root hash.Hash, prefix string) (h hash.Hash, canon string, found bool, err error) {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return root, "", true, nil
	}
	cur := root
	var names []string
	for _, seg := range strings.Split(prefix, "/") {
		entries, err := s.Load(ctx, q, repoID, cur)
		if err != nil {
			return hash.Hash{}, prefix, false, err
		}
		next := (*Entry)(nil)
		for i := range entries {
			if strings.EqualFold(entries[i].Name, seg) {
				next = &entries[i]
				break
			}
		}
		if next == nil || next.Type != TypeDir {
			return hash.Hash{}, prefix, false, nil
		}
		if cur, err = parseHash(*next); err != nil {
			return hash.Hash{}, prefix, false, err
		}
		names = append(names, next.Name)
	}
	return cur, strings.Join(names, "/"), true, nil
}

// DiffUnder is Diff limited to the folder prefix of both trees; the paths
// that emit gets are complete, from the root.
func (s *Store) DiffUnder(ctx context.Context, q Querier, repoID int64, a, b hash.Hash, prefix string, emit func(DiffEntry) error) error {
	ha, ca, fa, err := s.Resolve(ctx, q, repoID, a, prefix)
	if err != nil {
		return err
	}
	hb, cb, fb, err := s.Resolve(ctx, q, repoID, b, prefix)
	if err != nil {
		return err
	}
	canon := cb
	if !fb {
		canon = ca
	}
	if !fa && !fb {
		return nil
	}
	if canon != "" {
		canon += "/"
	}
	return s.diff(ctx, q, repoID, ha, hb, canon, emit)
}

// Lookup finds the file at path (case-insensitive) in the tree with the root
// and returns its entry, or nil when there is no file there. The entry's Name
// is the last segment as the tree spells it.
func (s *Store) Lookup(ctx context.Context, q Querier, repoID int64, root hash.Hash, path string) (*Entry, error) {
	dir, name := "", path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		dir, name = path[:i], path[i+1:]
	}
	h, _, found, err := s.Resolve(ctx, q, repoID, root, dir)
	if err != nil || !found {
		return nil, err
	}
	entries, err := s.Load(ctx, q, repoID, h)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if strings.EqualFold(entries[i].Name, name) && entries[i].Type == TypeFile {
			e := entries[i]
			return &e, nil
		}
	}
	return nil, nil
}
