// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The connection a Dialer returns is the application's code: its methods,
// and the methods of the errors they return, may block, panic or end their
// goroutine. An operation of the client holds the client's turn while it
// reads and writes its connection, so the client wraps that connection
// (dialerConn): every method runs on a goroutine of the connection's own,
// and the caller waits for it within a bound the client owns. The errors
// the methods return are classified there too (transportError), so that
// nothing the client does while it holds the turn calls their methods.

// dialerConnGrace is how long after its bound a method of a Dialer's
// connection may still return before the client abandons the connection:
// a connection that honours its deadlines returns its own timeout first.
const dialerConnGrace = 100 * time.Millisecond

// maxAbandonedConns is the number of abandoned Dialer connections (a method
// still running) at which Connect dials no further one.
const maxAbandonedConns = 2

// errDialerConnClosed is the error of a method of a Dialer's connection that
// the client has closed or abandoned.
var errDialerConnClosed = fmt.Errorf("s7 client: the Dialer's connection is closed: %w", net.ErrClosed)

// abandonedIOError is the error of a method of a Dialer's connection that
// did not return within its bound. It is a timeout (net.Error, and errors.Is
// os.ErrDeadlineExceeded).
type abandonedIOError struct{ name string }

func (e *abandonedIOError) Error() string {
	return fmt.Sprintf("s7 client: %s did not return within %v of its bound: the connection is abandoned", e.name, dialerConnGrace)
}

func (e *abandonedIOError) Timeout() bool   { return true }
func (e *abandonedIOError) Temporary() bool { return false }
func (e *abandonedIOError) Unwrap() error   { return os.ErrDeadlineExceeded }

// errorTargets are the sentinels the client and go-cotp match the errors of
// a connection against while an operation holds the turn.
var errorTargets = [...]error{
	io.EOF,
	io.ErrUnexpectedEOF,
	io.ErrClosedPipe,
	net.ErrClosed,
	os.ErrDeadlineExceeded,
	context.Canceled,
	context.DeadlineExceeded,
	syscall.ETIMEDOUT,
	syscall.ECONNRESET,
	syscall.ECONNABORTED,
	syscall.EPIPE,
}

// transportError is an error a method of a Dialer's connection returned,
// classified on the connection's goroutine: its message, whether it is a
// timeout (a net.Error whose Timeout reports true), and which of
// errorTargets it matches. It answers from that classification. It unwraps
// to the application's error only once it is open: when the operation that
// got it has given the turn back (Client.endCall), or the Connect attempt
// that got it has ended; from then on errors.Is and errors.As reach the
// application's error as before.
type transportError struct {
	err                error
	msg                string
	timeout, temporary bool
	is                 uint32 // bit i: err matches errorTargets[i]
	open               atomic.Bool
}

// classify returns err classified, or nil. It calls the methods of err: it
// runs on the connection's goroutine, as application code.
func classify(err error) error {
	if err == nil {
		return nil
	}
	e := &transportError{err: err, msg: err.Error()}
	for i, t := range errorTargets {
		if errors.Is(err, t) {
			e.is |= 1 << i
		}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		e.timeout = ne.Timeout()
		// Temporary, which net.Error still declares, through an interface
		// of its own: it is deprecated, but a caller may still ask it.
		e.temporary = ne.(interface{ Temporary() bool }).Temporary()
	}
	return e
}

func (e *transportError) Error() string   { return e.msg }
func (e *transportError) Timeout() bool   { return e.timeout }
func (e *transportError) Temporary() bool { return e.temporary }

// Is reports whether the application's error matched target, for the
// sentinels in errorTargets; for the others false, and errors.Is goes on to
// the application's error once the error is open.
func (e *transportError) Is(target error) bool {
	for i, t := range errorTargets {
		if t == target {
			return e.is&(1<<i) != 0
		}
	}
	return false
}

// Unwrap returns the application's error once the error is open, nil
// before.
func (e *transportError) Unwrap() error {
	if e.open.Load() {
		return e.err
	}
	return nil
}

// connOpKind is a method of a Dialer's connection.
type connOpKind uint8

const (
	opRead connOpKind = iota
	opWrite
	opSetDeadline
	opSetReadDeadline
	opSetWriteDeadline
	opLocalAddr
	opRemoteAddr
	opClose
)

var connOpNames = [...]string{
	opRead:             "net.Conn.Read (Dialer)",
	opWrite:            "net.Conn.Write (Dialer)",
	opSetDeadline:      "net.Conn.SetDeadline (Dialer)",
	opSetReadDeadline:  "net.Conn.SetReadDeadline (Dialer)",
	opSetWriteDeadline: "net.Conn.SetWriteDeadline (Dialer)",
	opLocalAddr:        "net.Conn.LocalAddr (Dialer)",
	opRemoteAddr:       "net.Conn.RemoteAddr (Dialer)",
	opClose:            "net.Conn.Close (Dialer)",
}

// connOp is a call of a method; connResult what it returned.
type connOp struct {
	kind connOpKind
	b    []byte
	t    time.Time
}

type connResult struct {
	n    int
	err  error
	addr net.Addr
}

// dialerConn is a connection a Dialer returned. Read, Write and the
// deadline and address methods run on goroutines of the connection's own:
// one for Read, one for Write, one for the others. The caller waits for
// Read and Write until the deadline last set for them (go-cotp sets it from
// the operation's context) or, with none, the bound of WithTimeout from the
// call, and for the others the bound of WithTimeout from the call; plus
// dialerConnGrace. A method that has not returned by then abandons the
// connection: the call fails with a timeout, every later call fails at
// once, and the connection is counted in Client.AbandonedConns until its
// goroutines have left the application's code. Close runs the connection's
// Close on the calling goroutine (closeConn runs it on one of its own) once
// it has woken every caller that waits.
type dialerConn struct {
	conn net.Conn
	c    *Client

	mu sync.Mutex
	// r, w and ctl are the lanes of Read, Write and the other methods.
	r, w, ctl connLane
	// closed: Close was called, or the connection was abandoned; every
	// method fails at once. closing: Close was called.
	closed, closing bool
	// abandoned: a method outlived its bound, or Close was called while
	// one ran; running counts the goroutines of the connection in the
	// application's code.
	abandoned bool
	running   int
	// installed: the connection is a session's; its errors are opened by
	// the operations (Client.endCall). Before, they are in errs, opened when
	// the Connect attempt ends (openErrors).
	installed bool
	errs      []*transportError
}

// connLane is a goroutine of a dialerConn and what its callers share.
type connLane struct {
	// serial makes the calls of the lane one after the other.
	serial sync.Mutex
	// op hands a call to the lane's goroutine, res its result back (one
	// place: the goroutine never waits for the caller).
	op  chan connOp
	res chan connResult
	// deadline is the last one set for the lane (Read and Write); wake tells
	// the caller waiting for a call that it changed, or that the connection
	// was closed.
	deadline time.Time
	wake     chan struct{}
	busy     bool
}

func newDialerConn(conn net.Conn, c *Client) *dialerConn {
	return &dialerConn{conn: conn, c: c}
}

func (d *dialerConn) Read(b []byte) (int, error) {
	r := d.do(&d.r, connOp{kind: opRead, b: b})
	return r.n, r.err
}

func (d *dialerConn) Write(b []byte) (int, error) {
	r := d.do(&d.w, connOp{kind: opWrite, b: b})
	return r.n, r.err
}

func (d *dialerConn) LocalAddr() net.Addr {
	return d.do(&d.ctl, connOp{kind: opLocalAddr}).addr
}

func (d *dialerConn) RemoteAddr() net.Addr {
	return d.do(&d.ctl, connOp{kind: opRemoteAddr}).addr
}

// SetDeadline and the two others record t as the bound of the lanes they
// set and wake a call waiting in them before they call the connection's
// own method: the bound holds even if that method does not return.
func (d *dialerConn) SetDeadline(t time.Time) error {
	d.setDeadline(t, true, true)
	return d.do(&d.ctl, connOp{kind: opSetDeadline, t: t}).err
}

func (d *dialerConn) SetReadDeadline(t time.Time) error {
	d.setDeadline(t, true, false)
	return d.do(&d.ctl, connOp{kind: opSetReadDeadline, t: t}).err
}

func (d *dialerConn) SetWriteDeadline(t time.Time) error {
	d.setDeadline(t, false, true)
	return d.do(&d.ctl, connOp{kind: opSetWriteDeadline, t: t}).err
}

func (d *dialerConn) setDeadline(t time.Time, read, write bool) {
	d.mu.Lock()
	if read {
		d.r.deadline = t
		d.r.notify()
	}
	if write {
		d.w.deadline = t
		d.w.notify()
	}
	d.mu.Unlock()
}

// notify wakes the call waiting in l, if there is one. d.mu is held.
func (l *connLane) notify() {
	// Only notify sends on l.wake, with d.mu held: a send when it is empty
	// does not block, and one wake pending is enough.
	if l.busy && len(l.wake) == 0 {
		l.wake <- struct{}{}
	}
}

// do hands op to the lane's goroutine and waits for its result within its
// bound (see dialerConn).
func (d *dialerConn) do(l *connLane, op connOp) connResult {
	ctl := l == &d.ctl
	if !ctl {
		l.serial.Lock()
		defer l.serial.Unlock()
	}
	bound := d.c.connectBound()
	start := time.Now()
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return connResult{err: errDialerConnClosed}
	}
	if ctl && l.busy {
		// The other methods may be called at the same time (go-cotp sets a
		// deadline when a context ends while the operation sets its own):
		// the call runs on a goroutine of its own rather than wait for the
		// lane.
		return d.oneShotLocked(op, start.Add(bound))
	}
	if l.op == nil {
		l.op, l.res = make(chan connOp), make(chan connResult, 1)
		l.wake = make(chan struct{}, 1)
		d.running++
		go d.work(l)
	}
	l.busy = true
	// The lane's goroutine waits for a call: the one before returned, or the
	// connection would be closed.
	l.op <- op
	limit := func() time.Time {
		if ctl || l.deadline.IsZero() {
			return start.Add(bound)
		}
		return l.deadline
	}
	deadline := limit()
	d.mu.Unlock()

	timer := time.NewTimer(max(time.Until(deadline), 0) + dialerConnGrace)
	defer timer.Stop()
	for {
		var err error
		select {
		case r := <-l.res:
			d.mu.Lock()
			l.busy = false
			d.mu.Unlock()
			return r
		case <-l.wake:
			d.mu.Lock()
			if d.closed {
				err = errDialerConnClosed
			} else {
				// A deadline already past (go-cotp's when a context ends)
				// gives the connection the grace from now.
				deadline = limit()
				timer.Reset(max(time.Until(deadline), 0) + dialerConnGrace)
			}
		case <-timer.C:
			d.mu.Lock()
			d.abandonLocked()
			err = &abandonedIOError{name: connOpNames[op.kind]}
		}
		if err != nil {
			l.busy = false
			d.mu.Unlock()
			return connResult{err: err}
		}
		d.mu.Unlock()
	}
}

// oneShotLocked runs op on a goroutine of its own and waits for it until
// deadline plus dialerConnGrace, abandoning the connection when it has not
// returned by then. d.mu is held, and released.
func (d *dialerConn) oneShotLocked(op connOp, deadline time.Time) connResult {
	done := make(chan connResult, 1)
	d.running++
	d.mu.Unlock()
	go func() {
		defer d.ended()
		r := connResult{err: exitedError(op.kind)}
		defer func() { done <- r }()
		r = d.run(op)
	}()
	t := time.NewTimer(max(time.Until(deadline), 0) + dialerConnGrace)
	defer t.Stop()
	select {
	case r := <-done:
		return r
	case <-t.C:
		d.mu.Lock()
		d.abandonLocked()
		d.mu.Unlock()
		return connResult{err: &abandonedIOError{name: connOpNames[op.kind]}}
	}
}

// work is the goroutine of a lane: it runs the calls it is handed until the
// connection is closed. A call that ends the goroutine (runtime.Goexit)
// fails with an error that says so, and the next call of the lane starts a
// new goroutine.
func (d *dialerConn) work(l *connLane) {
	op := connOp{}
	returned := false
	defer func() {
		d.mu.Lock()
		if !returned && !d.abandoned {
			l.res <- connResult{err: exitedError(op.kind)}
			if l.op != nil {
				close(l.op)
				l.op = nil
			}
		}
		d.mu.Unlock()
		d.ended()
	}()
	for op = range l.op {
		r := d.run(op)
		d.mu.Lock()
		if !d.abandoned {
			l.res <- r
		}
		d.mu.Unlock()
	}
	returned = true
}

// run calls the connection's method op names. A panic fails the call with
// an error that says so; the error the method returned is classified here,
// on the connection's goroutine.
func (d *dialerConn) run(op connOp) (r connResult) {
	defer func() {
		if p := recover(); p != nil {
			r = connResult{err: fmt.Errorf("s7 client: %s: %w", connOpNames[op.kind], scanCallbackFailure(p))}
		}
	}()
	var err error
	switch op.kind {
	case opRead:
		r.n, err = d.conn.Read(op.b)
	case opWrite:
		r.n, err = d.conn.Write(op.b)
	case opSetDeadline:
		err = d.conn.SetDeadline(op.t)
	case opSetReadDeadline:
		err = d.conn.SetReadDeadline(op.t)
	case opSetWriteDeadline:
		err = d.conn.SetWriteDeadline(op.t)
	case opLocalAddr:
		r.addr = d.conn.LocalAddr()
	default:
		r.addr = d.conn.RemoteAddr()
	}
	r.err = d.track(classify(err))
	return r
}

// track records a classified error for openErrors or Client.endCall.
func (d *dialerConn) track(err error) error {
	e, ok := err.(*transportError)
	if !ok {
		return err
	}
	d.mu.Lock()
	installed := d.installed
	if !installed {
		d.errs = append(d.errs, e)
	}
	d.mu.Unlock()
	if installed {
		d.c.trackError(e)
	}
	return err
}

// install marks the connection as a session's: from then on its errors are
// opened by the operations.
func (d *dialerConn) install() {
	d.mu.Lock()
	d.installed = true
	d.mu.Unlock()
}

// openErrors opens the errors the connection returned before it was
// installed: the Connect attempt that dialled it has ended.
func (d *dialerConn) openErrors() {
	d.mu.Lock()
	errs := d.errs
	d.errs = nil
	d.mu.Unlock()
	for _, e := range errs {
		e.open.Store(true)
	}
}

// ended is called by each goroutine of the connection as it ends: once the
// last of an abandoned connection has, it is no longer counted.
func (d *dialerConn) ended() {
	d.mu.Lock()
	d.running--
	last := d.abandoned && d.running == 0
	d.mu.Unlock()
	if last {
		d.c.abandonedConns.Add(-1)
	}
}

// closeLocked marks the connection closed and ends its lanes' goroutines
// once their call returns; a call waiting stops waiting.
func (d *dialerConn) closeLocked() {
	d.closed = true
	for _, l := range []*connLane{&d.r, &d.w, &d.ctl} {
		if l.op != nil {
			close(l.op)
			l.op = nil
		}
		l.notify()
	}
}

// abandonLocked abandons the connection: every method fails at once, the
// calls waiting stop waiting, and the connection is counted in
// Client.abandonedConns while one of its goroutines runs the application's
// code. Its Close is left to the client (closeConn), which ends the session.
func (d *dialerConn) abandonLocked() {
	if !d.abandoned && d.running > 0 {
		d.c.abandonedConns.Add(1)
	}
	d.abandoned = true
	d.closeLocked()
}

// Close wakes every call waiting, abandons the connection when a method
// runs, and runs the connection's Close once, on the calling goroutine: the
// client calls it on a goroutine it counts and waits for within its bound
// (closeConn), or on a Connect attempt's. A panic in it is recovered by the
// caller (closeContained).
func (d *dialerConn) Close() error {
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		return nil
	}
	d.closing = true
	if d.r.busy || d.w.busy || d.ctl.busy {
		d.abandonLocked()
	}
	d.closeLocked()
	d.mu.Unlock()
	return d.conn.Close()
}

// exitedError is the error of a method of the connection that ended its
// goroutine with runtime.Goexit.
func exitedError(kind connOpKind) error {
	return fmt.Errorf("s7 client: %s ended its goroutine: %w", connOpNames[kind], errScanCallbackExited)
}

// trackError records an error of the session's connection, opened when the
// operation in flight gives the turn back.
func (c *Client) trackError(e *transportError) {
	c.errMu.Lock()
	c.heldErrs = append(c.heldErrs, e)
	c.errMu.Unlock()
}

// openErrors opens the errors of the session's connection recorded so far.
func (c *Client) openErrors() {
	c.errMu.Lock()
	errs := c.heldErrs
	c.heldErrs = nil
	c.errMu.Unlock()
	for _, e := range errs {
		e.open.Store(true)
	}
}

// AbandonedConns returns the number of connections a Dialer returned that
// the client abandoned while one of their methods (Read, Write, a deadline
// or address method, or a method of an error they returned) was still
// running, and that have not returned yet. Each is counted until those
// methods return. While two are, Connect dials no further connection and
// returns an error that matches ErrCloseInProgress, so they do not
// accumulate. Since v0.26.0.
func (c *Client) AbandonedConns() int {
	return int(c.abandonedConns.Load())
}
