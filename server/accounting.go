// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
)

// Accounting of the connection goroutines for Close. A connection goroutine
// is counted live from addConn until it ends (endGoroutine), and busy while
// it runs library code. Every call of application code on it (Admit, the
// hooks, the observers, the Logger through appHandler) is bracketed by
// enterApp and leaveApp, which take it out of busy for the call. Close
// waits until busy is 0: every live goroutine is then inside application
// code, and is abandoned. Library code on a connection goroutine never
// blocks once Close has closed its connection, so that wait is bounded.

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

// waitLibrary waits until no connection goroutine runs library code.
func (s *Server) waitLibrary() {
	s.acctMu.Lock()
	for s.busy > 0 {
		s.acctCond.Wait()
	}
	s.acctMu.Unlock()
}

// AbandonedCallbacks returns, once Close has been called, the goroutines
// still running that Close did not wait for: connection goroutines that
// were running application code (Config.Admit, a hook, an observer or the
// Logger) when Close returned, those closing a connection refused at the
// bound of the handshakes, and the goroutine that reports connections
// closed on accept, while it is in the Logger or OnConnection. Each ends
// soon after that code returns. Zero before Close, and once every such
// goroutine has ended. A test, or a host that must know when no code of
// the server runs any more, polls it after Close. Since v0.23.0.
func (s *Server) AbandonedCallbacks() int {
	if !s.isClosed() {
		return 0
	}
	s.acctMu.Lock()
	n := s.live
	s.acctMu.Unlock()
	if s.refused.running() {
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
