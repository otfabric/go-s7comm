// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/server"
)

// A worker that has a step and the end of the twin at the same time takes the step, so that
// it is counted as returned, but does not call its function.
func TestWorkAtTheEnd(t *testing.T) {
	for range 100 { // select takes one of two at random
		tw := &Twin{closers: map[uint64]bool{}}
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
	tw := &Twin{store: &store{srv: srv}}
	f := form{value{key: key{area: server.AreaDB, db: 1, size: 2}}, func(time.Duration) []byte { return []byte{1, 2} }}
	k := &Task{t: tw, name: "a", on: true, play: []form{f, f}}
	for range 3 {
		s := &Step{t: tw, task: k, cancel: func() {}, left: make(chan struct{})}
		s.playSignals()
		if len(k.spans) != 2 || s.err != nil {
			t.Errorf("%d spans, %v", len(k.spans), s.err)
		}
	}
}
