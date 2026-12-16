//go:build windows && integration && large

package workspace_test

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/creds"
	"avcs/internal/testutil"
	"avcs/pkg/rpcproto"
)

// writeNoise writes size bytes of content that does not compress.
func writeNoise(t *testing.T, path string, size int) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	r := rand.NewChaCha8([32]byte{byte(size >> 20)})
	buf := make([]byte, 1<<20)
	for left := size; left > 0; left -= len(buf) {
		_, _ = r.Read(buf) // never fails
		_, err = f.Write(buf[:min(left, len(buf))])
		require.NoError(t, err)
	}
	require.NoError(t, f.Close())
}

// A16 (08): the upload of a 2 GiB file is cut at half; the next commit sends
// only what the server does not have.
func TestA16LargeUploadInterrupted(t *testing.T) {
	const size = 2 << 30
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	proxy := testutil.NewFlakyProxy(t, srv.Addr)
	url := "https://" + proxy.Addr()
	c, _, _ := startAgent(t, t.TempDir(), creds.NewMemory())
	s := synced{t: t, c: c, srv: srv}
	s.call(rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: srv.Pin}, nil)
	s.call(rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: url, Login: "admin", Password: testutil.TestPassword}, nil)
	p := s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w"))
	p.ServerURL = url
	s, _ = s.create(p)
	writeNoise(t, s.abs("huge.uasset"), size)

	proxy.DisableAfterUpload(size / 2)
	_, err := s.tryCommit("cut")
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeServerUnreachable), "%v", err)
	proxy.SetEnabled(true)

	res := s.commit("again")
	t.Logf("uploaded %d MiB of %d", res.UploadedBytes>>20, size>>20)
	require.LessOrEqual(t, res.UploadedBytes, int64(size*55/100))
	require.GreaterOrEqual(t, res.UploadedBytes+res.DedupBytes, int64(size))
}

// A17 (08): 1% of a 500 MiB file is changed in place; little is uploaded.
func TestA17LargeSmallChange(t *testing.T) {
	const size = 500 << 20
	srv := testutil.StartServer(t)
	srv.CreateRepo(t, "villa")
	s := loggedIn(t, srv)
	s, _ = s.create(s.params(rpcproto.ModeClone, "villa", filepath.Join(t.TempDir(), "w")))
	writeNoise(t, s.abs("big.uasset"), size)
	s.commit("first")

	require.NoError(t, os.Chmod(s.abs("big.uasset"), 0o600))
	f, err := os.OpenFile(s.abs("big.uasset"), os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteAt([]byte(noise(42, size/100)), size/3)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	res := s.commit("one percent")
	t.Logf("uploaded %d MiB", res.UploadedBytes>>20)
	require.LessOrEqual(t, res.UploadedBytes, int64(50<<20))
}
