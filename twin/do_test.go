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

	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
)

// theirs is an error, or a panic value, whose methods do something. It counts the calls.
type theirs struct {
	calls *atomic.Int32
	do    func() string
}

func (e theirs) text() string { e.calls.Add(1); return e.do() }

func (e theirs) Error() string                { return e.text() }
func (e theirs) String() string               { return e.text() }
func (e theirs) GoString() string             { return e.text() }
func (e theirs) Format(s fmt.State, _ rune)   { _, _ = fmt.Fprint(s, e.text()) }
func (e theirs) MarshalJSON() ([]byte, error) { return []byte(e.text()), nil }
func (e theirs) MarshalText() ([]byte, error) { return []byte(e.text()), nil }
func (e theirs) Is(error) bool                { e.text(); return false }
func (e theirs) As(any) bool                  { e.text(); return false }
func (e theirs) Unwrap() error                { e.text(); return nil }

// within fails the test when fn does not return: a lock that is held for good ends no other
// way.
func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s does not return", what)
	}
}

// An error of the program can call the twin, wait, or panic in its methods. The twin calls
// none of them, in both kinds of time, whether a Get failed before or not. Whoever asks for
// the text gets it.
func TestErrorsOfTheProgram(t *testing.T) {
	for _, simulated := range []bool{true, false} {
		for _, way := range []string{"an error", "after Get", "a panic", "a panic after Get"} {
			for _, bad := range []bool{false, true} {
				t.Run(fmt.Sprintf("simulated %v, %s, panics %v", simulated, way, bad), func(t *testing.T) {
					var calls atomic.Int32
					var tw *twin.Twin
					var k *twin.Task
					var got atomic.Pointer[twin.Event]
					err := theirs{&calls, func() string {
						if bad {
							panic("in Error")
						}
						_ = tw.Advance(context.Background(), 0)
						_ = tw.Do(context.Background(), func(*twin.Step) error { return nil })
						k.Stop()
						k.Stats()
						ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
						defer cancel()
						if err := tw.Close(ctx); err != nil {
							t.Error(err)
						}
						return "it was at " + tw.Now().Truncate(time.Hour).String()
					}}
					fn := func(s *twin.Step) error {
						if strings.HasSuffix(way, "after Get") {
							twin.Get[int16](s, "D.nope")
						}
						if strings.HasPrefix(way, "a panic") {
							panic(err)
						}
						return err
					}
					tw = must(t, read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{Simulated: simulated, Events: func(e twin.Event) { got.Store(&e) }})
					var all []error
					within(t, "a step", func() {
						var err error
						if k, err = tw.Every("a", time.Hour, fn); err != nil {
							t.Error(err)
						}
						if simulated {
							all = append(all, tw.Advance(t.Context(), 0))
						}
						for k.Stats().Err == nil {
							runtime.Gosched()
						}
						all = append(all, k.Stats().Err, tw.Do(t.Context(), fn))
						if err := tw.Flush(t.Context()); err != nil {
							t.Error(err)
						}
						all = append(all, got.Load().Err)
					})
					if n := calls.Load(); n != 0 {
						t.Fatalf("the twin called %d methods", n)
					}
					for i, one := range all {
						within(t, "the text of an error", func() {
							text := fmt.Sprintf("%v", one)
							want := map[bool]string{false: "it was at 0s", true: "in Error"}[bad]
							if strings.HasPrefix(way, "a panic") {
								want = "panic value of type twin_test.theirs"
								if !errors.Is(one, twin.ErrPanic) {
									t.Errorf("%d: %s", i, text)
								}
							}
							if simulated && i == 0 {
								if !strings.HasPrefix(text, `task "a" at 0s: `) {
									t.Errorf("%d: %s", i, text)
								}
							}
							if strings.HasSuffix(way, "after Get") {
								if !errors.Is(one, twin.ErrValue) || !strings.Contains(text, "; then: ") {
									t.Errorf("%d: %s", i, text)
								}
							}
							var same theirs
							if !strings.Contains(text, want) || !strings.HasPrefix(way, "a panic") && (!errors.As(one, &same) || same.calls != &calls) {
								t.Errorf("%d: %s, want %s", i, text, want)
							}
						})
					}
					within(t, "Close", func() { shut(t, tw) })
				})
			}
		}
	}
}

// Do is a step without a task: whole or nothing, and its error is that of the function.
func TestDo(t *testing.T) {
	p, m := read(t, db("D", "a : Int; b : Int;")), numbered(project.FamilyS71500, "D")
	broken := errors.New("broken")
	for _, simulated := range []bool{true, false} {
		got := &events{}
		tw := must(t, p, m, twin.Options{Simulated: simulated, Events: got.add, Limits: twin.Limits{Tasks: 1}})
		if simulated {
			advance(t, tw, time.Second)
		}
		for i := range 5 { // as many as are wanted, one after another
			before := tw.Now()
			if err := tw.Do(t.Context(), func(s *twin.Step) error {
				if s.Count() != 0 || s.Time() < before || s.Time() > tw.Now() || s.Context().Err() != nil {
					t.Errorf("step %d at %s", s.Count(), s.Time())
				}
				twin.Set(s, "D.a", twin.Get[int16](s, "D.a")+1)
				twin.Set(s, "D.b", int16(i))
				return nil
			}); err != nil {
				t.Error(err)
			}
		}
		if _, err := tw.Every("one", time.Hour, func(*twin.Step) error { return nil }); err != nil {
			t.Errorf("Do is not one of the tasks: %v", err)
		}
		want := []byte{0, 5, 0, 4}
		if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, want) {
			t.Errorf("% x", b)
		}
		for name, tc := range map[string]struct {
			fn   func(*twin.Step) error
			want error
		}{
			"an error":      {func(*twin.Step) error { return broken }, broken},
			"a panic":       {func(*twin.Step) error { panic("x") }, twin.ErrPanic},
			"Goexit":        {func(*twin.Step) error { runtime.Goexit(); return nil }, twin.ErrPanic},
			"no such value": {func(s *twin.Step) error { twin.Get[int16](s, "D.c"); return nil }, twin.ErrValue},
			"Do in it":      {func(*twin.Step) error { return tw.Do(context.Background(), func(*twin.Step) error { return nil }) }, twin.ErrBusy},
			"Flush in it":   {func(*twin.Step) error { return tw.Flush(context.Background()) }, twin.ErrBusy},
			"no function":   {nil, twin.ErrTask},
		} {
			fn := tc.fn
			if fn != nil {
				fn = func(s *twin.Step) error { twin.Set(s, "D.a", int16(-1)); return tc.fn(s) }
			}
			err := tw.Do(t.Context(), fn)
			if !errors.Is(err, tc.want) || tc.want == broken && err != broken { //nolint:errorlint // the same one
				t.Errorf("%s: %v", name, err)
			}
			if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, want) {
				t.Errorf("%s: % x", name, b)
			}
		}
		if err := tw.Flush(t.Context()); err != nil || len(got.all) != 0 || tw.AbandonedCallbacks() != 0 {
			t.Errorf("%v, %s", err, got)
		}
		shut(t, tw)
		if err := tw.Do(t.Context(), func(*twin.Step) error { t.Error("a step after Close"); return nil }); !errors.Is(err, twin.ErrClosed) {
			t.Error(err)
		}
	}
}

// In simulated time Do does not move the clock, and does not run what is due.
func TestDoInSimulatedTime(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{Limits: twin.Limits{Steps: 2}}, "D")
	var got []string
	add := func(name string) {
		if _, err := tw.Every(name, time.Second, func(s *twin.Step) error {
			got = append(got, fmt.Sprintf("%s %s", s.Time(), name))
			if err := tw.Do(context.Background(), func(*twin.Step) error { return nil }); !errors.Is(err, twin.ErrBusy) {
				t.Errorf("Do in a step: %v", err)
			}
			elsewhere := make(chan error)
			go func() { elsewhere <- tw.Do(context.Background(), func(*twin.Step) error { return nil }) }()
			if err := <-elsewhere; !errors.Is(err, twin.ErrBusy) {
				t.Errorf("Do while Advance runs: %v", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	do := func() {
		if err := tw.Do(t.Context(), func(s *twin.Step) error {
			got = append(got, s.Time().String()+" do")
			if err := tw.Advance(context.Background(), 0); !errors.Is(err, twin.ErrBusy) {
				t.Errorf("Advance while Do runs: %v", err)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
	add("a")
	do()
	advance(t, tw, 0)
	do()
	advance(t, tw, time.Second)
	add("b")
	do()
	advance(t, tw, 0)
	if want := []string{"0s do", "0s a", "0s do", "1s a", "1s do", "1s b"}; !slices.Equal(got, want) || tw.Now() != time.Second {
		t.Errorf("%q at %s", got, tw.Now())
	}
}

// The context of Do bounds it, before it begins and while it runs. Functions that do not
// return are bounded too.
func TestDoContext(t *testing.T) {
	for _, simulated := range []bool{true, false} {
		tw := must(t, read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{Simulated: simulated, Limits: twin.Limits{Tasks: 2}})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := tw.Do(ctx, func(*twin.Step) error { t.Error("it runs"); return nil }); !errors.Is(err, twin.ErrBudget) || !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		release := make(chan struct{})
		for i := range 2 {
			ctx, cancel := context.WithCancel(t.Context())
			if err := tw.Do(ctx, func(s *twin.Step) error {
				twin.Set(s, "D.a", int16(1))
				cancel()
				<-s.Context().Done()
				<-release
				return nil
			}); !errors.Is(err, twin.ErrBudget) || !errors.Is(err, context.Canceled) || tw.AbandonedCallbacks() != i+1 {
				t.Errorf("%v, %d", err, tw.AbandonedCallbacks())
			}
		}
		if err := tw.Do(t.Context(), func(*twin.Step) error { return nil }); !errors.Is(err, twin.ErrLimit) || !strings.Contains(err.Error(), "Limits.Tasks") {
			t.Error(err)
		}
		for i, want := range []error{nil, nil, twin.ErrLimit} { // tasks are counted apart
			if _, err := tw.Every(fmt.Sprint(i), time.Hour, func(*twin.Step) error { return nil }); !errors.Is(err, want) {
				t.Errorf("task %d: %v", i, err)
			}
		}
		ended, cancel := context.WithCancel(t.Context())
		cancel()
		if err := tw.Close(ended); !errors.Is(err, twin.ErrStillRunning) || !strings.Contains(err.Error(), "a function of Do and a function of Do") {
			t.Error(err)
		}
		close(release)
		shut(t, tw)
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 0}) || tw.AbandonedCallbacks() != 0 {
			t.Errorf("% x, %d", b, tw.AbandonedCallbacks())
		}
	}
}

// In real time Do waits for the step that runs, is before what is due later, and has the
// budget of a step.
func TestDoInRealTime(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw, err := twin.New(p, m, twin.Options{Budget: 5 * time.Second, Events: got.add, Limits: twin.Limits{Tasks: 2}})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		var mu sync.Mutex
		var order []string
		note := func(name string) {
			mu.Lock()
			defer mu.Unlock()
			order = append(order, fmt.Sprintf("%s %s", time.Since(start), name))
		}
		noted := func() []string { // since the last call
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			all := order
			order = nil
			return all
		}
		if _, err := tw.Every("slow", 10*time.Second, func(*twin.Step) error { note("slow"); time.Sleep(3 * time.Second); return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Every("other", 2*time.Second, func(*twin.Step) error { note("other"); return nil }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		// It is due at 1 s, and runs at 3 s, before the task that is due at 2 s.
		if err := tw.Do(t.Context(), func(s *twin.Step) error { note("do of " + s.Time().String()); return nil }); err != nil {
			t.Error(err)
		}
		if got := noted(); !slices.Equal(got, []string{"0s slow", "3s other", "3s do of 1s"}) {
			t.Errorf("%q", got)
		}
		// Nobody waits for its place any more.
		time.Sleep(7500 * time.Millisecond) // 10.5 s: the slow one runs
		for i := range 4 {                  // more than Limits.Tasks: nothing is left of it
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			if err := tw.Do(ctx, func(*twin.Step) error { t.Error("it runs"); return nil }); !errors.Is(err, twin.ErrBudget) || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 10500*time.Millisecond+time.Duration(i+1)*250*time.Millisecond {
				t.Errorf("%v at %s", err, time.Since(start))
			}
			cancel()
		}
		time.Sleep(5 * time.Second)
		// Over its budget, and then the others go on.
		release := make(chan struct{})
		if err := tw.Do(t.Context(), func(*twin.Step) error { <-release; return nil }); !errors.Is(err, twin.ErrBudget) || time.Since(start) != 21500*time.Millisecond {
			t.Errorf("%v at %s", err, time.Since(start))
		}
		close(release)
		noted()
		time.Sleep(5 * time.Second) // the slow one is late, and has its step until 24.5 s
		if got := noted(); !slices.Equal(got, []string{"24.5s other", "26s other"}) {
			t.Errorf("%q", got)
		}
		if err := tw.Close(t.Context()); err != nil {
			t.Error(err)
		}
		for _, e := range got.all {
			if e.Kind == twin.TaskFailed {
				t.Errorf("Do makes no event: %+v", e)
			}
		}
	})
}

// Close ends a function of Do that runs, one that waits for its turn, and one that calls
// Close itself.
func TestDoAndClose(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		tw, err := twin.New(p, m, twin.Options{})
		if err != nil {
			t.Fatal(err)
		}
		results := make(chan error, 2)
		go func() {
			results <- tw.Do(context.Background(), func(s *twin.Step) error {
				twin.Set(s, "D.a", int16(1))
				<-s.Context().Done()
				return nil
			})
		}()
		synctest.Wait()
		go func() {
			results <- tw.Do(context.Background(), func(*twin.Step) error { t.Error("it runs"); return nil })
		}()
		synctest.Wait()
		if err := tw.Close(context.Background()); err != nil {
			t.Error(err)
		}
		for range 2 {
			if err := <-results; !errors.Is(err, twin.ErrClosed) {
				t.Error(err)
			}
		}
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 0}) {
			t.Errorf("% x", b)
		}
	})
	for _, simulated := range []bool{true, false} {
		tw := must(t, p, m, twin.Options{Simulated: simulated})
		if err := tw.Do(t.Context(), func(s *twin.Step) error {
			twin.Set(s, "D.a", int16(1))
			return tw.Close(context.Background())
		}); !errors.Is(err, twin.ErrClosed) {
			t.Error(err)
		}
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 0}) {
			t.Errorf("% x", b)
		}
	}
}

// Options.Events may move the clock and call Do. A step in it that calls Flush would wait
// for the one that waits for it, so that is refused, always.
func TestFlushFromAStep(t *testing.T) {
	for _, call := range []string{"Advance", "Do"} {
		var tw *twin.Twin
		free := make(chan struct{}) // the first Advance is over, and does not take the step of the second one
		tw, _ = moved(t, db("D", "a : Int;"), twin.Options{Events: func(e twin.Event) {
			if e.Number > 1 {
				return
			}
			<-free
			flush := func(*twin.Step) error { return tw.Flush(context.Background()) }
			var err error
			if call == "Do" {
				err = tw.Do(context.Background(), flush)
			} else {
				if _, err := tw.Every("flushes", time.Hour, flush); err != nil {
					t.Error(err)
				}
				err = tw.Advance(context.Background(), 0)
			}
			if !errors.Is(err, twin.ErrBusy) {
				t.Errorf("%s: %v", call, err)
			}
		}}, "D")
		if err := once(t, tw, func(*twin.Step) error { return tw.Flush(context.Background()) }); !errors.Is(err, twin.ErrBusy) {
			t.Errorf("with no event: %v", err)
		}
		close(free)
		within(t, "Flush", func() {
			if err := tw.Flush(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
}
