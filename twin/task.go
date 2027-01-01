// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/otfabric/go-s7comm/server"
)

// MinPeriod is the shortest period of a task and the shortest cycle of a scenario.
const MinPeriod = time.Millisecond

// maxTime is the longest period and the latest simulated time. The sum of two of them is a
// time.Duration.
const maxTime = 100 * 365 * 24 * time.Hour

// order says what comes first of that which is due at one moment (ADR 0005, point 9).
type order int

const (
	orderProject order = iota + 1 // another project
	orderRestart                  // a simulated restart
	orderState                    // the CPU state
	orderEnd                      // faults that end
	orderBegin                    // faults that begin
	orderSignals                  // of the scenario
	orderTasks
)

// Task is a function that runs in a cycle, the signals of a scenario, or the function of one
// call of Do.
type Task struct {
	t      *Twin
	name   string
	order  order
	period time.Duration
	fn     func(*Step) error // nil for the signals of a scenario
	spans  []server.Span     // of the signals, for whoever moves the clock
	once   bool              // of Do: it has no name, no period and one step, which is there from the beginning

	// With t.mu held:
	next   time.Duration // when its next step is due
	on     bool          // it has a next step
	failed bool          // a step failed, and nothing started or stopped the task since
	step   *Step         // whose function has not returned
	stats  TaskStats
}

// TaskStats says what a task did.
type TaskStats struct {
	Steps uint64 // that began
	// Missed are the periods without a step because the twin was late. There are none in
	// simulated time.
	Missed  uint64
	Running bool  // it has a next step: false after a step that failed, after Stop and Close
	Err     error // of the last step that failed
}

// Every adds a task: fn runs now, and then once in each period. In simulated time, now is
// when [Twin.Advance] is called next, and before [Twin.Start] it is that call. A task has a
// name, for events and errors, that no other has.
//
// fn reads and sets values with [Get] and [Set]. What it sets is applied when it returns
// nil, all of it at one moment. When it returns an error, panics, ends its goroutine or
// takes longer than Options.Budget, nothing is applied and the task stops, with an
// [Event]; [Task.Start] starts it again.
//
// A client can write while a step runs. What the step sets goes over that, and what it does
// not set stays as the client wrote it.
//
// The error of fn is in the event, in [TaskStats] and in the error of Advance as it is. The
// twin calls none of its methods, so they may use the twin.
//
// All steps of a twin run one after another, in both kinds of time, on a goroutine that is
// not that of the caller. What is due at the same moment runs in the order in which the
// tasks were added, after the signals of the scenario. A step may call every method of the
// twin; [Twin.Advance], [Twin.Do] and [Twin.Flush] then return [ErrBusy], since they would wait
// for the step.
//
// In real time a step that takes long makes the others late. A task that is late by one
// period or more has one step, with the time of the last period that passed, and not one for
// each: TaskStats.Missed counts the others.
func (t *Twin) Every(name string, period time.Duration, fn func(*Step) error) (*Task, error) {
	if name == "" || fn == nil || period < MinPeriod || period > maxTime {
		return nil, fmt.Errorf("%w %.80q: it needs a name, a function and a period of %v to %v", ErrTask, name, MinPeriod, maxTime)
	}
	return t.add(&Task{t: t, name: name, order: orderTasks, period: period, fn: fn})
}

func (t *Twin) add(k *Task) (*Task, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	for _, other := range t.tasks {
		if other.name == k.name {
			return nil, fmt.Errorf("%w %.80q: there is one with that name", ErrTask, k.name)
		}
	}
	if len(t.tasks)-t.onces == t.limits.Tasks {
		return nil, fmt.Errorf("%w: more than the %d tasks of Limits.Tasks", ErrLimit, t.limits.Tasks)
	}
	k.next, k.on = t.nowLocked(), true
	t.tasks = append(t.tasks, k)
	t.wakeLocked()
	return k, nil
}

// wakeLocked tells the goroutines of real time that there is another next step, or fault.
func (t *Twin) wakeLocked() {
	for _, c := range []chan struct{}{t.wake, t.turn} {
		select {
		case c <- struct{}{}:
		default: // it was told
		}
	}
}

// Start starts a task that stopped. Its steps come at the times that they would have had:
// the first is the next of them that is not over. It does nothing for a task that runs, and
// returns [ErrStillRunning] while the function has not returned from a step that was given
// up or stopped, so that it never runs twice at once.
func (k *Task) Start() error {
	t := k.t
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.closed:
		return ErrClosed
	case k.on:
		return nil
	case k.step != nil:
		return fmt.Errorf("%w: the last step of task %q", ErrStillRunning, k.name)
	}
	k.catchUpLocked()
	k.on, k.failed = true, false
	t.wakeLocked()
	return nil
}

// catchUpLocked leaves out the steps whose time is over.
func (k *Task) catchUpLocked() {
	if late := k.t.nowLocked() - k.next; late > 0 {
		k.next += (late + k.period - 1) / k.period * k.period
	}
}

// Stop stops a task. The context of a step that runs ends, and nothing of it is applied,
// also when the step itself calls Stop.
func (k *Task) Stop() {
	k.t.mu.Lock()
	defer k.t.mu.Unlock()
	k.on, k.failed = false, false
	if k.step != nil {
		k.step.endLocked(nil)
	}
}

// Stats says what the task did so far.
func (k *Task) Stats() TaskStats {
	k.t.mu.Lock()
	defer k.t.mu.Unlock()
	s := k.stats
	s.Running = k.on
	return s
}

// dueLocked returns what comes first until then, or nil. Within one moment that goes by
// order, and then as the tasks were added.
func (t *Twin) dueLocked(until time.Duration) *Task {
	var first *Task
	for _, k := range t.tasks {
		if k.dueLocked(until) && (first == nil || k.next < first.next || k.next == first.next && k.order < first.order) {
			first = k
		}
	}
	return first
}

// dueLocked reports whether the task has a step until then. After a simulated restart one can
// be on whose function has not returned yet: it waits for that. Before Start only Do has steps.
func (k *Task) dueLocked(until time.Duration) bool {
	return k.on && k.next <= until && (k.once || k.step == nil && !k.t.standing)
}

// stepLocked makes the next step of a task.
func (t *Twin) stepLocked(k *Task) *Step {
	s := &Step{t: t, task: k, has: t.has, time: k.next, count: k.stats.Steps, left: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancel(t.ctx)
	k.step = s
	return s
}

// beginLocked begins the step of a task that is due. The signals of a scenario are set at
// once, and a function gets a worker.
func (t *Twin) beginLocked(k *Task) *Step {
	s := k.step
	if k.once { // its step is there, and it has no other
		k.on = false
	} else {
		s = t.stepLocked(k)
		k.next += k.period
		k.stats.Steps++
	}
	if k.fn != nil {
		s.in = t.workerLocked()
		s.in.steps <- s // it has room for one
	}
	return s
}

// playSignals is the step of a scenario. None of the program's code is in it.
func (s *Step) playSignals() {
	k := s.task
	k.spans = k.spans[:0]
	for _, f := range s.has.signals {
		k.spans = append(k.spans, f.value.span(f.at(s.time)))
	}
	s.t.returned(s, k.spans, nil, false)
}

// Advance lets simulated time pass by d, and runs what is due until then, the end included:
// Advance(ctx, 0) runs what is due now. The clock stands at the time of a step while that
// runs, and at the end when Advance returns nil. d cannot be negative.
//
// The error has those of the steps that failed; the clock goes on after them. When ctx ends,
// the step that runs is given up like one that takes too long, and the clock stays where it
// is. Nothing else bounds the time of a step here, so a slow machine changes no value.
//
// One call runs at most Limits.Steps steps; each signal of a scenario counts as one in each
// cycle. When more are due, Advance returns an [ErrLimit] and the clock does not move. When
// more become due meanwhile, it ends with that error at the time where it is: when steps start
// or add tasks, and with faults. A fault that begins or ends counts as one too, and a simulated
// restart or another project as one for each KiB of its values, each task and each fault.
//
// One call runs at a time. Another one, also one from a step, returns [ErrBusy] and does
// not wait. Advance does not wait for Options.Events either: see [Twin.Flush].
func (t *Twin) Advance(ctx context.Context, d time.Duration) error {
	if err := t.moves(d); err != nil {
		return err
	}
	defer t.moved()
	var failed failures
	for left := t.limits.Steps; ; {
		if err := ctx.Err(); err != nil {
			return failed.and(err)
		}
		s, more, err := t.next(&left)
		if more {
			continue
		}
		if s == nil {
			return failed.and(err)
		}
		if s.task.fn == nil {
			s.playSignals()
		}
		select {
		case <-s.left:
		case <-ctx.Done():
			t.giveUp(s, fmt.Errorf("%w: %w", ErrBudget, ctx.Err()))
		}
		failed.add(t.failure(s))
	}
}

// Do runs fn once, as a step now, and returns its error as it is: to look at values that
// belong together, or to set some at one moment, without a task. What holds for a step of a
// task holds for this one: what it sets is applied when fn returns nil, all of it or nothing,
// it runs after the step that runs now, and no other runs at the same time. It is no event
// when it fails.
//
// In simulated time the clock stands still meanwhile. What is due at that time and has not
// run comes after it, in the next call of [Twin.Advance]. While that runs, or another call of
// Do, Do returns [ErrBusy] and does not wait. In real time it has its place among the steps by
// the time of the call, and Options.Budget bounds it. Before [Twin.Start] that time is zero.
//
// When ctx ends first, nothing of the step is applied, the error matches [ErrBudget] and that
// of ctx, and fn does not run any more or is left alone like a step that takes too long. With
// [Twin.Close] the error is [ErrClosed]. A call from a step would wait for itself, and
// returns [ErrBusy].
func (t *Twin) Do(ctx context.Context, fn func(*Step) error) error {
	if fn == nil {
		return fmt.Errorf("%w: Do needs a function", ErrTask)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrBudget, err)
	}
	s, err := t.doOnce(fn, t.self())
	if err != nil {
		return err
	}
	if t.simulated {
		defer t.moved()
	}
	select {
	case <-s.left:
	case <-ctx.Done():
		t.giveUp(s, fmt.Errorf("%w: %w", ErrBudget, ctx.Err()))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return s.err
}

// doOnce makes the step of a call of Do on the goroutine with this id. In simulated time it
// begins, and in real time it is due.
func (t *Twin) doOnce(fn func(*Step) error, id uint64) (*Step, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.closed:
		return nil, ErrClosed
	case t.inStepLocked(id):
		return nil, fmt.Errorf("%w: a step that calls Do waits for itself", ErrBusy)
	case t.moving:
		return nil, fmt.Errorf("%w: the clock is moving, or another function of Do runs", ErrBusy)
	case t.onces == t.limits.Tasks:
		return nil, fmt.Errorf("%w: more than the %d of Limits.Tasks functions of Do that have not returned", ErrLimit, t.limits.Tasks)
	}
	k := &Task{t: t, order: orderTasks, next: t.nowLocked(), on: true, fn: fn, once: true}
	s := t.stepLocked(k)
	t.tasks = append(t.tasks, k)
	t.onces++
	if t.simulated {
		t.moving = true
		return t.beginLocked(k), nil
	}
	t.wakeLocked()
	return s, nil
}

// dropLocked forgets the function of a call of Do.
func (t *Twin) dropLocked(k *Task) {
	t.tasks = slices.DeleteFunc(t.tasks, func(other *Task) bool { return other == k })
	t.onces--
}

// failures are the errors of steps, the first ones as they are.
type failures struct {
	first []error
	more  int
}

func (f *failures) add(err error) {
	switch {
	case err == nil:
	case len(f.first) == 20:
		f.more++
	default:
		f.first = append(f.first, err)
	}
}

func (f *failures) and(err error) error {
	if f.more > 0 {
		f.first = append(f.first, fmt.Errorf("twin: %d more steps failed", f.more))
	}
	return errors.Join(append(f.first, err)...)
}

func (t *Twin) failure(s *Step) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s.err == nil {
		return nil
	}
	return &later{"task %q at %v: %v", []any{s.task.name, s.time, s.err}}
}

// moves sets the time that the clock will move to, and lets no other call move it.
func (t *Twin) moves(d time.Duration) error {
	if !t.simulated {
		return fmt.Errorf("%w: only a twin with Options.Simulated has a clock to move", ErrOptions)
	}
	if d < 0 {
		return fmt.Errorf("%w: time does not go back", ErrOptions)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.closed:
		return ErrClosed
	case t.moving:
		return fmt.Errorf("%w: the clock is moving, or a function of Do runs", ErrBusy)
	case d > maxTime-t.now:
		return fmt.Errorf("%w: a clock goes to %v", ErrLimit, maxTime)
	}
	until := t.now + d
	left := t.limits.Steps
	for _, k := range t.tasks {
		if !k.dueLocked(until) {
			continue
		}
		n := int64((until-k.next)/k.period) + 1
		if n > int64(left/k.weightLocked()) {
			return t.manySteps()
		}
		left -= int(n) * k.weightLocked()
	}
	t.moving, t.until = true, until
	return nil
}

func (t *Twin) manySteps() error {
	return fmt.Errorf("%w: more than the %d steps of Limits.Steps in one call of Advance", ErrLimit, t.limits.Steps)
}

// weightLocked is what a step costs of Limits.Steps.
func (k *Task) weightLocked() int {
	if k.fn != nil {
		return 1
	}
	return max(1, len(k.t.has.signals))
}

func (t *Twin) moved() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.moving = false
}

// next sets the clock to what is due next and begins it. More says that it was a fault, and that
// there can be something else. Without that and a step the clock is where Advance goes.
func (t *Twin) next(left *int) (s *Step, more bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, false, ErrClosed
	}
	k, e := t.dueLocked(t.until), t.edgeLocked()
	if e.f != nil && e.at <= t.until && (k == nil || e.at <= k.next) {
		if *left -= t.costLocked(e.f); *left < 0 {
			return nil, false, t.manySteps()
		}
		t.now = e.at
		t.crossLocked(e)
		return nil, true, nil
	}
	if k == nil {
		t.now = t.until
		return nil, false, nil
	}
	if *left -= k.weightLocked(); *left < 0 {
		return nil, false, t.manySteps()
	}
	t.now = k.next
	return t.beginLocked(k), false, nil
}

// drive runs the steps in real time, until the twin is closed.
func (t *Twin) drive() {
	defer t.ended()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		s, wait := t.nextNow()
		if s == nil {
			timer.Reset(wait)
			select {
			case <-timer.C:
			case <-t.wake:
			case <-t.ctx.Done():
				return
			}
			continue
		}
		if s.task.fn == nil {
			s.playSignals()
		}
		timer.Reset(t.budget)
		select {
		case <-s.left:
		case <-timer.C:
			t.giveUp(s, fmt.Errorf("%w of %v", ErrBudget, t.budget))
		}
	}
}

// watch lets faults begin and end in real time, also while a step runs, until the twin is closed.
func (t *Twin) watch() {
	defer t.ended()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		timer.Reset(t.untilEdge())
		select {
		case <-timer.C:
		case <-t.turn:
		case <-t.ctx.Done():
			return
		}
	}
}

// untilEdge lets happen what is due, and returns how long to wait for the next one.
func (t *Twin) untilEdge() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.standing {
		return maxTime // or until it is closed, or turn
	}
	t.passLocked()
	if e := t.edgeLocked(); e.f != nil {
		return e.at - t.nowLocked()
	}
	return maxTime // or until turn
}

// nextNow begins the step that is due, or returns how long to wait for one.
func (t *Twin) nextNow() (*Step, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, maxTime // or until it is closed
	}
	t.passLocked()
	k := t.dueLocked(2 * maxTime)
	if k == nil {
		return nil, maxTime // or until wake
	}
	late := t.nowLocked() - k.next
	if late < 0 {
		return nil, -late
	}
	if k.once { // it has no other time
		return t.beginLocked(k), 0
	}
	if missed := late / k.period; missed > 0 {
		k.next += missed * k.period
		if k.stats.Missed == 0 {
			t.happenedLocked(Event{Kind: StepsMissed, Task: k.name, Text: "it is late, and has one step for all periods that passed"})
		}
		k.stats.Missed += uint64(missed)
	}
	return t.beginLocked(k), 0
}
