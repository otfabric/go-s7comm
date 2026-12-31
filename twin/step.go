// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/otfabric/go-s7comm/internal/panicval"
	"github.com/otfabric/go-s7comm/server"
)

// Step is one run of a [Task]. It is for the function that got it, until that returns.
type Step struct {
	t      *Twin
	task   *Task
	ctx    context.Context
	cancel context.CancelFunc
	time   time.Duration
	count  uint64
	left   chan struct{} // closed when nothing waits for the step any more
	has    *program      // that it began with

	// With t.mu held:
	in    *worker // that has the step; nil for the signals of a scenario, and in Do until it begins
	over  bool    // nothing of it is applied any more
	gone  bool    // left is closed
	set   []server.Span
	bytes int   // of set
	err   error // of Get or Set, the first; in the end that of the step
}

// Context ends when the step is given up, when its task is stopped, and with [Twin.Close].
// A step that waits for something has to watch it: Go has no way to end a function that
// does not return.
func (s *Step) Context() context.Context { return s.ctx }

// Time is when the step was due, since [New] or the last simulated restart. A step that is
// late has the time of the last period that passed.
func (s *Step) Time() time.Duration { return s.time }

// Count is how many steps the task had before.
func (s *Step) Count() uint64 { return s.count }

// Get returns a value by the name that the project has for it: a value of a data block,
// such as Motor.Axis[1].Speed, or a PLC tag. T is the Go type that package typed has for
// it, such as float32 for a Real: API.md has the table.
//
// It is the value in the controller now. It is not one that this step has set, and two
// values can be from two moments when a client writes. When there is no such value, when T is
// another type, or when the bytes are no value of the type, Get returns zero, and the step
// fails whatever its function returns.
func Get[T any](s *Step, name string) T {
	var v T
	x, err := s.has.get(name, reflect.TypeFor[T](), s.read)
	if err != nil {
		s.fail(err)
		return v
	}
	return x.(T)
}

// Set sets a value at the end of the step. The name and T are as for [Get]. A value that
// does not fit exactly is not set and the step fails, whatever its function returns: a NaN,
// a time between two milliseconds in a Time, a text that is longer than the String or has a
// character that Options.CodePage does not have. One thing is left out: a controller has no
// time zones, so of a time.Time its date and clock are set as they are, and its zone is not.
// Use UTC, which is what [Get] returns. Of a Bool only its bit is set. When a step sets a
// value twice, or two values that overlap, the last one counts.
//
// The step is the program of the controller, and no client: it also sets values that the
// project has write protection for. It cannot set the layout marker of a data block.
func Set[T any](s *Step, name string, v T) {
	span, err := s.has.set(name, v)
	if err != nil {
		s.fail(err)
		return
	}
	s.add(span)
}

// read returns the bytes of a value. A step that another project has ended gets none: the place
// can be that of another value.
func (s *Step) read(k key) ([]byte, error) {
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	if s.has != s.t.has {
		return nil, ErrReplaced
	}
	return s.t.srv.Read(k.area, k.db, k.at.Byte(), k.size)
}

func (s *Step) add(span server.Span) {
	t := s.t
	t.mu.Lock()
	defer t.mu.Unlock()
	switch l := t.limits; {
	case s.over || s.err != nil:
		return // nothing of it is applied
	case len(s.set) == l.Values:
		s.err = fmt.Errorf("%w: a step sets more than the %d values of Limits.Values", ErrLimit, l.Values)
	case len(span.Data) > l.Bytes-s.bytes:
		s.err = fmt.Errorf("%w: the values of a step have more than the %d bytes of Limits.Bytes", ErrLimit, l.Bytes)
	default:
		s.set = append(s.set, span)
		s.bytes += len(span.Data)
	}
}

func (s *Step) fail(err error) {
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	if !s.over && s.err == nil {
		s.err = err
	}
}

// call runs the function of the task, and returns true when the worker can take another
// step. When the function ends the goroutine, only the deferred functions run on.
func (s *Step) call() (again bool) {
	err, alive := fmt.Errorf("%w: it ended its goroutine", ErrPanic), false
	defer func() { again = s.t.returned(s, nil, err, alive) }()
	defer func() {
		if p := recover(); p != nil {
			err, alive = fmt.Errorf("%w: %.1000s", ErrPanic, panicval.String(p)), true
		}
	}()
	if s.ctx.Err() == nil { // otherwise it was ended before it began
		err = s.task.fn(s)
	}
	alive = true
	return
}

// endLocked says that nothing of the step is applied, and why.
func (s *Step) endLocked(why error) {
	if !s.over {
		s.over, s.set, s.err = true, nil, why
		s.cancel()
	}
}

// leaveLocked lets the clock go on without the step.
func (s *Step) leaveLocked() {
	if !s.gone {
		s.gone = true
		close(s.left)
	}
}

// returned ends a step whose function has returned, and applies it when nothing failed. It
// keeps the worker for the next step, if that is alive and nobody went on without it. more
// is what the step sets beside that of [Set].
func (t *Twin) returned(s *Step, more []server.Span, err error, alive bool) (again bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := s.task
	k.step = nil
	if k.once {
		t.dropLocked(k)
	}
	if s.gone && k.on { // it runs again after a restart, and had to wait for this
		k.catchUpLocked()
		t.wakeLocked()
	}
	if !s.over {
		switch {
		case s.err != nil && err != nil:
			// What Get and Set found comes first: a panic can come from a zero that they gave.
			err = &later{"%v; then: %v", []any{s.err, err}}
		case s.err != nil:
			err = s.err
		case err == nil:
			err = t.srv.WriteSpans(append(s.set, more...)...)
		}
		if err != nil {
			t.failLocked(s, err)
		}
		s.endLocked(err)
	}
	if again = alive && !s.gone; again {
		t.waits = s.in
	}
	s.leaveLocked()
	return again
}

// failLocked stops the task of a step that failed. Whoever calls Do gets the error, and that
// is no event.
func (t *Twin) failLocked(s *Step, err error) {
	k := s.task
	k.on, k.stats.Err = false, err
	if k.once {
		return
	}
	k.failed = true
	t.happenedLocked(Event{Kind: TaskFailed, Task: k.name, Text: "its step at " + s.time.String() + " failed, and nothing of it was applied", Err: err})
}

// giveUp ends a step that takes too long, and goes on without it. Its task cannot start
// again before the function has returned.
func (t *Twin) giveUp(s *Step, why error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !s.over { // it has not returned in this moment
		t.failLocked(s, why)
		s.endLocked(why)
	}
	if s.task.once && s.in == nil { // it never begins
		t.dropLocked(s.task)
	}
	s.leaveLocked()
}

// later is an error that is made of others. It asks them for their text when somebody asks for
// its own, and not before. An error of the program can do anything in its methods, such as
// call the twin, so the twin calls none of them.
type later struct {
	format string
	args   []any
}

// Error leaves it to package fmt to call the others, which also takes a panic in one.
func (e *later) Error() string { return fmt.Sprintf(e.format, e.args...) }

// Unwrap returns the errors that it is made of.
func (e *later) Unwrap() []error {
	var all []error
	for _, x := range e.args {
		if err, ok := x.(error); ok {
			all = append(all, err)
		}
	}
	return all
}

// worker runs steps on a goroutine of its own, one after another. One with a step that was
// given up gets no other.
type worker struct {
	id    uint64 // of the goroutine; with t.mu held
	steps chan *Step
}

// inStepLocked reports whether the goroutine with this id runs the function of a step.
func (t *Twin) inStepLocked(id uint64) bool {
	for _, k := range t.tasks {
		if s := k.step; s != nil && s.in != nil && same(s.in.id, id) {
			return true
		}
	}
	return false
}

// workerLocked returns the worker that waits, or a new one.
func (t *Twin) workerLocked() *worker {
	if w := t.waits; w != nil {
		t.waits = nil
		return w
	}
	w := &worker{steps: make(chan *Step, 1)} // one: whoever gives it a step holds t.mu
	t.active++
	go t.work(w)
	return w
}

func (t *Twin) work(w *worker) {
	defer t.ended() // also when a function ends the goroutine
	t.mu.Lock()
	w.id = t.self()
	t.mu.Unlock()
	for {
		select {
		case s := <-w.steps:
			if !s.call() {
				return
			}
		case <-t.ctx.Done():
			select {
			case s := <-w.steps: // it was given just before that, and its context has ended
				s.call()
			default:
			}
			return
		}
	}
}
