// SPDX-License-Identifier: MIT

package permit

import (
	"errors"
	"iter"
	"slices"

	"github.com/otfabric/go-s7comm/internal/marker"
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
//
// Go lets everybody who has two of them put one over the other (*a = *b). So whoever keeps
// a Permit that somebody else has too has to keep a copy of it (own := *p), and not the
// pointer. A copy permits the same.
type Permit struct {
	values []Value        // sorted by name
	index  map[string]int // by key
	blocks []Block        // sorted by name
}

// Find returns the value with a full name, such as Motor.Axis[1].Speed, when it may be
// written. Upper and lower case are the same, and so are Motor.Grid[1,2], Motor.Grid[1, 2]
// and "Motor"."Grid"[1][2].
func (p *Permit) Find(name string) (Value, bool) {
	if p == nil {
		return Value{}, false
	}
	k, ok := key(name)
	i, there := p.index[k]
	if !ok || !there {
		return Value{}, false
	}
	return p.values[i], true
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
	name, block, place, typ string
	way                     []Step
}

// Name is the full name in its one normal form, such as Motor.Axis[1].Speed or
// "Motor data".Grid[1,2], in the spelling of the export.
func (v Value) Name() string { return v.name }

// Block is the name of the data block as Block.Name has it, without quotation marks.
func (v Value) Block() string { return v.block }

// Place is what comes after the data block in Name, such as Axis[1].Speed.
func (v Value) Place() string { return v.place }

// Type is the elementary type as TIA Portal shows it, such as Real or LTime.
func (v Value) Type() string { return v.typ }

// Way returns the steps from the data block to the value. The last one is the value.
func (v Value) Way() []Step {
	way := slices.Clone(v.way)
	for i := range way {
		way[i].Index = slices.Clone(way[i].Index)
	}
	return way
}

// Step is a member on the way to a value.
type Step struct {
	Member string // the name, without quotation marks
	Index  []int  // of the element, one for each dimension; nil when the member is no array
}

// Block is a data block as the export describes it.
type Block struct {
	p      *project.Project
	b      *project.DataBlock
	marker [marker.Words]uint32
}

func (b Block) decl() project.DataBlock {
	if b.b == nil {
		return project.DataBlock{}
	}
	return *b.b
}

// Name is the name in the spelling of the export, without quotation marks.
func (b Block) Name() string { return b.decl().Name }

// Number is the number of the data block. One of a Permit has one.
func (b Block) Number() int { return b.decl().Number }

// Optimized reports whether the data block has optimized access; otherwise it has standard
// access.
func (b Block) Optimized() bool { return b.decl().Access == project.AccessOptimized }

// Marker returns the five double words that the member BindingMarker has to have in the
// controller.
func (b Block) Marker() [5]uint32 { return b.marker }

// Members yields the direct members in the order of the declaration, BindingMarker too.
func (b Block) Members() iter.Seq[Member] { return members(b.p, b.decl().Members) }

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

func members(p *project.Project, ms []project.Member) iter.Seq[Member] {
	return func(yield func(Member) bool) {
		for i := range ms {
			if !yield(Member{p, &ms[i]}) {
				return
			}
		}
	}
}

func (m Member) decl() project.Member {
	if m.m == nil {
		return project.Member{}
	}
	return *m.m
}

// Name is the name in the spelling of the export, without quotation marks.
func (m Member) Name() string { return m.decl().Name }

// Kind says what the member is, or what its elements are when it is an array:
//
//   - project.KindElementary: one value, and Type is its type;
//   - project.KindStruct: a structure or a PLC data type. Both have Members;
//   - project.KindSystem: a type of the controller, of which only the name is known. Read
//     refuses a data block with one, so it is here for the day when that changes.
func (m Member) Kind() project.Kind {
	if k := m.decl().Type.Kind; k != project.KindUser {
		return k
	}
	return project.KindStruct
}

// Type is the type as TIA Portal shows it, without what Dimensions and Length say: Real,
// String, DTL, the name of a PLC data type, or Struct.
func (m Member) Type() string {
	if t := m.decl().Type; t.Kind != project.KindStruct {
		return t.Name
	}
	return "Struct"
}

// Length is the declared length of a String or WString, and 0 for all others.
func (m Member) Length() int { return m.decl().Type.Length }

// Dimensions returns the limits of each index of an array, and nil for what is none. Text
// is always empty.
func (m Member) Dimensions() []project.Dimension { return slices.Clone(m.decl().Type.Dimensions) }

// ExternalAccessible, ExternalVisible and ExternalWritable are what the export says of the
// member itself: accessible from HMI, OPC UA and Web API, visible in HMI engineering, and
// writable from there. An export that says nothing counts as true, as everywhere in this
// module: TIA Portal is taken to leave out what is the default.
//
// Nothing is worked out from what the member lies in. A member can say true in a structure,
// in an array or in a use of a type that says false, and then Read permits no value in it.
// The members of a type say the same in each use of it. Nor is one of the three worked out
// from the others. All are false for the zero Member.
//
// There is none for UserReadOnly, HmiReadOnly and CodeReadOnly. Read permits nothing that
// has one, and what a controller reports of them is not known.
func (m Member) ExternalAccessible() bool { return m.free("ExternalAccessible") }

// ExternalVisible is described at ExternalAccessible.
func (m Member) ExternalVisible() bool { return m.free("ExternalVisible") }

// ExternalWritable is described at ExternalAccessible.
func (m Member) ExternalWritable() bool { return m.free("ExternalWritable") }

func (m Member) free(name string) bool { return m.m != nil && marker.Free(m.m.Attributes, name) }

// Members yields the members of a structure or a PLC data type in the order of the
// declaration, and nothing for the other kinds.
func (m Member) Members() iter.Seq[Member] {
	t := m.decl().Type
	return members(m.p, marker.MembersOf(m.p, &t))
}
