// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/model"
)

// The Close of a connection the Dialer returned is application code
// (policy 1.8, requirement 1; C1): the client calls it with no lock held,
// so a Close that blocks (a TLS close_notify to a peer that does not read)
// holds only the call that closes. These tests run on real time with
// bounded waits: the failure they look for is a goroutine blocked on the
// client's mutex, which a synctest bubble does not see as blocked.

// heldCloseConn is a connection whose first Close is held on a gate.
type heldCloseConn struct {
	net.Conn
	once    sync.Once
	entered chan struct{}
	gate    chan struct{}
}

func (c *heldCloseConn) Close() error {
	held := false
	c.once.Do(func() { held = true })
	if held {
		close(c.entered)
		<-c.gate
	}
	return c.Conn.Close()
}

// heldCloseClient connects a client whose connection's first Close is
// held, through peers.
func heldCloseClient(t *testing.T, peers *pipePeers) (*Client, *heldCloseConn) {
	t.Helper()
	var conn *heldCloseConn
	c := New("plc", WithRackSlot(0, 1), WithDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		raw, err := peers.dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		conn = &heldCloseConn{Conn: raw, entered: make(chan struct{}), gate: make(chan struct{})}
		return conn, nil
	}))
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	return c, conn
}

// returnsWithin runs f in a goroutine and reports whether it returned
// within d.
func returnsWithin(d time.Duration, f func()) bool {
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// requireUnlockedWhileClosing checks that the client's other methods are
// not blocked while its connection's Close is held; with op, that an
// operation is not either (it finds no session), which holds when the
// Close is not run by a call in its turn.
func requireUnlockedWhileClosing(t *testing.T, c *Client, op bool) {
	t.Helper()
	if !returnsWithin(2*time.Second, func() { _ = c.ConnectionInfo() }) {
		t.Error("ConnectionInfo is blocked while the connection's Close is held: the client holds its lock across it")
	}
	if !returnsWithin(2*time.Second, func() { _ = c.PDUSize() }) {
		t.Error("PDUSize is blocked while the connection's Close is held")
	}
	if !op {
		return
	}
	if !returnsWithin(2*time.Second, func() {
		if res, _ := c.ReadArea(context.Background(), model.Address{Area: model.AreaDB, DBNumber: 1, Size: 1}); !errors.Is(res.Err(), ErrNotConnected) {
			t.Errorf("ReadArea while closing: %v, want ErrNotConnected", res.Err())
		}
	}) {
		t.Error("an operation is blocked while the connection's Close is held")
	}
}

// C1. Client.Close calls the connection's Close with no lock held: while
// it is held, the client's other methods return (an operation finds no
// session), and so does a second Close.
func TestAHeldConnectionCloseHoldsOnlyClose(t *testing.T) {
	peers := &pipePeers{}
	t.Cleanup(peers.wait)
	c, conn := heldCloseClient(t, peers)
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	<-conn.entered
	requireUnlockedWhileClosing(t, c, true)
	if !returnsWithin(2*time.Second, func() {
		if err := c.Close(); err != nil {
			t.Errorf("a second Close: %v", err)
		}
	}) {
		t.Error("a second Close is blocked while the first one's connection Close is held")
	}
	close(conn.gate)
	if err := <-closed; err != nil {
		t.Errorf("Close: %v", err)
	}
}

// C1. A call that ends its session (its context ended after the request was
// sent) closes the connection with no lock held: while that Close is held,
// the client's other methods and Close return. (Another operation waits for
// its turn behind the call that closes, as every call does.)
func TestAHeldConnectionCloseAfterACancelledCall(t *testing.T) {
	arrived, stop := make(chan struct{}, 1), make(chan struct{})
	peers := &pipePeers{op: func(uint16, []byte) []byte {
		arrived <- struct{}{}
		<-stop
		return nil
	}}
	t.Cleanup(func() { close(stop); peers.wait() })
	c, conn := heldCloseClient(t, peers)
	ctx, cancel := context.WithCancel(context.Background())
	read := make(chan error, 1)
	go func() {
		res, _ := c.ReadArea(ctx, model.Address{Area: model.AreaDB, DBNumber: 1, Size: 1})
		read <- res.Err()
	}()
	<-arrived
	cancel()
	<-conn.entered
	requireUnlockedWhileClosing(t, c, false)
	if !returnsWithin(2*time.Second, func() { _ = c.Close() }) {
		t.Error("Close is blocked while the connection's Close is held")
	}
	close(conn.gate)
	if err := <-read; !errors.Is(err, context.Canceled) {
		t.Errorf("the cancelled read: %v, want context.Canceled", err)
	}
}
