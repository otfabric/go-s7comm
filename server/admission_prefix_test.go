// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-cotp"
)

// Admission by source and in time (policy 1.8, C5 and C11): IPv6 peers
// share the places of their /64, and a connection holds its place among
// the connections in their handshake for at most HandshakeTimeout, while
// Admit runs too.

// holdingAdmit returns an Admit that waits, ignoring its context, on the
// channel hold returns for the remote IP address of the peer (nil: allow
// at once).
func holdingAdmit(hold func(ip string) chan struct{}) func(context.Context, Peer) error {
	return func(_ context.Context, p Peer) error {
		if ch := hold(p.Remote.(*net.TCPAddr).IP.String()); ch != nil {
			<-ch
		}
		return nil
	}
}

// connecting runs connectFrom on its own goroutine and returns its result.
func connecting(t *testing.T, ln *pipeListener, ip string) <-chan error {
	t.Helper()
	client := ln.dialFrom(t, ip)
	result := make(chan error, 1)
	go func() {
		conn, err := cotpConnect(client)
		if err == nil {
			_ = conn.Close()
		}
		result <- err
	}()
	return result
}

// handshakeCounts returns the places of the connections in their handshake
// and the lingering goroutines.
func handshakeCounts(srv *Server) (pending, lingering int) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return srv.pending, srv.lingering
}

// C5. Connections from addresses of one IPv6 /64 share its half of the
// places for connections in their handshake: past it the next is closed on
// accept, and a client from another /64 is admitted. v0.20.0 counted each
// IPv6 address on its own.
func TestHandshakePlacesPerIPv6Prefix(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var f admissionFacts
		srv, ln, serveResult := serving(t, f.config(Config{}, ""))
		for i := range DefaultMaxConns/2 + 1 {
			ln.dialFrom(t, fmt.Sprintf("2001:db8:0:1:%x::%x", i, i+1))
		}
		synctest.Wait()
		if _, onAccept, _ := f.counts(); onAccept != 1 {
			t.Errorf("%d connections closed on accept, want 1: one /64 takes half of the handshake places", onAccept)
		}
		if _, err := connectFrom(t, ln, "2001:db8:0:2::1"); err != nil {
			t.Fatalf("a client from another /64 was refused: %v", err)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// C5, C11. With every place for connections in their handshake held by an
// Admit that ignores its context, HandshakeTimeout closes the connections
// and gives the places back; a client from another address is admitted
// meanwhile, and the late allows refuse. v0.20.0 kept the places until
// Admit returned and closed every new connection on accept.
func TestABlockedAdmitGivesBackItsPlaceAtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var f admissionFacts
		cfg := f.config(Config{MaxConnections: 4}, "")
		cfg.Admit = holdingAdmit(func(ip string) chan struct{} {
			if ip == otherAddr {
				return nil
			}
			return release
		})
		srv, ln, serveResult := serving(t, cfg)
		var held []<-chan error
		for i := range 4 {
			held = append(held, connecting(t, ln, fmt.Sprintf("203.0.113.%d", i+1)))
		}
		synctest.Wait()
		if pending, _ := handshakeCounts(srv); pending != 4 {
			t.Fatalf("%d places held, want 4: every place held by Admit", pending)
		}

		time.Sleep(DefaultHandshake)
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 4 {
			t.Fatalf("after HandshakeTimeout: %d places held, %d lingering; want 0 and 4", pending, lingering)
		}
		for i, r := range held {
			select {
			case err := <-r:
				if err == nil {
					t.Errorf("connection %d was admitted although Admit had not returned", i)
				}
			default:
				t.Errorf("connection %d was not closed at its deadline", i)
			}
		}
		if _, err := connectFrom(t, ln, otherAddr); err != nil {
			t.Fatalf("a client after the deadline: %v", err)
		}

		close(release)
		synctest.Wait()
		if _, lingering := handshakeCounts(srv); lingering != 0 {
			t.Errorf("%d goroutines linger after Admit returned", lingering)
		}
		f.mu.Lock()
		late := 0
		for _, ev := range f.refused {
			if errors.Is(ev.Err, ErrDecisionFailed) && errors.Is(ev.Err, context.DeadlineExceeded) {
				late++
			}
		}
		f.mu.Unlock()
		if late != 4 {
			t.Errorf("%d late allows reported as refused, want 4", late)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// C5. A lingering connection keeps its source's share, and lingering
// goroutines are bounded: with as many lingering as there are places, a
// further connection at its deadline keeps its place until its goroutine
// returns, and a new connection is closed on accept.
func TestLingeringIsBoundedAndKeepsTheSourceShare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
		var f admissionFacts
		cfg := f.config(Config{MaxConnections: 4}, "")
		first := map[string]bool{"2001:db8::1": true, "2001:db8::2": true, "203.0.113.1": true, "203.0.113.2": true}
		cfg.Admit = holdingAdmit(func(ip string) chan struct{} {
			if first[ip] {
				return releaseFirst
			}
			return releaseSecond
		})
		srv, ln, serveResult := serving(t, cfg)
		for ip := range first {
			connecting(t, ln, ip)
		}
		synctest.Wait()
		time.Sleep(DefaultHandshake)
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 4 {
			t.Fatalf("%d places held, %d lingering; want 0 and 4", pending, lingering)
		}
		ln.dialFrom(t, "2001:db8::3")
		synctest.Wait()
		if _, onAccept, _ := f.counts(); onAccept != 1 {
			t.Errorf("%d closed on accept, want 1: the /64's share is held by its lingering connections", onAccept)
		}

		for i := range 4 {
			connecting(t, ln, fmt.Sprintf("198.51.100.%d", i+1))
		}
		synctest.Wait()
		time.Sleep(DefaultHandshake)
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 4 || lingering != 4 {
			t.Fatalf("%d places held, %d lingering; want 4 and 4: no lingering place free", pending, lingering)
		}
		ln.dialFrom(t, "192.0.2.200")
		synctest.Wait()
		if _, onAccept, _ := f.counts(); onAccept != 2 {
			t.Errorf("%d closed on accept, want 2", onAccept)
		}

		close(releaseSecond)
		synctest.Wait()
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 4 {
			t.Errorf("%d places held, %d lingering; want the returned connections' places given back", pending, lingering)
		}
		close(releaseFirst)
		synctest.Wait()
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// cotpConnect runs the COTP connect connectFrom runs over c.
func cotpConnect(c net.Conn) (*cotp.Conn, error) {
	return cotp.Connect(context.Background(), c, cotp.ClientConfig{
		LocalSelector: []byte{1, 0}, RemoteSelector: []byte{3, 1}, MaxTPDULength: 1024,
	})
}

// slowConfirmConn is the server end of a pipe whose writes take longer
// than HandshakeTimeout and then report success without writing.
type slowConfirmConn struct {
	net.Conn
}

func (c slowConfirmConn) Write(b []byte) (int, error) {
	time.Sleep(2 * DefaultHandshake)
	return len(b), nil
}

// C11. A handshake that completes after its deadline is discarded: the
// connection is not served, it is reported as refused with the deadline,
// and its place is free.
func TestAHandshakeCompletedAfterItsDeadlineIsDiscarded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var f admissionFacts
		srv, ln, serveResult := serving(t, f.config(Config{}, ""))
		client, server := net.Pipe()
		t.Cleanup(func() { _ = client.Close() })
		ln.conns <- addrConn{Conn: slowConfirmConn{server}, remote: &net.TCPAddr{IP: net.ParseIP(otherAddr), Port: 40000}}
		go func() { _, _ = cotpConnect(client) }()
		time.Sleep(3 * DefaultHandshake)
		synctest.Wait()
		f.mu.Lock()
		refused := append([]ConnectionEvent(nil), f.refused...)
		f.mu.Unlock()
		if len(refused) != 1 || !errors.Is(refused[0].Err, context.DeadlineExceeded) {
			t.Errorf("refusals %+v, want one with the deadline", refused)
		}
		if pending, lingering := handshakeCounts(srv); pending != 0 || lingering != 0 {
			t.Errorf("%d places held, %d lingering after the handshake ended", pending, lingering)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}
