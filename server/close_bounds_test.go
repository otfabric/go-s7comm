// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// What Close waits for is bounded (policy 1.10, CONC-R01/R02; rows C1, C5,
// C10, C11). The tests run in a synctest bubble over in-memory pipes:
//
//   - the value of a panic in application code is rendered without
//     calling its methods, and the error Admit returns is inspected as
//     application code, so Close does not wait for either;
//   - the Logger's line about a listener is written by the server's
//     reporter goroutine, with a bounded queue that counts what it drops;
//   - Close closes the application's listeners and connections
//     concurrently and waits for them, and for the connection goroutines,
//     at most Config.CloseTimeout; what still runs then is counted in
//     AbandonedCallbacks.

// blockingValue is a panic value, or an error, of the application whose
// methods hold on the gate: String and Error, and Is (errors.Is).
type blockingValue struct{ g *appGate }

func (v *blockingValue) String() string    { v.g.appHold(); return "blocking value" }
func (v *blockingValue) Error() string     { v.g.appHold(); return "blocking value" }
func (v *blockingValue) Is(err error) bool { v.g.appHold(); return false }

// panicCases are the places where application code that panics is
// recovered on a connection goroutine.
func panicCases(v *blockingValue) []appCase {
	return []appCase{
		{"Admit", stageConnect, func(*appGate) Config {
			return Config{Admit: func(context.Context, Peer) error { panic(v) }}
		}},
		{"OnConnection", stageConnect, func(*appGate) Config {
			return Config{OnConnection: func(ev ConnectionEvent) {
				if ev.State == ConnOpened {
					panic(v)
				}
			}}
		}},
		{"OnRequest", stageSetup, func(*appGate) Config {
			return Config{OnRequest: func(RequestEvent) { panic(v) }}
		}},
		{"CheckRead", stageRead, func(*appGate) Config {
			return Config{CheckRead: func(Item) byte { panic(v) }}
		}},
		{"CheckReadContext", stageRead, func(*appGate) Config {
			return Config{CheckReadContext: func(context.Context, Item) byte { panic(v) }}
		}},
		{"OnWrite", stageWrite, func(*appGate) Config {
			return Config{OnWrite: func(context.Context, Item, []byte) byte { panic(v) }}
		}},
	}
}

// recordSink is a slog.Handler that keeps the "panic" attribute of every
// record.
type recordSink struct {
	mu     sync.Mutex
	panics []string
}

func (s *recordSink) Enabled(context.Context, slog.Level) bool { return true }
func (s *recordSink) WithAttrs([]slog.Attr) slog.Handler       { return s }
func (s *recordSink) WithGroup(string) slog.Handler            { return s }
func (s *recordSink) Handle(_ context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "panic" {
			s.mu.Lock()
			s.panics = append(s.panics, a.Value.String())
			s.mu.Unlock()
		}
		return true
	})
	return nil
}

// C10, C11. A panic value whose methods block is rendered by its type:
// none of its methods is called, the panic is contained as before, and
// Close returns at once.
func TestC11CloseDoesNotWaitForABlockingPanicValue(t *testing.T) {
	for _, tc := range panicCases(nil) {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newAppGate()
				defer g.release()
				v := &blockingValue{g: g}
				var tcase appCase
				for _, c := range panicCases(v) {
					if c.name == tc.name {
						tcase = c
					}
				}
				cfg := tcase.cfg(g)
				sink := &recordSink{}
				cfg.Logger = slog.New(sink)
				var refusal atomic.Value
				if cfg.OnConnection == nil {
					cfg.OnConnection = func(ev ConnectionEvent) {
						if ev.State == ConnRefused {
							refusal.Store(ev.Err)
						}
					}
				}
				srv, ln, serveResult := serving(t, cfg)
				drive(t, ln, deniedAddr, tcase.stage)
				synctest.Wait()
				if g.wasEntered() {
					t.Errorf("a method of the panic value of %s was called", tc.name)
				}
				closed := closeInBackground(srv)
				synctest.Wait()
				select {
				case err := <-closed:
					if err != nil {
						t.Errorf("Close = %v, want nil", err)
					}
				default:
					t.Fatalf("Close waits while the panic value of %s is rendered", tc.name)
				}
				const want = "panic value of type *server.blockingValue"
				if tc.name == "Admit" {
					err, _ := refusal.Load().(error)
					if !errors.Is(err, ErrDecisionFailed) || !strings.Contains(err.Error(), want) {
						t.Errorf("refusal = %v, want ErrDecisionFailed naming %q", err, want)
					}
				} else {
					sink.mu.Lock()
					panics := append([]string(nil), sink.panics...)
					sink.mu.Unlock()
					if len(panics) == 0 || panics[0] != want {
						t.Errorf("logged panics %q, want %q", panics, want)
					}
				}
				g.release()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// C1, C11. The error Admit returns is the application's: errors.Is runs
// its Is method as application code. While that method is held, another
// client is served, Close returns at once and counts the goroutine; once
// it returns the connection is refused and every goroutine ends.
func TestC11CloseDoesNotWaitForABlockingAdmitError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newAppGate()
		defer g.release()
		v := &blockingValue{g: g}
		srv, ln, serveResult := serving(t, Config{Admit: func(_ context.Context, p Peer) error {
			if sourceOf(p.Remote) == deniedAddr {
				return v
			}
			return nil
		}})
		refused := drive(t, ln, deniedAddr, stageConnect)
		synctest.Wait()
		if !g.wasEntered() {
			t.Fatal("errors.Is did not call the Is method of Admit's error")
		}
		if err := <-drive(t, ln, otherAddr, stageSetup); err != nil {
			t.Errorf("another client while the error is inspected: %v", err)
		}
		closed := closeInBackground(srv)
		synctest.Wait()
		select {
		case err := <-closed:
			if err != nil {
				t.Errorf("Close = %v, want nil", err)
			}
		default:
			t.Fatal("Close waits while Admit's error is inspected")
		}
		if got := srv.AbandonedCallbacks(); got != 1 {
			t.Errorf("AbandonedCallbacks = %d, want 1: the goroutine inspecting Admit's error", got)
		}
		requireOnlyHeldApplicationCode(t, "Admit's error")
		g.release()
		synctest.Wait()
		if err := <-refused; err == nil {
			t.Error("the client refused by Admit was admitted")
		}
		if got := srv.AbandonedCallbacks(); got != 0 {
			t.Errorf("AbandonedCallbacks once released = %d, want 0", got)
		}
		requireClosed(t, srv, serveResult)
	})
}

// listeningGate is a slog.Handler that holds the line about a listener on
// its gate, and counts every such line.
type listeningGate struct {
	g     *atomic.Pointer[appGate]
	lines *atomic.Int32
	fail  func()
}

// newListeningGate returns a listeningGate on a new gate, and that gate.
func newListeningGate(fail func()) (listeningGate, *appGate) {
	g := newAppGate()
	h := listeningGate{g: new(atomic.Pointer[appGate]), lines: new(atomic.Int32), fail: fail}
	h.g.Store(g)
	return h, g
}

func (h listeningGate) Enabled(context.Context, slog.Level) bool { return true }
func (h listeningGate) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h listeningGate) WithGroup(string) slog.Handler            { return h }
func (h listeningGate) Handle(_ context.Context, r slog.Record) error {
	if r.Message != "s7 server listening" {
		return nil
	}
	h.lines.Add(1)
	if h.fail != nil {
		h.fail()
	}
	h.g.Load().appHold()
	return nil
}

// C1, C11. The Logger's line about a listener does not run on the accept
// loop: while it is held, a client is accepted and served. Close does not
// wait for it and counts it; released, nothing is left.
func TestC1ABlockedListeningLineLeavesClientsServed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, g := newListeningGate(nil)
		defer g.release()
		srv, ln, serveResult := serving(t, Config{Logger: slog.New(h)})
		served := drive(t, ln, otherAddr, stageSetup)
		synctest.Wait()
		if !g.wasEntered() {
			t.Fatal("the line about the listener was not logged")
		}
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("a client while the Logger is held: %v", err)
			}
		default:
			t.Fatal("no client is accepted while the Logger holds the line about the listener")
		}
		closed := closeInBackground(srv)
		synctest.Wait()
		select {
		case err := <-closed:
			if err != nil {
				t.Errorf("Close = %v, want nil", err)
			}
		default:
			t.Fatal("Close waits for the held Logger")
		}
		if got := srv.AbandonedCallbacks(); got != 1 {
			t.Errorf("AbandonedCallbacks = %d, want 1: the reporter in the Logger", got)
		}
		requireOnlyHeldApplicationCode(t, "Logger")
		g.release()
		synctest.Wait()
		if got := srv.AbandonedCallbacks(); got != 0 {
			t.Errorf("AbandonedCallbacks once released = %d, want 0", got)
		}
		requireClosed(t, srv, serveResult)
	})
}

// C5. The lines about listeners wait for the Logger in a bounded queue:
// past maxNotices, a line is dropped and counted; those still queued at
// Close are dropped and counted too. No line is lost uncounted.
func TestC5ListeningLinesAreBoundedAndCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, g := newListeningGate(nil)
		defer g.release()
		srv, _, serveResult := serving(t, Config{Logger: slog.New(h)})
		synctest.Wait()
		if !g.wasEntered() {
			t.Fatal("the line about the first listener was not logged")
		}
		const extra = 3
		results := make([]chan error, 0, maxNotices+extra)
		for range maxNotices + extra {
			done := make(chan error, 1)
			go func() { done <- srv.Serve(context.Background(), newPipeListener()) }()
			results = append(results, done)
		}
		synctest.Wait()
		if got := srv.DroppedLogRecords(); got != extra {
			t.Errorf("DroppedLogRecords = %d, want %d: the queue holds %d", got, extra, maxNotices)
		}
		g.release()
		synctest.Wait()
		if got := h.lines.Load(); got != 1+maxNotices {
			t.Errorf("%d lines logged, want %d", got, 1+maxNotices)
		}

		// Held again, then closed: the queued lines are dropped and counted.
		g2 := newAppGate()
		defer g2.release()
		h.g.Store(g2)
		for range 2 {
			done := make(chan error, 1)
			go func() { done <- srv.Serve(context.Background(), newPipeListener()) }()
			results = append(results, done)
		}
		synctest.Wait()
		if !g2.wasEntered() {
			t.Fatal("the first of the two lines was not logged")
		}
		_ = srv.Close()
		g2.release()
		requireClosed(t, srv, serveResult)
		// Queued or taken by the reporter with the held one, the second line
		// is not logged after Close: it is dropped and counted.
		if got := srv.DroppedLogRecords(); got != extra+1 {
			t.Errorf("DroppedLogRecords after Close = %d, want %d: the line behind the held one", got, extra+1)
		}
		if got := h.lines.Load(); got != 1+maxNotices+1 {
			t.Errorf("%d lines logged, want %d: none after Close", got, 1+maxNotices+1)
		}
		for _, r := range results {
			if err := <-r; !errors.Is(err, ErrServerClosed) {
				t.Errorf("Serve = %v, want ErrServerClosed", err)
			}
		}
	})
}

// C10. A Logger that ends its goroutine on the line about a listener ends
// the notices goroutine only: clients are served.
func TestC10ALoggerThatEndsTheNotices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, g := newListeningGate(runtime.Goexit)
		g.release()
		srv, ln, serveResult := serving(t, Config{Logger: slog.New(h)})
		if err := <-drive(t, ln, otherAddr, stageSetup); err != nil {
			t.Errorf("a client after the notices goroutine ended: %v", err)
		}
		synctest.Wait()
		if srv.notes.running() {
			t.Error("the notices goroutine runs after its Logger ended it")
		}
		// A line about a further listener is dropped and counted at once,
		// not left queued until Close.
		go func() { _ = srv.Serve(t.Context(), newPipeListener()) }()
		synctest.Wait()
		if n := srv.DroppedLogRecords(); n != 1 {
			t.Errorf("DroppedLogRecords = %d after the notices goroutine ended, want 1", n)
		}
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

// heldTransport is a connection of the application whose Close holds on a
// gate until it is released, every call. Read is its own method, so that a
// goroutine reading it shows it on its stack.
type heldTransport struct {
	net.Conn
	gate chan struct{}
}

func (c *heldTransport) Read(b []byte) (int, error) { return c.Conn.Read(b) }

func (c *heldTransport) Close() error {
	<-c.gate
	return c.Conn.Close()
}

// heldTransportListener hands out heldTransport connections.
type heldTransportListener struct {
	*pipeListener
	gate chan struct{}
}

func (l *heldTransportListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	return &heldTransport{Conn: c, gate: l.gate}, nil
}

// requireOnlyHeldTransport fails unless every goroutine of the bubble,
// apart from the test's and the bubble's own, is inside a method of a
// heldTransport.
func requireOnlyHeldTransport(t *testing.T) {
	t.Helper()
	buf := make([]byte, 1<<16)
	selfID, bubble := goroutineHeader(string(buf[:runtime.Stack(buf, false)]))
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, g := range strings.Split(string(buf), "\n\n") {
		id, b := goroutineHeader(g)
		switch {
		case b != bubble || id == selfID:
		case strings.Contains(g, "internal/synctest.Run(") || strings.Contains(g, "testing/synctest.testingSynctestTest("):
		case strings.Contains(g, ".(*heldTransport).Close(") || strings.Contains(g, ".(*heldTransport).Read("):
		default:
			t.Errorf("after Close, a goroutine outside the application's transport is left:\n%s", g)
		}
	}
}

// C11. Close with the Close of every connection held: the connections and
// the listener are closed concurrently, and Close returns after exactly
// Config.CloseTimeout. What still runs then (the held Closes, and the
// connection goroutines reading the connections they did not close) is
// counted in AbandonedCallbacks; released, every goroutine ends.
func TestC11CloseDoesNotWaitForAHeldTransportClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		defer open()
		const bound = time.Second
		srv, err := New(Config{CloseTimeout: bound})
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.RegisterDB(1, make([]byte, 16), AreaOptions{}); err != nil {
			t.Fatal(err)
		}
		ln := &heldTransportListener{pipeListener: newPipeListener(), gate: gate}
		serveResult := make(chan error, 1)
		go func() { serveResult <- srv.Serve(context.Background(), ln) }()
		const admitted = 3
		for range admitted {
			if err := <-drive(t, ln.pipeListener, otherAddr, stageSetup); err != nil {
				t.Fatalf("client: %v", err)
			}
		}
		ln.dialFrom(t, deniedAddr) // one in its handshake
		synctest.Wait()

		start := time.Now()
		var took time.Duration
		closed := make(chan error, 1)
		go func() {
			err := srv.Close()
			took = time.Since(start)
			closed <- err
		}()
		time.Sleep(2 * bound)
		select {
		case err := <-closed:
			if err != nil {
				t.Errorf("Close = %v, want nil", err)
			}
			if took != bound {
				t.Errorf("Close returned after %v, want %v", took, bound)
			}
		default:
			t.Fatalf("Close has not returned %v after it began, with the connections' Close held: want it back after %v", 2*bound, bound)
		}
		// The connections: a held Close each from Close, a goroutine reading
		// each; the one in its handshake: a second held Close from its
		// deadline watcher.
		const want = admitted + 1 + admitted + 1 + 1
		if got := srv.AbandonedCallbacks(); got != want {
			t.Errorf("AbandonedCallbacks = %d, want %d", got, want)
		}
		requireOnlyHeldTransport(t)
		open()
		synctest.Wait()
		if got := srv.AbandonedCallbacks(); got != 0 {
			t.Errorf("AbandonedCallbacks once released = %d, want 0", got)
		}
		requireClosed(t, srv, serveResult)
	})
}

// C11. Close returns after exactly its bound, also with the default bound.
func TestCloseTimeoutIsExact(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cfg   time.Duration
		bound time.Duration
	}{
		{"default", 0, DefaultCloseTimeout},
		{"set", 250 * time.Millisecond, 250 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gate := make(chan struct{})
				defer close(gate)
				srv, err := New(Config{CloseTimeout: tc.cfg})
				if err != nil {
					t.Fatal(err)
				}
				ln := &heldTransportListener{pipeListener: newPipeListener(), gate: gate}
				go func() { _ = srv.Serve(context.Background(), ln) }()
				if _, err := connectFrom(t, ln.pipeListener, otherAddr); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				start := time.Now()
				if err := srv.Close(); err != nil {
					t.Errorf("Close = %v", err)
				}
				if got := time.Since(start); got != tc.bound {
					t.Errorf("Close returned after %v, want %v", got, tc.bound)
				}
			})
		})
	}
}

// A negative CloseTimeout is refused.
func TestNegativeCloseTimeout(t *testing.T) {
	if _, err := New(Config{CloseTimeout: -time.Second}); err == nil {
		t.Error("New with a negative CloseTimeout succeeded")
	}
}

// panickyCloseListener panics in its first Close, after closing.
type panickyCloseListener struct {
	*pipeListener
	once sync.Once
}

func (l *panickyCloseListener) Close() error {
	_ = l.pipeListener.Close()
	l.once.Do(func() { panic("listener Close failed") })
	return nil
}

// C10. A listener whose Close panics when Close closes it: the panic is
// contained on the goroutine that closed it, Close returns nil and Serve
// returns ErrServerClosed.
func TestAListenerCloseThatPanics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv, err := New(Config{})
		if err != nil {
			t.Fatal(err)
		}
		ln := &panickyCloseListener{pipeListener: newPipeListener()}
		served := make(chan error, 1)
		go func() { served <- srv.Serve(context.Background(), ln) }()
		synctest.Wait()
		if err := srv.Close(); err != nil {
			t.Errorf("Close = %v", err)
		}
		if err := <-served; !errors.Is(err, ErrServerClosed) {
			t.Errorf("Serve = %v, want ErrServerClosed", err)
		}
	})
}

// panickyFailingListener has no connections: Accept fails at once.
type panickyFailingListener struct{ *panickyCloseListener }

var errAccept = errors.New("accept failed")

func (panickyFailingListener) Accept() (net.Conn, error) { return nil, errAccept }

// Serve closes its listener too. When that Close panics, first or alone,
// the panic is contained as in Close, and Serve returns its error.
func TestAListenerCloseThatPanicsInServe(t *testing.T) {
	for name, tc := range map[string]struct {
		closed bool
		want   error
	}{
		"after an error of Accept": {false, errAccept},
		"of a closed server":       {true, ErrServerClosed},
	} {
		t.Run(name, func(t *testing.T) {
			srv, err := New(Config{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = srv.Close() }()
			if tc.closed {
				_ = srv.Close()
			}
			ln := panickyFailingListener{&panickyCloseListener{pipeListener: newPipeListener()}}
			if err := srv.Serve(t.Context(), ln); !errors.Is(err, tc.want) {
				t.Errorf("Serve = %v, want %v", err, tc.want)
			}
		})
	}
}

// The lines about listeners: Close between two queued lines drops the
// second, and counts it.
func TestNoticesStopBetweenLines(t *testing.T) {
	var n *notices
	announced := 0
	n = newNotices(func(net.Listener) {
		announced++
		n.close()
	})
	n.started = true // no goroutine: deliver runs here
	n.queue = []net.Listener{newPipeListener(), newPipeListener()}
	if n.deliver() {
		t.Error("deliver after close = true, want false")
	}
	if announced != 1 || n.droppedCount() != 1 {
		t.Errorf("announced %d, dropped %d; want 1 and 1", announced, n.droppedCount())
	}
}
