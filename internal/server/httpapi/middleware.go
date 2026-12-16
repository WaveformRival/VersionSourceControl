package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"

	"github.com/google/uuid"

	"avcs/internal/server/audit"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/brand"
)

// recorder remembers the status and the size of a response and whether the
// response has started. It passes everything else (Flush, Hijack, deadlines)
// through http.ResponseController.
type recorder struct {
	http.ResponseWriter
	status  int
	bytes   int64
	started bool
}

func (r *recorder) WriteHeader(code int) {
	if !r.started {
		r.started = true
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if !r.started {
		r.started = true
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the real writer.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush and Hijack are also reachable through Unwrap; they are here for code
// that asserts the interfaces directly.
func (r *recorder) Flush() {
	if err := http.NewResponseController(r.ResponseWriter).Flush(); err != nil {
		return // not every writer can flush; there is nothing to do
	}
}

func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(r.ResponseWriter).Hijack()
}

// reqState is the data of one request that the middleware share.
type reqState struct {
	id     string
	userID int64 // set by the authentication, for the log
}

type ctxKey int

const (
	stateKey ctxKey = iota
	principalKey
)

func stateFrom(ctx context.Context) *reqState {
	st, _ := ctx.Value(stateKey).(*reqState)
	return st
}

// RequestID returns the id of the request of ctx, or "" outside a request.
func RequestID(ctx context.Context) string {
	if st := stateFrom(ctx); st != nil {
		return st.id
	}
	return ""
}

// recoverMiddleware turns a panic of a handler into 500 INTERNAL with the
// request id; the details and the stack go only to the log.
func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &recorder{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler { //nolint:errorlint // a sentinel panic value, not an error chain
				panic(v) // the handler asked for it: the standard library closes the connection quietly
			}
			id := rec.Header().Get(api.HeaderRequestID)
			s.d.Logger.Error("panic in a handler", "request_id", id, "method", r.Method, "path", r.URL.Path,
				"panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			if rec.started {
				// The response is half written: the only honest answer is a broken connection.
				panic(http.ErrAbortHandler)
			}
			writeErrorBody(rec, apierr.NewInternal(id))
		}()
		next.ServeHTTP(rec, r)
	})
}

// requestIDPattern limits the ids that a client may supply: they go into logs.
var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// requestIDMiddleware takes X-Request-ID of the request or makes a UUID, and
// puts it into the response and into the context.
func (s *Server) requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(api.HeaderRequestID)
		if !requestIDPattern.MatchString(id) {
			id = uuid.NewString()
		}
		w.Header().Set(api.HeaderRequestID, id)
		ctx := context.WithValue(r.Context(), stateKey, &reqState{id: id})
		ctx = audit.WithIP(ctx, remoteHost(r.RemoteAddr)) // the audit records of this request carry it
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// loggingMiddleware writes one line per request. It never logs headers or the
// query: tokens are in the headers.
func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.d.Clock.Now()
		rec, ok := w.(*recorder)
		if !ok {
			rec = &recorder{ResponseWriter: w}
			w = rec
		}
		completed := false
		defer func() {
			status := rec.status
			if !completed {
				status = http.StatusInternalServerError // a panic is on its way to the recover middleware
			}
			st := stateFrom(r.Context())
			attrs := []any{
				"request_id", st.id, "method", r.Method, "path", r.URL.Path, "status", status,
				"bytes", rec.bytes, "duration_ms", s.d.Clock.Now().Sub(start).Milliseconds(), "remote", remoteHost(r.RemoteAddr),
			}
			if st.userID != 0 {
				attrs = append(attrs, "user_id", st.userID)
			}
			level := slog.LevelInfo
			switch {
			case status >= 500:
				level = slog.LevelError
			case r.URL.Path == healthPath:
				level = slog.LevelDebug // a monitor asks every few seconds
			}
			s.d.Logger.Log(r.Context(), level, "request", attrs...)
		}()
		next.ServeHTTP(w, r)
		completed = true
	})
}

func remoteHost(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

// drainingMiddleware answers 503 UNAVAILABLE once the stop has begun, for the
// requests that still arrive on connections that are open.
func (s *Server) drainingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.draining.Load() {
			w.Header().Set("Connection", "close")
			writeErrorBody(w, apierr.NewUnavailable())
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Principal is the user that a token belongs to.
type Principal struct {
	UserID int64
	// TokenID is the id of the token of the request (logout and the change of
	// the password need it).
	TokenID            int64
	IsAdmin            bool
	MustChangePassword bool
}

// PrincipalFrom returns the authenticated user of the request, if any.
func PrincipalFrom(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey).(*Principal)
	return p, ok
}

// Authenticator checks a token. It returns an *apierr.Error (UNAUTHENTICATED,
// TOKEN_EXPIRED, ACCOUNT_DISABLED, …) when the token is not good.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (*Principal, error)
}

// denyAll is the authenticator of a server that has none yet.
type denyAll struct{}

func (denyAll) Authenticate(context.Context, string) (*Principal, error) {
	return nil, apierr.NewUnauthenticated()
}

// maxTokenLen bounds what is passed to the authenticator.
const maxTokenLen = 256

// authenticate reads "Authorization: Bearer avcs_…" and returns the request
// with the principal in its context.
func (s *Server) authenticate(r *http.Request) (*http.Request, error) {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !found || !strings.EqualFold(scheme, "Bearer") ||
		!strings.HasPrefix(token, brand.TokenPrefix) || len(token) > maxTokenLen {
		return nil, apierr.NewUnauthenticated()
	}
	p, err := s.d.Auth.Authenticate(r.Context(), token)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("httpapi: the authenticator returned no principal and no error")
	}
	if st := stateFrom(r.Context()); st != nil {
		st.userID = p.UserID
	}
	ctx := context.WithValue(r.Context(), principalKey, p)
	return r.WithContext(audit.WithActor(ctx, p.UserID)), nil
}
