// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/model"
)

// The connection a Dialer returns runs on goroutines of its own (dialerConn)
// within a bound the client owns: a method that outlives it abandons the
// connection, which is counted (AbandonedConns) until the method returns.
// The tests run in a synctest bubble.

// stuckDialer dials pipePeers and hands out appStuckConns in mode "read":
// once stuck, Read ignores its deadline and Close until gate is closed.
type stuckDialer struct {
	peers *pipePeers
	gate  chan struct{}
	dials atomic.Int32
	mu    sync.Mutex
	last  *appStuckConn
}

func (d *stuckDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.dials.Add(1)
	raw, err := d.peers.dial(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	c := &appStuckConn{Conn: raw, mode: "read", gate: d.gate}
	d.mu.Lock()
	d.last = c
	d.mu.Unlock()
	return c, nil
}

// stick makes the connection last dialled block in Read and fails the next
// read on it at its deadline.
func (d *stuckDialer) stick(t *testing.T, c *Client) {
	t.Helper()
	d.mu.Lock()
	d.last.stuck.Store(true)
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	res, err := c.ReadArea(ctx, model.Address{Area: model.AreaDB, DBNumber: 1, Size: 1})
	if err != nil || res.Status != ReadStatusTimeout {
		t.Fatalf("read on a stuck connection: %v, %+v; want status timeout", err, res)
	}
	if d := time.Since(start); d != time.Second+dialerConnGrace {
		t.Errorf("the read returned after %v, want its deadline plus %v", d, dialerConnGrace)
	}
}

// C6. Abandoned connections are counted until their method returns; with
// two of them, Connect dials no further connection and returns an error that
// matches ErrCloseInProgress. Once they return, Connect dials again.
func TestC6AbandonedConnectionsAreCountedAndBounded(t *testing.T) {
	bubble(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open)
		peers := &pipePeers{op: answerReadsAndSZL}
		t.Cleanup(peers.wait)
		d := &stuckDialer{peers: peers, gate: gate}
		c := New("plc", WithRackSlot(0, 1), WithDialer(d.dial), WithTimeout(time.Second))
		t.Cleanup(func() { _ = c.Close() })
		for want := 1; want <= maxAbandonedConns; want++ {
			if err := c.Connect(context.Background()); err != nil {
				t.Fatalf("Connect %d: %v", want, err)
			}
			d.stick(t, c)
			synctest.Wait()
			if got := c.AbandonedConns(); got != want {
				t.Fatalf("AbandonedConns = %d, want %d", got, want)
			}
		}
		if err := c.Connect(context.Background()); !errors.Is(err, ErrCloseInProgress) {
			t.Errorf("Connect with %d abandoned connections = %v, want ErrCloseInProgress", maxAbandonedConns, err)
		}
		if n := d.dials.Load(); n != maxAbandonedConns {
			t.Errorf("%d dials, want %d: no dial past the bound", n, maxAbandonedConns)
		}
		open()
		synctest.Wait()
		if got := c.AbandonedConns(); got != 0 {
			t.Errorf("AbandonedConns = %d once the methods returned, want 0", got)
		}
		if err := c.Connect(context.Background()); err != nil {
			t.Errorf("Connect once the methods returned: %v", err)
		}
	})
}

// appTransportError is an error type of the application's transport.
type appTransportError struct{ code int }

func (e *appTransportError) Error() string { return "transport refused" }

// C1. An error a Dialer's connection returned reaches the caller with its
// message, and errors.As reaches the application's error once the call has
// returned.
func TestC1TheConnectionsErrorReachesTheCaller(t *testing.T) {
	bubble(t, func(t *testing.T) {
		peers := &pipePeers{op: answerReadsAndSZL}
		t.Cleanup(peers.wait)
		var conn *failingReadConn
		dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
			raw, err := peers.dial(ctx, network, addr)
			conn = &failingReadConn{Conn: raw}
			return conn, err
		}
		c := New("plc", WithRackSlot(0, 1), WithDialer(dial))
		if err := c.Connect(context.Background()); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		t.Cleanup(func() { _ = c.Close() })
		conn.fail.Store(true)
		res, err := c.ReadArea(context.Background(), model.Address{Area: model.AreaDB, DBNumber: 1, Size: 1})
		if err != nil {
			t.Fatal(err)
		}
		var app *appTransportError
		if !errors.As(res.Err(), &app) || app.code != 7 {
			t.Errorf("read error %v does not reach the application's error", res.Err())
		}
	})
}

// failingReadConn fails every Read with an *appTransportError once fail is
// set.
type failingReadConn struct {
	net.Conn
	fail atomic.Bool
}

func (c *failingReadConn) Read(b []byte) (int, error) {
	if c.fail.Load() {
		return 0, &appTransportError{code: 7}
	}
	return c.Conn.Read(b)
}

// netTestError is a net.Error.
type netTestError struct{ timeout, temporary bool }

func (e netTestError) Error() string   { return "net test error" }
func (e netTestError) Timeout() bool   { return e.timeout }
func (e netTestError) Temporary() bool { return e.temporary }

// The classification answers from what the error matched, and reaches the
// application's error only once it is open.
func TestTransportErrorClassification(t *testing.T) {
	if classify(nil) != nil {
		t.Error("classify(nil) is not nil")
	}
	app := netTestError{timeout: true, temporary: true}
	err := classify(fmtWrap(app, io.ErrUnexpectedEOF))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() || !ne.(interface{ Temporary() bool }).Temporary() {
		t.Errorf("classified %v: not a timeout net.Error", err)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		t.Errorf("classified %v: matches io.ErrUnexpectedEOF %v, io.EOF %v", err, errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF))
	}
	var target netTestError
	if errors.As(err, &target) {
		t.Error("an error that is not open reaches the application's error")
	}
	err.(*transportError).open.Store(true)
	if !errors.As(err, &target) || target != app {
		t.Error("an open error does not reach the application's error")
	}
	abandoned := &abandonedIOError{name: connOpNames[opRead]}
	if !abandoned.Timeout() || abandoned.Temporary() || !errors.Is(abandoned, os.ErrDeadlineExceeded) {
		t.Errorf("%v: want a timeout that matches os.ErrDeadlineExceeded", abandoned)
	}
}

// fmtWrap joins a and b.
func fmtWrap(a, b error) error { return errors.Join(a, b) }

// gatedCtlConn is a connection whose SetReadDeadline blocks on gate when
// holdRead is set, and SetWriteDeadline when holdWrite is.
type gatedCtlConn struct {
	net.Conn
	gate                chan struct{}
	holdRead, holdWrite atomic.Bool
}

func (c *gatedCtlConn) SetReadDeadline(t time.Time) error {
	if c.holdRead.Load() {
		<-c.gate
	}
	return c.Conn.SetReadDeadline(t)
}

func (c *gatedCtlConn) SetWriteDeadline(t time.Time) error {
	if c.holdWrite.Load() {
		<-c.gate
	}
	return c.Conn.SetWriteDeadline(t)
}

// The deadline and address methods: one called while another runs runs on
// a goroutine of its own; each is waited for at most the bound of
// WithTimeout plus dialerConnGrace, then the connection is abandoned and
// counted until they return. Close then returns at once, once.
func TestC1TheConnectionsOtherMethodsAreBounded(t *testing.T) {
	bubble(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open)
		a, b := net.Pipe()
		t.Cleanup(func() { _ = b.Close() })
		c := New("plc", WithTimeout(time.Second))
		raw := &gatedCtlConn{Conn: a, gate: gate}
		d := newDialerConn(raw, c)
		if got, want := d.LocalAddr(), a.LocalAddr(); got != want {
			t.Errorf("LocalAddr = %v, want %v", got, want)
		}
		if got, want := d.RemoteAddr(), a.RemoteAddr(); got != want {
			t.Errorf("RemoteAddr = %v, want %v", got, want)
		}
		if err := d.SetWriteDeadline(time.Time{}); err != nil {
			t.Errorf("SetWriteDeadline: %v", err)
		}
		raw.holdRead.Store(true)
		raw.holdWrite.Store(true)
		first := make(chan error, 1)
		go func() { first <- d.SetReadDeadline(time.Time{}) }()
		synctest.Wait()
		start := time.Now()
		err := d.SetWriteDeadline(time.Time{}) // the lane is busy: a goroutine of its own
		if took := time.Since(start); took != time.Second+dialerConnGrace || !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("SetWriteDeadline while another method runs = %v after %v, want a timeout after %v", err, took, time.Second+dialerConnGrace)
		}
		if err := <-first; !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, net.ErrClosed) {
			t.Errorf("the method that was running = %v, want a timeout or closed", err)
		}
		if n := c.AbandonedConns(); n != 1 {
			t.Errorf("AbandonedConns = %d, want 1", n)
		}
		if _, err := d.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
			t.Errorf("Read after the connection was abandoned = %v, want net.ErrClosed at once", err)
		}
		if err := d.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if err := d.Close(); err != nil {
			t.Errorf("second Close: %v", err)
		}
		open()
		synctest.Wait()
		if n := c.AbandonedConns(); n != 0 {
			t.Errorf("AbandonedConns = %d once the methods returned, want 0", n)
		}
		gate2 := make(chan struct{})
		a2, b2 := net.Pipe()
		t.Cleanup(func() { _ = b2.Close() })
		raw2 := &gatedCtlConn{Conn: a2, gate: gate2}
		raw2.holdRead.Store(true)
		d2 := newDialerConn(raw2, c)
		done := make(chan error, 1)
		go func() { done <- d2.SetReadDeadline(time.Time{}) }()
		synctest.Wait()
		if err := d2.SetWriteDeadline(time.Time{}); err != nil {
			t.Errorf("SetWriteDeadline beside another call: %v", err)
		}
		close(gate2)
		if err := <-done; err != nil {
			t.Errorf("SetReadDeadline: %v", err)
		}
		_ = d2.Close()
	})
}

// blockingValue is a panic value whose String and Error block on gate.
type blockingValue struct{ gate chan struct{} }

func (v blockingValue) String() string { <-v.gate; return "blocked" }
func (v blockingValue) Error() string  { <-v.gate; return "blocked" }

// C10. A Dialer, or a method of its connection, that panics with a value of
// the application's type: the client renders it without calling its
// methods, and Connect returns at once. v0.25.0 formatted it with %v.
func TestC10APanicValueOfTheDialerIsNotFormatted(t *testing.T) {
	for _, where := range []string{"Dialer", "connection"} {
		t.Run(where, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				gate := make(chan struct{})
				open := sync.OnceFunc(func() { close(gate) })
				t.Cleanup(open)
				peers := &pipePeers{}
				t.Cleanup(peers.wait)
				dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
					if where == "Dialer" {
						panic(blockingValue{gate})
					}
					raw, err := peers.dial(ctx, network, addr)
					return panickingWriteConn{Conn: raw, value: blockingValue{gate}}, err
				}
				c := New("plc", WithRackSlot(0, 1), WithDialer(dial))
				ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
				start := time.Now()
				err := c.Connect(ctx)
				if took := time.Since(start); err == nil || took != 0 {
					t.Errorf("Connect = %v after %v, want the panic at once", err, took)
				}
				open()
				waitConnectIdle(t, c)
			})
		})
	}
}

// panickingWriteConn panics with value in Write.
type panickingWriteConn struct {
	net.Conn
	value any
}

func (c panickingWriteConn) Write([]byte) (int, error) { panic(c.value) }

// A Close that returned while closeConn stopped waiting for it is not
// counted as abandoned: the bound and the return can be ready at once.
func TestAnAbandonedCloseThatAlreadyReturnedIsNotCounted(t *testing.T) {
	c := New("192.0.2.1")
	c.abandonClose(&pendingClose{started: true, returned: true})
	if n := c.AbandonedCloses(); n != 0 {
		t.Errorf("AbandonedCloses = %d after a Close that returned, want 0", n)
	}
}
