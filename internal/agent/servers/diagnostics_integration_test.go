//go:build windows && integration

package servers_test

import (
	"archive/zip"
	"io"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/creds"
	"avcs/internal/testutil"
	"avcs/pkg/rpcproto"
)

// T3.14: the diagnostics of a logged in agent hold no token and no password.
func TestDiagnosticsHasNoTokens(t *testing.T) {
	srv := testutil.StartServer(t)
	mem := creds.NewMemory()
	a := startAgent(t, t.TempDir(), mem)
	url := "https://" + srv.Addr

	var probe rpcproto.AuthProbeResult
	require.NoError(t, a.call(t, rpcproto.MethodAuthProbe, rpcproto.ServerParams{ServerURL: url}, &probe))
	require.NoError(t, a.call(t, rpcproto.MethodAuthTrustCert, rpcproto.TrustCertParams{ServerURL: url, Fingerprint: probe.Cert.Fingerprint}, nil))
	require.NoError(t, a.call(t, rpcproto.MethodAuthLogin, rpcproto.AuthLoginParams{ServerURL: url, Login: "admin", Password: testutil.TestPassword}, nil))
	a.waitState(t, url, rpcproto.ConnOnline)
	cred, err := mem.Get(url)
	require.NoError(t, err)
	require.NotEmpty(t, cred.Token)

	dest := filepath.Join(t.TempDir(), "diag.zip")
	require.NoError(t, a.call(t, rpcproto.MethodAgentDiagnostics, rpcproto.DiagnosticsParams{DestPath: dest}, nil))

	z, err := zip.OpenReader(dest)
	require.NoError(t, err)
	defer func() { require.NoError(t, z.Close()) }()
	var all []byte
	for _, f := range z.File {
		r, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		require.NotContains(t, string(b), cred.Token, f.Name)
		require.NotContains(t, string(b), testutil.TestPassword, f.Name)
		all = append(all, b...)
	}
	require.Contains(t, string(all), url, "the search looked into real data")
}
