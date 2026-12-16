package serverclient_test

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"avcs/internal/agent/serverclient"
	"avcs/internal/testutil"
	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"vcs.studio.local":             "https://vcs.studio.local:7443",
		" HTTPS://VCS.Studio.Local/ ":  "https://vcs.studio.local:7443",
		"https://vcs.studio.local:443": "https://vcs.studio.local:443",
		"10.0.0.5:8000":                "https://10.0.0.5:8000",
		"https://[::1]":                "https://[::1]:7443",
	} {
		got, err := serverclient.NormalizeURL(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "http://a", "ftp://a", "https://user@a", "https://a/path", "https://a?x=1", "https://"} {
		_, err := serverclient.NormalizeURL(in)
		require.Error(t, err, in)
	}
}

func TestFingerprintForms(t *testing.T) {
	der := []byte("certificate")
	pin := serverclient.Pin(der)
	require.Len(t, pin, 64)
	shown := serverclient.DisplayFingerprint(der)
	require.Regexp(t, `^([0-9A-F]{2}:){31}[0-9A-F]{2}$`, shown)
	require.Equal(t, pin, serverclient.NormalizeFingerprint(shown))
	require.Equal(t, pin, serverclient.NormalizeFingerprint(strings.ReplaceAll(shown, ":", " ")))
}

func tlsServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, string) {
	t.Helper()
	ts := httptest.NewUnstartedServer(h)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0) // failed handshakes are what several tests do
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts, serverclient.Pin(ts.Certificate().Raw)
}

// noSleep records the pauses of the retries and does not wait.
type noSleep struct {
	mu     sync.Mutex
	pauses []time.Duration
}

func (n *noSleep) sleep(ctx context.Context, d time.Duration) error {
	n.mu.Lock()
	n.pauses = append(n.pauses, d)
	n.mu.Unlock()
	return ctx.Err()
}

func get(path string) serverclient.Request {
	return serverclient.Request{Method: http.MethodGet, Path: path}
}

func ok(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) } // test server

func TestPinnedCertificate(t *testing.T) {
	ts, pin := tlsServer(t, ok)

	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin})
	require.NoError(t, c.JSON(t.Context(), get("/api/v1/x"), nil))
	require.Equal(t, rpcproto.ConnOnline, c.State())

	wrong := strings.Repeat("0", 64)
	var states []rpcproto.Connection
	c = serverclient.New(serverclient.Config{URL: ts.URL, Pin: wrong, OnState: func(s rpcproto.Connection) { states = append(states, s) }})
	err := c.JSON(t.Context(), get("/api/v1/x"), nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeCertChanged), err)
	var e *rpcproto.Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, wrong, e.Details["expected"])
	require.Equal(t, pin, e.Details["actual"])
	require.Equal(t, []rpcproto.Connection{rpcproto.ConnCertChanged}, states)
}

func TestUntrustedCertificateWithoutAPin(t *testing.T) {
	ts, pin := tlsServer(t, ok)
	c := serverclient.New(serverclient.Config{URL: ts.URL})
	err := c.JSON(t.Context(), get("/api/v1/x"), nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeCertUntrusted), err)
	var e *rpcproto.Error
	require.ErrorAs(t, err, &e)
	var d rpcproto.CertUntrustedDetails
	require.NoError(t, e.DecodeDetails(&d))
	require.Equal(t, pin, serverclient.NormalizeFingerprint(d.Fingerprint))
	require.NotEmpty(t, d.Subject)
	require.False(t, d.NotAfter.IsZero())
	require.Equal(t, rpcproto.ConnCertUntrusted, c.State())
}

func TestProbeReportsTheCertificate(t *testing.T) {
	ts, pin := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ServerInfo{Product: "AVCS", ServerName: "Студия", ServerID: "id"}) // test server
	})
	info, cert, err := serverclient.Probe(t.Context(), ts.URL, "", "1.0.0")
	require.NoError(t, err)
	require.Equal(t, "Студия", info.ServerName)
	require.False(t, cert.Trusted)
	require.Equal(t, pin, serverclient.NormalizeFingerprint(cert.Fingerprint))

	_, cert, err = serverclient.Probe(t.Context(), ts.URL, pin, "1.0.0")
	require.NoError(t, err)
	require.True(t, cert.Trusted)
	require.Empty(t, cert.PinnedFingerprint)

	_, cert, err = serverclient.Probe(t.Context(), ts.URL, strings.Repeat("0", 64), "1.0.0")
	require.NoError(t, err)
	require.False(t, cert.Trusted)
	require.Equal(t, strings.Repeat("00:", 31)+"00", cert.PinnedFingerprint, "a changed certificate names the pinned one")
}

func TestProbeOfAForeignService(t *testing.T) {
	ts, _ := tlsServer(t, ok)
	_, _, err := serverclient.Probe(t.Context(), ts.URL, "", "1.0.0")
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeServerUnreachable), err)
}

// 04 §8.3: idempotent requests are repeated after 502/503/504 with the pauses of the specification.
func TestRetries(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Int32
	ts, pin := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Add(-1) >= 0 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		ok(w, r)
	})
	ns := &noSleep{}
	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin, Sleep: ns.sleep})

	fail.Store(3)
	require.NoError(t, c.JSON(t.Context(), get("/api/v1/x"), nil))
	require.EqualValues(t, 4, calls.Load())
	require.Equal(t, serverclient.DefaultRetryPauses[:3], ns.pauses)

	calls.Store(0)
	fail.Store(1)
	err := c.JSON(t.Context(), serverclient.Request{Method: http.MethodPost, Path: "/api/v1/x", Body: map[string]int{"a": 1}}, nil)
	require.Error(t, err)
	require.EqualValues(t, 1, calls.Load(), "a POST that is not marked idempotent is not repeated")

	calls.Store(0)
	fail.Store(1)
	require.NoError(t, c.JSON(t.Context(), serverclient.Request{Method: http.MethodPost, Path: "/api/v1/x", Body: 1, Idempotent: true}, nil))
	require.EqualValues(t, 2, calls.Load())

	calls.Store(0)
	fail.Store(100)
	require.Error(t, c.JSON(t.Context(), get("/api/v1/x"), nil))
	require.EqualValues(t, 6, calls.Load(), "the first attempt and five retries")
	require.Equal(t, rpcproto.ConnOffline, c.State())
}

// T3.2: with a proxy that breaks connections idempotent requests succeed after retries.
func TestRetriesThroughAFlakyProxy(t *testing.T) {
	ts, pin := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"v":"` + strings.Repeat("x", 100_000) + `"}`)) // test server
	})
	p := testutil.NewFlakyProxy(t, strings.TrimPrefix(ts.URL, "https://"))
	ns := &noSleep{}
	c := serverclient.New(serverclient.Config{URL: "https://" + p.Addr(), Pin: pin, Sleep: ns.sleep})

	p.BreakNext(3, 20_000) // the handshake passes, the body is cut
	var out struct{ V string }
	require.NoError(t, c.JSON(t.Context(), get("/api/v1/x"), &out))
	require.Len(t, out.V, 100_000)
	require.NotEmpty(t, ns.pauses)

	p.SetEnabled(false)
	err := c.JSON(t.Context(), get("/api/v1/x"), nil)
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeServerUnreachable), err)
	require.Equal(t, rpcproto.ConnOffline, c.State())

	p.SetEnabled(true)
	require.NoError(t, c.JSON(t.Context(), get("/api/v1/x"), nil))
	require.Equal(t, rpcproto.ConnOnline, c.State())
}

func TestCanceledRequest(t *testing.T) {
	ts, pin := tlsServer(t, ok)
	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, c.JSON(ctx, get("/api/v1/x"), nil), context.Canceled)
}

func TestErrorsOfTheServer(t *testing.T) {
	var auth atomic.Value
	ts, pin := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization") + "|" + r.Header.Get(api.HeaderClient))
		status, code := http.StatusUnauthorized, "TOKEN_EXPIRED"
		if r.URL.Path == "/api/v1/notfound" {
			status, code = http.StatusNotFound, "NOT_FOUND"
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":{"code":"` + code + `","message":"m","details":{}}}`)) // test server
	})
	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin, Version: "2.0.0", Token: func() string { return "avcs_t" }})

	err := c.JSON(t.Context(), get("/api/v1/notfound"), nil)
	require.True(t, rpcproto.IsCode(err, "NOT_FOUND"), err)
	require.Equal(t, "Bearer avcs_t|avcs-agent/2.0.0 windows", auth.Load())

	err = c.JSON(t.Context(), get("/api/v1/x"), nil)
	require.True(t, serverclient.IsAuthRequired(err), err)
	require.Equal(t, rpcproto.ConnAuthRequired, c.State())

	// a login that fails is not "a login is required": the code of the server passes
	err = c.JSON(t.Context(), serverclient.Request{Method: http.MethodPost, Path: "/api/v1/auth/login", NoAuth: true}, nil)
	require.True(t, rpcproto.IsCode(err, "TOKEN_EXPIRED"), err)
	require.Equal(t, "|avcs-agent/2.0.0 windows", auth.Load(), "no token without auth")
}

// T3.2 and 04 §9.1: after a break the stream reconnects with since = the last event.
func TestWatchReconnectsWithSince(t *testing.T) {
	var mu sync.Mutex
	var since []string
	ts, pin := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer avcs_t" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s := r.URL.Query().Get("since")
		mu.Lock()
		since = append(since, s)
		n := len(since)
		mu.Unlock()
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }() // test server
		last, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return
		}
		send := func(v any) {
			b, _ := json.Marshal(v) // the test data always encode
			_ = conn.Write(r.Context(), websocket.MessageText, b)
		}
		send(api.NewHello(last))
		if n == 1 {
			send(api.NewResyncRequired())
		}
		send(api.Event{ID: last + 1, Type: api.EventCommitCreated, Data: json.RawMessage(`{}`)})
		if n >= 3 {
			<-r.Context().Done()
			return
		}
		_ = conn.Close(websocket.StatusNormalClosure, "break")
	})

	var last atomic.Int64
	last.Store(10)
	var resync atomic.Int32
	events := make(chan int64, 10)
	ns := &noSleep{}
	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin, Sleep: ns.sleep, Token: func() string { return "avcs_t" }})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- c.Watch(ctx, serverclient.WatchConfig{
			Since:    last.Load,
			OnResync: func() { resync.Add(1) },
			OnEvent:  func(e api.Event) { last.Store(e.ID); events <- e.ID },
		})
	}()
	for _, want := range []int64{11, 12, 13} {
		select {
		case got := <-events:
			require.Equal(t, want, got)
		case <-time.After(10 * time.Second):
			t.Fatal("no event")
		}
	}
	require.Equal(t, rpcproto.ConnOnline, c.State())
	cancel()
	require.NoError(t, <-done)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"10", "11", "12"}, since)
	require.EqualValues(t, 1, resync.Load())
}

func TestWatchBacksOffAndStopsOnAuth(t *testing.T) {
	var refuse atomic.Bool
	ts, pin := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if refuse.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	})
	var pauses []time.Duration
	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin, Sleep: func(_ context.Context, d time.Duration) error {
		pauses = append(pauses, d)
		if len(pauses) == 7 {
			refuse.Store(true)
		}
		return nil
	}})
	err := c.Watch(t.Context(), serverclient.WatchConfig{Since: func() int64 { return 0 }})
	require.ErrorIs(t, err, serverclient.ErrAuthRequired)
	s := time.Second
	require.Equal(t, []time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, 30 * s}, pauses)
	require.Equal(t, rpcproto.ConnAuthRequired, c.State())
}

// 04 §13: the Retry-After of RATE_LIMITED reaches the client of the agent.
func TestRateLimitedCarriesRetryAfter(t *testing.T) {
	ts, pin := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "900")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"RATE_LIMITED","message":"wait","details":{}}}`)) // test server
	})
	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin})
	err := c.JSON(t.Context(), serverclient.Request{Method: http.MethodPost, Path: "/api/v1/auth/login", NoAuth: true}, nil)
	var e *rpcproto.Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, "RATE_LIMITED", e.Code)
	require.EqualValues(t, 900, e.Details["retry_after_sec"])
}
