// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/model"
)

// Connect dials and sets up outside the client's turn (policy 1.8, CONC-R01
// and CONC-R02; rows C1 to C7, C10 and C11 of the callback regression
// evidence). The tests run in a testing/synctest bubble under a real-time
// watchdog (bubble). The Dialer is an appDialer that the test holds on a
// gate and that ignores its context, as the worst Dialer does. Each dial
// reaches a pipePeers of its own, whose setup grants a PDU size that names
// the session: 480 for the first, 240 for the second, 120 after that.
// Nothing sleeps: synctest.Wait returns once every goroutine is blocked, and
// a bound expires on the bubble's clock.

// bubble runs f in a synctest bubble with a watchdog on real time: a
// goroutine blocked on a mutex stops the bubble's clock, and the watchdog
// then ends the binary with every stack instead of letting the test hang.
func bubble(t *testing.T, f func(*testing.T)) {
	t.Helper()
	const limit = time.Minute
	dog := time.AfterFunc(limit, func() {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		panic(fmt.Sprintf("%s: the bubble did not finish within %v of real time\n%s", t.Name(), limit, buf))
	})
	defer dog.Stop()
	synctest.Test(t, f)
}

// sessionPDU is the PDU size the peer of dial n grants.
func sessionPDU(n int32) int {
	switch n {
	case 1:
		return 480
	case 2:
		return 240
	}
	return 120
}

// appDialer is the application's Dialer. It counts its calls and the calls
// that returned, runs inDial (when set) inside each call, holds the calls
// whose number is in hold on gate (ignoring the context) after reporting on
// held, and returns an appConn to a pipePeers of the dial's own.
type appDialer struct {
	op     func(ref uint16, req []byte) []byte // the peers' answers; nil: answerReadsAndSZL
	setup  func(n int32, ref uint16) []byte    // nil: the setup of sessionPDU(n)
	hold   map[int32]bool
	gate   chan struct{}
	held   chan int32
	inDial func(ctx context.Context, n int32)
	// closeGate, when set, holds the Close of every connection returned.
	closeGate chan struct{}

	dials, returned atomic.Int32
	releaseOnce     sync.Once

	mu    sync.Mutex
	conns map[int32]*appConn
	peers []*pipePeers
}

func newAppDialer(t *testing.T, hold ...int32) *appDialer {
	d := &appDialer{hold: map[int32]bool{}, gate: make(chan struct{}), held: make(chan int32, 16), conns: map[int32]*appConn{}}
	for _, n := range hold {
		d.hold[n] = true
	}
	t.Cleanup(func() {
		d.release()
		d.mu.Lock()
		peers := d.peers
		d.mu.Unlock()
		for _, p := range peers {
			p.wait()
		}
	})
	return d
}

func (d *appDialer) release() { d.releaseOnce.Do(func() { close(d.gate) }) }

func (d *appDialer) appDial(ctx context.Context, network, addr string) (net.Conn, error) {
	n := d.dials.Add(1)
	defer d.returned.Add(1)
	if d.inDial != nil {
		d.inDial(ctx, n)
	}
	if d.hold[n] {
		d.held <- n
		<-d.gate // ignores ctx
	}
	op := d.op
	if op == nil {
		op = answerReadsAndSZL
	}
	peers := &pipePeers{op: op, setup: func(ref uint16) []byte {
		if d.setup != nil {
			return d.setup(n, ref)
		}
		return buildS7SetupResponse(ref, sessionPDU(n))
	}}
	raw, err := peers.dial(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	conn := &appConn{Conn: raw, closeGate: d.closeGate}
	d.mu.Lock()
	d.conns[n] = conn
	d.peers = append(d.peers, peers)
	d.mu.Unlock()
	return conn, nil
}

// conn returns the connection of dial n, nil before it returned one.
func (d *appDialer) conn(n int32) *appConn {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conns[n]
}

// writes is the number of writes on the connection of dial n.
func (d *appDialer) writes(n int32) int32 {
	if c := d.conn(n); c != nil {
		return c.writes.Load()
	}
	return 0
}

// closed reports whether the connection of dial n was closed.
func (d *appDialer) closed(n int32) bool {
	c := d.conn(n)
	return c != nil && c.closes.Load() > 0
}

// appConn is the connection the Dialer returns. It counts writes and
// closes. Close blocks on closeGate when that is set, and runs onClose when
// that is set.
type appConn struct {
	net.Conn
	writes, closes atomic.Int32
	closeGate      chan struct{}
	onClose        func()
}

func (c *appConn) Write(b []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(b)
}

func (c *appConn) Close() error {
	c.closes.Add(1)
	if c.closeGate != nil {
		<-c.closeGate
	}
	if c.onClose != nil {
		c.onClose()
	}
	return c.Conn.Close()
}

// connectSlotFree reports whether no Connect attempt of c holds the connect
// slot.
func connectSlotFree(c *Client) bool {
	c.connectSlot.once.Do(func() { c.connectSlot.ch = make(chan struct{}, 1) })
	select {
	case c.connectSlot.ch <- struct{}{}:
		<-c.connectSlot.ch
		return true
	default:
		return false
	}
}

// bubbleBaseline is the set of goroutines of the calling goroutine's bubble.
type bubbleBaseline map[string]bool

func bubbleStacks() (self string, stacks map[string]string) {
	buf := make([]byte, 1<<16)
	head := string(buf[:runtime.Stack(buf, false)])
	self, _, _ = strings.Cut(head, " [")
	bubbleID := ""
	if i := strings.Index(head, "synctest bubble "); i >= 0 {
		bubbleID, _, _ = strings.Cut(head[i:], "]")
	}
	for {
		buf = make([]byte, 2*len(buf))
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
	}
	stacks = map[string]string{}
	for _, g := range strings.Split(string(buf), "\n\n") {
		id, rest, ok := strings.Cut(g, " [")
		state, _, _ := strings.Cut(rest, "]")
		if ok && bubbleID != "" && strings.Contains(state, bubbleID) && id != self {
			stacks[id] = g
		}
	}
	return self, stacks
}

func newBubbleBaseline() bubbleBaseline {
	_, stacks := bubbleStacks()
	base := bubbleBaseline{}
	for id := range stacks {
		base[id] = true
	}
	return base
}

// libraryGoroutines returns the goroutines of the bubble that are new since
// the baseline and were not started by the test or its peers, split into
// those executing application code (the innermost frame of this package is
// a method of an app… type: an abandoned callback) and the rest (library
// workers, which a test never excuses).
func (base bubbleBaseline) libraryGoroutines() (app, workers []string) {
	_, stacks := bubbleStacks()
	for id, g := range stacks {
		if base[id] || strings.Contains(g, "created by "+pkgPrefix+"Test") || strings.Contains(g, "(*pipePeers)") {
			continue
		}
		if inApplicationCode(g) {
			app = append(app, g)
		} else {
			workers = append(workers, g)
		}
	}
	return app, workers
}

const pkgPrefix = "github.com/otfabric/go-s7comm/client."

func inApplicationCode(stack string) bool {
	for _, line := range strings.Split(stack, "\n") {
		if strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "created by ") || !strings.HasPrefix(line, pkgPrefix) {
			continue
		}
		rest := strings.TrimPrefix(line, pkgPrefix)
		return strings.HasPrefix(rest, "(*app")
	}
	return false
}

// requireOnlyApplication fails unless exactly want goroutines of the client
// are left, each in application code.
func (base bubbleBaseline) requireOnlyApplication(t *testing.T, want int, when string) {
	t.Helper()
	app, workers := base.libraryGoroutines()
	if len(workers) > 0 {
		t.Fatalf("%d library goroutine(s) left %s:\n\n%s", len(workers), when, strings.Join(workers, "\n\n"))
	}
	if len(app) != want {
		t.Fatalf("%d goroutine(s) in application code %s, want %d:\n\n%s", len(app), when, want, strings.Join(app, "\n\n"))
	}
}

// appClient is a client with d as its Dialer, connected through dial 1.
func appClient(t *testing.T, d *appDialer, opts ...Option) *Client {
	t.Helper()
	c := New("plc", append([]Option{WithRackSlot(0, 1), WithDialer(d.appDial)}, opts...)...)
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// requireSession fails unless the session of dial n is in place.
func requireSession(t *testing.T, c *Client, n int32) {
	t.Helper()
	if got, want := c.PDUSize(), sessionPDU(n); got != want {
		t.Fatalf("PDU size %d, want %d of the session of dial %d", got, want, n)
	}
}

// startConnect runs Connect on a goroutine of the test and returns its
// outcome channel.
func startConnect(ctx context.Context, c *Client) <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.Connect(ctx) }()
	return done
}

// notYet fails if ch has a value.
func notYet[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("%s returned %v too early", what, v)
	default:
	}
}

// C1. While a replacing Connect's Dialer is held, and while the endpoint of
// the new connection holds its setup answer (no application code), every
// operation runs at once on the session in place and reaches the peer of
// that session. Released, Connect installs the new session and closes the
// old connection; the next operation uses the new one.
func TestC1OperationsUseTheSessionInPlaceDuringAConnect(t *testing.T) {
	for _, where := range []string{"Dialer", "setup answer"} {
		t.Run(where, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				d := newAppDialer(t)
				setupGate := make(chan struct{})
				if where == "Dialer" {
					d.hold[2] = true
				} else {
					d.setup = func(n int32, ref uint16) []byte {
						if n == 2 {
							<-setupGate
						}
						return buildS7SetupResponse(ref, sessionPDU(n))
					}
				}
				c := appClient(t, d, WithTimeout(time.Hour))
				release := sync.OnceFunc(func() { d.release(); close(setupGate) })
				t.Cleanup(release)

				reconnect := startConnect(context.Background(), c)
				synctest.Wait() // held in the Dialer, or waiting for the setup answer
				notYet(t, reconnect, "the replacing Connect")

				// The peer answers reads and SZL requests; the other kinds get
				// an answer this toy peer does not tailor, and fail as a refusal
				// or a protocol error. Each reaches the session in place.
				start := time.Now()
				for _, tc := range oneRequestCalls {
					before := d.writes(1)
					_, err := tc.call(context.Background(), c)
					if errors.Is(err, ErrNotConnected) || errors.Is(err, ErrClosed) || errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("%s during the Connect: %v", tc.name, err)
					}
					if d.writes(1) == before {
						t.Errorf("%s sent nothing on the session in place", tc.name)
					}
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Errorf("the operations took %v, want 0", elapsed)
				}
				for _, tc := range oneRequestCalls[:1] {
					if _, err := tc.call(context.Background(), c); err != nil {
						t.Errorf("%s during the Connect: %v", tc.name, err)
					}
				}
				requireSession(t, c, 1)

				release()
				if err := <-reconnect; err != nil {
					t.Fatalf("the replacing Connect: %v", err)
				}
				requireSession(t, c, 2)
				waitConnectIdle(t, c)
				if !d.closed(1) {
					t.Error("the old connection was not closed")
				}
				before := d.writes(2)
				if st, err := c.GetCPUState(context.Background()); err != nil || st != model.CPUStateRun {
					t.Errorf("GetCPUState after the Connect = %v, %v", st, err)
				}
				if d.writes(2) != before+1 {
					t.Error("the operation after the Connect did not use the new session")
				}
			})
		})
	}
}

// C1, C7. A replacement does not interrupt the operation in flight: the new
// session is set up while the old one waits for an answer, and Connect
// installs it only once that operation has ended, so the old connection is
// never closed under it. The wait is bounded by WithTimeout: when the
// operation does not end within it, Connect fails, closes the new
// connection and leaves the session in place, and the operation completes
// on it.
func TestAReplacementWaitsForTheOperationInFlight(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		name := "operation ends"
		if bounded {
			name = "operation outlasts the bound"
		}
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				d := newAppDialer(t)
				answer := make(chan struct{})
				arrived := make(chan struct{}, 1)
				var first atomic.Bool
				d.op = func(ref uint16, req []byte) []byte {
					if first.CompareAndSwap(false, true) {
						arrived <- struct{}{}
						<-answer
					}
					return answerReadsAndSZL(ref, req)
				}
				c := appClient(t, d, WithTimeout(time.Second))
				answerNow := sync.OnceFunc(func() { close(answer) })
				t.Cleanup(answerNow)

				type read struct {
					res *ReadResult
					err error
				}
				inFlight := make(chan read, 1)
				go func() {
					res, err := c.ReadDB(context.Background(), 1, 0, 2)
					inFlight <- read{res, err}
				}()
				<-arrived
				start := time.Now()
				reconnect := startConnect(context.Background(), c)
				if !bounded {
					synctest.Wait() // the new session is set up; Connect waits for the turn
					notYet(t, reconnect, "Connect")
					if d.closed(1) {
						t.Fatal("the old connection was closed under the operation in flight")
					}
					answerNow()
					if r := <-inFlight; r.err != nil || !r.res.OK() {
						t.Errorf("the operation in flight = %+v, %v; want it answered", r.res, r.err)
					}
					if err := <-reconnect; err != nil {
						t.Fatalf("Connect: %v", err)
					}
					requireSession(t, c, 2)
					waitConnectIdle(t, c)
					if !d.closed(1) {
						t.Error("the old connection was not closed after the operation")
					}
					return
				}
				err := <-reconnect
				if elapsed := time.Since(start); elapsed != time.Second {
					t.Errorf("Connect returned after %v, want the bound of 1s", elapsed)
				}
				if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "did not end within 1s") {
					t.Errorf("Connect = %v, want the bound on the operation in flight", err)
				}
				waitConnectIdle(t, c)
				if !d.closed(2) || d.closed(1) {
					t.Errorf("closed: old %v, new %v; want only the new connection closed", d.closed(1), d.closed(2))
				}
				requireSession(t, c, 1)
				answerNow()
				if r := <-inFlight; r.err != nil || !r.res.OK() {
					t.Errorf("the operation in flight = %+v, %v; want it answered", r.res, r.err)
				}
				if _, err := c.GetCPUState(context.Background()); err != nil {
					t.Errorf("the session in place after the failed Connect: %v", err)
				}
			})
		})
	}
}

// C2, C3. A Dialer may call its own client. A Connect with the context the
// Dialer received returns ErrInDialer at once. With another context, the
// re-entrant call is not detected: it waits for the connect slot its own
// Connect holds and returns ErrConnectInProgress after the bound of
// WithTimeout, not later, also under context.Background(). An operation
// runs on the session in place (a replacement), or returns ErrNotConnected
// at once (a first Connect); ConnectionInfo describes the session in place.
// The outer Connect then succeeds.
func TestC2ConnectFromItsOwnDialer(t *testing.T) {
	type outcome struct {
		err     error
		elapsed time.Duration
	}
	for _, tc := range []struct {
		name      string
		replacing bool
		call      func(ctx context.Context, c *Client) error
		check     func(o outcome) error
	}{
		{"Connect with the Dialer's context", true,
			func(ctx context.Context, c *Client) error { return c.Connect(ctx) },
			func(o outcome) error {
				if !errors.Is(o.err, ErrInDialer) || o.elapsed != 0 {
					return fmt.Errorf("%v after %v, want ErrInDialer at once", o.err, o.elapsed)
				}
				return nil
			}},
		{"Connect with context.Background", false,
			func(_ context.Context, c *Client) error { return c.Connect(context.Background()) },
			func(o outcome) error {
				if !errors.Is(o.err, ErrConnectInProgress) || o.elapsed != time.Second {
					return fmt.Errorf("%v after %v, want ErrConnectInProgress after the bound of 1s", o.err, o.elapsed)
				}
				return nil
			}},
		{"operation during a replacement", true,
			func(_ context.Context, c *Client) error {
				if info := c.ConnectionInfo(); info.PDUSize != 480 {
					return fmt.Errorf("ConnectionInfo %+v, want the session in place", info)
				}
				st, err := c.GetCPUState(context.Background())
				if err == nil && st != model.CPUStateRun {
					err = fmt.Errorf("state %v", st)
				}
				return err
			},
			func(o outcome) error {
				if o.err != nil || o.elapsed != 0 {
					return fmt.Errorf("%v after %v, want answered at once on the session in place", o.err, o.elapsed)
				}
				return nil
			}},
		{"operation during a first Connect", false,
			func(_ context.Context, c *Client) error { _, err := c.GetCPUState(context.Background()); return err },
			func(o outcome) error {
				if !errors.Is(o.err, ErrNotConnected) || o.elapsed != 0 {
					return fmt.Errorf("%v after %v, want ErrNotConnected at once", o.err, o.elapsed)
				}
				return nil
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				d := newAppDialer(t)
				var c *Client
				inner := make(chan outcome, 1)
				reenter := int32(1)
				if tc.replacing {
					reenter = 2
				}
				d.inDial = func(ctx context.Context, n int32) {
					if n == reenter {
						start := time.Now()
						err := tc.call(ctx, c)
						inner <- outcome{err, time.Since(start)}
					}
				}
				c = New("plc", WithRackSlot(0, 1), WithDialer(d.appDial), WithTimeout(time.Second))
				t.Cleanup(func() { _ = c.Close() })
				if tc.replacing {
					if err := c.Connect(context.Background()); err != nil {
						t.Fatalf("first Connect: %v", err)
					}
				}
				if err := c.Connect(context.Background()); err != nil {
					t.Fatalf("Connect whose Dialer re-entered: %v", err)
				}
				if err := tc.check(<-inner); err != nil {
					t.Errorf("the call from the Dialer: %v", err)
				}
				requireSession(t, c, reenter)
			})
		})
	}
}

// C5. While a held Dialer occupies the connect slot, another Connect fails
// within its budget: its context's error when that ends first,
// ErrConnectInProgress after the bound of WithTimeout otherwise, and
// ErrClosed at once when Close is called. Operations, another category, keep
// their capacity on the session in place.
func TestC5AnOccupiedConnectSlotRefusesWithinTheBudget(t *testing.T) {
	bubble(t, func(t *testing.T) {
		d := newAppDialer(t, 2)
		c := appClient(t, d, WithTimeout(2*time.Second))
		reconnect := startConnect(context.Background(), c)
		<-d.held

		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		start := time.Now()
		if err := c.Connect(ctx); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrConnectInProgress) || time.Since(start) != 500*time.Millisecond {
			t.Errorf("Connect with a context of 500ms = %v after %v", err, time.Since(start))
		}
		start = time.Now()
		if err := c.Connect(context.Background()); !errors.Is(err, ErrConnectInProgress) || time.Since(start) != 2*time.Second {
			t.Errorf("Connect = %v after %v, want ErrConnectInProgress after 2s", err, time.Since(start))
		}
		if _, err := c.GetCPUState(context.Background()); err != nil {
			t.Errorf("an operation while the slot is occupied: %v", err)
		}
		if d.dials.Load() != 2 {
			t.Errorf("%d dials, want 2: a waiting Connect dials nothing", d.dials.Load())
		}

		waiting := startConnect(context.Background(), c)
		synctest.Wait()
		notYet(t, waiting, "a Connect waiting for the slot")
		start = time.Now()
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if err := <-waiting; !errors.Is(err, ErrClosed) || time.Since(start) != 0 {
			t.Errorf("the waiting Connect = %v after %v, want ErrClosed at once", err, time.Since(start))
		}
		if err := <-reconnect; !errors.Is(err, ErrClosed) {
			t.Errorf("the held Connect = %v, want ErrClosed", err)
		}
	})
}

// C6. Repeated timeouts of Connects behind a Dialer that ignores its
// context leave one Dialer running, and the client's goroutines do not grow:
// the abandoned attempt keeps the connect slot until its Dialer returns, also
// across Close and a new Connect. Released, it installs nothing, closes its
// connection and frees the slot; the next Connect dials again and succeeds.
func TestC6RepeatedTimeoutsDoNotAccumulateDialers(t *testing.T) {
	bubble(t, func(t *testing.T) {
		d := newAppDialer(t, 2)
		c := appClient(t, d, WithTimeout(time.Hour))
		base := newBubbleBaseline()
		for i := range 10 {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			err := c.Connect(ctx)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Connect %d = %v, want context.DeadlineExceeded", i, err)
			}
			synctest.Wait()
			if n := d.dials.Load(); n != 2 {
				t.Fatalf("after %d timeouts: %d dials, want 2", i+1, n)
			}
			base.requireOnlyApplication(t, 1, fmt.Sprintf("after %d timeouts", i+1))
			requireSession(t, c, 1)
		}
		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := c.Connect(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Connect after Close = %v, want context.DeadlineExceeded behind the held Dialer", err)
		}
		synctest.Wait()
		if n := d.dials.Load(); n != 2 {
			t.Errorf("after Close and a new Connect: %d dials, want 2", n)
		}
		base.requireOnlyApplication(t, 1, "after Close and a new Connect")

		d.release()
		synctest.Wait()
		if !connectSlotFree(c) || !d.closed(2) {
			t.Fatalf("released: slot free %v, connection closed %v; want both", connectSlotFree(c), d.closed(2))
		}
		requireDisconnected(t, c)
		base.requireOnlyApplication(t, 0, "after the release")
		if err := c.Connect(context.Background()); err != nil {
			t.Fatalf("Connect after the release: %v", err)
		}
		requireSession(t, c, 3)
	})
}

// C7. A Dialer that returns after its Connect gave up installs nothing: not
// after the Connect's context ended (the session in place stays), not after
// Close (the client stays closed). The connection it returned is closed and
// the slot is freed.
func TestC7ALateDialerInstallsNothing(t *testing.T) {
	for _, end := range []string{"context", "Close"} {
		t.Run(end, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				d := newAppDialer(t, 2)
				c := appClient(t, d)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				reconnect := startConnect(ctx, c)
				<-d.held
				if end == "context" {
					cancel()
					if err := <-reconnect; !errors.Is(err, context.Canceled) {
						t.Errorf("Connect = %v, want context.Canceled", err)
					}
				} else {
					if err := c.Close(); err != nil {
						t.Errorf("Close: %v", err)
					}
					if err := <-reconnect; !errors.Is(err, ErrClosed) {
						t.Errorf("Connect = %v, want ErrClosed", err)
					}
				}
				d.release()
				synctest.Wait()
				if d.returned.Load() != 2 || !d.closed(2) || !connectSlotFree(c) {
					t.Fatalf("Dialer returned %d, late connection closed %v, slot free %v", d.returned.Load(), d.closed(2), connectSlotFree(c))
				}
				if end == "context" {
					requireSession(t, c, 1)
					if _, err := c.GetCPUState(context.Background()); err != nil {
						t.Errorf("the session in place: %v", err)
					}
				} else {
					requireDisconnected(t, c)
				}
			})
		})
	}
}

// C10. A Dialer that panics or ends its goroutine during a replacement,
// while operations run on the session in place: Connect returns the failure
// as an error, the session in place keeps working, and the connect slot is
// free for the next Connect.
func TestC10ADialerThatFailsFreesTheSlot(t *testing.T) {
	for _, f := range scanFailures {
		t.Run(f.name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				d := newAppDialer(t)
				c := appClient(t, d)
				d.inDial = func(_ context.Context, n int32) {
					if n == 2 {
						d.held <- n
						<-d.gate
						f.fail()
					}
				}
				reconnect := startConnect(context.Background(), c)
				<-d.held
				ops := make(chan error, 4)
				for range cap(ops) {
					go func() { _, err := c.GetCPUState(context.Background()); ops <- err }()
				}
				d.release()
				if err := <-reconnect; err == nil || !strings.Contains(err.Error(), f.want) {
					t.Errorf("Connect = %v, want %q", err, f.want)
				}
				for range cap(ops) {
					if err := <-ops; err != nil {
						t.Errorf("an operation on the session in place: %v", err)
					}
				}
				requireSession(t, c, 1)
				if err := c.Connect(context.Background()); err != nil {
					t.Fatalf("the next Connect: %v", err)
				}
				requireSession(t, c, 3)
			})
		})
	}
}

// C10. A connection from the Dialer whose Close panics or ends its
// goroutine: Close returns that failure as an error, and the client is
// closed and usable again.
func TestC10AConnectionCloseThatFails(t *testing.T) {
	for _, f := range scanFailures {
		t.Run(f.name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				d := newAppDialer(t)
				c := appClient(t, d)
				d.conn(1).onClose = f.fail
				err := c.Close()
				want := "close of the connection panicked"
				if f.name == "Goexit" {
					want = "close of the connection ended its goroutine"
				}
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("Close = %v, want %q", err, want)
				}
				requireDisconnected(t, c)
				if err := c.Connect(context.Background()); err != nil {
					t.Fatalf("Connect after Close: %v", err)
				}
			})
		})
	}
}

// C11. Close while a Dialer is held returns at once, and so does the
// Connect running it, with ErrClosed. The only goroutine of the client left
// is the one inside the Dialer, which keeps the connect slot (accounted).
// Released, it installs nothing, closes its connection, frees the slot and
// ends: no goroutine remains.
//
// Close of a connection from the Dialer whose Close blocks returns after
// the bound of WithTimeout with an error that matches
// context.DeadlineExceeded; the only goroutine left is the one inside that
// Close, and it ends when that Close returns.
func TestC11CloseLeavesOnlyTheHeldApplicationCode(t *testing.T) {
	t.Run("Dialer", func(t *testing.T) {
		bubble(t, func(t *testing.T) {
			d := newAppDialer(t, 2)
			c := appClient(t, d)
			base := newBubbleBaseline()
			reconnect := startConnect(context.Background(), c)
			<-d.held
			start := time.Now()
			if err := c.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
			if err := <-reconnect; !errors.Is(err, ErrClosed) || time.Since(start) != 0 {
				t.Errorf("Connect = %v after %v, want ErrClosed at once", err, time.Since(start))
			}
			synctest.Wait()
			base.requireOnlyApplication(t, 1, "after Close")
			if connectSlotFree(c) {
				t.Error("the connect slot is free while the abandoned Dialer runs")
			}
			d.release()
			synctest.Wait()
			base.requireOnlyApplication(t, 0, "after the release")
			if !connectSlotFree(c) || !d.closed(2) || !d.closed(1) {
				t.Errorf("slot free %v, late connection closed %v, old connection closed %v", connectSlotFree(c), d.closed(2), d.closed(1))
			}
			requireDisconnected(t, c)
		})
	})
	t.Run("connection Close", func(t *testing.T) {
		bubble(t, func(t *testing.T) {
			d := newAppDialer(t)
			c := appClient(t, d, WithTimeout(time.Second))
			gate := make(chan struct{})
			open := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(open)
			d.conn(1).closeGate = gate
			base := newBubbleBaseline()
			start := time.Now()
			err := c.Close()
			if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
				t.Errorf("Close = %v after %v, want context.DeadlineExceeded after 1s", err, time.Since(start))
			}
			synctest.Wait()
			base.requireOnlyApplication(t, 1, "after Close")
			requireDisconnected(t, c)
			open()
			synctest.Wait()
			base.requireOnlyApplication(t, 0, "after the release")
		})
	})
}
