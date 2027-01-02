// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

const (
	testSession   = 0x3B3
	testContainer = 0x5C7 // for its subscriptions
	testDevice    = "1;6ES7 512-1DK01-0AB0 ;V2.9"
	// createReply is what follows the return value: the ids and the object.
	createReply = "02 8733 8b47 a1 00000120 821f 00 00 a3 8232 0017 0000013a 823b 0004 05" +
		"823f 0015 1b 313b36455337203531322d31444b30312d30414230203b56322e39 00 a2 00000000"
)

func unhex(s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		panic(err)
	}
	return b
}

// testPKI is a certificate authority and a certificate for 127.0.0.1.
type testPKI struct {
	roots *x509.CertPool
	cert  tls.Certificate
	pin   [sha256.Size]byte
}

var pki = sync.OnceValue(func() testPKI {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test project"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, caKey.Public(), caKey)
	must(err)
	ca, err = x509.ParseCertificate(caDER)
	must(err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "test CPU"},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, key.Public(), caKey)
	must(err)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return testPKI{roots, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, sha256.Sum256(der)}
})

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func pinned() Config { return patient(Config{PinnedSHA256: [][sha256.Size]byte{pki().pin}}) }

// patient gives cfg a limit for opening that is not reached, on a slow machine either. Every
// test that opens a session has it, but for those of the limit itself.
func patient(cfg Config) Config {
	cfg.OpenTimeout = time.Minute
	return cfg
}

// cpu is the other end of one connection. Its methods are the steps that a
// CPU takes; a test makes a script of them.
type cpu struct {
	t      *testing.T
	raw    *tsduConn
	stream net.Conn // raw, or the TLS connection over it
	in     *wire.Reader
	scope  scope
}

type request struct {
	version  byte
	function wire.Function
	sequence uint16
	session  uint32
	flags    byte
	payload  []byte
}

func (p *cpu) read() (request, error) {
	m, err := p.in.Next()
	if err != nil {
		return request{}, err
	}
	r := request{
		m.Version, wire.Function(binary.BigEndian.Uint16(m.Data[3:])), binary.BigEndian.Uint16(m.Data[7:]),
		binary.BigEndian.Uint32(m.Data[9:]), m.Data[13], m.Data[14:],
	}
	if err := p.scope.check(r); err != nil {
		p.t.Error(err) // in every test that has a CPU
	}
	return r, nil
}

// expect reads a request, which must be f.
func (p *cpu) expect(f wire.Function) request {
	r, err := p.read()
	if err != nil || r.function != f {
		p.t.Errorf("CPU received %+v, %v; want %s", r, err, f)
	}
	return r
}

func (p *cpu) send(b []byte) {
	if _, err := p.stream.Write(b); err != nil {
		p.t.Logf("CPU: %v", err)
	}
}

func (p *cpu) sendHex(s string) { p.send(unhex(s)) }

func message(version byte, f wire.Function, seq uint16, payload string) []byte {
	b := binary.BigEndian.AppendUint16([]byte{0x32, 0, 0}, uint16(f))
	b = append(binary.BigEndian.AppendUint16(append(b, 0, 0), seq), 0)
	return bytes.Join(wire.Frames(version, append(b, unhex(payload)...), 0xFFFF), nil)
}

func (p *cpu) reply(r request, payload string) {
	p.scope.replied(r, unhex(payload))
	p.send(message(r.version, r.function, r.sequence, payload))
}

func (p *cpu) startTLS() {
	p.reply(p.expect(wire.FuncInitSSL), "00 00000000")
	p.handshake(&tls.Config{Certificates: []tls.Certificate{pki().cert}})
}

func (p *cpu) handshake(cfg *tls.Config) {
	conn := tls.Server(p.raw, cfg)
	if err := conn.Handshake(); err != nil {
		p.t.Logf("CPU: %v", err)
	}
	p.stream, p.in = conn, wire.NewReader(conn, 1<<20)
}

func (p *cpu) create() { p.reply(p.expect(wire.FuncCreateObject), "00"+createReply) }
func (p *cpu) setup()  { p.reply(p.expect(wire.FuncSetMultiVariables), "00 00000000") }
func (p *cpu) open()   { p.startTLS(); p.create(); p.setup() }
func (p *cpu) delete() { p.reply(p.expect(wire.FuncDeleteObject), "00 000003b3 00000000") }

// drain waits until the client has closed the connection. What comes until then is looked
// at as well: read does that.
func (p *cpu) drain() {
	for {
		if _, err := p.read(); err != nil {
			if errors.Is(err, wire.ErrMalformed) || errors.Is(err, wire.ErrLimit) || errors.Is(err, wire.ErrProtectedFrame) {
				p.t.Errorf("CPU received something that is no request: %v", err)
			}
			p.ignore()
			return
		}
	}
}

// ignore is drain for what is no S7commPlus: a handshake that the CPU does not take part in,
// and octets of a test.
func (p *cpu) ignore() { _, _ = io.Copy(io.Discard, p.stream) }

// startCPU runs script for one connection on loopback and returns its address.
// The test ends when the script has.
func startCPU(t *testing.T, tpdu int, script func(*cpu)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	acceptCPU(t, l, tpdu, script)
	return l.Addr().String()
}

// acceptCPU runs script for the next connection to l, and closes l after the test.
func acceptCPU(t *testing.T, l net.Listener, tpdu int, script func(*cpu)) {
	var wg sync.WaitGroup
	wg.Go(func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		iso, err := cotp.Accept(context.Background(), conn, cotp.ServerConfig{LocalSelector: []byte(remoteTSAP), MaxTPDULength: tpdu})
		if err != nil {
			t.Logf("CPU: %v", err)
			return
		}
		raw := newTSDUConn(iso)
		defer func() { _ = raw.Close() }()
		script(&cpu{t: t, raw: raw, stream: raw, in: wire.NewReader(raw, 1<<20)})
	})
	t.Cleanup(func() { _ = l.Close(); wg.Wait() })
}

func waitDone(t *testing.T, s *Session) {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the session does not end")
	}
}

func TestSession(t *testing.T) {
	anyone := slow()
	anyone.PinnedSHA256, anyone.InsecureAcceptAnyCertificate = nil, true
	withCA := slow()
	withCA.PinnedSHA256, withCA.RootCAs = nil, pki().roots
	for name, cfg := range map[string]Config{"CA": withCA, "pin": slow(), "any": anyone} {
		t.Run(name, func(t *testing.T) {
			var requests []request
			address := startCPU(t, 1024, func(p *cpu) {
				record := func(f wire.Function, payload string) {
					r := p.expect(f)
					requests = append(requests, r)
					p.reply(r, payload)
				}
				p.startTLS()
				record(wire.FuncCreateObject, "00"+createReply)
				record(wire.FuncSetMultiVariables, "00 00000000")
				record(wire.FuncDeleteObject, "00 000003b3 00000000")
				p.drain()
			})
			s, err := Dial(t.Context(), address, cfg)
			if err != nil {
				t.Fatal(err)
			}
			info := s.Info()
			if info.Device != testDevice || info.TLSVersion != tls.VersionTLS13 || info.CipherSuite == 0 || info.CertificateChecked != (name != "any") || sha256.Sum256(info.Certificate.Raw) != pki().pin {
				t.Errorf("%+v", info)
			}
			if s.Err() != nil {
				t.Errorf("open session: %v", s.Err())
			}
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			waitDone(t, s)
			if s.Err() != ErrClosed {
				t.Errorf("after Close: %v", s.Err())
			}
			want := []request{
				{1, wire.FuncCreateObject, 1, 288, 0x36, wire.CreateSession(1)[14:]},
				{2, wire.FuncSetMultiVariables, 2, testSession, 0x34, wire.SetupSession(2, testSession, unhex("0017 0000013a 823b 0004 05 823f 0015 00 00"))[14:]},
				{2, wire.FuncDeleteObject, 3, testSession, 0x34, wire.DeleteSession(3, testSession, 1)[14:]},
			}
			if len(requests) != len(want) {
				t.Fatalf("%d requests, want %d", len(requests), len(want))
			}
			for i, r := range requests {
				if w := want[i]; !bytes.Equal(r.payload, w.payload) || r.version != w.version || r.sequence != w.sequence || r.session != w.session || r.flags != w.flags {
					t.Errorf("request %d:\n got %+v\nwant %+v", i, r, w)
				}
			}
		})
	}
}

// A CPU may answer with a return value that is not 0 and still mean yes.
func TestSessionWithWarning(t *testing.T) {
	address := startCPU(t, 1024, func(p *cpu) {
		p.startTLS()
		p.reply(p.expect(wire.FuncCreateObject), "a0a08080808080 8011"+createReply)
		p.setup()
		p.delete()
	})
	s, err := Dial(t.Context(), address, slow())
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
}

// With the smallest TPDU the requests take more than one frame, and TLS more
// than one TSDU.
func TestSmallTPDU(t *testing.T) {
	address := startCPU(t, 128, func(p *cpu) { p.open(); p.delete() })
	s, err := Dial(t.Context(), address, slow())
	if err != nil {
		t.Fatal(err)
	}
	if n := s.fragmentSize(); n != 128-3-4-22-8 {
		t.Errorf("%d octets in a fragment", n)
	}
	_ = s.Close()
}

func TestOpenRefused(t *testing.T) {
	const failed = "d180b3a08086b9ff89 00000000"
	tests := []struct {
		name   string
		cfg    Config
		script func(*cpu)
		stage  Stage
		want   error
		code   uint64 // of a RefusedError
	}{
		{"no TLS, error reply", pinned(), func(p *cpu) {
			r := p.expect(wire.FuncInitSSL)
			r.function = 0x05A9
			p.reply(r, failed)
			p.drain()
		}, StageStartTLS, ErrTLSNotOffered, 0xA2019A00019CFF89},
		{"no TLS, error function with value 0", pinned(), func(p *cpu) {
			r := p.expect(wire.FuncInitSSL)
			r.function = 0x04B1
			p.reply(r, "00")
		}, StageStartTLS, ErrTLSNotOffered, 0},
		{"no TLS, failed return value", pinned(), func(p *cpu) {
			p.reply(p.expect(wire.FuncInitSSL), failed)
		}, StageStartTLS, ErrTLSNotOffered, 0xA2019A00019CFF89},
		{"no TLS after a yes", pinned(), func(p *cpu) {
			p.reply(p.expect(wire.FuncInitSSL), "00 00000000")
			p.sendHex("7201001432000004ca0000000100")
			p.ignore()
		}, StageTLS, ErrTLSNotOffered, 0},
		{"connection ends in place of a reply", pinned(), func(p *cpu) {
			p.expect(wire.FuncInitSSL)
		}, StageStartTLS, ErrDisconnected, 0},
		{"connection ends in place of TLS", pinned(), func(p *cpu) {
			p.reply(p.expect(wire.FuncInitSSL), "00 00000000")
		}, StageTLS, ErrDisconnected, 0},
		{"connection ends inside the handshake", pinned(), func(p *cpu) {
			p.reply(p.expect(wire.FuncInitSSL), "00 00000000")
			p.sendHex("16 0303 0040 02") // the header and first octet of a record
		}, StageTLS, ErrDisconnected, 0},
		{"another reply to InitSSL", pinned(), func(p *cpu) {
			p.sendHex(hex.EncodeToString(message(1, wire.FuncCreateObject, 0, "00")))
			p.drain()
		}, StageStartTLS, ErrProtocol, 0},
		{"another number", pinned(), func(p *cpu) {
			p.send(message(1, wire.FuncInitSSL, 9, "00"))
			p.drain()
		}, StageStartTLS, ErrProtocol, 0},
		{"notification", pinned(), func(p *cpu) {
			p.sendHex("7201000a 33000000000000000000 72010000")
			p.drain()
		}, StageStartTLS, ErrProtocol, 0},
		{"no return value", pinned(), func(p *cpu) {
			p.send(message(1, wire.FuncInitSSL, 0, ""))
			p.drain()
		}, StageStartTLS, ErrProtocol, 0},
		{"no response", pinned(), func(p *cpu) {
			p.sendHex("72010001 32 72010000")
			p.drain()
		}, StageStartTLS, ErrProtocol, 0},
		{"no frame", pinned(), func(p *cpu) {
			p.sendHex("32010000")
			p.drain()
		}, StageStartTLS, ErrProtocol, 0},
		{"session key in the clear", pinned(), func(p *cpu) {
			p.sendHex("72030024")
			p.drain()
		}, StageStartTLS, ErrSessionKey, 0},
		{"fatal event in the clear", pinned(), func(p *cpu) {
			p.sendHex(fatalEvent)
			p.drain()
		}, StageStartTLS, ErrDisconnected, 0},
		{"message over the limit", pinned(), func(p *cpu) {
			p.send(append(unhex("7201ffff"), make([]byte, 0xFFFF)...))
			p.sendHex("72010002")
			p.drain()
		}, StageStartTLS, ErrLimit, 0},
		{"TSDU over the limit", pinned(), func(p *cpu) {
			_ = p.raw.conn.WriteTSDU(context.Background(), make([]byte, maxTSDU+1))
			p.drain()
		}, StageStartTLS, ErrLimit, 0},
		{"data injected in front of TLS", pinned(), func(p *cpu) {
			r := p.expect(wire.FuncInitSSL)
			p.send(append(message(1, wire.FuncInitSSL, r.sequence, "00"), 0x16, 3, 3))
			p.drain()
		}, StageStartTLS, ErrProtocol, 0},
		{"session key under TLS", pinned(), func(p *cpu) {
			p.startTLS()
			p.expect(wire.FuncCreateObject)
			p.sendHex("72030024")
			p.drain()
		}, StageCreate, ErrSessionKey, 0},
		{"no session", pinned(), func(p *cpu) {
			p.startTLS()
			p.reply(p.expect(wire.FuncCreateObject), failed)
			p.drain()
		}, StageCreate, nil, 0xA2019A00019CFF89},
		{"unreadable session", pinned(), func(p *cpu) {
			p.startTLS()
			p.reply(p.expect(wire.FuncCreateObject), "00 01 01 a2")
			p.drain()
		}, StageCreate, ErrProtocol, 0},
		{"reply to another request", pinned(), func(p *cpu) {
			p.startTLS()
			r := p.expect(wire.FuncCreateObject)
			r.function = wire.FuncDeleteObject
			p.reply(r, "00")
			p.drain()
		}, StageCreate, ErrProtocol, 0},
		{"reply with another number", pinned(), func(p *cpu) {
			p.startTLS()
			r := p.expect(wire.FuncCreateObject)
			r.sequence++
			p.reply(r, "00"+createReply)
			p.drain()
		}, StageCreate, ErrProtocol, 0},
		{"connection ends in front of the session", pinned(), func(p *cpu) {
			p.startTLS()
			p.expect(wire.FuncCreateObject)
		}, StageCreate, ErrDisconnected, 0},
		{"setup refused", pinned(), func(p *cpu) {
			p.startTLS()
			p.create()
			p.reply(p.expect(wire.FuncSetMultiVariables), failed)
			p.delete() // the session exists, so it is deleted
			p.drain()
		}, StageSetup, nil, 0xA2019A00019CFF89},
		{"setup with a warning", pinned(), func(p *cpu) {
			p.startTLS()
			p.create()
			p.reply(p.expect(wire.FuncSetMultiVariables), "11")
			p.delete()
			p.drain()
		}, StageSetup, nil, 17},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, err := Dial(t.Context(), startCPU(t, 1024, tt.script), tt.cfg)
			if s != nil || err == nil {
				t.Fatalf("session %v, error %v", s, err)
			}
			opened := (*OpenError)(nil)
			if !errors.As(err, &opened) || opened.Stage != tt.stage || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("%v; want %q, %v", err, tt.stage, tt.want)
			}
			refused := (*RefusedError)(nil)
			if errors.As(err, &refused) && refused.Return != tt.code || refused == nil && (tt.code != 0 || tt.want == nil) {
				t.Errorf("%v; want return value 0x%X", err, tt.code)
			}
			if errors.Is(err, ErrClosed) {
				t.Errorf("%v: Close was not called", err)
			}
		})
	}
}

const fatalEvent = "72fe0028 00000000000000000000000000000000 00000017 00000001 00009d71 0000 0009 fffffffffffffffe"

func TestCertificateRefused(t *testing.T) {
	otherPin := sha256.Sum256([]byte("another certificate"))
	tests := map[string]Config{
		"unknown CA":    {RootCAs: x509.NewCertPool()},
		"another name":  {RootCAs: pki().roots, ServerName: "192.0.2.1"},
		"another pin":   {PinnedSHA256: [][32]byte{otherPin}},
		"several other": {PinnedSHA256: [][32]byte{otherPin, sha256.Sum256(nil)}},
	}
	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			created := make(chan bool, 1)
			address := startCPU(t, 1024, func(p *cpu) {
				p.startTLS()
				_, err := p.read()
				created <- err == nil
			})
			_, err := Dial(t.Context(), address, patient(cfg))
			var opened *OpenError
			var refused *CertificateError
			if !errors.Is(err, ErrCertificate) || !errors.As(err, &opened) || opened.Stage != StageTLS || !errors.As(err, &refused) {
				t.Fatal(err)
			}
			if refused.SHA256 != pki().pin || refused.Certificate == nil || refused.Err == nil || !strings.Contains(err.Error(), hex.EncodeToString(refused.SHA256[:])) {
				t.Errorf("%+v", refused)
			}
			if <-created {
				t.Error("the client went on")
			}
		})
	}
}

// TLS 1.2 is not enough.
func TestOldTLSRefused(t *testing.T) {
	address := startCPU(t, 1024, func(p *cpu) {
		p.reply(p.expect(wire.FuncInitSSL), "00 00000000")
		p.handshake(&tls.Config{Certificates: []tls.Certificate{pki().cert}, MaxVersion: tls.VersionTLS12})
	})
	_, err := Dial(t.Context(), address, pinned())
	var opened *OpenError
	if !errors.As(err, &opened) || opened.Stage != StageTLS || errors.Is(err, ErrTLSNotOffered) || errors.Is(err, ErrCertificate) {
		t.Error(err)
	}
}

func TestConfig(t *testing.T) {
	pin := pinned().PinnedSHA256
	bad := map[string]Config{
		"nothing":             {},
		"CA and pin":          {RootCAs: pki().roots, PinnedSHA256: pin},
		"CA and any":          {RootCAs: pki().roots, InsecureAcceptAnyCertificate: true},
		"pin and any":         {PinnedSHA256: pin, InsecureAcceptAnyCertificate: true},
		"name without a CA":   {PinnedSHA256: pin, ServerName: "plc"},
		"zero pin":            {PinnedSHA256: make([][32]byte, 1)},
		"negative open time":  {PinnedSHA256: pin, OpenTimeout: -1},
		"negative close time": {PinnedSHA256: pin, CloseTimeout: -1},
		"CA without a name":   {RootCAs: pki().roots},
	}
	for name, cfg := range bad {
		client, server := net.Pipe()
		if _, err := Open(t.Context(), client, cfg); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := server.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("%s: the connection is not closed: %v", name, err)
		}
		if name != "CA without a name" {
			if _, err := Dial(t.Context(), "127.0.0.1:1", cfg); !errors.Is(err, ErrConfig) {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	if _, err := Open(t.Context(), nil, pinned()); !errors.Is(err, ErrConfig) {
		t.Error(err)
	}
	for _, address := range []string{"", ":102"} {
		if _, err := Dial(t.Context(), address, pinned()); !errors.Is(err, ErrConfig) {
			t.Errorf("%q: %v", address, err)
		}
	}
}

func TestDialErrors(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	address := l.Addr().String()
	_ = l.Close()
	var opened *OpenError
	if _, err := Dial(t.Context(), address, pinned()); !errors.As(err, &opened) || opened.Stage != StageConnect {
		t.Errorf("nobody listens: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, address := range []string{"192.0.2.1", "[2001:db8::1]", "2001:db8::1"} { // never reached
		if _, err := Dial(ctx, address, pinned()); !errors.Is(err, context.Canceled) || !errors.As(err, &opened) || opened.Stage != StageConnect {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestTransportRefused(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	defer func() { _ = l.Close() }()
	go func() {
		if conn, err := l.Accept(); err == nil {
			_ = conn.Close()
		}
	}()
	var opened *OpenError
	if _, err := Dial(t.Context(), l.Addr().String(), pinned()); !errors.As(err, &opened) || opened.Stage != StageTransport {
		t.Error(err)
	}
}

// A connection that is closed already fails like any other, whatever the
// setting of its keep-alive does.
func TestOpenClosedConnection(t *testing.T) {
	conn, err := net.Dial("tcp", startCPU(t, 1024, func(*cpu) {}))
	must(err)
	_ = conn.Close()
	var opened *OpenError
	if _, err := Open(t.Context(), conn, pinned()); !errors.As(err, &opened) || opened.Stage != StageTransport {
		t.Error(err)
	}
}

// oneWrite is a connection that breaks after the first write, the COTP
// connect request.
type oneWrite struct {
	net.Conn
	writes atomic.Int32
}

func (c *oneWrite) Write(p []byte) (int, error) {
	if c.writes.Add(1) > 1 {
		return 0, io.ErrClosedPipe
	}
	return c.Conn.Write(p)
}

func TestStartOfTLSNotSent(t *testing.T) {
	conn, err := net.Dial("tcp", startCPU(t, 1024, (*cpu).drain))
	must(err)
	var opened *OpenError
	_, err = Open(t.Context(), &oneWrite{Conn: conn}, pinned())
	if !errors.Is(err, ErrDisconnected) || !errors.As(err, &opened) || opened.Stage != StageStartTLS {
		t.Error(err)
	}
}

// onLog calls itself for every line of the log.
type onLog func(line []byte)

func (f onLog) Write(p []byte) (int, error) { f(p); return len(p), nil }

// The context ends when the last reply has been received, and is not handled
// yet: no session is returned then. The event in the same TLS record as the
// reply gives the moment.
func TestContextEndsWithLastReply(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := pinned()
	cfg.Logger = slog.New(slog.NewTextHandler(onLog(func(line []byte) {
		if bytes.Contains(line, []byte("system event")) {
			cancel()
		}
	}), &slog.HandlerOptions{Level: slog.LevelDebug}))
	event := unhex(strings.Replace(fatalEvent, "fffffffffffffffe", "0000000000000001", 1))
	s, err := Dial(ctx, startCPU(t, 1024, func(p *cpu) {
		p.startTLS()
		p.create()
		r := p.expect(wire.FuncSetMultiVariables)
		p.send(append(event, message(r.version, r.function, r.sequence, "00 00000000")...))
		p.drain()
	}), cfg)
	var opened *OpenError
	if s != nil || !errors.Is(err, context.Canceled) || !errors.As(err, &opened) || opened.Stage != StageSetup {
		t.Errorf("session %v, error %v", s, err)
	}
}

// A CPU that stops answering: at every stage the context and the timeout end
// the opening, and nothing is left running (goleak).
func TestOpenEnds(t *testing.T) {
	scripts := map[Stage]func(*cpu){
		StageStartTLS: func(p *cpu) { p.drain() },
		StageTLS:      func(p *cpu) { p.reply(p.expect(wire.FuncInitSSL), "00 00000000"); p.ignore() },
		StageCreate:   func(p *cpu) { p.startTLS(); p.drain() },
		StageSetup:    func(p *cpu) { p.startTLS(); p.create(); p.drain() },
	}
	for stage, script := range scripts {
		for _, how := range []string{"cancel", "deadline", "OpenTimeout"} {
			t.Run(string(stage)+"/"+how, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cfg, want := pinned(), context.DeadlineExceeded
				const after = 300 * time.Millisecond
				switch how {
				case "cancel":
					want = context.Canceled
					defer time.AfterFunc(after, cancel).Stop()
				case "deadline":
					ctx, cancel = context.WithTimeout(ctx, after)
					defer cancel()
				case "OpenTimeout":
					cfg.OpenTimeout = after
				}
				start := time.Now()
				_, err := Dial(ctx, startCPU(t, 1024, script), cfg)
				var opened *OpenError
				if !errors.Is(err, want) || !errors.As(err, &opened) || opened.Stage != stage {
					t.Errorf("%v; want %q, %v", err, stage, want)
				}
				if d := time.Since(start); d > 5*time.Second {
					t.Errorf("took %s", d)
				}
			})
		}
	}
}

// opened returns a session with a CPU that does after once it is open.
func opened(t *testing.T, cfg Config, after func(*cpu)) *Session {
	t.Helper()
	s, err := Dial(t.Context(), startCPU(t, 1024, func(p *cpu) { p.open(); after(p) }), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestContextEndsOpeningOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	deleted := make(chan bool, 1)
	s, err := Dial(ctx, startCPU(t, 1024, func(p *cpu) {
		p.open()
		r, err := p.read()
		deleted <- err == nil && r.function == wire.FuncDeleteObject
	}), pinned())
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-s.Done():
		t.Fatalf("the session ended: %v", s.Err())
	case <-time.After(50 * time.Millisecond):
	}
	_ = s.Close()
	if !<-deleted {
		t.Error("the session was not deleted")
	}
}

func TestSessionEnds(t *testing.T) {
	tests := map[string]struct {
		script func(*cpu)
		want   error
	}{
		"connection lost":       {func(*cpu) {}, ErrDisconnected},
		"TLS closed":            {func(p *cpu) { _ = p.stream.Close() }, ErrDisconnected},
		"fatal event":           {func(p *cpu) { p.sendHex(fatalEvent); p.drain() }, ErrDisconnected},
		"unreadable event":      {func(p *cpu) { p.sendHex("72fe000100"); p.drain() }, ErrProtocol},
		"session key":           {func(p *cpu) { p.sendHex("72030024"); p.drain() }, ErrSessionKey},
		"reply without request": {func(p *cpu) { p.send(message(2, wire.FuncSetMultiVariables, 2, "00")); p.drain() }, ErrProtocol},
		"no response":           {func(p *cpu) { p.sendHex("72020001 31 72020000"); p.drain() }, ErrProtocol},
		"message over the limit": {func(p *cpu) {
			p.send(append(unhex("7202ffff"), make([]byte, 0xFFFF)...))
			p.sendHex("72020002")
			p.drain()
		}, ErrLimit},
		"clear text": {func(p *cpu) {
			_, _ = p.raw.Write(unhex("7202000100"))
			_, _ = io.Copy(io.Discard, p.raw)
		}, ErrDisconnected},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := opened(t, pinned(), tt.script)
			waitDone(t, s)
			first := s.Err()
			if !errors.Is(first, tt.want) {
				t.Errorf("%v; want %v", first, tt.want)
			}
			if err := s.Close(); err != nil || s.Err() != first {
				t.Errorf("Close: %v; the reason is now %v", err, s.Err())
			}
		})
	}
}

// Events and notifications are read, and change nothing.
func TestSessionSkips(t *testing.T) {
	var log syncBuffer
	cfg := slow()
	cfg.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	address := startCPU(t, 1024, func(p *cpu) {
		const event = "72fe0010 00000000 00000400 00000000 00000000"
		r := p.expect(wire.FuncInitSSL)
		p.sendHex(event)
		p.reply(r, "00 00000000")
		p.handshake(&tls.Config{Certificates: []tls.Certificate{pki().cert}})
		p.sendHex(event)
		p.create()
		p.sendHex(event + "72fe0000")
		p.setup()
		p.sendHex("7202000a 33000000000000000000 72020000")
		p.sendHex("72fe0016 00000000000000000000000000000000 4c4f474f5554")
		p.delete()
		p.drain()
	})
	s, err := Dial(t.Context(), address, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	for _, want := range []string{"text=LOGOUT", "notification ignored", "session open", "session deleted\" error=<nil>", "session ended"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log has no %q:\n%s", want, log.String())
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *syncBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func TestWarningWithoutCheck(t *testing.T) {
	var log syncBuffer
	s := opened(t, patient(Config{InsecureAcceptAnyCertificate: true, Logger: slog.New(slog.NewTextHandler(&log, nil))}), func(p *cpu) { p.delete() })
	_ = s.Close()
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "not checked") {
		t.Errorf("log: %s", log.String())
	}
}

// Close has its limit when the CPU does not answer the last request, and when
// it does not even read it.
func TestCloseIsBounded(t *testing.T) {
	cfg := pinned()
	cfg.CloseTimeout = 200 * time.Millisecond
	t.Run("no answer", func(t *testing.T) {
		s := opened(t, cfg, func(p *cpu) { p.drain() })
		start := time.Now()
		_ = s.Close()
		if d := time.Since(start); d < cfg.CloseTimeout || d > 5*time.Second {
			t.Errorf("took %s", d)
		}
		if s.Err() != ErrClosed {
			t.Error(s.Err())
		}
	})
	t.Run("not read", func(t *testing.T) {
		client, server := net.Pipe() // a write waits for its read
		release := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			iso, err := cotp.Accept(context.Background(), server, cotp.ServerConfig{MaxTPDULength: 1024})
			must(err)
			raw := newTSDUConn(iso)
			defer func() { _ = raw.Close() }()
			(&cpu{t: t, raw: raw, stream: raw, in: wire.NewReader(raw, 1<<20)}).open()
			<-release
		})
		s, err := Open(t.Context(), client, cfg)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_ = s.Close()
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("took %s", d)
		}
		close(release)
		wg.Wait()
	})
	t.Run("refused", func(t *testing.T) {
		s := opened(t, slow(), func(p *cpu) { p.reply(p.expect(wire.FuncDeleteObject), "83ff7f"); p.drain() })
		if err := s.Close(); err != nil || s.Err() != ErrClosed {
			t.Errorf("%v, %v", err, s.Err())
		}
	})
}

func TestCloseTwiceAndAtOnce(t *testing.T) {
	requests := make(chan int, 1)
	s := opened(t, slow(), func(p *cpu) {
		n := 0
		for {
			r, err := p.read()
			if err != nil {
				requests <- n
				return
			}
			n++
			p.reply(r, "00")
		}
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			select {
			case <-s.Done():
			default:
				t.Error("Close returned before the end of the session")
			}
			_, _ = s.Info(), s.Err()
		})
	}
	wg.Wait()
	_ = s.Close()
	if n := <-requests; n != 1 {
		t.Errorf("%d requests to delete the session", n)
	}
}

// A reply counts also when the connection ends right behind it, whichever of
// the two the client sees first.
func TestReplyThenEnd(t *testing.T) {
	for range 50 {
		s, err := Dial(t.Context(), startCPU(t, 1024, (*cpu).open), pinned())
		if err != nil {
			t.Fatal(err)
		}
		waitDone(t, s)
		if !errors.Is(s.Err(), ErrDisconnected) {
			t.Error(s.Err())
		}
		_ = s.Close()
	}
}

// The same without a connection: both are there before the wait begins. Go
// picks one of them at random, so it takes some rounds to see both.
func TestWaitPrefersReply(t *testing.T) {
	s := &Session{done: make(chan struct{}), err: ErrDisconnected}
	close(s.done)
	x := &exchange{reply: make(chan wire.Response, 1)}
	for range 100 {
		x.reply <- wire.Response{Sequence: 7}
		if reply, err := s.wait(t.Context(), x); err != nil || reply.Sequence != 7 {
			t.Fatalf("%+v, %v", reply, err)
		}
	}
	if reply, err := s.wait(t.Context(), x); err != ErrDisconnected {
		t.Errorf("a reply that was not sent: %+v, %v", reply, err)
	}
}

func TestStreamAdapter(t *testing.T) {
	address := startCPU(t, 1024, func(p *cpu) {
		p.send([]byte("abc"))
		p.ignore()
	})
	conn, err := net.Dial("tcp", address)
	must(err)
	iso, err := cotp.Connect(t.Context(), conn, cotp.ClientConfig{RemoteSelector: []byte(remoteTSAP), MaxTPDULength: 1024})
	must(err)
	c := newTSDUConn(iso)
	defer func() { _ = c.Close() }()
	if c.LocalAddr().String() != conn.LocalAddr().String() || c.RemoteAddr().String() != address {
		t.Errorf("%s, %s", c.LocalAddr(), c.RemoteAddr())
	}
	if n, err := c.Read(nil); n != 0 || err != nil {
		t.Errorf("nothing to read into: %d, %v", n, err)
	}
	p := make([]byte, 2)
	for _, want := range []string{"ab", "c"} {
		if n, err := c.Read(p); err != nil || string(p[:n]) != want {
			t.Errorf("%q, %v; want %q", p[:n], err, want)
		}
	}
	must(c.SetReadDeadline(time.Now().Add(20 * time.Millisecond)))
	if _, err := c.Read(p); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("read deadline: %v", err)
	}
	must(c.SetDeadline(time.Unix(1, 0)))
	if _, err := c.Write(p); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("write deadline: %v", err)
	}
	must(c.SetWriteDeadline(time.Time{}))
	if n, err := c.Write(make([]byte, 5000)); n != 5000 || err != nil {
		t.Errorf("after the deadline: %d, %v", n, err)
	}
}
