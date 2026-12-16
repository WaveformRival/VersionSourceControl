package testutil

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
)

// CountingProxy is an HTTPS reverse proxy before the server that counts the
// requests. FlakyProxy forwards TCP and cannot see them.
type CountingProxy struct {
	// URL is https://127.0.0.1:<port>.
	URL string
	// Pin is the lower case hex SHA-256 of its certificate.
	Pin string

	mu    sync.Mutex
	count map[string]int // by "METHOD path"
}

// NewCountingProxy starts a proxy to the server; it stops with the test.
func NewCountingProxy(t *testing.T, s *TestServer) *CountingProxy {
	t.Helper()
	p := &CountingProxy{count: map[string]int{}}
	forward := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(&url.URL{Scheme: "https", Host: s.Addr}) },
		// The certificate is the one the test has just generated, as in TestServer.
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // G402: test helper for the local server
	}
	forward.ErrorLog = log.New(io.Discard, "", 0) // the streams cut at the end of a test
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.count[r.Method+" "+r.URL.Path]++
		p.mu.Unlock()
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections() // the event stream would keep Close waiting
		srv.Close()
	})
	sum := sha256.Sum256(srv.Certificate().Raw)
	p.URL, p.Pin = srv.URL, hex.EncodeToString(sum[:])
	return p
}

// Requests is the number of requests with the method and the path so far.
func (p *CountingProxy) Requests(method, path string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count[method+" "+path]
}
