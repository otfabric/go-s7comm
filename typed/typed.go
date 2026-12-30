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
	// ErrBlock: the data block of the controller is not the one of the project.
	ErrBlock = errors.New("typed: another data block")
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
	// Type and Step describe a block that is an array, as the tags s7type and
	// s7step do for a member; they are empty for all others.
	Type, Step string
}

// Check asks the controller for the length of the data block, and returns an error
// that matches ErrBlock when it is not that of the project. It reads nothing of the
// block and changes nothing.
//
// Without an error the length fits, which does not prove that it is the same block:
// another one can have the same length. Another error than ErrBlock says that the
// controller did not tell, and nothing about the block. Every length that was
// recorded, from S7-300 CPUs, is even. So for a block with an odd length in the
// project one byte more is accepted too. What an S7-1200 or S7-1500 answers is not
// known.
func (b Block) Check(ctx context.Context, c *client.Client) error {
	info, err := c.GetBlockInfo(ctx, model.BlockDB, b.Number)
	if err != nil {
		return fmt.Errorf("the length of %s (DB%d): %w", b.Name, b.Number, err)
	}
	// The length has 16 bits in the answer.
	if n := uint16(info.MC7Size); n != uint16(b.Size) && n != uint16(b.Size+b.Size%2) { // #nosec G115 -- compared modulo 2^16 on purpose
		return fmt.Errorf("%w: DB%d has %d bytes, and %s of the project %d", ErrBlock, b.Number, n, b.Name, b.Size)
	}
	return nil
}

// ReadOnly is a value of type T that can be read and not written: a data block, a
// member of one, or a PLC tag. The zero ReadOnly gives ErrMapping.
type ReadOnly[T any] struct {
	name  string
	block Block
	area  model.Area
	at    int // in bits
	plan  *plan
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
	r.plan, r.err = planOf[T](text, b.Step)
	switch {
	case r.err != nil:
	case b.Number < 1 || b.Number > math.MaxUint16 || b.Size < 1 || b.Size > project.MaxBlockBytes:
		r.err = fmt.Errorf("DB%d with %d bytes", b.Number, b.Size)
	case bytes(r.plan.bits) > b.Size:
		r.err = fmt.Errorf("%d bytes in a block of %d", bytes(r.plan.bits), b.Size)
	}
	return r
}

// Member returns one member of a data block that is a structure, by the name that
// it has in the PLC. An element of an array is not a member.
func Member[T, B any](block ReadOnly[B], name string) ReadOnly[T] {
	r := ReadOnly[T]{name: block.name + "." + name, block: block.block, area: block.area, err: block.err}
	if r.err != nil || block.plan == nil {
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
