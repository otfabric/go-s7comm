// SPDX-License-Identifier: MIT

package twin_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
	"github.com/otfabric/go-s7comm/wire"
)

// failing makes a task fail in each step and starts it again, so there is one event for
// each period.
func failing(t *testing.T, tw *twin.Twin, period time.Duration) {
	t.Helper()
	k, err := tw.Every("fails", period, func(s *twin.Step) error { return fmt.Errorf("failure %d", s.Count()) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Every("mends", period, func(*twin.Step) error { return k.Start() }); err != nil {
		t.Fatal(err)
	}
}

// The function for events can be slow, panic, end its goroutine or never return: the clock
// moves on. What waits is bounded, and what is dropped is counted and leaves a gap in the
// numbers.
func TestSlowEvents(t *testing.T) {
	entered, release := make(chan struct{}, 100), make(chan struct{})
	var got []uint64
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{Limits: twin.Limits{Events: 3}, Events: func(e twin.Event) {
		entered <- struct{}{}
		<-release
		got = append(got, e.Number)
	}}, "D")
	failing(t, tw, time.Second)
	if err := tw.Advance(t.Context(), 0); err == nil {
		t.Error("no failure")
	}
	<-entered // it has the first one, and none waits
	_ = tw.Advance(t.Context(), 3*time.Second)
	if n := tw.EventsDropped(); n != 0 {
		t.Errorf("%d dropped at the limit", n)
	}
	_ = tw.Advance(t.Context(), 2*time.Second)
	if n := tw.EventsDropped(); n != 2 {
		t.Errorf("%d dropped", n)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := tw.Flush(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Flush of a function that hangs: %v", err)
	}
	if err := tw.Close(ctx); !errors.Is(err, twin.ErrStillRunning) || !strings.Contains(err.Error(), "Options.Events") || tw.AbandonedCallbacks() != 1 {
		t.Errorf("%v, %d", err, tw.AbandonedCallbacks())
	}
	close(release)
	if err := tw.Flush(t.Context()); err != nil {
		t.Error(err)
	}
	// The last failure of a task is there, and of its others the one that waited last is not.
	if !slices.Equal(got, []uint64{1, 2, 3, 6}) {
		t.Errorf("events %d", got)
	}
	shut(t, tw)
	if tw.AbandonedCallbacks() != 0 {
		t.Error("something is left")
	}
}

// A program that has to end when a task failed hears of it, however many events came before it
// and however slow it is. What waits stays bounded: one failure for each task over the limit.
func TestTaskFailedIsNeverDropped(t *testing.T) {
	entered, release := make(chan struct{}, 100), make(chan struct{})
	var got []string
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{CPUState: true, Limits: twin.Limits{Events: 2}, Events: func(e twin.Event) {
		entered <- struct{}{}
		<-release
		got = append(got, strings.TrimSpace(fmt.Sprintf("%d %s %s", e.Number, e.Kind, e.Task)))
	}}, "D")
	<-entered                                                                                       // it has that of CPUState
	for _, s := range []model.CPUState{model.CPUStateStop, model.CPUStateRun, model.CPUStateStop} { // 2 to 4, and the last one is too much
		if err := tw.SetCPUState(s); err != nil {
			t.Fatal(err)
		}
	}
	tasks := map[string]*twin.Task{}
	for _, name := range []string{"one", "two"} { // 5 and 6
		tasks[name] = every(t, tw, name, time.Hour, func(*twin.Step) error { return errors.New("no") })
	}
	if err := tw.Advance(t.Context(), 0); err == nil {
		t.Error("no failure")
	}
	if n := tw.EventsDropped(); n != 1 {
		t.Errorf("%d dropped", n)
	}
	for range 100 { // 7 to 106, each in the place of the one before it
		if err := tasks["one"].Start(); err != nil {
			t.Fatal(err)
		}
		_ = tw.Advance(t.Context(), time.Hour)
	}
	if n := tw.EventsDropped(); n != 101 {
		t.Errorf("%d dropped", n)
	}
	if err := tw.SetCPUState(model.CPUStateRun); err != nil { // 107 has no place
		t.Fatal(err)
	}
	flushed := make(chan error, 1)
	go func() { flushed <- tw.Flush(context.Background()) }()
	close(release)
	if err := <-flushed; err != nil {
		t.Error(err)
	}
	if want := []string{"1 BehaviourAssumed", "2 CPUStateChanged", "3 CPUStateChanged", "6 TaskFailed two", "106 TaskFailed one"}; !slices.Equal(got, want) || tw.EventsDropped() != 107-5 {
		t.Errorf("%q, %d dropped, want %q", got, tw.EventsDropped(), want)
	}
	shut(t, tw)
}

func TestEventsThatEndBadly(t *testing.T) {
	var got []uint64
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{Events: func(e twin.Event) {
		got = append(got, e.Number)
		if e.Number%3 == 0 {
			runtime.Goexit()
		}
		if e.Number%3 == 1 {
			panic("in the program")
		}
	}}, "D")
	failing(t, tw, time.Second)
	for range 10 {
		_ = tw.Advance(t.Context(), time.Second)
		if err := tw.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if want := []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}; !slices.Equal(got, want) || tw.EventsDropped() != 0 {
		t.Errorf("events %d, %d dropped", got, tw.EventsDropped())
	}
}

func TestEventKind(t *testing.T) {
	for k, want := range map[twin.EventKind]string{twin.BehaviourAssumed: "BehaviourAssumed", twin.TaskFailed: "TaskFailed", twin.StepsMissed: "StepsMissed", twin.FaultBegan: "FaultBegan", twin.FaultHappened: "FaultHappened",
		twin.FaultEnded: "FaultEnded", twin.SimulatedRestart: "SimulatedRestart", twin.ProjectChanged: "ProjectChanged", twin.NamesMissing: "NamesMissing", twin.CPUStateChanged: "CPUStateChanged",
		0: "EventKind(0)", -1: "EventKind(-1)"} {
		if k.String() != want {
			t.Errorf("%s, want %s", k, want)
		}
	}
}

// Options.Events can call every method. What would wait for itself says so.
func TestEventsCallTheTwin(t *testing.T) {
	var tw *twin.Twin
	calls, advanced := make(chan error, 10), make(chan struct{})
	tw, _ = moved(t, db("D", "a : Int;"), twin.Options{Events: func(e twin.Event) {
		if e.Number > 1 {
			return
		}
		<-advanced // Advance does not wait for this function
		_, err := tw.Every("of an event", time.Second, func(*twin.Step) error { return nil })
		calls <- err
		calls <- tw.Advance(context.Background(), time.Second)
		calls <- tw.Flush(context.Background())
		tw.Now()
		tw.EventsDropped()
		tw.AbandonedCallbacks()
		calls <- tw.Close(context.Background())
		calls <- tw.Flush(context.Background())
	}}, "D")
	failing(t, tw, time.Hour)
	if err := tw.Advance(t.Context(), 0); err == nil {
		t.Error("no failure")
	}
	close(advanced)
	for i, want := range []error{nil, nil, twin.ErrBusy, nil, twin.ErrBusy} {
		if err := <-calls; !errors.Is(err, want) {
			t.Errorf("call %d: %v", i, err)
		}
	}
	shut(t, tw)
}

// One call moves the clock. Another one, also from a step, comes back at once.
func TestAdvanceIsBusy(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	inside, release := make(chan struct{}), make(chan struct{})
	if _, err := tw.Every("a", time.Second, func(*twin.Step) error {
		if err := tw.Advance(context.Background(), 0); !errors.Is(err, twin.ErrBusy) {
			t.Errorf("from a step: %v", err)
		}
		inside <- struct{}{}
		<-release
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- tw.Advance(context.Background(), 0) }()
	<-inside
	if err := tw.Advance(t.Context(), 0); !errors.Is(err, twin.ErrBusy) {
		t.Error(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Error(err)
	}
	advance(t, tw, 0)
}

// The context of Advance is the only bound of a step in simulated time.
func TestAdvanceContext(t *testing.T) {
	tw, got := moved(t, db("D", "a : Int;"), twin.Options{Budget: 1}, "D")
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})
	k, err := tw.Every("hangs", time.Second, func(s *twin.Step) error {
		twin.Set(s, "D.a", int16(s.Count()+1))
		if s.Count() == 1 {
			cancel()
			<-release
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = tw.Advance(ctx, 10*time.Second)
	if !errors.Is(err, twin.ErrBudget) || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "hangs") || tw.Now() != time.Second {
		t.Errorf("%v at %s", err, tw.Now())
	}
	if err := tw.Advance(ctx, time.Second); !errors.Is(err, context.Canceled) || errors.Is(err, twin.ErrBudget) || tw.Now() != time.Second {
		t.Errorf("%v at %s", err, tw.Now())
	}
	// Without the task the clock goes on, also while its function runs.
	advance(t, tw, 9*time.Second)
	if s := k.Stats(); s.Steps != 2 || s.Running || !errors.Is(k.Start(), twin.ErrStillRunning) {
		t.Errorf("%+v", s)
	}
	close(release)
	for tw.AbandonedCallbacks() > 0 {
		runtime.Gosched()
	}
	if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 1}) {
		t.Errorf("% x", b)
	}
	if err := k.Start(); err != nil {
		t.Error(err)
	}
	advance(t, tw, 0)
	if s := k.Stats(); s.Steps != 3 || !s.Running {
		t.Errorf("%+v", s)
	}
	if err := tw.Flush(t.Context()); err != nil || len(got.all) != 1 || got.all[0].Time != time.Second {
		t.Errorf("%s, %v", got, err)
	}
}

// A move of the clock is refused before it begins when it has too many steps, and ends when
// steps make them more.
func TestStepsOfOneMove(t *testing.T) {
	s, err := twin.ParseScenario([]byte(`{"version": 1, "cycle": "1s", "signals": [
		{"symbol": "D.a", "form": "constant", "value": 1}, {"symbol": "D.b", "form": "constant", "value": 1}, {"symbol": "D.c", "form": "constant", "value": 1}]}`), twin.ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	tw, _ := moved(t, db("D", "a : Int; b : Int; c : Int;"), twin.Options{Scenario: s, Limits: twin.Limits{Steps: 10}}, "D")
	n := 0
	k, err := tw.Every("a", 2*time.Second, func(*twin.Step) error { n++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	// Three signals in each second from 0 on, and a step in each second one: 0 to 2 s are 11.
	if err := tw.Advance(t.Context(), 2*time.Second); !errors.Is(err, twin.ErrLimit) || !strings.Contains(err.Error(), "Limits.Steps") || tw.Now() != 0 || n != 0 {
		t.Errorf("%v, at %s after %d steps", err, tw.Now(), n)
	}
	advance(t, tw, 2*time.Second-1) // 7
	advance(t, tw, 2*time.Second)   // 7, of the seconds 2 and 3
	if n != 2 || tw.Now() != 4*time.Second-1 {
		t.Errorf("%d steps at %s", n, tw.Now())
	}
	k.Stop()
	if err := tw.Advance(t.Context(), 1<<62); !errors.Is(err, twin.ErrLimit) {
		t.Error(err)
	}

	// A task that is stopped, or that is due later, is not among them.
	tw, _ = moved(t, db("D", "a : Int;"), twin.Options{Limits: twin.Limits{Steps: 4}}, "D")
	for name, period := range map[string]time.Duration{"stopped": time.Millisecond, "later": time.Hour, "now": time.Second} {
		k, err := tw.Every(name, period, func(*twin.Step) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if name == "stopped" {
			k.Stop()
		}
	}
	advance(t, tw, 0)
	advance(t, tw, 4*time.Second)

	// A step that adds tasks makes more steps than there were.
	tw, _ = moved(t, db("D", "a : Int;"), twin.Options{Limits: twin.Limits{Steps: 100}}, "D")
	nothing := func(*twin.Step) error { return nil }
	if _, err := tw.Every("adds", time.Second, func(s *twin.Step) error {
		_, err := tw.Every(fmt.Sprint(s.Count()), time.Millisecond, nothing)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Advance(t.Context(), 5*time.Second); !errors.Is(err, twin.ErrLimit) || tw.Now() != 98*time.Millisecond {
		t.Errorf("%v at %s", err, tw.Now())
	}

	// The clock has an end.
	tw, _ = moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	century := 100 * 365 * 24 * time.Hour
	advance(t, tw, century)
	if err := tw.Advance(t.Context(), 1); !errors.Is(err, twin.ErrLimit) || tw.Now() != century {
		t.Errorf("%v at %s", err, tw.Now())
	}
	advance(t, tw, 0)
}

// Many steps that fail are not many errors.
func TestManyFailures(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	failing(t, tw, time.Second)
	err := tw.Advance(t.Context(), 19*time.Second)
	if err == nil || !strings.HasSuffix(err.Error(), "failure 19") || strings.Contains(err.Error(), "more steps") {
		t.Errorf("%v", err)
	}
	if err = tw.Advance(t.Context(), 25*time.Second); err == nil || !strings.Contains(err.Error(), "failure 39") || strings.Contains(err.Error(), "failure 40") || !strings.HasSuffix(err.Error(), "5 more steps failed") {
		t.Errorf("%v", err)
	}
}

// Close with steps that end with their context, that end late, and that never do before it
// returns: nothing of them is applied, the error names them, and it can be called again.
func TestCloseWithSteps(t *testing.T) {
	p, m := read(t, db("D", "a : Int; b : Int;")), numbered(project.FamilyS71500, "D")
	for _, simulated := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			got := &events{}
			tw, err := twin.New(p, m, twin.Options{Simulated: simulated, Events: got.add, Budget: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			release := make(chan struct{})
			add := func(name string, fn func(*twin.Step) error) {
				if _, err := tw.Every(name, time.Hour, fn); err != nil {
					t.Fatal(err)
				}
			}
			move := func(want error) {
				if simulated {
					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					defer cancel()
					if err := tw.Advance(ctx, 0); !errors.Is(err, want) {
						t.Errorf("%v, want %v", err, want)
					}
				} else {
					time.Sleep(time.Second)
				}
				synctest.Wait()
			}
			add("over its budget", func(s *twin.Step) error {
				twin.Set(s, "D.a", int16(1))
				<-release
				twin.Set(s, "D.b", int16(1))
				return nil
			})
			move(twin.ErrBudget)
			before := len(got.all)
			add("ends", func(s *twin.Step) error {
				twin.Set(s, "D.a", int16(1))
				<-s.Context().Done()
				return errors.New("late")
			})
			add("never", func(*twin.Step) error { t.Error("a step after Close"); return nil })
			moving := make(chan struct{})
			go func() { defer close(moving); move(twin.ErrClosed) }()
			synctest.Wait()

			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			start := time.Now()
			err = tw.Close(ctx)
			if !errors.Is(err, twin.ErrStillRunning) || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), `the step of task "over its budget"`) || strings.Contains(err.Error(), `"ends"`) || time.Since(start) != 2*time.Second {
				t.Errorf("%v after %s", err, time.Since(start))
			}
			if tw.AbandonedCallbacks() != 1 {
				t.Errorf("%d abandoned", tw.AbandonedCallbacks())
			}
			<-moving
			close(release)
			if err := errors.Join(tw.Close(t.Context()), tw.Close(t.Context())); err != nil {
				t.Error(err)
			}
			if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, make([]byte, 4)) || len(got.all) != before || tw.AbandonedCallbacks() != 0 {
				t.Errorf("% x, %d events after Close, %d abandoned", b, len(got.all)-before, tw.AbandonedCallbacks())
			}
		})
	}
}

// A step that calls Close does not wait for itself, and two that do not wait for each other.
// What it sets is not applied. Somebody else who calls Close waits for them.
func TestCloseFromAStep(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	for _, simulated := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			tw, err := twin.New(p, m, twin.Options{Simulated: simulated, Budget: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			closed := make(chan error, 3)
			ends := func(s *twin.Step) error {
				twin.Set(s, "D.a", int16(1))
				if s.Count() == 0 { // the first one is over its budget by then
					time.Sleep(1500 * time.Millisecond)
				}
				closed <- tw.Close(context.Background())
				time.Sleep(time.Second)
				return nil
			}
			for _, name := range []string{"a", "b"} {
				if _, err := tw.Every(name, time.Hour, ends); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if simulated {
					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					if err := tw.Advance(ctx, 0); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, twin.ErrClosed) {
						t.Error(err)
					}
					cancel()
				} else {
					time.Sleep(time.Second)
				}
			}
			start := time.Now()
			if err := tw.Close(context.Background()); err != nil {
				t.Error(err)
			}
			if took := time.Since(start); took < 500*time.Millisecond {
				t.Errorf("Close waited %s for the steps", took)
			}
			for range 2 {
				if err := <-closed; err != nil {
					t.Error(err)
				}
			}
			if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 0}) {
				t.Errorf("% x", b)
			}
		})
	}
}

// A step of one twin that closes another one waits for the steps of that one.
func TestCloseOfAnotherTwin(t *testing.T) {
	a, _ := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	b, _ := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	inside, release := make(chan struct{}), make(chan struct{})
	if _, err := b.Every("b", time.Hour, func(*twin.Step) error { close(inside); <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	moving := make(chan error)
	go func() { moving <- b.Advance(context.Background(), 0) }()
	<-inside
	if err := once(t, a, func(s *twin.Step) error {
		ctx, cancel := context.WithTimeout(s.Context(), 10*time.Millisecond)
		defer cancel()
		if err := b.Close(ctx); !errors.Is(err, twin.ErrStillRunning) {
			return fmt.Errorf("close: %w", err)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	if err := <-moving; !errors.Is(err, twin.ErrClosed) {
		t.Error(err)
	}
	close(release)
}

// Close names at most some of the steps.
func TestCloseNamesSome(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	release := make(chan struct{})
	for i := range 25 {
		ctx, cancel := context.WithCancel(t.Context())
		if _, err := tw.Every(fmt.Sprintf("%d%s", i, strings.Repeat("n", 1000)), time.Hour, func(*twin.Step) error { cancel(); <-release; return nil }); err != nil {
			t.Fatal(err)
		}
		if err := tw.Advance(ctx, 0); !errors.Is(err, twin.ErrBudget) {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := tw.Close(ctx); err == nil || !strings.Contains(err.Error(), "and 5 other steps") || len(err.Error()) > 3000 {
		t.Errorf("%v", err)
	}
	close(release)
}

// Close with a context that has ended still ends a twin with nothing of the program in it.
func TestCloseWithoutTime(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for i := range 200 {
		tw, err := twin.New(read(t, db("D", "a : Int;")), nil, twin.Options{Simulated: i%2 == 0, Areas: twin.AreaSizes{Markers: 1}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Every("a", time.Millisecond, func(*twin.Step) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			advance(t, tw, 0)
		}
		if err := tw.Close(ctx); err != nil && (i%2 == 0 || !errors.Is(err, twin.ErrStillRunning)) {
			t.Fatal(err)
		}
		shut(t, tw)
	}
}

// Clients, steps, tasks that start and stop, and the clock, all at once, with Close at any
// moment. No answer has a part of a step, nothing changes after Close, and TestMain sees
// what is left.
func TestCloseAtAnyMoment(t *testing.T) {
	const size = 100
	src := db("D", fmt.Sprintf("a : Array[1..%d] of Int; b : Int; f : Bool; g : Bool;", size))
	s, err := twin.ParseScenario([]byte(`{"version": 1, "cycle": "1ms", "signals": [{"symbol": "D.b", "form": "noise", "min": -5, "max": 5, "every": "1ms", "seed": 1}]}`), twin.ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		simulated := i%2 == 0
		var last atomic.Uint64
		var closed atomic.Bool
		tw := must(t, read(t, src), numbered(project.FamilyS7300, "D"), twin.Options{Simulated: simulated, Scenario: s, Budget: time.Minute, Events: func(e twin.Event) {
			if last.Swap(e.Number) >= e.Number {
				t.Error("events out of order")
			}
		}, Server: server.Config{CheckRead: func(server.Item) byte { return wire.RetCodeSuccess }}})
		c := dial(t, tw)
		var all sync.WaitGroup
		add := func(name string, fn func(*twin.Step) error) *twin.Task {
			k, err := tw.Every(name, time.Millisecond, fn)
			if err != nil {
				t.Fatal(err)
			}
			return k
		}
		add("whole", func(s *twin.Step) error {
			for j := range size {
				twin.Set(s, fmt.Sprintf("D.a[%d]", j+1), int16(s.Count()))
			}
			return nil
		})
		bad := add("fails", func(s *twin.Step) error {
			if s.Count()%2 == 0 {
				runtime.Goexit()
			}
			return errors.New("as it should")
		})
		stops := add("stops", func(s *twin.Step) error { twin.Set(s, "D.f", !twin.Get[bool](s, "D.f")); return nil })
		if i%3 == 0 {
			add("closes", func(s *twin.Step) error {
				if s.Count() == uint64(i) {
					return tw.Close(context.Background())
				}
				return nil
			})
		}
		loop := func(fn func()) {
			all.Go(func() {
				for !closed.Load() {
					fn()
					runtime.Gosched() // on one processor the others have their turn
				}
			})
		}
		if simulated {
			loop(func() { _ = tw.Advance(context.Background(), 3*time.Millisecond) })
			loop(func() { _ = tw.Advance(context.Background(), time.Millisecond) })
		}
		loop(func() { _ = bad.Start(); stops.Stop(); _ = stops.Start(); stops.Stats(); tw.Now() })
		loop(func() {
			r, err := c.ReadDB(context.Background(), 1, 0, 2*size)
			if err == nil && r.Err() == nil && !bytes.Equal(r.Data, bytes.Repeat(r.Data[:2], size)) {
				t.Errorf("a part of a step: % x", r.Data)
			}
			_ = c.WriteDB(context.Background(), 1, 2*size+2, []byte{0xFF})
		})
		time.Sleep(time.Duration(i) * 100 * time.Microsecond)
		for range 2 {
			all.Go(func() {
				if err := tw.Close(context.Background()); err != nil {
					t.Error(err)
				}
				before := memory(t, tw, server.AreaDB, 1, 2*size+3)
				number := last.Load()
				runtime.Gosched()
				if !bytes.Equal(memory(t, tw, server.AreaDB, 1, 2*size+3), before) || last.Load() != number {
					t.Error("something changed after Close")
				}
				closed.Store(true)
			})
		}
		all.Wait()
	}
}

// Flush waits for the events that there were when it was called, and not for later ones.
func TestFlushWaitsForItsEvents(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		tw, err := twin.New(p, m, twin.Options{Simulated: true, Events: func(twin.Event) { <-release }})
		if err != nil {
			t.Fatal(err)
		}
		failing(t, tw, time.Second)
		_ = tw.Advance(t.Context(), time.Second) // two events
		var flushed []time.Duration
		start := time.Now()
		go func() {
			if err := tw.Flush(t.Context()); err != nil {
				t.Error(err)
			}
			flushed = append(flushed, time.Since(start))
		}()
		synctest.Wait()
		_ = tw.Advance(t.Context(), 2*time.Second) // two more
		for range 4 {
			time.Sleep(time.Second)
			release <- struct{}{}
		}
		synctest.Wait()
		if len(flushed) != 1 || flushed[0] != 2*time.Second {
			t.Errorf("%s", flushed)
		}
		if err := errors.Join(tw.Flush(t.Context()), tw.Close(t.Context())); err != nil {
			t.Error(err)
		}
	})
}

// Flush does not wait for an event that came after it, also when the last one that it waits for
// was dropped or gave its place to a later failure. Otherwise a function of Options.Events that
// waits for the caller of Flush would wait for ever.
func TestFlushAfterADroppedEvent(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	for name, c := range map[string]struct {
		before, after []string // what happens before Flush and after it; the number 1 is that of New
		until         uint64   // the last event that Flush waits for
		want          []uint64
	}{
		"replaced by a failure":             {[]string{"one"}, []string{"one"}, 2, []uint64{1}},
		"replaced, and another one is left": {[]string{"one", "two"}, []string{"two"}, 3, []uint64{1, 2}},
		"replaced in front of another one":  {[]string{"one", "two"}, []string{"one"}, 3, []uint64{1, 3}},
		"dropped":                           {[]string{"state", "state"}, []string{"one"}, 3, []uint64{1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release, flushed := make(chan struct{}), make(chan struct{})
				var got []uint64 // that Options.Events returned from
				tw := must(t, p, m, twin.Options{Simulated: true, CPUState: true, Limits: twin.Limits{Events: 1}, Events: func(e twin.Event) {
					<-release
					if e.Number > c.until {
						<-flushed
					}
					got = append(got, e.Number)
				}})
				synctest.Wait()
				tasks, state := map[string]*twin.Task{}, model.CPUStateRun
				happen := func(what []string) {
					for _, w := range what {
						var err error
						switch k := tasks[w]; {
						case w == "state":
							state = model.CPUStateRun + model.CPUStateStop - state
							err = tw.SetCPUState(state)
						case k == nil:
							tasks[w] = every(t, tw, w, time.Hour, func(*twin.Step) error { return errors.New("no") })
						default:
							err = k.Start()
						}
						if err != nil {
							t.Fatal(err)
						}
						_ = tw.Advance(t.Context(), time.Hour)
					}
				}
				happen(c.before)
				done := make(chan error, 1)
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					defer cancel()
					done <- tw.Flush(ctx)
				}()
				synctest.Wait()
				happen(c.after)
				synctest.Wait()
				if len(done) > 0 {
					t.Error("Flush did not wait")
				}
				close(release)
				if err := <-done; err != nil {
					t.Error(err)
				}
				synctest.Wait()
				if !slices.Equal(got, c.want) {
					t.Errorf("Flush returned after %d, want %d", got, c.want)
				}
				close(flushed)
				shut(t, tw)
			})
		})
	}
}

// A failure takes the place of an earlier failure of its task, and of nothing else of it.
func TestAFailureReplacesOnlyAFailure(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var got []string
		tw := must(t, p, m, twin.Options{CPUState: true, Limits: twin.Limits{Events: 1}, Events: func(e twin.Event) {
			<-release
			got = append(got, fmt.Sprintf("%d %s", e.Number, e.Kind))
		}})
		late := false
		every(t, tw, "k", time.Second, func(*twin.Step) error {
			if late {
				return errors.New("no")
			}
			late = true
			time.Sleep(3500 * time.Millisecond)
			return nil
		})
		time.Sleep(time.Minute)
		close(release)
		if err := tw.Flush(t.Context()); err != nil {
			t.Error(err)
		}
		same(t, "events", got, []string{"1 BehaviourAssumed", "2 StepsMissed", "3 TaskFailed"})
		if n := tw.EventsDropped(); n != 0 {
			t.Errorf("%d dropped", n)
		}
		shut(t, tw)
	})
}

// A step that calls Close with a context that ends goes on, and is one that others wait for
// again. Its error names the others, and not the step itself.
func TestCloseFromAStepThatGoesOn(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		hangs := make(chan struct{})
		tw, err := twin.New(p, m, twin.Options{Simulated: true, Events: func(twin.Event) { <-hangs }})
		if err != nil {
			t.Fatal(err)
		}
		var first, second time.Duration
		start := time.Now()
		add := func(name string, fn func()) {
			t.Helper()
			if _, err := tw.Every(name, time.Hour, func(*twin.Step) error { fn(); return nil }); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := tw.Advance(ctx, 0); !errors.Is(err, twin.ErrBudget) {
				t.Error(err)
			}
		}
		add("one", func() {
			time.Sleep(3 * time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err := tw.Close(ctx) // from 3 s to 4 s
			if !errors.Is(err, twin.ErrStillRunning) || !strings.Contains(err.Error(), `"two"`) || strings.Contains(err.Error(), `"one"`) || !strings.Contains(err.Error(), "Options.Events") {
				t.Errorf("%v", err)
			}
			close(hangs)
			time.Sleep(3 * time.Second)
			first = time.Since(start) // 7 s
		})
		add("two", func() {
			time.Sleep(4 * time.Second)
			if err := tw.Close(context.Background()); err != nil { // from 5 s
				t.Error(err)
			}
			second = time.Since(start)
		})
		time.Sleep(time.Minute)
		synctest.Wait()
		if first != 7*time.Second || second < first {
			t.Errorf("one returned after %s, and the Close of two after %s", first, second)
		}
		if err := tw.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
}

// A step that was given up takes its goroutine with it, and the signals of a scenario leave
// the one that waits.
func TestGoroutinesAreNotLost(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{Scenario: signalOf(t, "1ms", "D.a", `"constant", "value": 1`)}, "D")
	var cancel context.CancelFunc
	var release chan struct{}
	k, err := tw.Every("hangs", time.Millisecond, func(*twin.Step) error { cancel(); <-release; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Every("other", time.Millisecond, func(*twin.Step) error { return nil }); err != nil {
		t.Fatal(err)
	}
	before := runtime.NumGoroutine()
	for range 100 {
		ctx, end := context.WithCancel(t.Context())
		cancel, release = end, make(chan struct{})
		if err := tw.Advance(ctx, time.Millisecond); !errors.Is(err, twin.ErrBudget) {
			t.Error(err)
		}
		end()
		advance(t, tw, time.Millisecond) // the other one has a goroutine that waits now
		close(release)
		for k.Start() != nil {
			runtime.Gosched()
		}
	}
	for i := 0; runtime.NumGoroutine() > before+5; i++ {
		if i > 1000 {
			t.Fatalf("%d goroutines, and there were %d", runtime.NumGoroutine(), before)
		}
		time.Sleep(time.Millisecond)
	}
}
