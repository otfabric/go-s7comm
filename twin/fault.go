// SPDX-License-Identifier: MIT

package twin

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

// FaultKind is something that goes wrong. The first six happen to requests, and the others to
// the simulated controller.
type FaultKind int

const (
	// FaultRefuse answers items with Fault.Code, and does nothing with them. A request
	// that is no Read Var and no Write Var has no items, and this is no fault for it.
	FaultRefuse = FaultKind(server.FaultRefuse)
	// FaultDelay answers after Fault.Delay. What the client asked for is done at once, and
	// its next requests on the same connection wait.
	FaultDelay = FaultKind(server.FaultDelay)
	// FaultSilence does nothing, and never answers.
	FaultSilence = FaultKind(server.FaultSilence)
	// FaultLoseAnswer does what the client asked for, and never answers: the client cannot
	// know that a write took effect.
	FaultLoseAnswer = FaultKind(server.FaultLoseAnswer)
	// FaultDisconnect ends the connection, and does nothing else.
	FaultDisconnect = FaultKind(server.FaultDisconnect)
	// FaultCutAnswer does what the client asked for, and ends the connection in the middle
	// of the answer.
	FaultCutAnswer = FaultKind(server.FaultCutAnswer)

	// FaultUnreachable ends every connection, and closes each new one at once, until the
	// fault ends.
	FaultUnreachable FaultKind = 7
	// FaultRestart is [Twin.SimulateRestart].
	FaultRestart FaultKind = 8
	// FaultStopState shows the CPU state STOP until the fault ends: see [Twin.SetCPUState],
	// which says what that does not do.
	FaultStopState FaultKind = 9
	// FaultProject is [Twin.ChangeProject] with Fault.Project and Fault.Manifest. It
	// happens once.
	FaultProject FaultKind = 10
)

// faultNames are those of a scenario, which has no other project.
var faultNames = map[FaultKind]string{
	FaultRefuse: "refuse", FaultDelay: "delay", FaultSilence: "silence", FaultLoseAnswer: "lose answer", FaultDisconnect: "disconnect", FaultCutAnswer: "cut answer",
	FaultUnreachable: "unreachable", FaultRestart: "restart", FaultStopState: "stop", FaultProject: "another project",
}

func (k FaultKind) String() string {
	if name, ok := faultNames[k]; ok {
		return name
	}
	return fmt.Sprintf("FaultKind(%d)", int(k))
}

// ofRequest reports whether the fault happens to a request, and not to the controller.
func (k FaultKind) ofRequest() bool { return k <= FaultCutAnswer }

// Fault is something that goes wrong, as in a plant. Symbols, Areas and Operations say which
// requests it is for, From and Until when, After and Times how often. The zero value of all of them
// is every request, from now on.
//
// A fault of the controller itself (FaultUnreachable and those after it) comes at From. With
// Operations, Symbols, Areas, After or Times it comes with a request instead: the first one on
// any connection that has After such requests before it, in the time from From to Until. Then it
// comes once.
type Fault struct {
	// Name is for [Twin.EndFault] and for events. No other fault has it.
	Name string
	Kind FaultKind
	// Code is the item return code of FaultRefuse, such as wire.RetCodeAccessFault.
	Code byte
	// Delay is that of FaultDelay. It passes in real time, also with simulated time: the
	// client has a real clock.
	Delay time.Duration
	// Symbols are names of values, as for [Get], and of data blocks. The fault is for the
	// items of a request that have a bit of one of them.
	Symbols []string
	// Areas are whole ones: every data block for AreaDB. One that the twin does not have is
	// one too: a client that asks for it gets the fault, in place of the answer that there is
	// no such object.
	Areas []server.Area
	// Operations are read, write and the others; none is any. Setup Communication, with which
	// a client begins, is one of the others.
	Operations []server.Operation
	// From and Until are times of [Twin.Now]; zero for Until is no end. They come again
	// after a simulated restart, since the clock is at zero then. Before [Twin.Start] no time has
	// come, also not zero.
	From, Until time.Duration
	// After is how many requests that fit a client sends before the fault, and Times to how
	// many it happens then; 0 is all. They are counted for each connection, so that one client
	// changes nothing for another. A client that connects again begins at zero. Requests
	// before From are not counted, and so none before [Twin.Start].
	After, Times int
	// Project and Manifest are those of FaultProject.
	Project  *project.Project
	Manifest *project.Manifest
}

// fault is one that was set. Twin.mu guards it.
type fault struct {
	Fault
	places  []place
	scoped  bool     // it has places, or had some that the project does not have any more
	byCount bool     // of the controller, and a request brings it
	next    *program // of FaultProject, until it is there
	phase   phase
	begun   bool // it is there; one that a request brings is there after that
	done    bool // it does not come again: a request has brought it, or its project is there
	hits    uint64
}

// place is what a fault is for: bits of an area.
type place struct {
	area     server.Area
	db       int // 0 is every data block
	from, to int // in bits; to is 0 for all of it
}

func (p place) has(i server.FaultItem) bool {
	if i.Area != p.area || p.db != 0 && i.DB != p.db {
		return false
	}
	if p.to == 0 {
		return true
	}
	from, to := 8*i.Start, 8*(i.Start+i.Size)
	if i.Bit >= 0 {
		from += i.Bit
		to = from + 1
	}
	return from < p.to && p.from < to
}

// SetFault begins a fault, or one whose time comes. It replaces the one with its name, and
// counts from the start. Of several faults for one request, the one that was set first happens,
// and the others do not count it; a fault of the controller that comes with the request goes
// before.
//
// It happens to requests that come after SetFault returned. When it begins, each time that
// it happens to a request and when it ends there is an [Event], so a test can see that it was
// there. What a time in the past means:
//
//   - one whose time From is over begins now;
//   - when Until is over too, it does not come, and there is no event;
//   - a restart or another project that no request brings does not come either when From is over:
//     it is for that moment. One that a request brings comes with the next one that fits.
//
// The last two come when the clock reaches From again, after a simulated restart. In real time
// the clock goes on between a call of [Twin.Now] and this one. A fault of a scenario, or one
// that is set before [Twin.Start], is never in the past: a machine that stalls makes it late,
// and both its events come.
//
// An error matches [ErrFault] or [ErrLimit], and changes nothing.
//
// The twin uses [server.Server.SetFaults] and [server.Server.SetReachable] of its server for
// this: do not call them.
func (t *Twin) SetFault(f Fault) error {
	if err := f.check(); err != nil {
		return err
	}
	f.Symbols, f.Areas, f.Operations = slices.Clone(f.Symbols), slices.Clone(f.Areas), slices.Clone(f.Operations)
	var next *program
	if f.Kind == FaultProject {
		var err error
		if next, err = t.made.other(f.Project, f.Manifest); err != nil {
			return fmt.Errorf("%w %.80q: %w", ErrFault, f.Name, err)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return ErrClosed
	}
	t.passLocked()
	return t.setFaultLocked(f, next)
}

// counted reports whether something in it is about requests.
func (f *Fault) counted() bool {
	return len(f.Symbols)+len(f.Areas)+len(f.Operations) > 0 || f.After > 0 || f.Times > 0
}

// check says what is wrong with a fault, whatever the project is.
func (f *Fault) check() error {
	why := ""
	switch k := f.Kind; {
	case f.Name == "":
		why = "it needs a name"
	case faultNames[k] == "":
		why = fmt.Sprintf("there is no kind %d", int(k))
	case (k == FaultRefuse) != (f.Code != 0) || f.Code == wire.RetCodeSuccess:
		why = "a code is for a request that is refused, and only for that; 0xFF refuses nothing"
	case (k == FaultDelay) != (f.Delay != 0) || f.Delay < 0 || f.Delay > maxTime:
		why = "a delay is for an answer that comes late, and only for that"
	case f.From < 0 || f.From > maxTime || f.Until < 0 || f.Until > maxTime || f.Until != 0 && f.Until <= f.From:
		why = fmt.Sprintf("it ends before it begins, or its times are not in 0s to %v", maxTime)
	case f.After < 0 || f.Times < 0:
		why = "it is counted in negative numbers"
	case !k.ofRequest() && f.Times > 1:
		why = "a request brings it once"
	case (k == FaultRestart || k == FaultProject) && !f.counted() && (f.From < MinPeriod || f.Until != 0):
		why = fmt.Sprintf("it needs a time of %v or more in From and has no Until, or a request that brings it; without either, call the method of the twin", MinPeriod)
	case (k == FaultProject) != (f.Project != nil) || k != FaultProject && f.Manifest != nil:
		why = "a project is for the kind \"another project\", and only for that"
	case slices.ContainsFunc(f.Operations, func(o server.Operation) bool { return o < server.OperationRead || o > server.OperationOther }):
		why = "there is no such operation"
	default:
		return nil
	}
	return fmt.Errorf("%w %.80q: %s", ErrFault, f.Name, why)
}

func (t *Twin) setFaultLocked(v Fault, next *program) error {
	if v.Kind == FaultStopState && !t.made.state {
		return fmt.Errorf("%w %.80q: %w", ErrFault, v.Name, t.made.noState())
	}
	f := &fault{Fault: v, next: next, scoped: len(v.Symbols)+len(v.Areas) > 0, byCount: !v.Kind.ofRequest() && v.counted()}
	f.Project, f.Manifest = nil, nil // next has what is needed of them
	if missing := f.find(t.has); len(missing) > 0 {
		return fmt.Errorf("%w %.80q: %w", ErrFault, v.Name, missing[0].err)
	}
	at, count, names, projects := -1, 1, v.names(), 0
	if next != nil {
		projects = 1
	}
	for i, other := range t.faults {
		if other.Name == v.Name {
			at = i
			continue
		}
		count++
		names += other.names()
		if other.next != nil {
			projects++
		}
	}
	for _, x := range []struct {
		n, most int
		name    string
	}{{count, t.limits.Faults, "Faults"}, {names, t.limits.FaultNames, "FaultNames"}, {projects, t.limits.Projects, "Projects"}} {
		if x.n > x.most {
			return fmt.Errorf("%w: more than the %d of Limits.%s", ErrLimit, x.most, x.name)
		}
	}
	if at >= 0 {
		t.endLocked(t.faults[at])
		t.faults[at] = f
	} else {
		t.faults = append(t.faults, f)
	}
	t.placeLocked(f)
	t.srv.SetFaults(t.decide)
	t.wakeLocked()
	return nil
}

// names counts what each request is compared with.
func (f *Fault) names() int { return len(f.Symbols) + len(f.Areas) + len(f.Operations) }

// absent is a name that the project does not have.
type absent struct {
	name string
	err  error
}

// find finds the places of a fault in a project, and returns the names that it does not have.
func (f *fault) find(p *program) (missing []absent) {
	f.places = nil
	for _, a := range f.Areas {
		if !slices.ContainsFunc(units, func(u unit) bool { return u.area == a }) && a != server.AreaDB {
			missing = append(missing, absent{a.String(), fmt.Errorf("%w: there is no area %d", ErrValue, a)})
			continue
		}
		f.places = append(f.places, place{area: a})
	}
	for _, name := range f.Symbols {
		at, err := p.place(name)
		if err != nil {
			missing = append(missing, absent{name, err})
			continue
		}
		f.places = append(f.places, at)
	}
	return missing
}

// place returns where a value or a data block with this name is.
func (s *store) place(name string) (place, error) {
	v, err := s.find(name)
	if err == nil {
		from := int(v.at)
		if v.typ.Bool() {
			return place{v.area, v.db, from, from + 1}, nil
		}
		return place{v.area, v.db, from, from + 8*v.size}, nil
	}
	if b := s.p.Block(tagName(name)); b != nil && s.numbers[b.Name] > 0 {
		return place{area: server.AreaDB, db: s.numbers[b.Name]}, nil
	}
	return place{}, err
}

// EndFault ends a fault, and returns to how many requests it happened, or how often it came. ok is
// false when there is none with that name. An answer that is late already stays late.
func (t *Twin) EndFault(name string) (times uint64, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, false
	}
	t.passLocked()
	for i, f := range t.faults {
		if f.Name == name {
			t.endLocked(f)
			t.faults = slices.Delete(t.faults, i, i+1)
			t.wakeLocked()
			return f.hits, true
		}
	}
	return 0, false
}

// FaultCount returns to how many requests a fault happened, or how often it came. It is 0 when
// there is none with that name.
func (t *Twin) FaultCount(name string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, f := range t.faults {
		if f.Name == name {
			return f.hits
		}
	}
	return 0
}

// SetCPUState sets the state that the simulated controller shows to a client that asks for it:
// model.CPUStateStop or model.CPUStateRun, which it has at the beginning. An event tells of a
// change. It shows STOP too as long as there is a [FaultStopState].
//
// Nothing else changes: that a real controller in STOP does something else with a read or a
// write is not recorded here. In particular the steps and signals of the twin go on, and so
// does the clock. Package twin of go-ads stops its tasks there. To stop one here, use
// [Task.Stop].
//
// Only S7-300 and S7-400 CPUs are recorded answering that question. For another family the
// error matches [ErrOptions], unless Options.CPUState is set: no client would see a
// difference.
func (t *Twin) SetCPUState(s model.CPUState) error {
	if s != model.CPUStateStop && s != model.CPUStateRun {
		return fmt.Errorf("%w: the state %v; there are STOP and RUN", ErrOptions, s)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.closed:
		return ErrClosed
	case !t.made.state:
		return t.made.noState()
	}
	t.passLocked()
	t.stop = s == model.CPUStateStop
	t.showLocked()
	return nil
}

func (m *maker) noState() error {
	return fmt.Errorf("%w: the twin does not tell its CPU state, since no recording shows that %s does; Options.CPUState turns it on", ErrOptions, m.familyName())
}

// anyLocked reports whether there is a fault of a kind now.
func (t *Twin) anyLocked(k FaultKind) bool {
	return slices.ContainsFunc(t.faults, func(f *fault) bool { return f.Kind == k && f.begun })
}

// showLocked gives the server the CPU state, and whether it can be reached.
func (t *Twin) showLocked() {
	if stop := t.stop || t.anyLocked(FaultStopState); stop != t.shown {
		t.shown = stop
		state := model.CPUStateRun
		if stop {
			state = model.CPUStateStop
		}
		_ = t.srv.SetCPUState(state, t.stampLocked()) // both are states, and the time is in its range
		t.happenedLocked(Event{Kind: CPUStateChanged, Text: "the CPU state shown is " + state.String()})
	}
	if gone := t.anyLocked(FaultUnreachable); gone != t.gone {
		t.gone = gone
		t.srv.SetReachable(!gone)
	}
}

// stampLocked is the time of a CPU state. In simulated time it is after the first one that the
// type has, so that it is the same in every run.
func (t *Twin) stampLocked() time.Time {
	if t.simulated {
		return time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC).Add(t.now)
	}
	return time.Now()
}

// phase says where the clock is in the times of a fault.
type phase int

const (
	phaseBefore phase = iota // From
	phaseIn
	phaseAfter // Until, or the moment of one that has no length
)

// moment reports whether a fault comes at a time and is over at once.
func (f *fault) moment() bool {
	return (f.Kind == FaultRestart || f.Kind == FaultProject) && !f.byCount
}

// placeLocked puts a fault where the clock is, and begins it when it is there now.
func (t *Twin) placeLocked(f *fault) {
	switch now := t.nowLocked(); {
	case t.standing || now < f.From:
		f.phase = phaseBefore
	case f.moment() || f.Until > 0 && now >= f.Until:
		f.phase = phaseAfter
	default:
		t.openLocked(f)
	}
}

// againLocked puts the faults where they are at the time zero. It does not look at the clock: a
// machine that stalls here makes them late, and none of them is lost.
func (t *Twin) againLocked() {
	for _, f := range t.faults {
		switch {
		case f.begun: // it goes on
		case t.standing || f.From > 0:
			f.phase = phaseBefore
		default:
			t.openLocked(f)
		}
	}
}

// openLocked is the time From of a fault.
func (t *Twin) openLocked(f *fault) {
	f.phase = phaseIn
	if f.moment() {
		f.phase = phaseAfter
	}
	if !f.byCount && !f.done {
		t.beginFaultLocked(f)
	}
}

func (t *Twin) beginFaultLocked(f *fault) {
	t.happenedLocked(Event{Kind: FaultBegan, Fault: f.Name, Text: f.Kind.String()})
	if !f.Kind.ofRequest() {
		f.hits++
	}
	switch f.Kind {
	case FaultRestart:
		t.restartLocked()
	case FaultProject:
		next := f.next
		f.next, f.done = nil, true // it is the project of the twin now
		t.changeLocked(next)
	default:
		f.begun = true
		t.showLocked()
	}
}

// endLocked ends a fault, when it is there.
func (t *Twin) endLocked(f *fault) {
	if f.begun {
		f.begun = false
		t.happenedLocked(Event{Kind: FaultEnded, Fault: f.Name, Text: f.Kind.String()})
		t.showLocked()
	}
}

// edge is the time at which a fault begins or ends.
type edge struct {
	at    time.Duration
	order order
	f     *fault
}

// edgeLocked returns the edge that comes next, or none.
func (t *Twin) edgeLocked() (next edge) {
	for _, f := range t.faults {
		var e edge
		switch {
		case f.phase == phaseBefore && !f.done:
			e = edge{f.From, orderBegin, f}
		case f.phase == phaseIn && f.Until > 0:
			e = edge{f.Until, orderEnd, f}
		default:
			continue
		}
		switch { // these are what happens to the controller
		case f.Kind == FaultStopState:
			e.order = orderState
		case !f.moment(): // when a request brings it, only its time begins or ends here
		case f.Kind == FaultProject:
			e.order = orderProject
		default:
			e.order = orderRestart
		}
		if next.f == nil || e.at < next.at || e.at == next.at && e.order < next.order {
			next = e
		}
	}
	return next
}

// crossLocked is the moment of an edge. The clock is there.
func (t *Twin) crossLocked(e edge) {
	if e.f.phase == phaseBefore {
		t.openLocked(e.f)
		return
	}
	e.f.phase = phaseAfter
	t.endLocked(e.f)
}

// passLocked lets happen what is due by now in real time. In simulated time Advance does that.
func (t *Twin) passLocked() {
	if t.simulated || t.standing {
		return
	}
	for e := t.edgeLocked(); e.f != nil && e.at <= t.nowLocked(); e = t.edgeLocked() {
		t.crossLocked(e)
		if e.order == orderRestart {
			return // the moment is over, and whoever waits for the next one looks again
		}
	}
}

// costLocked is what an edge costs of Limits.Steps.
func (t *Twin) costLocked(f *fault) int {
	if !f.moment() {
		return 1
	}
	bytes := t.has.bytes
	if f.Kind == FaultProject {
		bytes = f.next.bytes
	}
	return 1 + bytes>>10 + len(t.tasks) + len(t.faults)
}

// decide tells the server what happens to a request.
func (t *Twin) decide(r server.FaultRequest) server.Fault {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return server.Fault{}
	}
	t.passLocked()
	counts, _ := (*r.State).(map[*fault]int)
	if counts == nil {
		counts = map[*fault]int{}
		*r.State = counts
	}
	if len(counts) > t.limits.Faults { // some were replaced or ended
		maps.DeleteFunc(counts, func(f *fault, _ int) bool { return !slices.Contains(t.faults, f) })
	}
	for _, ofRequest := range []bool{false, true} {
		for _, f := range t.faults {
			if f.Kind.ofRequest() != ofRequest || f.phase != phaseIn || f.done || !ofRequest && !f.byCount {
				continue
			}
			items, ok := f.fits(&r)
			if !ok || !f.countsNow(counts) {
				continue
			}
			if !ofRequest {
				f.done = true
				t.beginFaultLocked(f)
				if f.Kind == FaultRestart || f.Kind == FaultUnreachable {
					return server.Fault{Kind: server.FaultDisconnect} // as all other connections
				}
				continue
			}
			f.hits++
			t.happenedLocked(Event{Kind: FaultHappened, Fault: f.Name, Conn: r.Conn, Text: f.Kind.String()})
			return server.Fault{Kind: server.FaultKind(f.Kind), Code: f.Code, Items: items, Delay: f.Delay}
		}
	}
	return server.Fault{}
}

// fits reports whether a request is one that the fault is for, and which items of it are.
func (f *fault) fits(r *server.FaultRequest) (items []int, ok bool) {
	if len(f.Operations) > 0 && !slices.Contains(f.Operations, r.Operation) {
		return nil, false
	}
	if !f.scoped {
		return nil, f.Kind != FaultRefuse || len(r.Items) > 0
	}
	for _, i := range r.Items {
		if slices.ContainsFunc(f.places, func(p place) bool { return p.has(i) }) {
			items = append(items, i.Index)
		}
	}
	return items, len(items) > 0
}

// countsNow counts a request of a connection, and reports whether the fault is for it.
func (f *fault) countsNow(counts map[*fault]int) bool {
	switch n := counts[f]; {
	case n < f.After:
		counts[f]++
		return false
	case f.Times == 0 || !f.Kind.ofRequest():
		return true
	case n-f.After >= f.Times:
		return false
	}
	counts[f]++
	return true
}
