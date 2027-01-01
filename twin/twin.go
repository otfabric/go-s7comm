// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
)

// Name is what the simulated controller says about itself, which tells that it is none.
const Name = "Simulated PLC"

var (
	// ErrIncomplete: there are start values that are not understood. The error is an
	// [IncompleteError] with all of them.
	ErrIncomplete = errors.New("twin: start values that are not understood")
	// ErrLimit: the project, or an option, needs more than [Limits] allows.
	ErrLimit = errors.New("twin: limit")
	// ErrOptions: there is no project, or an option is not valid.
	ErrOptions = errors.New("twin: options")
	// ErrStillRunning: functions of the program that the twin called had not returned when
	// the context of [Twin.Close] ended, or when their task was started again.
	ErrStillRunning = errors.New("twin: still running")
	// ErrClosed: the twin is closed.
	ErrClosed = errors.New("twin: closed")
	// ErrReplaced: a simulated restart, or another project, came while the function of
	// [Twin.Do] ran, and nothing of it was applied.
	ErrReplaced = errors.New("twin: the project or its values were replaced during the step")
	// ErrFault: a fault that cannot be, or that does not fit the project.
	ErrFault = errors.New("twin: fault")
	// ErrScenario: a scenario is not well formed, or does not fit the project.
	ErrScenario = errors.New("twin: scenario")
	// ErrTask: a task cannot be added, or [Twin.Do] has no function.
	ErrTask = errors.New("twin: task")
	// ErrValue: the twin has no value of that name, or the value does not fit it.
	ErrValue = errors.New("twin: value")
	// ErrPanic: the function of a step panicked or ended its goroutine.
	ErrPanic = errors.New("twin: a step did not return")
	// ErrBudget: a step took longer than Options.Budget, or than the context of
	// [Twin.Advance] or [Twin.Do].
	ErrBudget = errors.New("twin: a step over its time")
	// ErrStarted: the clock runs already, from an earlier [Twin.Start].
	ErrStarted = errors.New("twin: started")
	// ErrBusy: the clock is moved by another call of [Twin.Advance], or a call would wait
	// for itself.
	ErrBusy = errors.New("twin: busy")
)

// Options say how a twin is made. The zero value is a controller that is made of the
// project alone, and refuses a start value that is not understood.
type Options struct {
	// Server configures the server: who may connect, the PDU size, a logger. The zero
	// value lets every client in: classic S7comm has no authentication.
	Server server.Config
	// Identity is what the controller answers to a client that asks what it is. The zero
	// value has [Name] for its order number and its names.
	Identity model.DeviceInfo
	// Areas has the sizes of the areas outside the data blocks.
	Areas AreaSizes
	// CodePage returns the byte of a character in a CHAR or STRING. No export names the
	// code page. Without this function a start value with a character outside ASCII is not
	// understood, and a step can neither get nor set one. [New] calls it, for the
	// characters of the start values and for all up to U+FFFF, and [Twin.ChangeProject] and
	// [Twin.SetFault] for the start values of another project. The last two can be called at
	// the same time.
	CodePage func(rune) (byte, bool)
	// ZeroUnknown makes the bytes of a start value zero that is not understood, and lists
	// it in [Report].Unused. Without it there is no twin.
	ZeroUnknown bool
	// BlockLengths makes the controller tell the length of its data blocks, list them and
	// say how many there are, also when no recording shows that a CPU of its family does.
	// Then an event says so. See the package documentation.
	BlockLengths bool
	// CPUState makes the controller tell its CPU state, STOP or RUN, also when no recording
	// shows that a CPU of its family answers that question. Then an event says so. See
	// [Twin.SetCPUState].
	CPUState bool
	// Retentive says which markers, timers and counters keep their values in a simulated
	// restart ([Twin.SimulateRestart]). That is in the hardware configuration, which is not in the
	// exports. The zero value is none of them.
	Retentive Retentive
	// Scenario is behaviour without Go code; nil is none.
	Scenario *Scenario
	// Simulated lets time pass in [Twin.Advance] only. Without it the time is that since
	// [New], or since [Twin.Start] with WaitForStart.
	Simulated bool
	// WaitForStart lets the clock stand at zero until [Twin.Start]. Clients can connect, read
	// and write before that, and no step of a task, no signal and no fault comes. It is for
	// real time: with Simulated, [New] returns [ErrOptions], since the clock stands there until
	// the first Advance. Faults from zero are there from New on then, and count requests.
	WaitForStart bool
	// Budget is how long a step can take in real time; 0 is [DefaultBudget]. In simulated
	// time the context of Advance bounds it.
	Budget time.Duration
	// Events gets what happens in the twin, one event at a time and in order, on a
	// goroutine of its own. The twin never waits for it: when it is slow, Limits.Events
	// events wait, and more are dropped and counted ([Twin.EventsDropped]), but never the last
	// [TaskFailed] of a task. It may call every method of the twin. A panic in it ends that call only.
	Events func(Event)
	Limits Limits
}

// DefaultBudget is the time that a step has in real time. It is there to go on without a
// step that hangs.
const DefaultBudget = 10 * time.Second

// AreaSizes are the sizes of the areas I, Q and M in bytes, and the number of timers and
// counters. One that is 0 reaches to the end of the last PLC tag in the area, and without
// a tag the controller does not have the area. The areas begin with zeros.
type AreaSizes struct {
	Inputs, Outputs, Markers int
	Timers, Counters         int
}

// Retentive is how much of the areas M, T and C is retentive, counted from the first marker
// byte, timer and counter on. What an area does not have is left out.
type Retentive struct {
	Markers          int // in bytes
	Timers, Counters int
}

// Limits bound what a twin takes. A field that is not positive is the default.
type Limits struct {
	Blocks     int // data blocks of the project, also those that are left out; 10,000
	BlockBytes int // of all data blocks together; 16 MiB
	AreaBytes  int // of I, Q, M, T and C together; 1 MiB, which is more than tags can reach
	Unused     int // start values that are not understood; 100,000
	// ReportBytes bounds the names, paths and texts in the report, or in an
	// [IncompleteError]; 64 MiB. A path can be long, and a data block has many.
	ReportBytes int

	Tasks  int // 1000; the signals of a scenario are one, and functions of [Twin.Do] are counted apart
	Values int // that one step sets, and signals of a scenario; 100,000
	Bytes  int // of the values that one step sets; 16 MiB
	// ScenarioBytes bounds the values of a scenario as the controller has them: those that
	// it sets once, every constant and every point; 16 MiB. A short text can be for a long
	// WString.
	ScenarioBytes int
	// Steps bounds the steps that are due in one call of [Twin.Advance]; 10,000,000. Each
	// signal of a scenario counts as one in each cycle.
	Steps  int
	Events int // that wait for Options.Events; 1024. One TaskFailed of each task can wait over it

	Faults     int // that are set, whether they are there now or not; 1000
	FaultNames int // in Symbols of all faults together; 1000
	Projects   int // of faults that change the project and have not come; 10
}

func (l Limits) filled() Limits {
	for _, f := range []struct {
		field *int
		usual int
	}{{&l.Blocks, 10_000}, {&l.BlockBytes, 16 << 20}, {&l.AreaBytes, 1 << 20}, {&l.Unused, 100_000}, {&l.ReportBytes, 64 << 20},
		{&l.Tasks, 1000}, {&l.Values, 100_000}, {&l.Bytes, 16 << 20}, {&l.ScenarioBytes, 16 << 20}, {&l.Steps, 10_000_000}, {&l.Events, 1024},
		{&l.Faults, 1000}, {&l.FaultNames, 1000}, {&l.Projects, 10}} {
		if *f.field <= 0 {
			*f.field = f.usual
		}
	}
	return l
}

// Report says what of a project the twin does not have, or has with less.
type Report struct {
	// Omitted are the data blocks and PLC tags that are not there, one entry for each
	// reason.
	Omitted []Omitted
	// Limited are those that are there with less than the project says, one entry for each
	// reason.
	Limited []Limited
	// Unused are the start values that were not understood. Zeros are there. It is empty
	// without Options.ZeroUnknown.
	Unused []Unused
	// Assumed are the data blocks of which the export does not say whether their values are
	// retentive. Then they are not: a simulated restart gives them their start values.
	Assumed []Assumed
	// Missing are the names that the project does not have, after [Twin.ChangeProject]: of
	// the values and signals of the scenario, and of faults. What is for them does nothing.
	// [New] and [Twin.SetFault] return an error instead.
	Missing []Missing
}

// Assumed is something about a data block that the export does not say.
type Assumed struct {
	Name string
	Why  string
}

// Missing is a name that the project does not have, or whose value does not fit its type
// there.
type Missing struct {
	Name string
	For  string // such as "signal 3", or the name of a fault
	Why  string
}

// Omitted is a data block or a PLC tag that the twin does not have.
type Omitted struct {
	Name string
	Why  string
}

// Limited is a data block or a PLC tag that a client can use, but not all of it, or not
// with everything that a controller tells about it. When the twin tells the length of no
// data block, see Options.BlockLengths, that is not among them.
type Limited struct {
	Name string
	Why  string
}

// Unused is a start value that was not understood.
type Unused struct {
	Block string
	Path  string // of the value in the data block, or "" for a start value that belongs to none
	Start string // as written, or "" when there is none and that of the type is not documented
	Why   string
}

func (u Unused) String() string {
	name := u.Block
	if u.Path != "" {
		name += "." + u.Path
	}
	if u.Start != "" {
		name += fmt.Sprintf(" := %.80q", u.Start)
	}
	return name + ": " + u.Why
}

// IncompleteError is an [ErrIncomplete] with the list.
type IncompleteError struct {
	Unused []Unused
}

// Error has the first of the list. All of it is in the field.
func (e *IncompleteError) Error() string {
	const most = 20
	var b strings.Builder
	fmt.Fprintf(&b, "%v: %d of them", ErrIncomplete, len(e.Unused))
	for i, u := range e.Unused {
		if i == most {
			fmt.Fprintf(&b, "\n\tand %d more", len(e.Unused)-most)
			break
		}
		b.WriteString("\n\t" + u.String())
	}
	return b.String()
}

// Unwrap returns [ErrIncomplete].
func (e *IncompleteError) Unwrap() error { return ErrIncomplete }

// Twin is a simulated controller. Its methods may be called by several goroutines, and by
// the functions of the program that it calls.
type Twin struct {
	srv       *server.Server
	made      *maker
	limits    Limits
	simulated bool
	waited    bool // Options.WaitForStart
	budget    time.Duration
	ctx       context.Context    // ends with Close
	cancel    context.CancelFunc // of ctx
	wake      chan struct{}      // another task has a next step
	turn      chan struct{}      // another fault begins or ends next, in real time
	self      func() uint64      // goroutine, or what a test has for it
	clock     func() time.Time   // what a test has for time.Now, or nil

	// mu guards all that follows, the tasks, the steps and the faults. The server's locks
	// are taken with mu held, and never mu with one of them. No function of the program runs
	// with mu held, and no method of its errors and panics either, so nothing here makes a
	// text of one.
	mu       sync.Mutex
	has      *program      // that clients see
	began    time.Time     // the time zero in real time
	standing bool          // the clock is at zero until Start, and while New runs
	now      time.Duration // in simulated time
	until    time.Duration // where Advance goes
	moving   bool          // Advance runs
	tasks    []*Task       // in the order in which they were added, with those of Do
	onces    int           // of tasks, those of Do
	faults   []*fault      // in the order in which they were set
	stop     bool          // what SetCPUState said
	shown    bool          // the server shows STOP
	gone     bool          // the server cannot be reached
	waits    *worker       // for a step; nil when there is none
	active   int           // goroutines of the twin
	closed   bool
	closers  map[uint64]bool // those of these goroutines that are in Close
	observer observer
}

// New makes a simulated controller from a project and, when there is one, its manifest,
// which names the CPU family and has numbers and offsets that the sources do not have.
// Nothing listens yet: use [Twin.Server] for that. Close the twin when it is no longer
// needed.
//
// The error matches [ErrIncomplete], [ErrLimit], [ErrScenario] or [ErrOptions]; or it is one of
// [project.Project.Layout], for a manifest that does not fit the project, or of package
// server.
func New(p *project.Project, m *project.Manifest, o Options) (*Twin, error) {
	return newTwin(p, m, o, nil)
}

func newTwin(p *project.Project, m *project.Manifest, o Options, clock func() time.Time) (*Twin, error) {
	if o.Budget < 0 {
		return nil, fmt.Errorf("%w: a Budget of %v", ErrOptions, o.Budget)
	}
	if o.Budget == 0 {
		o.Budget = DefaultBudget
	}
	if o.Simulated && o.WaitForStart {
		return nil, fmt.Errorf("%w: WaitForStart is for real time; with Simulated the clock stands until Advance", ErrOptions)
	}
	made := newMaker(m, o)
	has, err := made.first(p, m)
	if err != nil {
		return nil, err
	}
	s, err := server.New(o.Server)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOptions, err)
	}
	if err := made.fill(s, has); err != nil {
		return nil, err
	}
	t := &Twin{srv: s, made: made, has: has, limits: made.limits, simulated: o.Simulated, waited: o.WaitForStart, standing: true, budget: o.Budget, clock: clock,
		wake: make(chan struct{}, 1), turn: make(chan struct{}, 1), self: goroutine, closers: map[uint64]bool{}}
	t.observer = observer{fn: o.Events, most: t.limits.Events}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range []struct {
		assumed bool
		what    string
	}{{made.lengths && !made.known.lengths.recorded, "it tells the length of its data blocks, lists them and says how many there are"}, {made.state && !made.known.state.recorded, "it tells its CPU state"}} {
		if x.assumed {
			t.happenedLocked(Event{Kind: BehaviourAssumed, Text: x.what + "; no recording shows that " + made.familyName() + " does"})
		}
	}
	if made.state {
		_ = s.SetCPUState(model.CPUStateRun, t.stampLocked()) // it is a state, and the time is in its range
	}
	if err := o.Scenario.begin(t); err != nil {
		t.closed = true
		t.cancel()
		return nil, errors.Join(err, s.Close())
	}
	if !t.waited {
		t.zeroLocked()
	}
	if !t.simulated {
		t.active += 2
		go t.drive()
		go t.watch()
	}
	return t, nil
}

// Server returns the server of the controller: serve clients with [server.Server.Serve] or
// [server.Server.ListenAndServe], and read and set bytes with [server.Server.Read] and
// [server.Server.Write].
func (t *Twin) Server() *server.Server { return t.srv }

// Report says what of the project the twin does not have, or has with less. Look at it before
// you rely on the values. After [Twin.ChangeProject] it is about the other project.
func (t *Twin) Report() Report {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := &t.has.report
	return Report{slices.Clone(r.Omitted), slices.Clone(r.Limited), slices.Clone(r.Unused), slices.Clone(r.Assumed), slices.Clone(r.Missing)}
}

// Start lets the clock of a twin with Options.WaitForStart run. When it returns nil, the time
// zero was in this call: the moment inside Start at which the clock begins to run, after the
// faults from 0s are in place. It is not exactly the one at which Start returns. The event
// [ClockStarted] is the first one of it. Its time is zero, and so is that of every fault that
// begins there:
//
//   - a fault without From, or with From zero, is there for each request that comes after Start
//     returned. From, Until and After count from here: requests before it count for no fault.
//     They are in place before the clock runs, in the order of ADR 0005: the CPU state first;
//   - the signals and the tasks have their first step now. Start does not wait for it. A call of
//     [Twin.Do] after Start runs after the steps that are due at zero;
//   - no value changes. What a client or Do wrote before is still there, until a signal or a step
//     sets it.
//
// Before Start [Twin.Now] is zero. Do, [Twin.SetCPUState], [Twin.ChangeProject] and
// [Twin.SimulateRestart] do at once what they always do, and the clock stands after them too.
// [Twin.Every] and [Twin.SetFault] add what begins with Start.
//
// Whether a fault happens to a request is decided when the request arrives. One that arrived
// before Start has no fault, and can still get values of after it. A machine that stalls between
// the time zero and the return of Start, or after it, takes that time from the scenario: nothing
// here can prevent it.
//
// A twin starts once. Of several calls, also at the same time, one returns nil. The others
// return [ErrStarted] and change nothing: their moment is not the time zero. A simulated restart
// after Start begins again at zero and does not wait for another Start. Without
// Options.WaitForStart the error matches [ErrOptions], since the clock has run since [New]. After
// [Twin.Close] it is [ErrClosed] in every twin. Start waits for nothing, so it has no context. The
// functions of Do and Options.Events may call it, and so may a hook of Options.Server.
func (t *Twin) Start() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.closed:
		return ErrClosed
	case !t.waited:
		return fmt.Errorf("%w: only a twin with Options.WaitForStart waits for Start", ErrOptions)
	case !t.standing:
		return fmt.Errorf("%w: its clock is at %v", ErrStarted, t.nowLocked())
	}
	t.happenedLocked(Event{Kind: ClockStarted, Text: "the clock runs from zero on"})
	t.zeroLocked()
	return nil
}

// zeroLocked is the time zero. The clock stands there until all that begins at zero is in place,
// and runs from then on, so what that takes is no time of the scenario.
func (t *Twin) zeroLocked() {
	t.now, t.standing = 0, true
	t.againLocked()
	for _, state := range []bool{true, false} { // the order of ADR 0005, point 9: none of these is a restart or another project, see Fault.check
		for _, f := range t.faults {
			if (f.Kind == FaultStopState) == state && f.phase == phaseBefore && f.From == 0 && !f.done {
				t.openLocked(f)
			}
		}
	}
	t.standing, t.began = false, t.wall()
	t.wakeLocked()
}

// Now returns the time since [New], or since the last simulated restart: where [Twin.Advance]
// has moved the clock to, or in real time what has passed. With Options.WaitForStart it is the
// time since [Twin.Start], and zero before it.
func (t *Twin) Now() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.nowLocked()
}

func (t *Twin) nowLocked() time.Duration {
	if t.simulated || t.standing {
		return t.now // zero while it stands
	}
	return t.wall().Sub(t.began)
}

// wall is the clock on the wall.
func (t *Twin) wall() time.Time {
	if t.clock != nil {
		return t.clock()
	}
	return time.Now()
}

// Close ends the twin. No step begins any more, the context of each step that runs ends,
// and from here on nothing that a step sets is applied, whether it returns or not, and no
// other event happens. Then it ends the server with its listeners and connections. ctx does
// not bound that part: it is over soon, unless a listener or a connection of the program
// hangs in its own Close, and then it takes [server.Config].CloseTimeout. After that Close
// waits until every function of the program that the twin called has returned, or ctx has
// ended. So it can return later than ctx ends, by at most that timeout.
//
// It returns nil when no goroutine, timer or connection of the twin is left. Otherwise the
// error matches [ErrStillRunning] and names what still runs: Go has no way to stop a
// function that does not return, so a step has to watch [Step.Context].
// [Twin.AbandonedCallbacks] counts them.
//
// Close can be called again, to wait longer. The function of a step may call it, and so may
// Options.Events: it does not wait for the function that calls it, nor for others that are in
// Close at that moment. A goroutine that such a
// function started is not known as a part of it, and a hook of Options.Server is not either:
// when those wait for Close, that ends with ctx.
func (t *Twin) Close(ctx context.Context) error {
	id := t.self()
	inside := t.shut(id)
	if inside {
		defer t.leave(id)
	}
	err := t.srv.Close()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		still, done := t.running(inside)
		if done {
			return err
		}
		ended := ctx.Done()
		if still == "" {
			ended = nil // only code of this package runs, which ends at once
		}
		select {
		case <-ended:
			return errors.Join(err, fmt.Errorf("%w: %s: %w", ErrStillRunning, still, ctx.Err()))
		case <-tick.C:
		}
	}
}

// shut ends everything but the server. It returns true when the goroutine
// with this id runs a function that the twin called.
func (t *Twin) shut(id uint64) (inside bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	t.cancel()
	inside = t.observer.calling && same(t.observer.id, id) || t.inStepLocked(id)
	for _, k := range t.tasks {
		k.on = false
		if s := k.step; s != nil {
			var why error
			if k.once { // Do returns it
				why = ErrClosed
			}
			s.endLocked(why)
			s.leaveLocked()
		}
	}
	if inside {
		t.closers[id] = true
	}
	return inside
}

// leave is the end of Close on a goroutine.
func (t *Twin) leave(id uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.closers, id)
}

// ended is the end of a goroutine of the twin.
func (t *Twin) ended() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.active--
}

// running says which functions of the program have not returned, and whether no goroutine is
// left. A Close inside one of them does not wait for those that are in Close as well: they
// would wait for each other. A Close outside waits for all.
func (t *Twin) running(inside bool) (still string, done bool) {
	const most = 20
	abandoned := t.srv.AbandonedCallbacks()
	t.mu.Lock()
	defer t.mu.Unlock()
	var list []string
	more := 0
	for _, k := range t.tasks {
		if k.step == nil || k.step.in == nil || inside && t.closers[k.step.in.id] {
			continue
		}
		if len(list) == most {
			more++
			continue
		}
		if k.once {
			list = append(list, "a function of Do")
		} else {
			list = append(list, fmt.Sprintf("the step of task %.80q", k.name))
		}
	}
	if more > 0 {
		list = append(list, fmt.Sprintf("%d other steps", more))
	}
	if t.observer.calling && (!inside || !t.closers[t.observer.id]) {
		list = append(list, "Options.Events")
	}
	if abandoned > 0 {
		list = append(list, fmt.Sprintf("%d calls of a function of Options.Server or of the Close of a listener or connection", abandoned))
	}
	left := t.active
	if inside {
		left -= len(t.closers)
	}
	return strings.Join(list, " and "), abandoned == 0 && left == 0
}

// AbandonedCallbacks returns how many functions of the program still run whose result
// changes nothing any more: steps that were given up or stopped, and after [Twin.Close]
// every function that has not returned, with those of [server.Server.AbandonedCallbacks].
func (t *Twin) AbandonedCallbacks() int {
	n := t.srv.AbandonedCallbacks()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range t.tasks {
		if k.step != nil && k.step.over && k.step.in != nil {
			n++
		}
	}
	if t.closed && t.observer.calling {
		n++
	}
	return n
}
