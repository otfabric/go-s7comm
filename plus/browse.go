// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// Limits of one Browse. What is over one of the first three ends it with ErrLimit.
const (
	maxBrowseTypes   = 1 << 14
	maxBrowseMembers = 1 << 19  // of all types together; they are most of the memory
	maxBrowseOctets  = 64 << 20 // of all replies together, but for those with all of a kind
	maxTypeDepth     = 32       // TIA Portal has a much lower limit for structures in structures
	// maxBrowseMessage is the limit for one reply. It ends the session, like
	// every message that is too large.
	maxBrowseMessage = 4 << 20
	// maxTypesMessage is the one for all types in one reply, which grows with the
	// program. It is that of s7commplus-python. A reply over it is passed over, and the
	// session goes on, unless it has more than wire.MaxPassed octets. That is as much as
	// maxBrowseOctets: a program whose types take more is too large for Browse in any way.
	maxTypesMessage = 16 << 20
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

// Program is what Browse found: what the CPU listed, as far as it gave it and this
// package understands it. What is not in it was not listed, and may exist. See
// ListedBlocks and ListedTags. All text in it comes from the CPU as it is: quote it
// before you show it.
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

// Area is one of the areas that every CPU has. This package gives the name. The
// type of an area without tags has no members.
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
// of the block editor of TIA Portal. In the recordings, members of data blocks
// have them in their default state, and four members of an IEC timer do not. The
// other bits are not explained here: the sources do not agree on them, or do
// not know them.
type Flags uint16

// The bits of Flags that the sources agree on.
const (
	FlagAccessible Flags = 0x0200 // accessible from HMI, OPC UA and Web API
	FlagReadOnly   Flags = 0x0400 // accessible, but not writable from there
	FlagVisible    Flags = 0x0800 // visible in HMI engineering
)

// BitFlags are more settings of a member. What the bit below means is known
// from the sources only: no recording has a member with it.
type BitFlags uint8

// BitFlagRetain marks a member whose value is kept without power.
const BitFlagRetain BitFlags = 0x80

type area struct {
	name     string
	id, kind uint32
}

// areas are the areas with the ids of their types. A CPU does not list them:
// the public clients have these numbers built in.
var areas = []area{
	{"inputs", 80, 0x90010000},
	{"outputs", 81, 0x90020000},
	{"bit memory", 82, 0x90030000},
	{"counters", areaCounters, 0x90060000},
	{"timers", areaTimers, 0x90050000},
}

const (
	areaCounters = 83
	areaTimers   = 84
)

// isArea reports whether the type id is that of an area.
func isArea(id uint32) bool {
	return slices.ContainsFunc(areas, func(a area) bool { return a.kind == id })
}

// Browse asks the CPU for the names, the types and the settings of the data
// blocks and the areas. It lists the other blocks too, by name. It reads no
// values.
//
// What the CPU refuses, and what this package cannot read, is in the result
// with the reason in an Err field: check it, or ask Program.ListedBlocks and
// Program.ListedTags. Browse itself fails with no Program when the list of the
// blocks cannot be had, when ctx or the session ends, and with ErrLimit when the
// program is larger than this package allows.
//
// Three errors come with the Program, because that is as far as it can be:
//
//   - ErrEmptyProgram, when the CPU shows no block and no tag of an area. One that
//     lists no block and shows tags gives no error, whatever its access level is.
//   - ErrAuthenticationRequired, when every type was refused or nothing was shown.
//     Browse asks for the access level then, and it is AccessNone. When a type came
//     that is not understood, there is a Program without an error. In both cases each
//     Err with a refusal matches ErrAuthenticationRequired too. At any other level,
//     known or not, the refusals stand alone.
//   - The end of ctx or of the session while Browse asks for the level as its last
//     question, with the first refusal beside it.
//
// It sends a request for each data block and each type, one after the other,
// so a large program takes some thousands of round trips. A program that is
// loaded into the CPU meanwhile may give a result that is partly old and partly
// new.
//
// When the CPU refuses the first type, Browse asks for the access level. Unless that is
// AccessNone, it then asks once for all types in one reply, and by its id for each type
// that is not in it. When the CPU gives types in that way only, the session remembers it,
// and the next Browse or Read begins with that request. A type that is in neither answer
// has an Err.
//
// When ctx ends, Browse returns at once and the session goes on. The next
// Browse waits for the reply that is still under way. There is one exception:
// when the CPU does not even take the request that is being written, the session
// ends 0.1 s later and Browse returns with it. Nothing can follow a request that
// may be half written.
func (s *Session) Browse(ctx context.Context) (*Program, error) {
	b := newBrowser(s)
	p, err := b.program(ctx)
	if err = b.askLogin(ctx, p, err); err != nil {
		return p, s.failed(ctx, "browse", err)
	}
	s.log.Debug("s7commplus: browsed", "blocks", len(p.Blocks), "types", len(b.types), "members", b.members, "octets", b.octets)
	return p, nil
}

// failed is the error of a call that sends more than one request. When the session is
// over by now, that comes first, and what the CPU answered before it is kept.
func (s *Session) failed(ctx context.Context, call string, err error) error {
	end := s.endOr(ctx, err)
	if (isRefusal(err) || isAnswer(err) || errors.Is(err, ErrEmptyProgram)) && !errors.Is(end, err) {
		end = fmt.Errorf("%w; before that: %w", end, err)
	}
	return fmt.Errorf("s7commplus: %s: %w", call, end)
}

// endOr returns why the session ended, and not the refusal of one object that came
// before that. It returns err when that has the reason, when ctx ended first, and
// when the session goes on.
func (s *Session) endOr(ctx context.Context, err error) error {
	if ended := s.Err(); ended != nil && !errors.Is(err, ended) && (ctx.Err() == nil || !errors.Is(err, ctx.Err())) {
		return ended
	}
	return err
}

// browsed is a type, or the reason why it is not there.
type browsed struct {
	result *Type
	inner  []innerType
	err    error
	height int // the levels of types in it, with its own; 0 when not yet known
}

// innerType is a member that has a type, by its position, and the id of that type.
type innerType struct {
	member int
	id     uint32
}

// get returns what goes in a pair of fields.
func (t *browsed) get() (*Type, error) {
	if t.err != nil {
		return nil, t.err
	}
	return t.result, nil
}

// browser asks for descriptions, and counts what they take.
type browser struct {
	s       *Session
	types   map[uint32]*browsed
	pending []uint32 // types that are still to be asked for
	errs    map[error]error
	given   given
	octets  int
	members int
	whole   *kindOf // set for a request for all of this kind

	asked [kindsOf]asked
	login *bool // the answer of needsLogin
}

func newBrowser(s *Session) *browser {
	return &browser{s: s, types: map[uint32]*browsed{}, errs: map[error]error{}}
}

// program returns the Program. There is none with an error but ErrEmptyProgram.
func (b *browser) program(ctx context.Context) (*Program, error) {
	objects, err := b.explore(ctx, wire.ProgramID, wire.AttrName, wire.AttrNumber)
	if err != nil {
		return nil, err
	}
	blocks, inside, err := blocksOf(objects)
	if err != nil {
		return nil, err
	}
	p := &Program{Blocks: make([]Block, len(blocks)), Areas: make([]Area, len(areas))}
	kinds := make([]uint32, len(blocks)) // the types of the blocks
	seen := make(map[uint32]bool, len(blocks))
	for i, o := range blocks {
		if p.Blocks[i], kinds[i], err = b.block(ctx, o); err != nil {
			return nil, err
		}
		if inside[i] > 0 {
			p.Blocks[i].Err = join(p.Blocks[i].Err, fmt.Errorf("%w: %d objects inside the block", ErrProtocol, inside[i]))
		}
		if seen[o.ID] {
			p.Blocks[i].Err = join(p.Blocks[i].Err, fmt.Errorf("%w: a block with the id 0x%08X of another one", ErrProtocol, o.ID))
		}
		seen[o.ID] = true
	}
	// The types of the blocks come first. The CPU named them just now, so a refusal says
	// more about the request than one for an area, of which there may be nothing.
	if err := b.fetchPending(ctx); err != nil {
		return nil, err
	}
	for _, a := range areas {
		b.want(a.kind)
	}
	if err := b.fetchPending(ctx); err != nil {
		return nil, err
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
			block.Err = join(block.Err, err)
		}
	}
	for i, a := range areas {
		p.Areas[i] = Area{ID: a.id, Name: a.name}
		p.Areas[i].Type, p.Areas[i].Err = b.types[a.kind].get()
	}
	return p, b.empty(p)
}

// empty returns ErrEmptyProgram when p has no block and no tag, with what the CPU
// refused and what is not understood, of each the first.
func (b *browser) empty(p *Program) error {
	if len(p.Blocks) > 0 || slices.ContainsFunc(p.Areas, func(a Area) bool { return a.Type != nil && len(a.Type.Members) > 0 }) {
		return nil
	}
	if reason := join(b.given.refusal, b.given.unclear); reason != nil {
		return fmt.Errorf("%w: %w", ErrEmptyProgram, reason)
	}
	return ErrEmptyProgram
}

// join is errors.Join, without a new error around a single one.
func join(first, second error) error {
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return errors.Join(first, second)
}

// blocksOf returns the objects that are directly in the program, and for each
// of them how many objects are inside it.
func blocksOf(objects []wire.Object) (blocks []wire.Object, inside []int, err error) {
	if len(objects) == 0 || objects[0].ID != wire.ProgramID {
		return nil, nil, fmt.Errorf("%w: a list of blocks without the program", ErrProtocol)
	}
	for _, o := range objects[1:] {
		switch o.Depth {
		case 0:
			return nil, nil, fmt.Errorf("%w: object 0x%08X beside the program in the list of blocks", ErrProtocol, o.ID)
		case 1:
			blocks, inside = append(blocks, o), append(inside, 0)
		default:
			inside[len(inside)-1]++
		}
	}
	return blocks, inside, nil
}

// dataBlocks is the upper half of the id of a data block; the lower one is its number.
const dataBlocks = 0x8A0E

// block returns the block that o describes, and the id of its type or 0.
func (b *browser) block(ctx context.Context, o wire.Object) (Block, uint32, error) {
	block := Block{ID: o.ID, Class: Class(o.Class), Name: o.Name, Number: o.Number}
	if o.Err != nil {
		block.Err = readError(o.Err)
	} else if o.Name == "" {
		block.Err = fmt.Errorf("%w: a block without a name", ErrProtocol)
	}
	isData := false
	switch block.Class {
	case ClassDataBlock, ClassTechnologyObject:
		// Both kinds of technology object have this class: only one is a data block.
		isData = o.ID>>16 == dataBlocks
		switch {
		case !isData && block.Class == ClassDataBlock:
			block.Err = join(block.Err, fmt.Errorf("%w: a data block with id 0x%08X", ErrProtocol, o.ID))
		case isData && o.HasNumber && o.Number != o.ID&0xFFFF:
			block.Err = join(block.Err, fmt.Errorf("%w: number %d for the data block with id 0x%08X", ErrProtocol, o.Number, o.ID))
		}
	case ClassFunctionBlock, ClassFunction, ClassCyclicInterruptOB, ClassProgramCycleOB, ClassDataType:
		if o.ID>>16 == dataBlocks {
			block.Err = join(block.Err, fmt.Errorf("%w: a %s with id 0x%08X, which is for data blocks", ErrProtocol, block.Class, o.ID))
		}
	default:
		block.Err = join(block.Err, fmt.Errorf("%w: a block of the unknown class %d", ErrProtocol, o.Class))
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
		b.given.see(err)
		block.Err = join(block.Err, err)
		return block, 0, nil
	}
	b.want(kind)
	return block, kind, nil
}

// endedError is what ended a call after the CPU had refused something: the end of ctx
// or of the session, or a limit of the whole. Both are found in it, so it is of a type
// of its own: nothing may take it for the refusal.
type endedError struct{ end, before error }

func (e *endedError) Error() string   { return fmt.Sprintf("%v; before that: %v", e.end, e.before) }
func (e *endedError) Unwrap() []error { return []error{e.end, e.before} }

// goesOn reports whether err concerns one object only, and not the session,
// the context or the whole of Browse.
func (b *browser) goesOn(err error) bool {
	var (
		refused *RefusedError
		ended   *endedError
	)
	return b.s.Err() == nil && !errors.Is(err, errTooMuch) && !errors.As(err, &ended) &&
		(errors.As(err, &refused) || errors.Is(err, ErrNoType) || errors.Is(err, ErrProtocol) || errors.Is(err, ErrLimit))
}

// want notes that the type id is needed.
func (b *browser) want(id uint32) {
	if b.types[id] == nil {
		b.types[id] = &browsed{}
		b.pending = append(b.pending, id)
	}
}

func (b *browser) fetchPending(ctx context.Context) error {
	for len(b.pending) > 0 {
		id := b.pending[len(b.pending)-1]
		b.pending = b.pending[:len(b.pending)-1]
		if err := b.fetch(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// fetch asks for a type, and notes the types of its members.
func (b *browser) fetch(ctx context.Context, id uint32) error {
	if len(b.types) > maxBrowseTypes {
		return fmt.Errorf("%w of %d types", errTooMuch, maxBrowseTypes)
	}
	t := b.types[id]
	o, problem, err := b.one(ctx, ofTypes, id)
	if err != nil {
		return err
	}
	if problem != nil {
		b.given.see(problem)
		t.err = problem
		return nil
	}
	b.given.types = true
	if b.members += len(o.Members); b.members > maxBrowseMembers {
		return fmt.Errorf("%w of %d members", errTooMuch, maxBrowseMembers)
	}
	b.keep(t, o)
	for _, in := range t.inner {
		b.want(in.id)
	}
	return nil
}

// classType is the class of a type object.
const classType = 511

// typeIn returns the type id among objects.
func typeIn(objects []wire.Object, id uint32) (wire.Object, error) {
	var found *wire.Object
	for i := range objects {
		if objects[i].ID != id {
			continue
		}
		if found != nil {
			return wire.Object{}, fmt.Errorf("%w: type 0x%08X twice in the reply for it", ErrProtocol, id)
		}
		found = &objects[i]
	}
	if found == nil {
		return wire.Object{}, fmt.Errorf("%w: no type 0x%08X in the reply for it", ErrProtocol, id)
	}
	return *found, checkType(*found)
}

// checkType says what is wrong with o as a type.
func checkType(o wire.Object) error {
	var problem string
	switch {
	case o.Class != classType:
		problem = fmt.Sprintf("is an object of class %d", o.Class)
	case o.Err != nil:
		return readError(o.Err)
	case isArea(o.ID) && !o.HasMembers && !o.HasNames:
		// S7CommPlusDriver says that an area without tags has no lists.
	case !o.HasMembers || !o.HasNames:
		problem = "has no list of members or no list of names"
	case len(o.Members) != len(o.Names):
		problem = fmt.Sprintf("has %d members and %d names", len(o.Members), len(o.Names))
	}
	if problem != "" {
		return fmt.Errorf("%w: type 0x%08X %s", ErrProtocol, o.ID, problem)
	}
	return nil
}

var (
	errNoName      = fmt.Errorf("%w: a member without a name", ErrProtocol)
	errUnknownType = fmt.Errorf("%w: a member of an unknown type", ErrProtocol)
	errTwice       = fmt.Errorf("%w: a member with the name or the number of another one", ErrProtocol)
)

// keep makes the result of o, but for the types of its members. It keeps
// nothing of o itself: there can be hundreds of thousands of members.
func (b *browser) keep(t *browsed, o wire.Object) {
	t.result = &Type{ID: o.ID, Members: make([]Member, len(o.Members))}
	for i, raw := range o.Members {
		m := &t.result.Members[i]
		m.Name, m.ID, m.DataType = o.Names[i], raw.ID, DataType(raw.Type)
		m.Flags, m.BitFlags = Flags(raw.Flags), BitFlags(raw.BitFlags)
		if raw.Err != nil {
			m.Err = b.shared(raw.Err)
		} else if !m.DataType.known() {
			m.Err = errUnknownType
		} else if m.Name == "" {
			m.Err = errNoName
		}
		if errors.Is(raw.Err, wire.ErrLayout) {
			continue
		}
		m.Length = raw.Length
		if len(raw.Dimensions) > 0 {
			m.Dimensions = make([]Dimension, len(raw.Dimensions))
			for k, d := range raw.Dimensions {
				m.Dimensions[k] = Dimension(d)
			}
		}
		if raw.Struct != 0 {
			t.inner = append(t.inner, innerType{i, raw.Struct})
		}
	}
	t.result.refuseTwice()
}

// refuseTwice marks the members that share a name or a number, and so cannot be
// told apart.
func (t *Type) refuseTwice() {
	names, ids := make(map[string]int, len(t.Members)), make(map[uint32]int, len(t.Members))
	for i := range t.Members {
		m := &t.Members[i]
		first, sameName := names[m.Name]
		other, sameID := ids[m.ID]
		if sameName {
			m.refuse(errTwice)
			t.Members[first].refuse(errTwice)
		} else {
			names[m.Name] = i
		}
		if sameID {
			m.refuse(errTwice)
			t.Members[other].refuse(errTwice)
		} else {
			ids[m.ID] = i
		}
	}
}

// refuse sets Err, unless it has a reason.
func (m *Member) refuse(err error) {
	if m.Err == nil {
		m.Err = err
	}
}

// shared returns the error of this package for one of a member, which are few,
// so that members share it.
func (b *browser) shared(err error) error {
	if b.errs[err] == nil {
		b.errs[err] = readError(err)
	}
	return b.errs[err]
}

// link fills in the types of the members of t, when all types are there.
func (b *browser) link(t *browsed) {
	for _, in := range t.inner {
		m := &t.result.Members[in.member]
		inner, err := b.types[in.id].get()
		m.Struct, m.Err = inner, join(m.Err, err)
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
		for _, in := range t.inner {
			h, err := b.measure(b.types[in.id], level+1)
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
	decode := wire.DecodeExplore
	if id == wire.TypesID {
		decode = wire.DecodeTypes
	}
	payload, err := b.read(ctx, wire.FuncExplore, func(seq uint16, session, integrity uint32) []byte {
		return wire.Explore(seq, session, id, integrity, attrs...)
	})
	if err != nil {
		return nil, err
	}
	objects, err := decode(payload)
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
	return typeIDOf(wire.DecodeTypeID(payload))
}

// typeIDOf has the errors of this package for the answer with the id of a type.
func typeIDOf(id uint32, refused wire.ReturnValue, err error) (uint32, error) {
	if err != nil {
		return 0, readError(err)
	}
	if refused != 0 {
		return 0, refusedItem(refused)
	}
	return id, nil
}

// read sends a request that reads, and returns the payload of its reply.
func (b *browser) read(ctx context.Context, f wire.Function, build func(seq uint16, session, integrity uint32) []byte) ([]byte, error) {
	payload, value, err := b.send(ctx, f, build)
	if err == nil && value != 0 {
		// The public clients read nothing behind such a value either.
		err = &RefusedError{Request: f.String(), Return: uint64(value)}
	}
	return payload, err
}

// send is read for a reply that is of use with a return value other than 0.
func (b *browser) send(ctx context.Context, f wire.Function, build func(seq uint16, session, integrity uint32) []byte) ([]byte, wire.ReturnValue, error) {
	s, limit := b.s, maxBrowseMessage
	var over func()
	needed := func() error { return nil }
	if b.whole != nil {
		k := *b.whole
		limit = containers[k].limit
		// What is too large is noted when it is found, and not after the reply: ctx may
		// end before that, and the next call has to know. So has one that waits for its
		// turn by then.
		over = func() { s.tooLarge(k, errCut) }
		needed = func() error {
			if s.why(k) != nil {
				return errNotAsked
			}
			return nil
		}
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, 0, ErrClosed
	}
	payload, value, err := s.request(ctx, f, wire.Version2, func(seq uint16) []byte {
		s.in.SetLimit(limit, over)
		s.reads++ // the first number is 1, as S7CommPlusDriver counts
		return build(seq, s.id, s.reads)
	}, needed)
	if b.whole != nil {
		return payload, value, err // it has a limit of its own, and comes once in a call
	}
	if b.octets += len(payload); b.octets > maxBrowseOctets {
		return nil, 0, fmt.Errorf("%w of %d octets", errTooMuch, maxBrowseOctets)
	}
	return payload, value, err
}
