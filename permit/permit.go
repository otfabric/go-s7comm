// SPDX-License-Identifier: MIT

package permit

import (
	"errors"
	"iter"
	"slices"

	"github.com/otfabric/go-s7comm/project"
)

// The kinds of errors of Read and Marker, for errors.Is. What is no export at all is an
// error of package project.
var (
	// ErrNotWritable: a value of the list cannot be written, or a data block has no
	// marker or a stale one. The text says why, and has the values for the marker when
	// only they are missing.
	ErrNotWritable = errors.New("permit: not writable")
	// ErrFingerprint: everything in the list can be written, and the program was made for
	// another list, for other data blocks, or has no fingerprint. The text has the right
	// one. Somebody has to look at what changed before it goes into the program.
	ErrFingerprint = errors.New("permit: fingerprint")
)

// Permit says which values of a project may be written. Only Read makes one that permits
// anything: the zero value and nil permit nothing, and there is no way to fill one in. It
// does not change, and its methods may be called by several goroutines.
type Permit struct {
	values []Value        // sorted by name
	index  map[string]int // by key
	blocks []Block        // sorted by name
}

// Find returns the value with a full name, such as Motor.Axis[1].Speed, when it may be
// written. Upper and lower case are the same, and so are Motor.Grid[1,2], Motor.Grid[1, 2]
// and "Motor"."Grid"[1][2].
func (p *Permit) Find(name string) (Value, bool) {
	return Value{}, false
}

// Values returns the values that may be written, sorted by name.
func (p *Permit) Values() []Value {
	if p == nil {
		return nil
	}
	return slices.Clone(p.values)
}

// Blocks returns the data blocks that have these values, sorted by name.
func (p *Permit) Blocks() []Block {
	if p == nil {
		return nil
	}
	return slices.Clone(p.blocks)
}

// Value is one value that may be written. It is a description: one that was not taken from
// a Permit says nothing.
type Value struct {
	block, place, typ string
	way               []Step
}

// Name is the full name in its one normal form, such as Motor.Axis[1].Speed or
// "Motor data".Grid[1,2], in the spelling of the export.
func (v Value) Name() string { return v.block + "." + v.place }

// Block is the name of the data block as Block.Name has it, without quotation marks.
func (v Value) Block() string { return "" }

// Place is what comes after the data block in Name, such as Axis[1].Speed.
func (v Value) Place() string { return v.place }

// Type is the elementary type as TIA Portal shows it, such as Real or LTime.
func (v Value) Type() string { return v.typ }

// Way returns the steps from the data block to the value. The last one is the value.
func (v Value) Way() []Step { return nil }

// Step is a member on the way to a value.
type Step struct {
	Member string // the name, without quotation marks
	Index  []int  // of the element, one for each dimension; nil when the member is no array
}

// Block is a data block as the export describes it.
type Block struct {
	p *project.Project
	b *project.DataBlock

	marker [5]uint32
}

// Name is the name in the spelling of the export, without quotation marks.
func (b Block) Name() string { return "" }

// Number is the number of the data block. It is never 0.
func (b Block) Number() int { return 0 }

// Optimized reports whether the data block has optimized access; otherwise it has standard
// access.
func (b Block) Optimized() bool { return false }

// Marker returns the five double words that the member BindingMarker has to have in the
// controller.
func (b Block) Marker() [5]uint32 { return b.marker }

// Members yields the direct members in the order of the declaration, BindingMarker too.
func (b Block) Members() iter.Seq[Member] { return func(func(Member) bool) {} }

// Member is a member of a data block or of a structure, as the export describes it. Two
// that are equal (==) are one declaration.
//
// A type is there once, however often it is used. So a description takes no more memory
// than the export, and its parts are at most project.MaxDepth deep. But a walk that goes
// into each use of each type can take for ever, because types can use each other many
// times. Whoever compares all of it does so once for each Member.
type Member struct {
	p *project.Project
	m *project.Member
}

// Name is the name in the spelling of the export, without quotation marks.
func (m Member) Name() string { return "" }

// Kind says what the member is, or what its elements are when it is an array:
//
//   - project.KindElementary: one value, and Type is its type;
//   - project.KindStruct: a structure or a PLC data type. Both have Members;
//   - project.KindSystem: a type of the controller, of which only the name is known.
func (m Member) Kind() project.Kind { return "" }

// Type is the type as TIA Portal shows it, without what Dimensions and Length say: Real,
// String, DTL, the name of a PLC data type, or Struct.
func (m Member) Type() string { return "" }

// Length is the declared length of a String or WString, and 0 for all others.
func (m Member) Length() int { return 0 }

// Dimensions returns the limits of each index of an array, and nil for what is none. Text
// is always empty.
func (m Member) Dimensions() []project.Dimension { return nil }

// Members yields the members of a structure or a PLC data type in the order of the
// declaration, and nothing for the other kinds.
func (m Member) Members() iter.Seq[Member] { return func(func(Member) bool) {} }
