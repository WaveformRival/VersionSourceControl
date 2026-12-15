package httpapi_test

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/clock"
	"avcs/internal/server/httpapi"
	"avcs/internal/server/tlsutil"
)

// running is a server started with Serve on a free port.
type running struct {
	srv     *httpapi.Server
	addr    string
	cancel  context.CancelFunc
	stopped chan struct{}
	err     error // the result of Serve, valid after stopped is closed
	client  *http.Client
	scheme  string
}

// start serves a server with the routes of a test. With useTLS the server
// speaks HTTPS with a self-signed certificate.
func start(t *testing.T, useTLS bool, shutdownTimeout time.Duration, routes func(*httpapi.Server)) *running {
	t.Helper()
	cfg := testConfig()
	deps := newDeps(cfg, &syncBuffer{}, clock.NewFake(t0), nil)
	deps.ShutdownTimeout = shutdownTimeout
	srv, err := httpapi.New(deps)
	require.NoError(t, err)
	routes(srv)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var tlsCfg *tls.Config
	r := &running{srv: srv, addr: ln.Addr().String(), stopped: make(chan struct{}), scheme: "http"}
	transport := &http.Transport{DisableKeepAlives: true}
	if useTLS {
		g, err := tlsutil.GenerateSelfSigned(tlsutil.Options{
			PublicURL: "https://localhost:7443", Hostname: host("srv"), Clock: clock.Real{},
		})
		require.NoError(t, err)
		cert, err := tls.X509KeyPair(g.CertPEM, g.KeyPEM)
		require.NoError(t, err)
		tlsCfg = tlsutil.ServerConfig(&tlsutil.Loaded{Certificate: cert})
		transport = &http.Transport{
			DisableKeepAlives: true,
			ForceAttemptHTTP2: true,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // a test with a self-signed certificate
		}
		r.scheme = "https"
	}
	r.client = &http.Client{Transport: transport}

	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() {
		r.err = srv.Serve(ctx, ln, tlsCfg)
		close(r.stopped)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.stopped:
		case <-time.After(10 * time.Second):
			t.Error("Serve did not return after the cleanup")
		}
	})
	return r
}

func host(name string) func() (string, error) {
	return func() (string, error) { return name, nil }
}

// wait blocks until Serve has returned and gives its result; it can be called again.
func (r *running) wait() error {
	<-r.stopped
	return r.err
}

func (r *running) url(path string) string { return r.scheme + "://" + r.addr + path }

func (r *running) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url(path), nil)
	if err != nil {
		return nil, err
	}
	return r.client.Do(req)
}

// refuses reports whether a new connection to the server fails.
func (r *running) refuses() bool {
	c, err := net.DialTimeout("tcp", r.addr, time.Second)
	if err != nil {
		return true
	}
	_ = c.Close() // only a probe
	return false
}

func TestServeOverTLSWithHTTP2(t *testing.T) {
	r := start(t, true, 0, func(*httpapi.Server) {})
	resp, err := r.get(context.Background(), "/healthz")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "ok", string(body))
	require.Equal(t, 2, resp.ProtoMajor, "HTTP/2 is on without any setting (03 §1)")
	require.NotNil(t, resp.TLS)
	require.GreaterOrEqual(t, resp.TLS.Version, uint16(tls.VersionTLS12))
}

func TestServePlainHTTPWhenTLSIsOff(t *testing.T) {
	r := start(t, false, 0, func(*httpapi.Server) {})
	resp, err := r.get(context.Background(), "/healthz")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, 200, resp.StatusCode)
	require.Nil(t, resp.TLS)
}

func TestShutdownWaitsForRunningRequests(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	r := start(t, true, 30*time.Second, func(s *httpapi.Server) {
		require.NoError(t, s.Handle("GET /t/slow", httpapi.Opts{Public: true}, func(w http.ResponseWriter, _ *http.Request) error {
			close(entered)
			<-release
			_, err := w.Write([]byte("finished"))
			return err
		}))
	})

	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := r.get(context.Background(), "/t/slow")
		if err != nil {
			got <- result{err: err}
			return
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close() // the body is read; the close error is of no use
		got <- result{body: string(b), err: err}
	}()

	<-entered
	r.cancel() // the stop begins while the request runs
	require.Eventually(t, r.refuses, 10*time.Second, 5*time.Millisecond, "the listener closes at once")
	select {
	case <-r.stopped:
		t.Fatalf("Serve returned (%v) while a request was running", r.err)
	default:
	}

	close(release)
	res := <-got
	require.NoError(t, res.err)
	require.Equal(t, "finished", res.body, "the running request gets its answer")
	require.NoError(t, r.wait(), "a clean stop is not an error")
}

func TestShutdownCutsRequestsAfterTheTimeout(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) }) // lets the stuck handler end after the test
	r := start(t, false, 100*time.Millisecond, func(s *httpapi.Server) {
		require.NoError(t, s.Handle("GET /t/stuck", httpapi.Opts{Public: true}, func(http.ResponseWriter, *http.Request) error {
			close(entered)
			<-release
			return nil
		}))
	})

	failed := make(chan error, 1)
	go func() {
		resp, err := r.get(context.Background(), "/t/stuck")
		if err == nil {
			_ = resp.Body.Close() // the request must fail; this only avoids a leak if it did not
		}
		failed <- err
	}()
	<-entered
	r.cancel()

	err := r.wait()
	require.Error(t, err)
	require.ErrorContains(t, err, "graceful shutdown did not finish")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Error(t, <-failed, "the stuck request is cut")
}

func TestShutdownTimeoutDefaultsToThirtySeconds(t *testing.T) {
	require.Equal(t, 30*time.Second, httpapi.DefaultShutdownTimeout)
}

func TestStopWithNoRequestsIsImmediate(t *testing.T) {
	r := start(t, true, 30*time.Second, func(*httpapi.Server) {})
	started := time.Now()
	r.cancel()
	require.NoError(t, r.wait())
	require.Less(t, time.Since(started), 10*time.Second, "an idle server does not wait for the timeout")
	require.True(t, r.refuses())
}

func TestServeReportsAListenerThatFails(t *testing.T) {
	cfg := testConfig()
	srv, err := httpapi.New(newDeps(cfg, &syncBuffer{}, clock.NewFake(t0), nil))
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, ln.Close())

	err = srv.Serve(context.Background(), ln, nil)
	require.Error(t, err)
	require.ErrorContains(t, err, "http server stopped")
}

func TestRequestContextSurvivesTheStartOfTheStop(t *testing.T) {
	// BaseContext is not canceled by the stop: a running request must not see its context end.
	entered := make(chan struct{})
	release := make(chan struct{})
	ctxErr := make(chan error, 1)
	r := start(t, false, 30*time.Second, func(s *httpapi.Server) {
		require.NoError(t, s.Handle("GET /t/ctx", httpapi.Opts{Public: true}, func(w http.ResponseWriter, req *http.Request) error {
			close(entered)
			<-release
			ctxErr <- req.Context().Err()
			_, err := w.Write([]byte("done"))
			return err
		}))
	})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		resp, err := r.get(context.Background(), "/t/ctx")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close() // nothing to do about a close error in a test client
		}
	}()
	<-entered
	r.cancel()
	require.Eventually(t, r.refuses, 10*time.Second, 5*time.Millisecond)
	close(release)
	require.NoError(t, <-ctxErr, "the request was not canceled by the stop")
	<-finished
	require.NoError(t, r.wait())
}

func TestNewConnectionsDuringTheStopAreRefused(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	r := start(t, false, 30*time.Second, func(s *httpapi.Server) {
		require.NoError(t, s.Handle("GET /t/hold", httpapi.Opts{Public: true}, func(w http.ResponseWriter, _ *http.Request) error {
			close(entered)
			<-release
			return httpapi.WriteJSON(w, 200, map[string]bool{"ok": true})
		}))
	})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if resp, err := r.get(context.Background(), "/t/hold"); err == nil {
			_ = resp.Body.Close() // see above
		}
	}()
	<-entered
	r.cancel()
	require.Eventually(t, r.refuses, 10*time.Second, 5*time.Millisecond)
	_, err := r.get(context.Background(), "/healthz")
	require.Error(t, err)
	close(release)
	<-finished
	require.NoError(t, r.wait())
}
