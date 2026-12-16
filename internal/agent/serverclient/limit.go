package serverclient

import (
	"context"
	"io"

	"golang.org/x/time/rate"
)

// limitBurst is the most bytes that pass at once under a speed limit; it is also
// the largest single read, so that a slow limit is spread evenly.
const limitBurst = 64 << 10

// NewLimiter returns the limiter of the transfer speed, shared by all clients
// of the agent. It starts without a limit.
func NewLimiter() *rate.Limiter { return rate.NewLimiter(rate.Inf, limitBurst) }

// SetBandwidth sets the limit in megabits per second (bandwidth_limit_mbps);
// 0 removes it. It takes effect on the transfers that are running too.
func SetBandwidth(l *rate.Limiter, mbps int) {
	if mbps <= 0 {
		l.SetLimit(rate.Inf)
		return
	}
	l.SetLimit(rate.Limit(float64(mbps) * 1e6 / 8))
}

// throttled passes the bytes of a body through the limiter (04 §8.2).
type throttled struct {
	ctx context.Context //nolint:containedctx // Read has no ctx; the reader lives as long as its request
	r   io.Reader
	l   *rate.Limiter
}

func (t throttled) Read(p []byte) (int, error) {
	if len(p) > limitBurst {
		p = p[:limitBurst]
	}
	n, err := t.r.Read(p)
	if n > 0 {
		if werr := t.l.WaitN(t.ctx, n); werr != nil {
			return n, werr
		}
	}
	return n, err //nolint:wrapcheck // io.EOF must stay as it is
}

// throttledBody keeps the Close of the body it limits.
type throttledBody struct {
	throttled
	io.Closer
}

func limitBody(ctx context.Context, body io.ReadCloser, l *rate.Limiter) io.ReadCloser {
	return throttledBody{throttled{ctx: ctx, r: body, l: l}, body}
}
