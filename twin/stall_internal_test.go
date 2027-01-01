// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// stalling is the clock of a machine that can stand still: then an hour passes before each
// look at the clock, of all goroutines or of one. All of them see the time that has passed. So no
// test here depends on the speed of the machine that runs it, or on who looks first.
type stalling struct {
	mu    sync.Mutex
	stood time.Duration
	on    bool
	only  uint64 // the goroutine for which time passes, or 0 for all
}

func (c *stalling) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.on && (c.only == 0 || c.only == goroutine()) {
		c.stood += time.Hour
	}
	return time.Now().Add(c.stood)
}

func (c *stalling) set(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.on = on
}

// A fault whose time is soon after zero comes, also when the machine stalls for longer than that
// just after the clock began: with New, with Start and with a restart. One that is over by then
// has both events: it is late, and not lost. Each comes once, in the order of the times and not
// in that of the file, and nothing else does.
func TestAStallLosesNoFault(t *testing.T) {
	p, m := movesProject(t)
	s, err := ParseScenario([]byte(`{"version": 1, "faults": [
		{"name": "last", "kind": "silence", "from": "2ms"},
		{"name": "first", "kind": "silence", "until": "1ms"},
		{"name": "short", "kind": "silence", "from": "1ms", "until": "2ms"},
		{"name": "gone", "kind": "unreachable", "from": "1ms", "until": "2ms"},
		{"name": "stop", "kind": "stop", "from": "1ms", "until": "2ms"},
		{"name": "power", "kind": "restart", "from": "3ms"}]}`), ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	// At 1 ms and at 2 ms: the project, the CPU state, what ends, what begins.
	rest := []string{"FaultBegan stop", "CPUStateChanged", "FaultEnded first", "FaultBegan short", "FaultBegan gone",
		"FaultBegan project", "ProjectChanged", "FaultEnded stop", "CPUStateChanged", "FaultEnded short", "FaultEnded gone", "FaultBegan last", "FaultBegan power"}
	for how, want := range map[string][]string{
		"New":       append([]string{"BehaviourAssumed", "FaultBegan first"}, slices.Concat(rest[:5], rest[7:])...), // a scenario has no other project
		"Start":     append([]string{"BehaviourAssumed", "ClockStarted", "FaultBegan first"}, rest...),
		"a restart": append([]string{"BehaviourAssumed", "ClockStarted", "FaultBegan first", "SimulatedRestart"}, rest...), // the first one was there, and goes on
	} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clock := &stalling{on: how == "New"}
				events := make(chan string, 1<<16)
				tw, err := newTwin(p, m, Options{Scenario: s, CPUState: true, WaitForStart: how != "New", Limits: Limits{Events: 1 << 16},
					Events: func(e Event) { events <- strings.TrimSpace(e.Kind.String() + " " + e.Fault) }}, clock.now)
				if err != nil {
					t.Fatal(err)
				}
				if how != "New" {
					if err := tw.SetFault(Fault{Name: "project", Kind: FaultProject, From: 2 * time.Millisecond, Project: p, Manifest: m}); err != nil {
						t.Fatal(err)
					}
					clock.set(how == "Start")
					if err := tw.Start(); err != nil {
						t.Fatal(err)
					}
				}
				if how == "a restart" {
					tw.mu.Lock() // as SimulateRestart does, and a fault
					clock.set(true)
					tw.restartLocked()
					tw.mu.Unlock()
				}
				clock.now() // at the latest now an hour has passed since then
				clock.set(false)
				tw.mu.Lock()
				tw.wakeLocked() // whoever looked before that has to look again
				tw.mu.Unlock()
				synctest.Wait() // no time passes here: what comes is late
				if err := tw.Close(context.Background()); err != nil {
					t.Error(err)
				}
				close(events)
				var got []string
				for e := range events {
					if got = append(got, e); e == "FaultBegan power" { // after it is the next round
						break
					}
				}
				if !slices.Equal(got, want) {
					t.Errorf("%q\nwant\n%q", got, want)
				}
			})
		})
	}
}

// Whoever looks at the clock goes as far as the next restart and no further, also when the time
// for another one has come meanwhile. Otherwise a stall could hold it for as long as it lasts.
func TestOneRestartInOnePass(t *testing.T) {
	p, m := movesProject(t)
	looks, stood := 0, time.Duration(0) // guarded by Twin.mu
	clock := func() time.Time {
		if looks > 0 {
			looks--
			stood += time.Hour
		}
		return time.Now().Add(stood)
	}
	synctest.Test(t, func(t *testing.T) {
		tw, err := newTwin(p, m, Options{}, clock)
		if err != nil {
			t.Fatal(err)
		}
		if err := tw.SetFault(Fault{Name: "power", Kind: FaultRestart, From: time.Second}); err != nil {
			t.Fatal(err)
		}
		tw.mu.Lock()
		looks = 100
		tw.passLocked()
		if n := tw.faults[0].hits; n != 1 || looks == 0 {
			t.Errorf("%d restarts, and %d looks are left", n, looks)
		}
		looks = 0
		tw.mu.Unlock()
		if err := tw.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
}

// The time zero is when all that begins there is in place. So that has the time zero, also on a
// machine where time passes with each look at the clock, and what it takes to put it in place is
// no time of the scenario. Nothing here depends on the speed of the machine.
func TestTheClockStartsWhenAllIsInPlace(t *testing.T) {
	p, m := movesProject(t)
	// In the file the CPU state is last. Within one moment it is first (ADR 0005, point 9).
	s, err := ParseScenario([]byte(`{"version": 1, "faults": [
		{"name": "short", "kind": "silence", "until": "30m"},
		{"name": "gone", "kind": "unreachable", "until": "30m"},
		{"name": "stop", "kind": "stop", "until": "30m"}]}`), ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	atZero := []string{"FaultBegan stop", "CPUStateChanged", "FaultBegan short", "FaultBegan gone"}
	for how, want := range map[string][]string{"New": atZero, "Start": append([]string{"ClockStarted"}, atZero...), "a restart": atZero} {
		for _, slow := range []string{"each look at the clock", "what begins"} {
			if how == "New" && slow == "what begins" {
				continue // there is no twin yet that the clock could look at
			}
			t.Run(how+", "+slow, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					stall := &stalling{on: how == "New", only: goroutine()}
					var tw *Twin
					clock := func() time.Time { // with Twin.mu held once there is a twin
						now := stall.now()
						if tw != nil && slow == "what begins" {
							for _, f := range tw.faults {
								if f.begun {
									now = now.Add(time.Hour)
								}
							}
						}
						return now
					}
					var got []Event
					made, err := newTwin(p, m, Options{Scenario: s, CPUState: true, WaitForStart: how == "Start", Events: func(e Event) { got = append(got, e) }}, clock)
					if err != nil {
						t.Fatal(err)
					}
					stall.set(false)
					synctest.Wait()
					if how == "a restart" {
						time.Sleep(time.Hour) // they are over
						synctest.Wait()
					}
					made.mu.Lock()
					tw = made
					if how != "New" {
						got = nil
						stall.set(slow == "each look at the clock")
					}
					made.mu.Unlock()
					switch how {
					case "Start":
						err = made.Start()
					case "a restart":
						err = made.SimulateRestart()
					}
					if err != nil {
						t.Fatal(err)
					}
					stall.set(false)
					if now := made.Now(); now != 0 {
						t.Errorf("the clock is at %v", now)
					}
					synctest.Wait()
					var names []string
					for _, e := range got {
						if e.Kind == BehaviourAssumed || e.Kind == SimulatedRestart { // of before
							continue
						}
						if names = append(names, strings.TrimSpace(e.Kind.String()+" "+e.Fault)); e.Time != 0 {
							t.Errorf("%s at %v", names[len(names)-1], e.Time)
						}
					}
					if !slices.Equal(names, want) {
						t.Errorf("%q, want %q", names, want)
					}
					if err := made.Close(context.Background()); err != nil {
						t.Error(err)
					}
				})
			})
		}
	}
}

// What begins at the time zero takes time with the number of faults, and not with its square:
// Twin.mu is held meanwhile, and a restart in Advance counts each fault once in Limits.Steps.
// This compares two numbers of faults on one machine, so its speed does not matter.
func TestTimeZeroWithManyFaults(t *testing.T) {
	p, m := movesProject(t)
	const few, times = 500, 16
	for name, f := range map[string]Fault{
		"for a request": {Kind: FaultRestart, Times: 1},
		"silence":       {Kind: FaultSilence},
		"stop":          {Kind: FaultStopState},
		"unreachable":   {Kind: FaultUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			tw, err := New(p, m, Options{Simulated: true, CPUState: true})
			if err != nil {
				t.Fatal(err)
			}
			took := func(n int) time.Duration {
				tw.mu.Lock()
				defer tw.mu.Unlock()
				tw.faults = nil
				for range n {
					tw.faults = append(tw.faults, &fault{Fault: f, byCount: !f.Kind.ofRequest() && f.counted()})
				}
				tw.showLocked()
				start := time.Now()
				tw.zeroLocked()
				took := time.Since(start)
				for _, f := range tw.faults {
					if f.phase != phaseIn || f.begun == f.byCount {
						t.Fatalf("%+v", f)
					}
				}
				return took
			}
			small, large := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
			for range 20 { // the fastest of each, and both under the same load
				small, large = min(small, took(few)), min(large, took(few*times))
			}
			if large > 5*times*small { // times, and with a scan for each fault the square of it
				t.Errorf("%d faults take %v, and %d take %v", few, small, few*times, large)
			}
			if err := tw.Close(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
}
