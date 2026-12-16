package services

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxCopies bounds the search for a free name of a copy.
const maxCopies = 1000

// asideName is the n-th name of a copy of path: "a.mine.uasset", "a.mine2.uasset".
func asideName(path string, n int) string {
	ext := filepath.Ext(path)
	suffix := ".mine"
	if n > 1 {
		suffix += strconv.Itoa(n)
	}
	return strings.TrimSuffix(path, ext) + suffix + ext
}

// copyAside writes a verified copy of path under the first free name of
// asideName. An existing file is never replaced.
func copyAside(path string) (dest string, err error) {
	// The pattern "*.tmp" is ignored by the working copy (02 §12).
	tmp, err := os.CreateTemp(filepath.Dir(path), "avcs-copy-*.tmp")
	if err != nil {
		return "", err
	}
	defer func() {
		if err == nil {
			return
		}
		// Closed already on some paths; the first error is the one to report.
		_ = tmp.Close()
		if rmErr := os.Remove(tmp.Name()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
	}()

	sum, err := copyContent(tmp, path)
	if err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	written, err := copyContent(io.Discard, tmp.Name())
	if err != nil {
		return "", err
	}
	if !bytes.Equal(sum, written) {
		return "", errors.New("копия не совпала с файлом")
	}
	for n := 1; n <= maxCopies; n++ {
		dest = asideName(path, n)
		err = moveNew(tmp.Name(), dest)
		if err == nil {
			return dest, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("слишком много копий файла %s", filepath.Base(path))
}

// copyContent writes the file to w and returns the SHA-256 of what was read.
func copyContent(w io.Writer, path string) (sum []byte, err error) {
	f, err := os.Open(path) //nolint:gosec // G304: a file of the working copy the user chose
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
