// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"runtime"
	"testing"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/wire"
)

// sweepAreas are the areas a sweep session holds, with the item that reads
// or writes the first element of each.
var sweepAreas = []struct {
	area      Area
	db        int
	transport byte
}{
	{AreaDB, 1, wire.TransportSizeByte},
	{AreaInputs, 0, wire.TransportSizeByte},
	{AreaOutputs, 0, wire.TransportSizeByte},
	{AreaMerkers, 0, wire.TransportSizeByte},
	{AreaTimers, 0, transportTimer},
	{AreaCounters, 0, transportCounter},
}

func hookSession(t *testing.T, cfg Config) *session {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range sweepAreas {
		data := bytes.Repeat([]byte{0x5A}, 8)
		if a.area == AreaDB {
			err = srv.RegisterDB(a.db, data, AreaOptions{})
		} else {
			err = srv.RegisterArea(a.area, data, AreaOptions{})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return &session{srv: srv, ctx: srv.hooks, pduSize: 480, log: slog.New(slog.DiscardHandler), id: 1}
}

func (s *session) snapshot(t *testing.T) []byte {
	t.Helper()
	var out []byte
	for _, a := range sweepAreas {
		b, err := s.srv.Read(a.area, a.db, 0, 8)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b...)
	}
	return out
}

// headerErrorOf returns the error class and code of an answer's header.
func headerErrorOf(t *testing.T, out []byte) (wire.ROSCTR, byte, byte) {
	t.Helper()
	h, _, err := wire.ParseS7Header(out)
	if err != nil {
		t.Fatalf("answer % x: %v", out, err)
	}
	return h.ROSCTR, h.ErrorClass, h.ErrorCode
}

// TestRefuseAllSweep refuses every decision and sends every job function
// code, every ROSCTR, every user data function group and subfunction, and a
// read and a write of every area the server holds: no request changes
// memory, a hook is asked only by Read Var and Write Var, and every other
// request gets the answer the documentation gives it.
func TestRefuseAllSweep(t *testing.T) {
	var reads, writes int
	var f []RequestEvent
	s := hookSession(t, Config{
		CheckRead: func(Item) byte { reads++; return wire.RetCodeAccessFault },
		OnWrite:   func(context.Context, Item, []byte) byte { writes++; return wire.RetCodeAccessFault },
		OnRequest: func(ev RequestEvent) { f = append(f, ev) },
	})
	before := s.snapshot(t)

	item := any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0)
	for fn := range 256 {
		param := append([]byte{byte(fn), 1}, item...)
		var data []byte
		if byte(fn) == wire.FuncWriteVar {
			data = dataItem(wire.DataTransportSizeByte, 8, 0xA5)
		}
		r0, w0 := reads, writes
		out, keep := s.handle(job(uint16(fn+1), param, data))
		if !keep || out == nil {
			t.Fatalf("function 0x%02X: keep=%v out=%x", fn, keep, out)
		}
		_, class, code := headerErrorOf(t, out)
		switch byte(fn) {
		case wire.FuncReadVar:
			if reads != r0+1 || class != 0 {
				t.Errorf("Read Var: asked %d, header 0x%02X%02X", reads-r0, class, code)
			}
		case wire.FuncWriteVar:
			if writes != w0+1 || class != 0 {
				t.Errorf("Write Var: asked %d, header 0x%02X%02X", writes-w0, class, code)
			}
		case wire.FuncSetupComm:
			if class != 0 || reads != r0 || writes != w0 {
				t.Errorf("Setup: header 0x%02X%02X, hooks asked", class, code)
			}
		default:
			if class != errClassApp || code != errCodeNotImpl || reads != r0 || writes != w0 {
				t.Errorf("function 0x%02X: header 0x%02X%02X, hooks asked %d %d", fn, class, code, reads-r0, writes-w0)
			}
		}
	}
	s.pduSize = 480 // the sweep's Setup Communication negotiated another
	// Every message type other than a job or user data.
	for rosctr := range 256 {
		if r := wire.ROSCTR(rosctr); r.IsJob() || r.IsUserdata() {
			continue
		}
		req := job(1, append([]byte{wire.FuncWriteVar, 1}, item...), dataItem(wire.DataTransportSizeByte, 8, 0xA5))
		req[1] = byte(rosctr)
		out, keep := s.handle(req)
		if _, class, code := headerErrorOf(t, out); !keep || class != errClassApp || code != errCodeNotImpl {
			t.Errorf("ROSCTR 0x%02X: header 0x%02X%02X", rosctr, class, code)
		}
	}
	// Every user data function group and subfunction.
	r0, w0 := reads, writes
	for group := range 16 {
		for sub := range 256 {
			param := []byte{0x00, 0x01, 0x12, 0x04, 0x11, 0x40 | byte(group), byte(sub), 0x00}
			data := []byte{0xFF, 0x09, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00}
			hdr := must(wire.EncodeS7Header(wire.ROSCTRUserdata, 3, len(param), len(data)))
			out, keep := s.handle(append(append(hdr, param...), data...))
			ros, _, _ := headerErrorOf(t, out)
			if !keep || ros != wire.ROSCTRUserdata || out[wire.S7HeaderSize+10] != errClassApp || out[wire.S7HeaderSize+11] != errCodeNotImpl {
				t.Fatalf("user data group %d subfunction %d: % x", group, sub, out)
			}
		}
	}
	if reads != r0 || writes != w0 {
		t.Errorf("user data asked the hooks: %d reads, %d writes", reads-r0, writes-w0)
	}
	// A read and a write of every area: all refused.
	for _, a := range sweepAreas {
		it := any12(a.transport, 1, uint16(a.db), byte(a.area), 0)
		_, data := answer(t, s, readJob(it))
		if data[0] != wire.RetCodeAccessFault {
			t.Errorf("read %v: item code 0x%02X", a.area, data[0])
		}
		payload := dataItem(wire.DataTransportSizeByte, 8, 0xA5)
		if a.area.timerOrCounter() {
			payload = dataItem(wire.DataTransportSizeOctet, 2, 0xA5, 0xA5)
		}
		_, data = answer(t, s, writeJob(it, payload))
		if data[0] != wire.RetCodeAccessFault {
			t.Errorf("write %v: item code 0x%02X", a.area, data[0])
		}
	}
	// DBREAD.
	_, data := answer(t, s, readJob(dbreadItem([3]int{2, 1, 0})))
	if data[0] != wire.RetCodeAccessFault {
		t.Errorf("DBREAD: item code 0x%02X", data[0])
	}
	if after := s.snapshot(t); !bytes.Equal(before, after) {
		t.Errorf("memory changed:\n% x\n% x", before, after)
	}
	for _, ev := range f {
		if ev.Outcome == OutcomeItemAllowed {
			t.Errorf("allowed fact in a refuse-all sweep: %+v", ev)
		}
	}
}

func TestAdmitRefusesEveryTSAP(t *testing.T) {
	srv, err := New(Config{Admit: func(context.Context, Peer) error { return errors.New("no") }})
	if err != nil {
		t.Fatal(err)
	}
	for _, called := range [][]byte{nil, {}, {0x01, 0x02}, {0x02, 0x01}, {0x03, 0x21}, {0x10, 0xFF}, []byte("SIMATIC-ROOT-HMI")} {
		c := &connection{peer: Peer{Conn: 1}}
		d, err := srv.admitter(c)(context.Background(), cotp.ConnectIndication{CalledSelector: called, ProposedClass: cotp.Class0})
		if err != nil || d.Action != cotp.ConnectReject || d.RejectReason != cotp.ReasonNotSpecified || !errors.Is(c.refusal, ErrNotAdmitted) {
			t.Errorf("called TSAP %x: %+v %v %v", called, d, err, c.refusal)
		}
	}
}

func TestAdmitterKeepsTheClassCheck(t *testing.T) {
	asked := false
	srv, _ := New(Config{Admit: func(context.Context, Peer) error { asked = true; return nil }})
	d, err := srv.admitter(&connection{})(context.Background(), cotp.ConnectIndication{ProposedClass: cotp.Class(2)})
	if err != nil || d.Action != cotp.ConnectReject || d.RejectReason != cotp.ReasonNegotiationFailed || asked {
		t.Errorf("class 2: %+v %v asked=%v", d, err, asked)
	}
}

func TestAdmitFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	srv, _ := New(Config{Admit: func(context.Context, Peer) error { return nil }})
	if _, _, failed := srv.admit(ctx, Peer{}); !errors.Is(failed, ErrDecisionFailed) || !errors.Is(failed, context.Canceled) {
		t.Errorf("allow after the context ended: %v", failed)
	}
	srv.cfg.Admit = func(context.Context, Peer) error { panic("bug") }
	c := &connection{}
	d, err := srv.admitter(c)(context.Background(), cotp.ConnectIndication{ProposedClass: cotp.Class0})
	if !errors.Is(err, ErrDecisionFailed) || d.Action != cotp.ConnectReject || !errors.Is(c.refusal, ErrDecisionFailed) {
		t.Errorf("panic: %+v %v", d, err)
	}
}

func TestPeerOf(t *testing.T) {
	p := peerOf(4, nil, &cotp.ConnectIndication{CallingSelector: []byte{1, 0}, CalledSelector: []byte{0x02, 0x45}})
	if p.Conn != 4 || p.ConnectionType != 2 || p.Rack != 2 || p.Slot != 5 {
		t.Errorf("two-octet TSAP: %+v", p)
	}
	p = peerOf(5, nil, &cotp.ConnectIndication{CalledSelector: []byte("SIMATIC")})
	if p.ConnectionType != -1 || p.Rack != -1 || p.Slot != -1 {
		t.Errorf("other TSAP: %+v", p)
	}
	if p = peerOf(0, nil, nil); p.CalledTSAP != nil || p.Rack != -1 {
		t.Errorf("no indication: %+v", p)
	}
}

func TestStrings(t *testing.T) {
	for s, want := range map[ConnState]string{ConnRefused: "refused", ConnOpened: "opened", ConnClosed: "closed", 9: "ConnState(9)"} {
		if s.String() != want {
			t.Errorf("%d: %q", s, s.String())
		}
	}
	for o, want := range map[Outcome]string{
		OutcomeSetup: "setup", OutcomeNotServed: "not-served", OutcomeMalformed: "malformed", OutcomeTooLarge: "too-large",
		OutcomeItemRefused: "item-refused", OutcomeItemAllowed: "item-allowed", OutcomeItemDenied: "item-denied",
		OutcomeItemFailed: "item-failed", OutcomeItemLate: "item-late", OutcomeItemFault: "item-fault", 99: "Outcome(99)",
	} {
		if o.String() != want {
			t.Errorf("%d: %q", o, o.String())
		}
	}
}

func TestRequestFactsOfMalformedAndTooLarge(t *testing.T) {
	var f []RequestEvent
	s := hookSession(t, Config{OnRequest: func(ev RequestEvent) { f = append(f, ev) }})
	s.pduSize = 20
	s.handle(readJob(any12(wire.TransportSizeByte, 8, 1, wire.AreaDB, 0)))
	s.handle(readJob(dbreadItem([3]int{8, 1, 0})))
	s.handle(job(5, []byte{wire.FuncReadVar, 1, 0x12}, nil))
	s.handle(job(6, nil, nil))
	s.pduSize = 480
	s.handle(readJob(dbreadItem([3]int{1, 9, 0}), dbreadItem([3]int{0, 1, 0})))
	want := []Outcome{OutcomeTooLarge, OutcomeTooLarge, OutcomeMalformed, OutcomeNotServed, OutcomeItemRefused, OutcomeItemRefused}
	if len(f) != len(want) {
		t.Fatalf("facts %+v", f)
	}
	for i, ev := range f {
		if ev.Outcome != want[i] || ev.Conn != 1 || ev.Seq != uint64(min(i, 4)+1) {
			t.Errorf("fact %d = %+v, want %v", i, ev, want[i])
		}
	}
	if f[4].Code != wire.RetCodeNotAvailable || f[5].Code != wire.RetCodeAddressFault || f[5].Index != 1 {
		t.Errorf("DBREAD refusals %+v %+v", f[4], f[5])
	}
}

func TestWriteRefusalsAreReported(t *testing.T) {
	for name, cfg := range map[string]Config{
		"without OnWrite": {},
		"with OnWrite":    {OnWrite: func(context.Context, Item, []byte) byte { return wire.RetCodeSuccess }},
	} {
		t.Run(name, func(t *testing.T) {
			var f []RequestEvent
			cfg.OnRequest = func(ev RequestEvent) { f = append(f, ev) }
			s := hookSession(t, cfg)
			_, data := answer(t, s, writeJob(any12(wire.TransportSizeByte, 1, 9, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 1)))
			if data[0] != wire.RetCodeNotAvailable {
				t.Errorf("code 0x%02X", data[0])
			}
			if len(f) != 1 || f[0].Outcome != OutcomeItemRefused || f[0].Function != wire.FuncWriteVar || f[0].Item.DB != 9 {
				t.Errorf("facts %+v", f)
			}
		})
	}
}

func TestHookGoexitInTheSessionEndsOnlyItsGoroutine(t *testing.T) {
	s := hookSession(t, Config{OnWrite: func(context.Context, Item, []byte) byte { runtime.Goexit(); return 0 }})
	before := s.snapshot(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.handle(writeJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 1)))
	}()
	<-done
	if after := s.snapshot(t); !bytes.Equal(before, after) {
		t.Error("memory changed")
	}
	// The memory lock was not held: the host writes.
	if err := s.srv.Write(AreaDB, 1, 0, []byte{1}); err != nil {
		t.Fatal(err)
	}
}

// TestUnsetRequestPathAllocations pins what a Read Var and a Write Var job
// allocate with no decision point and no observation set (measured with
// go1.27.4 at the audited revision 753a4c7: 6 and 4, and one more for the
// read under the race detector). The decision points
// and observations add nothing to this path when unset.
func TestUnsetRequestPathAllocations(t *testing.T) {
	s := hookSession(t, Config{})
	read := readJob(any12(wire.TransportSizeByte, 4, 1, wire.AreaDB, 0))
	write := writeJob(any12(wire.TransportSizeByte, 2, 1, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 16, 1, 2))
	for name, c := range map[string]struct {
		req  []byte
		want float64
	}{"read": {read, 6 + raceAllocs}, "write": {write, 4}} {
		got := testing.AllocsPerRun(100, func() { s.handle(c.req) })
		if got > c.want {
			t.Errorf("%s: %v allocations per job, want at most %v", name, got, c.want)
		}
	}
}

func TestHooksAreNotAskedAfterClose(t *testing.T) {
	asked := 0
	var f []RequestEvent
	s := hookSession(t, Config{
		CheckRead: func(Item) byte { asked++; return wire.RetCodeSuccess },
		OnWrite:   func(context.Context, Item, []byte) byte { asked++; return wire.RetCodeSuccess },
		OnRequest: func(ev RequestEvent) { f = append(f, ev) },
	})
	before := s.snapshot(t)
	_ = s.srv.Close()
	_, data := answer(t, s, readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0)))
	if data[0] != wire.RetCodeHWFault {
		t.Errorf("read after Close: item code 0x%02X", data[0])
	}
	_, data = answer(t, s, writeJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 1)))
	if data[0] != wire.RetCodeHWFault {
		t.Errorf("write after Close: item code 0x%02X", data[0])
	}
	if asked != 0 || !bytes.Equal(before, s.snapshot(t)) {
		t.Errorf("asked %d times, memory changed %v", asked, !bytes.Equal(before, s.snapshot(t)))
	}
	// Both items are refused as late (HW fault, above); nothing is reported
	// after Close, and both facts are counted.
	if len(f) != 0 {
		t.Errorf("facts after Close %+v, want none", f)
	}
	if n := s.srv.ObservationsAfterClose(); n != 2 {
		t.Errorf("ObservationsAfterClose = %d, want 2", n)
	}
}
