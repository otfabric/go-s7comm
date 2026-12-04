// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/wire"
)

// Admission capacity (policy 1.8, C5 and C11): the connections in their
// COTP handshake are bounded in all and per IP address, and a connection
// takes one of MaxConnections only once it is admitted. The tests run in a
// synctest bubble over in-memory pipes whose server end reports the remote
// address a test gives it; synctest.Wait returns once the server's
// goroutines are blocked, and time is the bubble's clock.

// addrConn is a connection that reports a given remote address.
type addrConn struct {
	net.Conn
	remote net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.remote }

var nextPort atomic.Int32

// dialFrom hands the server a new pipe whose remote address is ip, and
// returns the client's end. It sends nothing on it.
func (l *pipeListener) dialFrom(t *testing.T, ip string) net.Conn {
	t.Helper()
	client, server := net.Pipe()
	l.conns <- addrConn{Conn: server, remote: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000 + int(nextPort.Add(1))}}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// connectFrom runs a COTP connect from ip and returns the connection or the
// error.
func connectFrom(t *testing.T, ln *pipeListener, ip string) (*cotp.Conn, error) {
	t.Helper()
	conn, err := cotp.Connect(context.Background(), ln.dialFrom(t, ip), cotp.ClientConfig{
		LocalSelector: []byte{1, 0}, RemoteSelector: []byte{3, 1}, MaxTPDULength: 1024,
	})
	if err == nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return conn, err
}

// admissionFacts records Admit calls and the connection facts.
type admissionFacts struct {
	mu      sync.Mutex
	asked   []string
	refused []ConnectionEvent
}

// config returns cfg with an Admit that refuses refuse (an IP address) and
// allows any other, and an OnConnection that records refusals.
func (f *admissionFacts) config(cfg Config, refuse string) Config {
	cfg.Admit = func(_ context.Context, p Peer) error {
		src := sourceOf(p.Remote)
		f.mu.Lock()
		f.asked = append(f.asked, src)
		f.mu.Unlock()
		if src == refuse {
			return ErrAddressUnknown
		}
		return nil
	}
	cfg.OnConnection = func(ev ConnectionEvent) {
		if ev.State == ConnRefused {
			f.mu.Lock()
			f.refused = append(f.refused, ev)
			f.mu.Unlock()
		}
	}
	return cfg
}

// counts returns how many times Admit was asked and how many connections
// were refused at a limit on accept (no connection number) and after their
// connection request (with one).
func (f *admissionFacts) counts() (asked, onAccept, afterRequest int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ev := range f.refused {
		switch {
		case !errors.Is(ev.Err, ErrConnectionLimit):
		case ev.Peer.Conn == 0:
			onAccept += ev.Count // reported together (ConnectionEvent.Count)
		default:
			afterRequest++
		}
	}
	return len(f.asked), onAccept, afterRequest
}

const (
	deniedAddr = "192.0.2.66"
	otherAddr  = "198.51.100.7"
)

// C5. Connections from one address that send nothing take at most an
// eighth of the places for connections in their handshake (4 of 32 by
// default); the rest are closed on accept. A client from another address is then
// admitted, and Admit is asked about it only.
func TestHandshakePlacesPerAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var f admissionFacts
		srv, ln, serveResult := serving(t, f.config(Config{}, deniedAddr))
		const silent = DefaultMaxConns + 8
		for range silent {
			ln.dialFrom(t, deniedAddr)
		}
		synctest.Wait()
		if _, onAccept, _ := f.counts(); onAccept != silent-defaultShare {
			t.Errorf("%d of %d connections closed on accept, want %d: one address takes an eighth of the handshake places", onAccept, silent, silent-defaultShare)
		}

		if _, err := connectFrom(t, ln, otherAddr); err != nil {
			t.Fatalf("a client from another address was refused: %v", err)
		}
		if asked, _, _ := f.counts(); asked != 1 {
			t.Errorf("Admit asked %d times, want once: about the allowed client", asked)
		}

		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// C5. A connection takes one of MaxConnections only once Admit allows it:
// connections that send nothing do not take it, a connection Admit allows when it is
// taken is refused with a disconnect request, reason 1 (congestion at TSAP),
// and reported with ErrConnectionLimit and its peer, and the place is free
// again once the admitted client leaves.
func TestASessionIsTakenOnlyOnceAdmitted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var f admissionFacts
		srv, ln, serveResult := serving(t, f.config(Config{MaxConnections: 1}, deniedAddr))
		for range 4 {
			ln.dialFrom(t, deniedAddr)
		}
		synctest.Wait()

		first, err := connectFrom(t, ln, otherAddr)
		if err != nil {
			t.Fatalf("an allowed client was refused while connections that send nothing were open: %v", err)
		}
		_, err = connectFrom(t, ln, "198.51.100.8")
		var dr *cotp.RejectionError
		if !errors.As(err, &dr) || dr.Reason != cotp.ReasonCongestionAtTSAP {
			t.Errorf("second allowed client: err = %v, want a disconnect request with reason 1", err)
		}
		synctest.Wait()
		if asked, _, afterRequest := f.counts(); asked != 2 || afterRequest != 1 {
			t.Errorf("Admit asked %d times, %d refused at the limit after their request; want 2 and 1", asked, afterRequest)
		}
		f.mu.Lock()
		last := f.refused[len(f.refused)-1]
		f.mu.Unlock()
		if sourceOf(last.Peer.Remote) != "198.51.100.8" || len(last.Peer.CalledTSAP) == 0 {
			t.Errorf("limit fact %+v, want the refused client's peer", last)
		}

		_ = first.Close()
		synctest.Wait()
		if _, err := connectFrom(t, ln, "198.51.100.8"); err != nil {
			t.Errorf("an allowed client after the admitted one left: %v", err)
		}

		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// C5. Connections in their handshake from many addresses are bounded
// (MaxConnections, at least 4) apart from the admitted ones: past the bound
// a connection is closed on accept, an admitted client is still answered,
// and HandshakeTimeout frees the places of connections that send nothing.
func TestHandshakesAtTheirBoundLeaveSessionsServed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var f admissionFacts
		srv, ln, serveResult := serving(t, f.config(Config{MaxConnections: 2}, deniedAddr))
		session, err := connectFrom(t, ln, otherAddr)
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		for _, ip := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3", "203.0.113.4", "203.0.113.5"} {
			ln.dialFrom(t, ip)
		}
		synctest.Wait()
		if _, onAccept, _ := f.counts(); onAccept != 1 {
			t.Errorf("%d connections closed on accept, want 1: four places for handshakes", onAccept)
		}

		ctx := context.Background()
		req, err := wire.EncodeSetupCommRequest(1, 1, 1, 480)
		if err != nil {
			t.Fatal(err)
		}
		if err := session.WriteTSDU(ctx, req); err != nil {
			t.Fatalf("the admitted client's request: %v", err)
		}
		if _, err := session.ReadTSDU(ctx); err != nil {
			t.Errorf("the admitted client is not answered while the handshakes are at their bound: %v", err)
		}

		time.Sleep(DefaultHandshake)
		synctest.Wait()
		if _, err := connectFrom(t, ln, "203.0.113.6"); err != nil {
			t.Errorf("a client after HandshakeTimeout: %v", err)
		}

		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// C11. Close while the handshake places are taken by connections that send
// nothing, an Admit waits for its context and a client is admitted: Close
// returns with no time passed on the bubble's clock, and every place, every
// session and every connection goroutine is released.
func TestCloseReleasesHandshakesAndSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		deciding := make(chan struct{})
		var once sync.Once
		srv, ln, serveResult := serving(t, Config{MaxConnections: 4, Admit: func(ctx context.Context, p Peer) error {
			if sourceOf(p.Remote) == deniedAddr {
				once.Do(func() { close(deciding) })
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}})
		if _, err := connectFrom(t, ln, otherAddr); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		go func() { _, _ = connectFrom(t, ln, deniedAddr) }()
		<-deciding
		for _, ip := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
			ln.dialFrom(t, ip)
		}
		synctest.Wait()

		start := time.Now()
		if err := srv.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("Close returned after %v, want at once", elapsed)
		}
		requireClosed(t, srv, serveResult)
	})
}

// sourceOf counts an IPv4 peer by its address, an IPv6 peer by its /64
// and any other address by its host, or as a whole when it has none.
func TestSourceOf(t *testing.T) {
	for _, tc := range []struct {
		addr net.Addr
		want string
	}{
		{nil, ""},
		{&net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 102}, "192.0.2.1"},
		{&net.TCPAddr{IP: net.ParseIP("::ffff:192.0.2.1"), Port: 102}, "192.0.2.1"},
		{&net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 102}, "2001:db8::/64"},
		{&net.TCPAddr{IP: net.ParseIP("2001:db8:0:1:aaaa:bbbb:cccc:dddd"), Port: 102}, "2001:db8:0:1::/64"},
		{&net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 102, Zone: "en0"}, "fe80::/64"},
		{&net.TCPAddr{Port: 102}, "<nil>"},
		{&net.UDPAddr{IP: net.ParseIP("192.0.2.2"), Port: 102}, "192.0.2.2"},
		{&net.UDPAddr{IP: net.ParseIP("2001:db8::2"), Zone: "en0", Port: 102}, "2001:db8::/64"},
		{pipeAddr{}, "pipe"},
	} {
		if got := sourceOf(tc.addr); got != tc.want {
			t.Errorf("sourceOf(%v) = %q, want %q", tc.addr, got, tc.want)
		}
	}
}

// closingListener calls Close of its server inside Accept and then returns
// a connection, as when Close comes between Accept and the registration.
type closingListener struct {
	*pipeListener
	srv *Server
}

func (l *closingListener) Accept() (net.Conn, error) {
	_ = l.srv.Close()
	client, server := net.Pipe()
	_ = client.Close()
	return server, nil
}

// A connection accepted after Close is closed and not registered, and Serve
// returns ErrServerClosed.
func TestAConnectionAcceptedAfterCloseIsNotServed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv, err := New(Config{})
		if err != nil {
			t.Fatal(err)
		}
		ln := &closingListener{pipeListener: newPipeListener(), srv: srv}
		if err := srv.Serve(context.Background(), ln); !errors.Is(err, ErrServerClosed) {
			t.Errorf("Serve = %v, want ErrServerClosed", err)
		}
		result := make(chan error, 1)
		result <- ErrServerClosed
		requireClosed(t, srv, result)
	})
}
