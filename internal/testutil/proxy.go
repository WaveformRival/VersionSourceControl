// Package testutil is the shared infrastructure of the integration tests
// (docs/plan/08-testing.md §2): a real server process and a TCP proxy that
// breaks connections.
package testutil

import (
	"io"
	"net"
	"sync"
	"testing"
)

// FlakyProxy is a TCP proxy between the agent and the server that can break
// a connection after N bytes and can be switched off and on.
type FlakyProxy struct {
	target string
	ln     net.Listener

	mu        sync.Mutex
	disabled  bool
	breakNext int   // how many of the next connections are broken
	breakAt   int64 // after how many bytes from the server
	conns     map[net.Conn]struct{}
	accepted  int
	upLeft    int64 // bytes the clients may still send; 0: no limit
	wg        sync.WaitGroup
}

// NewFlakyProxy listens on a free port of 127.0.0.1 and forwards to target (host:port).
func NewFlakyProxy(t testing.TB, target string) *FlakyProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	p := &FlakyProxy{target: target, ln: ln, conns: map[net.Conn]struct{}{}}
	p.wg.Add(1)
	go p.accept()
	t.Cleanup(p.close)
	return p
}

// Addr is the address the clients connect to.
func (p *FlakyProxy) Addr() string { return p.ln.Addr().String() }

// Accepted is the number of connections accepted so far.
func (p *FlakyProxy) Accepted() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accepted
}

// BreakNext breaks each of the next n connections after `after` bytes of the server's side.
func (p *FlakyProxy) BreakNext(n int, after int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.breakNext, p.breakAt = n, after
}

// DisableAfterUpload switches the proxy off once the clients have sent n more
// bytes; SetEnabled(true) switches it on again.
func (p *FlakyProxy) DisableAfterUpload(n int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upLeft = n
}

// upload counts what a client sends.
type upload struct{ p *FlakyProxy }

func (u upload) Write(b []byte) (int, error) {
	u.p.mu.Lock()
	defer u.p.mu.Unlock()
	if u.p.upLeft > 0 {
		if u.p.upLeft -= int64(len(b)); u.p.upLeft <= 0 {
			u.p.upLeft, u.p.disabled = 0, true
			u.p.dropLocked()
		}
	}
	return len(b), nil
}

// SetEnabled switches the proxy: while disabled it drops the open connections and the new ones.
func (p *FlakyProxy) SetEnabled(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.disabled = !on
	if !on {
		p.dropLocked()
	}
}

// Drop closes the open connections; new ones work.
func (p *FlakyProxy) Drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dropLocked()
}

func (p *FlakyProxy) dropLocked() {
	for c := range p.conns {
		_ = c.Close() // the point is to break it
	}
}

func (p *FlakyProxy) close() {
	_ = p.ln.Close() // the test is over
	p.Drop()
	p.wg.Wait()
}

func (p *FlakyProxy) accept() {
	defer p.wg.Done()
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		p.accepted++
		if p.disabled {
			p.mu.Unlock()
			_ = c.Close() // refused on purpose
			continue
		}
		limit := int64(-1)
		if p.breakNext > 0 {
			p.breakNext--
			limit = p.breakAt
		}
		p.conns[c] = struct{}{}
		p.wg.Add(1)
		p.mu.Unlock()
		go p.forward(c, limit)
	}
}

func (p *FlakyProxy) forward(client net.Conn, limit int64) {
	defer p.wg.Done()
	defer p.forget(client)
	server, err := net.Dial("tcp", p.target)
	if err != nil {
		return
	}
	p.mu.Lock()
	p.conns[server] = struct{}{}
	p.mu.Unlock()
	defer p.forget(server)

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(server, io.TeeReader(client, upload{p})) // a broken side ends the copy
		done <- struct{}{}
	}()
	go func() {
		if limit >= 0 {
			_, _ = io.CopyN(client, server, limit) // then both sides are closed
		} else {
			_, _ = io.Copy(client, server) // a broken side ends the copy
		}
		done <- struct{}{}
	}()
	<-done
	_ = client.Close() // ends the other copy
	_ = server.Close()
	<-done
}

func (p *FlakyProxy) forget(c net.Conn) {
	_ = c.Close() // may be closed already
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
}
