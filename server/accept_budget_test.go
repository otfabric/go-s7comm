// SPDX-License-Identifier: MIT

package server

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// The places of the connections in their handshake and the refusals being
// closed have bounds the server owns, also when the application's
// connection ignores deadlines in its Close, or Admit does not return: a
// goroutine past its deadline keeps its place for at most one more
// HandshakeTimeout, refusals at a source's share are closed within the
// pendingCap refusals being closed, and Serve refuses at once instead of
// waiting for one of them.

// C5, C6. With as many goroutines lingering as there are places, a
// connection at its deadline keeps its place for one more HandshakeTimeout
// at most: then the place is given back, its goroutine is counted as
// lingering, and a new client is served. v0.25.0 kept the place until the
// goroutine returned.
func TestAnOverdueHandshakeGivesBackItsPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		open := sync.OnceFunc(func() { close(release) })
		t.Cleanup(open)
		var f admissionFacts
		cfg := f.config(Config{MaxConnections: 4}, "")
		cfg.Admit = holdingAdmit(func(ip string) chan struct{} {
			if ip == otherAddr {
				return nil
			}
			return release
		})
		srv, ln, serveResult := serving(t, cfg)
		for round := range 2 {
			for i := range 4 {
				connecting(t, ln, fmt.Sprintf("203.0.113.%d", 4*round+i+1))
			}
			synctest.Wait()
			time.Sleep(DefaultHandshake)
			synctest.Wait()
		}
		if pending, lingering := handshakeCounts(srv); pending != 4 || lingering != 4 {
			t.Fatalf("at the second deadline: %d places held, %d lingering; want 4 and 4", pending, lingering)
		}
		time.Sleep(DefaultHandshake)
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 8 {
			t.Errorf("one HandshakeTimeout later: %d places held, %d lingering; want 0 and 8", pending, lingering)
		}
		if _, err := connectFrom(t, ln, otherAddr); err != nil {
			t.Errorf("a client once the places were given back: %v", err)
		}
		open()
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 0 {
			t.Errorf("after Admit returned: %d places held, %d lingering; want 0 and 0", pending, lingering)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// A connection whose goroutine returns before it is overdue gives its place
// back then, and nothing is given back twice.
func TestAHandshakeThatReturnsBeforeItIsOverdue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := make(chan struct{}), make(chan struct{})
		openFirst, openSecond := sync.OnceFunc(func() { close(first) }), sync.OnceFunc(func() { close(second) })
		t.Cleanup(openFirst)
		t.Cleanup(openSecond)
		var f admissionFacts
		cfg := f.config(Config{MaxConnections: 4}, "")
		cfg.Admit = holdingAdmit(func(ip string) chan struct{} {
			if ip == otherAddr {
				return nil
			}
			if n, _ := strconv.Atoi(strings.TrimPrefix(ip, "203.0.113.")); n <= 4 {
				return first
			}
			return second
		})
		srv, ln, serveResult := serving(t, cfg)
		for round := range 2 {
			for i := range 4 {
				connecting(t, ln, fmt.Sprintf("203.0.113.%d", 4*round+i+1))
			}
			synctest.Wait()
			time.Sleep(DefaultHandshake)
			synctest.Wait()
		}
		openSecond()
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 4 {
			t.Errorf("after the second round returned: %d places held, %d lingering; want 0 and 4", pending, lingering)
		}
		time.Sleep(DefaultHandshake)
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 4 {
			t.Errorf("once the second round would be overdue: %d places held, %d lingering; want 0 and 4", pending, lingering)
		}
		openFirst()
		synctest.Wait()
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// shareConn is the server end of a pipe whose first Close writes a record
// to the peer and waits until the peer reads it, ignoring deadlines; a
// later Close closes the pipe.
type shareConn struct {
	addrConn
	closed atomic.Bool
}

func (*shareConn) SetDeadline(time.Time) error { return nil }

func (c *shareConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		_, _ = c.Write([]byte{0})
	}
	return c.addrConn.Close()
}

type shareListener struct{ *pipeListener }

func (l shareListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	return &shareConn{addrConn: c.(addrConn)}, nil
}

// C6. One source past its share opens many connections whose Close waits
// for it and ignores deadlines: at most pendingCap of them are closed at
// once; the others keep their place, or are refused at once and queued,
// until one is closed. Every one is closed and counted once the peer reads.
// v0.25.0 closed each on a goroutine of its own, without a bound.
func TestRefusalsAtTheShareWhoseCloseIgnoresDeadlines(t *testing.T) {
	for _, end := range []string{"peer reads", "deadline", "Close"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pl := newPipeListener()
				srv, serveResult := servingOn(t, Config{}, shareListener{pl})
				const n = 80
				var clients []net.Conn
				for range defaultShare + n {
					clients = append(clients, pl.dialFrom(t, "198.51.100.1"))
				}
				synctest.Wait()
				if stuck := goroutinesIn("shareConn).Close"); stuck > srv.pendingCap {
					t.Errorf("%d Closes of refused connections run at once, want at most %d", stuck, srv.pendingCap)
				}
				srv.mu.Lock()
				refusing, queued := srv.refusing, len(srv.deferred)
				srv.mu.Unlock()
				if refusing != srv.pendingCap || queued == 0 {
					t.Errorf("%d refusals being closed, %d queued; want %d and more than 0", refusing, queued, srv.pendingCap)
				}
				switch end {
				case "deadline":
					time.Sleep(DefaultHandshake)
					synctest.Wait()
				case "Close":
					_ = srv.Close()
				}
				var wg sync.WaitGroup
				for _, c := range clients[defaultShare:] {
					wg.Go(func() { _, _ = c.Read(make([]byte, 1)) })
				}
				wg.Wait()
				synctest.Wait()
				if got := srv.HandshakeRefusals(); end == "peer reads" && got != n {
					t.Errorf("HandshakeRefusals = %d, want %d", got, n)
				}
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
				for _, c := range clients[:defaultShare] {
					wg.Go(func() { _, _ = c.Read(make([]byte, 1)) })
				}
				wg.Wait()
				synctest.Wait()
				if got := srv.AbandonedCallbacks(); got != 0 {
					t.Errorf("AbandonedCallbacks = %d once every Close returned, want 0", got)
				}
			})
		})
	}
}

// A refusal at a source's share whose Close panics or ends its goroutine
// gives its place among the refusals being closed back.
func TestAFailingCloseOfARefusalAtTheShare(t *testing.T) {
	for _, mode := range failModes {
		t.Run(mode.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pl := newPipeListener()
				srv, serveResult := servingOn(t, Config{MaxHandshakesPerSource: 1}, failingListener{pl, mode.exit, false})
				pl.dialFrom(t, failIP) // takes the share
				pl.dialFrom(t, failIP) // refused at the share
				synctest.Wait()
				srv.mu.Lock()
				refusing := srv.refusing
				srv.mu.Unlock()
				if refusing != 0 {
					t.Errorf("%d refusals being closed after the Close failed, want 0", refusing)
				}
				if n := srv.HandshakeRefusals(); n != 1 {
					t.Errorf("HandshakeRefusals = %d, want 1", n)
				}
				requireServes(t, pl)
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// heldConn is the server end of a pipe whose Close ignores deadlines and
// blocks until gate is closed. held counts those accepted whose first
// Close has not returned.
type heldConn struct {
	addrConn
	gate   chan struct{}
	held   *atomic.Int64
	closed atomic.Bool
}

func (*heldConn) SetDeadline(time.Time) error { return nil }

func (c *heldConn) Close() error {
	<-c.gate
	err := c.addrConn.Close()
	if c.closed.CompareAndSwap(false, true) {
		c.held.Add(-1)
	}
	return err
}

type heldListener struct {
	*pipeListener
	gate chan struct{}
	held atomic.Int64
	max  atomic.Int64
}

func (l *heldListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	if n := l.held.Add(1); n > l.max.Load() {
		l.max.Store(n)
	}
	return &heldConn{addrConn: c.(addrConn), gate: l.gate, held: &l.held}, nil
}

// C5, C6. A flood of ten times the places from one source, whose
// connections' Close ignores deadlines and blocks: the connections the
// server holds stay within the places, the refusals being closed and the
// queue (three times the places); past that, Serve stops accepting
// (AcceptPauses) and the rest wait in the listener. Once the Closes
// return, every connection is closed. v0.25.0 held one per connection.
func TestAFloodWhoseCloseBlocksIsHeldWithinTheBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open)
		pl := newPipeListener()
		ln := &heldListener{pipeListener: pl, gate: gate}
		cfg := Config{MaxConnections: 4, MaxHandshakesPerSource: 1, HandshakeTimeout: time.Second}
		srv, serveResult := servingOn(t, cfg, ln)
		const places, flood = 4, 40
		var clients sync.WaitGroup
		dialled := make(chan net.Conn, flood)
		clients.Go(func() {
			for range flood {
				select {
				case dialled <- pl.dialFrom(t, "198.51.100.1"):
				case <-t.Context().Done():
					return
				}
			}
		})
		bound := int64(3 * places)
		for _, wait := range []time.Duration{0, cfg.HandshakeTimeout, time.Hour} {
			time.Sleep(wait)
			synctest.Wait()
			if held := ln.held.Load(); held > bound {
				t.Errorf("after %v: the server holds %d connections, want at most %d", wait, held, bound)
			}
		}
		if n := srv.AcceptPauses(); n == 0 {
			t.Error("AcceptPauses = 0, want the wait counted")
		}
		if max := ln.max.Load(); max > bound {
			t.Errorf("at most %d connections held at once, want at most %d", max, bound)
		}
		open()
		synctest.Wait()
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
		clients.Wait()
		synctest.Wait()
		if held := ln.held.Load(); held != 0 {
			t.Errorf("%d connections still held once the Closes returned, want 0", held)
		}
		if n := srv.AbandonedCallbacks(); n != 0 {
			t.Errorf("AbandonedCallbacks = %d, want 0", n)
		}
	})
}
