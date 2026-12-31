// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/server"
)

// A worker that has a step and the end of the twin at the same time takes the step, so that
// it is counted as returned, but does not call its function.
func TestWorkAtTheEnd(t *testing.T) {
	for range 100 { // select takes one of two at random
		tw := &Twin{closers: map[uint64]bool{}, self: goroutine}
		tw.ctx, tw.cancel = context.WithCancel(t.Context())
		k := &Task{t: tw, name: "a", on: true, period: MinPeriod, fn: func(*Step) error { t.Error("the function runs"); return nil }}
		tw.tasks = []*Task{k}
		w := &worker{steps: make(chan *Step, 1)}
		tw.waits, tw.active = w, 1
		s := tw.beginLocked(k)
		tw.closed = true
		tw.cancel()
		s.endLocked(nil)
		s.leaveLocked()
		tw.work(w)
		if tw.active != 0 || k.step != nil || s.err != nil || len(w.steps) != 0 {
			t.Fatalf("%+v", tw)
		}
	}
}

// After Close no request has a fault, and no event comes: the server can still ask for one
// while it ends.
func TestDecideAfterTheEnd(t *testing.T) {
	tw := &Twin{closed: true, limits: Limits{}.filled(), faults: []*fault{{Fault: Fault{Name: "f", Kind: FaultSilence}, phase: phaseIn, begun: true}}}
	var state any
	if f := tw.decide(server.FaultRequest{Operation: server.OperationRead, State: &state}); f.Kind != 0 || tw.observer.number != 0 || state != nil {
		t.Errorf("%+v, %d events", f, tw.observer.number)
	}
}

// The time of a step can be over in the moment in which it returns: then it has returned.
func TestGiveUpTooLate(t *testing.T) {
	tw := &Twin{}
	k := &Task{t: tw, name: "a", on: true}
	s := &Step{t: tw, task: k, cancel: func() {}, left: make(chan struct{})}
	s.endLocked(nil)
	s.leaveLocked()
	tw.giveUp(s, errors.New("too late"))
	if !k.on || k.stats.Err != nil || s.err != nil || tw.observer.number != 0 {
		t.Errorf("%+v", k)
	}
}

// The memory for a cycle of a scenario is used again, and does not grow.
func TestSignalsKeepOneList(t *testing.T) {
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if err := srv.RegisterDB(1, make([]byte, 2), server.AreaOptions{}); err != nil {
		t.Fatal(err)
	}
	f := form{value{key: key{area: server.AreaDB, db: 1, size: 2}}, func(time.Duration) []byte { return []byte{1, 2} }}
	tw := &Twin{srv: srv, has: &program{signals: []form{f, f}}}
	k := &Task{t: tw, name: "a", on: true}
	for range 3 {
		s := &Step{t: tw, task: k, has: tw.has, cancel: func() {}, left: make(chan struct{})}
		s.playSignals()
		if len(k.spans) != 2 || s.err != nil {
			t.Errorf("%d spans, %v", len(k.spans), s.err)
		}
	}
}

func TestNumberOf(t *testing.T) {
	for text, want := range map[string]uint64{
		"goroutine 7 [running]:\nmain": 7, "goroutine 18446744073709551615 [": math.MaxUint64, "goroutine 7": 7,
		"": 0, "goroutine": 0, "goroutine ": 0, "goroutine x [": 0, "goroutine -7 [": 0, "goroutine 0 [": 0, "goroutine 18446744073709551616 [": 0, "thread 7 [running]:": 0, "7 [running]:": 0,
	} {
		if got := numberOf([]byte(text)); got != want {
			t.Errorf("%q: %d, want %d", text, got, want)
		}
	}
	other := make(chan uint64)
	go func() { other <- goroutine() }()
	if a, b := goroutine(), <-other; a == 0 || b == 0 || a == b {
		t.Errorf("%d and %d", a, b)
	}
	if same(0, 0) || same(1, 2) || !same(3, 3) {
		t.Error("a number that is not known is that of nobody")
	}
}

// When goroutines have no number that can be read, a function that waits for itself does so
// until its context ends. Close does not say of one that runs that it has ended.
func TestWithoutGoroutineNumbers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv, err := server.New(server.Config{})
		if err != nil {
			t.Fatal(err)
		}
		tw := &Twin{srv: srv, limits: Limits{}.filled(), budget: time.Hour, began: time.Now(), wake: make(chan struct{}, 1), turn: make(chan struct{}, 1), closers: map[uint64]bool{}, self: func() uint64 { return 0 }}
		events := make(chan error, 1)
		tw.observer = observer{most: 1, fn: func(Event) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			events <- tw.Flush(ctx)
		}}
		tw.ctx, tw.cancel = context.WithCancel(context.Background())
		tw.active++
		go tw.drive()
		if _, err := tw.Every("fails", time.Hour, func(*Step) error { return errors.New("it does") }); err != nil {
			t.Fatal(err)
		}
		if err := <-events; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Flush in Options.Events: %v", err)
		}
		inside := make(chan error, 2)
		_ = tw.Do(context.Background(), func(*Step) error {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			inside <- tw.Do(ctx, func(*Step) error { return nil })
			ctx, cancel = context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			inside <- tw.Close(ctx)
			time.Sleep(time.Second)
			return nil
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := tw.Close(ctx); !errors.Is(err, ErrStillRunning) {
			t.Errorf("Close outside while the function runs: %v", err)
		}
		if err := <-inside; !errors.Is(err, ErrBudget) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Do in a step: %v", err)
		}
		if err := <-inside; !errors.Is(err, ErrStillRunning) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Close in a step: %v", err)
		}
		if err := tw.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
}

// Without numbers, Close from outside does not take itself for Options.Events, which hangs.
func TestCloseWithoutGoroutineNumbers(t *testing.T) {
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tw := &Twin{srv: srv, limits: Limits{}.filled(), simulated: true, closers: map[uint64]bool{}, self: func() uint64 { return 0 }}
	entered, release := make(chan struct{}), make(chan struct{})
	tw.observer = observer{most: 1, fn: func(Event) { close(entered); <-release }}
	tw.ctx, tw.cancel = context.WithCancel(context.Background())
	tw.mu.Lock()
	tw.happenedLocked(Event{})
	tw.mu.Unlock()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := tw.Close(ctx); !errors.Is(err, ErrStillRunning) {
		t.Error(err)
	}
	close(release)
	if err := tw.Close(context.Background()); err != nil {
		t.Error(err)
	}
}
