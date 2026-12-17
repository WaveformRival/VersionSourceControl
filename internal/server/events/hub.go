package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"avcs/internal/clock"
	"avcs/internal/server/db"
	"avcs/pkg/api"
)

const (
	// SubscriberBuffer is the size of the channel of a subscriber (03 §14).
	SubscriberBuffer = 1024
	pageSize         = 500
	cleanupEvery     = time.Hour
)

// Subject is who listens: it decides which events a subscriber gets.
type Subject struct {
	UserID  int64
	IsAdmin bool
}

// Sub is a subscription to the live events.
type Sub struct {
	subj     Subject
	ch       chan api.Event
	done     chan struct{}
	once     sync.Once
	overflow atomic.Bool
	stale    atomic.Bool
}

// C delivers the events in the order of their ids.
func (s *Sub) C() <-chan api.Event { return s.ch }

// Done is closed when the hub dropped the subscriber or it was closed.
func (s *Sub) Done() <-chan struct{} { return s.done }

// Overflowed tells that the subscriber was dropped because it did not keep up.
func (s *Sub) Overflowed() bool { return s.overflow.Load() }

// Stale tells that the subscriber was dropped because its user was disabled or
// gained or lost the administrator flag: the subject no longer fits, and the
// client must connect (and be authenticated) again. The events queued before
// that are still in C.
func (s *Sub) Stale() bool { return s.stale.Load() }

func (s *Sub) stop() { s.once.Do(func() { close(s.done) }) }

// Hub fans the stored events out to the subscribers. Services only write
// the rows (Insert); the hub notices the commit through db.AfterCommit and
// reads what is new, so the order of delivery is the order of ids.
type Hub struct {
	db        *db.DB
	clk       clock.Clock
	log       *slog.Logger
	retention time.Duration

	wake chan struct{}
	mu   sync.Mutex
	subs map[*Sub]struct{}
	last int64 // the last event that was pumped
}

// NewHub creates the hub that starts after the newest stored event. Run it
// with Run. retention is how long events are kept.
func NewHub(ctx context.Context, d *db.DB, clk clock.Clock, log *slog.Logger, retention time.Duration) (*Hub, error) {
	h := &Hub{db: d, clk: clk, log: log, retention: retention, wake: make(chan struct{}, 1), subs: map[*Sub]struct{}{}}
	last, err := h.LastID(ctx)
	if err != nil {
		return nil, err
	}
	h.last = last
	d.AfterCommit(func() {
		select {
		case h.wake <- struct{}{}:
		default: // a wake-up is pending already
		}
	})
	return h, nil
}

// LastID is the id of the newest event ever written (0 when none): it does not
// fall back when old events are deleted.
func (h *Hub) LastID(ctx context.Context) (int64, error) {
	var seq int64
	err := h.db.Read(ctx).QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'events'`).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the last event id: %w", err)
	}
	return seq, nil
}

// Run pumps events until ctx ends and deletes the events older than the
// retention every hour. It blocks.
func (h *Hub) Run(ctx context.Context) {
	tick := time.NewTicker(cleanupEvery)
	defer tick.Stop()
	h.cleanup(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.wake:
			if err := h.pump(ctx); err != nil && ctx.Err() == nil {
				h.log.Error("events: pump failed", "error", err)
			}
		case <-tick.C:
			h.cleanup(ctx)
		}
	}
}

func (h *Hub) cleanup(ctx context.Context) {
	n, err := Cleanup(ctx, h.db, h.clk.Now(), h.retention)
	if err != nil && ctx.Err() == nil {
		h.log.Error("events: cleanup failed", "error", err)
		return
	}
	if n > 0 {
		h.log.Info("events: old events deleted", "count", n)
	}
}

// Cleanup deletes the events older than retention and returns their number.
func Cleanup(ctx context.Context, d *db.DB, now time.Time, retention time.Duration) (int64, error) {
	var n int64
	err := d.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM events WHERE created_at < ?`, db.FormatTime(now.Add(-retention)))
		if err != nil {
			return fmt.Errorf("delete old events: %w", err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// Subscribe starts a subscription. Subscribe before reading the backlog, so
// that nothing falls between the two; the caller skips ids it has sent.
func (h *Hub) Subscribe(subj Subject) *Sub {
	s := &Sub{subj: subj, ch: make(chan api.Event, SubscriberBuffer), done: make(chan struct{})}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

// Unsubscribe ends the subscription.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
	s.stop()
}

// Resync tells whether a client that has seen the events up to since can be
// served from the stored events (03 §14).
func (h *Hub) Resync(ctx context.Context, since, last int64) (bool, error) {
	if since == last {
		return false, nil
	}
	if since > last {
		return true, nil // an id from another server or a restored backup
	}
	var minID sql.NullInt64
	if err := h.db.Read(ctx).QueryRowContext(ctx, `SELECT MIN(id) FROM events`).Scan(&minID); err != nil {
		return false, fmt.Errorf("read the oldest event: %w", err)
	}
	return !minID.Valid || since < minID.Int64-1, nil
}

type stored struct {
	id     int64
	repoID sql.NullInt64
	repo   sql.NullString
	typ    string
	data   string
	at     string
}

func (h *Hub) page(ctx context.Context, after, upTo int64) ([]stored, error) {
	rows, err := h.db.Read(ctx).QueryContext(ctx,
		`SELECT e.id, e.repo_id, r.name, e.type, e.data, e.created_at FROM events e LEFT JOIN repos r ON r.id = e.repo_id
		  WHERE e.id > ? AND (? = 0 OR e.id <= ?) ORDER BY e.id LIMIT ?`, after, upTo, upTo, pageSize)
	if err != nil {
		return nil, fmt.Errorf("read events: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor: Err reports failures
	var out []stored
	for rows.Next() {
		var s stored
		if err := rows.Scan(&s.id, &s.repoID, &s.repo, &s.typ, &s.data, &s.at); err != nil {
			return nil, fmt.Errorf("scan an event: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read events: %w", err)
	}
	return out, nil
}

func (s stored) event() (api.Event, error) {
	at, err := db.ParseTime(s.at)
	if err != nil {
		return api.Event{}, err
	}
	return api.Event{ID: s.id, Type: s.typ, Repo: s.repo.String, At: at, Data: json.RawMessage(s.data)}, nil
}

// access answers "may this subject see this event", remembering the memberships.
type access struct {
	ctx   context.Context
	db    *db.DB
	subj  Subject
	cache map[int64]bool
}

func (a *access) allowed(e stored) (bool, error) {
	if !e.repoID.Valid {
		if e.typ != api.EventUserUpdated {
			return true, nil // server events go to everybody
		}
		return a.subj.IsAdmin || a.concerns(e), nil
	}
	if a.subj.IsAdmin {
		return true, nil
	}
	if e.typ == api.EventRepoAccessChanged && a.concerns(e) {
		return true, nil // the user whose access changed learns it even if it is gone now
	}
	if v, ok := a.cache[e.repoID.Int64]; ok {
		return v, nil
	}
	var one int
	err := a.db.Read(a.ctx).QueryRowContext(a.ctx, `SELECT 1 FROM repo_members WHERE repo_id = ? AND user_id = ?`,
		e.repoID.Int64, a.subj.UserID).Scan(&one)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("check the access to repository %d: %w", e.repoID.Int64, err)
	}
	a.cache[e.repoID.Int64] = err == nil
	return err == nil, nil
}

// concerns tells whether data.user_id of the event is the subject.
func (a *access) concerns(e stored) bool {
	var d struct {
		UserID int64 `json:"user_id"`
	}
	return json.Unmarshal([]byte(e.data), &d) == nil && d.UserID == a.subj.UserID
}

// Backlog calls emit for the events with since < id <= upTo that the subject
// may see.
func (h *Hub) Backlog(ctx context.Context, subj Subject, since, upTo int64, emit func(api.Event) error) error {
	acc := &access{ctx: ctx, db: h.db, subj: subj, cache: map[int64]bool{}}
	after := since
	for after < upTo {
		items, err := h.page(ctx, after, upTo)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, it := range items {
			after = it.id
			ok, err := acc.allowed(it)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			ev, err := it.event()
			if err != nil {
				return err
			}
			if err := emit(ev); err != nil {
				return err
			}
		}
	}
	return nil
}

// pump delivers the events that were written since the last call.
func (h *Hub) pump(ctx context.Context) error {
	for {
		items, err := h.page(ctx, h.last, 0)
		if err != nil || len(items) == 0 {
			return err
		}
		h.mu.Lock()
		subs := make([]*Sub, 0, len(h.subs))
		for s := range h.subs {
			subs = append(subs, s)
		}
		h.mu.Unlock()
		accs := make([]*access, len(subs))
		for i, s := range subs {
			accs[i] = &access{ctx: ctx, db: h.db, subj: s.subj, cache: map[int64]bool{}}
		}
		for _, it := range items {
			ev, err := it.event()
			if err != nil {
				return err
			}
			for i, s := range subs {
				select {
				case <-s.done:
					continue
				default:
				}
				ok, err := accs[i].allowed(it)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				select {
				case s.ch <- ev:
				default:
					// 03 §14: a subscriber that does not keep up is dropped and reconnects with since.
					s.overflow.Store(true)
					h.Unsubscribe(s)
				}
			}
			if it.typ == api.EventUserUpdated && !it.repoID.Valid {
				// After the event itself: the user still learns of the change.
				if err := h.dropStale(ctx, subs, it); err != nil {
					return err
				}
			}
			h.last = it.id
		}
	}
}

// dropStale ends the subscriptions of the user of a user.updated event whose
// subject no longer fits: the user is disabled or gone, or the administrator
// flag changed (03 §14). The later events do not reach them.
func (h *Hub) dropStale(ctx context.Context, subs []*Sub, it stored) error {
	var d api.UserUpdatedData
	if err := json.Unmarshal([]byte(it.data), &d); err != nil {
		return fmt.Errorf("decode event %d: %w", it.id, err)
	}
	var mine []*Sub
	for _, s := range subs {
		if s.subj.UserID == d.UserID {
			mine = append(mine, s)
		}
	}
	if len(mine) == 0 {
		return nil
	}
	var admin, disabled int
	err := h.db.Read(ctx).QueryRowContext(ctx, `SELECT is_admin, disabled FROM users WHERE id = ?`, d.UserID).Scan(&admin, &disabled)
	gone := errors.Is(err, sql.ErrNoRows)
	if err != nil && !gone {
		return fmt.Errorf("read user %d: %w", d.UserID, err)
	}
	for _, s := range mine {
		if gone || disabled == 1 || s.subj.IsAdmin != (admin == 1) {
			s.stale.Store(true)
			h.Unsubscribe(s)
		}
	}
	return nil
}
