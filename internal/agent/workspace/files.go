package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"avcs/pkg/core/paths"
)

// placeFile moves a downloaded file to its place in the working copy,
// atomically also over a read-only file (04 §6.2 step 3).
func placeFile(ctx context.Context, root, path, tmp string) (fs.FileInfo, error) {
	abs := paths.ToOS(root, path)
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return nil, err
	}
	err := retryInUse(ctx, func() error {
		if err := makeWritable(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return replaceFile(tmp, abs)
	})
	if err != nil {
		return nil, err
	}
	return os.Stat(abs)
}

// removeFile removes a file of the working copy and the folders that became
// empty by that; .avcs and the root stay (04 §6.2 step 4).
func removeFile(ctx context.Context, root, path string) error {
	abs := paths.ToOS(root, path)
	err := retryInUse(ctx, func() error {
		if err := makeWritable(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	for dir := filepath.Dir(abs); len(dir) > len(root) && inside(root, dir); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break // not empty
		}
	}
	return nil
}
