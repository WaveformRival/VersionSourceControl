package serverclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

// Probe asks GET /server/info over one connection and describes the
// certificate that this very connection presented. The certificate is
// trusted when the system roots accept it for the host, or when it is the
// pinned one (pin may be empty). It never fails because of the certificate:
// the person decides about it (04 §8.1).
func Probe(ctx context.Context, serverURL, pin, version string) (api.ServerInfo, rpcproto.CertInfo, error) {
	var leaf *x509.Certificate
	var inter *x509.CertPool
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // G402: only to read the certificate; it is verified below and shown to the person
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) > 0 {
				leaf = cs.PeerCertificates[0]
				inter = x509.NewCertPool()
				for _, c := range cs.PeerCertificates[1:] {
					inter.AddCert(c)
				}
			}
			return nil
		},
	}
	d := &net.Dialer{Timeout: dialTimeout}
	tr := &http.Transport{DialContext: d.DialContext, TLSClientConfig: cfg, TLSHandshakeTimeout: handshakeTimeout, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	hc := &http.Client{Transport: tr}

	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/api/v1/server/info", nil)
	if err != nil {
		return api.ServerInfo{}, rpcproto.CertInfo{}, fmt.Errorf("build the request: %w", err)
	}
	req.Header.Set(api.HeaderClient, "avcs-agent/"+version+" windows")
	resp, err := hc.Do(req)
	if err != nil {
		if isCanceled(ctx, err) {
			return api.ServerInfo{}, rpcproto.CertInfo{}, fmt.Errorf("probe %s: %w", serverURL, err)
		}
		return api.ServerInfo{}, rpcproto.CertInfo{}, rpcproto.NewError(rpcproto.CodeServerUnreachable, "Сервер недоступен: "+serverURL)
	}
	defer func() { _ = resp.Body.Close() }() // everything is read below
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return api.ServerInfo{}, rpcproto.CertInfo{}, rpcproto.NewError(rpcproto.CodeServerUnreachable, "Сервер недоступен: "+serverURL)
	}
	if leaf == nil {
		return api.ServerInfo{}, rpcproto.CertInfo{}, rpcproto.NewError(rpcproto.CodeCertUntrusted, "Сервер не предъявил сертификат")
	}
	var info api.ServerInfo
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &info) != nil || info.Product == "" {
		return api.ServerInfo{}, rpcproto.CertInfo{}, rpcproto.NewError(rpcproto.CodeServerUnreachable, "Это не сервер AVCS: "+serverURL)
	}

	cert := rpcproto.CertInfo{
		Fingerprint: DisplayFingerprint(leaf.Raw),
		Subject:     leaf.Subject.String(),
		NotAfter:    leaf.NotAfter.UTC(),
	}
	if pin != "" {
		cert.Trusted = samePin(Pin(leaf.Raw), pin)
		if !cert.Trusted {
			cert.PinnedFingerprint = displayPin(pin)
		}
	} else {
		cert.Trusted = verifyWithSystemRoots(leaf, inter, serverURL, time.Now())
	}
	return info, cert, nil
}

// verifyWithSystemRoots reports whether the system roots accept the certificate for the host of the URL.
func verifyWithSystemRoots(leaf *x509.Certificate, inter *x509.CertPool, serverURL string, now time.Time) bool {
	u, err := url.Parse(serverURL)
	if err != nil {
		return false
	}
	_, err = leaf.Verify(x509.VerifyOptions{DNSName: u.Hostname(), Intermediates: inter, CurrentTime: now})
	return err == nil
}
