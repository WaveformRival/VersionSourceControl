//go:build large

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/core/chunker"
	"avcs/pkg/core/compress"
	"avcs/pkg/core/hash"
)

const (
	s25Size     = 3 << 30 // the blob of S25: 3 GiB
	s25PeakMax  = 300 << 20
	s25Password = "s25-admin-password"
	s25Client   = "avcs-agent/1.0.0 windows"
)

// stream is a deterministic incompressible stream of n bytes (the worst case for the server).
func stream(n int64) io.Reader {
	var seed [32]byte
	copy(seed[:], "avcs-s25-large-blob")
	return io.LimitReader(rand.NewChaCha8(seed), n)
}

type s25Conn struct {
	t     *testing.T
	base  string
	token string
	http  *http.Client
}

func (c *s25Conn) do(method, path string, body io.Reader, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set(api.HeaderClient, s25Client)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return c.http.Do(req)
}

// json sends a JSON request and decodes a JSON answer into out (when it is not nil).
func (c *s25Conn) json(method, path string, in, out any) {
	c.t.Helper()
	var body io.Reader
	hdr := map[string]string{}
	if in != nil {
		raw, err := json.Marshal(in)
		require.NoError(c.t, err)
		body, hdr["Content-Type"] = bytes.NewReader(raw), "application/json"
	}
	resp, err := c.do(method, path, body, hdr)
	require.NoError(c.t, err)
	data, err := io.ReadAll(resp.Body)
	require.NoError(c.t, err)
	require.NoError(c.t, resp.Body.Close())
	require.Less(c.t, resp.StatusCode, 300, "%s %s: %s", method, path, data)
	if out != nil {
		require.NoError(c.t, json.Unmarshal(data, out))
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { require.NoError(t, l.Close()) }()
	tcp, ok := l.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return tcp.Port
}

// S25: a blob of 3 GiB goes through a real server process; its peak memory stays under 300 MiB.
func TestS25LargeBlob(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "avcs-server.exe")
	build := osexec.CommandContext(t.Context(), "go", "build", "-o", bin, ".") //nolint:gosec // G204: fixed arguments
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))

	port := freePort(t)
	cfgPath := filepath.Join(dir, "avcs-server.toml")
	data := filepath.ToSlash(filepath.Join(dir, "data"))
	require.NoError(t, os.WriteFile(cfgPath, fmt.Appendf(nil,
		"[server]\nlisten = \"127.0.0.1:%d\"\npublic_url = \"http://127.0.0.1:%d\"\n[tls]\nmode = \"none\"\n[storage]\ndata_dir = %q\n[gc]\nschedule = \"\"\n",
		port, port, data), 0o600))
	initCmd := osexec.CommandContext(t.Context(), bin, "init", "--admin-login", "admin", "--admin-password", s25Password, "--config", cfgPath) //nolint:gosec // G204: the binary built above
	out, err = initCmd.CombinedOutput()
	require.NoError(t, err, string(out))

	srv := osexec.CommandContext(context.Background(), bin, "run", "--config", cfgPath) //nolint:gosec // G204: the binary built above
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		_ = srv.Process.Kill() // the process of this test: stop it whatever happened
		_, _ = srv.Process.Wait()
	})

	c := &s25Conn{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port), http: &http.Client{Timeout: 5 * time.Minute}}
	require.Eventually(t, func() bool {
		resp, err := c.do("GET", "/healthz", nil, nil)
		if err != nil {
			return false
		}
		_ = resp.Body.Close() // the status is all that matters
		return resp.StatusCode == http.StatusOK
	}, 30*time.Second, 200*time.Millisecond)

	// The temporary password must be changed before anything else (S1).
	var login api.LoginResponse
	c.json("POST", "/api/v1/auth/login", api.LoginRequest{Login: "admin", Password: s25Password, DeviceName: "s25"}, &login)
	c.token = login.Token
	const newPassword = "s25-new-password-1"
	c.json("POST", "/api/v1/me/password", api.ChangePasswordRequest{OldPassword: s25Password, NewPassword: newPassword}, nil)
	c.json("POST", "/api/v1/auth/login", api.LoginRequest{Login: "admin", Password: newPassword, DeviceName: "s25"}, &login)
	c.token = login.Token
	c.json("POST", "/api/v1/repos", api.CreateRepoRequest{Name: "big"}, nil)

	// Upload: chunk the stream and PUT the chunks one by one.
	started := time.Now()
	var blob api.Blob
	blobHash, size, err := chunker.Split(t.Context(), stream(s25Size), func(ch chunker.Chunk, raw []byte) error {
		stored, code := compress.Encode(raw)
		resp, err := c.do("PUT", "/api/v1/repos/big/chunks/"+ch.Hash.String(), bytes.NewReader(stored), map[string]string{
			"Content-Type":        "application/octet-stream",
			api.HeaderCompression: strconv.Itoa(code),
			api.HeaderRawSize:     strconv.Itoa(len(raw)),
		})
		if err != nil {
			return err
		}
		body, rerr := io.ReadAll(resp.Body)
		if cerr := resp.Body.Close(); rerr == nil {
			rerr = cerr
		}
		if rerr != nil {
			return rerr
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			return fmt.Errorf("chunk %d: %d %s", ch.Index, resp.StatusCode, body)
		}
		blob.Chunks = append(blob.Chunks, api.BlobChunk{Hash: ch.Hash, Size: ch.Size})
		return nil
	})
	require.NoError(t, err)
	require.EqualValues(t, s25Size, size)
	blob.Hash, blob.Size = blobHash, size
	t.Logf("uploaded %d chunks in %s", len(blob.Chunks), time.Since(started).Round(time.Second))

	// Registration.
	var reg api.RegisterBlobsResponse
	c.json("POST", "/api/v1/repos/big/blobs", api.RegisterBlobsRequest{Blobs: []api.Blob{blob}}, &reg)
	require.Equal(t, []hash.Hash{blobHash}, []hash.Hash(reg.Created))

	// Download by the manifest of the server, and the hash of the whole stream.
	var mf api.ManifestsResponse
	c.json("POST", "/api/v1/repos/big/blobs/manifests", api.HashesRequest{Hashes: []hash.Hash{blobHash}}, &mf)
	require.Len(t, mf.Manifests, 1)
	require.Equal(t, int64(s25Size), mf.Manifests[0].Size)
	hr := hash.NewHasher()
	var total int64
	for _, mc := range mf.Manifests[0].Chunks {
		resp, err := c.do("GET", "/api/v1/repos/big/chunks/"+mc.Hash.String(), nil, nil)
		require.NoError(t, err)
		stored, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusOK, resp.StatusCode)
		raw, err := compress.Decode(stored, mc.Compression, int(mc.Size))
		require.NoError(t, err)
		_, err = hr.Write(raw)
		require.NoError(t, err)
		total += int64(len(raw))
	}
	require.EqualValues(t, s25Size, total)
	require.Equal(t, blobHash, hr.Sum(), "the downloaded stream has the hash of the blob")

	peak, err := peakMemory(srv.Process.Pid)
	require.NoError(t, err)
	t.Logf("S25: peak memory of the server %.1f MiB (limit %d MiB), total time %s", float64(peak)/(1<<20), s25PeakMax>>20, time.Since(started).Round(time.Second))
	require.Less(t, peak, int64(s25PeakMax), "peak memory of the server")
}
