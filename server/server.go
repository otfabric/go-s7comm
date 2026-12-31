// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/otfabric/go-cotp"
)

// Bounds of Config.MaxPDUSize. Setup Communication grants the smaller of
// the client's request and Config.MaxPDUSize.
const (
	MinPDUSize        = 240
	MaxPDUSize        = 4096
	DefaultPDUSize    = 480
	DefaultMaxConns   = 32
	DefaultHandshake  = 5 * time.Second
	defaultMaxTPDULen = 1024
	// minPending is the least number of connections in their handshake
	// (pendingCapacity).
	minPending = 4
	// sourceShareDivisor makes the default share of one source an eighth
	// of the places for connections in their handshake: it takes at least
	// eight sources to fill them.
	sourceShareDivisor = 8
	// ipv6SourceBits is the prefix length that groups IPv6 sources:
	// unicast interface identifiers are 64 bits long (RFC 4291 section
	// 2.5.1), so a host, and every address it can take, lies in one /64.
	ipv6SourceBits = 64
)

// DefaultCloseTimeout is the bound of Close when Config.CloseTimeout is zero.
const DefaultCloseTimeout = 5 * time.Second

// ErrServerClosed is returned by Serve and ListenAndServe after Close.
var ErrServerClosed = errors.New("s7 server: closed")

// Config configures a Server. The zero value is valid.
type Config struct {
	// MaxPDUSize is the largest PDU size Setup Communication grants,
	// MinPDUSize..MaxPDUSize. Zero means DefaultPDUSize.
	MaxPDUSize int
	// MaxConnections is the number of admitted clients served at once. A
	// connection takes one of them once Admit (when set) has allowed it,
	// before the connection confirm; one allowed when all are taken is
	// refused with a COTP disconnect request, reason 1 (congestion at TSAP),
	// and reported with ErrConnectionLimit. Zero means DefaultMaxConns.
	//
	// Connections in their COTP handshake, not yet admitted, are counted
	// apart: as many as MaxConnections at once (at least 4), at most
	// MaxHandshakesPerSource of them from one source: an IPv4 address, or
	// an IPv6 /64, which holds every address one host can take. A
	// connection past the bound in all is closed on accept, one past its
	// source's share once its goroutine has read its address; both are
	// reported with ErrConnectionLimit. At most as many refused connections
	// are closed at once as there are places; a further one refused on
	// accept is queued, and closed once one of them returns, or at Close,
	// and one past its source's share keeps its place until then. At most
	// as many are queued as there are places: then Serve stops accepting
	// until one of them returns (Server.AcceptPauses), and new connections
	// wait in the listener. HandshakeTimeout bounds
	// how long one holds its place.
	MaxConnections int
	// MaxHandshakesPerSource is the number of connections in their COTP
	// handshake one source (an IPv4 address or an IPv6 /64) may have at
	// once, lingering ones (HandshakeTimeout) included. Zero means an
	// eighth of the places for connections in their handshake, at least
	// 1: 4 with the default MaxConnections, so it takes 8 sources to fill
	// them. A value above the places is the places. Raise it for a client
	// that opens many connections at once, at the cost of fewer sources
	// filling the places. Since v0.21.0.
	MaxHandshakesPerSource int
	// HandshakeTimeout bounds the COTP connect of a new client, the
	// reading of its address (RemoteAddr, which a listener may read from
	// the peer) and Admit included: at the deadline a connection still in
	// its handshake is
	// closed and its place given back, even while Admit is still running
	// on it; what Admit returns then refuses. Its goroutine lingers until
	// Admit returns and keeps its source's share. As many goroutines may
	// linger as connections may be in their handshake; while all of them
	// linger, a further connection at its deadline keeps its place for at
	// most one more HandshakeTimeout, then gives it back and lingers too
	// (since v0.26.0). Zero means DefaultHandshake.
	HandshakeTimeout time.Duration
	// IdleTimeout closes a connection that sends no request for this long,
	// or that does not take a response within this long. Zero means no limit.
	IdleTimeout time.Duration
	// CloseTimeout bounds Close: how long it waits for the Close of the
	// listeners and connections it closes (they may be the application's:
	// a crypto/tls connection's Close sends a close_notify alert, which can
	// take up to 5 s when the peer does not read) and for the connection
	// goroutines to leave library code. They are closed concurrently. Past
	// the bound, Close returns and counts what still runs in
	// Server.AbandonedCallbacks. Zero means DefaultCloseTimeout. Since
	// v0.25.0.
	CloseTimeout time.Duration
	// Logger receives connection and request diagnostics. Nil discards them.
	// It runs on a connection's goroutine as application code (Close does
	// not wait for it). The line about a listener that Serve starts on is
	// written by a goroutine of the server: such lines wait for it in a
	// queue of 16; past that, at Close, and once a Logger ended that
	// goroutine (runtime.Goexit), a line is dropped and counted
	// (Server.DroppedLogRecords).
	Logger *slog.Logger
	// Admit, when set, decides each connection once its COTP connection
	// request has been read, before the connection confirm is sent: nil
	// admits it, any other error refuses it with a COTP disconnect request,
	// reason 3 (address unknown) when the error matches ErrAddressUnknown and
	// 0 (not specified) otherwise. Nothing in Peer is authenticated: the
	// TSAPs are what the client claims. It runs on the connection's
	// goroutine, which holds a place among the connections in their
	// handshake (not one of MaxConnections) while it runs, for at most
	// HandshakeTimeout, with a context that HandshakeTimeout bounds and
	// Close and Disconnect end; Close does not wait for it (Server.AbandonedCallbacks).
	// A decision that
	// panics, or that admits after that context ended, refuses: the
	// connection is closed without a disconnect request. Unset, any TSAP is
	// admitted. Admit grants the connection, until it closes: it is not asked
	// again, and a connection is ended by Close only.
	Admit func(ctx context.Context, p Peer) error
	// CheckRead, when set, is asked for each read item that addresses a
	// registered area within its bounds (each range of a DBREAD item),
	// before its bytes are answered: a code other than wire.RetCodeSuccess
	// is the item's answer instead of the data (a DBREAD item takes the
	// first refused range's code). It runs with no lock held, and may call
	// Read and Write of the server; the bytes of the items it allows are
	// read once every item of the job has been asked, as one step, so the
	// answer holds what memory holds then. The client waits for the job's
	// answer while it runs, so it should return quickly; it holds only its
	// own connection. It may call Close: Close does not wait for it, and
	// counts it as abandoned (Server.AbandonedCallbacks) until it returns.
	// A CheckRead that panics, or that allows once Close has begun, refuses
	// the item with wire.RetCodeHWFault; after Close it is not asked.
	// CheckReadContext is the same hook with a context that Close ends; set
	// one of them, not both (New fails).
	CheckRead func(it Item) byte
	// CheckReadContext is CheckRead with a context: ctx ends when the server
	// is closed, and when the application ends the connection (Disconnect). Since v0.23.0.
	CheckReadContext func(ctx context.Context, it Item) byte
	// OnWrite, when set, is asked for each write item the server would
	// apply (a registered, writable area, within its bounds, data of the
	// addressed size), with no lock held: wire.RetCodeSuccess applies the
	// item; any other code is the item's answer and the area is left as it
	// was. data is the item's bytes as the client sent them (for a bit
	// item one byte, the bit in bit 0), a copy the hook may change: what it
	// leaves there is applied (a host whose source took another value than
	// the client sent). The client waits for the job's
	// answer while it runs; ctx ends when the server is closed, and when the
	// application ends the connection (Disconnect). The items of
	// a job are asked in their order, each applied before the next is
	// asked, so with OnWrite set a job does not change memory as one step.
	// It may call Read and Write of the server, and Close: Close ends ctx
	// and does not wait for the hook, which it counts as abandoned
	// (Server.AbandonedCallbacks) until it returns. An OnWrite that panics,
	// or that allows after ctx ended, refuses the item with
	// wire.RetCodeHWFault and the area is left as it was; once ctx has
	// ended it is not asked.
	//
	// The hooks run on the connection's goroutine. A hook that ends it with
	// runtime.Goexit closes that connection only, with nothing applied.
	OnWrite func(ctx context.Context, it Item, data []byte) byte
	// OnConnection, when set, is told each connection refused, opened and
	// closed (ConnectionEvent). OnRequest, when set, is told the outcome of
	// each PDU the server refuses or negotiates and of each item it refuses
	// or a hook decides (RequestEvent). Both run synchronously on the
	// connection's goroutine and must return at once. Connections closed on
	// accept at the bound of the handshakes are reported apart, off the
	// accept loop: by one goroutine of the server, which reports those
	// counted since its previous report as one event (ConnectionEvent.Count);
	// another writes their Warn line of the Logger the same way, so a Logger
	// that blocks does not hold back the events, nor OnConnection the lines
	// (since v0.27.0). While either goroutine is in the application's code,
	// refusals go on being counted (HandshakeRefusals) and are reported
	// together once it returns; Close does not wait for it there, and
	// nothing is reported after Close. Serve runs no application code for a
	// refusal. They run with no lock
	// held: they may call Read, Write and Close of the server (Close does
	// not wait for them: Server.AbandonedCallbacks). The facts of a Write Var job without
	// OnWrite are reported once the job is applied. A panic in them is
	// recovered and logged; neither their return nor a change to their
	// argument changes what the server does.
	OnConnection func(ConnectionEvent)
	OnRequest    func(RequestEvent)
}

// Item is one item of a client's job on a registered area, as
// Config.CheckRead and Config.OnWrite are asked about it. It is a
// description: changing it changes nothing the server does.
type Item struct {
	// Client is the remote address of the connection the job came on: a
	// network address, not an authenticated identity. It is Peer.Remote,
	// the server's copy, shared by the callbacks of the connection: treat
	// it as read-only.
	Client net.Addr
	// Conn and Seq key the job: the connection (Peer.Conn) and the PDU's
	// number on it (RequestEvent.Seq).
	Conn uint64
	Seq  uint64
	Area Area
	// DB is the data block number on AreaDB and 0 elsewhere.
	DB int
	// Start is the first byte addressed; on timers and counters 2n for
	// element n.
	Start int
	// Size is the number of bytes addressed: 1 for a bit item.
	Size int
	// Bit is the bit (0..7) of a bit item, -1 for any other item.
	Bit int
}

func (c Config) withDefaults() (Config, error) {
	if c.MaxPDUSize == 0 {
		c.MaxPDUSize = DefaultPDUSize
	}
	if c.MaxPDUSize < MinPDUSize || c.MaxPDUSize > MaxPDUSize {
		return c, fmt.Errorf("s7 server: MaxPDUSize %d not in %d..%d", c.MaxPDUSize, MinPDUSize, MaxPDUSize)
	}
	if c.MaxConnections == 0 {
		c.MaxConnections = DefaultMaxConns
	}
	if c.MaxConnections < 0 {
		return c, fmt.Errorf("s7 server: MaxConnections %d is negative", c.MaxConnections)
	}
	if c.HandshakeTimeout == 0 {
		c.HandshakeTimeout = DefaultHandshake
	}
	if c.CheckRead != nil && c.CheckReadContext != nil {
		return c, errors.New("s7 server: set CheckRead or CheckReadContext, not both")
	}
	if c.MaxHandshakesPerSource < 0 {
		return c, fmt.Errorf("s7 server: MaxHandshakesPerSource %d is negative", c.MaxHandshakesPerSource)
	}
	if c.HandshakeTimeout < 0 || c.IdleTimeout < 0 || c.CloseTimeout < 0 {
		return c, errors.New("s7 server: negative timeout")
	}
	if c.CloseTimeout == 0 {
		c.CloseTimeout = DefaultCloseTimeout
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	return c, nil
}

// Server answers S7 communication on ISO-on-TCP (RFC 1006) from memory it
// holds: Setup Communication, Read Var and Write Var on the registered areas.
// With values from SetIdentity, SetCPUState, SetSZL and SetBlocks it answers
// SZL reads and block counts, lists and info. Other jobs and user data get
// error 0x8104 (service not implemented). It accepts any rack, slot and TSAP unless
// Config.Admit decides otherwise.
type Server struct {
	cfg Config
	mem *memory
	eng engineering

	mu        sync.Mutex
	listeners map[net.Listener]struct{}
	conns     map[net.Conn]context.Context // each with the era that it began in
	// era is the context of the connections that begin now; it ends with Close and
	// when the application ends them (disconnectLocked).
	era         context.Context
	endEra      context.CancelFunc
	unreachable bool // SetReachable
	closed      bool
	// The connection goroutines, for Close (accounting.go): live counts
	// those addConn registered that have not ended, busy those of them
	// running library code rather than application code; closers counts
	// the goroutines closing an application's listener or connection.
	// Guarded by acctMu, which is taken inside mu (addConn) and never
	// across application code; acctCond signals a change of busy, live or
	// closers.
	acctMu sync.Mutex
	// closeReturned is set when a call of Close returns: from then on no
	// observer and not the application's Logger is called; what they
	// would have been told is counted in afterCloseCount (afterClose).
	closeReturned   atomic.Bool
	afterCloseCount atomic.Uint64
	acctCond        sync.Cond
	live            int
	busy            int
	closers         int
	// appLog is set when Config.Logger is the application's: its handler
	// is then run as application code (appHandler).
	appLog bool
	// sessions holds one token per admitted connection (MaxConnections).
	sessions chan struct{}
	// pending counts the connections in their handshake, in all and by
	// source (sourceOf), under mu: at most pendingCap, and pendingPerSource
	// from one source. pendingBy also counts lingering connections, whose
	// handshake ended at its deadline while their goroutine still runs;
	// lingering counts those: pendingCap of them at the deadline, and past
	// that those overdue (expire).
	pending          int
	pendingBy        map[string]int
	pendingCap       int
	pendingPerSource int
	lingering        int
	// refusing counts the refused connections being closed (refuseApart,
	// startRefusal), at most pendingCap, under mu; deferred holds those
	// refused while pendingCap were being closed, in their order: each
	// refusal that ends closes the first (endRefusal). placeCond, on mu,
	// signals a place or a refusal given back, an address read, a
	// handshake expired, and Close, to addConn and startRefusal.
	refusing  int
	deferred  []net.Conn // at most pendingCap: Serve does not accept meanwhile (waitQueue)
	placeCond sync.Cond
	// unresolved counts the connections in their handshake whose address
	// their goroutine has not read yet (takeShare), under mu: the share of
	// their source is not known, so addConn waits for them before it
	// refuses a connection at the bound. starting counts the connections
	// refused at their source's share that still hold their place, under
	// mu: while fewer than pendingCap refusals are being closed, each gives
	// its place back at once (startRefusal), so addConn waits for them too.
	unresolved int
	starting   int
	// hooks is the context Config.OnWrite runs with; Close ends it.
	hooks    context.Context
	endHooks context.CancelFunc

	nextConn atomic.Uint64
	// refused counts the connections closed on accept and reports them to
	// OnConnection; refusedLog writes their Warn line. Each has its own
	// goroutine, so a Logger that blocks does not hold back the facts
	// (policy 1.11, OBS-R03), nor an OnConnection that blocks the lines.
	refused    *refusals
	refusedLog *refusals
	// acceptPauses counts the waits of Serve for the queue of refusals
	// (waitQueue).
	acceptPauses atomic.Uint64
	// faults is the function of SetFaults.
	faults atomic.Pointer[func(FaultRequest) Fault]
	// notes writes the Logger's lines about listeners (Serve).
	notes *notices

	afterAddConn func()
}

// New returns a Server with no areas registered.
func New(cfg Config) (*Server, error) {
	appLog := cfg.Logger != nil
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	hooks, endHooks := context.WithCancel(context.Background())
	pendingCap := max(cfg.MaxConnections, minPending)
	s := &Server{
		appLog:           appLog,
		hooks:            hooks,
		endHooks:         endHooks,
		cfg:              cfg,
		mem:              newMemory(),
		listeners:        make(map[net.Listener]struct{}),
		conns:            make(map[net.Conn]context.Context),
		sessions:         make(chan struct{}, cfg.MaxConnections),
		pendingBy:        make(map[string]int),
		refused:          newRefusals(),
		refusedLog:       newRefusals(),
		pendingCap:       pendingCap,
		pendingPerSource: sourceShare(cfg.MaxHandshakesPerSource, pendingCap),
	}
	s.era, s.endEra = context.WithCancel(hooks)
	s.acctCond.L = &s.acctMu
	s.placeCond.L = &s.mu
	s.notes = newNotices(s.reportListening)
	return s, nil
}

// sourceShare is the number of connections in their handshake one source
// may have: n when set, else an eighth of the places, at least 1; at most
// the places.
func sourceShare(n, places int) int {
	if n == 0 {
		n = max(1, places/sourceShareDivisor)
	}
	return min(n, places)
}

// RegisterDB adds data block number (1..65535) holding a copy of data.
func (s *Server) RegisterDB(number int, data []byte, opts AreaOptions) error {
	return s.mem.register(AreaDB, number, data, opts)
}

// RegisterArea adds the inputs, outputs or markers area holding a copy of data.
func (s *Server) RegisterArea(area Area, data []byte, opts AreaOptions) error {
	if area == AreaDB {
		return fmt.Errorf("%w: use RegisterDB for data blocks", ErrUnknownArea)
	}
	return s.mem.register(area, 0, data, opts)
}

// Read returns a copy of size bytes at start of an area. db is the DB
// number for AreaDB and ignored otherwise.
func (s *Server) Read(area Area, db, start, size int) ([]byte, error) {
	return s.mem.read(area, db, start, size)
}

// Write changes an area from the host side; ReadOnly does not apply.
func (s *Server) Write(area Area, db, start int, data []byte) error {
	return s.mem.write(area, db, start, data)
}

// WriteSpans writes several spans from the host side as one step, in their order: no
// request and no Read has a part of them. ReadOnly does not apply. All spans are checked
// before one byte is written, so with an error nothing is changed; the error matches
// ErrUnknownArea or ErrOutOfRange and has the index of the span.
//
// The lock is the one of Write and of a Write Var job. It is held for as long as it takes
// to check and copy the spans, and no code of the application runs meanwhile, so
// WriteSpans may be called from every hook. With Config.OnWrite a Write Var job applies its
// items one by one, and WriteSpans can come between two of them. The slices of the spans
// are read until WriteSpans returns, and not kept.
func (s *Server) WriteSpans(spans ...Span) error { return s.mem.writeSpans(spans) }

// ListenAndServe listens on the TCP address and serves until ctx ends or Close.
func (s *Server) ListenAndServe(ctx context.Context, address string) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Serve accepts connections on ln until ctx ends or Close, and closes ln.
// It returns ErrServerClosed after Close and ctx.Err() when ctx ends;
// connections being served are closed in both cases.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.track(ln) {
		closeHere(ln)
		return ErrServerClosed
	}
	defer s.untrack(ln)
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	if s.appLog {
		// Written by the server's notices goroutine.
		s.notes.add(ln)
	}
	for {
		s.waitQueue() // after Close, Accept of the closed listener fails
		raw, err := ln.Accept()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if s.isClosed() {
				return ErrServerClosed
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		// The connection is the listener's: Serve calls none of its
		// methods. Its address is read, and a refused connection closed,
		// on a goroutine of its own (serveConnBody, refuseApart).
		switch s.addConn(raw) {
		case connLimit:
			s.refuseApart(raw)
			continue
		case connDeferred:
			// Refused: closed once a refusal being closed has ended.
			continue
		case connClosed:
			s.closeAccepted(raw)
			return ErrServerClosed
		}
		// A test seam: afterAddConn, when a test has set it, runs between
		// registering the connection and starting its goroutine.
		if s.afterAddConn != nil {
			s.afterAddConn()
		}
		c := &connection{peer: peerOf(s.nextConn.Add(1), nil, nil), place: true}
		go func() {
			defer s.endGoroutine() // counted by addConn
			defer s.release(c)
			defer s.removeConn(raw, c)
			s.serveConn(raw, c)
		}()
	}
}

// Close stops all listeners and closes every connection, concurrently, then
// waits until no connection goroutine runs library code and every such
// Close has returned, at most Config.CloseTimeout. A connection goroutine
// that is running application code (Config.Admit, a method of the error
// Admit returned, a hook, an observer, the Logger or the Close of its
// connection) is not waited for. Those, the Closes that have not returned
// within the bound, and the connection goroutines still reading a
// connection whose Close has not returned, are abandoned, and counted by
// AbandonedCallbacks until they end, as is the goroutine that writes the
// lines about listeners while in the Logger. So is the goroutine that reports
// connections closed on accept, while it is in the Logger or OnConnection.
// What an abandoned call returns changes nothing: an Admit refuses, a
// CheckRead or OnWrite allow refuses the item and nothing is read or
// applied, and no further hook is asked; the goroutine then closes its
// connection and ends without serving another request. Nothing is
// reported after Close has returned: OnRequest, OnConnection and the
// application's Logger are not called, and what they would have been told
// is counted (ObservationsAfterClose). Before v0.26.0 the observers and the
// Logger could still be called about such a connection.
//
// Close ends the context of Admit, CheckReadContext and OnWrite. It may be
// called from any callback, and from a goroutine a callback waits for: it
// does not wait for the callback that runs it. It may also be called from
// the Close of a listener or connection that the server runs: it then
// waits for that Close too, at most Config.CloseTimeout, and returns with
// that Close counted by AbandonedCallbacks until it returns. It is safe to call more
// than once and from multiple goroutines; every call waits as above and
// returns nil. A closed Server does not serve again. Since v0.23.0 Close
// does not wait for application code; before, it waited for every
// connection goroutine. Since v0.25.0 it closes the listeners and
// connections concurrently, and its wait is bounded by
// Config.CloseTimeout; before, it closed them one after another and waited
// without a bound.
func (s *Server) Close() error {
	s.mu.Lock()
	var lns []net.Listener
	var conns, deferred []net.Conn
	if !s.closed {
		s.closed = true
		s.placeCond.Broadcast()
		s.endHooks()
		lns = slices.Collect(maps.Keys(s.listeners))
		conns = slices.Collect(maps.Keys(s.conns))
		deferred, s.deferred = s.deferred, nil
	}
	s.mu.Unlock()
	// Listeners and connections may be the application's: they are closed
	// with no lock held, each on a goroutine of its own, so that one whose
	// Close blocks holds no other and Close waits for them within its bound.
	for _, ln := range lns {
		s.closeApart(ln)
	}
	for _, c := range conns {
		s.closeApart(c)
	}
	// Refused connections whose Close had not started are closed too, and
	// counted as refusals.
	for _, c := range deferred {
		s.closeApart(refusedConn{Conn: c, s: s})
	}
	s.refused.close()
	s.refusedLog.close()
	s.notes.close()
	// A Close called from the Close of a listener or connection that the
	// server runs waits for that Close too: it returns at the bound, and
	// that Close is counted (AbandonedCallbacks) until it returns.
	s.waitLibrary(s.cfg.CloseTimeout)
	s.closeReturned.Store(true)
	return nil
}

// DroppedLogRecords returns the number of lines about listeners (Serve)
// that the Logger did not get since New: dropped because 16 were waiting
// for it already, or because Close came first. Since v0.25.0.
func (s *Server) DroppedLogRecords() uint64 {
	return s.notes.droppedCount()
}

// waitQueue waits, before Serve accepts, while pendingCap refused
// connections are queued for a refusal being closed to end (deferred):
// the connections that arrive meanwhile wait in the listener's backlog. It
// counts each such wait (AcceptPauses). Close ends the wait.
func (s *Server) waitQueue() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && len(s.deferred) >= s.pendingCap {
		s.acceptPauses.Add(1)
		for !s.closed && len(s.deferred) >= s.pendingCap {
			s.placeCond.Wait()
		}
	}
}

// AcceptPauses returns the number of times Serve stopped accepting
// because as many refused connections were queued as there are places for
// connections in their handshake (Config.MaxConnections), all waiting for
// one of the refusals being closed to end. It accepts again once one has
// ended, or returns at Close; meanwhile new connections wait in the
// listener. Since v0.26.0.
func (s *Server) AcceptPauses() uint64 {
	return s.acceptPauses.Load()
}

// afterClose reports whether a call of Close has returned, and then counts
// the observation or Logger record its caller does not deliver
// (ObservationsAfterClose).
func (s *Server) afterClose() bool {
	if !s.closeReturned.Load() {
		return false
	}
	s.afterCloseCount.Add(1)
	return true
}

// ObservationsAfterClose returns the number of OnRequest facts,
// OnConnection events and records of the application's Logger that were
// not delivered because a call of Close had returned: nothing is reported
// after Close. A connection goroutine that Close abandoned in application
// code may still decide items when that code returns (it refuses them, and
// applies nothing); those facts are counted here. Since v0.26.0.
func (s *Server) ObservationsAfterClose() uint64 {
	return s.afterCloseCount.Load()
}

// HandshakeRefusals returns the number of connections Serve has closed on
// accept since New because the connections in their handshake were at
// their bound (in all, or from the connection's source). Every one is
// counted, also those that OnConnection is not told about because Close
// came first. Since v0.22.0.
func (s *Server) HandshakeRefusals() uint64 {
	return s.refused.totalCount()
}

// countRefusal counts one refusal at the bound of the handshakes, from
// remote, for both reporters: the facts (OnConnection) and the log lines.
// It does not block and runs no application code.
func (s *Server) countRefusal(remote net.Addr) {
	s.refused.count(remote, s.reportRefusals)
	s.refusedLog.count(remote, s.logRefusals)
}

// reportRefusals reports n refusals at the bound of the handshakes, the last
// from last, on the goroutine of the facts' reporter: one ConnectionEvent
// with Count n. A panic in the observer is recovered; it ends this report
// only.
func (s *Server) reportRefusals(n int, last net.Addr) {
	s.observeConn(nil, ConnectionEvent{State: ConnRefused, Peer: peerOf(0, last, nil), Err: ErrConnectionLimit, Count: n})
}

// logRefusals writes the Warn line of n refusals at the bound of the
// handshakes, the last from last, on the goroutine of the lines' reporter.
// A panic in the Logger is recovered; it drops this line only.
func (s *Server) logRefusals(n int, last net.Addr) {
	defer func() { _ = recover() }()
	remote := ""
	if last != nil {
		remote = last.String()
	}
	s.cfg.Logger.Warn("s7 connections refused: handshake limit reached", "count", n, "remote", remote, "limit", s.pendingCap, "perSource", s.pendingPerSource)
}

// reportListening logs the line about a listener Serve starts on, on the
// notices goroutine. A panic in the Logger is recovered; it drops the line.
func (s *Server) reportListening(ln net.Listener) {
	defer func() { _ = recover() }()
	s.cfg.Logger.Info("s7 server listening", "address", ln.Addr().String())
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Server) track(ln net.Listener) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.listeners[ln] = struct{}{}
	return true
}

func (s *Server) untrack(ln net.Listener) {
	s.mu.Lock()
	delete(s.listeners, ln)
	s.mu.Unlock()
	closeHere(ln)
}

// Outcomes of addConn.
const (
	connAdded = iota
	connLimit
	connDeferred
	connClosed
)

// addConn registers c as a connection in its handshake and counts its
// goroutine (startGoroutine), unless the server is closed (connClosed) or
// the connections in their handshake are at their bound (connLimit): then
// it counts the goroutine that closes c (refuseApart, closeAccepted). At
// the bound, while pendingCap refused connections are being closed
// already, c is refused at once and queued (connDeferred): the refusal
// that ends first closes it (endRefusal). The count is taken under mu,
// which Close holds while it marks the server closed: Close therefore
// counts every connection it finds registered, also one whose goroutine
// has not started yet. The share of c's source is taken on its goroutine,
// once its address is known (takeShare).
//
// At the bound, addConn waits while a place is held by a connection whose
// address has not been read (it may be past its source's share, and give
// its place back), until a place is given back, an address read, or Close.
// A connection's address counts as read at its handshake deadline
// (expire), whether or not its RemoteAddr has returned, so the wait is
// bounded by HandshakeTimeout.
func (s *Server) addConn(c net.Conn) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.closed && s.pending >= s.pendingCap && (s.unresolved > 0 || s.starting > 0 && s.refusing < s.pendingCap) {
		s.placeCond.Wait()
	}
	if s.closed {
		s.startGoroutine()
		return connClosed
	}
	if s.pending >= s.pendingCap {
		if s.refusing >= s.pendingCap {
			s.deferred = append(s.deferred, c)
			return connDeferred
		}
		s.refusing++
		s.startGoroutine()
		return connLimit
	}
	s.pending++
	s.unresolved++
	s.conns[c] = s.era
	s.startGoroutine()
	return connAdded
}

// resolveLocked counts the address of c as read. The caller holds mu.
func (s *Server) resolveLocked(c *connection) {
	if !c.resolved {
		c.resolved = true
		s.unresolved--
		s.placeCond.Broadcast()
	}
}

// takeShare takes, for a connection in its handshake whose source is now
// known, a share of that source (MaxHandshakesPerSource). False: the
// source has its share, and the connection is refused; it keeps its place
// until its Close can start (startRefusal).
func (s *Server) takeShare(c *connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resolveLocked(c)
	if s.pendingBy[c.source] >= s.pendingPerSource {
		c.starting = true
		s.starting++
		return false
	}
	s.pendingBy[c.source]++
	c.share = true
	return true
}

// refuseApart closes a connection refused at the bound of the handshakes,
// on a goroutine addConn (or endRefusal) counted, holding one of the
// pendingCap refusals being closed, and counts the refusal for the
// refusals' reporters. The connection's Close and RemoteAddr are the
// application's: they run as application code, Close first, so that a
// RemoteAddr that reads from the peer returns.
func (s *Server) refuseApart(raw net.Conn) {
	go func() {
		defer s.endGoroutine()
		defer s.endRefusal()
		// Counted also when Close or RemoteAddr ends the goroutine.
		var remote net.Addr
		defer func() { s.countRefusal(cloneAddr(remote)) }()
		s.closeRefused(raw)
		remote, _, _, _ = s.remoteOf(raw)
	}()
}

// startRefusal moves a connection refused at its source's share from its
// place to the refusals being closed, once fewer than pendingCap are; until
// then it keeps its place. False: the handshake ended first (its deadline,
// or Close), and the connection is closed as any other is.
func (s *Server) startRefusal(c *connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.closed && c.state == handshaking && s.refusing >= s.pendingCap {
		s.placeCond.Wait()
	}
	s.endStartingLocked(c)
	if s.closed || c.state != handshaking {
		return false
	}
	c.state = handshaken // the watcher no longer closes it
	c.closedApart = true // removeConn does not close it again
	s.refusing++
	s.releasePlaceLocked(c)
	return true
}

// endStartingLocked ends the count of c in starting. The caller holds mu.
func (s *Server) endStartingLocked(c *connection) {
	if c.starting {
		c.starting = false
		s.starting--
		s.placeCond.Broadcast()
	}
}

// closeAccepted closes a connection accepted after Close, on a goroutine
// addConn counted.
func (s *Server) closeAccepted(raw net.Conn) {
	go func() {
		defer s.endGoroutine()
		s.closeApp(raw)
	}()
}

// endRefusal ends a refusal being closed. A refused connection queued
// meanwhile (connDeferred) takes its place, closed on a goroutine of its
// own; with none, the place is given back.
func (s *Server) endRefusal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.deferred) > 0 {
		next := s.deferred[0]
		s.deferred[0] = nil
		s.deferred = s.deferred[1:]
		if len(s.deferred) == 0 {
			s.deferred = nil
		}
		s.startGoroutine()
		s.refuseApart(next)
		s.placeCond.Broadcast() // Serve waiting for the queue (waitQueue)
		return
	}
	s.refusing--
	s.placeCond.Broadcast()
}

// pastDeadline is the deadline a refused or expired connection is given
// before its Close.
var pastDeadline = time.Unix(1, 0)

// closeRefused closes the application's connection of a refused
// connection, or one whose handshake ended at its deadline, as application
// code. Nothing is to be sent on it: its deadline is set in the past
// first, so that a Close that flushes to the peer gives up at once when it
// honours the deadline. A panic in either is recovered.
func (s *Server) closeRefused(raw net.Conn) {
	s.enterApp()
	defer s.leaveApp()
	expireContained(raw)
	closeContained(raw)
}

// refusedConn is a refused connection that Close closes apart: its
// deadline is set in the past first (closeRefused), and it is counted as a
// refusal once its Close has returned.
type refusedConn struct {
	net.Conn
	s *Server
}

func (c refusedConn) Close() error {
	defer c.s.countRefusal(nil)
	expireContained(c.Conn)
	return c.Conn.Close()
}

// expireContained sets the deadline of c in the past, recovering a panic.
func expireContained(c net.Conn) {
	defer func() { _ = recover() }()
	_ = c.SetDeadline(pastDeadline)
}

// closeApp closes the application's connection as application code, on a
// goroutine of the server counted live.
// A panic in it is recovered; a runtime.Goexit ends that goroutine, whose
// deferred calls release what it holds.
func (s *Server) closeApp(c io.Closer) {
	s.enterApp()
	defer s.leaveApp()
	closeContained(c)
}

// appConn is the application's connection as the connection goroutine
// hands it to go-cotp: its Close runs as application code (closeApp).
type appConn struct {
	net.Conn
	s   *Server
	cut bool // Write sends half (FaultCutAnswer); of the connection's goroutine
}

func (c *appConn) Write(b []byte) (int, error) {
	if !c.cut {
		return c.Conn.Write(b)
	}
	n, err := c.Conn.Write(b[:len(b)/2])
	if err == nil {
		err = ErrDisconnected
	}
	return n, err
}

func (c *appConn) Close() error {
	c.s.closeApp(c.Conn)
	return nil
}

// closeContained closes c, recovering a panic in its Close.
func closeContained(c io.Closer) {
	defer func() { _ = recover() }()
	_ = c.Close()
}

// errAddressFailed refuses a connection whose RemoteAddr, or the String of
// its address, panicked.
var errAddressFailed = errors.New("s7 server: reading the connection's address panicked")

// remoteOf returns the connection's remote address, its text and its
// source (sourceOf), as application code: RemoteAddr and the address's
// String are the application's, and a listener may read the address from
// the peer (a PROXY header). A panic in them is recovered: ok is then false
// and the address unknown.
func (s *Server) remoteOf(raw net.Conn) (remote net.Addr, text, src string, ok bool) {
	s.enterApp()
	defer s.leaveApp()
	defer func() {
		if recover() != nil {
			remote, text, src, ok = nil, "", "", false
		}
	}()
	remote = raw.RemoteAddr()
	if remote != nil {
		text = remote.String()
	}
	return remote, text, sourceOf(remote), true
}

// endPending removes a connection from those in their handshake.
func (s *Server) endPending(c *connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endPendingLocked(c)
}

func (s *Server) endPendingLocked(c *connection) {
	s.releasePlaceLocked(c)
	if c.share {
		c.share = false
		if s.pendingBy[c.source]--; s.pendingBy[c.source] == 0 {
			delete(s.pendingBy, c.source)
		}
	}
}

func (s *Server) releasePlaceLocked(c *connection) {
	if c.place {
		c.place = false
		s.pending--
		s.placeCond.Broadcast()
	}
}

// endHandshake ends the handshake of c on its goroutine. False: it had
// expired already, and the connection was closed.
func (s *Server) endHandshake(c *connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.state != handshaking {
		return false
	}
	c.state = handshaken
	return true
}

// expire ends the handshake of c at its deadline or at Close if it has not
// ended, and reports whether it did. Its address counts as read from then
// on, whether or not its RemoteAddr has returned. Its place is given back
// at once, while its goroutine may still run application code, unless
// pendingCap goroutines linger already: then it is given back one
// HandshakeTimeout later if the goroutine still runs (overdue), and that
// goroutine lingers past the pendingCap. It keeps its source's share until
// its goroutine ends.
func (s *Server) expire(c *connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.state != handshaking {
		return false
	}
	c.state = expired
	s.resolveLocked(c)
	s.placeCond.Broadcast() // a refusal waiting in startRefusal
	if s.lingering < s.pendingCap {
		s.lingerLocked(c)
	} else {
		c.overdue = time.AfterFunc(s.cfg.HandshakeTimeout, func() { s.overdue(c) })
	}
	return true
}

// lingerLocked gives back the place of c, whose handshake has expired
// while its goroutine still runs, and counts that goroutine as lingering.
func (s *Server) lingerLocked(c *connection) {
	s.lingering++
	c.lingering = true
	s.releasePlaceLocked(c)
}

// overdue gives back the place of c one HandshakeTimeout after its
// deadline, if its goroutine still runs.
func (s *Server) overdue(c *connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.place {
		s.lingerLocked(c)
	}
}

// admitSession moves an allowed connection from those in their handshake to
// the admitted ones, when one of MaxConnections is free.
func (s *Server) admitSession(c *connection) bool {
	select {
	case s.sessions <- struct{}{}:
	default:
		return false
	}
	c.session = true
	s.endPending(c)
	return true
}

// release gives back what a connection holds when its goroutine ends: its
// place in its handshake and its source's share, its lingering, or its
// session.
func (s *Server) release(c *connection) {
	s.mu.Lock()
	c.state = handshaken // a callback ended the goroutine in its handshake
	if c.overdue != nil {
		c.overdue.Stop()
	}
	s.resolveLocked(c)
	s.endStartingLocked(c)
	s.endPendingLocked(c)
	if c.lingering {
		c.lingering = false
		s.lingering--
	}
	s.mu.Unlock()
	if c.session {
		c.session = false
		<-s.sessions
	}
}

// sourceOf is the source a connection is counted under among those in
// their handshake: of an IP address, IPv4 on its own and IPv6 by its /64;
// of any other address, its host.
func sourceOf(a net.Addr) string {
	var host string
	switch a := a.(type) {
	case nil:
		return ""
	case *net.TCPAddr:
		host = a.IP.String()
	default:
		host = a.String()
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		p, _ := ip.Prefix(ipv6SourceBits) // never above ip.BitLen()
		return p.String()
	}
	return ip.String()
}

// removeConn unregisters raw and closes it, unless it was closed as a
// refusal (startRefusal).
func (s *Server) removeConn(raw net.Conn, c *connection) {
	s.mu.Lock()
	delete(s.conns, raw)
	s.mu.Unlock()
	if !c.closedApart {
		s.closeApp(raw)
	}
}

// connection is what serveConn knows of a connection: the peer, once its
// connection request was read, and why Admit refused it. source and
// session belong to the connection's goroutine; state, place, share and
// lingering are guarded by the server's mu: what it holds (addConn,
// admitSession, expire).
type connection struct {
	log       *slog.Logger    // connLogger, set first on the goroutine
	era       context.Context // ends with Close and when the application ends the connection
	peer      Peer
	refusal   error
	atLimit   bool // refused at MaxConnections (refusal is ErrConnectionLimit)
	opened    bool
	source    string
	session   bool
	state     handshakeState
	place     bool // one of the places of the connections in their handshake
	share     bool // a share of its source in pendingBy
	lingering bool // counted in lingering
	resolved  bool // its address was read, its handshake expired, or its goroutine ended (unresolved)
	starting  bool // refused at its source's share, its place not yet given back (starting)
	// overdue gives the place back one HandshakeTimeout after the deadline
	// (expire), when pendingCap goroutines lingered then.
	overdue *time.Timer
	// closedApart: closed as a refusal at its source's share; belongs to
	// the connection's goroutine.
	closedApart bool
}

type handshakeState int

const (
	handshaking handshakeState = iota
	handshaken                 // the goroutine ended the handshake
	expired                    // the deadline or Close ended the handshake
)

// serveConn runs the COTP handshake and answers jobs until the peer leaves,
// sends a malformed PDU, or the server closes. A callback that ends the
// goroutine (runtime.Goexit) skips the rest; the deferred report says so,
// and the caller's deferred cleanup releases the connection.
func (s *Server) serveConn(raw net.Conn, c *connection) {
	exited := true
	defer func() {
		if !exited {
			return
		}
		if c.log == nil {
			c.log = s.connLogger("", c)
		}
		c.log.Warn("s7 connection closed: a callback ended its goroutine")
		state := ConnRefused
		if c.opened {
			state = ConnClosed
		}
		s.observeConn(c, ConnectionEvent{State: state, Peer: c.peer, Err: ErrCallbackExited})
	}()
	s.serveConnBody(raw, c)
	exited = false
}

func (s *Server) serveConnBody(raw net.Conn, c *connection) {
	c.era = s.eraOf(raw)
	hctx, cancel := context.WithTimeout(c.era, s.cfg.HandshakeTimeout)
	defer cancel()
	// At the deadline or at Close the handshake ends whatever runs on this
	// goroutine: the connection is closed and its place given back.
	watched := make(chan struct{})
	stopWatch := context.AfterFunc(hctx, func() {
		defer close(watched)
		if s.expire(c) {
			// The connection may be the application's: this goroutine is
			// counted while its Close runs, and a panic in it is contained.
			s.startCloser()
			defer s.endCloser()
			expireContained(raw)
			closeContained(raw)
		}
	})
	// endWatch stops the watch, or waits for the watch that has started.
	// The watcher closes the connection, which may be the application's:
	// waiting for it is waiting for application code.
	endWatch := func() {
		if !stopWatch() {
			s.enterApp()
			<-watched
			s.leaveApp()
		}
	}
	// The connection's address, read within the handshake's deadline: a
	// listener may read it from the peer.
	remote, text, src, ok := s.remoteOf(raw)
	c.peer.Remote, c.source = cloneAddr(remote), src
	c.log = s.connLogger(text, c)
	log := c.log
	if !ok {
		// RemoteAddr, or the address's String, panicked: the connection
		// is refused.
		log.Warn("s7 connection refused: its address could not be read")
		s.observeConn(c, ConnectionEvent{State: ConnRefused, Peer: c.peer, Err: errAddressFailed})
		endWatch()
		return
	}
	if !s.takeShare(c) {
		// Its source has its share of the handshakes: counted for the
		// refusals' reporters, and closed as a refusal at the bound is, once
		// fewer than pendingCap are being closed; its place is kept until
		// then.
		s.countRefusal(cloneAddr(remote))
		if s.startRefusal(c) {
			endWatch()
			defer s.endRefusal()
			s.closeRefused(raw)
			return
		}
		endWatch()
		return
	}
	// go-cotp closes the connection it is given when the handshake fails,
	// and when the COTP connection is closed: through appConn.
	link := &appConn{Conn: raw, s: s}
	conn, err := cotp.Accept(hctx, link, cotp.ServerConfig{
		MaxTPDULength: defaultMaxTPDULen,
		MaxTSDULength: s.cfg.MaxPDUSize,
		OnConnect:     s.admitter(c),
	})
	ended := s.endHandshake(c)
	endWatch()
	if !ended {
		// The result came after the handshake ended: it is discarded.
		if err == nil {
			_ = conn.Close() // through appConn: as application code
			err = fmt.Errorf("s7 server: handshake ended: %w", hctx.Err())
		}
	}
	if err != nil {
		if c.refusal != nil {
			err = c.refusal
		} else if c.era.Err() != nil {
			err = s.endReason(c.era, err)
		}
		// The error may hold the application's (Admit, the connection's):
		// the library does not inspect it.
		if c.atLimit {
			log.Warn("s7 connection refused: limit reached", "limit", s.cfg.MaxConnections)
		} else {
			log.Debug("s7 connection: COTP handshake failed or refused", "error", err)
		}
		s.observeConn(c, ConnectionEvent{State: ConnRefused, Peer: c.peer, Err: err})
		return
	}
	defer func() { _ = conn.Close() }() // through appConn
	c.opened = true
	log.Info("s7 connection open")
	s.observeConn(c, ConnectionEvent{State: ConnOpened, Peer: c.peer})
	sess := &session{srv: s, pduSize: s.cfg.MaxPDUSize, log: log, client: c.peer.Remote, id: c.peer.Conn, ctx: c.era}
	for {
		ctx, cancel := s.requestContext()
		req, err := conn.ReadTSDU(ctx)
		cancel()
		if err != nil {
			log.Info("s7 connection closed", "reason", err)
			s.reportClosed(c, err)
			return
		}
		out, keep := sess.handle(req)
		fault := sess.fault
		if fault.Kind == FaultDisconnect && keep {
			s.reportDisconnected(c)
			return
		}
		if !keep {
			log.Warn("s7 connection dropped: malformed PDU", "length", len(req))
			s.observeConn(c, ConnectionEvent{State: ConnClosed, Peer: c.peer, Err: ErrMalformedPDU})
			return
		}
		if out == nil || fault.Kind == FaultLoseAnswer {
			continue
		}
		if fault.Kind == FaultDelay {
			wait(c.era, fault.Delay)
		}
		if c.era.Err() != nil { // while the request was served: what it says is over
			s.reportDisconnected(c)
			return
		}
		link.cut = fault.Kind == FaultCutAnswer
		wctx, wcancel := s.requestContext()
		err = conn.WriteTSDU(wctx, out)
		wcancel()
		if link.cut {
			s.reportDisconnected(c)
			return
		}
		if err != nil {
			log.Info("s7 connection closed", "reason", err)
			s.reportClosed(c, err)
			return
		}
	}
}

// reportClosed reports the end of an opened connection: ErrServerClosed after
// Close, ErrDisconnected when the application ended it, the transport's error
// otherwise.
func (s *Server) reportClosed(c *connection, err error) {
	s.observeConn(c, ConnectionEvent{State: ConnClosed, Peer: c.peer, Err: s.endReason(c.era, err)})
}

// reportDisconnected reports the end of a connection that a fault ends.
func (s *Server) reportDisconnected(c *connection) {
	c.log.Info("s7 connection closed", "reason", ErrDisconnected)
	s.reportClosed(c, ErrDisconnected)
}

func (s *Server) requestContext() (context.Context, context.CancelFunc) {
	if s.cfg.IdleTimeout > 0 {
		return context.WithTimeout(context.Background(), s.cfg.IdleTimeout)
	}
	return context.Background(), func() {}
}
