// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/internal/panicval"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/wire"
)

// ErrNotConnected is returned when an operation requires an active connection but the client is not connected.
var ErrNotConnected = errors.New("not connected")

// ErrClosed is returned by a call that was in flight when Close was called:
// running, or waiting for its turn, and by a Connect in progress. Close
// ended it. A call made after Close
// returns ErrNotConnected until Connect succeeds again.
var ErrClosed = errors.New("client closed")

// ErrOutcomeUnknown is matched (errors.Is), besides the error that says what
// happened, by every error of a write (WriteArea, WriteBit, WriteMulti,
// WriteItems, and the other calls that send Write Var) after its request was
// sent, unless the PLC clearly refused it. The PLC may have applied the write,
// or not: the client cannot know, and sends nothing again. Two things lead to it:
//
//   - No answer was read: the context ended, WithRequestTimeout passed, or the
//     transport failed. The session ends, see Connect.
//   - An answer came that cannot be used: it has another PDU reference or message
//     type, is cut or too long, does not parse, or has another number of item
//     return codes than the request has items. Or it has the code 0x00 for an item,
//     which is neither success nor an error: that is about this item only, and the
//     others of the request are written or refused, as their codes say. The error
//     matches ErrProtocolFailure too, and the session stays open. WriteMulti and
//     WriteItems send nothing more after it.
//
// A write that the PLC refused, in the header of its answer or with an item
// return code, does not match it, and neither does one that was not sent. For a
// write in several requests it is about the request in flight: those before it
// were written. WriteMulti gives the error to the items after that request too,
// which were not sent; WriteItems tells them apart.
//
// Since v0.26.0. Before v0.33.0 only the items of WriteItems matched it when an
// answer came.
var ErrOutcomeUnknown = errors.New("outcome unknown: the write request was sent, and no answer says what became of it")

// ErrProtocolFailure marks errors from COTP/S7 decode, parse, or header validation (for ReadStatus classification).
var ErrProtocolFailure = errors.New("protocol failure")

// ErrRequestExceedsPDU is returned when a request size exceeds the negotiated PDU size (client-side constraint).
// Classified as protocol-error, not transport-error.
var ErrRequestExceedsPDU = errors.New("request exceeds negotiated PDU size")

// PDURefMismatchError indicates the response PDU reference did not match the request. Use errors.As to detect.
type PDURefMismatchError struct {
	Expected uint16
	Got      uint16
}

func (e *PDURefMismatchError) Error() string {
	return fmt.Sprintf("S7 response PDU ref mismatch: expected %d, got %d", e.Expected, e.Got)
}

// ErrInDialer is returned at once by a Connect that the Dialer of the
// Connect in flight on the same client calls with the context it received,
// or with one derived from it. The detection is best-effort: called with
// another context, such a Connect waits for the connect slot like any other
// Connect, which is bounded (ErrConnectInProgress).
var ErrInDialer = errors.New("connect called from the dialer of its own client")

// ErrConnectInProgress is returned by a Connect that found another Connect of
// the client in progress and did not get its turn within the bound of
// WithTimeout (5 s when WithTimeout is 0). The other Connect may be one whose
// caller has returned but whose Dialer has not: the client never runs two
// Dialers at once.
var ErrConnectInProgress = errors.New("another connect of the client is in progress")

// ErrCloseInProgress is returned by a Connect while the Close of a
// connection that the client's Dialer returned has not returned: the
// client waited for it at most the bound of WithTimeout (5 s when WithTimeout
// is 0) and gave up. Nothing was installed. The client never runs two such
// Closes at once: one that the client starts while another runs waits for
// it, so they do not accumulate (Client.AbandonedCloses). It is also
// returned, without waiting, by a Connect while two connections the Dialer
// returned are abandoned with a method still running (Client.AbandonedConns).
// Since v0.25.0; the abandoned connections since v0.26.0.
var ErrCloseInProgress = errors.New("the close of an earlier connection of the client has not returned")

// Locking. reqLock is the call turn: it serialises the operations, which
// hold it from beginCall to endCall, and the install of a new session by
// Connect; callGen belongs to the holder. connectSlot serialises the
// Connects: an attempt takes it before its dial and gives it back when its
// goroutine ends, so a Dialer that does not return keeps it, and no second
// Dialer starts meanwhile. mu guards the session fields (conn, rack, slot,
// TSAPs, PDU size, AmQ), closeGen (how often Close was called), closing
// (closed by the next Close, which ends every wait for the turn or the
// slot), cancelPause (the cancel of the pause of WithRateLimit in flight,
// nil when none) and attempt (the Connect attempt in flight, nil when none).
// The order is connectSlot, reqLock, mu; Close takes mu only, so it never
// waits for a call. Application code never runs while mu is held. The
// Dialer, and the handshake on the connection it returned, run with the
// connect slot only, never with the turn. An operation holds the turn while
// it reads and writes its connection: the methods of a connection the
// Dialer returned run on goroutines of that connection, within a bound the
// client owns (dialerConn), and the Close of such a connection is bounded
// (closeConn). An operation checks that a session is in place before it
// waits for the turn.

// Client is an S7 protocol client. rack and slot hold the negotiated/detected values
// for the current connection; options are immutable after construction.
type Client struct {
	host          string
	opts          options
	conn          *cotp.Conn
	rack          int
	slot          int
	reqLock       requestLock
	callGen       uint64
	connectSlot   requestLock
	mu            sync.RWMutex
	pduRef        uint32
	localTSAP     uint16
	remoteTSAP    uint16
	pduSize       int
	maxAmqCalling int
	maxAmqCalled  int
	closeGen      uint64
	closing       chan struct{}
	cancelPause   context.CancelFunc
	attempt       *connectAttempt
	// closers counts the goroutines closing a connection the Dialer
	// returned (closeConn), abandoned those of them closeConn stopped
	// waiting for; closersIdle is closed when closers drops to 0, nil while
	// it is 0. Guarded by mu. They belong to the client, across Connects.
	closers     int
	abandoned   int
	closersIdle chan struct{}
	// closeQueue holds the Closes waiting for the one that runs
	// (closeRunning): they run one at a time, in their order. Guarded by mu.
	closeQueue   []*pendingClose
	closeRunning bool
	// abandonedConns counts the Dialer's connections abandoned with a
	// method still running (dialerConn).
	abandonedConns atomic.Int64
	// heldErrs are the errors of the session's connection returned while
	// operations held the turn: endCall opens them (transportError).
	errMu    sync.Mutex
	heldErrs []*transportError
}

// pendingClose is one Close of a connection the Dialer returned, run by
// closeConn on a goroutine of its own. Its fields are guarded by the
// client's mu.
type pendingClose struct {
	conn      *cotp.Conn
	done      chan error // its outcome; buffered, one value
	started   bool       // the connection's Close was called
	returned  bool       // the connection's Close returned (or failed)
	abandoned bool       // closeConn stopped waiting for it
	counted   bool       // counted in abandoned
}

// connectAttempt is the dial and setup of one Connect. It runs on a
// goroutine of its own, which holds the connect slot. installed and
// abandoned are guarded by the client's mu.
type connectAttempt struct {
	gen       uint64             // closeGen when its Connect started
	cancel    context.CancelFunc // ends its context: Close, or its Connect returned first
	result    chan error         // its outcome; buffered, one value
	installed bool               // it made its session the client's
	abandoned bool               // its Connect returned first: it installs nothing
	old       *cotp.Conn         // the connection of the session it replaced
	// dialed are the Dialer's connections it opened, on its goroutine only.
	dialed []*dialerConn
}

// dialerKey marks the context a Dialer receives with its client, so that a
// Connect called with it returns ErrInDialer.
type dialerKey struct{}

// defaultConnectBound bounds the waits of Connect, and the Close of a
// Dialer's connection, when WithTimeout is 0.
const defaultConnectBound = 5 * time.Second

// connectBound is how long Connect waits for the connect slot and for the
// turn to install its session, and how long Close waits for the Close of a
// connection the Dialer returned: WithTimeout, or defaultConnectBound when
// that is 0.
func (c *Client) connectBound() time.Duration {
	if c.opts.timeout > 0 {
		return c.opts.timeout
	}
	return defaultConnectBound
}

// requestLock is a mutex whose lock gives up when a context ends or a
// channel is closed, so a call that waits for its turn honours its context
// and Close. Its zero value is unlocked.
type requestLock struct {
	once sync.Once
	ch   chan struct{}
}

// lock takes the lock. It returns ctx's error when ctx ends first, and
// ErrClosed when closing is closed first; a nil closing never is.
func (l *requestLock) lock(ctx context.Context, closing <-chan struct{}) error {
	l.once.Do(func() { l.ch = make(chan struct{}, 1) })
	select {
	case l.ch <- struct{}{}:
		return nil
	default:
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case l.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-closing:
		return ErrClosed
	}
}

func (l *requestLock) unlock() { <-l.ch }

// beginCall returns ErrNotConnected at once when no session is in place;
// otherwise it waits for the client's turn (takeTurn).
func (c *Client) beginCall(ctx context.Context) error {
	c.mu.RLock()
	connected := c.conn != nil
	c.mu.RUnlock()
	if !connected {
		return ErrNotConnected
	}
	return c.takeTurn(ctx)
}

// takeTurn waits for the client's turn until ctx ends or Close is called,
// and records which Close the call started after (callGen). A Close while
// it waits returns ErrClosed at once, also when the call in flight does
// not return (a peer that does not answer). endCall gives the turn back.
func (c *Client) takeTurn(ctx context.Context) error {
	c.mu.RLock()
	gen, closing := c.closeGen, c.closing
	c.mu.RUnlock()
	if err := c.reqLock.lock(ctx, closing); err != nil {
		return err
	}
	c.callGen = gen
	return nil
}

// endCall opens the errors the session's connection returned during the
// call (transportError) and gives the turn back.
func (c *Client) endCall() {
	c.openErrors()
	c.reqLock.unlock()
}

// closedLocked reports whether Close was called since the call holding
// reqLock started. The caller holds mu.
func (c *Client) closedLocked() bool { return c.closeGen != c.callGen }

// New creates a new S7 client for the given host
func New(host string, opts ...Option) *Client {
	o := defaultOptions()
	for _, f := range opts {
		f(o)
	}
	return &Client{host: host, opts: *o, closing: make(chan struct{})}
}

// Connect dials the host, completes the COTP handshake and S7 Setup
// Communication, and makes the new session the client's.
//
// The dial and the setup do not hold the client's turn. While they run, the
// operations of the client go on over the session in place, if there is
// one, and reach the peer of that session. An operation called when no
// session is in place returns ErrNotConnected at once; it does not wait for
// the Connect. Once the new session is set up, Connect takes the turn, which
// waits for the operation in flight to end, installs the new session and
// closes the connection of the old one: that connection is never closed
// under an operation. A failed Connect leaves the session in place as it
// was. The new connection need not reach the same device as the old one:
// the host may resolve to another address, a Dialer may route the
// connection another way, and auto rack/slot may find another rack and
// slot. ConnectionInfo describes the session in place.
//
// A session ends with Close, and when a later call is given up after its
// request was sent: its context ended, or the transport failed. The answer
// to that request may still arrive, and the next request on the same
// connection would read it, so the client closes the connection. Calls then
// return ErrNotConnected until Connect succeeds again. A context that has
// already ended when a call starts sends nothing and leaves the session
// open, and so does an answer that arrives and is refused.
//
// The negotiated PDU size (PDUSize) is at most the size proposed with
// WithMaxPDU, and an answer longer than it is refused with an error that
// matches ErrProtocolFailure.
//
// WithTimeout bounds each step of each candidate (the dial, the COTP
// handshake, the setup) and the wait for the turn to install the session.
// Connect returns when ctx ends, with ctx's error, and when Close is called,
// with an error that matches ErrClosed, also while the Dialer has not
// returned. Its attempt is then abandoned: it installs nothing and closes
// the connection it opened. The Connects of a client run one at a time. A
// Connect waits for the one in progress until ctx ends, Close is called or
// the bound of WithTimeout (5 s when it is 0) passes, and then returns
// ErrConnectInProgress. An abandoned attempt keeps its place until its
// Dialer has returned, so the client never runs two Dialers at once. A
// Connect called from the Dialer of the Connect in progress returns
// ErrInDialer, or ErrConnectInProgress (see ErrInDialer). Likewise, while
// the Close of an earlier connection the Dialer returned has not returned
// (Close and a failed call wait for it at most the bound of WithTimeout),
// Connect waits for it at most that bound and then returns
// ErrCloseInProgress. The client runs one such Close at a time, the Close
// of the connection a Connect replaced included. While two connections the
// Dialer returned are abandoned with a method still running
// (AbandonedConns), Connect returns an error that matches
// ErrCloseInProgress at once and dials nothing.
func (c *Client) Connect(ctx context.Context) error {
	port := c.opts.port
	timeout := c.opts.timeout
	maxPDU := c.opts.maxPDU
	rack := c.opts.rack
	slot := c.opts.slot
	autoRackSlot := c.opts.autoRackSlot
	useExplicit := c.opts.useExplicit
	logger := c.opts.logger

	if port < 0 || port > 65535 {
		return &ValidationError{Message: fmt.Sprintf("invalid port: %d", port)}
	}
	if timeout < 0 {
		return &ValidationError{Message: fmt.Sprintf("invalid timeout: %v", timeout)}
	}
	if c.opts.requestTimeout < 0 {
		return &ValidationError{Message: fmt.Sprintf("invalid request timeout: %v", c.opts.requestTimeout)}
	}
	if maxPDU < 1 || maxPDU > math.MaxUint16 {
		return &ValidationError{Message: fmt.Sprintf("invalid max PDU: %d", maxPDU)}
	}
	if !autoRackSlot {
		if rack < 0 || slot < 0 {
			return &ValidationError{Message: fmt.Sprintf("invalid rack/slot: rack=%d slot=%d", rack, slot)}
		}
		if err := wire.ValidateRackSlot(rack, slot); err != nil {
			return &ValidationError{Message: err.Error()}
		}
	}

	err := c.connect(ctx, rack, slot, autoRackSlot && !useExplicit)
	if err != nil && logger != nil {
		logger.Error("Connect failed: %v", err)
	}
	return err
}

// connect takes the connect slot and runs the attempt on a goroutine of its
// own, which gives the slot back when it ends. It waits for the attempt's
// outcome until ctx ends or Close is called; then the attempt is abandoned
// and installs nothing. An attempt that Close ended returns an error that
// matches ErrClosed.
func (c *Client) connect(ctx context.Context, rack, slot int, auto bool) error {
	if ctx.Value(dialerKey{}) == c {
		return ErrInDialer
	}
	c.mu.RLock()
	gen, closing := c.closeGen, c.closing
	c.mu.RUnlock()
	if err := c.waitCloses(ctx, closing); err != nil {
		return err
	}
	if err := c.takeConnectSlot(ctx, closing); err != nil {
		return err
	}
	a := c.startAttempt(ctx, gen, rack, slot, auto)
	select {
	case err := <-a.result:
		return c.attemptError(a, err)
	case <-ctx.Done():
		return c.abandon(a, ctx.Err())
	case <-closing:
		return c.abandon(a, ErrClosed)
	}
}

// startAttempt starts an attempt on a goroutine of its own and makes it the
// client's attempt in flight, which Close cancels. The caller holds the
// connect slot, which the attempt gives back when it ends. When Close was
// called since closeGen was gen, no attempt starts: startAttempt gives the
// slot back and returns an attempt whose outcome is ErrClosed.
func (c *Client) startAttempt(ctx context.Context, gen uint64, rack, slot int, auto bool) *connectAttempt {
	attemptCtx, cancel := context.WithCancel(context.WithValue(ctx, dialerKey{}, c))
	a := &connectAttempt{gen: gen, cancel: cancel, result: make(chan error, 1)}
	c.mu.Lock()
	closed := c.closeGen != gen
	if !closed {
		c.attempt = a
	}
	c.mu.Unlock()
	if closed {
		cancel()
		c.connectSlot.unlock()
		a.result <- ErrClosed
		return a
	}
	go c.runAttempt(attemptCtx, a, rack, slot, auto)
	return a
}

// takeConnectSlot waits for the connect slot until ctx ends, Close is called
// or connectBound passes.
func (c *Client) takeConnectSlot(ctx context.Context, closing <-chan struct{}) error {
	bound := c.connectBound()
	wait, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	err := c.connectSlot.lock(wait, closing)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return fmt.Errorf("%w (waited %v)", ErrConnectInProgress, bound)
	}
	return err
}

// waitCloses waits until no Close of a connection the Dialer returned runs,
// at most connectBound, or until ctx ends or Close is called.
func (c *Client) waitCloses(ctx context.Context, closing <-chan struct{}) error {
	c.mu.RLock()
	idle := c.closersIdle
	c.mu.RUnlock()
	if idle == nil {
		return nil
	}
	bound := c.connectBound()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-closing:
		return ErrClosed
	case <-timer.C:
		return fmt.Errorf("%w (waited %v)", ErrCloseInProgress, bound)
	}
}

// attemptError returns the outcome of attempt a, wrapped so that it matches
// ErrClosed when Close was called since its Connect started.
func (c *Client) attemptError(a *connectAttempt, err error) error {
	if err == nil || errors.Is(err, ErrClosed) {
		return err
	}
	c.mu.RLock()
	closed := c.closeGen != a.gen
	c.mu.RUnlock()
	if closed {
		return fmt.Errorf("%w: %w", ErrClosed, err)
	}
	return err
}

// abandon ends the wait of a Connect for attempt a with err, and a
// installs nothing from then on. If a has installed its session already,
// the Connect succeeded and abandon returns nil.
func (c *Client) abandon(a *connectAttempt, err error) error {
	c.mu.Lock()
	installed := a.installed
	a.abandoned = !installed
	c.mu.Unlock()
	a.cancel()
	if installed {
		return nil
	}
	return err
}

// runAttempt runs attempt a. It holds the connect slot until everything it
// runs has returned: the Dialer, the handshake and setup on the connection
// the Dialer returned; and until the Close of the connection a replaced has
// returned, or closeConn stopped waiting for it.
func (c *Client) runAttempt(ctx context.Context, a *connectAttempt, rack, slot int, auto bool) {
	defer c.connectSlot.unlock()
	c.attemptSession(ctx, a, rack, slot, auto)
	// No operation uses the old connection any more: the install took the
	// turn. a.old is written once, before the outcome was reported.
	_ = c.closeConn(a.old)
}

// attemptSession dials, sets up and installs a session, and reports the
// outcome on a.result, also when the Dialer or the connection it returned
// panics or ends the goroutine.
func (c *Client) attemptSession(ctx context.Context, a *connectAttempt, rack, slot int, auto bool) {
	var err error
	returned := false
	defer func() {
		if !returned {
			err = scanCallbackFailure(recover())
		}
		for _, d := range a.dialed {
			d.openErrors()
		}
		a.cancel()
		c.mu.Lock()
		if c.attempt == a {
			c.attempt = nil
		}
		c.mu.Unlock()
		a.result <- err
	}()
	if auto {
		err = c.autoConnect(ctx, a)
	} else {
		err = c.connectOnce(ctx, a, rack, slot)
	}
	returned = true
}

func (c *Client) autoConnect(ctx context.Context, a *connectAttempt) error {
	// lastErr is wrapped into the final error so errors.Is / errors.As reach,
	// for example, a Dialer error.
	var lastErr error
	if c.opts.bruteRackSlot {
		for rack := 0; rack <= 3; rack++ {
			for slot := 0; slot <= 5; slot++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				if lastErr = c.connectOnce(ctx, a, rack, slot); lastErr == nil {
					return nil
				}
			}
		}
		return fmt.Errorf("auto rack/slot connect failed for rack 0-3 slot 0-5: %w", lastErr)
	}

	common := [][2]int{{0, 1}, {0, 2}, {0, 0}, {1, 1}, {0, 3}}
	for _, rs := range common {
		if err := ctx.Err(); err != nil {
			return err
		}
		if lastErr = c.connectOnce(ctx, a, rs[0], rs[1]); lastErr == nil {
			return nil
		}
	}

	return fmt.Errorf("auto rack/slot connect failed on common rack/slot pairs: %w", lastErr)
}

// connectOnce dials one candidate, sets it up and installs it.
func (c *Client) connectOnce(ctx context.Context, a *connectAttempt, rack, slot int) error {
	addr := net.JoinHostPort(c.host, fmt.Sprint(c.opts.port))
	timeout := c.opts.timeout
	useExplicit := c.opts.useExplicit
	localTSAP, remoteTSAP := c.opts.localTSAP, c.opts.remoteTSAP
	maxAmqCalling, maxAmqCalled, maxPDU := c.opts.maxAmqCalling, c.opts.maxAmqCalled, c.opts.maxPDU

	var local, remote uint16
	if useExplicit {
		local, remote = localTSAP, remoteTSAP
	} else {
		var err error
		local, err = wire.BuildTSAP(1, 0, 0)
		if err != nil {
			return &ValidationError{Message: err.Error()}
		}
		remote, err = wire.BuildTSAP(3, rack, slot)
		if err != nil {
			return &ValidationError{Message: err.Error()}
		}
	}
	var dc *dialerConn
	if c.opts.dialer != nil {
		if n := c.abandonedConns.Load(); n >= maxAbandonedConns {
			return fmt.Errorf("%w: %d connections the Dialer returned still run a method the client stopped waiting for", ErrCloseInProgress, n)
		}
	}
	raw, err := dialTCP(ctx, addr, timeout, c.opts.dialer)
	if err != nil {
		return err
	}
	if c.opts.dialer != nil {
		dc = newDialerConn(raw, c)
		a.dialed = append(a.dialed, dc)
		raw = dc
	}
	conn, err := connectCOTP(ctx, raw, timeout, local, remote)
	if err != nil {
		return err
	}
	// Until it is installed, the new connection is closed on every way out,
	// also when the connection the Dialer returned panics or ends the
	// goroutine during the setup.
	installed := false
	defer func() {
		if !installed {
			_ = closeCOTP(conn)
		}
	}()
	setupCtx, cancelSetup := withOptionalTimeout(ctx, timeout)
	defer cancelSetup()
	setup, err := performS7Setup(setupCtx, conn, 1, maxAmqCalling, maxAmqCalled, maxPDU)
	if err != nil {
		return fmt.Errorf("S7 setup: %w", err)
	}
	if err := c.install(ctx, a, session{conn: conn, dc: dc, rack: rack, slot: slot, local: local, remote: remote, setup: setup}); err != nil {
		return err
	}
	installed = true
	return nil
}

// session is a set-up connection and what was negotiated on it.
type session struct {
	conn          *cotp.Conn
	dc            *dialerConn // the Dialer's connection under conn; nil without a Dialer
	rack, slot    int
	local, remote uint16
	setup         *wire.SetupCommResponse
}

// install makes s the client's session in the client's turn, so that no
// operation uses the old connection once install has returned it. The wait
// for the turn, behind the operation in flight, ends with ctx, with Close
// and after connectBound. install installs nothing when Close was called
// since the Connect of attempt a started, or when that Connect has returned.
// It records the old connection in a.old, for the caller to close.
func (c *Client) install(ctx context.Context, a *connectAttempt, s session) error {
	bound := c.connectBound()
	turnCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	if err := c.takeTurn(turnCtx); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return fmt.Errorf("the call in flight on the session in place did not end within %v: %w", bound, err)
		}
		return err
	}
	defer c.endCall()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closeGen != a.gen {
		return ErrClosed
	}
	if a.abandoned {
		return context.Canceled
	}
	if c.closers > 0 {
		// The Close of an earlier connection the Dialer returned has not
		// returned (the turn ends the wait of closeConn, so it is abandoned):
		// no session is installed that could start a second one.
		return ErrCloseInProgress
	}
	a.installed = true
	if s.dc != nil {
		s.dc.install()
	}
	a.old = c.conn
	c.conn = s.conn
	c.rack, c.slot = s.rack, s.slot
	c.localTSAP, c.remoteTSAP = s.local, s.remote
	c.pduSize = s.setup.PDUSize
	c.maxAmqCalling = s.setup.MaxAmqCalling
	c.maxAmqCalled = s.setup.MaxAmqCalled
	return nil
}

// closeContained closes conn, which may be the application's (WithDialer),
// and returns a panic of its Close as an error.
func closeContained(conn *cotp.Conn) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("close of the connection panicked: %s", panicval.String(r))
		}
	}()
	return closeCOTP(conn)
}

// closeConn closes conn, the connection of a session the caller has
// detached, with no lock held. The connection of a Dialer may block in its
// Close: it is closed on a goroutine of the client, counted in closers, and
// closeConn waits for it at most connectBound. Past that it returns an
// error that matches context.DeadlineExceeded and counts the Close as
// abandoned; that goroutine ends when the connection's Close returns. The
// Closes run one at a time: one started while another runs waits for it,
// and is counted as abandoned once it starts if closeConn stopped waiting
// for it by then. While any is pending, no session is installed
// (waitCloses, install).
func (c *Client) closeConn(conn *cotp.Conn) error {
	if conn == nil {
		return nil
	}
	if c.opts.dialer == nil {
		return closeCOTP(conn)
	}
	p := &pendingClose{conn: conn, done: make(chan error, 1)}
	c.mu.Lock()
	if c.closers == 0 {
		c.closersIdle = make(chan struct{})
	}
	c.closers++
	run := !c.closeRunning
	if run {
		c.closeRunning = true
		p.started = true
	} else {
		c.closeQueue = append(c.closeQueue, p)
	}
	c.mu.Unlock()
	if run {
		go c.runClose(p)
	}
	bound := c.connectBound()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case err := <-p.done:
		return err
	case <-timer.C:
		c.abandonClose(p)
		return fmt.Errorf("close of the connection did not return within %v: %w", bound, context.DeadlineExceeded)
	}
}

// runClose runs the Close of p on a goroutine of the client, then hands the
// next Close waiting to a goroutine of its own (endClose).
func (c *Client) runClose(p *pendingClose) {
	err := errors.New("close of the connection ended its goroutine")
	defer func() { c.endClose(p, err) }()
	err = closeContained(p.conn)
}

// endClose records the end of the Close of p and starts the next one.
func (c *Client) endClose(p *pendingClose, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p.returned = true
	p.done <- err
	if p.counted {
		c.abandoned--
	}
	if c.closers--; c.closers == 0 {
		close(c.closersIdle)
		c.closersIdle = nil
	}
	if len(c.closeQueue) == 0 {
		c.closeRunning = false
		c.closeQueue = nil
		return
	}
	next := c.closeQueue[0]
	c.closeQueue[0] = nil
	c.closeQueue = c.closeQueue[1:]
	next.started = true
	if next.abandoned {
		next.counted = true
		c.abandoned++
	}
	go c.runClose(next)
}

// abandonClose records that closeConn stopped waiting for p: a Close that
// runs is counted as abandoned until it returns; one still waiting is
// counted once it starts.
func (c *Client) abandonClose(p *pendingClose) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p.returned {
		return
	}
	p.abandoned = true
	if p.started {
		p.counted = true
		c.abandoned++
	}
}

// AbandonedCloses returns the number of Closes of a connection the Dialer
// returned that the client stopped waiting for, after the bound of
// WithTimeout, and that have not returned yet: 0 or 1, as the client runs
// one at a time, the Close of the connection a Connect replaced included
// (since v0.26.0). Each is counted until it returns, across Close and
// Connect; one that waits for an earlier Close is counted once it starts.
// While one is pending, Connect waits for it at most the bound of
// WithTimeout and then returns ErrCloseInProgress, so they do not
// accumulate. Since v0.25.0.
func (c *Client) AbandonedCloses() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.abandoned
}

// detachConnLocked clears the session and returns its connection, which the
// caller closes once it has released mu: the connection may be the
// application's (WithDialer), and its Close runs with no lock held.
func (c *Client) detachConnLocked() *cotp.Conn {
	conn := c.conn
	if conn == nil {
		return nil
	}
	c.conn = nil
	c.rack, c.slot = 0, 0
	c.localTSAP, c.remoteTSAP = 0, 0
	c.pduSize = 0
	c.maxAmqCalling, c.maxAmqCalled = 0, 0
	return conn
}

// nextPDURef returns the next PDU reference, skipping 0 because sendReceive treats 0 as
// "no correlation".
func (c *Client) nextPDURef() uint16 {
	for {
		if ref := atomic.AddUint32(&c.pduRef, 1) & math.MaxUint16; ref != 0 {
			return uint16(ref)
		}
	}
}

// answerLimit is the longest answer a session accepts: the negotiated PDU
// size, or the proposed one when the peer granted none.
func answerLimit(negotiated, proposed int) int {
	if negotiated > 0 {
		return negotiated
	}
	return proposed
}

// answerTypeMatches reports whether a PDU of type got can answer a request
// of type req. A job is acknowledged: Ack-Data, or Ack when the CPU refuses
// it without a parameter section. A user data request is answered with user
// data, or acknowledged when it is refused in the header. Recorded CPUs
// answer this way (testdata/captures).
func answerTypeMatches(req, got wire.ROSCTR) bool {
	if got.IsAckData() || got.IsAck() {
		return true
	}
	return req.IsUserdata() && got.IsUserdata()
}

// checkAnswerType returns an ErrProtocolFailure error when header is not of
// a type that answers req (answerTypeMatches).
func checkAnswerType(req []byte, header *wire.S7Header) error {
	if len(req) < 2 || answerTypeMatches(wire.ROSCTR(req[1]), header.ROSCTR) {
		return nil
	}
	return fmt.Errorf("answer of message type 0x%02X to a request of type 0x%02X: %w", byte(header.ROSCTR), req[1], ErrProtocolFailure)
}

// requestNotSent reports whether err, returned by WriteTSDU, means that the
// context ended the call before any octet of the request was written. go-cotp
// then returns the context error alone and keeps the connection open; an
// error that also matches cotp.ErrClosed means octets had moved.
func requestNotSent(err error) bool {
	return (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, cotp.ErrClosed)
}

// endSession closes conn and clears the session, so that later calls return
// ErrNotConnected. It is called when an exchange is given up after its
// request was sent: the answer may still arrive, and the next request on the
// same connection would read it as its own. It returns err, wrapped so that
// it matches ErrClosed when Close ended the session during the call.
func (c *Client) endSession(conn *cotp.Conn, err error) error {
	c.mu.Lock()
	var detached *cotp.Conn
	if c.conn == conn { // unless Close cleared it: only Close does, while a call holds reqLock
		detached = c.detachConnLocked()
	}
	closed := c.closedLocked()
	c.mu.Unlock()
	_ = c.closeConn(detached)
	if closed {
		return fmt.Errorf("%w: %w", ErrClosed, err)
	}
	return err
}

// giveUp ends the session of an exchange given up after its request was
// sent (endSession). For a write job the error also matches
// ErrOutcomeUnknown.
func (c *Client) giveUp(conn *cotp.Conn, req []byte, err error) error {
	err = c.endSession(conn, err)
	if isWriteJob(req) {
		err = outcomeUnknown(err)
	}
	return err
}

// outcomeUnknown adds ErrOutcomeUnknown to err, the error of a write after its
// request was sent. Only a refusal by the PLC (isRefusal) stays as it is.
func outcomeUnknown(err error) error {
	if isRefusal(err) {
		return err
	}
	return fmt.Errorf("%w: %w", err, ErrOutcomeUnknown)
}

// isWriteJob reports whether req is a Write Var job: a job whose function
// code, after the S7 header, is wire.FuncWriteVar.
func isWriteJob(req []byte) bool {
	return len(req) > wire.S7HeaderSize && wire.ROSCTR(req[1]).IsJob() && req[wire.S7HeaderSize] == wire.FuncWriteVar
}

// sendReceive sends req and returns response param/data. When expectedPDURef is non-zero,
// the response S7 header PDU reference must match (request/response correlation).
//
// A context that ends before any octet of the request was written leaves the
// session as it is. Once the request has been sent, an exchange that does not
// read its answer (the context ends, or the transport fails) ends the session
// (endSession). An answer that arrived and is refused (its length, reference,
// type or content) leaves the session open: the stream is still aligned. For a
// write job the error of both matches ErrOutcomeUnknown, other than a refusal
// by the PLC; what a caller finds wrong in the returned sections is for
// writeItemCodes.
//
// The exchange is bounded by WithRequestTimeout, when set, and by ctx; the
// earlier deadline wins. A call that Close ended returns ErrClosed. A request
// that WithAllowedJobs or WithAllowedUserdata does not allow returns a
// *NotAllowedError before anything else: every request of a connected client
// passes here, so the tables cannot be passed by.
func (c *Client) sendReceive(ctx context.Context, req []byte, expectedPDURef uint16) ([]byte, []byte, error) {
	if err := c.opts.allowed(req); err != nil {
		return nil, nil, err
	}
	c.mu.RLock()
	conn := c.conn
	pduSize := c.pduSize
	closed := c.closedLocked()
	c.mu.RUnlock()
	if closed {
		return nil, nil, ErrClosed
	}
	if conn == nil {
		return nil, nil, ErrNotConnected
	}
	if pduSize > 0 && len(req) > pduSize {
		return nil, nil, fmt.Errorf("request size %d exceeds negotiated PDU size %d: %w", len(req), pduSize, ErrRequestExceedsPDU)
	}
	if d := c.opts.requestTimeout; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	if err := conn.WriteTSDU(ctx, req); err != nil {
		if !requestNotSent(err) {
			err = c.giveUp(conn, req, err)
		}
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, c.giveUp(conn, req, err)
	}

	s7Data, err := conn.ReadTSDU(ctx)
	if err != nil {
		return nil, nil, c.giveUp(conn, req, err)
	}
	param, data, err := parseAnswer(req, s7Data, expectedPDURef, answerLimit(pduSize, c.opts.maxPDU))
	if err != nil && isWriteJob(req) {
		err = outcomeUnknown(err)
	}
	return param, data, err
}

// parseAnswer checks s7Data, the answer to req, and returns its param/data: at
// most limit bytes, of the PDU reference when that is non-zero, and of a type
// that answers req. An error in its header is the PLC's refusal; every other
// error matches ErrProtocolFailure.
func parseAnswer(req, s7Data []byte, expectedPDURef uint16, limit int) ([]byte, []byte, error) {
	if len(s7Data) > limit {
		return nil, nil, fmt.Errorf("answer of %d bytes exceeds the negotiated PDU size %d: %w", len(s7Data), limit, ErrProtocolFailure)
	}

	header, rest, err := wire.ParseS7Header(s7Data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse S7 header: %w", errors.Join(err, ErrProtocolFailure))
	}

	if expectedPDURef != 0 && header.PDURef != expectedPDURef {
		return nil, nil, errors.Join(ErrProtocolFailure, &PDURefMismatchError{Expected: expectedPDURef, Got: header.PDURef})
	}
	if err := checkAnswerType(req, header); err != nil {
		return nil, nil, err
	}

	if header.ErrorClass != 0 || header.ErrorCode != 0 {
		var param []byte
		if pl := int(header.ParamLength); pl > 0 && len(rest) >= pl {
			param = rest[:pl]
		}
		return nil, nil, wire.NewS7ErrorWithParam(header.ErrorClass, header.ErrorCode, param)
	}

	paramData, dataData, ok := splitS7Payload(header, rest)
	if !ok {
		need := int(header.ParamLength) + int(header.DataLength)
		return nil, nil, fmt.Errorf("short S7 payload: need %d bytes, got %d: %w", need, len(rest), ErrProtocolFailure)
	}

	return paramData, dataData, nil
}

// splitS7Payload returns the parameter and data sections that the header
// declares, or false when rest is shorter than both together. The lengths
// are added as ints: as uint16 their sum would wrap at 65536. The client's
// TSDU limit keeps a message below that today; this does not depend on it.
// Each section has no capacity beyond its length.
func splitS7Payload(header *wire.S7Header, rest []byte) (param, data []byte, ok bool) {
	paramLen, dataLen := int(header.ParamLength), int(header.DataLength)
	if len(rest) < paramLen+dataLen {
		return nil, nil, false
	}
	return rest[:paramLen:paramLen], rest[paramLen : paramLen+dataLen : paramLen+dataLen], true
}

// Close ends the session and closes the connection. On a client that is not
// connected it closes nothing and returns nil. Close is safe to call more
// than once and from multiple goroutines.
//
// Close ends the call in flight on this client and does not wait for it: a
// read, a write, an upload or Connect, also one that waits for its turn,
// returns an error that matches ErrClosed (a read: status transport-error).
// A call waiting for the peer returns at once, and so does one in a pause of
// WithRateLimit, which sends nothing more, and one waiting for its turn,
// also behind a Dialer that does not return. With a custom Dialer, Close
// waits at most the bound of WithTimeout for the connection's Close and then
// returns an error that matches context.DeadlineExceeded; that Close is
// counted by AbandonedCloses until it returns. Close may be called from a
// Logger or a Dialer of this client. Calls made after Close return ErrNotConnected
// until Connect succeeds again.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closeGen++
	// Wake the calls that wait for their turn: they started before this
	// Close. A call that starts after it waits on the new channel.
	if c.closing != nil {
		close(c.closing)
	}
	c.closing = make(chan struct{})
	if c.cancelPause != nil {
		c.cancelPause()
	}
	if c.attempt != nil {
		c.attempt.cancel()
	}
	conn := c.detachConnLocked()
	c.mu.Unlock()
	return c.closeConn(conn)
}

// ConnectionInfo returns a snapshot of the negotiated connection state (host, port, TSAPs, rack, slot,
// PDUSize, MaxAmqCalling, MaxAmqCalled). Safe to call from any goroutine. When not connected, zero values
// are returned. This is the single source for negotiated limits after Connect.
func (c *Client) ConnectionInfo() model.ConnectionInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return model.ConnectionInfo{
		Host:          c.host,
		Port:          c.opts.port,
		LocalTSAP:     c.localTSAP,
		RemoteTSAP:    c.remoteTSAP,
		Rack:          c.rack,
		Slot:          c.slot,
		PDUSize:       c.pduSize,
		MaxAmqCalling: c.maxAmqCalling,
		MaxAmqCalled:  c.maxAmqCalled,
	}
}

// PDUSize returns the negotiated PDU size
func (c *Client) PDUSize() int {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.pduSize
}
