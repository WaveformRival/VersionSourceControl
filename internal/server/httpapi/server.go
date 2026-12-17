// Package httpapi is the HTTP layer of the server (docs/plan/03-server-api.md
// §1–§2): the router, the middleware chain, the error writer and the start and
// the graceful stop of the HTTP server.
//
// The chain of a request is: recover → request id → logging → draining
// (global), then per route: client version → authentication → body limit.
package httpapi

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"avcs/internal/clock"
	"avcs/internal/server/config"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/brand"
)

const (
	// readHeaderTimeout and idleTimeout are the timeouts of 03 §1. There is no
	// general write timeout: long streams set deadlines through http.ResponseController.
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	// DefaultShutdownTimeout is how long the server waits for the running requests (T1.4).
	DefaultShutdownTimeout = 30 * time.Second

	infoPath   = "/api/v1/server/info"
	healthPath = "/healthz"
)

// Handler is a request handler that reports a failure by returning an error.
// An *apierr.Error is written as it is; any other error is a 500 INTERNAL
// whose details are only in the log.
type Handler func(w http.ResponseWriter, r *http.Request) error

// Opts are the settings of a route.
type Opts struct {
	// Public routes need no token.
	Public bool
	// SkipVersionCheck exempts the route from the check of X-AVCS-Client, so
	// that an old client can still learn the minimum version.
	SkipVersionCheck bool
	// BodyLimit is the largest request body in bytes. Zero means
	// limits.max_json_body_mb, a negative value means no limit (streams and chunks).
	BodyLimit int64
	// AllowPasswordChange lets a user whose password is temporary
	// (must_change_password) call the route. Every other route answers
	// PASSWORD_CHANGE_REQUIRED to them (03 §4).
	AllowPasswordChange bool
}

// Deps are the dependencies of the server.
type Deps struct {
	Logger *slog.Logger
	Clock  clock.Clock
	Config *config.Config
	// ServerID is the id from server_meta, shown by GET /server/info.
	ServerID string
	// Version is the version of the server binary (brand.Version in production).
	Version string
	// Auth checks the tokens; nil rejects every token.
	Auth Authenticator
	// ShutdownTimeout is how long Serve waits for running requests after its
	// context ends; zero means DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
}

// Server is the HTTP API of the server. It is an http.Handler.
type Server struct {
	d        Deps
	mux      *http.ServeMux
	handler  http.Handler
	draining atomic.Bool
	// pingEvery is how often an events connection is pinged and its token
	// checked again (03 §14), in nanoseconds; tests shorten it.
	pingEvery atomic.Int64
}

// New creates the server with the built-in routes /healthz and /api/v1/server/info.
func New(d Deps) (*Server, error) {
	switch {
	case d.Logger == nil:
		return nil, errors.New("httpapi: Deps.Logger is required")
	case d.Clock == nil:
		return nil, errors.New("httpapi: Deps.Clock is required")
	case d.Config == nil:
		return nil, errors.New("httpapi: Deps.Config is required")
	}
	if d.ShutdownTimeout <= 0 {
		d.ShutdownTimeout = DefaultShutdownTimeout
	}
	if d.Auth == nil {
		d.Auth = denyAll{}
	}
	s := &Server{d: d, mux: http.NewServeMux()}
	s.pingEvery.Store(int64(pingEvery))
	s.handler = s.recoverMiddleware(s.requestIDMiddleware(s.loggingMiddleware(s.drainingMiddleware(s.mux))))

	if err := s.Handle("GET "+healthPath, Opts{Public: true, SkipVersionCheck: true}, s.health); err != nil {
		return nil, err
	}
	if err := s.Handle("GET "+infoPath, Opts{Public: true, SkipVersionCheck: true}, s.info); err != nil {
		return nil, err
	}
	// Everything else that no route matches is a JSON 404, not the plain text of ServeMux.
	if err := s.Handle("/", Opts{Public: true, SkipVersionCheck: true}, func(http.ResponseWriter, *http.Request) error {
		return apierr.NewNotFound("route")
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Handle registers a route. The pattern is a ServeMux pattern such as
// "POST /api/v1/repos/{repo}/commits". It must be called before the server
// starts serving.
func (s *Server) Handle(pattern string, opts Opts, h Handler) (err error) {
	defer func() {
		// ServeMux panics on a bad or a conflicting pattern; a library reports it as an error.
		if v := recover(); v != nil {
			err = fmt.Errorf("httpapi: register %q: %v", pattern, v)
		}
	}()
	s.mux.Handle(pattern, s.route(opts, h))
	return nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// route wraps a handler with the per-route steps: client version,
// authentication, body limit, and the writing of the returned error.
func (s *Server) route(opts Opts, h Handler) http.Handler {
	limit := opts.BodyLimit
	if limit == 0 {
		limit = s.d.Config.MaxJSONBodyBytes()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := func() error {
			if !opts.SkipVersionCheck {
				if err := s.checkClientVersion(r); err != nil {
					return err
				}
			}
			if !opts.Public {
				r2, err := s.authenticate(r)
				if err != nil {
					return err
				}
				r = r2
				// A temporary password opens only the routes that let the user change it.
				if p, _ := PrincipalFrom(r.Context()); p != nil && p.MustChangePassword && !opts.AllowPasswordChange {
					return apierr.NewPasswordChangeRequired()
				}
			}
			if limit > 0 {
				if r.ContentLength > limit {
					return apierr.NewPayloadTooLarge(limit)
				}
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			return h(w, r)
		}()
		if err != nil {
			s.writeError(w, r, err)
		}
	})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, err := w.Write([]byte("ok"))
	return err
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) error {
	return WriteJSON(w, http.StatusOK, api.ServerInfo{
		Product:          brand.ProductName,
		Version:          s.d.Version,
		APIVersion:       api.APIVersion,
		MinClientVersion: s.d.Config.Server.MinClientVersion,
		ServerID:         s.d.ServerID,
		ServerName:       s.d.Config.Server.Name,
		Time:             s.d.Clock.Now().UTC(),
	})
}

// Serve serves ln until ctx ends, then stops gracefully: the listener closes,
// running requests get ShutdownTimeout to finish, then the connections are
// closed by force. With a non-nil tlsCfg it serves HTTPS (HTTP/2 when the
// config offers it), otherwise plain HTTP. It returns nil after a clean stop.
func (s *Server) Serve(ctx context.Context, ln net.Listener, tlsCfg *tls.Config) error {
	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		TLSConfig:         tlsCfg,
		ErrorLog:          slog.NewLogLogger(s.d.Logger.Handler(), slog.LevelWarn),
		// The requests that run when the stop begins must not be canceled by it.
		BaseContext: func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}
	served := make(chan error, 1)
	go func() {
		if tlsCfg != nil {
			served <- srv.ServeTLS(ln, "", "")
			return
		}
		served <- srv.Serve(ln)
	}()

	select {
	case err := <-served:
		return fmt.Errorf("http server stopped: %w", err)
	case <-ctx.Done():
	}

	s.draining.Store(true)
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.d.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		closeErr := srv.Close() // the running requests did not finish in time: cut them
		if serveErr := <-served; serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			closeErr = errors.Join(closeErr, serveErr)
		}
		return errors.Join(fmt.Errorf("graceful shutdown did not finish in %s: %w", s.d.ShutdownTimeout, err), closeErr)
	}
	if err := <-served; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server stopped: %w", err)
	}
	return nil
}
