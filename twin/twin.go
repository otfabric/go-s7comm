// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	// the context of [Twin.Close] ended.
	ErrStillRunning = errors.New("twin: still running")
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
	// understood.
	CodePage func(rune) (byte, bool)
	// ZeroUnknown makes the bytes of a start value zero that is not understood, and lists
	// it in [Report].Unused. Without it there is no twin.
	ZeroUnknown bool
	// BlockLengths makes the controller tell the length of its data blocks, list them and
	// say how many there are, also when no recording shows that a CPU of its family does.
	// Then an event says so. See the package documentation.
	BlockLengths bool
	// Events gets what happens in the twin, one event at a time and in order, on a
	// goroutine of its own. It must not wait for [Twin.Close].
	Events func(Event)
	Limits Limits
}

// AreaSizes are the sizes of the areas I, Q and M in bytes, and the number of timers and
// counters. One that is 0 reaches to the end of the last PLC tag in the area, and without
// a tag the controller does not have the area. The areas begin with zeros.
type AreaSizes struct {
	Inputs, Outputs, Markers int
	Timers, Counters         int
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
}

func (l Limits) filled() Limits {
	for _, f := range []struct {
		field *int
		usual int
	}{{&l.Blocks, 10_000}, {&l.BlockBytes, 16 << 20}, {&l.AreaBytes, 1 << 20}, {&l.Unused, 100_000}, {&l.ReportBytes, 64 << 20}} {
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

// Event is something that happened in the twin.
type Event struct {
	Kind EventKind
	Text string // what it is about
}

// EventKind says what happened.
type EventKind int

// BehaviourAssumed is a behaviour that an option turned on, and that no recording shows for
// the CPU family of the twin.
const BehaviourAssumed EventKind = 1

func (k EventKind) String() string {
	if k == BehaviourAssumed {
		return "BehaviourAssumed"
	}
	return fmt.Sprintf("EventKind(%d)", int(k))
}

// Twin is a simulated controller. Its methods may be called by several goroutines.
type Twin struct {
	srv    *server.Server
	report Report
	told   chan struct{} // closed when Options.Events has returned
}

// New makes a simulated controller from a project and, when there is one, its manifest,
// which names the CPU family and has numbers and offsets that the sources do not have.
// Nothing listens yet: use [Twin.Server] for that. Close the twin when it is no longer
// needed.
//
// The error matches [ErrIncomplete], [ErrLimit] or [ErrOptions]; or it is one of
// [project.Project.Layout], for a manifest that does not fit the project, or of package
// server.
func New(p *project.Project, m *project.Manifest, o Options) (*Twin, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: no project", ErrOptions)
	}
	c := &content{limits: o.Limits.filled()}
	c.left = c.limits.ReportBytes
	if err := c.place(p, m); err != nil {
		return nil, err
	}
	if err := c.reach(p, o.Areas); err != nil {
		return nil, err
	}
	if err := c.start(p, o.CodePage); err != nil {
		return nil, err
	}
	if len(c.report.Unused) > 0 && !o.ZeroUnknown {
		return nil, &IncompleteError{c.report.Unused}
	}
	if o.Identity == (model.DeviceInfo{}) {
		o.Identity = model.DeviceInfo{OrderNumber: Name, SystemName: Name, ModuleName: Name, ModuleType: Name}
	}
	var family project.Family
	if m != nil {
		family = m.Family
	}
	lengths := families[family].lengths.recorded

	s, err := server.New(o.Server)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOptions, err)
	}
	if err := c.fill(s, o.Identity, lengths || o.BlockLengths); err != nil {
		return nil, err
	}
	t := &Twin{srv: s, report: c.report, told: make(chan struct{})}
	if lengths || !o.BlockLengths || o.Events == nil {
		close(t.told)
		return t, nil
	}
	of := "a CPU of a family that is not given"
	if family != "" {
		of = "an " + string(family)
	}
	go t.tell(o.Events, Event{BehaviourAssumed, "it tells the length of its data blocks, lists them and says how many there are; no recording shows that " + of + " does"})
	return t, nil
}

// fill puts the content into a server, and closes the server when that fails.
func (c *content) fill(s *server.Server, identity model.DeviceInfo, lengths bool) error {
	if err := c.give(s, identity, lengths); err != nil {
		return errors.Join(err, s.Close())
	}
	return nil
}

func (c *content) give(s *server.Server, identity model.DeviceInfo, lengths bool) error {
	for _, b := range c.blocks {
		if err := s.RegisterDB(b.layout.Number, b.data, server.AreaOptions{ReadOnly: b.readOnly}); err != nil {
			return fmt.Errorf("twin: %s: %w", b.layout.Block, err)
		}
	}
	for _, a := range c.areas {
		if err := s.RegisterArea(a.area, make([]byte, a.size), server.AreaOptions{}); err != nil {
			return fmt.Errorf("twin: the area %s: %w", a.area, err)
		}
	}
	if err := s.SetIdentity(identity); err != nil {
		return fmt.Errorf("%w: Identity: %w", ErrOptions, err)
	}
	if !lengths {
		return nil
	}
	blocks, err := c.infos()
	return errors.Join(err, s.SetBlocks(blocks))
}

// tell calls a function of the program with an event. A panic in it ends the call only.
func (t *Twin) tell(events func(Event), e Event) {
	defer close(t.told)
	defer func() { _ = recover() }()
	events(e)
}

// Server returns the server of the controller: serve clients with [server.Server.Serve] or
// [server.Server.ListenAndServe], and read and set bytes with [server.Server.Read] and
// [server.Server.Write].
func (t *Twin) Server() *server.Server { return t.srv }

// Report says what of the project the twin does not have, or has with less. Look at it before you rely on
// the values.
func (t *Twin) Report() Report {
	return Report{slices.Clone(t.report.Omitted), slices.Clone(t.report.Limited), slices.Clone(t.report.Unused)}
}

// Close first ends the server with its listeners and connections. ctx does not bound that
// part: it is over soon, unless a listener or a connection of the program hangs in its
// own Close, and then it takes [server.Config].CloseTimeout. After that Close waits until
// every function of the program that the twin called has returned, or ctx has ended. So it
// can return later than ctx ends, by at most that timeout.
//
// It returns nil when no goroutine of the twin is left. Otherwise the error matches
// [ErrStillRunning] and says what still runs: Go has no way to stop a function that does
// not return.
//
// Close can be called again, to wait longer. A function that the twin called, such as
// Options.Events or a hook of Options.Server, must not wait for it.
func (t *Twin) Close(ctx context.Context) error {
	err := t.srv.Close()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		still := t.running()
		if still == "" {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, fmt.Errorf("%w: %s: %w", ErrStillRunning, still, ctx.Err()))
		case <-tick.C:
		}
	}
}

// running says which functions of the program have not returned.
func (t *Twin) running() string {
	var still []string
	select {
	case <-t.told:
	default:
		still = append(still, "Options.Events")
	}
	if n := t.srv.AbandonedCallbacks(); n > 0 {
		still = append(still, fmt.Sprintf("%d calls of a function of Options.Server or of the Close of a listener or connection", n))
	}
	return strings.Join(still, " and ")
}
