// SPDX-License-Identifier: MIT

package server

import (
	"errors"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The connections a listener hands to Serve are the application's: Serve
// calls none of their methods. A listener may read a connection's address
// from the peer (a PROXY header, in RemoteAddr), or a connection may flush
// to the peer on Close; a peer that sends or reads nothing then holds only
// its own connection, counted, for at most HandshakeTimeout. The tests run
// in a synctest bubble over in-memory pipes.

// headerTimeout is how long headerConn waits for its header.
const headerTimeout = 10 * time.Second

// headerConn is the server end of a connection whose RemoteAddr reads the
// line "PROXY <ip>\n" from the peer on first use, for at most
// headerTimeout, and returns that address; without it, the pipe's.
type headerConn struct {
	net.Conn
	once   sync.Once
	remote net.Addr
}

func (c *headerConn) RemoteAddr() net.Addr {
	c.once.Do(func() {
		c.remote = c.Conn.RemoteAddr()
		_ = c.SetReadDeadline(time.Now().Add(headerTimeout))
		defer func() { _ = c.SetReadDeadline(time.Time{}) }()
		var line []byte
		b := make([]byte, 1)
		for {
			if _, err := c.Read(b); err != nil {
				return
			}
			if b[0] == '\n' {
				break
			}
			line = append(line, b[0])
		}
		if f := strings.Fields(string(line)); len(f) == 2 && f[0] == "PROXY" {
			c.remote = &net.TCPAddr{IP: net.ParseIP(f[1]), Port: 40000 + int(nextPort.Add(1))}
		}
	})
	return c.remote
}

// headerListener hands out headerConns.
type headerListener struct{ *pipeListener }

func (l headerListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	return &headerConn{Conn: c}, nil
}

// backlogListener is a pipe listener whose backlog keeps the connections
// in the order they arrive.
func backlogListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn, 16), closed: make(chan struct{})}
}

// connectWithHeader hands ln a new pipe, sends the header for ip and runs
// a COTP connect; the result arrives once the client is served.
func connectWithHeader(t *testing.T, ln *pipeListener, ip string) <-chan error {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	result := make(chan error, 1)
	go func() {
		ln.conns <- server
		if _, err := client.Write([]byte("PROXY " + ip + "\n")); err != nil {
			result <- err
			return
		}
		conn, err := cotpConnect(client)
		if err == nil {
			_ = conn.Close()
		}
		result <- err
	}()
	return result
}

// silentPipe hands ln a new pipe whose client sends nothing.
func silentPipe(t *testing.T, ln *pipeListener) net.Conn {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	ln.conns <- server
	return client
}

// servingOn starts srv on ln inside the bubble.
func servingOn(t *testing.T, cfg Config, ln net.Listener) (*Server, <-chan error) {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	result := make(chan error, 1)
	go func() { result <- srv.Serve(t.Context(), ln) }()
	return srv, result
}

// A connection whose address the listener reads from a peer that sends
// nothing: another client, whose header arrives at once, is served at
// once, and the silent one is closed at the handshake deadline, giving its
// place back, before its header timeout.
func TestAConnectionWaitingForItsAddressHoldsOnlyItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pl := newPipeListener()
		srv, serveResult := servingOn(t, Config{HandshakeTimeout: time.Second}, headerListener{pl})
		silent := silentPipe(t, pl)
		served := connectWithHeader(t, pl, "192.0.2.2")
		synctest.Wait()
		select {
		case err := <-served:
			if err != nil {
				t.Fatalf("the client that sent its header: %v", err)
			}
		default:
			t.Fatal("a client that sent its header is not served while another sends nothing")
		}
		if pending, _ := handshakeCounts(srv); pending != 1 {
			t.Errorf("%d connections in their handshake, want the silent one", pending)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if pending, _ := handshakeCounts(srv); pending != 0 {
			t.Errorf("%d connections in their handshake after the deadline, want 0", pending)
		}
		if _, err := silent.Read(make([]byte, 1)); err == nil {
			t.Error("the silent connection is open after the handshake deadline")
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// Connections waiting for their address do not add up: behind six of
// them, a client whose header arrives at once is served at once.
func TestConnectionsWaitingForTheirAddressDoNotAddUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pl := backlogListener()
		srv, serveResult := servingOn(t, Config{}, headerListener{pl})
		for range 6 {
			silentPipe(t, pl)
		}
		start := time.Now()
		if err := <-connectWithHeader(t, pl, "192.0.2.2"); err != nil {
			t.Fatalf("client: %v", err)
		}
		if took := time.Since(start); took != 0 {
			t.Errorf("served after %v, want at once", took)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// flushConn flushes a record to the peer on Close and blocks until the
// peer reads it. It ignores deadlines.
type flushConn struct{ net.Conn }

func (flushConn) SetDeadline(time.Time) error { return nil }

func (c flushConn) Close() error {
	_, _ = c.Write([]byte{0})
	return c.Conn.Close()
}

// flushListener hands out the connections from flushIP as flushConns.
type flushListener struct{ *pipeListener }

const flushIP = "203.0.113.9"

func (l flushListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	if a, ok := c.(addrConn); ok && a.remote.(*net.TCPAddr).IP.String() == flushIP {
		return flushConn{a}, nil
	}
	return c, nil
}

// fillPlaces takes the four places of the handshakes with silent clients
// of 198.51.100.1.
func fillPlaces(t *testing.T, pl *pipeListener) {
	t.Helper()
	for range 4 {
		pl.dialFrom(t, "198.51.100.1")
	}
	synctest.Wait()
}

// placesConfig has four places for handshakes, all for one source.
var placesConfig = Config{MaxConnections: 4, MaxHandshakesPerSource: 4, HandshakeTimeout: time.Second}

// A connection refused at the bound of the handshakes whose Close blocks
// on its peer: it is closed apart, counted by AbandonedCallbacks after
// Close, and a client is served once the places are free.
func TestARefusedConnectionIsClosedApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pl := newPipeListener()
		srv, serveResult := servingOn(t, placesConfig, flushListener{pl})
		fillPlaces(t, pl)
		refused := pl.dialFrom(t, flushIP)
		synctest.Wait()
		time.Sleep(placesConfig.HandshakeTimeout)
		synctest.Wait()
		result := make(chan error, 1)
		go func() {
			_, err := connectFrom(t, pl, "192.0.2.2")
			result <- err
		}()
		synctest.Wait()
		select {
		case err := <-result:
			if err != nil {
				t.Errorf("client: %v", err)
			}
		default:
			t.Fatal("a client is not served once the places are free, with a refused connection's Close held")
		}
		if n := srv.HandshakeRefusals(); n != 0 {
			t.Errorf("HandshakeRefusals = %d while the refused connection's Close runs, want 0", n)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
		if n := srv.AbandonedCallbacks(); n != 1 {
			t.Errorf("AbandonedCallbacks = %d with the refused connection's Close held, want 1", n)
		}
		_, _ = refused.Read(make([]byte, 1))
		synctest.Wait()
		if n := srv.AbandonedCallbacks(); n != 0 {
			t.Errorf("AbandonedCallbacks = %d once that Close returned, want 0", n)
		}
		if n := srv.HandshakeRefusals(); n != 1 {
			t.Errorf("HandshakeRefusals = %d, want 1", n)
		}
	})
}

// With the places and as many refusals being closed taken, Serve refuses
// the next connections at once, without waiting: each is closed, and
// counted, once a refusal being closed has ended.
func TestServeRefusesAtOnceWhileRefusalsAreClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pl := newPipeListener()
		srv, serveResult := servingOn(t, placesConfig, flushListener{pl})
		fillPlaces(t, pl)
		var held []net.Conn
		for range 4 {
			held = append(held, pl.dialFrom(t, flushIP))
		}
		synctest.Wait()
		// pipeListener hands a connection over only when Serve accepts it:
		// both are accepted although nothing was given back.
		accepted := make(chan net.Conn, 2)
		go func() {
			for _, ip := range []string{"192.0.2.2", "192.0.2.3"} {
				accepted <- pl.dialFrom(t, ip)
			}
		}()
		synctest.Wait()
		if n := len(accepted); n != 2 {
			t.Fatalf("Serve accepted %d of 2 connections while the refusals were being closed, want both at once", n)
		}
		queued := []net.Conn{<-accepted, <-accepted}
		if n := srv.HandshakeRefusals(); n != 0 {
			t.Errorf("HandshakeRefusals = %d before a Close returned, want 0", n)
		}
		for i, c := range queued {
			_, _ = held[i].Read(make([]byte, 1)) // a refusal being closed ends
			synctest.Wait()
			if _, err := c.Read(make([]byte, 1)); err == nil {
				t.Errorf("queued connection %d is open once a refusal ended", i)
			}
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
		for _, c := range held[2:] {
			_, _ = c.Read(make([]byte, 1))
		}
		synctest.Wait()
		if n := srv.HandshakeRefusals(); n != 6 {
			t.Errorf("HandshakeRefusals = %d, want 6", n)
		}
		if n := srv.AbandonedCallbacks(); n != 0 {
			t.Errorf("AbandonedCallbacks = %d, want 0", n)
		}
	})
}

// Close with refused connections queued: they are closed, and counted.
func TestCloseClosesTheQueuedRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pl := newPipeListener()
		srv, serveResult := servingOn(t, Config{MaxConnections: 4, MaxHandshakesPerSource: 4}, flushListener{pl})
		fillPlaces(t, pl)
		var held []net.Conn
		for range 4 {
			held = append(held, pl.dialFrom(t, flushIP))
		}
		synctest.Wait()
		queued := pl.dialFrom(t, "192.0.2.2")
		synctest.Wait()
		if n := srv.AbandonedCallbacks(); n != 0 {
			t.Errorf("AbandonedCallbacks before Close = %d, want 0", n)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
		if _, err := queued.Read(make([]byte, 1)); err == nil {
			t.Error("the queued refusal is open after Close")
		}
		if n := srv.AbandonedCallbacks(); n != 4 {
			t.Errorf("AbandonedCallbacks = %d with 4 refusals' Close held, want 4", n)
		}
		for _, c := range held {
			_, _ = c.Read(make([]byte, 1))
		}
		synctest.Wait()
		if n := srv.HandshakeRefusals(); n != 5 {
			t.Errorf("HandshakeRefusals = %d, want 5", n)
		}
	})
}

// failing ends the calling goroutine with a panic or runtime.Goexit.
func failing(exit bool) {
	if exit {
		runtime.Goexit()
	}
	panic("application transport")
}

var failModes = []struct {
	name string
	exit bool
}{{"panic", false}, {"Goexit", true}}

// failIP is the client whose transport fails.
const failIP = "203.0.113.7"

// failingConn is the server end of a pipe from failIP whose RemoteAddr, or
// Close, panics or calls runtime.Goexit.
type failingConn struct {
	addrConn
	exit, addr bool
}

func (c failingConn) RemoteAddr() net.Addr {
	if c.addr {
		failing(c.exit)
	}
	return c.addrConn.RemoteAddr()
}

func (c failingConn) Close() error {
	_ = c.addrConn.Close()
	if !c.addr {
		failing(c.exit)
	}
	return nil
}

// failingListener hands out the connections from failIP as failingConns.
type failingListener struct {
	*pipeListener
	exit, addr bool
}

func (l failingListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	if a, ok := c.(addrConn); ok && a.remote.(*net.TCPAddr).IP.String() == failIP {
		return failingConn{addrConn: a, exit: l.exit, addr: l.addr}, nil
	}
	return c, nil
}

// eventLog records the connection events.
type eventLog struct {
	mu     sync.Mutex
	events []ConnectionEvent
}

func (e *eventLog) record(ev ConnectionEvent) {
	e.mu.Lock()
	e.events = append(e.events, ev)
	e.mu.Unlock()
}

func (e *eventLog) refused() []ConnectionEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []ConnectionEvent
	for _, ev := range e.events {
		if ev.State == ConnRefused {
			out = append(out, ev)
		}
	}
	return out
}

// requireServes checks that a client from another address is served.
func requireServes(t *testing.T, pl *pipeListener) {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		_, err := connectFrom(t, pl, "192.0.2.2")
		result <- err
	}()
	synctest.Wait()
	select {
	case err := <-result:
		if err != nil {
			t.Errorf("the next client: %v", err)
		}
	default:
		t.Fatal("the next client is not served")
	}
}

// A RemoteAddr that panics or ends its goroutine ends that connection
// only: it is refused and reported, and Serve goes on accepting.
func TestAFailingRemoteAddr(t *testing.T) {
	for _, mode := range failModes {
		t.Run(mode.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log eventLog
				pl := newPipeListener()
				srv, serveResult := servingOn(t, Config{OnConnection: log.record}, failingListener{pl, mode.exit, true})
				_, err := connectFrom(t, pl, failIP)
				synctest.Wait()
				if err == nil {
					t.Error("the connection whose RemoteAddr failed was served")
				}
				refused := log.refused()
				want := errAddressFailed
				if mode.exit {
					want = ErrCallbackExited
				}
				if len(refused) != 1 || !errors.Is(refused[0].Err, want) {
					t.Errorf("refusals %+v, want one with %v", refused, want)
				}
				requireServes(t, pl)
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// A refused connection whose Close panics or ends its goroutine: the
// refusal is counted and Serve goes on accepting.
func TestAFailingCloseOfARefusedConnection(t *testing.T) {
	for _, mode := range failModes {
		t.Run(mode.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pl := newPipeListener()
				srv, serveResult := servingOn(t, placesConfig, failingListener{pl, mode.exit, false})
				fillPlaces(t, pl)
				pl.dialFrom(t, failIP)
				synctest.Wait()
				if n := srv.HandshakeRefusals(); n != 1 {
					t.Errorf("HandshakeRefusals = %d, want 1", n)
				}
				time.Sleep(placesConfig.HandshakeTimeout)
				synctest.Wait()
				requireServes(t, pl)
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
				if n := srv.AbandonedCallbacks(); n != 0 {
					t.Errorf("AbandonedCallbacks = %d, want 0", n)
				}
			})
		})
	}
}

// A connection whose Close panics or ends its goroutine, closed at the
// handshake deadline, or by its goroutine once the client left: the
// connection ends, and Serve goes on accepting.
func TestAFailingCloseOfAConnection(t *testing.T) {
	for _, mode := range failModes {
		t.Run(mode.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log eventLog
				pl := newPipeListener()
				cfg := Config{HandshakeTimeout: time.Second, OnConnection: log.record}
				srv, serveResult := servingOn(t, cfg, failingListener{pl, mode.exit, false})
				pl.dialFrom(t, failIP) // silent: closed at the deadline
				time.Sleep(cfg.HandshakeTimeout)
				synctest.Wait()
				if pending, _ := handshakeCounts(srv); pending != 0 {
					t.Errorf("%d connections in their handshake after the deadline, want 0", pending)
				}
				conn, err := connectFrom(t, pl, failIP) // served, then leaves
				if err != nil {
					t.Fatalf("connect: %v", err)
				}
				_ = conn.Close()
				synctest.Wait()
				srv.mu.Lock()
				open := len(srv.conns)
				srv.mu.Unlock()
				if open != 0 {
					t.Errorf("%d connections registered after both ended, want 0", open)
				}
				requireServes(t, pl)
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}
