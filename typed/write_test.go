// SPDX-License-Identifier: MIT

package typed_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/typed"
	"github.com/otfabric/go-s7comm/wire"
)

// valveDB is a data block with a value of each kind, written down by hand.
type valveDB struct {
	Set    float32       `s7:"0.0" s7type:"Real" s7name:"Set"`
	Open   bool          `s7:"4.0" s7type:"Bool" s7name:"Open"`
	Close  bool          `s7:"4.1" s7type:"Bool" s7name:"Close"`
	Limits limits        `s7:"6.0" s7type:"Struct" s7name:"Limits"`
	Axis   [2]limits     `s7:"10.0" s7type:"Array[1..2] of Struct" s7step:"4.0" s7name:"Axis"`
	Grid   [2][2]int8    `s7:"18.0" s7type:"Array[0..1,5..6] of SInt" s7step:"2.0 1.0" s7name:"Grid"`
	Long   float64       `s7:"22.0" s7type:"LReal" s7name:"Long"`
	Wait   time.Duration `s7:"30.0" s7type:"Time" s7name:"Wait"`
	Name   string        `s7:"34.0" s7type:"String[4]" s7name:"Name"`
	Slot   uint16        `s7:"40.0" s7type:"HW_IO" s7name:"Slot"`
	Marker [5]uint32     `s7:"42.0" s7type:"Array[0..4] of DWord" s7step:"4.0" s7name:"LayoutMarker"`
}

type limits struct {
	Low  int16 `s7:"0.0" s7type:"Int" s7name:"Low"`
	High int16 `s7:"2.0" s7type:"Int" s7name:"High"`
}

const valvePolicy = "5d1f0f0c0f6bb0c2a3e2b1f7a9d86e54c7b8a9101112131415161718191a1b1c"

const valveDigest = "bb337525069a1a44fbf3744afb876188c36b963b0489dedfb270d3b8ccf99917"

func valveBlock() typed.Block {
	return typed.Block{Name: "Valve", Number: 20, Size: 62, Layout: "verified", Digest: valveDigest, Policy: valvePolicy}
}

var (
	valve = typed.Whole[valveDB](valveBlock())
	set   = typed.WritableMember[float32](valve, "0.0", "Set")
	open  = typed.WritableMember[bool](valve, "4.0", "Open")
	shut  = typed.WritableMember[bool](valve, "4.1", "Close")
	high  = typed.WritableMember[int16](valve, "8.0", "Limits", "High")
	low2  = typed.WritableMember[int16](valve, "14.0", "Axis", 2, "Low")
	grid  = typed.WritableMember[int8](valve, "20.0", "Grid", 1, 5)
	long  = typed.WritableMember[float64](valve, "22.0", "Long")
	wait  = typed.WritableMember[time.Duration](valve, "30.0", "Wait")
)

func markerBytes(digest string) []byte {
	var b []byte
	for _, w := range marker.Of(digest, valvePolicy) {
		b = binary.BigEndian.AppendUint32(b, w)
	}
	return b
}

// wireTap counts the jobs that a client sends, by function, and can act on a write.
type wireTap struct {
	net.Conn
	tap *tap
}

type tap struct {
	writes, all atomic.Int32
	lose        atomic.Bool // cut the connection after the write was sent
	asked       func()      // called before each request of a client; set while none is under way

	// another, when it is set, makes another answer of the S7 message that answers a
	// write. received is what is left of the last frame: only Read uses it.
	another  atomic.Pointer[func([]byte) []byte]
	received []byte
}

// Read gives what the controller sent, frame by frame.
func (w wireTap) Read(b []byte) (int, error) {
	if len(w.tap.received) == 0 {
		frame := make([]byte, 4)
		if _, err := io.ReadFull(w.Conn, frame); err != nil {
			return 0, err
		}
		frame = append(frame, make([]byte, int(binary.BigEndian.Uint16(frame[2:]))-4)...)
		if _, err := io.ReadFull(w.Conn, frame[4:]); err != nil {
			return 0, err
		}
		change := w.tap.another.Load()
		if change != nil && len(frame) > 19 && frame[8] == byte(wire.ROSCTRAckData) && frame[19] == wire.FuncWriteVar {
			frame = append(frame[:7], (*change)(frame[7:])...)
			binary.BigEndian.PutUint16(frame[2:], uint16(len(frame)))
		}
		w.tap.received = frame
	}
	n := copy(b, w.tap.received)
	w.tap.received = w.tap.received[n:]
	return n, nil
}

// A frame has TPKT (4), COTP DT (3), the S7 header (10) and the function.
func (w wireTap) Write(b []byte) (int, error) {
	job := len(b) > 17 && b[0] == 3 && b[7] == 0x32 && b[8] == byte(wire.ROSCTRJob) && b[17] == wire.FuncWriteVar
	if len(b) > 17 && b[0] == 3 && b[7] == 0x32 {
		w.tap.all.Add(1)
		if w.tap.asked != nil {
			w.tap.asked()
		}
	}
	if !job {
		return w.Conn.Write(b)
	}
	w.tap.writes.Add(1)
	n, err := w.Conn.Write(b)
	if w.tap.lose.Load() {
		time.Sleep(50 * time.Millisecond) // the server carries it out
		_ = w.Close()
	}
	return n, err
}

type plantSim struct {
	srv   *server.Server
	c     *client.Client
	tap   *tap
	image []byte
}

// tell makes the controller answer the length of a data block.
func (p *plantSim) tell(t *testing.T, asked, number, size int) {
	t.Helper()
	info, err := wire.EncodeBlockInfoRecord(wire.BlockInfoData{Language: 5, SubBlockType: 0x0A, Number: number, MC7Size: size})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.srv.SetBlocks([]server.Block{{Type: wire.BlockTypeDB, Number: asked, Info: info}}); err != nil {
		t.Fatal(err)
	}
}

func (p *plantSim) put(t *testing.T, at int, b []byte) {
	t.Helper()
	if err := p.srv.Write(server.AreaDB, 20, at, b); err != nil {
		t.Fatal(err)
	}
}

func (p *plantSim) bytes(t *testing.T) []byte {
	t.Helper()
	b, err := p.srv.Read(server.AreaDB, 20, 0, 62)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sim starts a controller with the data block, its marker and its length. Every byte
// before the marker is 0xA5, so that one that changes is seen.
func sim(t *testing.T, readOnly bool, options ...client.Option) *plantSim {
	t.Helper()
	p := silent(t, readOnly, options...)
	p.tell(t, 20, 20, 62)
	return p
}

// silent is sim with a controller that has no service for the length of a block.
func silent(t *testing.T, readOnly bool, options ...client.Option) *plantSim {
	t.Helper()
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	image := append(bytes.Repeat([]byte{0xA5}, 42), markerBytes(valveDigest)...)
	if err := srv.RegisterDB(20, image, server.AreaOptions{ReadOnly: readOnly}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), ln) }()
	p := &plantSim{srv: srv, tap: &tap{}, image: image}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return wireTap{conn, p.tap}, nil
	}
	p.c = client.New("127.0.0.1", append([]client.Option{client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 1), client.WithTimeout(time.Minute), client.WithDialer(dial)}, options...)...)
	t.Cleanup(func() {
		_ = p.c.Close()
		_ = srv.Close()
		if err := <-done; !errors.Is(err, server.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	})
	if err := p.c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	return p
}

func always(context.Context, typed.Operation) error { return nil }

// refused writes v and checks that no write was sent and nothing changed.
func refused[T any](t *testing.T, name string, p *plantSim, wr *typed.Writer, w typed.Writable[T], v T, want ...error) {
	t.Helper()
	before, sent := p.bytes(t), p.tap.writes.Load()
	outcome, err := w.Write(t.Context(), wr, v)
	if outcome != typed.OutcomeNotSent || err == nil {
		t.Errorf("%s: %s, %v", name, outcome, err)
	}
	for _, is := range want {
		if !errors.Is(err, is) {
			t.Errorf("%s: %v, want %v", name, err, is)
		}
	}
	if n := p.tap.writes.Load() - sent; n != 0 || !bytes.Equal(before, p.bytes(t)) {
		t.Errorf("%s: %d writes sent", name, n)
	}
}

// written writes v and checks that one write was sent, and that no bit but those of
// the value changed.
func written[T comparable](t *testing.T, p *plantSim, wr *typed.Writer, w typed.Writable[T], v T, at int, value []byte, mask byte) {
	t.Helper()
	want, sent := p.bytes(t), p.tap.writes.Load()
	for i, b := range value {
		want[at+i] = want[at+i]&^mask | b&mask
	}
	outcome, err := w.Write(t.Context(), wr, v)
	if outcome != typed.OutcomeAcknowledged || err != nil {
		t.Fatalf("%s: %s, %v", w.Name(), outcome, err)
	}
	if got := p.bytes(t); !bytes.Equal(got, want) {
		t.Errorf("%s:\n%x, want\n%x", w.Name(), got, want)
	}
	if n := p.tap.writes.Load() - sent; n != 1 {
		t.Errorf("%s: %d writes sent", w.Name(), n)
	}
	if got, err := w.ReadOnly().Read(t.Context(), p.c); err != nil || got != v {
		t.Errorf("%s: read %v, %v", w.Name(), got, err)
	}
}

func TestWrite(t *testing.T) {
	p := sim(t, false)
	var asked []typed.Operation
	wr := typed.NewWriter(p.c, func(_ context.Context, op typed.Operation) error {
		asked = append(asked, op)
		return nil
	})
	written(t, p, wr, set, 25.5, 0, []byte{0x41, 0xCC, 0, 0}, 0xFF)
	written(t, p, wr, open, false, 4, []byte{0}, 0x01)
	written(t, p, wr, shut, true, 4, []byte{0x02}, 0x02)
	written(t, p, wr, shut, false, 4, []byte{0}, 0x02)
	written(t, p, wr, high, -2, 8, []byte{0xFF, 0xFE}, 0xFF)
	written(t, p, wr, low2, 300, 14, []byte{0x01, 0x2C}, 0xFF)
	written(t, p, wr, grid, -1, 20, []byte{0xFF}, 0xFF)
	written(t, p, wr, long, 1.5, 22, []byte{0x3F, 0xF8, 0, 0, 0, 0, 0, 0}, 0xFF)
	written(t, p, wr, wait, -time.Millisecond, 30, []byte{0xFF, 0xFF, 0xFF, 0xFF}, 0xFF)
	if len(asked) != 9 {
		t.Fatalf("asked %d times for 9 writes", len(asked))
	}
	if op := asked[5]; op.Name != "Valve.Axis[2].Low" || op.At != "14.0" || op.Type != "Int" || op.Value != int16(300) || op.Block != valveBlock() {
		t.Errorf("%+v", op)
	}
	if asked[6].Name != "Valve.Grid[1][5]" || asked[1].At != "4.0" || asked[1].Type != "Bool" || asked[8].Type != "Time" {
		t.Errorf("%+v", asked)
	}
}

// The evidence for a write. Only the right marker permits one, and only when nothing
// contradicts it.
func TestWriteEvidence(t *testing.T) {
	stale := markerBytes(strings.Repeat("0", 64))
	version := markerBytes(valveDigest)
	version[3]++
	for _, test := range []struct {
		name   string
		change func(*testing.T, *plantSim)
		want   error // nil: the write is sent
	}{
		{"the right marker and length", func(*testing.T, *plantSim) {}, nil},
		{"another length", func(t *testing.T, p *plantSim) { p.tell(t, 20, 20, 64) }, typed.ErrBlock},
		{"a shorter one", func(t *testing.T, p *plantSim) { p.tell(t, 20, 20, 61) }, typed.ErrBlock},
		{"the length of another block", func(t *testing.T, p *plantSim) { p.tell(t, 20, 21, 62) }, typed.ErrUnverified},
		{"no such block among others", func(t *testing.T, p *plantSim) { p.tell(t, 21, 21, 62) }, typed.ErrUnverified},
		{"the right length and no marker", func(t *testing.T, p *plantSim) { p.put(t, 42, make([]byte, 20)) }, typed.ErrMarker},
		{"the right length and other values", func(t *testing.T, p *plantSim) { p.put(t, 42, bytes.Repeat([]byte{0xA5}, 20)) }, typed.ErrMarker},
		{"the right length and a stale marker", func(t *testing.T, p *plantSim) { p.put(t, 42, stale) }, typed.ErrMarker},
		{"a marker of another version", func(t *testing.T, p *plantSim) { p.put(t, 42, version) }, typed.ErrMarker},
		{"one bit of the marker changed", func(t *testing.T, p *plantSim) { p.put(t, 61, []byte{version[19] ^ 1}) }, typed.ErrMarker},
		{"a stale marker and another length", func(t *testing.T, p *plantSim) { p.put(t, 42, stale); p.tell(t, 20, 20, 64) }, typed.ErrBlock},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := sim(t, false)
			wr := typed.NewWriter(p.c, always)
			test.change(t, p)
			if test.want == nil {
				written(t, p, wr, set, 1, 0, []byte{0x3F, 0x80, 0, 0}, 0xFF)
				return
			}
			refused(t, test.name, p, wr, set, 1, test.want)
		})
	}
}

// A controller that does not tell the length gets no write, also when the marker is the
// right one: nobody has seen what that answer means.
func TestWriteWithoutLength(t *testing.T) {
	p := silent(t, false)
	if err := valveBlock().CheckMarker(t.Context(), p.c); err != nil {
		t.Fatalf("the marker is not the right one: %v", err)
	}
	if err := valveBlock().Check(t.Context(), p.c); !errors.Is(err, typed.ErrUnverified) || !strings.Contains(err.Error(), "0x8104") {
		t.Fatalf("the controller has the service: %v", err)
	}
	wr := typed.NewWriter(p.c, always)
	refused(t, "no service for the length", p, wr, set, 1, typed.ErrUnverified)
	p.put(t, 42, make([]byte, 20))
	refused(t, "and no marker", p, wr, set, 1, typed.ErrUnverified)
	// It is asked for each write: when it tells the length, and the marker is there,
	// the write is sent.
	p.put(t, 42, markerBytes(valveDigest))
	p.tell(t, 20, 20, 62)
	written(t, p, wr, set, 1, 0, []byte{0x3F, 0x80, 0, 0}, 0xFF)
}

// The length is right, and the marker cannot be read: the memory is shorter than what
// the controller tells.
func TestWriteMarkerUnreadable(t *testing.T) {
	p := sim(t, false)
	b := valveBlock()
	b.Number = 21
	if err := p.srv.RegisterDB(21, make([]byte, 50), server.AreaOptions{}); err != nil {
		t.Fatal(err)
	}
	p.tell(t, 21, 21, 62)
	if err := b.Check(t.Context(), p.c); err != nil {
		t.Fatal(err)
	}
	short := typed.WritableMember[float32](typed.Whole[valveDB](b), "0.0", "Set")
	refused(t, "a marker that cannot be read", p, typed.NewWriter(p.c, always), short, 1, typed.ErrUnverified)
}

func TestWriteValue(t *testing.T) {
	p := sim(t, false)
	never := typed.NewWriter(p.c, func(context.Context, typed.Operation) error {
		t.Error("asked to authorize what is no value")
		return nil
	})
	sent := p.tap.all.Load()
	refused(t, "NaN", p, never, set, float32(math.NaN()), typed.ErrValue)
	refused(t, "infinity", p, never, set, float32(math.Inf(1)), typed.ErrValue)
	refused(t, "infinity of 8 bytes", p, never, long, math.Inf(-1), typed.ErrValue)
	refused(t, "a part of a millisecond", p, never, wait, time.Microsecond, typed.ErrValue)
	refused(t, "too long a time", p, never, wait, 25*24*time.Hour, typed.ErrValue)
	if n := p.tap.all.Load() - sent; n != 0 {
		t.Errorf("%d requests for values that are none", n)
	}
}

func TestAuthorize(t *testing.T) {
	p := sim(t, false)
	sent := p.tap.all.Load()
	no := errors.New("not in this mode")
	refused(t, "refused", p, typed.NewWriter(p.c, func(context.Context, typed.Operation) error { return no }), set, 1, typed.ErrNotAuthorized, no)
	refused(t, "no function", p, typed.NewWriter(p.c, nil), set, 1, typed.ErrNotAuthorized)
	refused(t, "the zero Writer", p, &typed.Writer{}, set, 1, typed.ErrNotAuthorized)
	refused(t, "no Writer", p, nil, set, 1, typed.ErrNotAuthorized)
	if n := p.tap.all.Load() - sent; n != 0 {
		t.Errorf("%d requests without an authorization", n)
	}
	// It may use the client and the Writer.
	var wr *typed.Writer
	wr = typed.NewWriter(p.c, func(ctx context.Context, op typed.Operation) error {
		if op.Name != set.Name() {
			return nil
		}
		if _, err := shut.Write(ctx, wr, true); err != nil {
			return err
		}
		return op.Block.CheckMarker(ctx, p.c)
	})
	if outcome, err := set.Write(t.Context(), wr, 1); outcome != typed.OutcomeAcknowledged || err != nil {
		t.Errorf("%s, %v", outcome, err)
	}
}

// A client that may only read refuses a write before anything is asked or sent.
func TestReadOnlyClient(t *testing.T) {
	p := sim(t, false, client.WithAllowedJobs(wire.FuncReadVar))
	sent := p.tap.all.Load()
	refused(t, "a client that may only read", p, typed.NewWriter(p.c, func(context.Context, typed.Operation) error {
		t.Error("asked")
		return nil
	}), set, 1)
	if n := p.tap.all.Load() - sent; n != 0 {
		t.Errorf("%d requests", n)
	}
}

func TestWriteRefusedByController(t *testing.T) {
	p := sim(t, true)
	wr := typed.NewWriter(p.c, always)
	for range 2 { // it is no unknown outcome: the next one is sent
		outcome, err := set.Write(t.Context(), wr, 1)
		refusal, ok := errors.AsType[*wire.S7Error](err)
		if outcome != typed.OutcomeRefused || !ok || refusal.Code != wire.RetCodeAccessFault {
			t.Errorf("%s, %v", outcome, err)
		}
	}
	if n := p.tap.writes.Load(); n != 2 || !bytes.Equal(p.bytes(t), p.image) || len(wr.Unresolved()) != 0 {
		t.Errorf("%d writes, %v", n, wr.Unresolved())
	}
}

// The answer to a write is lost. It was carried out, and nobody can know. No other
// one is sent until somebody says that it is resolved.
func TestWriteUnknown(t *testing.T) {
	p := sim(t, false)
	wr := typed.NewWriter(p.c, always)
	p.tap.lose.Store(true)
	outcome, err := set.Write(t.Context(), wr, 1)
	if outcome != typed.OutcomeUnknown || !errors.Is(err, client.ErrOutcomeUnknown) || p.tap.writes.Load() != 1 {
		t.Fatalf("%s, %v, %d writes", outcome, err, p.tap.writes.Load())
	}
	if got := p.bytes(t); !bytes.Equal(got[:4], []byte{0x3F, 0x80, 0, 0}) {
		t.Errorf("the server did not carry it out: %x", got[:4])
	}
	p.tap.lose.Store(false)
	if err := p.c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	refused(t, "the same value again", p, wr, set, 1, typed.ErrUnresolved)
	refused(t, "another value", p, wr, set, 2, typed.ErrUnresolved)
	if got := wr.Unresolved(); !slices.Equal(got, []string{"Valve.Set"}) {
		t.Errorf("%v", got)
	}
	written(t, p, wr, high, 5, 8, []byte{0, 5}, 0xFF) // another place
	wr.Resolve("Valve.High")                          // not this one
	refused(t, "after Resolve of another one", p, wr, set, 1, typed.ErrUnresolved)
	wr.Resolve(set.Name())
	written(t, p, wr, set, 2, 0, []byte{0x40, 0, 0, 0}, 0xFF)
}

// hostile is a context of the program itself, whose code runs within a write.
type hostile struct {
	context.Context
	end func()
}

func (h hostile) Err() error {
	h.end()
	return h.Context.Err()
}

// When code of the program panics after the octets have left, or ends the goroutine, Write
// does not return, and the value has no outcome. The program goes on, as an HTTP server
// does.
func TestWriteDoesNotReturn(t *testing.T) {
	for name, end := range map[string]func(){"panic": func() { panic("of the program") }, "goexit": runtime.Goexit} {
		t.Run(name, func(t *testing.T) {
			p := sim(t, false, client.WithRequestTimeout(0))
			wr := typed.NewWriter(p.c, always)
			ctx := hostile{context.Background(), func() {
				if p.tap.writes.Load() > 0 {
					end()
				}
			}}
			done := make(chan bool)
			go func() {
				returned := false
				defer func() {
					_ = recover()
					done <- returned
				}()
				_, _ = set.Write(ctx, wr, 1)
				returned = true
			}()
			if <-done {
				t.Fatal("the client caught it: this test shows nothing")
			}
			if got := wr.Unresolved(); !slices.Equal(got, []string{"Valve.Set"}) {
				t.Errorf("%v", got)
			}
			if err := p.c.Connect(t.Context()); err != nil {
				t.Fatal(err)
			}
			refused(t, "again", p, wr, set, 2, typed.ErrUnresolved)
			written(t, p, wr, high, 5, 8, []byte{0, 5}, 0xFF) // the turn was given back
			wr.Resolve(set.Name())
			written(t, p, wr, set, 2, 0, []byte{0x40, 0, 0, 0}, 0xFF)
		})
	}
}

// The controller carries the write out, and its answer says nothing about that. The
// outcome is unknown, as when no answer came, and the next write of this value is not
// sent until somebody has looked and says so. An S7 answer to a write has its reference
// at 4, the lengths of its two parts at 6 and 8, the error at 10, then the function, the
// number of items and a code for each.
func TestWriteAnswerThatCannotBeUsed(t *testing.T) {
	for name, another := range map[string]func([]byte) []byte{
		"another reference":              func(b []byte) []byte { b[5]++; return b },
		"a refusal of another reference": func(b []byte) []byte { b[5]++; b[10] = 0x81; return b },
		"longer than the PDU":            func(b []byte) []byte { return append(b, make([]byte, 480)...) },
		"a cut header":                   func(b []byte) []byte { return b[:11] },
		"another protocol":               func(b []byte) []byte { b[0] = 0x33; return b },
		"a cut code":                     func(b []byte) []byte { return b[:14] },
		"a job":                          func(b []byte) []byte { b[1] = byte(wire.ROSCTRJob); return b },
		"user data":                      func(b []byte) []byte { b[1] = byte(wire.ROSCTRUserdata); return b },
		"another function":               func(b []byte) []byte { b[12] = wire.FuncReadVar; return b },
		"no parameters":                  func(b []byte) []byte { b[7] = 0; return append(b[:12], b[14]) },
		"no items":                       func(b []byte) []byte { b[9], b[13] = 0, 0; return b[:14] },
		"fewer codes than it says":       func(b []byte) []byte { b[9] = 0; return b[:14] },
		"one code more":                  func(b []byte) []byte { b[9], b[13] = 2, 2; return append(b, wire.RetCodeSuccess) },
		"a code that is no result":       func(b []byte) []byte { b[14] = 0; return b },
	} {
		t.Run(name, func(t *testing.T) {
			p := sim(t, false)
			wr := typed.NewWriter(p.c, always)
			changed := 0
			answer := func(b []byte) []byte {
				if changed++; len(b) != 15 || b[9] != 1 || b[14] != wire.RetCodeSuccess {
					t.Errorf("the controller answered % x, want that it was written", b)
				}
				return another(b)
			}
			p.tap.another.Store(&answer)
			outcome, err := set.Write(t.Context(), wr, 1)
			if outcome != typed.OutcomeUnknown || !errors.Is(err, client.ErrOutcomeUnknown) || !errors.Is(err, client.ErrProtocolFailure) {
				t.Fatalf("%s, %v", outcome, err)
			}
			if sent := p.tap.writes.Load(); sent != 1 || changed != 1 {
				t.Fatalf("%d writes, %d answers", sent, changed)
			}
			p.tap.another.Store(nil)

			// Nothing is sent for this value. Another one is written, on the same session.
			all := p.tap.all.Load()
			refused(t, "the same value again", p, wr, set, 1, typed.ErrUnresolved)
			refused(t, "another value", p, wr, set, 2, typed.ErrUnresolved)
			if n := p.tap.all.Load() - all; n != 0 || !slices.Equal(wr.Unresolved(), []string{"Valve.Set"}) {
				t.Errorf("%d requests, unresolved %v", n, wr.Unresolved())
			}
			written(t, p, wr, high, 5, 8, []byte{0, 5}, 0xFF)

			// What a program has to do: read back, and then Resolve.
			if got, err := set.ReadOnly().Read(t.Context(), p.c); err != nil || got != 1 {
				t.Errorf("read back %v, %v: the controller did carry it out", got, err)
			}
			refused(t, "after reading back alone", p, wr, set, 2, typed.ErrUnresolved)
			wr.Resolve(set.Name())
			written(t, p, wr, set, 2, 0, []byte{0x40, 0, 0, 0}, 0xFF)
		})
	}
}

// A clear refusal is no unknown outcome, in whichever way it comes: the next write is
// sent.
func TestWriteAnswerThatRefuses(t *testing.T) {
	for name, another := range map[string]func([]byte) []byte{
		"error in the header": func(b []byte) []byte { b[10], b[11] = 0x81, 0x04; return b },
		"item code":           func(b []byte) []byte { b[14] = wire.RetCodeAccessFault; return b },
		"code without a name": func(b []byte) []byte { b[14] = 0x42; return b },
	} {
		t.Run(name, func(t *testing.T) {
			p := sim(t, false)
			wr := typed.NewWriter(p.c, always)
			p.tap.another.Store(&another)
			outcome, err := set.Write(t.Context(), wr, 1)
			if _, ok := errors.AsType[*wire.S7Error](err); outcome != typed.OutcomeRefused || !ok || errors.Is(err, client.ErrOutcomeUnknown) || len(wr.Unresolved()) != 0 {
				t.Fatalf("%s, %v, unresolved %v", outcome, err, wr.Unresolved())
			}
			p.tap.another.Store(nil)
			written(t, p, wr, set, 2, 0, []byte{0x40, 0, 0, 0}, 0xFF)
		})
	}
}

// What ErrUnresolved does not do: only the Writer that sent the write knows of it.
// Another one, for the same client, writes. The documents say so, and this is here so
// that nobody takes it for something that is prevented.
func TestNewWriterForgets(t *testing.T) {
	p := sim(t, false)
	first, other := typed.NewWriter(p.c, always), typed.NewWriter(p.c, always)
	p.tap.lose.Store(true)
	if outcome, err := set.Write(t.Context(), first, 1); outcome != typed.OutcomeUnknown {
		t.Fatalf("%s, %v", outcome, err)
	}
	p.tap.lose.Store(false)
	if err := p.c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	refused(t, "the Writer that sent it", p, first, set, 1, typed.ErrUnresolved)
	for name, wr := range map[string]*typed.Writer{"one that was there": other, "a new one": typed.NewWriter(p.c, always)} {
		if len(wr.Unresolved()) != 0 {
			t.Errorf("%s: %v", name, wr.Unresolved())
		}
		if outcome, err := set.Write(t.Context(), wr, 1); outcome != typed.OutcomeAcknowledged || err != nil {
			t.Errorf("%s knows of it now: change what the documents say. %s, %v", name, outcome, err)
		}
	}
	refused(t, "the Writer that sent it, after those", p, first, set, 1, typed.ErrUnresolved)
}

// Two writes at once: the second waits, and sees that the first has no outcome.
func TestWriteUnknownAtOnce(t *testing.T) {
	p := sim(t, false)
	p.tap.lose.Store(true)
	var both sync.WaitGroup
	both.Add(2)
	wr := typed.NewWriter(p.c, func(context.Context, typed.Operation) error {
		both.Done()
		both.Wait() // both are past the first look at what is unresolved
		return nil
	})
	outcomes := make(chan typed.Outcome, 2)
	for range 2 {
		go func() {
			o, err := set.Write(context.Background(), wr, 1)
			if (o == typed.OutcomeNotSent) != errors.Is(err, typed.ErrUnresolved) {
				t.Errorf("%s, %v", o, err)
			}
			outcomes <- o
		}()
	}
	got := []typed.Outcome{<-outcomes, <-outcomes}
	slices.Sort(got)
	if n := p.tap.writes.Load(); n != 1 || !slices.Equal(got, []typed.Outcome{typed.OutcomeNotSent, typed.OutcomeUnknown}) {
		t.Errorf("%d writes, %v", n, got)
	}
}

// An authorization is for now. One that waited while something happened to its value, or
// for too long, sends nothing, and the program is asked again with the next Write.
func TestAuthorizationGetsOld(t *testing.T) {
	type result struct {
		outcome typed.Outcome
		err     error
	}
	// queue starts writes that are authorized and then wait for the turn.
	queue := func(t *testing.T, values ...float32) (*plantSim, *typed.Writer, func(), chan result) {
		p := sim(t, false)
		var asked sync.WaitGroup
		asked.Add(len(values))
		wr := typed.NewWriter(p.c, func(_ context.Context, op typed.Operation) error {
			if op.Name == set.Name() {
				asked.Done()
			}
			return nil
		})
		release := typed.HoldTurn(wr)
		results := make(chan result, len(values))
		for _, v := range values {
			go func() {
				o, err := set.Write(context.Background(), wr, v)
				results <- result{o, err}
			}()
		}
		asked.Wait()
		time.Sleep(20 * time.Millisecond) // they wait for the turn
		return p, wr, release, results
	}
	old := func(t *testing.T, r result) {
		t.Helper()
		if r.outcome != typed.OutcomeNotSent || !errors.Is(r.err, typed.ErrNotAuthorized) || !errors.Is(r.err, typed.ErrAuthorizationExpired) || errors.Is(r.err, client.ErrOutcomeUnknown) {
			t.Errorf("%s, %v", r.outcome, r.err)
		}
	}

	t.Run("another write of the value", func(t *testing.T) {
		p, _, release, results := queue(t, 1, 2)
		release()
		first, second := <-results, <-results
		if first.outcome != typed.OutcomeAcknowledged {
			first, second = second, first
		}
		if first.outcome != typed.OutcomeAcknowledged || first.err != nil || p.tap.writes.Load() != 1 {
			t.Errorf("%v, %d writes", first, p.tap.writes.Load())
		}
		old(t, second)
	})
	t.Run("Resolve", func(t *testing.T) {
		p, wr, release, results := queue(t, 1)
		wr.Resolve(set.Name())
		release()
		old(t, <-results)
		if n := p.tap.writes.Load(); n != 0 {
			t.Errorf("%d writes", n)
		}
	})
	t.Run("Resolve of another value", func(t *testing.T) {
		_, wr, release, results := queue(t, 1)
		wr.Resolve(high.Name())
		release()
		if r := <-results; r.outcome != typed.OutcomeAcknowledged || r.err != nil {
			t.Errorf("%v", r)
		}
	})
	t.Run("too long", func(t *testing.T) {
		p, wr, release, results := queue(t, 1)
		if got := typed.Age(wr); got != 10*time.Second {
			t.Errorf("%s, and the documents say 10 seconds", got)
		}
		typed.SetAge(wr, -1)
		release()
		old(t, <-results)
		if n := p.tap.writes.Load(); n != 0 {
			t.Errorf("%d writes", n)
		}
	})
	// The function decides on what was true when it was asked.
	t.Run("another write while it is asked", func(t *testing.T) {
		p := sim(t, false)
		var wr *typed.Writer
		inside := false
		wr = typed.NewWriter(p.c, func(ctx context.Context, _ typed.Operation) error {
			if inside {
				return nil
			}
			inside = true
			_, err := set.Write(ctx, wr, 2)
			return err
		})
		o, err := set.Write(t.Context(), wr, 1)
		old(t, result{o, err})
		if n := p.tap.writes.Load(); n != 1 {
			t.Errorf("%d writes", n)
		}
	})
	t.Run("Resolve while the block is checked", func(t *testing.T) {
		p := sim(t, false)
		wr := typed.NewWriter(p.c, always)
		p.tap.asked = func() { wr.Resolve(set.Name()) }
		defer func() { p.tap.asked = nil }()
		o, err := set.Write(t.Context(), wr, 1)
		old(t, result{o, err})
		if n := p.tap.writes.Load(); n != 0 {
			t.Errorf("%d writes", n)
		}
	})
	t.Run("too long while the block is checked", func(t *testing.T) {
		p := sim(t, false)
		wr := typed.NewWriter(p.c, always)
		p.tap.asked = func() { typed.SetAge(wr, -1) }
		defer func() { p.tap.asked = nil }()
		o, err := set.Write(t.Context(), wr, 1)
		old(t, result{o, err})
		if all, n := p.tap.all.Load(), p.tap.writes.Load(); all == 0 || n != 0 {
			t.Errorf("%d requests, %d writes", all, n)
		}
	})
	t.Run("a refusal is no old answer", func(t *testing.T) {
		p := sim(t, false)
		_, err := set.Write(t.Context(), typed.NewWriter(p.c, nil), 1)
		if errors.Is(err, typed.ErrAuthorizationExpired) {
			t.Error(err)
		}
	})
	t.Run("the zero Writer", func(*testing.T) { new(typed.Writer).Resolve("Valve.Set") })
}

// A value that needs two requests is not written: the second can be refused after the
// first was carried out.
func TestWriteSmallPDU(t *testing.T) {
	p := sim(t, false, client.WithMaxPDU(35))
	if n := p.c.PDUSize(); n != 35 {
		t.Fatalf("a PDU of %d bytes", n)
	}
	wr, sent := typed.NewWriter(p.c, always), p.tap.all.Load()
	refused(t, "8 bytes", p, wr, long, 1.5, typed.ErrMapping)
	if n := p.tap.all.Load() - sent; n != 0 {
		t.Errorf("%d requests", n)
	}
	// With place for the value it is the length that such a PDU has no place for.
	refused(t, "4 bytes", p, wr, set, 1, typed.ErrUnverified)
	p = sim(t, false, client.WithMaxPDU(36))
	refused(t, "8 bytes with place", p, typed.NewWriter(p.c, always), long, 1.5, typed.ErrUnverified)
}

func TestWriteGivenUp(t *testing.T) {
	p := sim(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	wr := typed.NewWriter(p.c, func(context.Context, typed.Operation) error { cancel(); return nil })
	if outcome, err := set.Write(ctx, wr, 1); outcome != typed.OutcomeNotSent || !errors.Is(err, context.Canceled) || p.tap.writes.Load() != 0 {
		t.Errorf("%s, %v", outcome, err)
	}
	// While another write has the turn.
	hold := make(chan struct{})
	slow := typed.NewWriter(p.c, always)
	release := typed.HoldTurn(slow)
	go func() { time.Sleep(20 * time.Millisecond); close(hold) }()
	ctx, cancel = context.WithCancel(t.Context())
	go func() { <-hold; cancel() }()
	if outcome, err := set.Write(ctx, slow, 1); outcome != typed.OutcomeNotSent || !errors.Is(err, context.Canceled) || p.tap.writes.Load() != 0 {
		t.Errorf("%s, %v", outcome, err)
	}
	release()
	_ = p.c.Close()
	if outcome, err := set.Write(t.Context(), slow, 1); outcome != typed.OutcomeNotSent || !errors.Is(err, client.ErrNotConnected) {
		t.Errorf("a closed client: %s, %v", outcome, err)
	}
}

func TestCheckMarker(t *testing.T) {
	p := sim(t, false)
	if err := valveBlock().CheckMarker(t.Context(), p.c); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]func(*typed.Block){
		"no digest": func(b *typed.Block) { b.Digest = "" }, "no policy": func(b *typed.Block) { b.Policy = "" }, "too short": func(b *typed.Block) { b.Size = 20 },
		"too long": func(b *typed.Block) { b.Size = 65536 }, "no number": func(b *typed.Block) { b.Number = 0 },
	} {
		b := valveBlock()
		change(&b)
		if err := b.CheckMarker(t.Context(), nil); !errors.Is(err, typed.ErrMapping) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := p.tap.writes.Load(); n != 0 {
		t.Errorf("%d writes", n)
	}
}

// What cannot be a writable value is refused before anything is asked or sent.
func TestWritableMapping(t *testing.T) {
	block := func(change func(*typed.Block)) typed.ReadOnly[valveDB] {
		b := valveBlock()
		change(&b)
		return typed.Whole[valveDB](b)
	}
	type unmarked struct {
		Set  float32 `s7:"0.0" s7type:"Real" s7name:"Set"`
		Next int16   `s7:"4.0" s7type:"Int" s7name:"Next"`
	}
	type named struct {
		Set    float32    `s7:"0.0" s7type:"Real" s7name:"Set"`
		Marker [5]float32 `s7:"4.0" s7type:"Array[0..4] of Real" s7step:"4.0" s7name:"LayoutMarker"`
	}
	type first struct {
		Marker [5]uint32 `s7:"0.0" s7type:"Array[0..4] of DWord" s7step:"4.0" s7name:"LayoutMarker"`
		Set    float32   `s7:"20.0" s7type:"Real" s7name:"Set"`
	}
	type alone struct {
		Set float32 `s7:"0.0" s7type:"Real" s7name:"Set"`
	}
	small := func(size int) typed.Block {
		return typed.Block{Name: "B", Number: 1, Size: size, Layout: "verified", Digest: valveDigest, Policy: valvePolicy}
	}
	attempt := func(w typed.Writable[float32]) error {
		o, err := w.Write(context.Background(), typed.NewWriter(nil, always), 1)
		if o != typed.OutcomeNotSent {
			t.Error(o)
		}
		return err
	}
	whole := func(b typed.ReadOnly[valveDB]) error {
		return attempt(typed.WritableMember[float32](b, "0.0", "Set"))
	}
	for name, err := range map[string]error{
		"computed":             whole(block(func(b *typed.Block) { b.Layout = "computed" })),
		"no layout":            whole(block(func(b *typed.Block) { b.Layout = "" })),
		"a longer block":       whole(block(func(b *typed.Block) { b.Size = 64 })),
		"a wrong block":        whole(block(func(b *typed.Block) { b.Number = 0 })),
		"the zero block":       whole(typed.ReadOnly[valveDB]{}),
		"the zero value":       attempt(typed.Writable[float32]{}),
		"no marker":            attempt(typed.WritableMember[float32](typed.Whole[unmarked](small(6)), "0.0", "Set")),
		"one member":           attempt(typed.WritableMember[float32](typed.Whole[alone](small(4)), "0.0", "Set")),
		"a marker of Real":     attempt(typed.WritableMember[float32](typed.Whole[named](small(24)), "0.0", "Set")),
		"a marker before it":   attempt(typed.WritableMember[float32](typed.Whole[first](small(24)), "20.0", "Set")),
		"another place":        attempt(typed.WritableMember[float32](valve, "4.0", "Set")),
		"no place":             attempt(typed.WritableMember[float32](valve, "", "Set")),
		"the whole block":      attempt(typed.WritableMember[float32](valve, "0.0")),
		"a structure":          attempt(typed.WritableMember[float32](valve, "6.0", "Limits")),
		"an array":             attempt(typed.WritableMember[float32](valve, "10.0", "Axis")),
		"a row":                attempt(typed.WritableMember[float32](valve, "18.0", "Grid", 0)),
		"no member":            attempt(typed.WritableMember[float32](valve, "0.0", "set")),
		"below the array":      attempt(typed.WritableMember[float32](valve, "10.0", "Axis", 0, "Low")),
		"past the array":       attempt(typed.WritableMember[float32](valve, "18.0", "Axis", 3, "Low")),
		"an index of none":     attempt(typed.WritableMember[float32](valve, "0.0", "Set", 0)),
		"a member of a value":  attempt(typed.WritableMember[float32](valve, "0.0", "Set", "x")),
		"another path":         attempt(typed.WritableMember[float32](valve, "0.0", 1.5)),
		"a string":             attempt(typed.WritableMember[float32](valve, "34.0", "Name")),
		"hardware":             attempt(typed.WritableMember[float32](valve, "40.0", "Slot")),
		"another type":         attempt(typed.WritableMember[float32](valve, "8.0", "Limits", "High")),
		"the marker":           attempt(typed.WritableMember[float32](valve, "42.0", "LayoutMarker")),
		"a member of a member": attempt(typed.WritableMember[float32](typed.Member[limits](valve, "Limits"), "0.0", "Low")),
	} {
		if !errors.Is(err, typed.ErrMapping) {
			t.Errorf("%s: %v", name, err)
		}
	}
	o, err := typed.WritableMember[uint32](valve, "46.0", "LayoutMarker", 1).Write(context.Background(), typed.NewWriter(nil, always), 1)
	if o != typed.OutcomeNotSent || !errors.Is(err, typed.ErrMapping) || !strings.Contains(err.Error(), "the marker itself") {
		t.Errorf("a word of the marker: %s, %v", o, err)
	}
}
