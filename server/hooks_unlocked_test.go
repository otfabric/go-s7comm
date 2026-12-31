// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"log/slog"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/otfabric/go-s7comm/wire"
)

// Application code and the memory lock (policy 1.8, CONC-R01 and CONC-R02):
// CheckRead, OnRequest and the logger run with no lock held. The tests call
// a session directly, so a callback runs on the goroutine the test controls;
// a held callback waits on a gate the test opens. No test sleeps.

// requireUnlocked reports whether the memory lock is free, from inside a
// callback: TryLock fails while any job or host call holds it.
func requireUnlocked(t *testing.T, srv *Server, where string) bool {
	t.Helper()
	if !srv.mem.mu.TryLock() {
		t.Errorf("%s runs with the memory lock held", where)
		return false
	}
	srv.mem.mu.Unlock()
	return true
}

// readOnlyDB is a DB that hookSession's server holds read-only.
const readOnlyDB = 2

func lockTestSession(t *testing.T, cfg Config) *session {
	t.Helper()
	s := hookSession(t, cfg)
	if err := s.srv.RegisterDB(readOnlyDB, make([]byte, 8), AreaOptions{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	return s
}

// C3. CheckRead may call Read and Write of its server: it runs with no lock
// held, and the bytes answered are read after every item was asked, so the
// answer holds what CheckRead wrote. Also for each range of a DBREAD item.
func TestCheckReadMayCallReadAndWrite(t *testing.T) {
	var srv *Server
	var asked int
	s := lockTestSession(t, Config{CheckRead: func(it Item) byte {
		asked++
		if !requireUnlocked(t, srv, "CheckRead") {
			return wire.RetCodeHWFault
		}
		if _, err := srv.Read(it.Area, it.DB, it.Start, it.Size); err != nil {
			t.Errorf("Read from CheckRead: %v", err)
		}
		if err := srv.Write(it.Area, it.DB, it.Start, []byte{0x11}); err != nil {
			t.Errorf("Write from CheckRead: %v", err)
		}
		return wire.RetCodeSuccess
	}})
	srv = s.srv

	_, data := answer(t, s, readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0)))
	if data[0] != wire.RetCodeSuccess || data[4] != 0x11 {
		t.Errorf("S7ANY answer % x, want the byte CheckRead wrote", data)
	}
	_, data = answer(t, s, readJob(dbreadItem([3]int{1, 1, 3}, [3]int{1, 1, 5})))
	if want := []byte{wire.RetCodeSuccess, wire.DataTransportSizeOctet, 0, 4, 0xFF, 0x11, 0xFF, 0x11}; string(data) != string(want) {
		t.Errorf("DBREAD answer % x, want % x", data, want)
	}
	if asked != 3 {
		t.Errorf("CheckRead asked %d times, want 3", asked)
	}
}

// C3 and C8. OnRequest may call Read and Write of its server, for every
// fact a Read Var or Write Var job reports: an item the server refused, a
// decision of CheckRead, a refusal of a whole DBREAD item and a job too
// large. A fact of a Write Var job without OnWrite is reported once the job
// is applied: from inside it, Read returns the item the job wrote, and the
// job's answer is unchanged.
func TestOnRequestMayCallReadAndWrite(t *testing.T) {
	var srv *Server
	var facts []RequestEvent
	var applied []byte
	s := lockTestSession(t, Config{
		CheckRead: func(Item) byte { return wire.RetCodeSuccess },
		OnRequest: func(ev RequestEvent) {
			facts = append(facts, ev)
			if !requireUnlocked(t, srv, "OnRequest") {
				return
			}
			b, err := srv.Read(AreaDB, 1, 7, 1)
			if err != nil {
				t.Errorf("Read from OnRequest: %v", err)
			}
			if ev.Function == wire.FuncWriteVar {
				applied = b
			}
			if err := srv.Write(AreaDB, 1, 6, []byte{byte(len(facts))}); err != nil {
				t.Errorf("Write from OnRequest: %v", err)
			}
		},
	})
	srv = s.srv

	answer(t, s, readJob(any12(wire.TransportSizeByte, 1, 9, wire.AreaDB, 0), any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0)))
	answer(t, s, readJob(dbreadItem([3]int{1, 1, 0}, [3]int{1, 9, 0})))
	_, data := answer(t, s, writeJob(
		any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 7*8), dataItem(wire.DataTransportSizeByte, 8, 0x5C),
		any12(wire.TransportSizeByte, 1, readOnlyDB, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 0x01),
	))
	if data[0] != wire.RetCodeSuccess || data[1] != wire.RetCodeAccessFault {
		t.Errorf("write codes % x, want 0xFF 0x03", data[:2])
	}
	s.pduSize = 20
	s.handle(readJob(any12(wire.TransportSizeByte, 8, 1, wire.AreaDB, 0)))

	want := []Outcome{OutcomeItemRefused, OutcomeItemAllowed, OutcomeItemAllowed, OutcomeItemRefused, OutcomeItemRefused, OutcomeItemAllowed, OutcomeTooLarge}
	if len(facts) != len(want) {
		t.Fatalf("facts %+v, want %v", facts, want)
	}
	for i, ev := range facts {
		if ev.Outcome != want[i] {
			t.Errorf("fact %d: %v, want %v", i, ev.Outcome, want[i])
		}
	}
	if len(applied) != 1 || applied[0] != 0x5C {
		t.Errorf("Read from the write's fact = % x, want the byte the job wrote", applied)
	}
}

// gate holds a callback until the test opens it.
type gate struct {
	held, open chan struct{}
	once       atomic.Bool
}

func newGate(t *testing.T) *gate {
	g := &gate{held: make(chan struct{}), open: make(chan struct{})}
	t.Cleanup(g.release)
	return g
}

// hold blocks the first caller until release; later callers pass.
func (g *gate) hold() {
	if g.once.CompareAndSwap(false, true) {
		close(g.held)
		<-g.open
	}
}

func (g *gate) release() {
	select {
	case <-g.open:
	default:
		close(g.open)
	}
}

// C1. A CheckRead that blocks holds only its own job: while it is held, the
// lock is free, the host reads and writes, and another connection's read
// and write are answered. Released, the held job answers what memory holds
// then.
func TestABlockedCheckReadHoldsOnlyItsJob(t *testing.T) {
	g := newGate(t)
	s := lockTestSession(t, Config{CheckRead: func(it Item) byte {
		if it.Conn == 1 {
			g.hold()
		}
		return wire.RetCodeSuccess
	}})
	other := &session{srv: s.srv, ctx: s.srv.hooks, pduSize: 480, log: s.log, id: 2}
	done := make(chan []byte, 1)
	go func() {
		_, data := answer(t, s, readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0)))
		done <- data
	}()
	<-g.held

	if !requireUnlocked(t, s.srv, "a held CheckRead") {
		g.release()
		<-done
		t.FailNow()
	}
	if err := s.srv.Write(AreaDB, 1, 0, []byte{0x33}); err != nil {
		t.Errorf("host Write: %v", err)
	}
	if b, err := s.srv.Read(AreaDB, 1, 0, 1); err != nil || b[0] != 0x33 {
		t.Errorf("host Read = % x, %v", b, err)
	}
	if _, data := answer(t, other, readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0))); data[0] != wire.RetCodeSuccess || data[4] != 0x33 {
		t.Errorf("another connection's read: % x", data)
	}
	if _, data := answer(t, other, writeJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 0x44))); data[0] != wire.RetCodeSuccess {
		t.Errorf("another connection's write: % x", data)
	}

	g.release()
	if data := <-done; data[0] != wire.RetCodeSuccess || data[4] != 0x44 {
		t.Errorf("the held read answered % x, want the byte written while it was held", data)
	}
}

// C1 and C8. An OnRequest that blocks on a fact of a Write Var job without
// OnWrite holds no lock: the job's writes are applied and readable by the
// host and by another connection while it is held, and the job's answer is
// unchanged when it returns.
func TestABlockedOnRequestHoldsNoLock(t *testing.T) {
	g := newGate(t)
	s := lockTestSession(t, Config{OnRequest: func(ev RequestEvent) {
		if ev.Conn == 1 {
			g.hold()
		}
	}})
	other := &session{srv: s.srv, ctx: s.srv.hooks, pduSize: 480, log: s.log, id: 2}
	done := make(chan []byte, 1)
	go func() {
		_, data := answer(t, s, writeJob(
			any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 0x5C),
			any12(wire.TransportSizeByte, 1, readOnlyDB, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 0x01),
		))
		done <- data
	}()
	<-g.held

	if !requireUnlocked(t, s.srv, "a held OnRequest") {
		g.release()
		<-done
		t.FailNow()
	}
	if b, err := s.srv.Read(AreaDB, 1, 0, 1); err != nil || b[0] != 0x5C {
		t.Errorf("host Read while the fact is held = % x, %v; want the applied byte", b, err)
	}
	if _, data := answer(t, other, readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0))); data[0] != wire.RetCodeSuccess || data[4] != 0x5C {
		t.Errorf("another connection's read: % x", data)
	}

	g.release()
	if data := <-done; data[0] != wire.RetCodeSuccess || data[1] != wire.RetCodeAccessFault {
		t.Errorf("write codes % x, want 0xFF 0x03", data[:2])
	}
}

// unlockedHandler is a slog handler that checks, at each record, that the
// memory lock is free.
type unlockedHandler struct {
	t       *testing.T
	srv     *Server
	records *atomic.Int32
}

func (h unlockedHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h unlockedHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Level == slog.LevelError {
		h.records.Add(1)
		requireUnlocked(h.t, h.srv, "the logger")
	}
	return nil
}
func (h unlockedHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h unlockedHandler) WithGroup(string) slog.Handler      { return h }

// C10. A CheckRead or an OnRequest that panics or ends its goroutine
// leaves no lock held, and its panic is logged with no lock held; the
// items a Write Var job applied stay applied.
func TestFailingCallbacksLeaveNoLockHeld(t *testing.T) {
	readItem := readJob(any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0))
	writeItems := writeJob(
		any12(wire.TransportSizeByte, 1, 1, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 0x5C),
		any12(wire.TransportSizeByte, 1, readOnlyDB, wire.AreaDB, 0), dataItem(wire.DataTransportSizeByte, 8, 0x01),
	)
	fail := map[string]func(){
		"panic":  func() { panic("callback") },
		"Goexit": runtime.Goexit,
	}
	for name, f := range fail {
		for _, tc := range []struct {
			hook string
			cfg  Config
			req  []byte
		}{
			{"CheckRead", Config{CheckRead: func(Item) byte { f(); return wire.RetCodeSuccess }}, readItem},
			{"OnRequest", Config{OnRequest: func(RequestEvent) { f() }}, writeItems},
		} {
			t.Run(tc.hook+" "+name, func(t *testing.T) {
				var records atomic.Int32
				s := lockTestSession(t, tc.cfg)
				s.log = slog.New(unlockedHandler{t: t, srv: s.srv, records: &records})
				s.srv.cfg.Logger = s.log
				done := make(chan struct{})
				go func() {
					defer close(done)
					s.handle(tc.req)
				}()
				<-done
				requireUnlocked(t, s.srv, "after the callback")
				if name == "panic" && records.Load() != 1 {
					t.Errorf("%d error records, want the panic logged once", records.Load())
				}
				if tc.hook == "OnRequest" {
					if b, err := s.srv.Read(AreaDB, 1, 0, 1); err != nil || b[0] != 0x5C {
						t.Errorf("applied item = % x, %v; want 0x5C", b, err)
					}
				}
			})
		}
	}
}
