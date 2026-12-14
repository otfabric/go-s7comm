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

	"github.com/otfabric/go-s7comm/wire"
)

// Connections closed on accept at the bound of the connections in their
// handshake are reported off the accept loop (policy 1.8, requirement 7;
// C1, C8). The tests run in a synctest bubble over in-memory pipes, as the
// admission tests do.

// refusalSink is the application's report of refusals at the bound of the
// handshakes: a Logger whose handler takes the Warn line, or an
// OnConnection. Every other record and event passes. A sink that is held
// blocks on its gate.
type refusalSink struct {
	gate    chan struct{}
	entered atomic.Int32
	mu      sync.Mutex
	counts  []int // Count of each event, or the "count" of each log line
}

func newRefusalSink() *refusalSink { return &refusalSink{gate: make(chan struct{})} }

func (s *refusalSink) take(n int) {
	s.entered.Add(1)
	<-s.gate
	s.mu.Lock()
	s.counts = append(s.counts, n)
	s.mu.Unlock()
}

func (s *refusalSink) release() {
	select {
	case <-s.gate:
	default:
		close(s.gate)
	}
}

// total returns the refusals reported and the reports.
func (s *refusalSink) total() (refusals, reports int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.counts {
		refusals += n
	}
	return refusals, len(s.counts)
}

// isRefusalLine reports whether r is the Warn line of a refusal at the
// bound of the handshakes.
func isRefusalLine(r slog.Record) bool {
	return r.Level == slog.LevelWarn && strings.Contains(r.Message, "handshake limit reached")
}

// refusalHandler is a slog.Handler that hands the refusal lines to its sink.
type refusalHandler struct{ sink *refusalSink }

func (h refusalHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h refusalHandler) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h refusalHandler) WithGroup(string) slog.Handler            { return h }
func (h refusalHandler) Handle(_ context.Context, r slog.Record) error {
	if !isRefusalLine(r) {
		return nil
	}
	n := 1 // a line without "count" reports one refusal
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "count" {
			n = int(a.Value.Int64())
		}
		return true
	})
	h.sink.take(n)
	return nil
}

// sinkConfig returns a Config whose Logger (logger true) or OnConnection
// reports refusals at the bound of the handshakes to sink.
func sinkConfig(sink *refusalSink, logger bool) Config {
	if logger {
		return Config{Logger: slog.New(refusalHandler{sink})}
	}
	return Config{OnConnection: func(ev ConnectionEvent) {
		if ev.State == ConnRefused && ev.Peer.Conn == 0 && errors.Is(ev.Err, ErrConnectionLimit) {
			n := 1 // an event without Count reports one refusal
			if c := countOf(ev); c > 0 {
				n = c
			}
			sink.take(n)
		}
	}}
}

// serveARequest connects from ip, sends Setup Communication and reads the
// answer; the result arrives on the returned channel.
func serveARequest(t *testing.T, ln *pipeListener, ip string) <-chan error {
	done := make(chan error, 1)
	go func() {
		conn, err := connectFrom(t, ln, ip)
		if err != nil {
			done <- err
			return
		}
		req, err := wire.EncodeSetupCommRequest(1, 1, 1, 480)
		if err == nil {
			err = conn.WriteTSDU(context.Background(), req)
		}
		if err == nil {
			_, err = conn.ReadTSDU(context.Background())
		}
		done <- err
	}()
	return done
}

// C1, C8. While the report of a refusal at the bound of the handshakes is
// held (a Logger that blocks on the refusal line, an OnConnection that
// blocks on the refusal), connections keep being accepted: further
// connections past the bound are closed on accept, and a client from
// another address is admitted and served.
func TestABlockedRefusalReportLeavesAcceptRunning(t *testing.T) {
	for _, logger := range []bool{true, false} {
		name := "OnConnection"
		if logger {
			name = "Logger"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sink := newRefusalSink()
				defer sink.release()
				srv, ln, serveResult := serving(t, sinkConfig(sink, logger))

				// The share of one source, then one past it: its report is
				// held.
				for range defaultShare + 1 {
					ln.dialFrom(t, deniedAddr)
				}
				synctest.Wait()
				if sink.entered.Load() != 1 {
					t.Fatalf("the report of the refusal was entered %d times, want 1", sink.entered.Load())
				}

				// More connections past the bound while the report is held.
				const more = 20
				var dialed atomic.Int32
				go func() {
					for range more {
						ln.dialFrom(t, deniedAddr)
						dialed.Add(1)
					}
				}()
				synctest.Wait()
				if n := dialed.Load(); n != more {
					t.Errorf("%d of %d connections accepted while the report of a refusal was held, want all: the accept loop waits for the application", n, more)
				}

				// A client from another address is admitted and served.
				served := serveARequest(t, ln, otherAddr)
				synctest.Wait()
				select {
				case err := <-served:
					if err != nil {
						t.Errorf("a client from another address: %v", err)
					}
				default:
					t.Error("a client from another address was not admitted while the report of a refusal was held")
				}

				sink.release()
				synctest.Wait()
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// Every refusal at the bound of the handshakes is counted, and the reports
// add up to the count: those that arrive while a report is held are
// reported together once it returns (ConnectionEvent.Count, the "count" of
// the log line).
func TestRefusalsAreCountedExactly(t *testing.T) {
	for _, logger := range []bool{true, false} {
		name := "OnConnection"
		if logger {
			name = "Logger"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sink := newRefusalSink()
				defer sink.release()
				srv, ln, serveResult := serving(t, sinkConfig(sink, logger))

				for range defaultShare + 1 {
					ln.dialFrom(t, deniedAddr)
				}
				synctest.Wait()
				const more = 37
				for range more {
					ln.dialFrom(t, deniedAddr)
				}
				synctest.Wait()
				if got := srv.HandshakeRefusals(); got != more+1 {
					t.Errorf("HandshakeRefusals = %d while a report is held, want %d", got, more+1)
				}

				sink.release()
				synctest.Wait()
				refusals, reports := sink.total()
				if refusals != more+1 || reports != 2 {
					t.Errorf("%d refusals in %d reports, want %d in 2: the first, then those that arrived while it was held", refusals, reports, more+1)
				}

				// One more is reported on its own.
				ln.dialFrom(t, deniedAddr)
				synctest.Wait()
				if refusals, reports := sink.total(); refusals != more+2 || reports != 3 {
					t.Errorf("%d refusals in %d reports, want %d in 3", refusals, reports, more+2)
				}
				if got := srv.HandshakeRefusals(); got != more+2 {
					t.Errorf("HandshakeRefusals = %d, want %d", got, more+2)
				}

				_ = srv.Close()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// reporterEnded reports whether both reporter goroutines, of the facts and
// of the log lines, have ended.
func reporterEnded(srv *Server) bool {
	for _, r := range []*refusals{srv.refused, srv.refusedLog} {
		select {
		case <-r.done:
		default:
			return false
		}
	}
	return true
}

// OBS-R03 (policy 1.11). The facts of refusals at the bound of the
// handshakes and their log lines have reporters of their own: a Logger held
// on the refusal line (an ordinary consumer) does not hold back the facts,
// and OnConnection held on a refusal does not hold back the lines. Under a
// flood of refusals the free one reports every refusal, with Count adding
// up to HandshakeRefusals, and the held one reports what it counted in one
// report once released.
func TestARefusalReporterHeldLeavesTheOtherReporting(t *testing.T) {
	for _, heldLogger := range []bool{true, false} {
		name := "Logger held"
		if !heldLogger {
			name = "OnConnection held"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				held, free := newRefusalSink(), newRefusalSink()
				defer held.release()
				free.release()
				logSink, factSink := free, held
				if heldLogger {
					logSink, factSink = held, free
				}
				cfg := sinkConfig(factSink, false)
				cfg.Logger = sinkConfig(logSink, true).Logger
				srv, ln, serveResult := serving(t, cfg)

				for range defaultShare + 1 {
					ln.dialFrom(t, deniedAddr)
				}
				synctest.Wait()
				if held.entered.Load() != 1 {
					t.Fatalf("the held report was entered %d times, want 1", held.entered.Load())
				}
				const more = 50
				for range more {
					ln.dialFrom(t, deniedAddr)
					synctest.Wait()
				}
				if refusals, reports := free.total(); refusals != more+1 || reports != more+1 {
					t.Errorf("free reporter: %d refusals in %d reports while the other was held, want %d in %d", refusals, reports, more+1, more+1)
				}
				if got := srv.HandshakeRefusals(); got != more+1 {
					t.Errorf("HandshakeRefusals = %d, want %d", got, more+1)
				}

				held.release()
				synctest.Wait()
				if refusals, reports := held.total(); refusals != more+1 || reports != 2 {
					t.Errorf("held reporter: %d refusals in %d reports once released, want %d in 2", refusals, reports, more+1)
				}
				_ = srv.Close()
				if !reporterEnded(srv) {
					t.Error("a reporter still runs after Close returned")
				}
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// C11. Close ends the reporter: an idle reporter has ended when Close
// returns; a reporter held in the application's code is not waited for, and
// ends once that code returns, reporting nothing more. Refusals are still
// counted.
func TestCloseEndsTheRefusalReporter(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sink := newRefusalSink()
			sink.release()
			srv, ln, serveResult := serving(t, sinkConfig(sink, false))
			for range defaultShare + 1 {
				ln.dialFrom(t, deniedAddr)
			}
			synctest.Wait()
			if refusals, _ := sink.total(); refusals != 1 {
				t.Fatalf("%d refusals reported, want 1", refusals)
			}
			_ = srv.Close()
			if !reporterEnded(srv) {
				t.Error("the reporter still runs after Close returned")
			}
			synctest.Wait() // the connections' own OnConnection calls return
			if n := srv.AbandonedCallbacks(); n != 0 {
				t.Errorf("AbandonedCallbacks = %d after Close with an idle reporter, want 0", n)
			}
			requireClosed(t, srv, serveResult)
		})
	})
	t.Run("held", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sink := newRefusalSink()
			defer sink.release()
			srv, ln, serveResult := serving(t, sinkConfig(sink, false))
			for range defaultShare + 1 {
				ln.dialFrom(t, deniedAddr)
			}
			synctest.Wait() // the first refusal's report is held
			ln.dialFrom(t, deniedAddr)
			ln.dialFrom(t, deniedAddr)
			synctest.Wait()
			closed := make(chan struct{})
			go func() {
				_ = srv.Close()
				close(closed)
			}()
			synctest.Wait()
			select {
			case <-closed:
			default:
				t.Fatal("Close waits for a report held in OnConnection")
			}
			if reporterEnded(srv) {
				t.Error("the reporter ended while its report was held")
			}
			if n := srv.AbandonedCallbacks(); n != 1 {
				t.Errorf("AbandonedCallbacks = %d while the reporter is held in OnConnection after Close, want 1", n)
			}
			sink.release()
			synctest.Wait()
			if n := srv.AbandonedCallbacks(); n != 0 {
				t.Errorf("AbandonedCallbacks = %d once the reporter returned, want 0", n)
			}
			if !reporterEnded(srv) {
				t.Error("the reporter still runs once its report returned after Close")
			}
			if refusals, reports := sink.total(); refusals != 1 || reports != 1 {
				t.Errorf("%d refusals in %d reports, want the first only: nothing is reported after Close", refusals, reports)
			}
			if got := srv.HandshakeRefusals(); got != 3 {
				t.Errorf("HandshakeRefusals = %d, want 3", got)
			}
			requireClosed(t, srv, serveResult)
		})
	})
}

// C11 for the lines' reporter: one held in the Logger after Close is
// counted by AbandonedCallbacks until it returns, and Close does not wait
// for it.
func TestCloseDoesNotWaitForARefusalLineHeldInTheLogger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := newRefusalSink()
		defer sink.release()
		srv, ln, serveResult := serving(t, sinkConfig(sink, true))
		for range defaultShare + 1 {
			ln.dialFrom(t, deniedAddr)
		}
		synctest.Wait() // the refusal line is held in the Logger
		_ = srv.Close()
		synctest.Wait()
		if n := srv.AbandonedCallbacks(); n != 1 {
			t.Errorf("AbandonedCallbacks = %d while the lines' reporter is held in the Logger after Close, want 1", n)
		}
		sink.release()
		synctest.Wait()
		if n := srv.AbandonedCallbacks(); n != 0 {
			t.Errorf("AbandonedCallbacks = %d once the Logger returned, want 0", n)
		}
		if !reporterEnded(srv) {
			t.Error("a reporter still runs once the Logger returned after Close")
		}
		requireClosed(t, srv, serveResult)
	})
}

// C10. A report that panics is recovered and the next one is delivered; a
// report that ends its goroutine (runtime.Goexit) ends the reporter, and
// refusals are still counted and accepted.
func TestAFailingRefusalReport(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func()
		next bool // the next refusal is reported
	}{
		{"panic", func() { panic("observer failed") }, true},
		{"Goexit", runtime.Goexit, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				srv, ln, serveResult := serving(t, Config{OnConnection: func(ev ConnectionEvent) {
					if ev.State == ConnRefused && ev.Peer.Conn == 0 {
						if calls.Add(1) == 1 {
							tc.fail()
						}
					}
				}})
				for range defaultShare + 1 {
					ln.dialFrom(t, deniedAddr)
				}
				synctest.Wait()
				ln.dialFrom(t, deniedAddr)
				synctest.Wait()
				want := int32(1)
				if tc.next {
					want = 2
				}
				if got := calls.Load(); got != want {
					t.Errorf("OnConnection told of %d refusals, want %d", got, want)
				}
				if got := srv.HandshakeRefusals(); got != 2 {
					t.Errorf("HandshakeRefusals = %d, want 2", got)
				}
				if err := <-serveARequest(t, ln, otherAddr); err != nil {
					t.Errorf("a client from another address: %v", err)
				}
				_ = srv.Close()
				requireClosed(t, srv, serveResult)
			})
		})
	}
}

// countOf returns ev.Count (a seam: the behaviour tests above also build on
// releases without the field, where it is 0).
func countOf(ev ConnectionEvent) int { return ev.Count }

// The reporter's own edges: closed twice, and a wake-up that finds it
// stopped (Close came between the wake-up and the report) reports nothing.
func TestRefusalReporterEdges(t *testing.T) {
	r := newRefusals()
	r.close()
	r.close()
	reported := 0
	r.pending = 1
	if r.deliver(func(int, net.Addr) { reported++ }) {
		t.Error("deliver after close = true, want false: the reporter ends")
	}
	if reported != 0 {
		t.Errorf("reported %d times after close, want 0", reported)
	}
}
