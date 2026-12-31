// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/internal/panicval"
	"github.com/otfabric/go-s7comm/wire"
)

// Errors the server reports in ConnectionEvent.Err, and that Config.Admit
// can return to choose its refusal.
var (
	// ErrAddressUnknown, returned (or wrapped) by Config.Admit, refuses the
	// connection with COTP disconnect reason 3 (address unknown) instead of
	// reason 0 (not specified): the answer for a TSAP the host does not serve.
	ErrAddressUnknown = errors.New("s7 server: TSAP not served")
	// ErrNotAdmitted is the reason of a connection that Config.Admit
	// refused; the error Admit returned is joined to it.
	ErrNotAdmitted = errors.New("s7 server: connection not admitted")
	// ErrConnectionLimit is the reason of a connection refused at a bound
	// of Config.MaxConnections: closed on accept when the connections in
	// their handshake are at their bound, in all or from its source (an
	// IPv4 address or an IPv6 /64), or
	// refused after Admit allowed it when MaxConnections admitted clients
	// are being served.
	ErrConnectionLimit = errors.New("s7 server: connection limit reached")
	// ErrMalformedPDU is the reason of a connection dropped for a PDU whose
	// S7 header cannot be read.
	ErrMalformedPDU = errors.New("s7 server: malformed PDU")
	// ErrCallbackExited is the reason of a connection whose goroutine a
	// callback ended with runtime.Goexit; the connection is released.
	ErrCallbackExited = errors.New("s7 server: callback ended its goroutine")
	// ErrDecisionFailed is the reason of a connection refused because
	// Config.Admit panicked or allowed after its context ended.
	ErrDecisionFailed = errors.New("s7 server: decision failed")
)

// Peer is a client connection as Config.Admit decides it and as the facts
// name it. Nothing in it is authenticated: classic S7 communication has no
// authentication. Remote is a network address; the TSAPs and what is
// derived from them are what the client claims in its COTP connection
// request.
type Peer struct {
	// Conn identifies the connection within its Server: 1 for the first
	// connection accepted, then counting up; 0 for a connection refused at
	// the limit, before it was given one.
	Conn uint64
	// Remote is the address of the TCP connection, as the network gives it:
	// the server's own copy, made when the connection was accepted. Every
	// callback of the connection gets the same value (Item.Client,
	// RequestEvent.Remote): treat it as read-only. Changing it changes
	// nothing the server does.
	Remote net.Addr
	// CallingTSAP and CalledTSAP are the CR's source and destination TSAPs
	// (nil when absent), copies the callback may keep. Empty before the
	// connection request was read.
	CallingTSAP, CalledTSAP []byte
	// ConnectionType is the first octet of a two-octet called TSAP (1 PG,
	// 2 OP, 3 S7 basic), -1 for a called TSAP of another length.
	ConnectionType int
	// Rack and Slot are the second octet of a two-octet called TSAP,
	// rack*32+slot; -1 for a called TSAP of another length.
	Rack, Slot int
}

func peerOf(conn uint64, remote net.Addr, ind *cotp.ConnectIndication) Peer {
	p := Peer{Conn: conn, Remote: remote, ConnectionType: -1, Rack: -1, Slot: -1}
	if ind == nil {
		return p
	}
	p.CallingTSAP, p.CalledTSAP = ind.CallingSelector, ind.CalledSelector
	if len(ind.CalledSelector) == 2 {
		p.ConnectionType = int(ind.CalledSelector[0])
		p.Rack, p.Slot = int(ind.CalledSelector[1]>>5), int(ind.CalledSelector[1]&0x1F)
	}
	return p
}

// ConnState is the transition a ConnectionEvent reports.
type ConnState uint8

// Connection transitions.
const (
	// ConnRefused: the connection was closed before it was admitted: at the
	// limit, by Config.Admit, or because the COTP handshake failed. Err says
	// which. Stage: the refusal was decided; the COTP disconnect request, if
	// one was due, was handed to the transport.
	ConnRefused ConnState = iota + 1
	// ConnOpened: the COTP connection was accepted (the CC was written).
	ConnOpened
	// ConnClosed: an opened connection ended; Err is the reason.
	ConnClosed
)

// String returns the name of the transition.
func (s ConnState) String() string {
	switch s {
	case ConnRefused:
		return "refused"
	case ConnOpened:
		return "opened"
	case ConnClosed:
		return "closed"
	}
	return fmt.Sprintf("ConnState(%d)", uint8(s))
}

// ConnectionEvent is a fact about a connection, reported to
// Config.OnConnection.
type ConnectionEvent struct {
	State ConnState
	Peer  Peer
	// Err is the reason of a refused or closed connection: ErrConnectionLimit,
	// ErrNotAdmitted (joined to the error of Config.Admit), ErrDecisionFailed,
	// ErrMalformedPDU, ErrCallbackExited, ErrServerClosed, ErrDisconnected, or the error of
	// the transport or the COTP handshake (an ended IdleTimeout matches
	// context.DeadlineExceeded). Nil for ConnOpened.
	Err error
	// Count is the number of connections the event reports: 1, except for
	// connections closed on accept at the bound of the connections in their
	// handshake (ErrConnectionLimit, Peer.Conn 0). Those are reported off
	// the accept loop, together: Count is then the number closed since the
	// previous such event, at least 1, and Peer is that of the last one.
	// Since v0.22.0.
	Count int
}

// Outcome is what a RequestEvent reports.
type Outcome uint8

// Request outcomes. Each is decided before the answer is written; no event
// reports that an answer reached the client, or that an allowed write was
// applied (it is applied right after the event, unless Close ended the
// connection's hooks first: then OutcomeItemLate is reported instead).
const (
	// OutcomeSetup: Setup Communication granted PDUSize.
	OutcomeSetup Outcome = iota + 1
	// OutcomeNotServed: a job or user data request the server does not
	// serve, answered with header error 0x8104 (user data: parameter error
	// 0x8104, item code 0x0A).
	OutcomeNotServed
	// OutcomeMalformed: a job whose parameter or data does not decode,
	// answered with header error 0x8104.
	OutcomeMalformed
	// OutcomeTooLarge: a Read Var job whose answer would exceed the PDU
	// size, answered with header error 0x8500; and an engineering service on
	// a connection that negotiated less than MinPDUSize, answered as one not
	// served.
	OutcomeTooLarge
	// OutcomeItemRefused: the server refused an item itself, before any
	// hook (an area it does not hold, an address past the end, a read-only
	// area, timers or counters written): Code.
	OutcomeItemRefused
	// OutcomeItemAllowed: CheckRead or OnWrite answered wire.RetCodeSuccess.
	OutcomeItemAllowed
	// OutcomeItemDenied: CheckRead or OnWrite answered Code.
	OutcomeItemDenied
	// OutcomeItemFailed: CheckRead or OnWrite panicked; the item is refused
	// with Code wire.RetCodeHWFault.
	OutcomeItemFailed
	// OutcomeItemLate: CheckRead or OnWrite allowed after Close, or was not
	// asked because Close had ended the hooks' context, and the same after the
	// application ended the connection (Server.Disconnect); the item is refused
	// with Code wire.RetCodeHWFault. Reported only until Close returns:
	// after that it is counted (Server.ObservationsAfterClose).
	OutcomeItemLate
	// OutcomeNoData: a request of an engineering service for a system status
	// list or a block that the server does not hold (SetSZL, SetBlocks),
	// answered with parameter error 0xD402, 0xD209 or 0xD20E.
	OutcomeNoData
	// OutcomeItemFault: the function of Server.SetFaults refused an item with Code.
	OutcomeItemFault
)

// String returns the name of the outcome.
func (o Outcome) String() string {
	switch o {
	case OutcomeSetup:
		return "setup"
	case OutcomeNotServed:
		return "not-served"
	case OutcomeMalformed:
		return "malformed"
	case OutcomeTooLarge:
		return "too-large"
	case OutcomeItemRefused:
		return "item-refused"
	case OutcomeItemAllowed:
		return "item-allowed"
	case OutcomeItemDenied:
		return "item-denied"
	case OutcomeItemFailed:
		return "item-failed"
	case OutcomeItemLate:
		return "item-late"
	case OutcomeNoData:
		return "no-data"
	case OutcomeItemFault:
		return "item-fault"
	}
	return fmt.Sprintf("Outcome(%d)", uint8(o))
}

// RequestEvent is a fact about one PDU of a connection, or one item of its
// job, reported to Config.OnRequest.
type RequestEvent struct {
	Outcome Outcome
	// Conn and Remote are those of the connection (Peer.Conn, Peer.Remote).
	Conn   uint64
	Remote net.Addr
	// Seq counts the PDUs received on the connection, from 1: Conn and Seq
	// key a job. PDURef is the reference the client chose, which it may reuse.
	Seq    uint64
	PDURef uint16
	// Userdata is true for a user data request: Group and Subfunction are
	// its function group and subfunction, Function is 0. For a job,
	// Function is its function code (0 for a job without parameter).
	Userdata    bool
	Function    byte
	Group       byte
	Subfunction byte
	// Index is the item's position in the job, from 0, and Item the item as
	// the hooks see it, for the item outcomes; Index is -1 otherwise.
	Index int
	Item  Item
	// Code is the item's return code for the item outcomes.
	Code byte
	// PDUSize is the size granted, for OutcomeSetup.
	PDUSize int
}

// admitter returns the go-cotp OnConnect of a connection. It records the
// peer, refuses a class other than 0 as go-cotp's default policy does
// (disconnect reason 130, negotiation failed), and then asks Config.Admit,
// when set: the decision point runs after the check the transport mandates.
// An allowed connection takes one of MaxConnections only then (accept).
func (s *Server) admitter(c *connection) func(context.Context, cotp.ConnectIndication) (cotp.AcceptDecision, error) {
	return func(ctx context.Context, ind cotp.ConnectIndication) (cotp.AcceptDecision, error) {
		c.peer = peerOf(c.peer.Conn, c.peer.Remote, &ind)
		if ind.ProposedClass != cotp.Class0 {
			return cotp.AcceptDecision{Action: cotp.ConnectReject, RejectReason: cotp.ReasonNegotiationFailed}, nil
		}
		if s.cfg.Admit == nil {
			return s.accept(c), nil
		}
		p := c.peer
		p.CallingTSAP, p.CalledTSAP = bytes.Clone(p.CallingTSAP), bytes.Clone(p.CalledTSAP)
		err, unknown, failed := s.admit(ctx, p)
		switch {
		case failed != nil:
			c.refusal = failed
			return cotp.AcceptDecision{}, failed
		case err != nil:
			c.refusal = errors.Join(ErrNotAdmitted, err)
			reason := cotp.ReasonNotSpecified
			if unknown {
				reason = cotp.ReasonAddressUnknown
			}
			return cotp.AcceptDecision{Action: cotp.ConnectReject, RejectReason: reason}, nil
		}
		return s.accept(c), nil
	}
}

// accept takes one of MaxConnections for an allowed connection, or refuses
// it with reason 1 (congestion at TSAP) when none is free.
func (s *Server) accept(c *connection) cotp.AcceptDecision {
	if !s.admitSession(c) {
		c.refusal, c.atLimit = ErrConnectionLimit, true
		return cotp.AcceptDecision{Action: cotp.ConnectReject, RejectReason: cotp.ReasonCongestionAtTSAP}
	}
	return cotp.AcceptDecision{Action: cotp.ConnectAccept}
}

// admit asks Config.Admit. unknown reports whether the error it returned
// matches ErrAddressUnknown: that error is the application's, so errors.Is
// runs its methods, as application code, here. failed is set when Admit or
// such a method panicked, or when Admit allowed after ctx ended (the
// handshake timeout, or Close): the connection is then closed without a
// disconnect request. A panic value is rendered without calling its
// methods (panicval).
func (s *Server) admit(ctx context.Context, p Peer) (err error, unknown bool, failed error) {
	s.enterApp()
	defer s.leaveApp()
	defer func() {
		if r := recover(); r != nil {
			err, unknown, failed = nil, false, fmt.Errorf("%w: Admit panicked: %s", ErrDecisionFailed, panicval.String(r))
		}
	}()
	err = s.cfg.Admit(ctx, p)
	if err == nil && ctx.Err() != nil {
		return nil, false, fmt.Errorf("%w: Admit allowed after its context ended: %w", ErrDecisionFailed, context.Cause(ctx))
	}
	return err, err != nil && errors.Is(err, ErrAddressUnknown), nil
}

// observeConn reports a connection fact, on the goroutine of c, or of the
// facts' reporter of refusals when c is nil. A panic in the callback is recovered
// and logged: it changes nothing the server does.
func (s *Server) observeConn(c *connection, ev ConnectionEvent) {
	if s.cfg.OnConnection == nil || s.afterClose() {
		return
	}
	log := s.cfg.Logger
	if c != nil {
		log = c.log
	}
	defer recoverObserver(log, "OnConnection")
	if c != nil {
		s.enterApp()
		defer s.leaveApp()
	}
	if ev.Count == 0 {
		ev.Count = 1
	}
	ev.Peer.CallingTSAP, ev.Peer.CalledTSAP = bytes.Clone(ev.Peer.CallingTSAP), bytes.Clone(ev.Peer.CalledTSAP)
	s.cfg.OnConnection(ev)
}

// recoverObserver, deferred, recovers an observer's panic and logs it. The
// panic value is rendered without calling its methods (panicval).
func recoverObserver(log *slog.Logger, name string) {
	if r := recover(); r != nil {
		log.Error("s7 server: observer panicked", "callback", name, "panic", panicval.String(r))
	}
}

// observe reports a request fact (see observeConn).
func (s *session) observe(ev RequestEvent) {
	if s.srv.afterClose() {
		return
	}
	defer recoverObserver(s.log, "OnRequest")
	ev.Conn, ev.Remote, ev.Seq, ev.PDURef = s.id, s.client, s.seq, s.ref
	s.srv.enterApp()
	defer s.srv.leaveApp()
	s.srv.cfg.OnRequest(ev)
}

// observeJob reports a fact about a whole PDU, when OnRequest is set.
func (s *session) observeJob(o Outcome, param []byte, userdata bool, pduSize int) {
	if s.srv.cfg.OnRequest == nil {
		return
	}
	ev := RequestEvent{Outcome: o, Index: -1, Userdata: userdata, PDUSize: pduSize}
	switch {
	case userdata && len(param) >= 7:
		ev.Group, ev.Subfunction = param[5]&0x0F, param[6]
	case !userdata && len(param) > 0:
		ev.Function = param[0]
	}
	s.observe(ev)
}

// observeItem reports a fact about an item, when OnRequest is set.
func (s *session) observeItem(o Outcome, fn byte, index int, it Item, code byte) {
	if s.srv.cfg.OnRequest == nil {
		return
	}
	s.observe(RequestEvent{Outcome: o, Function: fn, Index: index, Item: it, Code: code})
}

// decideRead asks CheckRead about an item and reports the decision.
func (s *session) decideRead(index int, it Item) byte {
	if s.srv.cfg.CheckRead == nil && s.srv.cfg.CheckReadContext == nil {
		return wire.RetCodeSuccess
	}
	code, o := s.runCheckRead(it)
	s.observeItem(o, wire.FuncReadVar, index, it, code)
	return code
}

// decideWrite asks OnWrite about an item and reports the decision.
func (s *session) decideWrite(index int, it Item, data []byte) byte {
	code, o := s.runOnWrite(it, data)
	s.observeItem(o, wire.FuncWriteVar, index, it, code)
	return code
}

// runCheckRead and runOnWrite run a deciding hook. A panic refuses the item
// with RetCodeHWFault, and so does an allow once Close has ended the hooks'
// context; a hook is not asked at all after that.
func (s *session) runCheckRead(it Item) (code byte, o Outcome) {
	if s.ctx.Err() != nil {
		return wire.RetCodeHWFault, OutcomeItemLate
	}
	defer s.recoverHook(&code, &o)
	s.srv.enterApp()
	defer s.srv.leaveApp()
	if f := s.srv.cfg.CheckReadContext; f != nil {
		return s.settle(f(s.ctx, it))
	}
	return s.settle(s.srv.cfg.CheckRead(it))
}

func (s *session) runOnWrite(it Item, data []byte) (code byte, o Outcome) {
	if s.ctx.Err() != nil {
		return wire.RetCodeHWFault, OutcomeItemLate
	}
	defer s.recoverHook(&code, &o)
	s.srv.enterApp()
	defer s.srv.leaveApp()
	return s.settle(s.srv.cfg.OnWrite(s.ctx, it, data))
}

// settle is the outcome of a hook's answer: an allow after Close refuses.
func (s *session) settle(code byte) (byte, Outcome) {
	switch {
	case code != wire.RetCodeSuccess:
		return code, OutcomeItemDenied
	case s.ctx.Err() != nil:
		return wire.RetCodeHWFault, OutcomeItemLate
	}
	return code, OutcomeItemAllowed
}

// recoverHook, deferred, turns a hook's panic into a refusal. The panic
// value is rendered without calling its methods (panicval).
func (s *session) recoverHook(code *byte, o *Outcome) {
	if r := recover(); r != nil {
		s.log.Error("s7 server: hook panicked; item refused", "panic", panicval.String(r))
		*code, *o = wire.RetCodeHWFault, OutcomeItemFailed
	}
}
