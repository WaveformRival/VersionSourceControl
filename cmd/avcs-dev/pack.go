package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// packFile is a file of the distribution under its name in the archive.
type packFile struct {
	name, path string
	executable bool
}

func inOut(args []string, e env) (in, out string, err error) {
	err = flags(e, args, func(fs *flag.FlagSet) {
		fs.StringVar(&in, "in", "", "source file")
		fs.StringVar(&out, "out", "", "result file")
	}, "in", "out")
	return in, out, err
}

// packCmd is pack --out a.zip|a.tar.gz [name=]file[*]...; a star after a file
// marks a program, which a tar keeps executable also when it is packed on Windows.
func packCmd(args []string) error {
	if len(args) < 3 || args[0] != "--out" {
		return errUsage
	}
	var files []packFile
	for _, arg := range args[2:] {
		f := packFile{path: strings.TrimSuffix(arg, "*"), executable: strings.HasSuffix(arg, "*")}
		if name, path, ok := strings.Cut(f.path, "="); ok {
			f.name, f.path = name, path
		} else {
			f.name = filepath.Base(f.path)
		}
		files = append(files, f)
	}
	return pack(args[1], files)
}

func pack(out string, files []packFile) (err error) {
	target, err := os.Create(out) //nolint:gosec // G304: the file the developer named
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, target.Close()) }()
	switch {
	case strings.HasSuffix(out, ".zip"):
		return packZip(target, files)
	case strings.HasSuffix(out, ".tar.gz"):
		return packTar(target, files)
	}
	return fmt.Errorf("unknown kind of archive: %s", out)
}

func packZip(w io.Writer, files []packFile) (err error) {
	z := zip.NewWriter(w)
	defer func() { err = errors.Join(err, z.Close()) }()
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil {
			return err
		}
		entry, err := z.Create(f.name)
		if err != nil {
			return err
		}
		if _, err := entry.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func packTar(w io.Writer, files []packFile) (err error) {
	g := gzip.NewWriter(w)
	t := tar.NewWriter(g)
	defer func() { err = errors.Join(err, t.Close(), g.Close()) }()
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil {
			return err
		}
		info, err := os.Stat(f.path)
		if err != nil {
			return err
		}
		mode := int64(0o644)
		if f.executable {
			mode = 0o755
		}
		header := &tar.Header{Name: f.name, Mode: mode, Size: int64(len(data)), ModTime: info.ModTime(), Typeflag: tar.TypeReg}
		if err := t.WriteHeader(header); err != nil {
			return err
		}
		if _, err := t.Write(data); err != nil {
			return err
		}
	}
	return nil
}
