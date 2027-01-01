// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Event is something that happened in the twin.
type Event struct {
	// Number counts the events of a twin from 1 on. It gives two events of one moment an
	// order, and one that is missing did not reach Options.Events.
	Number uint64
	Time   time.Duration // when it happened: that of [Twin.Now]
	Kind   EventKind
	Task   string // the name of the task that it is about, or ""
	Fault  string // the name of the fault that it is about, or ""
	Conn   uint64 // of FaultHappened: the connection, as server.Peer has it; 0 otherwise
	Text   string // what it is about
	Err    error  // why, for TaskFailed: what the function of the task returned, as it is
}

// EventKind says what happened. A later version can have more kinds, so a program passes over
// one that it does not know. The number of a kind does not change.
type EventKind int

const (
	// BehaviourAssumed is a behaviour that an option turned on, and that no recording
	// shows for the CPU family of the twin.
	BehaviourAssumed EventKind = 1
	// TaskFailed is a step that failed, and its task has stopped: it returned an error,
	// panicked, ended its goroutine, took too long, or used a value that is not there or
	// does not fit. Nothing of the step was applied. The last one of each task always reaches
	// Options.Events, also when Limits.Events others wait for it.
	TaskFailed EventKind = 2
	// StepsMissed is a task that is late in real time for the first time, so that periods
	// passed without a step. TaskStats.Missed counts them. The signals of a scenario are the
	// task "scenario".
	StepsMissed EventKind = 3
	// FaultBegan is a fault whose time has come. Of one for requests it says that it can
	// happen from now on.
	FaultBegan EventKind = 4
	// FaultHappened is a request that a fault happened to.
	FaultHappened EventKind = 5
	// FaultEnded is a fault that was there and is over.
	FaultEnded EventKind = 6
	// SimulatedRestart is a restart as [Twin.SimulateRestart] says. Events after it have times
	// from zero on.
	SimulatedRestart EventKind = 7
	// ProjectChanged is another project, as [Twin.ChangeProject] says.
	ProjectChanged EventKind = 8
	// NamesMissing are names of the scenario or of faults that the other project does not
	// have. What is for them does nothing from now on. Report.Missing has them.
	NamesMissing EventKind = 9
	// CPUStateChanged is another CPU state that the controller shows. Nothing else is
	// another one: see [Twin.SetCPUState].
	CPUStateChanged EventKind = 10
	// ClockStarted is [Twin.Start]. Events with a lower number were before it, and have the
	// time zero.
	ClockStarted EventKind = 11
)

var eventNames = [...]string{BehaviourAssumed: "BehaviourAssumed", TaskFailed: "TaskFailed", StepsMissed: "StepsMissed", FaultBegan: "FaultBegan", FaultHappened: "FaultHappened",
	FaultEnded: "FaultEnded", SimulatedRestart: "SimulatedRestart", ProjectChanged: "ProjectChanged", NamesMissing: "NamesMissing", CPUStateChanged: "CPUStateChanged", ClockStarted: "ClockStarted"}

func (k EventKind) String() string {
	if k > 0 && int(k) < len(eventNames) {
		return eventNames[k]
	}
	return fmt.Sprintf("EventKind(%d)", int(k))
}

// observer has the events that wait for Options.Events. Twin.mu guards all of it.
type observer struct {
	fn      func(Event)
	most    int // that wait
	waiting []Event
	number  uint64        // of the last event
	had     uint64        // up to here fn has returned from each event, or it was dropped
	more    chan struct{} // closed when had grows; nil when nobody waits
	dropped uint64
	calling bool   // deliver runs
	id      uint64 // the goroutine of deliver
}

// happenedLocked gives an event its number and its time, and leaves it for deliver. It
// never waits. The last failure of each task is never dropped: nothing else tells a program
// that its values stand still.
func (t *Twin) happenedLocked(e Event) {
	o := &t.observer
	o.number++
	e.Number, e.Time = o.number, t.nowLocked()
	if o.fn == nil {
		return
	}
	if len(o.waiting) >= o.most {
		if e.Kind != TaskFailed {
			o.dropped++
			return
		}
		// At most one event for each task goes over the limit: when there is another one of it,
		// that goes.
		for i := len(o.waiting) - 1; i >= 0; i-- {
			if w := o.waiting[i]; w.Kind == TaskFailed && w.Task == e.Task {
				o.waiting = slices.Delete(o.waiting, i, i+1)
				o.dropped++
				break
			}
		}
	}
	o.waiting = append(o.waiting, e)
	if !o.calling {
		o.calling = true
		t.active++
		go t.deliver()
	}
}

// deliver calls Options.Events until no event waits.
func (t *Twin) deliver() {
	done := false
	defer func() {
		if !done { // Options.Events ended the goroutine
			go t.deliver()
		}
	}()
	id := t.self()
	for {
		e, ok := t.nextEvent(id)
		if !ok {
			done = true
			return
		}
		t.tell(e)
	}
}

// nextEvent takes the next event, after Options.Events returned from the last one. All before it
// are over then, also those that were dropped: Flush waits for none of them.
func (t *Twin) nextEvent(id uint64) (Event, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	o := &t.observer
	o.id = id
	o.had = o.number
	if len(o.waiting) > 0 {
		o.had = o.waiting[0].Number - 1
	}
	if o.more != nil {
		close(o.more)
		o.more = nil
	}
	if len(o.waiting) == 0 {
		o.waiting, o.calling = nil, false
		t.active--
		return Event{}, false
	}
	e := o.waiting[0]
	o.waiting = o.waiting[1:]
	return e, true
}

// tell calls Options.Events. A panic in it ends the call only.
func (t *Twin) tell(e Event) {
	defer func() { _ = recover() }()
	t.observer.fn(e)
}

// EventsDropped returns how many events did not reach Options.Events, because
// Limits.Events others waited for it. The last [TaskFailed] of each task is never among them.
func (t *Twin) EventsDropped() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.observer.dropped
}

// Flush waits until Options.Events has returned from every event that there was when Flush
// was called, apart from those that were dropped. Nothing else waits for that function: a
// test that compares events calls Flush after [Twin.Advance]. It returns the error of ctx
// when that ends first. It returns [ErrBusy] when Options.Events itself calls it, and when a step
// does: Options.Events can wait for the step, in [Twin.Advance] or [Twin.Do].
func (t *Twin) Flush(ctx context.Context) error {
	id := t.self()
	until := uint64(0)
	for first := true; ; first = false {
		more, err := t.flushed(id, &until, first)
		if more == nil {
			return err
		}
		select {
		case <-more:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// flushed returns what is closed when another event was given, or nil when enough were.
func (t *Twin) flushed(id uint64, until *uint64, first bool) (<-chan struct{}, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	o := &t.observer
	if first {
		*until = o.number
		if t.inStepLocked(id) {
			return nil, fmt.Errorf("%w: Options.Events can wait for the step that calls Flush", ErrBusy)
		}
	}
	if !o.calling || o.had >= *until {
		return nil, nil
	}
	if same(o.id, id) {
		return nil, fmt.Errorf("%w: Options.Events waits for itself", ErrBusy)
	}
	if o.more == nil {
		o.more = make(chan struct{})
	}
	return o.more, nil
}
