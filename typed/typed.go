// SPDX-License-Identifier: MIT

package typed

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
)

var (
	// ErrMapping: the Go type, or its tags, do not describe the value. Generated
	// code does not have this error unless somebody changed it.
	ErrMapping = errors.New("typed: the mapping does not fit the Go type")
	// ErrBlock: the controller tells another length for the data block than the
	// project has. See Block.Check.
	ErrBlock = errors.New("typed: another length of the data block")
	// ErrUnverified: Block.Check could not compare the length. It says nothing for
	// the data block and nothing against it.
	ErrUnverified = errors.New("typed: the length of the data block is not verified")
	// ErrValue: bytes that are no value of their type. See ValueErrors.
	ErrValue = errors.New("typed: not a value of the type")
)

// Block is a data block as the project has it.
type Block struct {
	Name   string
	Number int
	Size   int // in bytes
	// Layout says how the offsets are known: a project.State.
	Layout string
	// Digest stands for the mapping: project.Layout.Digest. It does not say what
	// the controller runs.
	Digest string
	// Policy stands for the restrictions that the project has for writes to the data
	// block, when it ends with a marker; it is empty for all others. See
	// Block.CheckMarker.
	Policy string
	// Type and Step describe a block that is an array, as the tags s7type and
	// s7step do for a member; they are empty for all others.
	Type, Step string
}

// valid says whether there can be such a data block.
func (b Block) valid() error {
	if b.Number < 1 || b.Number > math.MaxUint16 || b.Size < 1 || b.Size > project.MaxBlockBytes {
		return fmt.Errorf("DB%d with %d bytes", b.Number, b.Size)
	}
	return nil
}

// Check asks the controller for the length of the data block and compares it with
// that of the project. It reads nothing of the block and changes nothing.
//
//   - No error: the controller tells the same length.
//   - ErrBlock: it tells another one.
//   - ErrUnverified: not known. The controller did not tell, or its answer can mean
//     both. The error also matches that of the client, if there is one.
//   - ErrMapping: there can be no such data block. Nothing was sent.
//
// The same length does not prove that it is the same block: another one can have it.
//
// Two answers can mean both. The length has 16 bits, so a block of 65,536 bytes
// cannot be verified, and nothing is sent for it. And every length that was recorded
// is even, so a controller may round an odd one up: one byte more than an odd length
// of the project is not verified. The recordings are of S7-300 CPUs. None shows what
// an S7-1200 or S7-1500 tells, or that it tells anything.
func (b Block) Check(ctx context.Context, c *client.Client) error {
	if err := b.valid(); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMapping, b.Name, err)
	}
	if b.Size > math.MaxUint16 {
		return fmt.Errorf("%w: %s (DB%d) has %d bytes, and the answer has 16 bits for them", ErrUnverified, b.Name, b.Number, b.Size)
	}
	info, err := c.GetBlockInfo(ctx, model.BlockDB, b.Number)
	if err != nil {
		return fmt.Errorf("%w: %s (DB%d): %w", ErrUnverified, b.Name, b.Number, err)
	}
	if info.Number != b.Number {
		return fmt.Errorf("%w: %s (DB%d): the answer is about DB%d", ErrUnverified, b.Name, b.Number, info.Number)
	}
	switch {
	case info.MC7Size == b.Size:
		return nil
	case b.Size%2 == 1 && info.MC7Size == (b.Size+1)&math.MaxUint16:
		return fmt.Errorf("%w: DB%d tells %d bytes, which can be the %d of %s rounded up", ErrUnverified, b.Number, info.MC7Size, b.Size, b.Name)
	}
	return fmt.Errorf("%w: DB%d tells %d bytes, and %s of the project has %d", ErrBlock, b.Number, info.MC7Size, b.Name, b.Size)
}

// ReadOnly is a value of type T that can be read and not written: a data block, a
// member of one, or a PLC tag. The zero ReadOnly gives ErrMapping.
type ReadOnly[T any] struct {
	name  string
	block Block
	area  model.Area
	at    int // in bits
	plan  *plan
	whole bool // a data block, and not a part of one
	err   error
}

// Whole returns all of a data block. T is a structure with a tag s7 on each field,
// or an array when the block is one.
func Whole[T any](b Block) ReadOnly[T] {
	r := ReadOnly[T]{name: b.Name, block: b, area: model.AreaDB}
	text := b.Type
	if text == "" {
		text = "Struct"
	}
	if r.plan, r.err = planOf[T](text, b.Step); r.err == nil {
		r.err = b.valid()
	}
	if r.err == nil && bytes(r.plan.bits) > b.Size {
		r.err = fmt.Errorf("%d bytes in a block of %d", bytes(r.plan.bits), b.Size)
	}
	r.whole = r.err == nil
	return r
}

// Member returns one member of a data block that is a structure, by the name that
// it has in the PLC. block is what Whole returned: a member of a member gives
// ErrMapping, and so does an element of an array. Read the member that has it.
func Member[T, B any](block ReadOnly[B], name string) ReadOnly[T] {
	r := ReadOnly[T]{name: block.name + "." + name, block: block.block, area: block.area, err: block.err}
	if r.err != nil || block.plan == nil {
		return r
	}
	if !block.whole {
		r.err = errors.New("a member of a member")
		return r
	}
	for _, f := range block.plan.fields {
		if f.name == name {
			r.at, r.plan = f.at, f.plan
			r.err = f.plan.holds(typeOf[T]())
			return r
		}
	}
	r.err = fmt.Errorf("no member %q", name)
	return r
}

// Tag returns a PLC tag. area is its letter: I, Q, M, T or C. at is a byte and a
// bit, such as 10.0, and the number of a timer or counter. text is its type.
func Tag[T any](name, area, at, text string) ReadOnly[T] {
	r := ReadOnly[T]{name: name}
	number := false
	switch project.Area(area) {
	case project.AreaInput:
		r.area = model.AreaInputs
	case project.AreaOutput:
		r.area = model.AreaOutputs
	case project.AreaMemory:
		r.area = model.AreaMerkers
	case project.AreaTimer:
		r.area, number = model.AreaTimer, true
	case project.AreaCounter:
		r.area, number = model.AreaCounter, true
	default:
		r.err = fmt.Errorf("no area %q", area)
		return r
	}
	if number {
		n, err := strconv.ParseUint(at, 10, 16)
		if r.at, r.err = int(n)*8, err; err != nil {
			return r
		}
	} else {
		offset, err := project.ParseOffset(at)
		if r.at, r.err = int(offset), err; err != nil {
			return r
		}
	}
	r.plan, r.err = planOf[T](text, "")
	if r.err == nil && (r.plan.fields != nil || !r.plan.bit() && r.at%8 != 0 || number != (text == "Timer" || text == "Counter")) {
		r.err = fmt.Errorf("a %s at %s %s", text, area, at)
	}
	return r
}

// Name returns the name in the PLC: that of the block and of the member with a
// point between them, or that of the tag.
func (r ReadOnly[T]) Name() string { return r.name }

// Block returns the data block, and the zero Block for a tag.
func (r ReadOnly[T]) Block() Block { return r.block }

// Read reads the value from the controller.
//
// A value that does not fit into one answer is read in several requests; its bytes
// are then not all of one moment. When some of the bytes are no value of their type,
// such as a DATE_AND_TIME that the program never set, the error is a ValueErrors
// and T has every other value. With any other error T is the zero value.
func (r ReadOnly[T]) Read(ctx context.Context, c *client.Client) (T, error) {
	var v T
	if r.err != nil {
		return v, fmt.Errorf("%w: %s: %w", ErrMapping, r.name, r.err)
	}
	if r.plan == nil {
		return v, ErrMapping
	}
	a := model.Address{Area: r.area, DBNumber: r.block.Number, Start: r.at / 8, Size: bytes(r.at%8 + r.plan.bits)}
	if a.Area == model.AreaTimer || a.Area == model.AreaCounter {
		a.Size = 1 // counts timers, of two bytes
	}
	res, err := c.ReadArea(ctx, a)
	if err == nil {
		err = res.Err()
	}
	if err != nil {
		return v, fmt.Errorf("read %s: %w", r.name, err)
	}
	if err := r.plan.decode(res.Data, r.at%8, &v, r.name); err != nil {
		return v, err
	}
	return v, nil
}

// bytes returns how many bytes a number of bits needs.
func bytes(bits int) int { return (bits + 7) / 8 }

// ValueError is a value that could not be decoded.
type ValueError struct {
	Name string // as ReadOnly.Name, with the members and elements in it
	Err  error  // of package model/codec
}

func (e ValueError) Error() string { return e.Name + ": " + e.Err.Error() }

func (e ValueError) Unwrap() error { return e.Err }

// ValueErrors has every value of a Read that could not be decoded; it is zero in the
// result. It matches ErrValue.
type ValueErrors []ValueError

func (e ValueErrors) Error() string {
	s := ErrValue.Error()
	if len(e) > 0 {
		s += ": " + e[0].Error()
	}
	if len(e) > 1 {
		s += fmt.Sprintf(", and %d more", len(e)-1)
	}
	return s
}

// Unwrap returns ErrValue and the errors of the values.
func (e ValueErrors) Unwrap() []error {
	errs := []error{ErrValue}
	for _, v := range e {
		errs = append(errs, v)
	}
	return errs
}
