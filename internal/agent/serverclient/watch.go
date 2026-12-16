package serverclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"avcs/pkg/api"
	"avcs/pkg/rpcproto"
)

// Pauses of the reconnection of the event stream (04 §8.4).
const (
	MinReconnect = time.Second
	MaxReconnect = 30 * time.Second

	pingEvery   = 30 * time.Second
	pingTimeout = 20 * time.Second
	readLimit   = 4 << 20
)

// ErrAuthRequired ends Watch: the server does not accept the token.
var ErrAuthRequired = errors.New("the server wants a login")

// WatchConfig describes the event stream of one server (04 §9.1).
type WatchConfig struct {
	// Since gives the id of the last event that was processed; it is read at every (re)connection.
	Since func() int64
	// Workspaces gives the ids for X-AVCS-Workspaces (may be nil).
	Workspaces func() []string
	// OnConnected is called when the server said hello.
	OnConnected func(lastID int64)
	// OnEvent is called for every event, in order.
	OnEvent func(api.Event)
	// OnResync is called when the server lost the events that were asked for.
	OnResync func()
	// MinBackoff and MaxBackoff override the pauses of the reconnection.
	MinBackoff, MaxBackoff time.Duration
}

// Watch keeps the event stream alive until ctx ends or the server refuses
// the token (ErrAuthRequired). After a break it reconnects with since = the
// last processed event, pausing 1 s, 2 s, ... up to 30 s; the state of the
// connection is "offline" meanwhile.
func (c *Client) Watch(ctx context.Context, w WatchConfig) error {
	minB, maxB := w.MinBackoff, w.MaxBackoff
	if minB == 0 {
		minB = MinReconnect
	}
	if maxB == 0 {
		maxB = MaxReconnect
	}
	wsHTTP := &http.Client{Transport: transport(c.http.Transport.(*http.Transport).TLSClientConfig.Clone(), false)} //nolint:forcetypeassert // New builds it
	defer wsHTTP.CloseIdleConnections()

	pause := minB
	for {
		hello, err := c.session(ctx, wsHTTP, w)
		if ctx.Err() != nil {
			return nil //nolint:nilerr // the caller asked to stop
		}
		if errors.Is(err, ErrAuthRequired) {
			c.SetState(rpcproto.ConnAuthRequired)
			return err
		}
		if ce, state, ok := classify(err); ok {
			c.SetState(state)
			c.cfg.Logger.Warn("events: certificate", "server", c.cfg.URL, "code", ce.Code)
		} else {
			c.SetState(rpcproto.ConnOffline)
			c.cfg.Logger.Info("events: disconnected", "server", c.cfg.URL, "error", err)
		}
		if hello {
			pause = minB // it worked for a while: start again with the short pause
		}
		if err := c.cfg.Sleep(ctx, pause); err != nil {
			return nil //nolint:nilerr // the caller asked to stop
		}
		pause = min(pause*2, maxB)
	}
}

// session is one connection: it tells whether the server said hello and why it ended.
func (c *Client) session(ctx context.Context, hc *http.Client, w WatchConfig) (hello bool, err error) {
	u := c.cfg.URL + "/api/v1/events?since=" + strconv.FormatInt(w.Since(), 10)
	hdr := http.Header{}
	hdr.Set(api.HeaderClient, "avcs-agent/"+c.cfg.Version+" windows")
	hdr.Set("Authorization", "Bearer "+c.cfg.Token())
	if w.Workspaces != nil {
		if ids := w.Workspaces(); len(ids) > 0 {
			hdr.Set(api.HeaderWorkspaces, strings.Join(ids, ","))
		}
	}
	dctx, cancelDial := context.WithTimeout(ctx, DefaultTimeout)
	conn, resp, err := websocket.Dial(dctx, u, &websocket.DialOptions{HTTPClient: hc, HTTPHeader: hdr})
	cancelDial()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return false, ErrAuthRequired
		}
		return false, fmt.Errorf("connect to the events of %s: %w", c.cfg.URL, err)
	}
	conn.SetReadLimit(readLimit)
	defer func() { _ = conn.CloseNow() }() // the session is over whatever the close says

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go c.keepAlive(sctx, conn)

	for {
		_, data, err := conn.Read(sctx)
		if err != nil {
			return hello, fmt.Errorf("read the events of %s: %w", c.cfg.URL, err)
		}
		var head struct {
			Type   string `json:"type"`
			LastID int64  `json:"last_id"`
		}
		if err := json.Unmarshal(data, &head); err != nil {
			return hello, fmt.Errorf("decode a message of %s: %w", c.cfg.URL, err)
		}
		switch head.Type {
		case api.MessageHello:
			hello = true
			c.SetState(rpcproto.ConnOnline)
			if w.OnConnected != nil {
				w.OnConnected(head.LastID)
			}
		case api.MessageResyncRequired:
			if w.OnResync != nil {
				w.OnResync()
			}
		default:
			var ev api.Event
			if err := json.Unmarshal(data, &ev); err != nil {
				return hello, fmt.Errorf("decode an event of %s: %w", c.cfg.URL, err)
			}
			if w.OnEvent != nil {
				w.OnEvent(ev)
			}
		}
	}
}

// keepAlive pings the server; a silent server closes the connection, which ends the read.
func (c *Client) keepAlive(ctx context.Context, conn *websocket.Conn) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := conn.Ping(pctx)
			cancel()
			if err != nil && ctx.Err() == nil {
				_ = conn.CloseNow() // no answer: end the read so that the session reconnects
				return
			}
		}
	}
}
