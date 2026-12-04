// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/otfabric/go-s7comm/wire"
)

// Close and the application's code (policy 1.8, CONC-R01/R02; rows C1, C4,
// C10, C11). For each place where a connection goroutine runs application
// code (Admit, CheckRead, CheckReadContext, OnWrite, OnRequest,
// OnConnection, the Logger), the tests hold that code on a gate, inside a
// synctest bubble over in-memory pipes:
//
//   - C1: another client is admitted and answered, and the host reads and
//     writes, while it is held;
//   - C11: Close returns while it is held, counts it in AbandonedCallbacks,
//     and leaves no goroutine but the held one; once it returns its result
//     changes nothing and every goroutine ends;
//   - C4: Close called from it, directly or from a goroutine it waits for,
//     returns nil and does not wait for it.
//
// The bubble requires every goroutine it started to have ended when a test
// ends, so a goroutine the server leaves behind fails the test.

// appStage is how far the test client drives its connection to reach the
// application code under test.
type appStage int

const (
	stageConnect appStage = iota // the COTP handshake (Admit, OnConnection, the Logger)
	stageSetup                   // Setup Communication (OnRequest)
	stageRead                    // a Read Var job (CheckRead, CheckReadContext)
	stageWrite                   // a Write Var job (OnWrite)
)

// appGate holds the first call of the application code under test until
// released; later calls pass. Inside it, do runs first, if set.
type appGate struct {
	once     sync.Once
	entered  chan struct{}
	released chan struct{}
	calls    atomic.Int32
	do       func()
}

func newAppGate() *appGate {
	return &appGate{entered: make(chan struct{}), released: make(chan struct{})}
}

// appHold is the gated body of every application fake.
func (g *appGate) appHold() {
	if g.calls.Add(1) != 1 {
		return
	}
	close(g.entered)
	if g.do != nil {
		g.do()
	}
	<-g.released
}

func (g *appGate) release() { g.once.Do(func() { close(g.released) }) }

func (g *appGate) wasEntered() bool {
	select {
	case <-g.entered:
		return true
	default:
		return false
	}
}

// gateHandler is an slog.Handler that holds on the "s7 connection open"
// record.
type gateHandler struct{ g *appGate }

func (h gateHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h gateHandler) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h gateHandler) WithGroup(string) slog.Handler            { return h }
func (h gateHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Message == "s7 connection open" {
		h.g.appHold()
	}
	return nil
}

// appCase is one place where application code runs on a connection
// goroutine.
type appCase struct {
	name  string
	stage appStage
	cfg   func(g *appGate) Config
}

func appCases() []appCase {
	return []appCase{
		{"Admit", stageConnect, func(g *appGate) Config {
			return Config{Admit: func(context.Context, Peer) error { g.appHold(); return nil }}
		}},
		{"OnConnection", stageConnect, func(g *appGate) Config {
			return Config{OnConnection: func(ev ConnectionEvent) {
				if ev.State == ConnOpened {
					g.appHold()
				}
			}}
		}},
		{"Logger", stageConnect, func(g *appGate) Config {
			return Config{Logger: slog.New(gateHandler{g})}
		}},
		{"OnRequest", stageSetup, func(g *appGate) Config {
			return Config{OnRequest: func(ev RequestEvent) {
				if ev.Outcome == OutcomeSetup {
					g.appHold()
				}
			}}
		}},
		{"CheckRead", stageRead, func(g *appGate) Config {
			return Config{CheckRead: func(Item) byte { g.appHold(); return wire.RetCodeSuccess }}
		}},
		{"CheckReadContext", stageRead, func(g *appGate) Config {
			return Config{CheckReadContext: func(context.Context, Item) byte { g.appHold(); return wire.RetCodeSuccess }}
		}},
		{"OnWrite", stageWrite, func(g *appGate) Config {
			return Config{OnWrite: func(_ context.Context, _ Item, data []byte) byte {
				g.appHold()
				data[0] = 0x77
				return wire.RetCodeSuccess
			}}
		}},
	}
}

// drive connects from ip and drives the connection to stage, in a
// goroutine; the outcome arrives on the returned channel.
func drive(t *testing.T, ln *pipeListener, ip string, stage appStage) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- func() error {
			conn, err := connectFrom(t, ln, ip)
			if err != nil || stage == stageConnect {
				return err
			}
			ctx := context.Background()
			exchange := func(pdu []byte, err error) error {
				if err != nil {
					return err
				}
				if err := conn.WriteTSDU(ctx, pdu); err != nil {
					return err
				}
				_, err = conn.ReadTSDU(ctx)
				return err
			}
			if err := exchange(wire.EncodeSetupCommRequest(1, 1, 1, 480)); err != nil {
				return err
			}
			addr := wire.S7AnyAddress{Area: wire.AreaDB, DBNumber: 1, Start: 0, Size: 1}
			switch stage {
			case stageRead:
				return exchange(wire.EncodeReadVarRequest(2, []wire.S7AnyAddress{addr}))
			case stageWrite:
				return exchange(wire.EncodeWriteVarRequest(2, addr, []byte{0x55}))
			}
			return nil
		}()
	}()
	return done
}

// closeInBackground calls Close in a goroutine and returns its result
// channel.
// requireOnlyHeldApplicationCode fails unless every goroutine of the
// test's synctest bubble, apart from the test itself and the bubble's own,
// is inside the held application code (strict C11: no goroutine of the
// library is left, not even one that waits for that code).
func requireOnlyHeldApplicationCode(t *testing.T, name string) {
	t.Helper()
	buf := make([]byte, 1<<16)
	self := string(buf[:runtime.Stack(buf, false)])
	selfID, bubble := goroutineHeader(self)
	if bubble == "" {
		t.Fatal("requireOnlyHeldApplicationCode outside a synctest bubble")
	}
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	held := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		id, b := goroutineHeader(g)
		switch {
		case b != bubble || id == selfID:
		case strings.Contains(g, "internal/synctest.Run(") || strings.Contains(g, "testing/synctest.testingSynctestTest("):
		case strings.Contains(g, ".(*appGate).appHold("):
			held++
		default:
			t.Errorf("after Close with %s held, a goroutine other than the held code is left:\n%s", name, g)
		}
	}
	if held != 1 {
		t.Errorf("after Close, %d goroutines are inside the held %s, want 1", held, name)
	}
}

// goroutineHeader returns the id of the goroutine whose stack is g and
// the synctest bubble it belongs to ("" outside one).
func goroutineHeader(g string) (id, bubble string) {
	header, _, _ := strings.Cut(g, "\n")
	rest, ok := strings.CutPrefix(header, "goroutine ")
	if !ok {
		return "", ""
	}
	id, rest, _ = strings.Cut(rest, " ")
	if _, after, ok := strings.Cut(rest, "synctest bubble "); ok {
		bubble, _, _ = strings.Cut(after, "]")
	}
	return id, bubble
}

func closeInBackground(srv *Server) <-chan error {
	done := make(chan error, 1)
	go func() { done <- srv.Close() }()
	return done
}

// C1, C11. Application code held on a connection goroutine holds only that
// connection; Close does not wait for it and counts it; once it returns,
// nothing it decided is applied, and every goroutine ends.
func TestCloseAbandonsHeldApplicationCode(t *testing.T) {
	for _, tc := range appCases() {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newAppGate()
				defer g.release()
				srv, ln, serveResult := serving(t, tc.cfg(g))
				drive(t, ln, deniedAddr, tc.stage)
				synctest.Wait()
				if !g.wasEntered() {
					t.Fatalf("%s was not called", tc.name)
				}

				// C1: another client and the host are served meanwhile.
				if err := <-drive(t, ln, otherAddr, stageSetup); err != nil {
					t.Errorf("another client while %s is held: %v", tc.name, err)
				}
				if err := srv.Write(AreaDB, 1, 8, []byte{1}); err != nil {
					t.Errorf("host Write while %s is held: %v", tc.name, err)
				}
				if got := srv.AbandonedCallbacks(); got != 0 {
					t.Errorf("AbandonedCallbacks before Close = %d, want 0", got)
				}

				// C11: Close returns while the code is held, and counts it.
				closed := closeInBackground(srv)
				synctest.Wait()
				select {
				case err := <-closed:
					if err != nil {
						t.Errorf("Close = %v, want nil", err)
					}
				default:
					t.Fatalf("Close waits for %s, which is held", tc.name)
				}
				if got := srv.AbandonedCallbacks(); got != 1 {
					t.Errorf("AbandonedCallbacks after Close = %d, want 1: the goroutine held in %s", got, tc.name)
				}
				requireOnlyHeldApplicationCode(t, tc.name)

				g.release()
				synctest.Wait()
				if got := srv.AbandonedCallbacks(); got != 0 {
					t.Errorf("AbandonedCallbacks once %s returned = %d, want 0", tc.name, got)
				}
				if got, _ := srv.Read(AreaDB, 1, 0, 1); got[0] != 0 {
					t.Errorf("DB1 byte 0 = %#x after the late result, want 0: nothing is applied after Close", got[0])
				}
				if calls := g.calls.Load(); calls < 1 {
					t.Errorf("%s called %d times", tc.name, calls)
				}
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// C4. Close called from application code on a connection goroutine,
// directly or from a goroutine that code waits for, returns nil: it does
// not wait for the code that called it.
func TestCloseFromApplicationCode(t *testing.T) {
	for _, indirect := range []bool{false, true} {
		for _, tc := range appCases() {
			name := tc.name + "/direct"
			if indirect {
				name = tc.name + "/indirect"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					g := newAppGate()
					g.release() // the code returns once Close has
					var srv *Server
					closeErr := make(chan error, 1)
					g.do = func() {
						if indirect {
							closeErr <- <-closeInBackground(srv)
							return
						}
						closeErr <- srv.Close()
					}
					var serveResult <-chan error
					var ln *pipeListener
					srv, ln, serveResult = serving(t, tc.cfg(g))
					drive(t, ln, deniedAddr, tc.stage)
					synctest.Wait()
					select {
					case err := <-closeErr:
						if err != nil {
							t.Errorf("Close from %s = %v, want nil", tc.name, err)
						}
					default:
						t.Fatalf("Close called from %s did not return", tc.name)
					}
					if got := srv.AbandonedCallbacks(); got != 0 {
						t.Errorf("AbandonedCallbacks once %s returned = %d, want 0", tc.name, got)
					}
					requireClosed(t, srv, serveResult)
				})
			})
		}
	}
}

// C10. A Logger whose handler panics or ends its goroutine: a panic is
// recovered (the record is dropped) and the connection is served; a
// runtime.Goexit ends that connection only, which is released and
// reported.
func TestAFailingLoggerOnAConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fail   func()
		served bool
	}{
		{"panic", func() { panic("handler failed") }, true},
		{"Goexit", runtime.Goexit, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var once sync.Once
				var exited atomic.Bool
				h := funcHandler(func(r slog.Record) {
					if r.Message == "s7 connection open" {
						once.Do(tc.fail)
					}
				})
				srv, ln, serveResult := serving(t, Config{Logger: slog.New(h), OnConnection: func(ev ConnectionEvent) {
					if errors.Is(ev.Err, ErrCallbackExited) {
						exited.Store(true)
					}
				}})
				err := <-drive(t, ln, deniedAddr, stageSetup)
				if tc.served && err != nil {
					t.Errorf("the client of a connection whose Logger panicked: %v", err)
				}
				if !tc.served && err == nil {
					t.Error("the client of a connection whose Logger ended its goroutine was served")
				}
				synctest.Wait()
				if got := exited.Load(); got == tc.served {
					t.Errorf("ErrCallbackExited reported = %v, want %v", got, !tc.served)
				}
				if err := <-drive(t, ln, otherAddr, stageSetup); err != nil {
					t.Errorf("the next client: %v", err)
				}
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// funcHandler is an slog.Handler that calls f for each record.
type funcHandler func(slog.Record)

func (f funcHandler) Enabled(context.Context, slog.Level) bool { return true }
func (f funcHandler) WithAttrs([]slog.Attr) slog.Handler       { return f }
func (f funcHandler) WithGroup(string) slog.Handler            { return f }
func (f funcHandler) Handle(_ context.Context, r slog.Record) error {
	f(r)
	return nil
}

// A handler whose Enabled, WithAttrs or WithGroup panics drops its record
// or attributes; the connection is served.
func TestAppHandlerContainsPanics(t *testing.T) {
	srv, err := New(Config{Logger: slog.New(funcHandler(func(slog.Record) {}))})
	if err != nil {
		t.Fatal(err)
	}
	h := appHandler{h: panickyHandler{}, s: srv}
	if h.Enabled(context.Background(), slog.LevelInfo) {
		t.Error("Enabled of a panicking handler = true, want false")
	}
	if err := h.Handle(context.Background(), slog.Record{}); !errors.Is(err, errHandlerPanicked) {
		t.Errorf("Handle = %v, want errHandlerPanicked", err)
	}
	if got := h.WithAttrs([]slog.Attr{slog.Int("a", 1)}); got != slog.Handler(h) {
		t.Errorf("WithAttrs of a panicking handler = %v, want the handler unchanged", got)
	}
	if got := h.WithGroup("g"); got != slog.Handler(h) {
		t.Errorf("WithGroup of a panicking handler = %v, want the handler unchanged", got)
	}
	srv.acctMu.Lock()
	busy := srv.busy
	srv.acctMu.Unlock()
	if busy != 0 {
		t.Errorf("busy = %d after the handler's calls, want 0: every enterApp has its leaveApp", busy)
	}
}

type panickyHandler struct{}

func (panickyHandler) Enabled(context.Context, slog.Level) bool  { panic("Enabled") }
func (panickyHandler) Handle(context.Context, slog.Record) error { panic("Handle") }
func (panickyHandler) WithAttrs([]slog.Attr) slog.Handler        { panic("WithAttrs") }
func (panickyHandler) WithGroup(string) slog.Handler             { panic("WithGroup") }

// CheckRead and CheckReadContext together are refused.
func TestCheckReadAndCheckReadContextTogether(t *testing.T) {
	_, err := New(Config{
		CheckRead:        func(Item) byte { return wire.RetCodeSuccess },
		CheckReadContext: func(context.Context, Item) byte { return wire.RetCodeSuccess },
	})
	if err == nil {
		t.Error("New with CheckRead and CheckReadContext succeeded, want an error")
	}
}
