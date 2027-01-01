// SPDX-License-Identifier: MIT

package twin_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
	"github.com/otfabric/go-s7comm/wire"
)

func start(t testing.TB, tw *twin.Twin) {
	t.Helper()
	if err := tw.Start(); err != nil {
		t.Fatal(err)
	}
}

// pipes is a listener whose connections are in memory, so that they can be in a bubble of
// synctest. Closing it ends Accept.
type pipes struct {
	conns chan net.Conn
	done  chan struct{}
	close func()
}

func (p *pipes) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 102} }
func (p *pipes) Close() error   { p.close(); return nil }
func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}

func (p *pipes) dial(context.Context, string, string) (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case p.conns <- b:
		return a, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}

// piped serves a twin in memory, and returns a function that connects a client, and one that
// ends everything.
func piped(t *testing.T, tw *twin.Twin) (dial func() *client.Client, end func()) {
	t.Helper()
	done := make(chan struct{})
	p := &pipes{make(chan net.Conn), done, sync.OnceFunc(func() { close(done) })}
	served := make(chan error, 1)
	go func() { served <- tw.Server().Serve(context.Background(), p) }()
	var all []*client.Client
	return func() *client.Client {
			t.Helper()
			c := client.New("127.0.0.1", client.WithRackSlot(0, 2), client.WithTimeout(time.Minute), client.WithDialer(p.dial))
			all = append(all, c)
			if err := c.Connect(t.Context()); err != nil {
				t.Fatal(err)
			}
			return c
		}, func() {
			t.Helper()
			for _, c := range all {
				_ = c.Close()
			}
			shut(t, tw)
			if err := <-served; !errors.Is(err, server.ErrServerClosed) {
				t.Errorf("serve: %v", err)
			}
		}
}

// The scenario has everything that begins at zero, and a fault for the second read that counts.
const atZero = `{"version": 1, "cycle": "1s", "values": {"D.v": 9},
	"signals": [{"symbol": "D.a", "form": "counter", "from": 100, "to": 200, "step": 1, "every": "1s"}],
	"faults": [
		{"name": "at 0", "kind": "refuse", "code": "0x03", "symbols": ["D.r"], "from": "0s"},
		{"name": "nth", "kind": "refuse", "code": "0x05", "symbols": ["D.n"], "after": 1},
		{"name": "stop", "kind": "stop", "until": "2s"},
		{"name": "slow", "kind": "delay", "delay": "3s", "symbols": ["D.s"], "from": "2s", "until": "20s"}
	]}`

// Before Start a client reads and writes, and nothing else happens, however long that takes.
// Start is the time zero for all of it, and changes no value.
func TestNothingComesBeforeStart(t *testing.T) {
	p := read(t, db("D", "a : Int := 1; v : Int := 2; r : Int := 3; n : Int := 4; s : Int := 5; w : Int := 6; x : Int := 7;"))
	s := scenario(t, atZero)
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw := must(t, p, numbered(project.FamilyS7300, "D"), twin.Options{WaitForStart: true, Scenario: s, Events: got.add})
		k := every(t, tw, "k", time.Minute, func(*twin.Step) error { return nil })
		dial, end := piped(t, tw)
		defer end()
		c := dial()
		for range 3 { // more requests than the fault "nth" lets through
			if b, err := tryRead(t, c, 1, 0, 14); err != nil || !bytes.Equal(b, []byte{0, 1, 0, 9, 0, 3, 0, 4, 0, 5, 0, 6, 0, 7}) {
				t.Fatalf("% x, %v", b, err)
			}
			time.Sleep(time.Hour)
		}
		if err := c.WriteDB(t.Context(), 1, 10, []byte{0, 60}); err != nil {
			t.Error(err)
		}
		if err := c.WriteDB(t.Context(), 1, 0, []byte{0, 10}); err != nil { // of the signal
			t.Error(err)
		}
		if err := tw.Do(t.Context(), func(s *twin.Step) error {
			if a := twin.Get[int16](s, "D.a"); s.Time() != 0 || a != 10 {
				t.Errorf("%s, %d", s.Time(), a)
			}
			twin.Set(s, "D.x", int16(70))
			return nil
		}); err != nil {
			t.Error(err)
		}
		synctest.Wait()
		if s := k.Stats(); s.Steps != 0 || s.Missed != 0 || !s.Running || tw.Now() != 0 {
			t.Errorf("%+v at %s", s, tw.Now())
		}
		for _, name := range []string{"at 0", "nth", "stop", "slow"} {
			if n := tw.FaultCount(name); n != 0 {
				t.Errorf("%s: %d", name, n)
			}
		}
		same(t, "before", happened(t, tw, got), nil)

		start(t, tw)
		if tw.Now() != 0 {
			t.Error(tw.Now())
		}
		synctest.Wait()
		same(t, "at zero", happened(t, tw, got), []string{"0s ClockStarted", "0s FaultBegan stop", "0s CPUStateChanged", "0s FaultBegan at 0", "0s FaultBegan nth"})
		if b := memory(t, tw, server.AreaDB, 1, 14); !bytes.Equal(b, []byte{0, 100, 0, 9, 0, 3, 0, 4, 0, 5, 0, 60, 0, 70}) {
			t.Errorf("% x", b)
		}
		if s := k.Stats(); s.Steps != 1 || s.Missed != 0 {
			t.Errorf("%+v", s)
		}
		if _, err := tryRead(t, c, 1, 4, 2); code(err) != 3 {
			t.Errorf("a fault from 0s: %v", err)
		}
		// The connection is that of before, and its requests count from here.
		if _, err := tryRead(t, c, 1, 6, 2); err != nil {
			t.Errorf("the first one that counts: %v", err)
		}
		if _, err := tryRead(t, c, 1, 6, 2); code(err) != 5 {
			t.Errorf("the second one: %v", err)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		same(t, "at two seconds", happened(t, tw, got), []string{"0s FaultHappened at 0", "0s FaultHappened nth", "2s FaultEnded stop", "2s CPUStateChanged", "2s FaultBegan slow"})
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 102}) {
			t.Errorf("% x", b)
		}
		// The delay is a real one from the request on.
		if _, err := tryRead(t, c, 1, 8, 2); err != nil || tw.Now() != 5*time.Second {
			t.Errorf("%v at %s", err, tw.Now())
		}
	})
}

// From Start on a twin is the one that it would be from New on without the option: the same
// values at each moment and the same events in the same order, but for that of Start. It does
// not matter how long it waited.
func TestStartIsLikeNew(t *testing.T) {
	src := db("D", "a : LReal; b : LReal; c : LReal; d : LReal; e : LReal; f : LReal; g : Int; h : Int; i : Int; t : Bool; x : LReal; y : Int; z : Int;")
	p, m := read(t, src), numbered(project.FamilyS71500, "D")
	s := scenario(t, "%s", strings.TrimSuffix(everyForm, "}")+`, "faults": [
		{"name": "late", "kind": "silence", "from": "20ms", "until": "30ms"},
		{"name": "now", "kind": "delay", "delay": "1s"},
		{"name": "stop", "kind": "stop", "from": "0s", "until": "50ms"},
		{"name": "off", "kind": "unreachable", "from": "70ms", "until": "120ms"},
		{"name": "nth", "kind": "restart", "after": 3},
		{"name": "power", "kind": "restart", "from": "300ms"}]}`)
	run := func(wait time.Duration) (log []string) {
		synctest.Test(t, func(t *testing.T) {
			got := &events{}
			tw := must(t, p, m, twin.Options{Scenario: s, CPUState: true, WaitForStart: wait >= 0, Events: got.add})
			fails := every(t, tw, "fails", 14*time.Millisecond, func(s *twin.Step) error {
				twin.Set(s, "D.y", twin.Get[int16](s, "D.y")+twin.Get[int16](s, "D.h"))
				if s.Count()%3 == 2 {
					return errors.New("no")
				}
				return nil
			})
			every(t, tw, "mends", 35*time.Millisecond, func(s *twin.Step) error { twin.Set(s, "D.x", float64(s.Count())); return fails.Start() })
			set(t, tw, twin.Fault{Name: "set", Kind: twin.FaultCutAnswer, Until: 40 * time.Millisecond})
			if wait >= 0 {
				time.Sleep(wait)
				start(t, tw)
			}
			for range 700 {
				synctest.Wait()
				log = append(log, fmt.Sprintf("%s % x", tw.Now(), memory(t, tw, server.AreaDB, 1, 68)))
				time.Sleep(time.Millisecond)
			}
			log = append(log, happened(t, tw, got)...)
			shut(t, tw)
		})
		return log
	}
	want := run(-1)
	if n := len(want) - 700; n < 40 {
		t.Fatalf("%d events", n)
	}
	want = slices.Insert(want, 701, "0s ClockStarted") // after BehaviourAssumed of New
	for _, wait := range []time.Duration{0, 1, 90 * time.Minute} {
		same(t, "after "+wait.String(), run(wait), want)
	}
}

// What Start returns, and what a program can test it with.
func TestStartErrors(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	if _, err := twin.New(p, m, twin.Options{Simulated: true, WaitForStart: true}); !errors.Is(err, twin.ErrOptions) || !strings.Contains(err.Error(), "WaitForStart") {
		t.Errorf("both clocks: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		for _, simulated := range []bool{false, true} {
			tw := must(t, p, m, twin.Options{Simulated: simulated})
			for range 2 {
				if err := tw.Start(); !errors.Is(err, twin.ErrOptions) || errors.Is(err, twin.ErrStarted) {
					t.Errorf("without the option: %v", err)
				}
			}
			shut(t, tw)
			if err := tw.Start(); !errors.Is(err, twin.ErrClosed) || errors.Is(err, twin.ErrOptions) {
				t.Errorf("without the option, closed: %v", err)
			}
		}

		got := &events{}
		tw := must(t, p, m, twin.Options{WaitForStart: true, Events: got.add})
		k := every(t, tw, "k", time.Second, func(*twin.Step) error { return nil })
		start(t, tw)
		time.Sleep(10*time.Second + time.Millisecond)
		// The second one leaves the clock, the tasks and the events as they are.
		if err := tw.Start(); !errors.Is(err, twin.ErrStarted) || errors.Is(err, twin.ErrOptions) || tw.Now() != 10*time.Second+time.Millisecond {
			t.Errorf("again: %v, at %s", err, tw.Now())
		}
		synctest.Wait()
		if s := k.Stats(); s.Steps != 11 || s.Missed != 0 {
			t.Errorf("%+v", s)
		}
		same(t, "events", happened(t, tw, got), []string{"0s ClockStarted"})
		shut(t, tw)
		if err := tw.Start(); !errors.Is(err, twin.ErrClosed) || errors.Is(err, twin.ErrStarted) {
			t.Errorf("started and closed: %v", err)
		}
	})
	if s := twin.ClockStarted.String(); s != "ClockStarted" {
		t.Error(s)
	}
}

// With simulated time there is no such wait for faults: one from zero is there from New on, and
// requests count for it before the first Advance. The guide says so.
func TestSimulatedFaultsFromZeroDoNotWait(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	tw := must(t, p, m, twin.Options{Simulated: true, Scenario: scenario(t, `{"version": 1, "faults": [{"name": "second", "kind": "refuse", "code": "0x05", "after": 1, "operations": ["read"]}]}`)})
	defer shut(t, tw)
	c := dial(t, tw)
	if _, err := tryRead(t, c, 1, 0, 2); err != nil {
		t.Errorf("the first read: %v", err)
	}
	if _, err := tryRead(t, c, 1, 0, 2); code(err) != 5 || tw.Now() != 0 {
		t.Errorf("the second read: %v at %s", err, tw.Now())
	}
}

// Of calls at the same time exactly one starts the clock.
func TestStartAtTheSameTime(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	for range 50 {
		got := &events{}
		tw := must(t, p, m, twin.Options{WaitForStart: true, Events: got.add})
		errs, gate := make(chan error), make(chan struct{})
		for range 8 {
			go func() { <-gate; errs <- tw.Start() }()
		}
		close(gate)
		n := 0
		for range 8 {
			if err := <-errs; err == nil {
				n++
			} else if !errors.Is(err, twin.ErrStarted) {
				t.Error(err)
			}
		}
		if err := tw.Flush(t.Context()); err != nil {
			t.Error(err)
		}
		if n != 1 || len(got.all) != 1 || got.all[0].Kind != twin.ClockStarted {
			t.Errorf("%d started it: %s", n, got)
		}
		shut(t, tw)
	}
}

// The function of Do may start the clock. What it sets is applied when it returns, as always,
// and then the first steps come. The clock runs also when the function fails.
func TestStartFromDo(t *testing.T) {
	p, m := read(t, db("D", "a : Int; b : Int;")), numbered(project.FamilyS71500, "D")
	for _, fails := range []error{nil, errors.New("no")} {
		synctest.Test(t, func(t *testing.T) {
			tw := must(t, p, m, twin.Options{WaitForStart: true, Scenario: signalOf(t, "10s", "D.a", `"constant", "value": 7`)})
			var order []string
			every(t, tw, "k", 10*time.Second, func(s *twin.Step) error {
				order = append(order, fmt.Sprintf("k of %s at %s: %d %d", s.Time(), tw.Now(), twin.Get[int16](s, "D.a"), twin.Get[int16](s, "D.b")))
				return tw.Start()
			})
			time.Sleep(time.Minute)
			if err := tw.Do(t.Context(), func(s *twin.Step) error {
				if err := tw.Start(); err != nil {
					t.Error(err)
				}
				if err := tw.Start(); !errors.Is(err, twin.ErrStarted) {
					t.Errorf("again: %v", err)
				}
				twin.Set(s, "D.b", int16(8))
				time.Sleep(time.Second)
				order = append(order, fmt.Sprintf("do at %s: %d", tw.Now(), twin.Get[int16](s, "D.a")))
				return fails
			}); !errors.Is(err, fails) {
				t.Error(err)
			}
			synctest.Wait()
			b := 8
			if fails != nil {
				b = 0
			}
			same(t, "steps", order, []string{"do at 1s: 0", fmt.Sprintf("k of 0s at 1s: 7 %d", b)})
			shut(t, tw)
		})
	}
}

// From a step of a task the clock runs already, and the error is that of the step.
func TestStartFromAStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw := must(t, read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{WaitForStart: true, Events: got.add})
		k := every(t, tw, "k", time.Second, func(*twin.Step) error { return tw.Start() })
		start(t, tw)
		synctest.Wait()
		if s := k.Stats(); s.Steps != 1 || s.Running || !errors.Is(s.Err, twin.ErrStarted) {
			t.Errorf("%+v", s)
		}
		same(t, "events", happened(t, tw, got), []string{"0s ClockStarted", "0s TaskFailed k"})
		shut(t, tw)
	})
}

// Options.Events may start the clock: here at the event that New makes.
func TestStartFromEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tw *twin.Twin
		made, errs := make(chan struct{}), make(chan error, 2)
		tw = must(t, read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{WaitForStart: true, CPUState: true, Events: func(twin.Event) {
			<-made
			errs <- tw.Start()
		}})
		close(made)
		if err := <-errs; err != nil { // at BehaviourAssumed
			t.Error(err)
		}
		if err := <-errs; !errors.Is(err, twin.ErrStarted) { // at ClockStarted
			t.Error(err)
		}
		shut(t, tw)
	})
}

// Close of a twin that never started: nothing of it ran, and nothing is left. synctest and
// goleak see a goroutine that is.
func TestCloseBeforeStart(t *testing.T) {
	p, m := read(t, db("D", "a : Int := 1;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw := must(t, p, m, twin.Options{WaitForStart: true, Scenario: scenario(t, `{"version": 1, "signals": [{"symbol": "D.a", "form": "constant", "value": 7}], "faults": [{"name": "f", "kind": "unreachable"}]}`), Events: got.add})
		k := every(t, tw, "k", time.Second, func(*twin.Step) error { t.Error("it runs"); return nil })
		time.Sleep(time.Hour)
		shut(t, tw)
		for range 2 {
			if err := tw.Start(); !errors.Is(err, twin.ErrClosed) {
				t.Error(err)
			}
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if s := k.Stats(); s.Steps != 0 || s.Running || tw.Now() != 0 {
			t.Errorf("%+v at %s", s, tw.Now())
		}
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 1}) {
			t.Errorf("% x", b)
		}
		same(t, "events", happened(t, tw, got), nil)
	})
}

// Start while Close waits for a function of the program: the twin is closed.
func TestStartWhileCloseRuns(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw := must(t, p, m, twin.Options{WaitForStart: true, Events: got.add})
		every(t, tw, "k", time.Second, func(*twin.Step) error { t.Error("it runs"); return nil })
		release, done, closed := make(chan struct{}), make(chan error, 2), make(chan error, 1)
		go func() { done <- tw.Do(context.Background(), func(*twin.Step) error { <-release; return tw.Start() }) }()
		synctest.Wait()
		go func() { done <- tw.Do(context.Background(), func(*twin.Step) error { t.Error("it runs"); return nil }) }()
		synctest.Wait()
		go func() { closed <- tw.Close(context.Background()) }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("it does not wait: %v", err)
		default:
		}
		if err := tw.Start(); !errors.Is(err, twin.ErrClosed) {
			t.Error(err)
		}
		close(release)
		for range 2 {
			if err := <-done; !errors.Is(err, twin.ErrClosed) {
				t.Error(err)
			}
		}
		if err := <-closed; err != nil {
			t.Error(err)
		}
		same(t, "events", happened(t, tw, got), nil)
	})
	// At any moment: Start came before Close, with its event, or it says that the twin is closed.
	for range 200 {
		got := &events{}
		tw := must(t, p, m, twin.Options{WaitForStart: true, Events: got.add})
		started := make(chan error, 1)
		go func() { started <- tw.Start() }()
		shut(t, tw)
		err := <-started
		if err != nil && !errors.Is(err, twin.ErrClosed) || (err == nil) != (len(got.all) == 1) {
			t.Errorf("%v, with the events %s", err, got)
		}
	}
}

// A restart before Start gives the values of a restart, and the clock stands after it too. One
// after Start begins again at once, as in every other twin.
func TestRestartAndStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		p := read(t, "DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } VAR a : Int := 1; s : Int := 3; END_VAR VAR RETAIN r : Int := 2; END_VAR END_DATA_BLOCK\n")
		tw := must(t, p, numbered(project.FamilyS7300, "D"), twin.Options{WaitForStart: true, Events: got.add, Scenario: signalOf(t, "1s", "D.s", `"counter", "from": 100, "to": 200, "step": 1, "every": "1s"`)})
		set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultSilence, From: 3 * time.Second})
		set(t, tw, twin.Fault{Name: "at 0", Kind: twin.FaultCutAnswer})
		if err := tw.Server().Write(server.AreaDB, 1, 0, []byte{0, 11, 0, 13, 0, 12}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		restart(t, tw)
		time.Sleep(time.Hour)
		synctest.Wait()
		if b := memory(t, tw, server.AreaDB, 1, 6); tw.Now() != 0 || !bytes.Equal(b, []byte{0, 1, 0, 3, 0, 12}) {
			t.Errorf("% x at %s", b, tw.Now())
		}
		same(t, "before", happened(t, tw, got), []string{"0s SimulatedRestart"})
		start(t, tw)
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if b := memory(t, tw, server.AreaDB, 1, 6); !bytes.Equal(b, []byte{0, 1, 0, 104, 0, 12}) {
			t.Errorf("% x", b)
		}
		restart(t, tw)
		time.Sleep(time.Second)
		synctest.Wait()
		if b := memory(t, tw, server.AreaDB, 1, 6); tw.Now() != time.Second || !bytes.Equal(b, []byte{0, 1, 0, 101, 0, 12}) {
			t.Errorf("% x at %s", b, tw.Now())
		}
		if err := tw.Start(); !errors.Is(err, twin.ErrStarted) {
			t.Error(err)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		same(t, "after", happened(t, tw, got), []string{"0s ClockStarted", "0s FaultBegan at 0", "3s FaultBegan f", "4s SimulatedRestart", "4s FaultEnded f", "3s FaultBegan f"})
		shut(t, tw)
	})
}

// Calls that change something do so before Start too, and what depends on the time waits.
func TestChangesBeforeStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw := must(t, read(t, brief("D", "a : Int := 1;")), numbered(project.FamilyS7300, "D"), twin.Options{WaitForStart: true, Events: got.add})
		var steps []string
		note := func(name string) func(*twin.Step) error {
			return func(s *twin.Step) error { steps = append(steps, name+" "+s.Time().String()); return nil }
		}
		k := every(t, tw, "stopped", 2*time.Second, note("stopped"))
		every(t, tw, "other", 4*time.Second, note("other"))
		k.Stop()
		if err := tw.SetCPUState(model.CPUStateStop); err != nil {
			t.Error(err)
		}
		if err := tw.ChangeProject(read(t, brief("D", "a : Int := 2;")), numbered(project.FamilyS7300, "D")); err != nil {
			t.Error(err)
		}
		for _, name := range []string{"ended", "replaced", "replaced", "there"} {
			set(t, tw, twin.Fault{Name: name, Kind: twin.FaultSilence})
		}
		if n, ok := tw.EndFault("ended"); n != 0 || !ok {
			t.Errorf("%d, %t", n, ok)
		}
		if err := tw.SetFault(twin.Fault{Name: "f", Kind: twin.FaultSilence, Symbols: []string{"D.b"}}); !errors.Is(err, twin.ErrFault) {
			t.Error(err)
		}
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 2}) {
			t.Errorf("% x", b)
		}
		time.Sleep(time.Hour)
		same(t, "before", happened(t, tw, got), []string{"0s CPUStateChanged", "0s ProjectChanged"})
		start(t, tw)
		time.Sleep(5 * time.Second)
		if err := k.Start(); err != nil {
			t.Error(err)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		same(t, "after", happened(t, tw, got), []string{"0s ClockStarted", "0s FaultBegan replaced", "0s FaultBegan there"})
		same(t, "steps", steps, []string{"other 0s", "other 4s", "stopped 6s"})
		shut(t, tw)
	})
}

// A call of Do that waits when Start comes has the time zero, and so its place after the
// signals and after the tasks that were added before it.
func TestDoThatWaitsForStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tw := must(t, read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{WaitForStart: true, Scenario: signalOf(t, "1h", "D.a", `"constant", "value": 7`)})
		var order []string
		every(t, tw, "k", time.Hour, func(*twin.Step) error { order = append(order, "k"); return nil })
		release, done := make(chan struct{}), make(chan error, 2)
		go func() {
			done <- tw.Do(context.Background(), func(*twin.Step) error { <-release; order = append(order, "runs"); return nil })
		}()
		synctest.Wait()
		go func() {
			done <- tw.Do(context.Background(), func(s *twin.Step) error {
				order = append(order, fmt.Sprintf("waits %s %d", s.Time(), twin.Get[int16](s, "D.a")))
				return nil
			})
		}()
		synctest.Wait()
		start(t, tw)
		close(release)
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		same(t, "order", order, []string{"runs", "k", "waits 0s 7"})
		shut(t, tw)
	})
}

// Over TCP and with the clock on the wall, for a machine of any speed: a client that read
// before Start has the start value, and after Start and one call of Do it has the scenario.
func TestStartWithAClient(t *testing.T) {
	tw := must(t, read(t, db("D", "a : Int := 1; r : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{WaitForStart: true,
		Scenario: scenario(t, `{"version": 1, "signals": [{"symbol": "D.a", "form": "constant", "value": 7}], "faults": [{"name": "f", "kind": "refuse", "code": "0x03", "symbols": ["D.r"]}]}`)})
	c := dial(t, tw)
	for range 100 {
		if b, err := tryRead(t, c, 1, 0, 4); err != nil || !bytes.Equal(b, []byte{0, 1, 0, 0}) {
			t.Fatalf("before: % x, %v", b, err)
		}
	}
	start(t, tw)
	if _, err := tryRead(t, c, 1, 2, 2); code(err) != 3 {
		t.Errorf("a fault at once: %v", err)
	}
	if err := tw.Do(t.Context(), func(*twin.Step) error { return nil }); err != nil {
		t.Error(err)
	}
	if b, err := tryRead(t, c, 1, 0, 2); err != nil || !bytes.Equal(b, []byte{0, 7}) {
		t.Errorf("after: % x, %v", b, err)
	}
}

// The guide has the lines of the example.
func TestGuideStart(t *testing.T) {
	guide, err := os.ReadFile("../docs/guides/test-without-a-plc.md")
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile("example_start_test.go")
	if err != nil {
		t.Fatal(err)
	}
	_, lines, _ := strings.Cut(string(source), "// The guide has these lines.\n")
	lines, _, _ = strings.Cut(lines, "// To here.")
	if lines = strings.TrimRight(lines, "\t\n"); lines == "" || !strings.Contains(string(guide), "```go\n"+lines+"\n```") {
		t.Errorf("the guide does not have\n%s", lines)
	}
}

// What SetFault does with a time that is over, and that none of it is lost for ever: the clock
// is at that time again after a restart.
func TestFaultsInThePast(t *testing.T) {
	tw, got := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	defer shut(t, tw)
	advance(t, tw, 10*time.Second)
	other, manifest := read(t, db("D", "a : Int := 2;")), numbered(project.FamilyS71500, "D")
	set(t, tw, twin.Fault{Name: "begins", Kind: twin.FaultSilence, From: 2 * time.Second, Until: time.Minute})
	set(t, tw, twin.Fault{Name: "over", Kind: twin.FaultSilence, From: 2 * time.Second, Until: 3 * time.Second})
	set(t, tw, twin.Fault{Name: "project", Kind: twin.FaultProject, From: 4 * time.Second, Project: other, Manifest: manifest})
	set(t, tw, twin.Fault{Name: "restart", Kind: twin.FaultRestart, From: 5 * time.Second})
	advance(t, tw, 10*time.Second)
	same(t, "in the past", happened(t, tw, got), []string{"10s FaultBegan begins"})
	restart(t, tw)
	advance(t, tw, 5*time.Second-1)
	same(t, "again", happened(t, tw, got), []string{"20s SimulatedRestart", "20s FaultEnded begins", "2s FaultBegan begins", "2s FaultBegan over", "3s FaultEnded over", "4s FaultBegan project", "4s ProjectChanged"})
	advance(t, tw, 1)
	if n := tw.FaultCount("restart"); n != 1 {
		t.Errorf("%d restarts", n)
	}
}

// A restart or another project that a request brings is not for one moment: when From is over,
// the next request that fits brings it.
func TestFaultsInThePastThatARequestBrings(t *testing.T) {
	m := numbered(project.FamilyS71500, "D")
	tw := must(t, read(t, db("D", "a : Int := 1;")), m, twin.Options{Simulated: true})
	port := serve(t, tw)
	c := connect(t, port)
	advance(t, tw, 10*time.Second)
	set(t, tw, twin.Fault{Name: "project", Kind: twin.FaultProject, From: 2 * time.Second, Symbols: []string{"D.a"}, Project: read(t, db("D", "a : Int := 2;")), Manifest: m})
	if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 1}) || tw.FaultCount("project") != 0 {
		t.Errorf("before the request: % x", b)
	}
	if b, err := tryRead(t, c, 1, 0, 2); err != nil || !bytes.Equal(b, []byte{0, 2}) || tw.FaultCount("project") != 1 {
		t.Errorf("another project: % x, %v, %d times", b, err, tw.FaultCount("project"))
	}
	set(t, tw, twin.Fault{Name: "restart", Kind: twin.FaultRestart, From: 2 * time.Second, After: 1})
	if _, err := tryRead(t, c, 1, 0, 2); err != nil || tw.Now() != 10*time.Second {
		t.Errorf("the request before it: %v at %s", err, tw.Now())
	}
	if _, err := tryRead(t, c, 1, 0, 2); err == nil || tw.Now() != 0 || tw.FaultCount("restart") != 1 {
		t.Errorf("a restart: %v at %s, %d times", err, tw.Now(), tw.FaultCount("restart"))
	}
}

// An area that the twin does not have is refused as an object that is not there. A fault for it
// happens all the same, to a client that asks for it; also when another project took it away.
func TestFaultOfAnAreaThatIsNotThere(t *testing.T) {
	m := numbered(project.FamilyS71500)
	tw := must(t, tags(t, [3]string{"a", "Int", "%MW0"}), m, twin.Options{Simulated: true})
	c := dial(t, tw)
	ask := func(area model.Area) byte {
		res, err := c.ReadArea(t.Context(), model.Address{Area: area, Size: 2})
		if err == nil {
			err = res.Err()
		}
		return code(err)
	}
	if a, b := ask(model.AreaMerkers), ask(model.AreaInputs); a != 0 || b != wire.RetCodeNotAvailable {
		t.Errorf("without a fault: %#x and %#x", a, b)
	}
	set(t, tw, twin.Fault{Name: "M", Kind: twin.FaultRefuse, Code: wire.RetCodeAccessFault, Areas: []server.Area{server.AreaMerkers}})
	set(t, tw, twin.Fault{Name: "I", Kind: twin.FaultRefuse, Code: wire.RetCodeAccessFault, Areas: []server.Area{server.AreaInputs}})
	if err := tw.ChangeProject(tags(t, [3]string{"b", "Int", "%QW0"}), m); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		name string
		area model.Area
	}{{"M", model.AreaMerkers}, {"I", model.AreaInputs}} {
		if got := ask(x.area); got != wire.RetCodeAccessFault || tw.FaultCount(x.name) != 1 {
			t.Errorf("%s: %#x, %d times", x.name, got, tw.FaultCount(x.name))
		}
		tw.EndFault(x.name)
		if got := ask(x.area); got != wire.RetCodeNotAvailable {
			t.Errorf("%s without the fault: %#x", x.name, got)
		}
	}
}
