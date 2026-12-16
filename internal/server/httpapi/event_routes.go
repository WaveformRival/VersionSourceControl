package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"avcs/internal/server/events"
	"avcs/internal/server/workspaces"
	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

const (
	pingEvery    = 30 * time.Second
	pingTimeout  = 60 * time.Second
	writeTimeout = 10 * time.Second
)

// RegisterEventRoutes registers GET /api/v1/events (03 §14).
func (s *Server) RegisterEventRoutes(hub *events.Hub, ws *workspaces.Service) error {
	return s.Handle("GET /api/v1/events", Opts{}, func(w http.ResponseWriter, r *http.Request) error {
		p, ok := PrincipalFrom(r.Context())
		if !ok {
			return apierr.NewUnauthenticated()
		}
		var (
			since    int64
			hasSince bool
		)
		if v := r.URL.Query().Get("since"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				return apierr.NewValidationFailed("since", "since должен быть номером события")
			}
			since, hasSince = n, true
		}
		var ids []string
		for _, id := range strings.Split(r.Header.Get(api.HeaderWorkspaces), ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		if err := ws.Touch(r.Context(), p.UserID, ids); err != nil {
			return err
		}

		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return nil // Accept has answered the client already
		}
		defer func() { _ = conn.CloseNow() }() // the connection is gone anyway, there is nobody to tell
		s.serveEvents(r, conn, hub, events.Subject{UserID: p.UserID, IsAdmin: p.IsAdmin}, since, hasSince)
		return nil
	})
}

func (s *Server) serveEvents(r *http.Request, conn *websocket.Conn, hub *events.Hub, subj events.Subject, since int64, hasSince bool) {
	ctx := conn.CloseRead(r.Context()) // answers pings and notices the close of the client
	send := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		wctx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, data)
	}
	fail := func(what string, err error) {
		if ctx.Err() == nil {
			s.d.Logger.Warn("events connection ended", "request_id", RequestID(r.Context()), "step", what, "error", err)
		}
		_ = conn.Close(websocket.StatusInternalError, "internal error") // best effort: the peer may be gone
	}

	sub := hub.Subscribe(subj)
	defer hub.Unsubscribe(sub)
	last, err := hub.LastID(ctx)
	if err != nil {
		fail("last id", err)
		return
	}
	if err := send(api.NewHello(last)); err != nil {
		fail("hello", err)
		return
	}
	if hasSince {
		resync, err := hub.Resync(ctx, since, last)
		if err != nil {
			fail("resync", err)
			return
		}
		if resync {
			if err := send(api.NewResyncRequired()); err != nil {
				fail("resync_required", err)
				return
			}
		} else if err := hub.Backlog(ctx, subj, since, last, func(e api.Event) error { return send(e) }); err != nil {
			fail("backlog", err)
			return
		}
	}

	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			if sub.Overflowed() {
				_ = conn.Close(websocket.StatusTryAgainLater, "too slow") // best effort
			}
			return
		case e := <-sub.C():
			if e.ID <= last {
				continue // sent with the backlog or older than the connection
			}
			if err := send(e); err != nil {
				fail("event", err)
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				fail("ping", err)
				return
			}
		}
	}
}
