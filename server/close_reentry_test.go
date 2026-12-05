// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Row C4 for the application's listener and connections: Close called from
// their Close, which the server runs as application code on a goroutine it
// counts, waits for that Close too, at most CloseTimeout. It returns within
// the bound, its own goroutine counted by AbandonedCallbacks, and no
// connection event or Logger line is reported after Close returned.

// reports records what the server reports, connection events and Logger
// records, with the remote address they are about.
type reports struct {
	mu    sync.Mutex
	about []string
}

func (r *reports) add(remote string) {
	r.mu.Lock()
	r.about = append(r.about, remote)
	r.mu.Unlock()
}

func (r *reports) since(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.about[n:]...)
}

func (r *reports) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.about)
}

func (r *reports) config(cfg Config) Config {
	cfg.OnConnection = func(ev ConnectionEvent) {
		remote := ""
		if ev.Peer.Remote != nil {
			remote = ev.Peer.Remote.String()
		}
		r.add(remote)
	}
	cfg.Logger = slog.New(reportHandler{r: r})
	return cfg
}

type reportHandler struct {
	r     *reports
	attrs []slog.Attr
}

func (reportHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h reportHandler) Handle(_ context.Context, rec slog.Record) error {
	remote := ""
	for _, a := range h.attrs {
		if a.Key == "remote" {
			remote = a.Value.String()
		}
	}
	h.r.add(remote)
	return nil
}

func (h reportHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return reportHandler{r: h.r, attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (h reportHandler) WithGroup(string) slog.Handler { return h }

// selfCall is what a Close of the server called from an application's
// Close saw: how long it took, AbandonedCallbacks and the reports when it
// returned.
type selfCall struct {
	took      time.Duration
	abandoned int
	reported  int
}

// closeFromApp calls Close of srv once, from the first application Close
// that runs it while armed, and records the call.
type closeFromApp struct {
	srv     *Server
	reports *reports
	armed   atomic.Bool
	calls   chan selfCall
}

func (a *closeFromApp) call() {
	if a.armed.CompareAndSwap(true, false) {
		start := time.Now()
		_ = a.srv.Close()
		a.calls <- selfCall{time.Since(start), a.srv.AbandonedCallbacks(), a.reports.count()}
	}
}

// reentrantListener is the application's listener whose Close, and whose
// connections' Close, call Close of the server.
type reentrantListener struct {
	*pipeListener
	app *closeFromApp
}

func (l *reentrantListener) Close() error {
	l.app.call()
	return l.pipeListener.Close()
}

func (l *reentrantListener) Accept() (net.Conn, error) {
	c, err := l.pipeListener.Accept()
	if err != nil {
		return nil, err
	}
	return reentrantConn{addrConn: c.(addrConn), app: l.app}, nil
}

type reentrantConn struct {
	addrConn
	app *closeFromApp
}

func (c reentrantConn) Close() error {
	c.app.call()
	return c.addrConn.Close()
}

// Close from the listener's Close at Close, from a connection's Close at
// Close, and from a connection's Close at its handshake deadline.
func TestC4CloseFromATransportCloseIsBoundedAndCounted(t *testing.T) {
	for _, from := range []string{"listener", "connection at Close", "connection at its deadline"} {
		t.Run(from, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &reports{}
				cfg := r.config(Config{HandshakeTimeout: time.Second, CloseTimeout: 5 * time.Second})
				srv, err := New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				app := &closeFromApp{srv: srv, reports: r, calls: make(chan selfCall, 1)}
				pl := newPipeListener()
				ln := &reentrantListener{pipeListener: pl, app: app}
				result := make(chan error, 1)
				go func() { result <- srv.Serve(t.Context(), ln) }()
				if from != "listener" {
					pl.dialFrom(t, "192.0.2.2") // in its handshake
				}
				synctest.Wait()
				var conn net.Conn
				if from != "listener" {
					srv.mu.Lock()
					for c := range srv.conns {
						conn = c
					}
					srv.mu.Unlock()
					if conn == nil {
						t.Fatal("no connection in its handshake")
					}
				}
				app.armed.Store(true)
				var reported int
				outer := time.Duration(-1)
				if from == "connection at its deadline" {
					time.Sleep(cfg.HandshakeTimeout)
				} else {
					start := time.Now()
					_ = srv.Close()
					outer = time.Since(start)
					reported = r.count()
				}
				self := <-app.calls
				if outer < 0 {
					reported = self.reported // the only Close is the one from the connection
				}
				t.Logf("Close from the application's Close: %v, AbandonedCallbacks %d; outer Close: %v", self.took, self.abandoned, outer)
				if self.took > cfg.CloseTimeout {
					t.Errorf("Close called from the application's Close returned after %v, want at most CloseTimeout (%v)", self.took, cfg.CloseTimeout)
				}
				if self.abandoned < 1 {
					t.Errorf("AbandonedCallbacks = %d when it returned, want its own Close counted", self.abandoned)
				}
				if outer > cfg.CloseTimeout {
					t.Errorf("Close returned after %v, want at most CloseTimeout (%v)", outer, cfg.CloseTimeout)
				}
				_ = srv.Close()
				time.Sleep(time.Hour)
				synctest.Wait()
				if after := r.since(reported); len(after) != 0 {
					t.Errorf("reported after Close: about %q, want nothing", after)
				}
				requireClosed(t, srv, result)
				if n := srv.AbandonedCallbacks(); n != 0 {
					t.Errorf("AbandonedCallbacks = %d once the Closes returned, want 0", n)
				}
			})
		})
	}
}
