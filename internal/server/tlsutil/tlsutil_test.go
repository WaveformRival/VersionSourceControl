package tlsutil_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/internal/server/tlsutil"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func host(name string) func() (string, error) {
	return func() (string, error) { return name, nil }
}

func opts(extra ...string) tlsutil.Options {
	return tlsutil.Options{
		PublicURL: "https://vcs.studio.local:7443",
		ExtraSANs: extra,
		Hostname:  host("SRV-01"),
		Clock:     clock.NewFake(t0),
	}
}

func parseCert(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	require.NotNil(t, block)
	require.Equal(t, "CERTIFICATE", block.Type)
	c, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	return c
}

func TestGeneratedCertificateHasTheNamesOfThePlan(t *testing.T) {
	g, err := tlsutil.GenerateSelfSigned(opts("studio-nas", "10.0.0.5", "VCS.Studio.Local"))
	require.NoError(t, err)
	c := parseCert(t, g.CertPEM)

	// 07 §2: the host of public_url, the computer name, localhost, 127.0.0.1 and the extras.
	require.Equal(t, []string{"localhost", "srv-01", "studio-nas", "vcs.studio.local"}, c.DNSNames,
		"names are lower case, without duplicates, sorted")
	var ips []string
	for _, ip := range c.IPAddresses {
		ips = append(ips, ip.String())
	}
	require.Equal(t, []string{"10.0.0.5", "127.0.0.1"}, ips)

	for _, name := range []string{"vcs.studio.local", "srv-01", "localhost", "studio-nas", "10.0.0.5", "127.0.0.1"} {
		require.NoError(t, c.VerifyHostname(name), name)
	}
	require.Error(t, c.VerifyHostname("evil.example.com"))
	require.Error(t, c.VerifyHostname("10.0.0.6"))
	require.Equal(t, "vcs.studio.local", c.Subject.CommonName)
}

func TestPublicURLWithAnIPAddress(t *testing.T) {
	o := opts()
	o.PublicURL = "https://192.168.1.10:7443"
	g, err := tlsutil.GenerateSelfSigned(o)
	require.NoError(t, err)
	c := parseCert(t, g.CertPEM)
	require.NoError(t, c.VerifyHostname("192.168.1.10"))
	require.NotContains(t, c.DNSNames, "192.168.1.10", "an IP address is not a DNS name")
}

func TestIPv6AndHostnameFailure(t *testing.T) {
	o := opts("::1", "fe80::1")
	o.PublicURL = "https://[2001:db8::5]:7443"
	o.Hostname = func() (string, error) { return "", errors.New("no hostname") }
	g, err := tlsutil.GenerateSelfSigned(o)
	require.NoError(t, err, "a missing computer name does not stop the generation")
	c := parseCert(t, g.CertPEM)
	require.NoError(t, c.VerifyHostname("2001:db8::5"))
	require.NoError(t, c.VerifyHostname("::1"))
	require.NoError(t, c.VerifyHostname("localhost"))
}

func TestCertificateParameters(t *testing.T) {
	g, err := tlsutil.GenerateSelfSigned(opts())
	require.NoError(t, err)
	c := parseCert(t, g.CertPEM)

	// ECDSA P-256 (07 §2).
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	require.True(t, ok, "the key is ECDSA")
	require.Equal(t, elliptic.P256(), pub.Curve)

	// Ten years from now (07 §2), valid a few minutes before now.
	require.Equal(t, t0.AddDate(10, 0, 0), c.NotAfter)
	require.Equal(t, t0.Add(-5*time.Minute), c.NotBefore)

	require.False(t, c.IsCA)
	require.Equal(t, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, c.ExtKeyUsage)
	require.Equal(t, x509.KeyUsageDigitalSignature, c.KeyUsage)
	require.NoError(t, c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature), "the certificate is signed by its own key")

	// The key fits the certificate.
	_, err = tls.X509KeyPair(g.CertPEM, g.KeyPEM)
	require.NoError(t, err)
	block, _ := pem.Decode(g.KeyPEM)
	require.Equal(t, "PRIVATE KEY", block.Type)
}

func TestEveryCertificateIsDifferent(t *testing.T) {
	a, err := tlsutil.GenerateSelfSigned(opts())
	require.NoError(t, err)
	b, err := tlsutil.GenerateSelfSigned(opts())
	require.NoError(t, err)
	require.NotEqual(t, a.KeyPEM, b.KeyPEM)
	require.NotEqual(t, parseCert(t, a.CertPEM).SerialNumber, parseCert(t, b.CertPEM).SerialNumber)
	require.Positive(t, parseCert(t, a.CertPEM).SerialNumber.Sign())
}

func TestGenerationErrors(t *testing.T) {
	o := opts()
	o.Clock = nil
	_, err := tlsutil.GenerateSelfSigned(o)
	require.ErrorContains(t, err, "Clock")

	o = opts()
	o.PublicURL = "not a url"
	_, err = tlsutil.GenerateSelfSigned(o)
	require.ErrorContains(t, err, "public_url")
}

var fingerprintFormat = regexp.MustCompile(`^([0-9A-F]{2}:){31}[0-9A-F]{2}$`)

func TestFingerprintFormat(t *testing.T) {
	// 07 §2: SHA-256 of the DER, hex in upper case, pairs separated by colons.
	der := []byte("any bytes")
	sum := sha256.Sum256(der)
	want := strings.ToUpper(hex.EncodeToString(sum[:]))
	got := tlsutil.Fingerprint(der)
	require.Regexp(t, fingerprintFormat, got)
	require.Equal(t, 95, len(got))
	require.Equal(t, want, strings.ReplaceAll(got, ":", ""))

	// A known value: SHA-256 of the empty input.
	require.Equal(t,
		"E3:B0:C4:42:98:FC:1C:14:9A:FB:F4:C8:99:6F:B9:24:27:AE:41:E4:64:9B:93:4C:A4:95:99:1B:78:52:B8:55",
		tlsutil.Fingerprint(nil))

	// The pin of the agent is the same digest in lower case without colons (04 §8.1).
	pin := tlsutil.PinHex(der)
	require.Equal(t, strings.ToLower(want), pin)
	require.Equal(t, got, tlsutil.FormatFingerprint(sum[:]))
}

func newConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.Storage.DataDir = filepath.Join(t.TempDir(), "data")
	return &cfg
}

func TestEnsureSelfSignedCreatesTheFilesOnce(t *testing.T) {
	cfg := newConfig(t)
	clk := clock.NewFake(t0)

	created, err := tlsutil.EnsureSelfSigned(cfg, host("SRV-01"), clk)
	require.NoError(t, err)
	require.True(t, created)

	dir := filepath.Join(cfg.Storage.DataDir, "tls")
	cert, err := os.ReadFile(filepath.Join(dir, "server.crt"))
	require.NoError(t, err)
	key, err := os.ReadFile(filepath.Join(dir, "server.key"))
	require.NoError(t, err)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 2, "no temporary files are left")

	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(dir, "server.key"))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "the key is private")
	}

	// A second run keeps the certificate: clients have its fingerprint pinned.
	clk.Advance(24 * time.Hour)
	created, err = tlsutil.EnsureSelfSigned(cfg, host("OTHER"), clk)
	require.NoError(t, err)
	require.False(t, created)
	cert2, err := os.ReadFile(filepath.Join(dir, "server.crt"))
	require.NoError(t, err)
	key2, err := os.ReadFile(filepath.Join(dir, "server.key"))
	require.NoError(t, err)
	require.Equal(t, cert, cert2)
	require.Equal(t, key, key2)
}

func TestEnsureSelfSignedUsesTheConfiguration(t *testing.T) {
	cfg := newConfig(t)
	cfg.Server.PublicURL = "https://vcs.example.org:8443"
	cfg.TLS.ExtraSANs = []string{"files.example.org", "10.1.2.3"}
	_, err := tlsutil.EnsureSelfSigned(cfg, host("box"), clock.NewFake(t0))
	require.NoError(t, err)

	info, err := tlsutil.Inspect(cfg)
	require.NoError(t, err)
	require.Equal(t, []string{"box", "files.example.org", "localhost", "vcs.example.org"}, info.DNSNames)
	require.Equal(t, []string{"10.1.2.3", "127.0.0.1"}, info.IPs)
}

func TestEnsureSelfSignedOtherModesDoNothing(t *testing.T) {
	for _, mode := range []string{config.TLSFiles, config.TLSNone} {
		cfg := newConfig(t)
		cfg.TLS.Mode = mode
		created, err := tlsutil.EnsureSelfSigned(cfg, host("x"), clock.NewFake(t0))
		require.NoError(t, err)
		require.False(t, created)
		_, err = os.Stat(cfg.Storage.DataDir)
		require.ErrorIs(t, err, os.ErrNotExist, "mode %s creates nothing", mode)
	}
}

func TestEnsureSelfSignedPartialStates(t *testing.T) {
	clk := clock.NewFake(t0)

	t.Run("a key without a certificate is an unfinished run and is replaced", func(t *testing.T) {
		cfg := newConfig(t)
		dir := filepath.Join(cfg.Storage.DataDir, "tls")
		require.NoError(t, os.MkdirAll(dir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "server.key"), []byte("old"), 0o600))
		created, err := tlsutil.EnsureSelfSigned(cfg, host("x"), clk)
		require.NoError(t, err)
		require.True(t, created)
		_, err = tlsutil.Load(cfg)
		require.NoError(t, err)
	})

	t.Run("a certificate without a key is an error and stays untouched", func(t *testing.T) {
		cfg := newConfig(t)
		dir := filepath.Join(cfg.Storage.DataDir, "tls")
		require.NoError(t, os.MkdirAll(dir, 0o750))
		crt := filepath.Join(dir, "server.crt")
		require.NoError(t, os.WriteFile(crt, []byte("precious"), 0o644)) //nolint:gosec // test file
		created, err := tlsutil.EnsureSelfSigned(cfg, host("x"), clk)
		require.Error(t, err)
		require.False(t, created)
		got, rerr := os.ReadFile(crt)
		require.NoError(t, rerr)
		require.Equal(t, "precious", string(got))
	})
}

func TestLoadSelfSigned(t *testing.T) {
	cfg := newConfig(t)
	_, err := tlsutil.Load(cfg)
	require.ErrorIs(t, err, tlsutil.ErrNotFound, "init has not run yet")
	require.ErrorContains(t, err, "server.crt")

	_, err = tlsutil.EnsureSelfSigned(cfg, host("SRV-01"), clock.NewFake(t0))
	require.NoError(t, err)
	l, err := tlsutil.Load(cfg)
	require.NoError(t, err)
	require.Regexp(t, fingerprintFormat, l.Info.Fingerprint)
	require.Equal(t, tlsutil.Fingerprint(l.Certificate.Certificate[0]), l.Info.Fingerprint)
	require.Equal(t, t0.AddDate(10, 0, 0), l.Info.NotAfter)
	require.NotNil(t, l.Certificate.Leaf)

	insp, err := tlsutil.Inspect(cfg)
	require.NoError(t, err)
	require.Equal(t, l.Info, insp, "Inspect and Load describe the certificate in the same way")
}

// filesConfig writes a certificate and key into the given files and returns a configuration of mode files.
func filesConfig(t *testing.T, g *tlsutil.Generated) *config.Config {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.TLS.Mode = config.TLSFiles
	cfg.TLS.CertFile = filepath.Join(dir, "my.pem")
	cfg.TLS.KeyFile = filepath.Join(dir, "my-key.pem")
	require.NoError(t, os.WriteFile(cfg.TLS.CertFile, g.CertPEM, 0o600))
	require.NoError(t, os.WriteFile(cfg.TLS.KeyFile, g.KeyPEM, 0o600))
	return &cfg
}

func TestLoadFilesMode(t *testing.T) {
	g, err := tlsutil.GenerateSelfSigned(opts())
	require.NoError(t, err)
	cfg := filesConfig(t, g)

	l, err := tlsutil.Load(cfg)
	require.NoError(t, err)
	require.Equal(t, tlsutil.Fingerprint(parseCert(t, g.CertPEM).Raw), l.Info.Fingerprint)
	require.Equal(t, cfg.TLS.CertFile, l.Info.Path)
	require.Contains(t, l.Info.DNSNames, "vcs.studio.local")
}

func TestLoadFilesModeWithAChain(t *testing.T) {
	leaf, err := tlsutil.GenerateSelfSigned(opts())
	require.NoError(t, err)
	other, err := tlsutil.GenerateSelfSigned(opts("other"))
	require.NoError(t, err)

	// The leaf comes first, an intermediate after it.
	chain := &tlsutil.Generated{CertPEM: append(append([]byte{}, leaf.CertPEM...), other.CertPEM...), KeyPEM: leaf.KeyPEM}
	cfg := filesConfig(t, chain)
	l, err := tlsutil.Load(cfg)
	require.NoError(t, err)
	require.Len(t, l.Certificate.Certificate, 2)
	require.Equal(t, tlsutil.Fingerprint(parseCert(t, leaf.CertPEM).Raw), l.Info.Fingerprint, "the fingerprint is the one of the leaf")
}

func TestLoadFilesModeErrors(t *testing.T) {
	a, err := tlsutil.GenerateSelfSigned(opts())
	require.NoError(t, err)
	b, err := tlsutil.GenerateSelfSigned(opts())
	require.NoError(t, err)

	t.Run("key of another certificate", func(t *testing.T) {
		cfg := filesConfig(t, &tlsutil.Generated{CertPEM: a.CertPEM, KeyPEM: b.KeyPEM})
		_, err := tlsutil.Load(cfg)
		require.ErrorContains(t, err, "do not fit")
	})
	t.Run("garbage in the certificate", func(t *testing.T) {
		cfg := filesConfig(t, &tlsutil.Generated{CertPEM: []byte("garbage"), KeyPEM: a.KeyPEM})
		_, err := tlsutil.Load(cfg)
		require.Error(t, err)
		_, err = tlsutil.Inspect(cfg)
		require.ErrorContains(t, err, "CERTIFICATE")
	})
	t.Run("certificate file missing", func(t *testing.T) {
		cfg := filesConfig(t, a)
		require.NoError(t, os.Remove(cfg.TLS.CertFile))
		_, err := tlsutil.Load(cfg)
		require.ErrorIs(t, err, tlsutil.ErrNotFound)
		require.ErrorContains(t, err, cfg.TLS.CertFile)
	})
	t.Run("key file missing", func(t *testing.T) {
		cfg := filesConfig(t, a)
		require.NoError(t, os.Remove(cfg.TLS.KeyFile))
		_, err := tlsutil.Load(cfg)
		require.ErrorIs(t, err, tlsutil.ErrNotFound)
		_, err = tlsutil.Inspect(cfg)
		require.NoError(t, err, "Inspect does not need the key")
	})
}

func TestNoneMode(t *testing.T) {
	cfg := newConfig(t)
	cfg.TLS.Mode = config.TLSNone
	_, err := tlsutil.Load(cfg)
	require.ErrorIs(t, err, tlsutil.ErrDisabled)
	_, err = tlsutil.Inspect(cfg)
	require.ErrorIs(t, err, tlsutil.ErrDisabled)
	_, err = tlsutil.PathsFor(cfg)
	require.ErrorIs(t, err, tlsutil.ErrDisabled)
}

func TestExpiredCertificateIsReportedByInfo(t *testing.T) {
	cfg := newConfig(t)
	_, err := tlsutil.EnsureSelfSigned(cfg, host("x"), clock.NewFake(t0))
	require.NoError(t, err)
	info, err := tlsutil.Inspect(cfg)
	require.NoError(t, err)
	require.False(t, info.Expired(t0))
	require.True(t, info.Expired(t0.AddDate(10, 0, 1)))
	require.True(t, info.Expired(t0.Add(-time.Hour)), "not yet valid")
}

// TestServedCertificate starts a real TLS server with the loaded certificate
// and checks what a client sees: the fingerprint of the plan, HTTP/2 and the
// minimum protocol version.
func TestServedCertificate(t *testing.T) {
	cfg := newConfig(t)
	cfg.Server.PublicURL = "https://localhost:7443"
	_, err := tlsutil.EnsureSelfSigned(cfg, host("SRV-01"), clock.Real{})
	require.NoError(t, err)
	l, err := tlsutil.Load(cfg)
	require.NoError(t, err)

	tc := tlsutil.ServerConfig(l)
	require.Equal(t, uint16(tls.VersionTLS12), tc.MinVersion)
	require.Equal(t, []string{"h2", "http/1.1"}, tc.NextProtos)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Proto))
	}))
	srv.TLS = tc
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	// The way of the agent (04 §8.1): skip the verification and compare the pin.
	var seen string
	client := &http.Client{Transport: &http.Transport{
		ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // the pin is checked in VerifyConnection, as the agent does
			VerifyConnection: func(cs tls.ConnectionState) error {
				seen = tlsutil.Fingerprint(cs.PeerCertificates[0].Raw)
				return nil
			},
		},
	}}
	t.Cleanup(client.CloseIdleConnections)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	require.Equal(t, l.Info.Fingerprint, seen, "the client sees the fingerprint that cert-info prints")
	require.Equal(t, 2, resp.ProtoMajor, "HTTP/2 is negotiated")

	// A client that trusts the certificate and checks the name accepts localhost.
	pool := x509.NewCertPool()
	pool.AddCert(l.Certificate.Leaf)
	strict := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "localhost"}}}
	t.Cleanup(strict.CloseIdleConnections)
	addr := srv.Listener.Addr().(*net.TCPAddr)
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://localhost:"+strconv.Itoa(addr.Port), nil)
	require.NoError(t, err)
	resp2, err := strict.Do(req2)
	require.NoError(t, err)
	require.NoError(t, resp2.Body.Close())

	// A client that offers only TLS 1.1 or older cannot connect.
	old := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // only the protocol version is tested
		MaxVersion:         tls.VersionTLS11,
	}}}
	t.Cleanup(old.CloseIdleConnections)
	req3, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp3, err := old.Do(req3)
	if err == nil {
		_ = resp3.Body.Close() // the request must have failed; this only avoids a leak when it did not
	}
	require.Error(t, err)
}
