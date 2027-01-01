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
// has both events, in the first round of the clock: it is late, and not lost.
func TestAStallLosesNoFault(t *testing.T) {
	p, m := movesProject(t)
	s, err := ParseScenario([]byte(`{"version": 1, "faults": [
		{"name": "first", "kind": "silence", "until": "1ms"},
		{"name": "short", "kind": "silence", "from": "1ms", "until": "2ms"},
		{"name": "gone", "kind": "unreachable", "from": "1ms", "until": "2ms"},
		{"name": "stop", "kind": "stop", "from": "1ms", "until": "2ms"},
		{"name": "power", "kind": "restart", "from": "3ms"}]}`), ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"FaultBegan first", "FaultEnded first", "FaultBegan short", "FaultEnded short", "FaultBegan gone", "FaultEnded gone", "FaultBegan stop", "FaultEnded stop"}
	for _, how := range []string{"New", "Start", "a restart"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clock := &stalling{on: how == "New"}
				events := make(chan string, 1<<16)
				tw, err := newTwin(p, m, Options{Scenario: s, CPUState: true, WaitForStart: how != "New", Limits: Limits{Events: 1 << 16},
					Events: func(e Event) { events <- strings.TrimSpace(e.Kind.String() + " " + e.Fault) }}, clock.now)
				if err != nil {
					t.Fatal(err)
				}
				want := slices.Clone(want)
				if how != "New" { // a scenario has no other project
					want = append(want, "FaultBegan project")
					if err := tw.SetFault(Fault{Name: "project", Kind: FaultProject, From: 2 * time.Millisecond, Project: p, Manifest: m}); err != nil {
						t.Fatal(err)
					}
				}
				clock.set(how != "a restart")
				if how != "New" {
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
					if e == "SimulatedRestart" && how == "a restart" { // the one of the test
						got, how = nil, ""
						want = want[1:] // the first one was there, and goes on
						continue
					}
					if got = append(got, e); e == "FaultBegan power" {
						break
					}
				}
				if len(got) == 0 || got[len(got)-1] != "FaultBegan power" {
					t.Errorf("the restart is lost: %q", got)
				}
				for _, e := range want {
					if !slices.Contains(got, e) {
						t.Errorf("no %q in %q", e, got)
					}
				}
			})
		})
	}
}
