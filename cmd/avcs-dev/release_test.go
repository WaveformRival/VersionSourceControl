package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// T7.2: the part of Markdown that the guides use (07 §7).
func TestMarkdownToHTML(t *testing.T) {
	out := markdownToHTML("# Заголовок <1>\r\n\r\nПервая строка\nвторая **жирная** и `a<b **не** [x](y)`.\n\n"+
		"1. один\n```\n<cmd> --x\n```\n2. два\n\n- пункт [сайт](https://example.test)\n\n| А | Б |\n|---|---|\n| 1 | 2 |\n", "T")

	for _, want := range []string{
		"<h1>Заголовок &lt;1&gt;</h1>",
		"<p>\nПервая строка\nвторая <strong>жирная</strong> и <code>a&lt;b **не** [x](y)</code>.</p>",
		"<li value=\"1\">один</li>\n</ol>\n<pre>&lt;cmd&gt; --x\n</pre>\n<ol>\n<li value=\"2\">два</li>",
		`<li>пункт <a href="https://example.test">сайт</a></li>`,
		"<tr><th>А</th><th>Б</th></tr>\n<tr><td>1</td><td>2</td></tr>\n</table>",
	} {
		require.Contains(t, out, want)
	}
}

// T7.2: the archives of the server keep the names and, in a tar, the right to run.
func TestPack(t *testing.T) {
	dir := t.TempDir()
	program, note := filepath.Join(dir, "avcs-server"), filepath.Join(dir, "n.txt")
	require.NoError(t, os.WriteFile(program, []byte("binary"), 0o600))
	require.NoError(t, os.WriteFile(note, []byte("note"), 0o600))

	archive := filepath.Join(dir, "a.tar.gz")
	require.NoError(t, packCmd([]string{"--out", archive, program + "*", "guide.txt=" + note}))
	f, err := os.Open(archive)
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	g, err := gzip.NewReader(f)
	require.NoError(t, err)
	r := tar.NewReader(g)
	modes := map[string]int64{}
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		modes[h.Name] = h.Mode
	}
	require.Equal(t, map[string]int64{"avcs-server": 0o755, "guide.txt": 0o644}, modes)

	archive = filepath.Join(dir, "a.zip")
	require.NoError(t, packCmd([]string{"--out", archive, program + "*", note}))
	z, err := zip.OpenReader(archive)
	require.NoError(t, err)
	defer func() { require.NoError(t, z.Close()) }()
	require.Len(t, z.File, 2)
	require.Equal(t, "avcs-server", z.File[0].Name)

	require.Error(t, packCmd([]string{"--out", filepath.Join(dir, "a.rar"), note}))
}
