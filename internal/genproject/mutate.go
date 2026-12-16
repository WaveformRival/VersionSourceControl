package genproject

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"avcs/pkg/brand"
)

// MutateOptions say what Mutate changes.
type MutateOptions struct {
	// Files is how many files are changed.
	Files int
	// Percent of the bytes of each file are changed, in one run of bytes.
	Percent float64
	Seed    uint64
	// MaxSize leaves out larger files; 0 means all sizes.
	MaxSize int64
}

// Mutate changes the bytes of some binary assets (*.uasset, *.umap) of dir in
// place, keeping their sizes; a read-only attribute is removed, as a person
// does by hand. It returns the paths of the changed files.
func Mutate(ctx context.Context, dir string, o MutateOptions) ([]string, error) {
	if o.Files <= 0 || o.Percent <= 0 || o.Percent > 100 {
		return nil, errors.New("files must be above 0, percent above 0 and at most 100")
	}
	list, err := Assets(dir, o.MaxSize)
	if err != nil {
		return nil, err
	}
	if len(list) < o.Files {
		return nil, fmt.Errorf("%s holds %d assets, %d are asked for", dir, len(list), o.Files)
	}
	r := rand.New(stream(o.Seed, "mutate")) //nolint:gosec // G404: reproducible test data
	r.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
	list = list[:o.Files]
	slices.Sort(list)
	for _, rel := range list {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := mutate(filepath.Join(dir, filepath.FromSlash(rel)), o.Percent, stream(o.Seed, rel)); err != nil {
			return nil, fmt.Errorf("change %s: %w", rel, err)
		}
	}
	return list, nil
}

// Assets lists the non-empty *.uasset and *.umap files of dir, sorted. The
// service folder of a working copy and the folders Unreal writes are left out.
func Assets(dir string, maxSize int64) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case brand.WorkspaceDir, "Saved", "Intermediate", "DerivedDataCache", "Binaries":
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".uasset" && ext != ".umap" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() == 0 || (maxSize > 0 && info.Size() > maxSize) {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	slices.Sort(out)
	return out, nil
}

func mutate(path string, percent float64, random *rand.ChaCha8) (err error) {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o200 == 0 {
		if err := os.Chmod(path, info.Mode().Perm()|0o200); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // G304: a file of the folder the developer named
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	size := info.Size()
	n := min(max(int64(float64(size)*percent/100), 1), size)
	offset := rand.New(random).Int64N(size - n + 1) //nolint:gosec // G404: reproducible test data
	buf, noise := make([]byte, min(n, mib)), make([]byte, min(n, mib))
	for done := int64(0); done < n; {
		part := buf[:min(n-done, int64(len(buf)))]
		if _, err := f.ReadAt(part, offset+done); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		_, _ = random.Read(noise[:len(part)]) // ChaCha8.Read always fills the buffer
		for i := range part {
			part[i] ^= noise[i] | 1 // never zero: every byte of the run changes
		}
		if _, err := f.WriteAt(part, offset+done); err != nil {
			return err
		}
		done += int64(len(part))
	}
	return nil
}
