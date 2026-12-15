// Package tlsutil creates, loads and describes the TLS certificate of the
// server (docs/plan/07-security-deploy.md §2). The fingerprint format here is
// the one that the agent pins (docs/plan/04-agent.md §8.1).
package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"avcs/internal/clock"
	"avcs/internal/server/config"
)

const (
	// DirName is the directory of the certificate in data_dir.
	DirName = "tls"
	// CertFileName is the certificate file of the self-signed mode.
	CertFileName = "server.crt"
	// KeyFileName is the private key file of the self-signed mode.
	KeyFileName = "server.key"

	// validityYears is the lifetime of a self-signed certificate (07 §2).
	validityYears = 10
	// backdate covers a clock of a client that is a little behind.
	backdate = 5 * time.Minute
)

// ErrNotFound means that the certificate files do not exist yet.
var ErrNotFound = errors.New("tlsutil: certificate not found")

// ErrDisabled means that TLS is off (tls.mode = none).
var ErrDisabled = errors.New("tlsutil: tls is disabled")

// Fingerprint returns the SHA-256 of a DER certificate as upper case hex
// pairs separated by colons, e.g. "AB:CD:...". This is the format that is
// shown to people (07 §2).
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return FormatFingerprint(sum[:])
}

// FormatFingerprint formats a raw digest as upper case hex pairs with colons.
func FormatFingerprint(sum []byte) string {
	h := strings.ToUpper(hex.EncodeToString(sum))
	pairs := make([]string, 0, len(h)/2)
	for i := 0; i+2 <= len(h); i += 2 {
		pairs = append(pairs, h[i:i+2])
	}
	return strings.Join(pairs, ":")
}

// PinHex returns the SHA-256 of a DER certificate as lower case hex without
// separators: the form that the agent stores in servers.cert_pin (04 §8.1).
func PinHex(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// Paths are the certificate files that the configuration points at.
type Paths struct {
	Cert, Key string
}

// PathsFor returns the files of the configuration, or ErrDisabled when TLS is off.
func PathsFor(cfg *config.Config) (Paths, error) {
	switch cfg.TLS.Mode {
	case config.TLSNone:
		return Paths{}, ErrDisabled
	case config.TLSFiles:
		return Paths{Cert: cfg.TLS.CertFile, Key: cfg.TLS.KeyFile}, nil
	default:
		dir := filepath.Join(cfg.Storage.DataDir, DirName)
		return Paths{Cert: filepath.Join(dir, CertFileName), Key: filepath.Join(dir, KeyFileName)}, nil
	}
}

// Info describes a certificate.
type Info struct {
	// Fingerprint is SHA-256 of the DER leaf, upper case hex pairs with colons.
	Fingerprint string
	Subject     string
	DNSNames    []string
	IPs         []string
	NotBefore   time.Time
	NotAfter    time.Time
	// Path is the file the certificate was read from.
	Path string
}

// Expired reports whether the certificate is out of its validity at now.
func (i Info) Expired(now time.Time) bool {
	return now.After(i.NotAfter) || now.Before(i.NotBefore)
}

func describe(leaf *x509.Certificate, path string) Info {
	info := Info{
		Fingerprint: Fingerprint(leaf.Raw),
		Subject:     leaf.Subject.String(),
		DNSNames:    append([]string{}, leaf.DNSNames...),
		NotBefore:   leaf.NotBefore.UTC(),
		NotAfter:    leaf.NotAfter.UTC(),
		Path:        path,
	}
	for _, ip := range leaf.IPAddresses {
		info.IPs = append(info.IPs, ip.String())
	}
	if info.IPs == nil {
		info.IPs = []string{}
	}
	return info
}

// Loaded is a certificate ready to serve, with its description.
type Loaded struct {
	Certificate tls.Certificate
	Info        Info
}

// Load reads the certificate and the key of the configuration. The key must
// belong to the first certificate of the file, which is the leaf. It returns
// ErrDisabled for tls.mode = none and an error wrapping ErrNotFound when a
// file is missing.
func Load(cfg *config.Config) (*Loaded, error) {
	p, err := PathsFor(cfg)
	if err != nil {
		return nil, err
	}
	certPEM, err := readFile(p.Cert)
	if err != nil {
		return nil, err
	}
	keyPEM, err := readFile(p.Key)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("certificate %s and key %s do not fit: %w", p.Cert, p.Key, err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse certificate %s: %w", p.Cert, err)
	}
	cert.Leaf = leaf
	return &Loaded{Certificate: cert, Info: describe(leaf, p.Cert)}, nil
}

// Inspect reads only the certificate (not the key) of the configuration.
func Inspect(cfg *config.Config) (Info, error) {
	p, err := PathsFor(cfg)
	if err != nil {
		return Info{}, err
	}
	raw, err := readFile(p.Cert)
	if err != nil {
		return Info{}, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return Info{}, fmt.Errorf("certificate %s has no PEM block CERTIFICATE", p.Cert)
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return Info{}, fmt.Errorf("parse certificate %s: %w", p.Cert, err)
	}
	return describe(leaf, p.Cert), nil
}

func readFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the path comes from the configuration of the administrator
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return b, nil
}

// ServerConfig returns the TLS settings for the server: TLS 1.2 and newer,
// HTTP/2 with a fallback to HTTP/1.1.
func ServerConfig(l *Loaded) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{l.Certificate},
		NextProtos:   []string{"h2", "http/1.1"},
	}
}

// Options are the inputs of the generation of a self-signed certificate.
type Options struct {
	// PublicURL is server.public_url: its host goes into the SAN.
	PublicURL string
	// ExtraSANs is tls.extra_sans.
	ExtraSANs []string
	// Hostname returns the name of this computer (os.Hostname in production).
	Hostname func() (string, error)
	// Clock gives the time of the validity period.
	Clock clock.Clock
}

// Generated is a new certificate in PEM.
type Generated struct {
	CertPEM, KeyPEM []byte
}

// SANs returns the names of the certificate for the options: the host of
// public_url, the host name, localhost, 127.0.0.1 and the extras (07 §2),
// without duplicates, in a fixed order.
func SANs(o Options) (dns []string, ips []net.IP, err error) {
	var names []string
	if o.PublicURL != "" {
		u, perr := url.Parse(o.PublicURL)
		if perr != nil || u.Hostname() == "" {
			return nil, nil, fmt.Errorf("public_url %q has no host", o.PublicURL)
		}
		names = append(names, u.Hostname())
	}
	if o.Hostname != nil {
		if h, herr := o.Hostname(); herr == nil && h != "" {
			names = append(names, h)
		}
		// Without a computer name the certificate is still valid for the other names.
	}
	names = append(names, "localhost", "127.0.0.1")
	names = append(names, o.ExtraSANs...)

	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if ip := net.ParseIP(n); ip != nil {
			if key := "ip:" + ip.String(); !seen[key] {
				seen[key] = true
				ips = append(ips, ip)
			}
			continue
		}
		n = strings.ToLower(n)
		if key := "dns:" + n; !seen[key] {
			seen[key] = true
			dns = append(dns, n)
		}
	}
	sort.Strings(dns)
	sort.Slice(ips, func(i, j int) bool { return ips[i].String() < ips[j].String() })
	return dns, ips, nil
}

// GenerateSelfSigned creates an ECDSA P-256 key and a certificate that is
// valid for ten years (07 §2).
func GenerateSelfSigned(o Options) (*Generated, error) {
	if o.Clock == nil {
		return nil, errors.New("tlsutil: Options.Clock is required")
	}
	dns, ips, err := SANs(o)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate the key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, fmt.Errorf("generate the serial number: %w", err)
	}

	now := o.Clock.Now().UTC()
	// The host of public_url is the name that clients use.
	cn := "AVCS Server"
	if u, perr := url.Parse(o.PublicURL); perr == nil && u.Hostname() != "" {
		cn = u.Hostname()
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"AVCS"}},
		NotBefore:             now.Add(-backdate),
		NotAfter:              now.AddDate(validityYears, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create the certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("encode the key: %w", err)
	}
	return &Generated{
		CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	}, nil
}

// EnsureSelfSigned creates data_dir/tls/server.crt and server.key when they do
// not exist (07 §2: done by init). It never replaces a certificate that is
// there: clients have its fingerprint pinned. It reports whether it created
// the files. A key without a certificate is an unfinished earlier run and is
// replaced; a certificate without a key is an error.
func EnsureSelfSigned(cfg *config.Config, hostname func() (string, error), clk clock.Clock) (created bool, err error) {
	if cfg.TLS.Mode != config.TLSSelfSigned {
		return false, nil
	}
	p, err := PathsFor(cfg)
	if err != nil {
		return false, err
	}
	_, certErr := os.Stat(p.Cert)
	switch {
	case certErr == nil:
		if _, keyErr := os.Stat(p.Key); keyErr != nil {
			return false, fmt.Errorf("certificate %s exists but the key %s cannot be read: %w", p.Cert, p.Key, keyErr)
		}
		return false, nil
	case !errors.Is(certErr, os.ErrNotExist):
		return false, fmt.Errorf("check %s: %w", p.Cert, certErr)
	}

	g, err := GenerateSelfSigned(Options{
		PublicURL: cfg.Server.PublicURL, ExtraSANs: cfg.TLS.ExtraSANs, Hostname: hostname, Clock: clk,
	})
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(p.Cert), 0o750); err != nil {
		return false, fmt.Errorf("create the directory of the certificate: %w", err)
	}
	// The key goes first: a crash between the two renames leaves a key alone,
	// which the next run replaces, and never a certificate without its key.
	if err := writeFileAtomic(p.Key, g.KeyPEM, 0o600); err != nil {
		return false, err
	}
	if err := writeFileAtomic(p.Cert, g.CertPEM, 0o644); err != nil { //nolint:gosec // G306: a certificate is public
		return false, err
	}
	return true, nil
}

// writeFileAtomic writes through a temporary file in the same directory and a rename.
func writeFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create a temporary file for %s: %w", path, err)
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			// The write failed: do not leave the temporary file. Its removal error adds nothing.
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(perm); err != nil {
		_ = f.Close() // the first error is the one to report
		return fmt.Errorf("set the mode of %s: %w", tmp, err)
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close() // the first error is the one to report
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err = f.Sync(); err != nil {
		_ = f.Close() // the first error is the one to report
		return fmt.Errorf("sync %s: %w", tmp, err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp, err)
	}
	if err = os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmp, path, err)
	}
	return nil
}
