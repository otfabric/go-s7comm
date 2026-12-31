// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/wire"
)

// The function of SetFaults has the items as the client sent them, also those that the
// server would refuse, and what it cannot understand has no size.
func TestFaultItems(t *testing.T) {
	s := testSession(t, 480)
	var got FaultRequest
	s.srv.SetFaults(func(r FaultRequest) Fault { got = r; return Fault{Kind: FaultSilence} })
	ask := func(req []byte) FaultRequest {
		t.Helper()
		if out, keep := s.handle(req); out != nil || !keep {
			t.Fatalf("% x, %v", out, keep)
		}
		return got
	}
	at := func(index int, area Area, db, start, size, bit int) FaultItem {
		return FaultItem{index, Item{Seq: got.Seq, Area: area, DB: db, Start: start, Size: size, Bit: bit}}
	}
	ranges := readJob(dbreadItem([3]int{3, 1, 2}, [3]int{4, 9, 0}))
	for name, tt := range map[string]struct {
		req   []byte
		op    Operation
		items func() []FaultItem
	}{
		"read": {readJob(any12(wire.TransportSizeWord, 3, 1, wire.AreaDB, 8*4), any12(wire.TransportSizeBit, 1, 0, wire.AreaMerkers, 8*2+5), any12(transportTimer, 2, 0, wire.AreaTimer, 7), any12(0x0F, 1, 1, wire.AreaDB, 8)), OperationRead, func() []FaultItem {
			return []FaultItem{at(0, AreaDB, 1, 4, 6, -1), at(1, AreaMerkers, 0, 2, 1, 5), at(2, AreaTimers, 0, 14, 4, -1), at(3, AreaDB, 1, 1, 0, -1)}
		}},
		"DBREAD":     {ranges, OperationRead, func() []FaultItem { return []FaultItem{at(0, AreaDB, 1, 2, 3, -1), at(0, AreaDB, 9, 0, 4, -1)} }},
		"a bad read": {job(7, []byte{wire.FuncReadVar, 3}, nil), OperationRead, func() []FaultItem { return nil }},
		"a write": {job(7, append([]byte{wire.FuncWriteVar, 1}, any12(wire.TransportSizeByte, 2, 1, wire.AreaDB, 8)...), []byte{0, 4, 0, 16, 1, 2}), OperationWrite, func() []FaultItem {
			return []FaultItem{at(0, AreaDB, 1, 1, 2, -1)}
		}},
		"a bad write":  {job(7, []byte{wire.FuncWriteVar, 3}, nil), OperationWrite, func() []FaultItem { return nil }},
		"setup":        {must(wire.EncodeSetupCommRequest(4, 1, 1, 480)), OperationOther, func() []FaultItem { return nil }},
		"an empty job": {job(7, nil, nil), OperationOther, func() []FaultItem { return nil }},
		"an SZL":       {wire.EncodeSZLRequest(1, 0x11, 0), OperationOther, func() []FaultItem { return nil }},
	} {
		if r := ask(tt.req); r.Operation != tt.op || !reflect.DeepEqual(r.Items, tt.items()) {
			t.Errorf("%s: %v %+v", name, r.Operation, r.Items)
		}
	}
	s.srv.endHooks() // from here on nobody is asked
	got = FaultRequest{}
	if s.handle(readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0))); got.Operation != 0 {
		t.Errorf("asked after the end: %+v", got)
	}
}

// A refused DBREAD item has no data, and the items around it have theirs.
func TestFaultRefusesDBRead(t *testing.T) {
	s := testSession(t, 480)
	s.srv.SetFaults(func(FaultRequest) Fault { return Fault{Kind: FaultRefuse, Code: 0x0A} })
	_, data := answer(t, s, readJob(dbreadItem([3]int{3, 1, 0})))
	if string(data) != "\x0A\x00\x00\x00" {
		t.Errorf("% x", data)
	}
}

// A job of a connection that was ended changes nothing.
func TestEndedConnectionWritesNothing(t *testing.T) {
	s := testSession(t, 480)
	s.srv.endHooks()
	if out, _ := s.handle(job(7, append([]byte{wire.FuncWriteVar, 1}, any12(wire.TransportSizeByte, 2, 1, wire.AreaDB, 8)...), []byte{0, 4, 0, 16, 1, 2})); out[len(out)-1] != wire.RetCodeHWFault {
		t.Errorf("% x", out)
	}
	if b, _ := s.srv.Read(AreaDB, 1, 1, 1); b[0] != 2 {
		t.Errorf("% x", b)
	}
}

// Disconnect and SetReachable return when nobody changes memory any more for a connection that
// they ended.
func TestDisconnectWaitsForMemory(t *testing.T) {
	for name, end := range map[string]func(*Server){
		"Disconnect": (*Server).Disconnect, "SetReachable": func(s *Server) { s.SetReachable(false) },
	} {
		t.Run(name, func(t *testing.T) {
			s := hookSession(t, Config{}).srv
			s.mem.mu.Lock() // a write is being applied
			done := make(chan struct{})
			go func() { defer close(done); end(s) }()
			select {
			case <-done:
				t.Error("it did not wait")
			case <-time.After(50 * time.Millisecond):
			}
			s.mem.mu.Unlock()
			<-done
		})
	}
}

// The items that a fault refuses take their place in the answer, which has to fit the PDU.
func TestFaultRefusalsHaveASize(t *testing.T) {
	s := testSession(t, 480)
	item := any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0)
	fits := wire.AckDataHeaderSize + 2 + 3*4 + 1 // the header, the parameter, three items and a byte
	read := any12(wire.TransportSizeByte, 1, 2, wire.AreaDB, 0)
	s.srv.SetFaults(func(FaultRequest) Fault { return Fault{Kind: FaultRefuse, Code: 5, Items: []int{0, 1}} })
	for size, want := range map[int]byte{fits: 0, fits - 1: 0x85} {
		s.pduSize = size
		if out, _ := s.handle(readJob(item, item, read)); out[10] != want {
			t.Errorf("PDU of %d: % x", size, out)
		}
	}
}

type cutConn struct {
	net.Conn
	got []byte
	err error
}

func (c *cutConn) Write(b []byte) (int, error) { c.got = append(c.got, b...); return len(b), c.err }

// A cut answer is an error for whoever writes it, so nothing comes after the first half.
func TestCutWrite(t *testing.T) {
	broken := errors.New("broken")
	for _, tt := range []struct{ of, want error }{{nil, ErrDisconnected}, {broken, broken}} {
		to := &cutConn{err: tt.of}
		if n, err := (&appConn{Conn: to, cut: true}).Write([]byte{1, 2, 3, 4, 5}); n != 2 || !errors.Is(err, tt.want) || !bytes.Equal(to.got, []byte{1, 2}) {
			t.Errorf("%d, %v, % x", n, err, to.got)
		}
	}
}

func TestDisconnectedIsLogged(t *testing.T) {
	var text bytes.Buffer
	srv := hookSession(t, Config{}).srv
	srv.reportDisconnected(&connection{log: slog.New(slog.NewTextHandler(&text, nil)), era: srv.era})
	if !strings.Contains(text.String(), "disconnected by the application") {
		t.Error(text.String())
	}
}

// Close does not wait for a goroutine that is in the function of SetFaults, and does for one
// that has left it, also after a panic.
func TestFaultFunctionIsAccounted(t *testing.T) {
	s := testSession(t, 480)
	busy := func() int {
		s.srv.acctMu.Lock()
		defer s.srv.acctMu.Unlock()
		return s.srv.busy
	}
	before, inside := busy(), 0
	for _, bad := range []bool{false, true} {
		s.srv.SetFaults(func(FaultRequest) Fault {
			if inside = busy(); bad {
				panic("p")
			}
			return Fault{}
		})
		s.handle(readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0)))
		if inside != before-1 || busy() != before {
			t.Errorf("panic %v: busy %d, in the function %d, and then %d", bad, before, inside, busy())
		}
	}
}
