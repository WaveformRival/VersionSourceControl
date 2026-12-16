package workspace

import (
	"errors"
	"io/fs"
	"os"

	"avcs/pkg/core/paths"
	"avcs/pkg/rpcproto"
)

// readOnlyLocked is the rule of 04 §7: a file is read-only exactly when this
// holds; userID is the current user of the server. mu is held.
func (w *Workspace) readOnlyLocked(key string, f *FileRec, userID int64) bool {
	if !w.repo.Settings.EnforceReadonly || f.HaveBlob == nil || !w.lockM.Match(f.Path) ||
		w.localStateLocked(f) != rpcproto.LocalUnchanged {
		return false
	}
	l, locked := w.locks[key]
	return !locked || userID == 0 || l.Owner.ID != userID
}

// applyReadOnly sets the attribute of the tracked files on disk by the rule
// of 04 §7: of those with the keys, or of all when keys is nil. Failures are
// only logged.
func (w *Workspace) applyReadOnly(keys []string, userID int64) {
	type file struct {
		path string
		on   bool
	}
	var list []file
	w.mu.RLock()
	add := func(key string) {
		if f := w.files[key]; f != nil && f.HaveBlob != nil && f.DiskSize != nil {
			list = append(list, file{f.Path, w.readOnlyLocked(key, f, userID)})
		}
	}
	if keys == nil {
		for key := range w.files {
			add(key)
		}
	} else {
		for _, key := range keys {
			add(key)
		}
	}
	w.mu.RUnlock()
	for _, f := range list {
		// Most files are as they should be: only the others are looked at closer,
		// which keeps a pass over a large project short.
		abs := paths.ToOS(w.root, f.path)
		info, err := os.Stat(abs)
		if err == nil && (info.Mode().Perm()&0o200 == 0) == f.on {
			continue
		}
		if err == nil {
			if viaLink(w.root, f.path) {
				continue
			}
			err = setReadOnly(abs, f.on)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			w.o.Logger.Warn("set the read-only attribute", "path", f.path, "error", err)
		}
	}
}
