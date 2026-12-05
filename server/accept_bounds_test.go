// SPDX-License-Identifier: MIT

// The places of the connections in their handshake, and the closing of
// refused connections, have bounds the server owns, whatever the
// application's connection does in RemoteAddr or Close.

package server

import (
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type appAddrConn struct {
	net.Conn
	gate chan struct{}
}

// RemoteAddr returns once gate is closed, whatever Close does.
func (c appAddrConn) RemoteAddr() net.Addr {
	<-c.gate
	return c.Conn.RemoteAddr()
}

type appAddrListener struct {
	*pipeListener
	gate chan struct{}
	left atomic.Int32
}

func (l *appAddrListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	if l.left.Add(-1) >= 0 {
		return appAddrConn{Conn: c, gate: l.gate}, nil
	}
	return c, nil
}

// A connection whose RemoteAddr does not return when it is closed gives its
// place back at its deadline: the next connection is served or refused.
func TestAnExpiredConnectionLeavesTheNextOneAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open)
		pl := backlogListener()
		ln := &appAddrListener{pipeListener: pl, gate: gate}
		ln.left.Store(8)
		cfg := Config{MaxConnections: 1, HandshakeTimeout: time.Second} // 4 places
		srv, serveResult := servingOn(t, cfg, ln)
		for round := range 2 {
			for i := range 4 {
				pl.dialFrom(t, fmt.Sprintf("198.51.100.%d", 4*round+i+1))
			}
			synctest.Wait()
			time.Sleep(cfg.HandshakeTimeout)
			synctest.Wait()
		}
		pending, lingering := handshakeCounts(srv)
		t.Logf("places taken %d, lingering %d", pending, lingering)
		result := make(chan error, 1)
		go func() {
			_, err := connectFrom(t, pl, "192.0.2.2")
			result <- err
		}()
		time.Sleep(time.Hour)
		synctest.Wait()
		select {
		case err := <-result: // served, or refused at the bound: either is an answer
			t.Logf("the further connection: %v", err)
		default:
			t.Errorf("a further connection got no answer (served or refused) for 1h; HandshakeTimeout is %v", cfg.HandshakeTimeout)
		}
		open()
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
		synctest.Wait()
	})
}

// appAckConn is the application's connection whose Close sends a closing
// record and waits for the peer to take it (ack), within the write
// deadline when one is set, as a flushing wrapper does.
type appAckConn struct {
	net.Conn
	ack chan struct{}
	mu  sync.Mutex
	wdl time.Time
}

func (c *appAckConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.wdl = t
	c.mu.Unlock()
	return c.Conn.SetDeadline(t)
}

func (c *appAckConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.wdl = t
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

func (c *appAckConn) Close() error {
	c.mu.Lock()
	dl := c.wdl
	c.mu.Unlock()
	var timeout <-chan time.Time
	if !dl.IsZero() {
		d := time.Until(dl)
		if d <= 0 {
			return c.Conn.Close()
		}
		t := time.NewTimer(d)
		defer t.Stop()
		timeout = t.C
	}
	select {
	case <-c.ack:
	case <-timeout:
	}
	return c.Conn.Close()
}

type appAckListener struct {
	*pipeListener
	ack chan struct{}
}

func (l *appAckListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	return &appAckConn{Conn: c, ack: l.ack}, nil
}

func goroutinesIn(fn string) int {
	buf := make([]byte, 1<<22)
	buf = buf[:runtime.Stack(buf, true)]
	return strings.Count(string(buf), fn)
}

// Connections refused at their source's share are closed within the
// closing budget: no more of them run their Close at once than there are
// places.
func TestRefusalsAtTheShareAreClosedWithinTheBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ack := make(chan struct{})
		open := sync.OnceFunc(func() { close(ack) })
		t.Cleanup(open)
		pl := newPipeListener()
		srv, serveResult := servingOn(t, Config{}, &appAckListener{pipeListener: pl, ack: ack})
		for range defaultShare {
			pl.dialFrom(t, "198.51.100.1") // silent: its source's share is taken
		}
		const n = 200
		for range n {
			pl.dialFrom(t, "198.51.100.1")
		}
		synctest.Wait()
		stuck := goroutinesIn("(*appAckConn).Close")
		srv.acctMu.Lock()
		live := srv.live
		srv.acctMu.Unlock()
		if stuck > srv.pendingCap {
			t.Errorf("%d goroutines of the server wait in the Close of a refused connection (live %d), want at most %d (the places for handshakes)", stuck, live, srv.pendingCap)
		}
		open()
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
		synctest.Wait()
	})
}

// Connections whose handshake fails, and refusals, whose Close waits for
// the peer leave the next connection served or refused.
func TestHandshakesThatFailLeaveTheNextConnectionAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ack := make(chan struct{})
		open := sync.OnceFunc(func() { close(ack) })
		t.Cleanup(open)
		pl := backlogListener()
		cfg := Config{MaxConnections: 4, HandshakeTimeout: time.Second} // 4 places, 1 per source
		srv, serveResult := servingOn(t, cfg, &appAckListener{pipeListener: pl, ack: ack})
		ip := 0
		for round := range 3 {
			for range 4 {
				ip++
				c := pl.dialFrom(t, fmt.Sprintf("198.51.100.%d", ip))
				if round < 2 {
					// Not a connection request: the handshake fails at once.
					go func() { _, _ = c.Write([]byte{0x03, 0x00, 0x00, 0x07, 0x02, 0xf0, 0x80}) }()
				}
			}
			synctest.Wait()
			if round < 2 {
				time.Sleep(cfg.HandshakeTimeout)
				synctest.Wait()
			}
		}
		pending, lingering := handshakeCounts(srv)
		t.Logf("places taken %d, lingering %d", pending, lingering)
		result := make(chan error, 1)
		go func() {
			_, err := connectFrom(t, pl, "192.0.2.2")
			result <- err
		}()
		time.Sleep(time.Hour)
		synctest.Wait()
		select {
		case err := <-result: // served or refused
			t.Logf("the further connection: %v", err)
		default:
			t.Errorf("a further connection got no answer (served or refused) for 1h; HandshakeTimeout is %v", cfg.HandshakeTimeout)
		}
		open()
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
		synctest.Wait()
	})
}
