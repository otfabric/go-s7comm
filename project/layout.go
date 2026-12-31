// SPDX-License-Identifier: MIT

package project

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"iter"
	"slices"
	"strconv"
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
	in *placedList

	placed bool // its values have a place
}

// Placed is a value with its place.
type Placed struct {
	Variable
	Offset Offset
	Size   int // in bytes; 1 for a Bool, which is one bit of the byte. A type of the controller, such as IEC_TIMER, is one value
}

// Layout computes where the values of a data block lie, and compares that with
// what the manifest gives for the block. The manifest can be nil.
//
// A block without a layout is no error: its state is StateDeclared, and its notes
// have the reasons. An error matches ErrManifest when the manifest does not fit
// the project, and ErrConflict when an offset or the size that it gives is not the
// computed one: then one of the two is wrong, and neither can be used. It matches
// ErrLimit when the notes have more than MaxBytes of paths.
//
// Each call checks the whole manifest. For more than one block use Layouts.
func (p *Project) Layout(block string, m *Manifest) (l *Layout, err error) {
	for l, err = range p.Layouts(m, block) { // there is one for each name
	}
	return l, err
}

// Layouts is Layout for the data blocks with these names, in their order, or for all in
// the order of Project.Blocks when there are no names. It checks the manifest once, and
// places a type that several blocks have once, so it is faster than a call for each. It
// ends after the first error, and there is no layout with it.
func (p *Project) Layouts(m *Manifest, blocks ...string) iter.Seq2[*Layout, error] {
	return func(yield func(*Layout, error) bool) {
		of := make([]*DataBlock, 0, len(p.Blocks))
		for _, name := range blocks {
			b := p.Block(name)
			if b == nil {
				yield(nil, fmt.Errorf("no data block %q in the project", name))
				return
			}
			of = append(of, b)
		}
		if len(blocks) == 0 {
			for i := range p.Blocks {
				of = append(of, &p.Blocks[i])
			}
		}
		given, err := m.check(p)
		if err != nil {
			yield(nil, err)
			return
		}
		lists := map[*Member]*placedList{}
		for _, b := range of {
			pl := &placer{p: p, lists: lists}
			if m != nil {
				pl.family = m.Family
			}
			l, err := pl.layout(b, given[fold(b.Name)])
			if !yield(l, err) || err != nil {
				return
			}
		}
	}
}

func (pl *placer) layout(b *DataBlock, given ManifestBlock) (*Layout, error) {
	p := pl.p
	var notes []Issue
	l := &Layout{Block: b.Name, Number: given.Number, State: StateDeclared, p: p, b: b}
	if l.Number == 0 {
		l.Number = b.Number
	}
	if given.Number == 0 && p.numbers[b.Number] > 1 {
		l.Number = 0
		notes = append(notes, Issue{Pos: b.Pos, In: b.Name, Reason: ReasonNumber, Text: fmt.Sprintf("%d blocks have the number %d", p.numbers[b.Number], b.Number)})
	}
	old := pl.family == FamilyS7300 || pl.family == FamilyS7400
	stated := len(given.Offsets) > 0 // TIA Portal shows offsets for standard access only
	switch {
	case b.Access == AccessOptimized:
		if stated || given.Size != 0 {
			return nil, given.fail(ErrManifest, "%q has optimized access: its members have no offsets, and it has no size", b.Name)
		}
		l.Notes = append(notes, Issue{Pos: b.Pos, In: b.Name, Reason: ReasonOptimized, Text: "optimized access: the controller arranges the members"})
		return l, nil
	case b.protected():
		l.Notes = append(notes, Issue{Pos: b.Pos, In: b.Name, Reason: ReasonProtected, Text: "know-how protection: the source can lack members"})
		return l, nil
	case b.Access == AccessUnspecified && !old && !stated:
		l.Notes = append(notes, Issue{Pos: b.Pos, In: b.Name, Reason: ReasonAccess, Text: "the source does not say whether the access is standard"})
		return l, nil
	}

	is := pl.block(b)
	offsets, err := given.offsets(p, b)
	if err != nil {
		return nil, err
	}
	if !is.ok {
		r := reasons{notes: notes, seen: map[*placedList]bool{}}
		if !r.add(pl.marks, b.Name, nil) {
			return nil, &Error{Pos: b.Pos, Err: ErrLimit, Text: fmt.Sprintf("%q has notes with more than %d bytes of paths", b.Name, MaxBytes)}
		}
		l.Notes = r.notes
		return l, nil
	}
	l.in, l.placed, l.State, l.Size, l.Notes = is.in, true, StateComputed, int(align(is.size, 8)/8), notes
	if given.Size != 0 && given.Size != l.Size {
		return nil, given.fail(ErrConflict, "%q has %d bytes in the manifest and %d by the rules", b.Name, given.Size, l.Size)
	}
	for _, o := range offsets {
		if at := p.locate(b, l.in, o.steps); at != o.Offset {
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
	l.Digest = l.digest()
	return l, nil
}

// protected reports whether the source says that the block has know-how protection. An
// attribute that says so with a value that is not known counts as protection.
func (b *DataBlock) protected() bool {
	return slices.Contains(b.Keywords, "KNOW_HOW_PROTECT") || slices.ContainsFunc(b.Attributes, func(a Attribute) bool {
		return fold(a.Name) == "isknowhowprotected" && fold(a.Value) != "false"
	})
}

// Variables returns the values of the block with their places, in the order of
// the declaration. A block that is only declared has none here:
// Project.Variables has its names and types.
func (l *Layout) Variables() iter.Seq[Placed] {
	return func(yield func(Placed) bool) {
		for v, path := range l.Values() {
			v.Path = path()
			if !yield(v) {
				return
			}
		}
	}
}

// Values is Variables for a program that does not need the path of every value, which
// takes most of the time when structures with long names are in each other. Variable.Path
// is empty, and the function returns it until the next value comes.
func (l *Layout) Values() iter.Seq2[Placed, func() string] {
	return func(yield func(Placed, func() string) bool) {
		if !l.placed {
			return
		}
		w := walker{p: l.p, b: l.b}
		path := w.path
		var last Type // most often a value has the type of the one before it
		size := 0
		w.yield = func(v Variable, at Offset) bool {
			if t := &v.Type; t.Name != last.Name || t.Length != last.Length || t.Kind != last.Kind || t.Of != last.Of {
				last, size = v.Type, v.Type.Size()
			}
			return yield(Placed{Variable: v, Offset: at, Size: size}, path)
		}
		w.block(l.in)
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
		if l.placed {
			t := l.b.typ()
			l.p.required(nil, &t, l.in, 0, yield)
		}
	}
}

func align(at, to Offset) Offset { return (at + to - 1) / to * to }

// placer places the members of one data block. It looks at each list of members once.
type placer struct {
	p      *Project
	family Family
	lists  map[*Member]*placedList // by the first member; they serve the next block too
	marks  []mark                  // of the list that is placed, or of the block
	member string                  // that is placed in the list
}

// mark is a reason why a list has no place, or a list in it that has one.
type mark struct {
	member string // "" for the block itself
	pos    Position
	reason Reason
	text   string
	in     *placedList // nil for a reason
	of     string      // the user-defined type that in has the members of
}

// placedList is a list of members with their places. It does not change once it is made,
// apart from hash, which only Layouts uses: several layouts have it, and goroutines read
// those.
type placedList struct {
	offsets []Offset      // of the members from the start of the list
	inner   []*placedList // for each member that is made of members, also for an array of them
	size    Offset        // up to the end of the last member
	ok      bool
	marks   []mark // why it is not
	hash    string
}

// member returns the place of a member from the start of its list, and the list in it.
// Without a list nothing has a place.
func (l *placedList) member(i int) (Offset, *placedList) {
	if l == nil {
		return 0, nil
	}
	return l.offsets[i], l.inner[i]
}

// extent is what a type takes.
type extent struct {
	size Offset // in bits
	to   Offset // its start is a multiple of this
	in   *placedList
	ok   bool
}

func (pl *placer) note(pos Position, reason Reason, text string) {
	pl.marks = append(pl.marks, mark{member: pl.member, pos: pos, reason: reason, text: text})
}

// reasons makes the notes of a block from the marks. A list that is there more than once
// has them once.
type reasons struct {
	notes []Issue
	seen  map[*placedList]bool
	bytes int // of the paths
}

// add returns false when the paths have more than MaxBytes.
func (r *reasons) add(marks []mark, in string, path []byte) bool {
	for _, m := range marks {
		in, path := in, path // of this one
		if m.member != "" {
			path = appendName(path, m.member)
		}
		switch {
		case m.in == nil:
			if r.bytes += len(path); r.bytes > MaxBytes {
				return false
			}
			r.notes = append(r.notes, Issue{Pos: m.pos, In: in, Member: string(path), Reason: m.reason, Text: m.text})
			continue
		case r.seen[m.in]:
			continue
		case m.of != "":
			in, path = m.of, nil // a type has its own paths
		}
		r.seen[m.in] = true
		if !r.add(m.in.marks, in, path) {
			return false
		}
	}
	return true
}

func (pl *placer) block(b *DataBlock) extent {
	if b.Of == nil || b.Of.Kind == KindUser && len(b.Of.Dimensions) == 0 {
		t := b.typ()
		of := ""
		if b.Of != nil {
			of = pl.p.Type(b.Of.Name).Name
		}
		l := pl.list(pl.p.membersOf(&t), b.Pos, of) // the block ends with its last member
		return extent{size: l.size, in: l, ok: l.ok}
	}
	is := pl.typ(b.Of, b.Pos)
	if b.Of.Kind == KindSystem && len(b.Of.Dimensions) == 0 {
		is.size = Offset(b.Of.Size()) * 8 // as with a type of the sources, no byte after it
	}
	return is
}

// list places a list of members. of is the user-defined type that has them, or "".
func (pl *placer) list(ms []Member, pos Position, of string) *placedList {
	var l *placedList
	if len(ms) == 0 {
		l = &placedList{marks: []mark{{pos: pos, reason: ReasonNoSize, text: "a structure without members"}}}
	} else if l = pl.lists[&ms[0]]; l == nil {
		marks, member := pl.marks, pl.member
		pl.marks = nil
		l = pl.place(ms)
		pl.lists[&ms[0]] = l
		l.marks, pl.marks, pl.member = pl.marks, marks, member
	}
	if !l.ok {
		pl.marks = append(pl.marks, mark{member: pl.member, in: l, of: of})
	}
	return l
}

func (pl *placer) place(ms []Member) *placedList {
	l := &placedList{offsets: make([]Offset, len(ms)), inner: make([]*placedList, len(ms)), ok: true}
	for i := range ms {
		pl.member = ms[i].Name
		is := pl.typ(&ms[i].Type, ms[i].Pos)
		if !is.ok {
			l.ok = false
			continue
		}
		l.offsets[i], l.inner[i] = align(l.size, is.to), is.in
		if l.size = l.offsets[i] + is.size; l.size > maxBlockBits {
			pl.note(ms[i].Pos, ReasonTooLarge, "ends after byte "+strconv.Itoa(MaxBlockBytes-1))
			l.ok = false
			break
		}
	}
	return l
}

// typ returns what a type takes.
func (pl *placer) typ(t *Type, pos Position) extent {
	is := pl.element(t, pos)
	if len(t.Dimensions) == 0 {
		return is
	}
	for _, d := range t.Dimensions {
		switch {
		case d.Text != "":
			pl.note(pos, ReasonConstant, "Array["+cut(d.Text)+"]")
			is.ok = false
		case d.Low < -32768 || d.High > 32767:
			pl.note(pos, ReasonTooLarge, fmt.Sprintf("Array[%d..%d]: with standard access the limits are -32768 to 32767", d.Low, d.High))
			is.ok = false
		}
	}
	if !is.ok {
		return extent{}
	}
	if is.size = align(times(strides(t.Dimensions, is.size, is.to)[0], t.Dimensions[0]), 16); is.size > maxBlockBits {
		pl.note(pos, ReasonTooLarge, "an array of more than "+strconv.Itoa(MaxBlockBytes)+" bytes")
		return extent{}
	}
	is.to = 16
	return is
}

// tooFar stands for each distance that is longer than a data block.
const tooFar = maxBlockBits + 1

// times returns how far the elements of a dimension reach that are step from each other.
// It does not multiply what is too far: with an int of 32 bits the product can be a small
// number again.
func times(step Offset, d Dimension) Offset {
	n := Offset(d.High - d.Low + 1)
	if step > maxBlockBits/n {
		return tooFar
	}
	return step * n
}

// strides returns, for each dimension, how far an index is from the next one.
func strides(ds []Dimension, size, to Offset) []Offset {
	steps := make([]Offset, len(ds))
	row := to // a new dimension starts at the next byte, or word
	if to == 1 {
		row = 8
	}
	step := align(size, to)
	for i := len(ds) - 1; i >= 0; i-- {
		steps[i] = min(step, tooFar)
		step = align(times(steps[i], ds[i]), row)
	}
	return steps
}

func (pl *placer) element(t *Type, pos Position) extent {
	switch t.Kind {
	case KindStruct:
		l := pl.list(t.Members, pos, "")
		return extent{align(l.size, 16), 16, l, l.ok}
	case KindUser:
		u := pl.p.Type(t.Name)
		l := pl.list(u.Members, u.Pos, u.Name)
		return extent{align(l.size, 16), 16, l, l.ok}
	case KindMissing:
		pl.note(pos, ReasonMissingType, cut(t.Name))
		return extent{}
	}
	if pl.family.lacks(t) {
		pl.note(pos, ReasonFamily, t.Name+" does not exist on the "+string(pl.family))
		return extent{}
	}
	if t.Kind == KindSystem {
		size := systemBits(t)
		if size == 0 {
			pl.note(pos, ReasonSystemType, cut(t.Name))
		}
		return extent{size: size, to: 16, ok: size != 0}
	}
	size, to, ok := elementaryBits(t)
	if !ok {
		pl.note(pos, ReasonConstant, cut(t.Name)) // the length of a string
	}
	return extent{size: size, to: to, ok: ok}
}

// steps returns the distances in an array. l is the list of an element that is made of
// members.
func (l *placedList) steps(t *Type) []Offset {
	size, to, ok := elementaryBits(t)
	switch {
	case ok:
	case t.Kind == KindSystem:
		size, to = systemBits(t), 16
	case l == nil: // it was not placed
		return make([]Offset, len(t.Dimensions))
	default:
		size, to = align(l.size, 16), 16
	}
	return strides(t.Dimensions, size, to)
}

// locate returns the place of what the steps lead to. The steps are known to lead
// to something: Project.find.
func (p *Project) locate(b *DataBlock, in *placedList, steps []step) Offset {
	t, at := b.typ(), Offset(0)
	for _, s := range steps {
		if s.name == "" {
			for i, stride := range in.steps(&t) {
				at += stride * Offset(s.index[i]-t.Dimensions[i].Low)
			}
			t.Dimensions = nil
			continue
		}
		ms := p.membersOf(&t)
		for i := range ms {
			if fold(ms[i].Name) == fold(s.name) {
				var from Offset
				from, in = in.member(i)
				at += from
				t = ms[i].Type
				break
			}
		}
	}
	return at
}

func (p *Project) required(path []byte, t *Type, in *placedList, at Offset, yield func(string, Offset) bool) bool {
	inner := t.Kind == KindStruct || t.Kind == KindUser
	if n := len(t.Dimensions); n > 1 || n == 1 && inner {
		first, last, far := make([]int, n), make([]int, n), Offset(0)
		for i, stride := range in.steps(t) {
			first[i], last[i] = t.Dimensions[i].Low, t.Dimensions[i].High
			far += stride * Offset(last[i]-first[i])
		}
		if far > 0 && !yield(string(appendIndex(path, last)), at+far) {
			return false
		}
		path = appendIndex(path, first)
	}
	if !inner {
		return true
	}
	ms := p.membersOf(t)
	for i := range ms {
		from, of := in.member(i)
		path := appendName(path, ms[i].Name)
		if !yield(string(path), at+from) || !p.required(path, &ms[i].Type, of, at+from, yield) {
			return false
		}
	}
	return true
}

// digest hashes the mapping. A type of the sources and a structure with the same
// members are the same mapping.
func (l *Layout) digest() string {
	b := fmt.Appendf(nil, "s7-mapping/1 %q %d %d\n", l.b.Name, l.Number, l.Size)
	if l.b.Of != nil {
		b = l.p.appendType(b, l.b.Of, l.in)
	} else {
		b = append(b, l.p.hashMembers(l.b.Members, l.in)...)
	}
	return hexSum(b)
}

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (p *Project) hashMembers(ms []Member, in *placedList) string {
	if in.hash != "" {
		return in.hash
	}
	var b []byte
	for i := range ms {
		at, of := in.member(i)
		b = fmt.Appendf(b, "%q %d ", ms[i].Name, at)
		b = p.appendType(b, &ms[i].Type, of)
	}
	in.hash = hexSum(b)
	return in.hash
}

func (p *Project) appendType(b []byte, t *Type, in *placedList) []byte {
	for _, d := range t.Dimensions {
		b = fmt.Appendf(b, "%d..%d ", d.Low, d.High)
	}
	name := t.Name
	if t.Of != "" {
		name += ":" + t.Of
	}
	if t.Kind == KindStruct || t.Kind == KindUser {
		name = "{" + p.hashMembers(p.membersOf(t), in) + "}"
	}
	return fmt.Appendf(b, "%s %d\n", name, t.Length)
}
