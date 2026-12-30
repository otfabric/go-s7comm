// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/otfabric/go-cotp"
)

// tsduConn is the stream under TLS: S7commPlus carries TLS records as the
// data of COTP, with TPKT and COTP in the clear around them.
//
// It serves crypto/tls and no one else: a deadline applies to the operations
// that start after it was set, and Read has one caller at a time.
type tsduConn struct {
	conn *cotp.Conn
	unit int    // the most octets in one TSDU, so that each takes one TPDU
	rest []byte // received and not read yet

	received bool // something was, since the caller of Read last cleared this

	mu          sync.Mutex
	read, write time.Time // deadlines
}

func newTSDUConn(conn *cotp.Conn) *tsduConn {
	return &tsduConn{conn: conn, unit: conn.Negotiated().MaxTPDULength - dtHeaderSize}
}

func withDeadline(t time.Time) (context.Context, context.CancelFunc) {
	if t.IsZero() {
		return context.Background(), func() {}
	}
	return context.WithDeadline(context.Background(), t)
}

func (c *tsduConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(c.rest) == 0 {
		c.mu.Lock()
		ctx, cancel := withDeadline(c.read)
		c.mu.Unlock()
		var err error
		c.rest, err = c.conn.ReadTSDU(ctx)
		cancel()
		if err != nil {
			return 0, err
		}
		c.received = true
	}
	n := copy(p, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

func (c *tsduConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	ctx, cancel := withDeadline(c.write)
	c.mu.Unlock()
	defer cancel()
	for sent := 0; sent < len(p); {
		n := min(c.unit, len(p)-sent)
		if err := c.conn.WriteTSDU(ctx, p[sent:sent+n]); err != nil {
			return sent, err
		}
		sent += n
	}
	return len(p), nil
}

// Close ends the connection. go-cotp reports every close as an error.
func (c *tsduConn) Close() error {
	_ = c.conn.Close()
	return nil
}

func (c *tsduConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *tsduConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

func (c *tsduConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read, c.write = t, t
	return nil
}

func (c *tsduConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read = t
	return nil
}

func (c *tsduConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.write = t
	return nil
}
