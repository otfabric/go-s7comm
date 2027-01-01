// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// stalling is the clock of a machine that can stand still: then an hour passes before each
// look at the clock. So no test here depends on the speed of the machine that runs it.
type stalling struct {
	mu    sync.Mutex
	stood time.Duration
	on    bool
}

func (c *stalling) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.on {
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
