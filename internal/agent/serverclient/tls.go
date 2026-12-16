package serverclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"time"

	"avcs/pkg/rpcproto"
)

const (
	dialTimeout      = 10 * time.Second
	handshakeTimeout = 10 * time.Second
	maxIdlePerHost   = 32
)

// PinMismatchError is the failure of the check of a pinned certificate.
type PinMismatchError struct{ Expected, Actual string }

func (e *PinMismatchError) Error() string {
	return "the certificate of the server differs from the pinned one"
}

// tlsConfig is the TLS configuration of the client. With a pin the system
// roots are not used: the leaf has to be exactly the pinned one (04 §8.1).
func tlsConfig(pin string) *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if pin == "" {
		return cfg
	}
	cfg.InsecureSkipVerify = true //nolint:gosec // G402: replaced by the pin check in VerifyConnection
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return &PinMismatchError{Expected: pin}
		}
		actual := Pin(cs.PeerCertificates[0].Raw)
		if !samePin(actual, pin) {
			return &PinMismatchError{Expected: pin, Actual: actual}
		}
		return nil
	}
	return cfg
}

// transport builds the transport of a server; http2 is off for the WebSocket.
func transport(cfg *tls.Config, http2 bool) *http.Transport {
	d := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext:         d.DialContext,
		TLSClientConfig:     cfg,
		TLSHandshakeTimeout: handshakeTimeout,
		ForceAttemptHTTP2:   http2,
		MaxIdleConnsPerHost: maxIdlePerHost,
		IdleConnTimeout:     90 * time.Second,
	}
}

// classify maps a transport error to the error of the agent, or reports
// ok = false when it is not about the certificate. The certificate of the
// failed check is described in the details of CERT_UNTRUSTED.
func classify(err error) (*rpcproto.Error, rpcproto.Connection, bool) {
	var pm *PinMismatchError
	if errors.As(err, &pm) {
		e := rpcproto.NewError(rpcproto.CodeCertChanged,
			"Сертификат сервера изменился. Свяжитесь с администратором: возможна подмена сервера.")
		return e.WithDetails(map[string]any{"expected": pm.Expected, "actual": pm.Actual}), rpcproto.ConnCertChanged, true
	}
	var cv *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var he x509.HostnameError
	var ci x509.CertificateInvalidError
	if errors.As(err, &cv) || errors.As(err, &ua) || errors.As(err, &he) || errors.As(err, &ci) {
		e := rpcproto.NewError(rpcproto.CodeCertUntrusted,
			"Сертификат сервера не является доверенным. Сверьте отпечаток с администратором.")
		var leaf *x509.Certificate
		switch {
		case cv != nil && len(cv.UnverifiedCertificates) > 0:
			leaf = cv.UnverifiedCertificates[0]
		case ua.Cert != nil:
			leaf = ua.Cert
		case he.Certificate != nil:
			leaf = he.Certificate
		case ci.Cert != nil:
			leaf = ci.Cert
		}
		if leaf != nil {
			e = e.WithDetails(map[string]any{
				"fingerprint": DisplayFingerprint(leaf.Raw),
				"subject":     leaf.Subject.String(),
				"not_after":   leaf.NotAfter.UTC().Format(time.RFC3339),
			})
		}
		return e, rpcproto.ConnCertUntrusted, true
	}
	return nil, "", false
}

// isCanceled reports whether the error comes from the context of the caller.
func isCanceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}
