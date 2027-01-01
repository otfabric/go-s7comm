// SPDX-License-Identifier: MIT

package twin

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
)

// maker makes programs of projects, all with the same options. It does not change.
type maker struct {
	options Options
	limits  Limits
	page    *page
	family  project.Family
	known   behaviour
	lengths bool // it tells the length of its data blocks
	state   bool // it tells its CPU state
}

func newMaker(m *project.Manifest, o Options) *maker {
	k := &maker{options: o, limits: o.Limits.filled(), page: pageOf(o.CodePage)}
	if m != nil {
		k.family = m.Family
	}
	k.known = families[k.family]
	k.lengths = k.known.lengths.recorded || o.BlockLengths
	k.state = k.known.state.recorded || o.CPUState
	return k
}

func (k *maker) familyName() string {
	if k.family == "" {
		return "a CPU of a family that is not given"
	}
	return "an " + string(k.family)
}

// program is a project as the twin has it: what is where, with which values, and what the
// scenario does with them. Nothing changes it.
type program struct {
	*store
	// content has the start values, with those of the scenario. Keep has the bits that a
	// simulated restart leaves as they are.
	content server.Content
	bytes   int // of content
	signals []form
	report  Report
}

// first makes the program of New, for which every name of the scenario has to fit.
func (k *maker) first(p *project.Project, m *project.Manifest) (*program, error) {
	return k.program(p, m, true)
}

// other makes a program that takes the place of another one.
func (k *maker) other(p *project.Project, m *project.Manifest) (*program, error) {
	family := project.Family("")
	if m != nil {
		family = m.Family
	}
	if family != k.family {
		return nil, fmt.Errorf("%w: the manifest is for the family %q, and the simulated controller is of the family %q", ErrOptions, family, k.family)
	}
	g, err := k.program(p, m, false)
	if err != nil {
		return nil, err
	}
	// A server of its own says whether it takes the content: later nothing can go wrong.
	s, _ := server.New(server.Config{}) // there is nothing in it that could be wrong
	return g, errors.Join(s.Replace(g.content), s.Close())
}

func (k *maker) program(p *project.Project, m *project.Manifest, strict bool) (*program, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: no project", ErrOptions)
	}
	c := &content{limits: k.limits, left: k.limits.ReportBytes}
	if err := c.place(p, m); err != nil {
		return nil, err
	}
	if err := c.reach(p, k.options.Areas); err != nil {
		return nil, err
	}
	if err := c.start(p, k.options.CodePage); err != nil {
		return nil, err
	}
	if len(c.report.Unused) > 0 && !k.options.ZeroUnknown {
		return nil, &IncompleteError{c.report.Unused}
	}
	if err := c.retain(p, k.options.Retentive); err != nil {
		return nil, err
	}
	g := &program{store: newStore(p, c, k.page)}
	var err error
	if g.content, err = c.all(k.lengths); err != nil {
		return nil, err
	}
	if s := k.options.Scenario; s != nil {
		if err := s.fit(g, c, strict); err != nil {
			return nil, err
		}
	}
	for _, a := range g.content.Areas {
		g.bytes += len(a.Data)
	}
	g.report = c.report
	return g, nil
}

// fill gives a new server all that the controller has. With an error the server is closed.
func (k *maker) fill(s *server.Server, g *program) error {
	identity := k.options.Identity
	if identity == (model.DeviceInfo{}) {
		identity = model.DeviceInfo{OrderNumber: Name, SystemName: Name, ModuleName: Name, ModuleType: Name}
	}
	err := s.Replace(g.content)
	if err != nil {
		err = fmt.Errorf("twin: %w", err)
	} else if err = s.SetIdentity(identity); err != nil {
		err = fmt.Errorf("%w: Identity: %w", ErrOptions, err)
	}
	if err != nil {
		err = errors.Join(err, s.Close())
	}
	return err
}

// fresh is the content without what a restart keeps.
func (g *program) fresh() server.Content {
	c := g.content
	c.Areas = slices.Clone(c.Areas)
	for i := range c.Areas {
		c.Areas[i].Keep = nil
	}
	return c
}

// SimulateRestart simulates a restart of the controller. It is a model of this package, after
// what the words of the project mean, and was not compared with a CPU:
//
//   - every connection ends;
//   - values that the project declares as retentive stay, and so do the markers, timers and
//     counters of Options.Retentive. All others have the start values that they had after [New].
//     Report.Assumed has the data blocks of which the export does not say what is retentive;
//   - the clock is at zero. What was due after this moment in the old time does not come, and
//     signals, tasks and the times of faults begin again. Before [Twin.Start] it stands there;
//   - the CPU state is RUN, unless a [FaultStopState] is there. A step that runs is ended, and
//     nothing of it applied. A task that failed runs again, but none that [Task.Stop] stopped.
//     These three are a choice of this package.
//
// Not modelled are the kinds of restart that the CPU families have, a memory reset, a
// download, the size of the retentive memory, and what a loss of power does to a write that is
// under way.
//
// What a program added to [Twin.Server] itself is gone. An event tells of the restart. The error
// matches [ErrClosed].
func (t *Twin) SimulateRestart() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return ErrClosed
	}
	t.passLocked()
	t.restartLocked()
	return nil
}

func (t *Twin) restartLocked() {
	t.happenedLocked(Event{Kind: SimulatedRestart, Text: "a simulated restart: retentive values stay, all others have their start values, and the clock begins at zero"})
	t.replaceLocked(t.has, t.has.content, true)
	t.stop = false
	for _, f := range t.faults {
		if f.begun && !f.byCount && f.From > 0 { // its time comes again
			t.endLocked(f)
		}
	}
	t.showLocked()
	t.until -= t.now
	t.now, t.began = 0, time.Now()
	for _, k := range t.tasks {
		k.next = 0
		k.on, k.failed = k.on || k.failed, false
	}
	for _, f := range t.faults {
		if !f.begun {
			t.placeLocked(f)
		}
	}
	t.wakeLocked()
}

// ChangeProject gives the simulated controller another project at one moment, while clients are
// connected. A request has the old project or the new one, and never a part of both, also when it
// has several items. The connections stay, and nothing tells a client: that is what the layout
// marker and the lengths of the data blocks are for (ADR 0004).
//
// No value is carried over, also no retentive one. Every value is the one that [New] would
// give it, with those of the scenario. What a real controller keeps in a download depends on
// things that are not in an export, and is not modelled.
//
// It is whole or nothing: a project that New would refuse with these options is refused with
// the same error, and the old one stays. The manifest has to be for the same CPU family. But
// for a name that the new project does not have, or whose value does not fit there, the
// signal, the value or the part of the fault is left out: Report.Missing has them, and an
// event tells how many there are.
//
// The clock, the tasks and the faults go on. A step that runs at that moment applies nothing,
// and is no failure. One that uses a name that is not there any more fails. What a program
// added to [Twin.Server] itself is gone.
//
// It reads the project before it takes a lock, on the goroutine of the caller, which is where
// Options.CodePage is called too.
func (t *Twin) ChangeProject(p *project.Project, m *project.Manifest) error {
	next, err := t.made.other(p, m)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return ErrClosed
	}
	t.passLocked()
	t.changeLocked(next)
	return nil
}

func (t *Twin) changeLocked(next *program) {
	t.replaceLocked(next, next.fresh(), false)
	missing := next.report.Missing
	for _, f := range t.faults {
		for _, m := range f.find(next) {
			missing = append(missing, Missing{Name: m.name, For: "fault " + f.Name, Why: m.err.Error()})
		}
	}
	next.report.Missing = missing
	t.happenedLocked(Event{Kind: ProjectChanged, Text: "every value is a start value of the other project"})
	if len(missing) > 0 {
		t.happenedLocked(Event{Kind: NamesMissing, Text: fmt.Sprintf("the project does not have %d names of the scenario or of faults, or not with a type that fits; Report.Missing has them, and the first is %.80q", len(missing), missing[0].Name)})
	}
}

// replaceLocked puts a content in the place of that of now, and ends the steps that began
// with the old one.
func (t *Twin) replaceLocked(g *program, c server.Content, disconnect bool) {
	c.Disconnect = disconnect
	_ = t.srv.Replace(c) // the server of New, or one that maker.other made, took it before
	t.has = g
	for _, k := range t.tasks {
		s := k.step
		switch {
		case s == nil:
		case k.once && s.in == nil: // it has not begun, and so it begins with this one
			s.has = g
		case k.once:
			s.endLocked(ErrReplaced)
		default:
			s.endLocked(nil)
		}
	}
}

// all returns the content for a server.
func (c *content) all(lengths bool) (server.Content, error) {
	var out server.Content
	for _, b := range c.blocks {
		if n := b.layout.Number; n < 1 || n > math.MaxUint16 {
			return out, fmt.Errorf("twin: %s: %w: a data block with the number %d", b.layout.Block, server.ErrUnknownArea, n)
		}
		out.Areas = append(out.Areas, server.AreaData{Area: server.AreaDB, DB: b.layout.Number, Data: b.data, Keep: b.keep, Options: server.AreaOptions{ReadOnly: b.readOnly}})
	}
	for _, a := range c.areas {
		out.Areas = append(out.Areas, server.AreaData{Area: a.area, Data: make([]byte, a.size), Keep: a.keep})
	}
	var err error
	if lengths {
		out.Blocks, err = c.infos()
	}
	return out, err
}
