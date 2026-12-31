// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// Limits of one Browse. What is over one of the first three ends it with ErrLimit.
const (
	maxBrowseTypes  = 1 << 14
	maxBrowseOctets = 64 << 20 // of all replies together
	maxTypeDepth    = 32       // TIA Portal has a much lower limit for structures in structures
	// maxBrowseMessage is the limit for one reply. It ends the session, like
	// every message that is too large.
	maxBrowseMessage = 4 << 20
)

// Class is the kind of a block, as the number that the CPU sends.
type Class uint32

// The classes that s7commplus-python says it saw on CPUs. There are more: an
// organization block for another event has a class of its own, for example, and
// Browse lists it with an Err.
const (
	ClassDataBlock         Class = 2574
	ClassFunctionBlock     Class = 2578
	ClassFunction          Class = 2579
	ClassCyclicInterruptOB Class = 2640
	ClassProgramCycleOB    Class = 2647
	ClassDataType          Class = 3932
	ClassTechnologyObject  Class = 4600
)

func (c Class) String() string {
	switch c {
	case ClassDataBlock:
		return "data block"
	case ClassFunctionBlock:
		return "function block"
	case ClassFunction:
		return "function"
	case ClassCyclicInterruptOB:
		return "cyclic interrupt organization block"
	case ClassProgramCycleOB:
		return "program cycle organization block"
	case ClassDataType:
		return "data type"
	case ClassTechnologyObject:
		return "technology object"
	}
	return fmt.Sprintf("class %d", uint32(c))
}

// Program is what Browse found. All text in it comes from the CPU as it is:
// quote it before you show it.
type Program struct {
	// Blocks are the objects of the program, in the order of the CPU.
	Blocks []Block
	// Areas are the inputs, the outputs, the bit memory, the counters and the
	// timers, with the tags of the project as members.
	Areas []Area
}

// Block is an object of the program.
type Block struct {
	// ID is the number by which the CPU knows the object.
	ID    uint32
	Class Class
	Name  string
	// Number is the number of the block, such as 5 for DB5, or 0 when the CPU
	// sent none.
	Number uint32
	// Type has the members of a data block. It is nil for every other class:
	// Browse does not ask for the interface of code.
	Type *Type
	// Err says what about the block is missing or not understood, and is nil
	// when nothing is. The other fields are good.
	Err error
}

// Area is one of the areas that every CPU has. This package gives the name.
type Area struct {
	ID   uint32
	Name string
	Type *Type
	Err  error // as in Block
}

// Type has the members of a data block, of an area or of a structure. When
// members have the same type, they share one Type.
//
// The CPU sends no name for a type, so the name of a user-defined type is not
// known.
type Type struct {
	ID      uint32
	Members []Member
}

// Member is a member of a type. An array is one member, whatever its size.
type Member struct {
	Name string
	// ID is the number of the member in its type.
	ID       uint32
	DataType DataType
	// Length is the declared length of a String or WString, or of each one in
	// an array of them.
	Length uint16
	// Dimensions are those of an array, in the order of its declaration.
	Dimensions []Dimension
	// Struct is the type of a structure, or of each one in an array of them. A
	// user-defined type and a type of the system, such as DTL, are structures too.
	Struct *Type
	// Flags and BitFlags are the settings of the member as the CPU sent them.
	Flags    Flags
	BitFlags BitFlags
	// Err says what about the member is missing or not understood, and is nil
	// when nothing is. The other fields are good.
	Err error
}

// Dimension is one dimension of an array. Its last index is Lower+Count-1.
type Dimension struct {
	Lower int32
	Count uint32
}

// Flags are settings of a member. The sources name the bits below as columns
// of the block editor of TIA Portal. The recordings that these were checked
// with have them in their default state only. The other bits are not explained
// here: the sources do not agree on them, or do not know them.
type Flags uint16

// The bits of Flags that the sources agree on.
const (
	FlagAccessible Flags = 0x0200 // accessible from HMI, OPC UA and Web API
	FlagReadOnly   Flags = 0x0400 // accessible, but not writable from there
	FlagVisible    Flags = 0x0800 // visible in HMI engineering
)

// BitFlags are more settings of a member, with the same evidence as Flags.
type BitFlags uint8

// BitFlagRetain marks a member whose value is kept without power.
const BitFlagRetain BitFlags = 0x80

// areas are the areas with the ids of their types. A CPU does not list them:
// the public clients have these numbers built in.
var areas = []struct {
	name     string
	id, kind uint32
}{
	{"inputs", 80, 0x90010000},
	{"outputs", 81, 0x90020000},
	{"bit memory", 82, 0x90030000},
	{"counters", 83, 0x90060000},
	{"timers", 84, 0x90050000},
}

// Browse asks the CPU for the names, the types and the settings of the data
// blocks and the areas. It lists the other blocks too, by name. It reads no
// values.
//
// What the CPU refuses, and what this package cannot read, is in the result
// with the reason in an Err field: check it. Browse itself fails when the list
// of the blocks cannot be had, when ctx or the session ends, and with ErrLimit
// when the program is larger than this package allows. It then returns no
// Program.
//
// It sends a request for each data block and each type, one after the other,
// so a large program takes some thousands of round trips. A program that is
// loaded into the CPU meanwhile may give a result that is partly old and partly
// new.
//
// When ctx ends, Browse returns at once and the session goes on. The next
// Browse waits for the reply that is still under way.
func (s *Session) Browse(ctx context.Context) (*Program, error) {
	b := browser{s: s, types: map[uint32]*browsed{}}
	p, err := b.program(ctx)
	if err != nil {
		return nil, fmt.Errorf("s7commplus: browse: %w", err)
	}
	s.log.Debug("s7commplus: browsed", "blocks", len(p.Blocks), "types", len(b.types), "octets", b.octets)
	return p, nil
}

// browsed is a type, or the reason why it is not there.
type browsed struct {
	Type
	raw    []wire.Member
	err    error
	height int // the levels of types in it, with its own; 0 when not yet known
}

// get returns what goes in a pair of fields.
func (t *browsed) get() (*Type, error) {
	if t.err != nil {
		return nil, t.err
	}
	return &t.Type, nil
}

type browser struct {
	s       *Session
	types   map[uint32]*browsed
	pending []uint32 // types that are still to be asked for
	octets  int
}

func (b *browser) program(ctx context.Context) (*Program, error) {
	objects, err := b.explore(ctx, wire.ProgramID, wire.AttrName, wire.AttrNumber)
	if err != nil {
		return nil, err
	}
	if len(objects) == 0 || objects[0].ID != wire.ProgramID {
		return nil, fmt.Errorf("%w: a list of blocks without the program", ErrProtocol)
	}
	p := &Program{Blocks: make([]Block, len(objects)-1), Areas: make([]Area, len(areas))}
	kinds := make([]uint32, len(p.Blocks)) // the types of the blocks
	for i, o := range objects[1:] {
		if p.Blocks[i], kinds[i], err = b.block(ctx, o); err != nil {
			return nil, err
		}
	}
	for _, a := range areas {
		b.want(a.kind)
	}
	for len(b.pending) > 0 {
		id := b.pending[len(b.pending)-1]
		b.pending = b.pending[:len(b.pending)-1]
		if err := b.fetch(ctx, id); err != nil {
			return nil, err
		}
	}
	for _, t := range b.types {
		b.link(t)
	}
	for _, t := range b.types {
		if _, err := b.measure(t, 1); err != nil {
			return nil, err
		}
	}
	for i, kind := range kinds {
		if kind != 0 {
			block := &p.Blocks[i]
			block.Type, err = b.types[kind].get()
			block.Err = errors.Join(block.Err, err)
		}
	}
	for i, a := range areas {
		p.Areas[i] = Area{ID: a.id, Name: a.name}
		p.Areas[i].Type, p.Areas[i].Err = b.types[a.kind].get()
	}
	return p, nil
}

// block returns the block that o describes, and the id of its type or 0.
func (b *browser) block(ctx context.Context, o wire.Object) (Block, uint32, error) {
	const dataBlocks = 0x8A0E // the upper half of the id; the lower one is the number
	block := Block{ID: o.ID, Class: Class(o.Class), Name: o.Name, Number: o.Number}
	if o.Err != nil {
		block.Err = readError(o.Err)
	}
	isData := false
	switch block.Class {
	case ClassDataBlock, ClassTechnologyObject:
		// Both kinds of technology object have this class: only one is a data block.
		isData = o.ID>>16 == dataBlocks
		switch {
		case !isData && block.Class == ClassDataBlock:
			block.Err = errors.Join(block.Err, fmt.Errorf("%w: a data block with id 0x%08X", ErrProtocol, o.ID))
		case isData && o.HasNumber && o.Number != o.ID&0xFFFF:
			block.Err = errors.Join(block.Err, fmt.Errorf("%w: number %d for the data block with id 0x%08X", ErrProtocol, o.Number, o.ID))
		}
	case ClassFunctionBlock, ClassFunction, ClassCyclicInterruptOB, ClassProgramCycleOB, ClassDataType:
	default:
		block.Err = errors.Join(block.Err, fmt.Errorf("%w: a block of the unknown class %d", ErrProtocol, o.Class))
	}
	if !isData {
		return block, 0, nil
	}
	kind, err := b.typeOf(ctx, o.ID)
	if err == nil && kind == 0 {
		err = ErrNoType
	}
	if err != nil {
		if !b.goesOn(err) {
			return Block{}, 0, err
		}
		block.Err = errors.Join(block.Err, err)
		return block, 0, nil
	}
	b.want(kind)
	return block, kind, nil
}

// goesOn reports whether err concerns one object only, and not the session,
// the context or the whole of Browse.
func (b *browser) goesOn(err error) bool {
	var refused *RefusedError
	return b.s.Err() == nil && !errors.Is(err, errTooMuch) &&
		(errors.As(err, &refused) || errors.Is(err, ErrNoType) || errors.Is(err, ErrProtocol) || errors.Is(err, ErrLimit))
}

// want notes that the type id is needed.
func (b *browser) want(id uint32) {
	if b.types[id] == nil {
		b.types[id] = &browsed{Type: Type{ID: id}}
		b.pending = append(b.pending, id)
	}
}

// fetch asks for a type, and notes the types of its members.
func (b *browser) fetch(ctx context.Context, id uint32) error {
	if len(b.types) > maxBrowseTypes {
		return fmt.Errorf("%w of %d types", errTooMuch, maxBrowseTypes)
	}
	t := b.types[id]
	objects, err := b.explore(ctx, id)
	if err != nil && !b.goesOn(err) {
		return err
	}
	if err == nil {
		err = fmt.Errorf("%w: no type 0x%08X in the reply for it", ErrProtocol, id)
		for _, o := range objects {
			if o.ID != id {
				continue
			}
			if err = nil; len(o.Members) != len(o.Names) {
				err = fmt.Errorf("%w: type 0x%08X has %d members and %d names", ErrProtocol, id, len(o.Members), len(o.Names))
				break
			}
			t.raw, t.Members = o.Members, make([]Member, len(o.Members))
			for i, name := range o.Names {
				t.Members[i].Name = name
			}
			break
		}
	}
	t.err = err
	for _, m := range t.raw {
		if m.Struct != 0 {
			b.want(m.Struct)
		}
	}
	return nil
}

// link fills in the members of t, when all types are there.
func (b *browser) link(t *browsed) {
	for i, raw := range t.raw {
		m := &t.Members[i]
		m.ID, m.DataType, m.Length = raw.ID, DataType(raw.Type), raw.Length
		m.Flags, m.BitFlags = Flags(raw.Flags), BitFlags(raw.BitFlags)
		for _, d := range raw.Dimensions {
			m.Dimensions = append(m.Dimensions, Dimension(d))
		}
		if raw.Err != nil {
			m.Err = readError(raw.Err)
		}
		if !m.DataType.known() {
			m.Err = errors.Join(m.Err, fmt.Errorf("%w: a member of the unknown type %d", ErrProtocol, raw.Type))
		}
		switch {
		case raw.Struct != 0:
			inner, err := b.types[raw.Struct].get()
			m.Struct, m.Err = inner, errors.Join(m.Err, err)
		case m.DataType == typeStruct:
			m.Err = errors.Join(m.Err, fmt.Errorf("%w: a structure without a type", ErrProtocol))
		}
	}
}

// measure returns the height of t, which is at level. It refuses types that
// are nested too deeply, and with them those that contain themselves.
func (b *browser) measure(t *browsed, level int) (int, error) {
	if t.height == 0 {
		if level > maxTypeDepth {
			return 0, fmt.Errorf("%w of %d types in each other", errTooMuch, maxTypeDepth)
		}
		height := 1
		for _, m := range t.raw {
			if m.Struct == 0 {
				continue
			}
			h, err := b.measure(b.types[m.Struct], level+1)
			if err != nil {
				return 0, err
			}
			height = max(height, h+1)
		}
		t.height = height
	}
	if level+t.height-1 > maxTypeDepth {
		return 0, fmt.Errorf("%w of %d types in each other", errTooMuch, maxTypeDepth)
	}
	return t.height, nil
}

// errTooMuch marks a limit of the whole of Browse.
var errTooMuch = fmt.Errorf("%w: more than the limit", ErrLimit)

// explore asks for an object with everything in it.
func (b *browser) explore(ctx context.Context, id uint32, attrs ...uint32) ([]wire.Object, error) {
	payload, err := b.read(ctx, wire.FuncExplore, func(seq uint16, session, integrity uint32) []byte {
		return wire.Explore(seq, session, id, integrity, attrs...)
	})
	if err != nil {
		return nil, err
	}
	objects, err := wire.DecodeExplore(payload)
	if err != nil {
		return nil, readError(err)
	}
	return objects, nil
}

// typeOf asks for the id of the type of a data block, which may be 0.
func (b *browser) typeOf(ctx context.Context, block uint32) (uint32, error) {
	payload, err := b.read(ctx, wire.FuncGetMultiVariables, func(seq uint16, session, integrity uint32) []byte {
		return wire.ReadTypeID(seq, session, block, integrity)
	})
	if err != nil {
		return 0, err
	}
	id, refused, err := wire.DecodeTypeID(payload)
	if err != nil {
		return 0, readError(err)
	}
	if refused != 0 {
		return 0, &RefusedError{Request: wire.FuncGetMultiVariables.String(), Return: uint64(refused)}
	}
	return id, nil
}

// read sends a request that reads, and returns the payload of its reply.
func (b *browser) read(ctx context.Context, f wire.Function, build func(seq uint16, session, integrity uint32) []byte) ([]byte, error) {
	s := b.s
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	payload, value, err := s.request(ctx, f, wire.Version2, func(seq uint16) []byte {
		s.in.SetLimit(maxBrowseMessage)
		s.reads++ // the first number is 1, as S7CommPlusDriver counts
		return build(seq, s.id, s.reads)
	})
	if b.octets += len(payload); b.octets > maxBrowseOctets {
		return nil, fmt.Errorf("%w of %d octets", errTooMuch, maxBrowseOctets)
	}
	if err == nil && value != 0 {
		// The public clients read nothing behind such a value either.
		err = &RefusedError{Request: f.String(), Return: uint64(value)}
	}
	return payload, err
}
