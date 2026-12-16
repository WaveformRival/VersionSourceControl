// Package genproject makes test projects that are the same byte for byte for
// the same seed (docs/plan/08-testing.md §6.1).
package genproject

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"avcs/pkg/core/hash"
)

const (
	kib = int64(1) << 10
	mib = int64(1) << 20
	gib = int64(1) << 30
)

// Group is a set of files of one kind.
type Group struct {
	Count            int
	MinSize, MaxSize int64
	// Path is the repository path of the i-th file; n is a random number of the
	// seed and i, for the names that look like hashes.
	Path func(i int, n uint64) string
}

// Spec is the composition of a project.
type Spec struct {
	Groups []Group
	// Ini are text files, written as they are.
	Ini []string
}

var iniFiles = []string{
	"Config/DefaultEditor.ini", "Config/DefaultEngine.ini", "Config/DefaultGame.ini", "Config/DefaultInput.ini",
}

func assets(dir, prefix, ext string) func(int, uint64) string {
	return func(i int, _ uint64) string {
		return fmt.Sprintf("Content/%s/%s%02d/%s_%05d%s", dir, dir[:1], i/200, prefix, i, ext)
	}
}

// Small is the specification "small": about 2 GB.
func Small() Spec {
	return Spec{Ini: iniFiles, Groups: []Group{
		{Count: 2000, MinSize: 2 * kib, MaxSize: 64 * kib, Path: assets("Assets", "A", ".uasset")},
		{Count: 100, MinSize: 64 * kib, MaxSize: 20 * mib, Path: assets("Meshes", "SM", ".uasset")},
		{Count: 5, MinSize: 50 * mib, MaxSize: 200 * mib, Path: assets("Textures", "T", ".uasset")},
	}}
}

// Large is the specification "large": about 51 GB, most files in the layout
// of One File Per Actor.
func Large() Spec {
	return Spec{Ini: iniFiles, Groups: []Group{
		{Count: 95000, MinSize: 2 * kib, MaxSize: 64 * kib, Path: func(i int, n uint64) string {
			return fmt.Sprintf("Content/__ExternalActors__/Maps/L%d/%X/%02X/%016X%06X.uasset", i%3, n&0xf, (n>>4)&0xff, n, i)
		}},
		{Count: 4800, MinSize: 64 * kib, MaxSize: 10 * mib, Path: assets("Meshes", "SM", ".uasset")},
		{Count: 150, MinSize: 50 * mib, MaxSize: 150 * mib, Path: assets("Textures", "T", ".uasset")},
		{Count: 3, MinSize: 3 * gib, MaxSize: 3 * gib, Path: assets("Maps", "L", ".umap")},
	}}
}

// ByName returns the specification "small" or "large".
func ByName(name string) (Spec, error) {
	switch name {
	case "small":
		return Small(), nil
	case "large":
		return Large(), nil
	}
	return Spec{}, fmt.Errorf("unknown specification %q: small or large", name)
}

// File is one file of a project; Text is set for the text files.
type File struct {
	Path string
	Size int64
	Text string
}

// stream is the random bytes of the seed and the name.
func stream(seed uint64, name string) *rand.ChaCha8 {
	var key [8]byte
	binary.LittleEndian.PutUint64(key[:], seed)
	return rand.NewChaCha8(hash.Sum(append(key[:], name...)))
}

// Plan lists the files of the project, without writing anything.
func Plan(spec Spec, seed uint64) []File {
	var files []File
	for g, group := range spec.Groups {
		for i := range group.Count {
			r := rand.New(stream(seed, fmt.Sprintf("plan/%d/%d", g, i))) //nolint:gosec // G404: reproducible test data
			n := r.Uint64()
			files = append(files, File{
				Path: group.Path(i, n),
				Size: group.MinSize + r.Int64N(group.MaxSize-group.MinSize+1),
			})
		}
	}
	for _, p := range spec.Ini {
		r := rand.New(stream(seed, p)) //nolint:gosec // G404: reproducible test data
		var b strings.Builder
		b.WriteString("[/Script/Generated.Settings]\n")
		for i := range 40 {
			fmt.Fprintf(&b, "Value%02d=%d\n", i, r.IntN(100000))
		}
		files = append(files, File{Path: p, Size: int64(b.Len()), Text: b.String()})
	}
	return files
}

// Result describes a generated project.
type Result struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// TreeHash covers every path and content: equal for equal projects.
	TreeHash string `json:"tree_hash"`
}

// Generate writes the project into dir, which must be empty or absent, so that
// nothing of the user is ever overwritten.
func Generate(ctx context.Context, dir string, spec Spec, seed uint64) (Result, error) {
	var res Result
	entries, err := os.ReadDir(dir)
	switch {
	case err == nil && len(entries) > 0:
		return res, fmt.Errorf("the folder %s is not empty", dir)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return res, fmt.Errorf("read %s: %w", dir, err)
	}

	files := Plan(spec, seed)
	sums := make([]hash.Hash, len(files))
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), 8) {
		wg.Go(func() {
			buf := make([]byte, mib)
			for i := range next {
				sum, err := write(dir, files[i], seed, buf)
				if err != nil {
					cancel(err)
					return
				}
				sums[i] = sum
			}
		})
	}
feed:
	for i := range files {
		select {
		case next <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return res, err
	}

	lines := make([]string, len(files))
	for i, f := range files {
		res.Bytes += f.Size
		lines[i] = fmt.Sprintf("%s\t%d\t%s\n", f.Path, f.Size, sums[i])
	}
	slices.Sort(lines)
	res.Files = len(files)
	res.TreeHash = hash.Sum([]byte(strings.Join(lines, ""))).String()
	return res, nil
}

func write(dir string, f File, seed uint64, buf []byte) (sum hash.Hash, err error) {
	path := filepath.Join(dir, filepath.FromSlash(f.Path))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return sum, fmt.Errorf("create the folder of %s: %w", f.Path, err)
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // G302, G304: a file of a generated project
	if err != nil {
		return sum, fmt.Errorf("create %s: %w", f.Path, err)
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close %s: %w", f.Path, cerr)
		}
	}()
	h := hash.NewHasher()
	w := io.MultiWriter(out, h)
	if f.Text != "" {
		if _, err := io.WriteString(w, f.Text); err != nil {
			return sum, fmt.Errorf("write %s: %w", f.Path, err)
		}
		return h.Sum(), nil
	}
	content := stream(seed, f.Path)
	for left := f.Size; left > 0; {
		part := buf[:min(left, int64(len(buf)))]
		_, _ = content.Read(part) // ChaCha8.Read always fills the buffer
		if _, err := w.Write(part); err != nil {
			return sum, fmt.Errorf("write %s: %w", f.Path, err)
		}
		left -= int64(len(part))
	}
	return h.Sum(), nil
}
