// Package serverclient is the HTTP and WebSocket client of one AVCS server:
// TLS with a pinned certificate, retries of idempotent requests, the state of
// the connection and the event stream (docs/plan/04-agent.md §8, §9.1).
package serverclient

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// DefaultPort is the port of a server whose URL does not name one.
const DefaultPort = "7443"

// NormalizeURL brings the URL of a server to the form that identifies it:
// scheme https, lower case host, the port (7443 by default), no trailing
// slash (04 §8.1). A URL without a scheme is taken as https.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("адрес сервера не задан")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("адрес сервера %q: %w", raw, err)
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("адрес сервера %q: допустима только схема https", raw)
	}
	if u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("адрес сервера %q: нужен вид https://хост[:порт]", raw)
	}
	port := u.Port()
	if port == "" {
		port = DefaultPort
	}
	return "https://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port), nil
}

// Pin returns the SHA-256 of a DER certificate as lower case hex: the form
// that is stored in servers.cert_pin (04 §8.1).
func Pin(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// DisplayFingerprint returns the fingerprint in the form that people compare
// with what the administrator knows (upper case pairs with colons, 07 §2).
func DisplayFingerprint(der []byte) string { return displayPin(Pin(der)) }

// displayPin turns a stored pin into the form that people compare.
func displayPin(pin string) string {
	h := strings.ToUpper(pin)
	pairs := make([]string, 0, len(h)/2)
	for i := 0; i+2 <= len(h); i += 2 {
		pairs = append(pairs, h[i:i+2])
	}
	return strings.Join(pairs, ":")
}

// NormalizeFingerprint turns a fingerprint written by a person (with or
// without colons, spaces, any case) into the form of servers.cert_pin.
func NormalizeFingerprint(s string) string {
	s = strings.NewReplacer(":", "", " ", "", "-", "").Replace(s)
	return strings.ToLower(s)
}

// samePin compares two pins in constant time.
func samePin(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
