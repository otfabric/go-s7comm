// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
)

// movesTwin is a twin whose clock a test moves: that of simulated time, or, in real time,
// one that jumps while nobody looks.
type movesTwin struct {
	*Twin
	t     *testing.T
	state any // of the one connection
}

func newMoves(t *testing.T, p *project.Project, m *project.Manifest, simulated bool) *movesTwin {
	t.Helper()
	tw, err := New(p, m, Options{Simulated: simulated, CPUState: true})
	if err != nil {
		t.Fatal(err)
	}
	return &movesTwin{Twin: tw, t: t}
}

func (m *movesTwin) set(f Fault) {
	m.t.Helper()
	if err := m.SetFault(f); err != nil {
		m.t.Fatal(err)
	}
}

func (m *movesTwin) move(d time.Duration) {
	m.t.Helper()
	if m.simulated {
		if err := m.Advance(context.Background(), d); err != nil {
			m.t.Fatal(err)
		}
		return
	}
	m.mu.Lock()
	m.began = m.began.Add(-d)
	m.mu.Unlock()
}

// ask is a request of the connection.
func (m *movesTwin) ask(op server.Operation) server.FaultKind {
	return m.decide(server.FaultRequest{Operation: op, State: &m.state, Items: []server.FaultItem{{Item: server.Item{Area: server.AreaDB, DB: 1, Size: 1, Bit: -1}}}}).Kind
}

func (m *movesTwin) end() {
	m.t.Helper()
	if err := m.Close(context.Background()); err != nil {
		m.t.Error(err)
	}
}

func movesProject(t *testing.T) (*project.Project, *project.Manifest) {
	t.Helper()
	p, err := project.Read(project.Input{Name: "d.db", Data: []byte("DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK")})
	if err != nil {
		t.Fatal(err)
	}
	return p, &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "D", Number: 1}}}
}

// A fault of the controller that a request brings has a time that ends, also when the fault was
// there already, and it holds back no other fault.
func TestTimesOfFaultsThatARequestBrings(t *testing.T) {
	p, m := movesProject(t)
	for _, simulated := range []bool{true, false} {
		t.Run(fmt.Sprint("the project came, simulated ", simulated), func(t *testing.T) {
			tw := newMoves(t, p, m, simulated)
			defer tw.end()
			tw.set(Fault{Name: "a", Kind: FaultProject, Project: p, Manifest: m, Operations: []server.Operation{server.OperationRead}, Until: 10 * time.Second})
			tw.ask(server.OperationRead)
			tw.move(20 * time.Second)
			if tw.ask(server.OperationRead); tw.FaultCount("a") != 1 {
				t.Errorf("it came %d times", tw.FaultCount("a"))
			}
		})
		t.Run(fmt.Sprint("a restart that did not come, simulated ", simulated), func(t *testing.T) {
			tw := newMoves(t, p, m, simulated)
			defer tw.end()
			tw.set(Fault{Name: "a", Kind: FaultRestart, Operations: []server.Operation{server.OperationWrite}, From: time.Hour, Until: 90 * time.Minute})
			tw.set(Fault{Name: "b", Kind: FaultSilence, From: 2 * time.Hour})
			tw.move(3 * time.Hour)
			if k := tw.ask(server.OperationRead); k != server.FaultSilence {
				t.Errorf("the request has %v", k)
			}
		})
	}
}

// expected is what a test knows of a fault without the twin: its times, and what the requests
// of the one connection did.
type expected struct {
	Fault
	counted, hits int
	came          bool // a request brought it
	over          bool // and its time ended since
}

func (e *expected) controller() bool { return e.Kind > FaultCutAnswer }
func (e *expected) byRequest() bool {
	return e.controller() && (len(e.Operations) > 0 || e.After > 0 || e.Times > 0)
}
func (e *expected) once() bool { return e.Kind == FaultRestart || e.Kind == FaultProject }
func (e *expected) in(now time.Duration) bool {
	return now >= e.From && (e.Until == 0 || now < e.Until)
}

// takes counts a request, and reports whether the fault is for it.
func (e *expected) takes(op server.Operation, now time.Duration) bool {
	if !e.in(now) || len(e.Operations) > 0 && e.Operations[0] != op || e.controller() && (e.came || !e.byRequest()) {
		return false
	}
	e.counted++
	return e.counted > e.After && (e.Times == 0 || e.controller() || e.counted <= e.After+e.Times)
}

// Each kind of fault with every combination of its times, operations and counts, alone and
// beside others, while the clock moves at random. After each move and each request the twin has
// to be where the times of the faults say, without looking at how it got there.
func TestFaultsThroughRandomMoves(t *testing.T) {
	p, m := movesProject(t)
	var all []Fault
	for kind := FaultRefuse; kind <= FaultProject; kind++ {
		for n := range 2 * 2 * 3 * 2 * 3 {
			f := Fault{Name: "a", Kind: kind, After: n / 6 % 2, Times: n / 12 % 3}
			f.From, f.Until = time.Duration(n%2)*time.Hour, time.Duration(n/2%2)*2*time.Hour
			if op := server.Operation(n / 36 % 2); op > 0 {
				f.Operations = []server.Operation{op}
			}
			switch kind {
			case FaultRefuse:
				f.Code = 3
			case FaultDelay:
				f.Delay = time.Millisecond
			case FaultProject:
				f.Project, f.Manifest = p, m
			}
			if f.check() == nil {
				all = append(all, f)
			}
		}
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	for i, first := range all {
		for _, simulated := range []bool{true, false} {
			for beside := range 3 {
				faults := []*expected{{Fault: first}}
				for n := range beside {
					f := all[rnd.IntN(len(all))]
					f.Name = string(rune('b' + n))
					f.From += time.Duration(rnd.IntN(3)) * 30 * time.Minute
					if f.Until > 0 {
						f.Until += 90 * time.Minute
					}
					faults = append(faults, &expected{Fault: f})
				}
				t.Run(fmt.Sprintf("%d/%v/%d", i, simulated, beside), func(t *testing.T) { throughMoves(t, p, m, simulated, faults, rnd) })
			}
		}
	}
	t.Logf("%d combinations", len(all))
}

func throughMoves(t *testing.T, p *project.Project, m *project.Manifest, simulated bool, faults []*expected, rnd *rand.Rand) {
	tw := newMoves(t, p, m, simulated)
	defer tw.end()
	restarts := false
	for _, e := range faults {
		tw.set(e.Fault)
		restarts = restarts || e.Kind == FaultRestart
	}
	log := fmt.Sprintf("%+v", faults[0].Fault)
	for _, e := range faults[1:] {
		log += fmt.Sprintf("\n%+v", e.Fault)
	}
	defer func() {
		if x := recover(); x != nil {
			t.Fatalf("%v with\n%s", x, log)
		}
	}()
	var clock time.Duration
	for range 12 {
		d := time.Duration(rnd.IntN(8)) * 15 * time.Minute
		clock += d
		log += fmt.Sprintf("\nmove %v", d)
		tw.move(d)
		now := tw.compare(faults, log)
		if !restarts && now != clock {
			t.Fatalf("it is %v and not %v with\n%s", now, clock, log)
		}
		op := server.OperationRead + server.Operation(rnd.IntN(2))
		want := request(faults, op, now)
		log += fmt.Sprintf("\n%v at %v", op, now)
		if got := tw.ask(op); got != want {
			t.Fatalf("the request has %v and not %v with\n%s", got, want, log)
		}
		tw.compare(faults, log)
	}
}

// request is what a request has to get.
func request(faults []*expected, op server.Operation, now time.Duration) server.FaultKind {
	for _, e := range faults {
		if e.controller() && e.takes(op, now) {
			e.came = true
			e.hits++
			if e.Kind == FaultRestart || e.Kind == FaultUnreachable {
				return server.FaultDisconnect
			}
		}
	}
	for _, e := range faults {
		if !e.controller() && e.takes(op, now) {
			e.hits++
			return server.FaultKind(e.Kind)
		}
	}
	return 0
}

// compare compares what is there with what the times say, and returns the time.
func (m *movesTwin) compare(faults []*expected, log string) time.Duration {
	m.t.Helper()
	now, wrong := m.differs(faults)
	if wrong != "" {
		m.t.Fatalf("at %v %s, with\n%s", now, wrong, log)
	}
	return now
}

func (m *movesTwin) differs(faults []*expected) (now time.Duration, wrong string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.passLocked()
	now = m.nowLocked().Truncate(time.Minute)
	stop, gone := false, false
	for i, e := range faults {
		f := m.faults[i]
		if e.once() && !e.byRequest() { // From is the moment of it
			if now >= e.From && (e.Kind == FaultRestart || !f.done) {
				return now, e.Name + " did not come"
			}
			continue
		}
		there := e.in(now)
		if e.byRequest() { // it comes once, and stays over a restart until its time ends
			e.over = e.over || e.came && e.Until > 0 && now >= e.Until
			there = e.came && !e.over && !e.once()
			if f.done != e.came {
				return now, fmt.Sprintf("a request brought %s: %v", e.Name, f.done)
			}
		} else if e.controller() {
			e.hits = int(f.hits) // it can come again and again
		}
		if f.begun != there {
			return now, fmt.Sprintf("%s is there: %v", e.Name, f.begun)
		}
		if int(f.hits) != e.hits {
			return now, fmt.Sprintf("%s came %d times and not %d", e.Name, f.hits, e.hits)
		}
		if !f.done && (f.phase == phaseIn) != e.in(now) {
			return now, fmt.Sprintf("%s is in its time: %v", e.Name, f.phase == phaseIn)
		}
		stop = stop || f.begun && e.Kind == FaultStopState
		gone = gone || f.begun && e.Kind == FaultUnreachable
	}
	if m.shown != stop || m.gone != gone {
		return now, fmt.Sprintf("STOP is shown: %v, not reachable: %v", m.shown, m.gone)
	}
	return now, ""
}
