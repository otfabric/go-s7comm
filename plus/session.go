// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

const (
	defaultPort = "102"

	// The transport selectors of a client for HMI access.
	localTSAP  = "\x06\x00"
	remoteTSAP = "SIMATIC-ROOT-HMI"

	maxTPDU      = 1024       // offered; no client was seen to offer more
	maxTSDU      = 32 << 10   // more than a TLS record
	maxMessage   = 64 << 10   // the reply that opens a session has a few hundred octets
	dtHeaderSize = 3          // COTP
	tpktHeader   = 4          //
	tlsOverhead  = 5 + 1 + 16 // header, content type and tag of a TLS 1.3 record
	frameSizes   = 4 + 4      // header and trailer of a frame

	keepAliveInterval = 10 * time.Second
	keepAliveCount    = 3

	// writeGrace is what a request that is being written gets after its context
	// has ended. Without it, a cancel that falls together with a write would
	// end a session in which nothing is wrong.
	writeGrace = 100 * time.Millisecond
)

// Info describes an open session: who the other side says it is, and how the
// connection is protected. It says nothing about what the CPU allows. For that,
// see Session.Access.
type Info struct {
	// Device is the text with which the CPU names itself, such as
	// "1;6ES7 512-1DK01-0AB0 ;V2.9", or empty. It comes from the CPU as it is:
	// quote it before you show it.
	Device string

	// Certificate is the certificate of the CPU.
	Certificate *x509.Certificate

	// CertificateChecked says whether it was checked, as Config says. It is false
	// with Config.InsecureAcceptAnyCertificate.
	CertificateChecked bool

	// TLSVersion and CipherSuite have the numbers of crypto/tls.
	TLSVersion  uint16
	CipherSuite uint16
}

// Session is an open session with a CPU. Its methods may be called from more
// than one goroutine.
//
// A session does not reconnect. It ends when Close is called, when the
// connection is lost, or when the CPU sends something that is not expected,
// such as a reply with another number or function than that of the request. It
// also ends when the context of a call ends and its request cannot be written,
// because the CPU does not read.
type Session struct {
	log          *slog.Logger
	closeTimeout time.Duration
	writeGrace   time.Duration
	transport    *tsduConn
	tls          *tls.Conn // nil until the CPU has agreed to start TLS
	info         Info

	in *wire.Reader // of what arrives under TLS

	// turn is held by whoever has a request under way, up to its reply.
	turn chan struct{}
	// These belong to whoever has the turn. Until the session is open that is
	// the goroutine that opens it. reads counts the requests that read, and changes
	// those that create or delete something: each kind has its own numbers.
	sequence  uint16
	reads     uint32
	changes   uint32
	id        uint32
	container uint32 // for subscriptions; 0 when the CPU gave none
	created   uint32 // how many subscriptions were asked for

	reading sync.WaitGroup
	closing sync.Once
	done    chan struct{}

	mu       sync.Mutex
	closed   bool  // Close was called
	err      error // set before done is closed
	pending  *exchange
	ways     [kindsOf]way
	whyAlone [kindsOf]error // set when all of a kind are too large
	// subscriptions are those that are in the CPU as far as this side knows, by id: also
	// those that were closed, until the CPU says that it deleted them. strays counts those
	// that the CPU may have created without a usable id, which nobody can delete.
	subscriptions map[uint32]*Subscription
	strays        int
}

// exchange is a request that waits for its reply.
type exchange struct {
	function wire.Function
	sequence uint16
	reply    chan wire.Response // has room for the one reply
	// arrived, when set, gets the reply as soon as it is there, also when nobody waits
	// for it any more, and before anything that comes behind it is looked at.
	arrived func(wire.Response)
	// early, when set, gets each notification for an unknown subscription that comes before
	// the reply, in the same way.
	early     func(wire.Response)
	abandoned bool // nobody waits any more; whoever receives the reply gives the turn back
}

// Dial connects to the CPU at address, a host or an IP address with an
// optional port, and opens a session. The port is 102 by default.
//
// It makes one connection and tries nothing twice. ctx bounds the opening
// only, not the session.
func Dial(ctx context.Context, address string, cfg Config) (*Session, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host, port = strings.Trim(address, "[]"), defaultPort
	}
	if host == "" {
		return nil, fmt.Errorf("s7commplus: %w: no host in address %q", ErrConfig, address)
	}
	if cfg.RootCAs != nil && cfg.ServerName == "" {
		cfg.ServerName, _, _ = strings.Cut(host, "%") // without the zone of an IPv6 address
	}
	if cfg, err = cfg.check(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.OpenTimeout)
	defer cancel()
	d := net.Dialer{KeepAlive: -1} // open sets it
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, openError(ctx, StageConnect, err)
	}
	return open(ctx, conn, cfg)
}

// Open opens a session over conn, a new connection to a CPU. It owns conn from
// then on, and closes it when it fails.
func Open(ctx context.Context, conn net.Conn, cfg Config) (*Session, error) {
	if conn == nil {
		return nil, fmt.Errorf("s7commplus: %w: no connection", ErrConfig)
	}
	cfg, err := cfg.check()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.OpenTimeout)
	defer cancel()
	return open(ctx, conn, cfg)
}

// openError adds the stage, and the reason when ctx has ended the opening.
func openError(ctx context.Context, stage Stage, err error) error {
	if ended := ctx.Err(); ended != nil && !errors.Is(err, ended) {
		err = fmt.Errorf("%w: %w", ended, err)
	}
	return &OpenError{Stage: stage, Err: err}
}

func open(ctx context.Context, conn net.Conn, cfg Config) (*Session, error) {
	if tcp, ok := conn.(*net.TCPConn); ok && cfg.KeepAlive > 0 {
		err := tcp.SetKeepAliveConfig(net.KeepAliveConfig{
			Enable: true, Idle: cfg.KeepAlive, Interval: keepAliveInterval, Count: keepAliveCount,
		})
		if err != nil {
			cfg.Logger.Debug("s7commplus: no TCP keep-alive", "error", err)
		}
	}
	iso, err := cotp.Connect(ctx, conn, cotp.ClientConfig{
		LocalSelector:  []byte(localTSAP),
		RemoteSelector: []byte(remoteTSAP),
		MaxTPDULength:  maxTPDU,
		MaxTSDULength:  maxTSDU,
	})
	if err != nil {
		return nil, openError(ctx, StageTransport, err)
	}
	s := &Session{
		log:          cfg.Logger,
		closeTimeout: cfg.CloseTimeout,
		writeGrace:   writeGrace,
		transport:    newTSDUConn(iso),
		done:         make(chan struct{}),
		turn:         make(chan struct{}, 1),
	}
	// From here on the end of ctx closes the connection, and that ends
	// whatever step is waiting.
	stop := context.AfterFunc(ctx, func() { _ = s.transport.Close() })
	stage, err := s.open(ctx, cfg)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		err = openError(ctx, stage, err)
		_ = s.Close()
		return nil, err
	}
	s.log.Debug("s7commplus: session open", "device", s.info.Device, "remote", s.transport.RemoteAddr())
	return s, nil
}

// open does the stages after the transport. It returns the one it stopped in.
func (s *Session) open(ctx context.Context, cfg Config) (Stage, error) {
	if err := s.startTLS(); err != nil {
		return StageStartTLS, err
	}
	if cfg.InsecureAcceptAnyCertificate {
		s.log.Warn("s7commplus: the certificate of the CPU is not checked", "remote", s.transport.RemoteAddr())
	}
	s.transport.received = false
	conn := tls.Client(s.transport, cfg.tls())
	if err := conn.HandshakeContext(ctx); err != nil {
		return StageTLS, s.handshakeError(err)
	}
	s.tls, s.in = conn, wire.NewReader(conn, maxMessage)
	state := conn.ConnectionState()
	s.info = Info{Certificate: state.PeerCertificates[0], CertificateChecked: !cfg.InsecureAcceptAnyCertificate,
		TLSVersion: state.Version, CipherSuite: state.CipherSuite}
	s.reading.Go(s.read)

	version, err := s.create(ctx)
	if err != nil {
		return StageCreate, err
	}
	return StageSetup, s.setup(ctx, version)
}

// startTLS asks the CPU, in the clear, to start TLS.
func (s *Session) startTLS() error {
	for _, f := range wire.Frames(wire.Version1, wire.InitSSL(s.next()), s.fragmentSize()) {
		if _, err := s.transport.Write(f); err != nil {
			return readError(err)
		}
	}
	r := wire.NewReader(s.transport, maxMessage)
	for {
		m, err := r.Next()
		if err != nil {
			return readError(err)
		}
		if m.Version == wire.VersionEvent {
			if err := s.event(m.Data); err != nil {
				return err
			}
			continue
		}
		reply, err := wire.DecodeResponse(m.Data)
		if err != nil {
			return readError(err)
		}
		if reply.Notification || reply.Sequence != s.sequence-1 {
			return fmt.Errorf("%w: not the reply to InitSSL", ErrProtocol)
		}
		if _, err := accepted(wire.FuncInitSSL, reply); err != nil {
			if refused := (*RefusedError)(nil); errors.As(err, &refused) {
				return fmt.Errorf("%w: %w", ErrTLSNotOffered, err)
			}
			return err
		}
		// What follows the reply in the clear must not be taken for data that
		// arrived under TLS, nor be left for the handshake to trip over.
		if len(s.transport.rest) > 0 {
			return fmt.Errorf("%w: %d octets after the reply to InitSSL", ErrProtocol, len(s.transport.rest))
		}
		return nil
	}
}

func (s *Session) handshakeError(err error) error {
	var (
		noTLS  tls.RecordHeaderError
		verify *tls.CertificateVerificationError
		pin    *CertificateError
	)
	switch {
	case errors.As(err, &pin):
		return pin
	case errors.As(err, &verify):
		return newCertificateError(verify.UnverifiedCertificates[0], verify.Err)
	case errors.As(err, &noTLS):
		return fmt.Errorf("%w: %w", ErrTLSNotOffered, err)
	case errors.Is(err, cotp.ErrDisconnected) && !s.transport.received:
		return fmt.Errorf("%w without any answer to the start of TLS, which the CPU may have switched off: %w", ErrDisconnected, err)
	case errors.Is(err, cotp.ErrDisconnected), errors.Is(err, cotp.ErrClosed), errors.Is(err, io.EOF):
		return fmt.Errorf("%w: %w", ErrDisconnected, err)
	}
	return err // an alert of the CPU, or something that crypto/tls refused
}

// create creates the session object and returns the version to set it up with.
func (s *Session) create(ctx context.Context) ([]byte, error) {
	payload, _, err := s.request(ctx, wire.FuncCreateObject, wire.Version1, wire.CreateSession)
	if err != nil {
		return nil, err
	}
	reply, err := wire.DecodeSessionReply(payload)
	if err != nil {
		return nil, readError(err)
	}
	s.id, s.container = reply.Session, reply.Container
	s.info.Device = reply.Device
	return reply.Version, nil
}

// setup sends the version of the session back, which completes it.
func (s *Session) setup(ctx context.Context, version []byte) error {
	_, value, err := s.request(ctx, wire.FuncSetMultiVariables, wire.Version2, func(seq uint16) []byte {
		return wire.SetupSession(seq, s.id, version)
	})
	if err == nil && value != 0 {
		err = &RefusedError{Request: wire.FuncSetMultiVariables.String(), Return: uint64(value)}
	}
	return err
}

func (s *Session) next() uint16 {
	n := s.sequence
	s.sequence++
	return n
}

// change returns the number of the next request that creates or deletes something. The
// setup of the session has the number 0.
func (s *Session) change() uint32 {
	s.changes++
	return s.changes
}

// background runs f until it ends by itself, which it has to when the session does. It
// reports whether f runs: it does not once the session has ended or is being closed.
func (s *Session) background(f func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.err != nil {
		return false
	}
	s.reading.Go(f) // Close waits for it only after it has set closed
	return true
}

// fragmentSize is the data of a frame that fits in one TPDU, with TLS and
// everything else around it.
func (s *Session) fragmentSize() int {
	return s.transport.unit - tpktHeader - tlsOverhead - frameSizes
}

// request sends a request under TLS and waits for its reply, for the end of
// the session or for the end of ctx. It returns the payload and the return
// value in it. Requests from several goroutines go one after the other.
//
// A request whose ctx ends is on its way all the same, and there is nothing
// that calls it back. Its reply is dropped when it comes, and the next request
// waits for that. When it could not even be written, the session ends.
//
// checks are made when the turn has come, for what may have changed until then. The
// first error is that of request, and nothing is sent.
func (s *Session) request(ctx context.Context, f wire.Function, version byte, build func(uint16) []byte, checks ...func() error) ([]byte, wire.ReturnValue, error) {
	return s.ask(ctx, &exchange{function: f}, version, build, checks...)
}

// ask is request with an exchange that has its function, and its arrived if it needs one.
func (s *Session) ask(ctx context.Context, x *exchange, version byte, build func(uint16) []byte, checks ...func() error) ([]byte, wire.ReturnValue, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	select {
	case s.turn <- struct{}{}:
	case <-s.done:
		return nil, 0, s.Err()
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	for _, still := range checks {
		if err := still(); err != nil {
			<-s.turn
			return nil, 0, err
		}
	}
	x.sequence, x.reply = s.next(), make(chan wire.Response, 1)
	s.mu.Lock()
	s.pending = x
	s.mu.Unlock()
	if err := s.write(ctx, wire.Frames(version, build(x.sequence), s.fragmentSize())); err != nil {
		s.end(readError(err)) // unless there was a better reason before
		if ended := ctx.Err(); ended != nil {
			return nil, 0, fmt.Errorf("%w, and with it the session: %w", ended, s.Err())
		}
		return nil, 0, s.Err()
	}
	reply, err := s.wait(ctx, x)
	if err != nil {
		return nil, 0, err // the turn is over with the session, or with the late reply
	}
	<-s.turn
	if reply.Cut {
		return nil, 0, errCut
	}
	value, err := accepted(x.function, reply)
	return reply.Payload, value, err
}

// errCut is the error of a reply that was too large and was passed over. The session
// goes on.
var errCut = fmt.Errorf("%w: the reply is too large for this package", ErrLimit)

// errHalfWritten ends a session whose CPU does not read.
var errHalfWritten = fmt.Errorf("%w by this side: the context of a request ended while the CPU did not take it, "+
	"and nothing can follow a request that may be half written", ErrDisconnected)

// write sends the frames of a request. When ctx ends and they are not through
// writeGrace later, it ends the session.
func (s *Session) write(ctx context.Context, frames [][]byte) error {
	written := make(chan struct{})
	defer close(written)
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-written:
		case <-time.After(s.writeGrace):
			s.end(errHalfWritten)
		}
	})
	defer stop()
	for _, frame := range frames {
		if _, err := s.tls.Write(frame); err != nil {
			return err
		}
	}
	return nil
}

// wait returns the reply to x, or the reason why there is none.
func (s *Session) wait(ctx context.Context, x *exchange) (wire.Response, error) {
	select {
	case reply := <-x.reply:
		return reply, nil
	case <-s.done:
	case <-ctx.Done():
		s.mu.Lock()
		x.abandoned = s.pending == x
		s.mu.Unlock()
		if x.abandoned {
			return wire.Response{}, ctx.Err()
		}
		// The reply is there already. Either it is handed over, or it was a
		// wrong one and ends the session.
		select {
		case reply := <-x.reply:
			return reply, nil
		case <-s.done:
		}
	}
	// The CPU may have replied and then ended the connection. The reply was
	// handed over before the end, so it is there now, or never.
	select {
	case reply := <-x.reply:
		return reply, nil
	default:
		return wire.Response{}, s.Err()
	}
}

// accepted returns the return value of a reply to f, or the error when the
// CPU refused f.
func accepted(f wire.Function, reply wire.Response) (wire.ReturnValue, error) {
	if reply.Function != f && !reply.Function.IsError() {
		return 0, fmt.Errorf("%w: reply to %s in place of %s", ErrProtocol, reply.Function, f)
	}
	value, err := wire.DecodeReturnValue(reply.Payload)
	if err != nil {
		return 0, readError(err)
	}
	if value.Failed() || reply.Function != f {
		return 0, &RefusedError{Request: f.String(), Return: uint64(value)}
	}
	return value, nil
}

// read receives everything that the CPU sends under TLS, until the session ends.
func (s *Session) read() {
	for {
		m, err := s.in.Next()
		if err != nil {
			s.end(readError(err))
			return
		}
		if err := s.receive(m); err != nil {
			s.end(err)
			return
		}
	}
}

func (s *Session) receive(m wire.Message) error {
	if m.Version == wire.VersionEvent {
		return s.event(m.Data)
	}
	reply, err := wire.DecodeResponse(m.Data)
	if err != nil {
		return readError(err)
	}
	if reply.Notification {
		reply.Cut = m.Cut
		s.notified(reply)
		return nil
	}
	s.mu.Lock()
	x := s.pending
	s.pending = nil
	abandoned := x != nil && x.abandoned
	s.mu.Unlock()
	s.in.SetLimit(maxMessage, nil)
	if x == nil || x.sequence != reply.Sequence {
		return fmt.Errorf("%w: reply to %s, number %d, that nothing waits for", ErrProtocol, reply.Function, reply.Sequence)
	}
	if x.function != reply.Function && !reply.Function.IsError() {
		return fmt.Errorf("%w: reply to %s in place of %s, with its number %d", ErrProtocol, reply.Function, x.function, reply.Sequence)
	}
	reply.Cut = m.Cut
	if x.arrived != nil {
		x.arrived(reply)
	}
	if abandoned {
		<-s.turn
		return nil
	}
	x.reply <- reply
	return nil
}

// event handles a system event. Only one that is fatal has an effect.
func (s *Session) event(data []byte) error {
	e, err := wire.DecodeEvent(data)
	if err != nil {
		return readError(err)
	}
	if e.Fatal {
		return fmt.Errorf("%w: the CPU ended the session with a system event, return value %d", ErrDisconnected, e.Return)
	}
	s.log.Debug("s7commplus: system event", "text", e.Text)
	return nil
}

// end ends the session with err, or with ErrClosed when Close was called. Only
// the first call has an effect.
func (s *Session) end(err error) {
	s.mu.Lock()
	if s.err != nil {
		s.mu.Unlock()
		return
	}
	if s.closed {
		err = ErrClosed
	}
	s.err = err
	s.mu.Unlock()
	_ = s.transport.Close()
	close(s.done)
	s.log.Debug("s7commplus: session ended", "reason", err)
}

// Info returns what is known about the session.
func (s *Session) Info() Info { return s.info }

// Done returns a channel that is closed when the session has ended, for
// whatever reason. Err then has the reason.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err returns nil while the session is open, and then the reason why it ended:
// ErrClosed when Close ended it. A session that had ended before Close was
// called, such as by a lost connection, keeps that first reason.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close ends whatever Browse or Read is doing, after the request that is under way.
//
// Close asks the CPU to delete the session, closes the connection and waits
// until nothing of the session runs any more. It takes at most
// Config.CloseTimeout. It does not wait for the end of a reply that is too large to
// be used: then it only closes the connection. Whether the CPU did delete the session
// is only logged: the connection is closed in any case. A session that was not
// deleted may keep its place in the CPU until the CPU notices that the connection is
// gone.
//
// Close returns nil. It may be called more than once, also when the session
// has already ended: every call returns after the session is closed.
func (s *Session) Close() error {
	s.closing.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		// Everything below ends at the latest when the connection is closed.
		limit := time.AfterFunc(s.closeTimeout, func() { _ = s.transport.Close() })
		defer limit.Stop()
		if s.id != 0 && s.Err() == nil {
			if s.in.PassNoMore() {
				// A reply is passed over, and the turn would come only after it.
				s.end(ErrClosed)
			} else {
				// The number is the next one of the counter for requests that
				// change something, as S7CommPlusDriver counts.
				_, _, err := s.request(context.Background(), wire.FuncDeleteObject, wire.Version2, func(seq uint16) []byte {
					return wire.DeleteSession(seq, s.id, s.change())
				})
				s.log.Debug("s7commplus: session deleted", "error", err)
			}
		}
		if s.tls != nil {
			_ = s.tls.Close()
		}
		s.end(ErrClosed)
		s.reading.Wait()
	})
	return nil
}
