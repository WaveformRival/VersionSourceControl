package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
)

// trackedFiles lists the tracked files of the model, the candidates of removal.
func (w *Workspace) trackedFiles() []FileRec {
	var out []FileRec
	for _, f := range w.Files() {
		if f.HaveBlob != nil {
			out = append(out, f)
		}
	}
	return out
}

// deleteUnchanged deletes the files that the server has: only those whose
// content on disk, read now, is exactly the version that was received. Changed,
// new and ignored files stay, as do the folders that are not empty. It returns
// the repository paths that could not be deleted.
func deleteUnchanged(root string, files []FileRec) (failed []string) {
	dirs := map[string]struct{}{}
	for _, f := range files {
		if paths.Validate(f.Path) != nil || viaLink(root, f.Path) {
			continue // never delete outside the working copy
		}
		abs := paths.ToOS(root, f.Path)
		same, err := sameContent(abs, *f.HaveBlob)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				failed = append(failed, f.Path)
			}
			continue
		}
		if !same {
			continue
		}
		if err := makeWritable(abs); err != nil {
			failed = append(failed, f.Path)
			continue
		}
		if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, f.Path)
			continue
		}
		for d := filepath.Dir(abs); len(d) > len(root); d = filepath.Dir(d) {
			dirs[d] = struct{}{}
		}
	}
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) }) // the deepest first
	for _, d := range list {
		_ = os.Remove(d) // fails on a folder that is not empty, which then stays
	}
	sort.Strings(failed)
	return failed
}

// viaLink reports whether a folder on the way to the file, or the file itself,
// is a link: it could lead outside the working copy.
func viaLink(root, path string) bool {
	p := paths.ToOS(root, path)
	for len(p) > len(root) {
		info, err := os.Lstat(p)
		if err == nil && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return true
		}
		p = filepath.Dir(p)
	}
	return false
}

func sameContent(abs string, want hash.Hash) (same bool, err error) {
	info, err := os.Lstat(abs)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	f, err := os.Open(abs) //nolint:gosec // G304: a file of the working copy
	if err != nil {
		return false, err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close %s: %w", abs, cerr)
		}
	}()
	h := hash.NewHasher()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return h.Sum() == want, nil
}
