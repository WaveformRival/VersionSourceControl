package serverclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/rpcproto"
)

// Timeouts of the requests (04 §8.2).
const (
	DefaultTimeout = 60 * time.Second
	CommitTimeout  = 10 * time.Minute
	maxBody        = 64 << 20
)

// DefaultRetryPauses are the pauses before the retries of an idempotent request (04 §8.3).
var DefaultRetryPauses = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// Config is the configuration of a Client.
type Config struct {
	// URL is the normalized URL of the server.
	URL string
	// Pin is the trusted fingerprint (servers.cert_pin); empty means the system roots.
	Pin string
	// Token returns the current token, or "" when there is none.
	Token func() string
	// Limiter bounds the speed of the bodies of requests and answers (may be nil).
	Limiter *rate.Limiter
	// Version is the version of the agent for X-AVCS-Client.
	Version string
	Logger  *slog.Logger
	// OnState is called when the state of the connection changes.
	OnState func(rpcproto.Connection)
	// RetryPauses overrides DefaultRetryPauses (tests make them short).
	RetryPauses []time.Duration
	// Sleep waits for d or until ctx ends; tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Client talks to one server.
type Client struct {
	cfg  Config
	http *http.Client

	mu    sync.Mutex
	state rpcproto.Connection
}

// New returns a client in the state "offline" (nothing was tried yet).
func New(cfg Config) *Client {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Token == nil {
		cfg.Token = func() string { return "" }
	}
	if cfg.RetryPauses == nil {
		cfg.RetryPauses = DefaultRetryPauses
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleep
	}
	return &Client{
		cfg:   cfg,
		http:  &http.Client{Transport: transport(tlsConfig(cfg.Pin), true)},
		state: rpcproto.ConnOffline,
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// URL returns the URL of the server.
func (c *Client) URL() string { return c.cfg.URL }

// Close drops the idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// State returns the state of the connection.
func (c *Client) State() rpcproto.Connection {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// SetState sets the state (the manager sets auth_required before the first
// contact); a change is reported to OnState.
func (c *Client) SetState(s rpcproto.Connection) {
	c.mu.Lock()
	changed := c.state != s
	c.state = s
	c.mu.Unlock()
	if changed && c.cfg.OnState != nil {
		c.cfg.OnState(s)
	}
}

// Request is a request to the API of the server.
type Request struct {
	Method string
	// Path starts with /api/v1/ (or is /healthz).
	Path  string
	Query url.Values
	// Body is encoded as JSON when it is not nil; Raw is sent as it is when Body is nil.
	Body any
	Raw  json.RawMessage
	// Header is set on the request over the defaults (a Content-Type of a Raw body).
	Header http.Header
	// Idempotent allows retries; GET and HEAD are always idempotent (04 §8.3).
	Idempotent bool
	// NoAuth sends no token (login, server/info).
	NoAuth bool
	// Timeout overrides DefaultTimeout.
	Timeout time.Duration
}

// Response is the answer of the server to a request that reached it.
type Response struct {
	Status int
	Body   []byte
	// RetryAfter is the Retry-After header of the answer, "" if there is none.
	RetryAfter string
}

func (r Request) idempotent() bool {
	return r.Idempotent || r.Method == http.MethodGet || r.Method == http.MethodHead
}

func (r Request) payload() ([]byte, error) {
	if r.Body != nil {
		b, err := json.Marshal(r.Body)
		if err != nil {
			return nil, fmt.Errorf("encode the body of %s %s: %w", r.Method, r.Path, err)
		}
		return b, nil
	}
	return r.Raw, nil
}

// Do sends the request. A response of the server of any status is returned
// as it is (Response); an error is a failure to get one: SERVER_UNREACHABLE,
// CERT_UNTRUSTED, CERT_CHANGED or the cancellation of ctx. Idempotent
// requests are repeated after network errors and 502, 503 and 504.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	body, err := r.payload()
	if err != nil {
		return nil, err
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	retries := 0
	if r.idempotent() {
		retries = len(c.cfg.RetryPauses)
	}
	var lastErr error
	for attempt := 0; ; attempt++ {
		resp, err := c.once(ctx, r, body)
		switch {
		case err == nil && !retryableStatus(resp.Status):
			c.afterResponse(r, resp)
			return resp, nil
		case err == nil:
			lastErr = nil
		case isCanceled(ctx, err):
			return nil, fmt.Errorf("%s %s: %w", r.Method, r.Path, err)
		default:
			if ce, state, ok := classify(err); ok {
				c.SetState(state)
				return nil, ce
			}
			lastErr = err
		}
		if attempt >= retries {
			c.SetState(rpcproto.ConnOffline)
			if resp != nil {
				return resp, nil // the gateway keeps failing: the last answer is the result
			}
			c.cfg.Logger.Warn("server unreachable", "server", c.cfg.URL, "path", r.Path, "error", lastErr)
			return nil, rpcproto.NewError(rpcproto.CodeServerUnreachable, "Сервер недоступен: "+c.cfg.URL)
		}
		if err := c.cfg.Sleep(ctx, c.cfg.RetryPauses[attempt]); err != nil {
			return nil, fmt.Errorf("%s %s: %w", r.Method, r.Path, err)
		}
	}
}

func retryableStatus(s int) bool {
	return s == http.StatusBadGateway || s == http.StatusServiceUnavailable || s == http.StatusGatewayTimeout
}

// afterResponse updates the state of the connection from an answer.
func (c *Client) afterResponse(r Request, resp *Response) {
	if resp.Status == http.StatusUnauthorized && !r.NoAuth && c.cfg.Token() != "" {
		c.SetState(rpcproto.ConnAuthRequired)
		return
	}
	if resp.Status != http.StatusUnauthorized || r.NoAuth {
		c.SetState(rpcproto.ConnOnline)
	}
}

func (c *Client) once(ctx context.Context, r Request, body []byte) (*Response, error) {
	resp, err := c.send(ctx, r, body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }() // everything is read below; a close error changes nothing
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err //nolint:wrapcheck // a broken body is a network error for the caller
	}
	return &Response{Status: resp.StatusCode, Body: data, RetryAfter: resp.Header.Get("Retry-After")}, nil
}

// send performs the HTTP exchange; the caller closes the body.
func (c *Client) send(ctx context.Context, r Request, body []byte) (*http.Response, error) {
	u := c.cfg.URL + r.Path
	if len(r.Query) > 0 {
		u += "?" + r.Query.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, u, rd)
	if err != nil {
		return nil, fmt.Errorf("build the request %s %s: %w", r.Method, r.Path, err)
	}
	req.Header.Set(api.HeaderClient, "avcs-agent/"+c.cfg.Version+" windows")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := c.cfg.Token(); tok != "" && !r.NoAuth {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range r.Header {
		req.Header[http.CanonicalHeaderKey(k)] = v
	}
	if l := c.cfg.Limiter; l != nil {
		if body != nil { // NewRequest has set ContentLength; only the reading is slowed
			get := req.GetBody
			req.GetBody = func() (io.ReadCloser, error) {
				b, err := get()
				if err != nil {
					return nil, err
				}
				return limitBody(ctx, b, l), nil
			}
			req.Body = limitBody(ctx, req.Body, l)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err //nolint:wrapcheck // classified by the caller
	}
	if c.cfg.Limiter != nil {
		resp.Body = limitBody(ctx, resp.Body, c.cfg.Limiter)
	}
	return resp, nil
}

// Bytes sends the request and returns the body of a successful answer; an
// error answer of the server becomes an *rpcproto.Error, as in JSON.
func (c *Client) Bytes(ctx context.Context, r Request) ([]byte, error) {
	resp, err := c.Do(ctx, r)
	if err != nil {
		return nil, err
	}
	if resp.Status >= 200 && resp.Status < 300 {
		return resp.Body, nil
	}
	return nil, c.apiError(r, resp)
}

// Stream sends an idempotent request and gives the body of a successful answer
// to read as it arrives. After a network error it starts over, so read must not
// keep what an earlier call collected.
func (c *Client) Stream(ctx context.Context, r Request, read func(io.Reader) error) error {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = CommitTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for attempt := 0; ; attempt++ {
		err := c.stream(ctx, r, read)
		var answer *rpcproto.Error
		switch {
		case err == nil:
			c.SetState(rpcproto.ConnOnline)
			return nil
		case errors.As(err, &answer):
			return err
		case isCanceled(ctx, err):
			return fmt.Errorf("%s %s: %w", r.Method, r.Path, err)
		}
		if ce, state, ok := classify(err); ok {
			c.SetState(state)
			return ce
		}
		if attempt >= len(c.cfg.RetryPauses) {
			c.SetState(rpcproto.ConnOffline)
			c.cfg.Logger.Warn("server unreachable", "server", c.cfg.URL, "path", r.Path, "error", err)
			return rpcproto.NewError(rpcproto.CodeServerUnreachable, "Сервер недоступен: "+c.cfg.URL)
		}
		if err := c.cfg.Sleep(ctx, c.cfg.RetryPauses[attempt]); err != nil {
			return fmt.Errorf("%s %s: %w", r.Method, r.Path, err)
		}
	}
}

// stream is one attempt of Stream; an *rpcproto.Error is an answer of the server.
func (c *Client) stream(ctx context.Context, r Request, read func(io.Reader) error) error {
	resp, err := c.send(ctx, r, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }() // what matters is read by read
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		if err != nil {
			return err //nolint:wrapcheck // a network error
		}
		answer := &Response{Status: resp.StatusCode, Body: data, RetryAfter: resp.Header.Get("Retry-After")}
		c.afterResponse(r, answer)
		return c.apiError(r, answer)
	}
	return read(resp.Body)
}

// JSON sends the request and decodes a successful answer into out (when it
// is not nil). An error answer of the server becomes an *rpcproto.Error with
// its code; 401 of an authenticated request becomes AUTH_REQUIRED.
func (c *Client) JSON(ctx context.Context, r Request, out any) error {
	resp, err := c.Do(ctx, r)
	if err != nil {
		return err
	}
	if resp.Status >= 200 && resp.Status < 300 {
		if out == nil || len(resp.Body) == 0 {
			return nil
		}
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return fmt.Errorf("decode the answer of %s %s: %w", r.Method, r.Path, err)
		}
		return nil
	}
	return c.apiError(r, resp)
}

func (c *Client) apiError(r Request, resp *Response) error {
	var body apierr.Response
	if err := json.Unmarshal(resp.Body, &body); err != nil || body.Error == nil || body.Error.Code == "" {
		return rpcproto.NewError(rpcproto.CodeInternal, fmt.Sprintf("Сервер ответил статусом %d", resp.Status))
	}
	e := body.Error
	if resp.Status == http.StatusUnauthorized && !r.NoAuth &&
		(e.Code == apierr.Unauthenticated || e.Code == apierr.TokenExpired) {
		return rpcproto.NewError(rpcproto.CodeAuthRequired, "Требуется вход на сервер "+c.cfg.URL)
	}
	out := rpcproto.FromAPI(e)
	if sec, err := strconv.Atoi(resp.RetryAfter); err == nil && sec > 0 && e.Code == apierr.RateLimited {
		// The server says it in a header only; the desktop needs it (04 §13).
		out = out.WithDetails(map[string]any{"retry_after_sec": sec})
	}
	return out
}

// Error is the error of an answer of Do that is not a success, as JSON returns it.
func (c *Client) Error(r Request, resp *Response) error { return c.apiError(r, resp) }

// IsAuthRequired reports whether err means that the server wants a login.
func IsAuthRequired(err error) bool { return rpcproto.IsCode(err, rpcproto.CodeAuthRequired) }

// Authenticated reports whether the client has a token to send.
func (c *Client) Authenticated() bool { return c.cfg.Token() != "" }
