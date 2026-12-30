// SPDX-License-Identifier: MIT

package project

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
)

// State says how it is known where the values of a data block or a tag lie.
type State string

const (
	// StateDeclared: names and types, and no offsets. Layout.Notes says why.
	StateDeclared State = "declared"
	// StateComputed: the offsets follow from the declaration by the rules that
	// Siemens documents for standard access. Nothing has confirmed them.
	StateComputed State = "computed"
	// StateVerified: a manifest gives the offsets as TIA Portal shows them, and
	// they are the computed ones.
	StateVerified State = "verified"
	// StateGiven: the project itself says where, in the address of a PLC tag.
	StateGiven State = "given"
)

// Family is a family of CPUs.
type Family string

const (
	FamilyS7300  Family = "S7-300"
	FamilyS7400  Family = "S7-400"
	FamilyS71200 Family = "S7-1200"
	FamilyS71500 Family = "S7-1500"
)

// MaxBlockBytes is the length of the longest data block that gets a layout. It is
// a limit of this package: Siemens says only that the largest block depends on the
// CPU, and documents no absolute address behind byte 65535.
const MaxBlockBytes = 1 << 16

const maxBlockBits = MaxBlockBytes * 8

// Offset is a place in a data block, in bits from its start.
type Offset int

// Byte returns the number of the byte.
func (o Offset) Byte() int { return int(o) / 8 }

// Bit returns the number of the bit in the byte, 0 to 7.
func (o Offset) Bit() int { return int(o) % 8 }

// String returns the offset as TIA Portal shows it: the byte, a point and the bit.
func (o Offset) String() string { return strconv.Itoa(o.Byte()) + "." + strconv.Itoa(o.Bit()) }

// Layout says where the values of a data block lie, and how that is known.
type Layout struct {
	Block  string `json:"block"`
	Number int    `json:"number,omitempty"` // of the source or the manifest; 0 when it is not known
	State  State  `json:"state"`
	Size   int    `json:"size,omitempty"` // of the block in bytes
	// Digest stands for the mapping: the name, number and size of the block, and
	// name, type and offset of every value. It is the same as long as those are.
	// It does not say what a controller runs.
	Digest string `json:"digest,omitempty"`
	// Notes say why the state is not a better one, and why there is no number when
	// several blocks have the same.
	Notes []Issue `json:"notes,omitempty"`

	p  *Project
	b  *DataBlock
	pl *placer
}

// Placed is a value with its place.
type Placed struct {
	Variable
	Offset Offset
	Size   int // in bytes; 1 for a Bool, which is one bit of the byte
}

// Layout computes where the values of a data block lie, and compares that with
// what the manifest gives for the block. The manifest can be nil.
//
// A block without a layout is no error: its state is StateDeclared, and its notes
// have the reasons. An error matches ErrManifest when the manifest does not fit
// the project, and ErrConflict when an offset or the size that it gives is not the
// computed one: then one of the two is wrong, and neither can be used.
func (p *Project) Layout(block string, m *Manifest) (*Layout, error) {
	b := p.Block(block)
	if b == nil {
		return nil, fmt.Errorf("no data block %q in the project", block)
	}
	given, err := m.of(p, b)
	if err != nil {
		return nil, err
	}
	l := &Layout{Block: b.Name, Number: given.Number, State: StateDeclared, p: p, b: b}
	if l.Number == 0 {
		l.Number = b.Number
	}
	pl := &placer{p: p, lists: map[*Member]*placedList{}}
	pl.in = b.Name
	if m != nil {
		pl.family = m.Family
	}
	if given.Number == 0 && p.numbers[b.Number] > 1 {
		l.Number = 0
		pl.note(b.Pos, ReasonNumber, fmt.Sprintf("%d blocks have the number %d", p.numbers[b.Number], b.Number))
	}
	old := pl.family == FamilyS7300 || pl.family == FamilyS7400
	stated := len(given.Offsets) > 0 // TIA Portal shows offsets for standard access only
	switch {
	case b.Access == AccessOptimized:
		if stated || given.Size != 0 {
			return nil, given.fail(ErrManifest, "%q has optimized access: its members have no offsets, and it has no size", b.Name)
		}
		pl.note(b.Pos, ReasonOptimized, "optimized access: the controller arranges the members")
		l.Notes = pl.notes
		return l, nil
	case b.protected():
		pl.note(b.Pos, ReasonProtected, "know-how protection: the source can lack members")
		l.Notes = pl.notes
		return l, nil
	case b.Access == AccessUnspecified && !old && !stated:
		pl.note(b.Pos, ReasonAccess, "the source does not say whether the access is standard")
		l.Notes = pl.notes
		return l, nil
	}

	bits, ok := pl.block(b)
	offsets, err := given.offsets(p, b)
	if err != nil {
		return nil, err
	}
	if !ok {
		l.Notes = pl.notes
		return l, nil
	}
	l.pl, l.State, l.Size, l.Notes = pl, StateComputed, int(align(bits, 8)/8), pl.notes
	if given.Size != 0 && given.Size != l.Size {
		return nil, given.fail(ErrConflict, "%q has %d bytes in the manifest and %d by the rules", b.Name, given.Size, l.Size)
	}
	for _, o := range offsets {
		if at := pl.locate(b, o.steps); at != o.Offset {
			return nil, &Error{Pos: o.Pos, Err: ErrConflict, Text: fmt.Sprintf("%q %s is at %s in the manifest and at %s by the rules", b.Name, cut(o.Path), o.Offset, at)}
		}
	}
	if stated {
		l.State = StateVerified
		for path := range l.Required() {
			if _, ok := offsets[fold(path)]; !ok {
				l.State = StateComputed
				l.Notes = append(l.Notes, Issue{Pos: given.Pos, In: b.Name, Member: path, Reason: ReasonNotGiven, Text: "the manifest does not give every offset; this is the first"})
				break
			}
		}
	}
	l.Digest = pl.digest(l)
	return l, nil
}

// protected reports whether the source says that the block has know-how protection.
func (b *DataBlock) protected() bool {
	v, _ := attribute(b.Attributes, "IsKnowHowProtected")
	return strings.EqualFold(v, "true") || slices.Contains(b.Keywords, "KNOW_HOW_PROTECT")
}

// Variables returns the values of the block with their places, in the order of
// the declaration. A block that is only declared has none here:
// Project.Variables has its names and types.
func (l *Layout) Variables() iter.Seq[Placed] {
	return func(yield func(Placed) bool) {
		if l.pl == nil {
			return
		}
		w := walker{p: l.p, b: l.b, pl: l.pl, yield: func(v Variable, at Offset) bool {
			size, _, _ := elementaryBits(&v.Type)
			return yield(Placed{Variable: v, Offset: at, Size: int(align(size, 8) / 8)})
		}}
		w.block()
	}
}

// Required returns the offsets that a manifest has to give before the layout can
// be verified, with their computed values: those of every member, and of the
// members of the first element of an array. An array of structures or of more than
// one dimension also needs the start of its last element, because where the
// elements in between lie follows from both. It is empty for a block that is only
// declared.
func (l *Layout) Required() iter.Seq2[string, Offset] {
	return func(yield func(string, Offset) bool) {
		switch {
		case l.pl == nil:
		case l.b.Of != nil:
			l.pl.required("", l.b.Of, 0, yield)
		default:
			l.pl.requiredMembers("", l.b.Members, 0, yield)
		}
	}
}

// sizes of the types with a value of their own in bytes, without strings.
var sizes = map[string]Offset{
	"Byte": 1, "Char": 1, "SInt": 1, "USInt": 1,
	"Word": 2, "Int": 2, "UInt": 2, "WChar": 2, "Date": 2, "S5Time": 2,
	"DWord": 4, "DInt": 4, "UDInt": 4, "Real": 4, "Time": 4, "Time_Of_Day": 4,
	"LWord": 8, "LInt": 8, "ULInt": 8, "LReal": 8, "LTime": 8, "LTime_Of_Day": 8, "LDT": 8, "Date_And_Time": 8,
	"DTL": 12,
}

// lacking has the types that a family does not have, from "Overview of the valid
// data types" of the TIA Portal Information System V20.
var lacking = map[Family]map[string]bool{
	FamilyS7300: oldLacks, FamilyS7400: oldLacks,
	FamilyS71200: {
		"LWord": true, "LInt": true, "ULInt": true, "S5Time": true, "LTime": true, "LTime_Of_Day": true, "Date_And_Time": true, "LDT": true,
		"HW_DPMASTER": true, "HW_MODULE": true, "PIP": true, "CONN_R_ID": true,
	},
	FamilyS71500: {},
}

var oldLacks = func() map[string]bool {
	m := map[string]bool{
		"LWord": true, "SInt": true, "USInt": true, "UInt": true, "UDInt": true, "LInt": true, "ULInt": true, "LReal": true,
		"LTime": true, "LTime_Of_Day": true, "LDT": true, "DTL": true, "WChar": true, "WString": true,
	}
	for name := range hardware {
		m[name] = true
	}
	return m
}()

// elementaryBits returns the size of a value in bits, and what its start is a
// multiple of. SInt and USInt are placed like Byte: Siemens names only Byte and
// Char, and the measured blocks have it so.
func elementaryBits(t *Type) (size, to Offset, ok bool) {
	if t.Kind != KindElementary {
		return 0, 0, false
	}
	switch base := t.Base(); base {
	case "Bool":
		return 1, 1, true
	case "String":
		return Offset(t.Length+2) * 8, 16, t.Length > 0
	case "WString":
		return Offset(2*t.Length+4) * 8, 16, t.Length > 0
	default:
		size = sizes[base] * 8
		return size, min(size, 16), true
	}
}

func align(at, to Offset) Offset { return (at + to - 1) / to * to }

// placer places members. It looks at each list of members once.
type placer struct {
	p      *Project
	family Family
	lists  map[*Member]*placedList // by the first member
	notes  []Issue
	in     string
	at     []string
}

type placedList struct {
	offsets []Offset // of the members from the start of the list
	size    Offset   // up to the end of the last member
	ok      bool
}

func (pl *placer) note(pos Position, reason Reason, text string) {
	var path strings.Builder
	for _, name := range pl.at {
		writeName(&path, name)
	}
	pl.notes = append(pl.notes, Issue{Pos: pos, In: pl.in, Member: path.String(), Reason: reason, Text: text})
}

func (pl *placer) block(b *DataBlock) (Offset, bool) {
	if b.Of == nil || b.Of.Kind == KindUser && len(b.Of.Dimensions) == 0 {
		ms := b.Members
		if b.Of != nil {
			ms = pl.p.membersOf(b.Of)
		}
		l := pl.list(ms, b.Pos) // the block ends with its last member
		return l.size, l.ok
	}
	size, _, ok := pl.typ(b.Of, b.Pos)
	return size, ok
}

func (pl *placer) list(ms []Member, pos Position) *placedList {
	if len(ms) == 0 {
		pl.note(pos, ReasonNoSize, "a structure without members")
		return &placedList{}
	}
	if l, ok := pl.lists[&ms[0]]; ok {
		return l
	}
	l := &placedList{offsets: make([]Offset, len(ms)), ok: true}
	pl.lists[&ms[0]] = l
	for i := range ms {
		pl.at = append(pl.at, ms[i].Name)
		size, to, ok := pl.typ(&ms[i].Type, ms[i].Pos)
		if ok {
			l.offsets[i] = align(l.size, to)
			if l.size = l.offsets[i] + size; l.size > maxBlockBits {
				pl.note(ms[i].Pos, ReasonTooLarge, "ends after byte "+strconv.Itoa(MaxBlockBytes-1))
				ok = false
			}
		}
		pl.at = pl.at[:len(pl.at)-1]
		if !ok {
			l.ok = false
			if l.size > maxBlockBits {
				break
			}
		}
	}
	return l
}

// typ returns the size of a type in bits and what its start is a multiple of.
func (pl *placer) typ(t *Type, pos Position) (size, to Offset, ok bool) {
	size, to, ok = pl.element(t, pos)
	if len(t.Dimensions) == 0 {
		return size, to, ok
	}
	for _, d := range t.Dimensions {
		switch {
		case d.Text != "":
			pl.note(pos, ReasonConstant, "Array["+cut(d.Text)+"]")
			ok = false
		case d.Low < -32768 || d.High > 32767:
			pl.note(pos, ReasonTooLarge, fmt.Sprintf("Array[%d..%d]: with standard access the limits are -32768 to 32767", d.Low, d.High))
			ok = false
		}
	}
	if !ok {
		return 0, 0, false
	}
	steps := strides(t.Dimensions, size, to)
	first := t.Dimensions[0]
	if size = align(steps[0]*Offset(first.High-first.Low+1), 16); size > maxBlockBits {
		pl.note(pos, ReasonTooLarge, "an array of more than "+strconv.Itoa(MaxBlockBytes)+" bytes")
		return 0, 0, false
	}
	return size, 16, true
}

// strides returns, for each dimension, how far an index is from the next one. A
// result over maxBlockBits stands for all that is too far.
func strides(ds []Dimension, size, to Offset) []Offset {
	steps := make([]Offset, len(ds))
	row := to // a new dimension starts at the next byte, or word
	if to == 1 {
		row = 8
	}
	step := align(size, to)
	for i := len(ds) - 1; i >= 0; i-- {
		steps[i] = min(step, maxBlockBits+1)
		step = align(steps[i]*Offset(ds[i].High-ds[i].Low+1), row)
	}
	return steps
}

func (pl *placer) element(t *Type, pos Position) (size, to Offset, ok bool) {
	switch t.Kind {
	case KindStruct:
		l := pl.list(t.Members, pos)
		return align(l.size, 16), 16, l.ok
	case KindUser:
		u := pl.p.Type(t.Name)
		in, at := pl.in, pl.at
		pl.in, pl.at = u.Name, nil
		l := pl.list(u.Members, u.Pos)
		pl.in, pl.at = in, at
		return align(l.size, 16), 16, l.ok
	case KindMissing:
		pl.note(pos, ReasonMissingType, cut(t.Name))
		return 0, 0, false
	}
	if lacking[pl.family][t.Name] {
		pl.note(pos, ReasonFamily, t.Name+" does not exist on the "+string(pl.family))
		return 0, 0, false
	}
	size, to, ok = elementaryBits(t)
	if !ok {
		reason := ReasonConstant // the length of a string
		if t.Kind == KindSystem {
			reason = ReasonSystemType
		}
		pl.note(pos, reason, cut(t.Name))
	}
	return size, to, ok
}

// offset returns the place of a member from the start of its list, or 0 without a
// placer.
func (pl *placer) offset(ms []Member, i int) Offset {
	if pl == nil {
		return 0
	}
	return pl.lists[&ms[0]].offsets[i]
}

// strides returns the distances in an array that was placed. It changes nothing: a
// layout can be read by several goroutines.
func (pl *placer) strides(t *Type) []Offset {
	if pl == nil {
		return make([]Offset, len(t.Dimensions))
	}
	size, to, ok := elementaryBits(t)
	if !ok {
		size, to = align(pl.lists[&pl.p.membersOf(t)[0]].size, 16), 16
	}
	return strides(t.Dimensions, size, to)
}

// locate returns the place of what the steps lead to. The steps are known to lead
// to something: Project.find.
func (pl *placer) locate(b *DataBlock, steps []step) Offset {
	t, at := b.typ(), Offset(0)
	for _, s := range steps {
		if s.name == "" {
			for i, stride := range pl.strides(&t) {
				at += stride * Offset(s.index[i]-t.Dimensions[i].Low)
			}
			t.Dimensions = nil
			continue
		}
		ms := pl.p.membersOf(&t)
		for i := range ms {
			if fold(ms[i].Name) == fold(s.name) {
				at += pl.offset(ms, i)
				t = ms[i].Type
				break
			}
		}
	}
	return at
}

func (pl *placer) requiredMembers(within string, ms []Member, base Offset, yield func(string, Offset) bool) bool {
	for i := range ms {
		var path strings.Builder
		path.WriteString(within)
		writeName(&path, ms[i].Name)
		at := base + pl.offset(ms, i)
		if !yield(path.String(), at) || !pl.required(path.String(), &ms[i].Type, at, yield) {
			return false
		}
	}
	return true
}

func (pl *placer) required(path string, t *Type, at Offset, yield func(string, Offset) bool) bool {
	inner := t.Kind == KindStruct || t.Kind == KindUser
	if n := len(t.Dimensions); n > 1 || n == 1 && inner {
		first, last, far := make([]int, n), make([]int, n), Offset(0)
		for i, stride := range pl.strides(t) {
			first[i], last[i] = t.Dimensions[i].Low, t.Dimensions[i].High
			far += stride * Offset(last[i]-first[i])
		}
		var element strings.Builder
		element.WriteString(path)
		writeIndex(&element, last)
		if far > 0 && !yield(element.String(), at+far) {
			return false
		}
		element.Reset()
		element.WriteString(path)
		writeIndex(&element, first)
		path = element.String()
	}
	return !inner || pl.requiredMembers(path, pl.p.membersOf(t), at, yield)
}

// digest hashes the mapping. A type of the sources and a structure with the same
// members are the same mapping.
func (pl *placer) digest(l *Layout) string {
	done := map[*Member]string{}
	b := fmt.Appendf(nil, "s7-mapping/1 %q %d %d\n", l.b.Name, l.Number, l.Size)
	if l.b.Of != nil {
		b = pl.appendType(b, l.b.Of, done)
	} else {
		b = append(b, pl.hashMembers(l.b.Members, done)...)
	}
	return hexSum(b)
}

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (pl *placer) hashMembers(ms []Member, done map[*Member]string) string {
	if s, ok := done[&ms[0]]; ok {
		return s
	}
	var b []byte
	for i := range ms {
		b = fmt.Appendf(b, "%q %d ", ms[i].Name, pl.offset(ms, i))
		b = pl.appendType(b, &ms[i].Type, done)
	}
	s := hexSum(b)
	done[&ms[0]] = s
	return s
}

func (pl *placer) appendType(b []byte, t *Type, done map[*Member]string) []byte {
	for _, d := range t.Dimensions {
		b = fmt.Appendf(b, "%d..%d ", d.Low, d.High)
	}
	name := t.Name
	if t.Kind == KindStruct || t.Kind == KindUser {
		name = "{" + pl.hashMembers(pl.p.membersOf(t), done) + "}"
	}
	return fmt.Appendf(b, "%s %d\n", name, t.Length)
}
