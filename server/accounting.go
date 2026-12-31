// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"time"
)

// Accounting of the connection goroutines for Close. A connection goroutine
// is counted live from addConn until it ends (endGoroutine), and busy while
// it runs library code. Every call of application code on it (Admit, the
// error Admit returned, the hooks, the observers, the Logger through
// appHandler, the Close of its connection) is bracketed by enterApp and
// leaveApp, which take it out of busy for the call. closers counts the
// goroutines that run the Close of an application's listener or
// connection for Close, or for the deadline of a handshake. Close waits
// until busy and closers are 0, at most Config.CloseTimeout: every live
// goroutine is then inside application code, and is abandoned. Past the
// bound, what still runs (a Close that has not returned, a goroutine
// reading a connection whose Close has not returned) is abandoned too: a
// Close of the server called from the Close of an application's listener
// or connection is one of those, and returns at the bound, counted.

// startGoroutine counts a new connection goroutine. The caller holds mu.
func (s *Server) startGoroutine() {
	s.acctMu.Lock()
	s.live++
	s.busy++
	s.acctMu.Unlock()
}

// endGoroutine counts the end of a connection goroutine; deferred first, it
// runs last, also on a panic or runtime.Goexit.
func (s *Server) endGoroutine() {
	s.acctMu.Lock()
	s.live--
	s.busy--
	s.acctMu.Unlock()
	s.acctCond.Broadcast()
}

// enterApp counts the connection goroutine that calls it as running
// application code until leaveApp, which the caller defers.
func (s *Server) enterApp() {
	s.acctMu.Lock()
	s.busy--
	idle := s.busy == 0
	s.acctMu.Unlock()
	if idle {
		s.acctCond.Broadcast()
	}
}

func (s *Server) leaveApp() {
	s.acctMu.Lock()
	s.busy++
	s.acctMu.Unlock()
}

// startCloser counts a goroutine that closes an application's listener or
// connection until endCloser, which it defers.
func (s *Server) startCloser() {
	s.acctMu.Lock()
	s.closers++
	s.acctMu.Unlock()
}

func (s *Server) endCloser() {
	s.acctMu.Lock()
	s.closers--
	s.acctMu.Unlock()
	s.acctCond.Broadcast()
}

// closeApart closes c, an application's listener or connection, on a
// goroutine counted in closers. A panic of its Close is recovered there.
func (s *Server) closeApart(c io.Closer) {
	s.startCloser()
	go func() {
		defer s.endCloser()
		closeHere(c)
	}()
}

// closeHere closes c, an application's listener or connection, on the
// caller's goroutine. A panic of its Close is recovered.
func closeHere(c io.Closer) {
	defer func() { _ = recover() }()
	_ = c.Close()
}

// waitLibrary waits until no connection goroutine runs library code and
// no Close of an application's listener or connection runs, at most d.
func (s *Server) waitLibrary(d time.Duration) {
	expired := false
	timer := time.AfterFunc(d, func() {
		s.acctMu.Lock()
		expired = true
		s.acctMu.Unlock()
		s.acctCond.Broadcast()
	})
	defer timer.Stop()
	s.acctMu.Lock()
	for (s.busy > 0 || s.closers > 0) && !expired {
		s.acctCond.Wait()
	}
	s.acctMu.Unlock()
}

// AbandonedCallbacks returns, once Close has been called, the goroutines
// still running that Close did not wait for: connection goroutines that
// were running application code (Config.Admit, a hook, an observer, the
// Logger, a method of the error Admit returned, or the Close of their
// connection) when Close returned, or that were still reading a
// connection whose Close had not returned within Config.CloseTimeout;
// those closing a connection refused at the bound of the handshakes; the
// goroutines running the Close of an application's listener or connection
// that has not returned; the goroutine that writes the lines about
// listeners, while it is in the Logger; and the two goroutines that report
// connections closed on accept, one while it is in OnConnection, the other
// while it is in the Logger. Each ends
// soon after that code returns. Zero before Close, and once every such
// goroutine has ended. A test, or a host that must know when no code of
// the server runs any more, polls it after Close. Since v0.23.0; the
// Closes, the reading goroutines and the lines about listeners since v0.25.0.
func (s *Server) AbandonedCallbacks() int {
	if !s.isClosed() {
		return 0
	}
	s.acctMu.Lock()
	n := s.live + s.closers
	s.acctMu.Unlock()
	if s.refused.running() {
		n++
	}
	if s.refusedLog.running() {
		n++
	}
	if s.notes.running() {
		n++
	}
	return n
}

// appHandler runs the application's slog.Handler on a connection
// goroutine as application code (enterApp, leaveApp). A panic in it is
// recovered: the record is dropped (Enabled reports false, Handle returns
// the panic as its error), and WithAttrs and WithGroup keep the handler
// without them.
type appHandler struct {
	h slog.Handler
	s *Server
}

func (a appHandler) Enabled(ctx context.Context, l slog.Level) (on bool) {
	if a.s.afterClose() {
		return false // nothing is logged once Close has returned
	}
	a.s.enterApp()
	defer a.s.leaveApp()
	defer func() {
		if recover() != nil {
			on = false
		}
	}()
	return a.h.Enabled(ctx, l)
}

func (a appHandler) Handle(ctx context.Context, r slog.Record) (err error) {
	a.s.enterApp()
	defer a.s.leaveApp()
	defer func() {
		if p := recover(); p != nil {
			err = errHandlerPanicked
		}
	}()
	return a.h.Handle(ctx, r)
}

func (a appHandler) WithAttrs(attrs []slog.Attr) (h slog.Handler) {
	a.s.enterApp()
	defer a.s.leaveApp()
	h = a
	defer func() { _ = recover() }()
	return appHandler{h: a.h.WithAttrs(attrs), s: a.s}
}

func (a appHandler) WithGroup(name string) (h slog.Handler) {
	a.s.enterApp()
	defer a.s.leaveApp()
	h = a
	defer func() { _ = recover() }()
	return appHandler{h: a.h.WithGroup(name), s: a.s}
}

// errHandlerPanicked is what appHandler.Handle returns when the
// application's handler panicked.
var errHandlerPanicked = errors.New("s7 server: log handler panicked")

// connLogger is the logger of a connection goroutine, with the
// connection's remote address and number. The application's Logger runs
// as application code (appHandler); the default one is library code.
func (s *Server) connLogger(remote string, c *connection) *slog.Logger {
	base := s.cfg.Logger
	if s.appLog {
		base = slog.New(appHandler{h: base.Handler(), s: s})
	}
	return base.With("remote", remote, "conn", c.peer.Conn)
}

// cloneAddr returns a copy of a that the server owns: the callbacks of a
// connection share it (Peer.Remote, Item.Client), and nothing they do to it
// reaches the connection's own address. An address of a type other than
// those of package net is returned as it is.
func cloneAddr(a net.Addr) net.Addr {
	switch a := a.(type) {
	case *net.TCPAddr:
		if a == nil {
			return a
		}
		c := *a
		c.IP = slices.Clone(a.IP)
		return &c
	case *net.UDPAddr:
		if a == nil {
			return a
		}
		c := *a
		c.IP = slices.Clone(a.IP)
		return &c
	case *net.IPAddr:
		if a == nil {
			return a
		}
		c := *a
		c.IP = slices.Clone(a.IP)
		return &c
	case *net.UnixAddr:
		if a == nil {
			return a
		}
		c := *a
		return &c
	}
	return a
}
