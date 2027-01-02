// SPDX-License-Identifier: MIT

package typed

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
)

var (
	// ErrMarker: the data block of the controller does not carry the marker of the
	// layout, and of the restrictions, that the code was made from.
	ErrMarker = errors.New("typed: not the layout marker of the project")
	// ErrNotAuthorized: the function of the Writer refused the write, or there is none, or
	// its answer got old: the error then matches ErrAuthorizationExpired too.
	ErrNotAuthorized = errors.New("typed: the write is not authorized")
	// ErrAuthorizationExpired: the function of the Writer permitted the write, and the
	// answer got old before the write was sent: see NewWriter. Nothing was sent. It comes
	// with ErrNotAuthorized, and is no refusal by the function: ask again with Write.
	ErrAuthorizationExpired = errors.New("typed: the authorization is from before")
	// ErrUnresolved: nobody knows whether an earlier write of the value with this
	// Writer was carried out. See Writer.Resolve.
	ErrUnresolved = errors.New("typed: the outcome of an earlier write is unknown")
)

// Outcome is what is known about a write.
type Outcome string

const (
	// OutcomeAcknowledged: the controller reported success. It does not say that the
	// value is still there, that the program of the PLC uses it, or that the process
	// is in a safe state.
	OutcomeAcknowledged Outcome = "acknowledged"
	// OutcomeRefused: the controller rejected the write.
	OutcomeRefused Outcome = "refused"
	// OutcomeUnknown: the write was sent, and nothing says whether it was carried
	// out: no answer came, or one that cannot be used. The error matches
	// client.ErrOutcomeUnknown. The Writer sends no other write of this value before
	// Writer.Resolve: read the value back first.
	OutcomeUnknown Outcome = "unknown"
	// OutcomeNotSent: no write was sent.
	OutcomeNotSent Outcome = "not-sent"
)

// Operation is a write that somebody has to authorize.
type Operation struct {
	Name  string // in the PLC, as Writable.Name
	Block Block
	At    string // the byte and the bit in the data block, such as 6.0
	Type  string // in the PLC, such as Real
	Value any    // of the Go type
}

// Writer writes values to one controller. It is safe for concurrent use, and makes
// one write after the other. The zero Writer writes nothing.
type Writer struct {
	c         *client.Client
	authorize func(context.Context, Operation) error
	turn      chan struct{}
	age       time.Duration

	mu         sync.Mutex
	unresolved map[string]bool
	changes    map[string]uint64
}

// authorizationAge is how long a write may take until it is sent after the function of the
// Writer has answered. An authorization says that the value may be written now.
const authorizationAge = 10 * time.Second

// NewWriter returns a Writer for a client. It calls authorize for every write, before
// anything is sent, and an error from it refuses the write. This is where a program
// decides whether this value may be written now: that the layout fits, which this
// package checks, does not say that. With a nil authorize nothing can be written.
//
// A Writer remembers the values with an unknown outcome, and it alone does. Another
// Writer, also one for the same client, knows nothing of them and writes. So does the
// same program after a restart. Make one Writer for each controller and keep it as long
// as the program runs. A program that must remember for longer has to do that itself.
//
// authorize runs on the goroutine of the write and holds up no other one. The checks
// of the data block come after it, so it can take its time, for example to ask
// somebody.
//
// What it says is for the moment in which it was asked. The write is not sent, and the
// error matches ErrAuthorizationExpired, when another write of the same value was sent or
// tried since authorize was called, when Resolve was called for it since then, or when
// more than 10 seconds have passed since the answer, also when the computer slept in
// between. They count until the write is sent: the wait for its turn and the checks of the
// data block are in them. Call Write again, which asks again. So a value that something
// else writes all the time with this Writer cannot be written by a person who takes longer
// to answer than the time between two of these writes: stop the other one first. And a
// long queue of slow writes runs into the 10 seconds, also when every value in it is
// another one.
func NewWriter(c *client.Client, authorize func(context.Context, Operation) error) *Writer {
	return &Writer{c: c, authorize: authorize, turn: make(chan struct{}, 1), age: authorizationAge, unresolved: map[string]bool{}, changes: map[string]uint64{}}
}

// Unresolved returns the names of the values that had a write with an unknown outcome,
// sorted.
func (w *Writer) Unresolved() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var names []string
	for name := range w.unresolved {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Resolve permits writes of a value again after one with an unknown outcome. Call it
// when you have found out what happened, for example from what the PLC reports. It
// checks nothing: a value that was read back can also be an old one that is equal, or
// one that the program of the PLC has set since.
func (w *Writer) Resolve(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.unresolved, name)
	if w.changes != nil { // the zero Writer has no writes
		w.changes[name]++
	}
}

// changed returns how often something happened to a value that an authorization from
// before does not know of: a write that was sent or tried, or a call of Resolve. The
// names stay for as long as the Writer does.
func (w *Writer) changed(name string) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.changes[name]
}

// begin counts a write that is about to be sent, when nothing else was counted since
// asked, and the answer given is not too old. This is the last look: nothing comes between
// it and the count.
func (w *Writer) begin(name string, asked uint64, given time.Time) error {
	if err := w.fresh(given); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.changes[name] != asked {
		return errOvertaken
	}
	w.changes[name]++
	return nil
}

var errOvertaken = fmt.Errorf("%w: %w: another write of this value was sent or tried, or Resolve was called, since the function was asked", ErrNotAuthorized, ErrAuthorizationExpired)

func (w *Writer) resolved(name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unresolved[name] {
		return ErrUnresolved
	}
	return nil
}

// Writable is a value of an elementary type that can be written. Only generated code
// should make one: package gen has compared the place with the project, and found
// nothing there that restricts the value.
type Writable[T any] struct {
	value ReadOnly[T]
	text  string // its type
}

// WritableMember returns a value in a data block that carries a layout marker. path
// has the names of members and the indexes of arrays on the way to it, as the PLC
// counts them. at is its place in the data block, which has to be the one that the
// path leads to.
//
// The layout has to be a verified one. The marker itself cannot be written.
func WritableMember[T, B any](block ReadOnly[B], at string, path ...any) Writable[T] {
	w := Writable[T]{value: ReadOnly[T]{name: block.name, block: block.block, area: block.area, err: block.err}}
	r := &w.value
	fail := func(format string, args ...any) Writable[T] {
		if r.err == nil {
			r.err = fmt.Errorf(format, args...)
		}
		return w
	}
	switch {
	case r.err != nil || block.plan == nil:
		return w
	case !block.whole:
		return fail("not a whole data block")
	case block.block.Layout != string(project.StateVerified):
		return fail("a layout that is %s and not verified", block.block.Layout)
	case !marked(block.plan, block.block):
		return fail("a data block without a %s at its end", marker.Name)
	case len(path) == 0:
		return fail("a data block as one value")
	}
	p, bits := block.plan, 0
	d := decoder{path: []part{{name: block.name}}}
	for _, step := range path {
		switch step := step.(type) {
		case string:
			i := slices.IndexFunc(p.fields, func(f field) bool { return f.name == step })
			if i < 0 {
				return fail("no member %q", step)
			}
			bits += p.fields[i].at
			p = p.fields[i].plan
			d.path = append(d.path, part{name: step})
		case int:
			if p.elem == nil || step < p.low || step-p.low >= p.count {
				return fail("no element %d", step)
			}
			bits += (step - p.low) * p.step
			p = p.elem
			d.path = append(d.path, part{index: step})
		default:
			return fail("a %T in the path", step)
		}
	}
	r.name = d.name()
	if offset, err := project.ParseOffset(at); err != nil || int(offset) != bits {
		return fail("the path leads to %s and not to %q", project.Offset(bits), at)
	}
	if p.elem != nil || p.fields != nil || !p.value.Writable() {
		return fail("not a value of a type that can be written")
	}
	if bits+p.bits > (block.block.Size-marker.Size)*8 {
		return fail("the marker itself")
	}
	r.at, r.plan, w.text = bits, p, p.text
	if err := p.holds(typeOf[T]()); err != nil {
		return fail("%w", err)
	}
	return w
}

// marked reports whether a data block ends with a marker.
func marked(p *plan, b Block) bool {
	if len(p.fields) < 2 || b.Size > math.MaxUint16 {
		return false
	}
	last := p.fields[len(p.fields)-1]
	return last.name == marker.Name && last.plan.elem != nil && last.plan.elem.text == "DWord" &&
		last.plan.count == marker.Words && last.plan.low == 0 && last.plan.step == 32 && last.at == (b.Size-marker.Size)*8
}

// Name returns the name in the PLC, such as Motor.Axis[1].Position.
func (w Writable[T]) Name() string { return w.value.name }

// ReadOnly returns the same value for reading.
func (w Writable[T]) ReadOnly() ReadOnly[T] { return w.value }

// Write writes one value to the controller of the Writer. The error is nil only when
// the Outcome is OutcomeAcknowledged.
//
// Each call does this, in this order, and stops at the first thing that fails, with
// OutcomeNotSent:
//
//  1. It encodes v. NaN, infinity, and what is no value of the type match ErrValue.
//  2. It asks the function of the Writer: ErrNotAuthorized. When the answer got old
//     before the write was sent: ErrAuthorizationExpired beside it, see NewWriter.
//  3. It compares the length of the data block, as Block.Check does: ErrBlock, or
//     ErrUnverified when the controller does not tell it, for whatever reason. The
//     right length alone permits nothing.
//  4. It compares the layout marker in the data block: ErrMarker, or ErrUnverified
//     when it cannot be read.
//  5. It sends one request with this value alone.
//
// Nothing is sent twice. After OutcomeUnknown every other write of the value with this
// Writer is refused with ErrUnresolved, until Writer.Resolve. So it is when Write does not
// return, because code of the program panicked in the client, such as a context of its
// own. That is a memory of this one Writer and no more: see NewWriter.
//
// What changes the data block between 4 and 5 is not seen. And no part of this says
// that the write is safe: that is for the program of the PLC and its interlocks.
func (w Writable[T]) Write(ctx context.Context, wr *Writer, v T) (Outcome, error) {
	outcome, err := w.write(ctx, wr, v)
	if err != nil {
		return outcome, fmt.Errorf("write %s: %s: %w", w.value.name, outcome, err)
	}
	return outcome, nil
}

func (w Writable[T]) write(ctx context.Context, wr *Writer, v T) (Outcome, error) {
	r := w.value
	if r.err != nil {
		return OutcomeNotSent, fmt.Errorf("%w: %w", ErrMapping, r.err)
	}
	if r.plan == nil {
		return OutcomeNotSent, ErrMapping
	}
	data, err := r.plan.value.Encode(v)
	if err != nil {
		return OutcomeNotSent, fmt.Errorf("%w: %w", ErrValue, err)
	}
	if wr == nil || wr.authorize == nil {
		return OutcomeNotSent, fmt.Errorf("%w: the Writer has no function for it", ErrNotAuthorized)
	}
	if err := wr.resolved(r.name); err != nil {
		return OutcomeNotSent, err
	}
	// Without an item nothing is sent, and a client that must not write says so.
	if _, err := wr.c.WriteItems(ctx, nil); err != nil {
		return OutcomeNotSent, err
	}
	asked := wr.changed(r.name)
	if err := wr.authorize(ctx, Operation{Name: r.name, Block: r.block, At: project.Offset(r.at).String(), Type: w.text, Value: v}); err != nil {
		return OutcomeNotSent, fmt.Errorf("%w: %w", ErrNotAuthorized, err)
	}
	given := time.Now()

	select {
	case wr.turn <- struct{}{}:
		defer func() { <-wr.turn }()
	case <-ctx.Done():
		return OutcomeNotSent, ctx.Err()
	}
	if err := wr.resolved(r.name); err != nil { // of a write that had the turn before
		return OutcomeNotSent, err
	}
	if err := wr.fresh(given); err != nil { // before it asks the controller for nothing
		return OutcomeNotSent, err
	}
	// In a smaller PDU the client would cut the value into two requests, and the
	// second can be refused after the first was carried out. Without a connection it is
	// 0, and the next step says so.
	const header, parameter, itemHeader = 10, 14, 4
	if pdu := wr.c.PDUSize(); pdu > 0 && pdu < header+parameter+itemHeader+len(data) {
		return OutcomeNotSent, fmt.Errorf("%w: a PDU of %d bytes has no place for the value in one request", ErrMapping, pdu)
	}
	if err := r.block.eligible(ctx, wr.c); err != nil {
		return OutcomeNotSent, err
	}
	item := model.Item{Area: r.area, DBNumber: r.block.Number, Start: r.at / 8, Type: model.TypeByte, Count: len(data)}
	if r.plan.value.Bool() {
		item.Bit, item.Type = r.at%8, model.TypeBit
	}
	if err := wr.begin(r.name, asked, given); err != nil {
		return OutcomeNotSent, err
	}
	// Code of the program runs on this goroutine within the client, such as a context of its
	// own. When it panics, or ends the goroutine, nobody learns an outcome.
	returned := false
	defer func() {
		if !returned {
			wr.lost(r.name)
		}
	}()
	res, err := wr.c.WriteItems(ctx, []client.ItemWrite{{Item: item, Data: data}})
	returned = true
	return wr.outcome(r.name, res, err)
}

// fresh returns nil while an authorization from the time given holds.
func (w *Writer) fresh(given time.Time) error {
	if now := time.Now(); old(now.Sub(given), now.Round(0).Sub(given.Round(0)), w.age) {
		return fmt.Errorf("%w: %w: more than %s have passed since the answer of the function", ErrNotAuthorized, ErrAuthorizationExpired, w.age)
	}
	return nil
}

// old reports whether an authorization has waited too long. The clock that Go measures
// with can stand still while the computer sleeps, so that on the wall counts as well.
func old(measured, wall, age time.Duration) bool { return measured > age || wall > age }

// lost remembers that a write has no outcome.
func (w *Writer) lost(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unresolved[name] = true
}

// outcome classifies the client's result and remembers an uncertain outcome.
// This does not send anything.
func (wr *Writer) outcome(name string, res []client.WriteResult, err error) (Outcome, error) {
	if len(res) != 1 { // the item was refused before it was sent
		return OutcomeNotSent, err
	}
	switch res[0].Status {
	case client.WriteStatusWritten:
		return OutcomeAcknowledged, nil
	case client.WriteStatusRefused:
		return OutcomeRefused, res[0].Err
	case client.WriteStatusNotSent:
		return OutcomeNotSent, res[0].Err
	default:
		wr.lost(name)
		return OutcomeUnknown, res[0].Err
	}
}

// eligible returns nil when the controller tells the length that the project has, and
// the data block carries the marker of this layout. What is not known refuses, whatever
// the reason: a controller that has no service for the length too.
func (b Block) eligible(ctx context.Context, c *client.Client) error {
	if err := b.Check(ctx, c); err != nil {
		return err
	}
	return b.CheckMarker(ctx, c)
}

// CheckMarker reads the layout marker at the end of the data block and compares it
// with the one of the project. It changes nothing.
//
//   - No error: the data block carries the marker of this layout and of the restrictions
//     that the project had when the code was generated. It is there because
//     somebody loaded it, and it does not say which controller this is, nor that no
//     newer project was loaded: a download can keep the marker from before. With
//     code of the newer project, CheckMarker finds that out.
//   - ErrMarker: it carries none, one of another layout, one of the same layout
//     with other restrictions, or one of another version.
//   - ErrUnverified: it could not be read. The error also matches that of the client.
//   - ErrMapping: there can be no such data block, or none with a marker. Nothing was
//     sent.
func (b Block) CheckMarker(ctx context.Context, c *client.Client) error {
	err := b.valid()
	if err == nil && (b.Size <= marker.Size || b.Size > math.MaxUint16 || b.Digest == "" || b.Policy == "") {
		err = fmt.Errorf("DB%d with %d bytes, the digest %q and the policy %q has no marker", b.Number, b.Size, b.Digest, b.Policy)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMapping, b.Name, err)
	}
	res, err := c.ReadDB(ctx, b.Number, b.Size-marker.Size, marker.Size)
	if err == nil {
		err = res.Err()
	}
	if err != nil {
		return fmt.Errorf("%w: the marker of %s (DB%d): %w", ErrUnverified, b.Name, b.Number, err)
	}
	if err := marker.Compare(res.Data, b.Digest, b.Policy); err != nil {
		return fmt.Errorf("%w: %s (DB%d): %w", ErrMarker, b.Name, b.Number, err)
	}
	return nil
}
