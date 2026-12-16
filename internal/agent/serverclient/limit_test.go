package serverclient_test

import (
	"bytes"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/serverclient"
)

// 04 §8.2: bandwidth_limit_mbps slows the bodies of requests and answers.
func TestBandwidthLimit(t *testing.T) {
	const size = 384 << 10 // 64 KiB pass at once, the rest at 1 MB/s
	payload := bytes.Repeat([]byte("a"), size)
	received := make(chan int, 8)
	ts, pin := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			n, _ := io.Copy(io.Discard, r.Body) // the count is what the test checks
			received <- int(n)
			return
		}
		_, _ = w.Write(payload) // test server
	})
	limiter := serverclient.NewLimiter()
	c := serverclient.New(serverclient.Config{URL: ts.URL, Pin: pin, Limiter: limiter})
	put := serverclient.Request{Method: http.MethodPut, Path: "/api/v1/x", Raw: payload}

	serverclient.SetBandwidth(limiter, 8) // 8 Mbit/s
	started := time.Now()
	_, err := c.Bytes(t.Context(), put)
	require.NoError(t, err)
	require.Equal(t, size, <-received)
	require.Greater(t, time.Since(started), 250*time.Millisecond, "the upload is limited")

	started = time.Now()
	got, err := c.Bytes(t.Context(), get("/api/v1/x"))
	require.NoError(t, err)
	require.Equal(t, payload, got)
	require.Greater(t, time.Since(started), 250*time.Millisecond, "the download is limited")

	serverclient.SetBandwidth(limiter, 0)
	require.NoError(t, c.Stream(t.Context(), get("/api/v1/x"), func(r io.Reader) error {
		b, err := io.ReadAll(r)
		require.Len(t, b, size)
		return err
	}))
}
