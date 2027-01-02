// SPDX-License-Identifier: MIT

package project

import (
	"cmp"
	"iter"
	"slices"
	"strconv"
	"strings"
)

// resolve connects what the sources say about each other: the types that members
// name, and the variables that start values are for.
func (r *reader) resolve() error {
	p := r.p
	if err := r.tables(); err != nil {
		return err
	}
	for i := range p.Types {
		r.in = p.Types[i].Name
		if err := r.typesOf(p.Types[i].Members); err != nil {
			return err
		}
	}
	for i := range p.Blocks {
		b := &p.Blocks[i]
		r.in = b.Name
		if b.Of != nil {
			if err := r.typeOf(b.Of, b.Pos); err != nil {
				return err
			}
		}
		if err := r.typesOf(b.Members); err != nil {
			return err
		}
	}
	if err := r.checkDepth(); err != nil {
		return err
	}
	if err := r.uses(); err != nil {
		return err
	}
	ix := index{}
	var err error
	for i := range p.Types {
		u := &p.Types[i]
		r.in = u.Name
		if u.starts, err = r.startsOf(ix, Type{Kind: KindStruct, Members: u.Members}, u.Starts); err != nil {
			return err
		}
	}
	for i := range p.Blocks {
		b := &p.Blocks[i]
		r.in = b.Name
		if b.starts, err = r.startsOf(ix, b.typ(), b.Starts); err != nil {
			return err
		}
		if b.Number != 0 {
			p.numbers[b.Number]++
		}
	}
	for i := range p.Blocks {
		if b := &p.Blocks[i]; p.numbers[b.Number] > 1 {
			r.in = b.Name
			if err := r.issueAt(b.Pos, "", ReasonNumber, strconv.Itoa(b.Number)); err != nil {
				return err
			}
		}
	}
	if err := r.contradictions(); err != nil {
		return err
	}
	order := make(map[string]int, len(p.Sources))
	for i, s := range p.Sources {
		order[s.Name] = i
	}
	slices.SortStableFunc(p.Issues, func(a, b Issue) int {
		return cmp.Or(cmp.Compare(order[a.Pos.Source], order[b.Pos.Source]), cmp.Compare(a.Pos.Line, b.Pos.Line))
	})
	return nil
}

// startIndex finds start values by the steps to what they are for. Their paths are not
// compared: with long names and large arrays that is most of the work.
type startIndex struct {
	next map[startStep]int // the place that a step leads to; it begins at place 0
	has  []int             // the number of the start value for each place, or -1
}

// startStep is a step from a place.
type startStep struct {
	from int
	name string // folded, or "" for an element
	at   int    // the number of the element
}

// add adds the start value k, and reports whether there was one for the same.
func (x *startIndex) add(steps []step, k int) (twice bool) {
	if x.next == nil {
		x.next, x.has = map[startStep]int{}, []int{-1}
	}
	at := 0
	for _, s := range steps {
		to := startStep{at, fold(s.name), s.at}
		next, ok := x.next[to]
		if !ok {
			next = len(x.has)
			x.next[to], x.has = next, append(x.has, -1)
		}
		at = next
	}
	twice, x.has[at] = x.has[at] >= 0, k
	return twice
}

// startsOf finds the variables of a block or type that start values are for.
func (r *reader) startsOf(ix index, t Type, starts []StartValue) (startIndex, error) {
	var out startIndex
	for k := range starts {
		s, twice := &starts[k], false
		of, _, ok := r.p.find(ix, t, s.steps)
		if ok {
			twice = out.add(s.steps, k)
		}
		if !ok || twice || !of.single() {
			if err := r.issueAt(s.Pos, s.Path, ReasonStart, cut(s.Text)); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// typ returns the type that a block would have as a variable.
func (b *DataBlock) typ() Type {
	if b.Of != nil {
		return *b.Of
	}
	return Type{Kind: KindStruct, Members: b.Members}
}

// typesOf finds the types that members name.
func (r *reader) typesOf(ms []Member) error {
	for i := range ms {
		r.at = append(r.at, ms[i].Name)
		if err := r.typeOf(&ms[i].Type, ms[i].Pos); err != nil {
			return err
		}
		r.at = r.at[:len(r.at)-1]
	}
	return nil
}

func (r *reader) typeOf(t *Type, pos Position) error {
	if err := r.constantsOf(t, pos); err != nil {
		return err
	}
	if r.unclear(t) {
		name := cut(t.Name)
		t.Kind = KindMissing
		return r.issue(pos, ReasonMissingType, name+": the controller and the project have a type of this name")
	}
	switch t.Kind {
	case KindStruct:
		return r.typesOf(t.Members)
	case KindMissing, KindSystem:
		if u := r.p.Type(t.Name); u != nil {
			t.Kind, t.Name = KindUser, u.Name
			return nil
		}
		if n := r.p.NamedType(t.Name); n != nil {
			t.Kind, t.Name, t.Of = KindElementary, n.Name, n.Base
			return nil
		}
		reason := ReasonMissingType
		if t.Kind == KindSystem {
			reason = ReasonSystemType
		}
		return r.issue(pos, reason, cut(t.Name))
	}
	return nil
}

// unclear reports whether t can be a type of the controller or one of the project. That
// of the project is written with quotation marks and the other one without; when both
// have the name, a source that leaves them out says neither. That holds as well for a type
// of the project that was left out. The elementary types are
// words of the language, and always themselves.
func (r *reader) unclear(t *Type) bool {
	k := t.known()
	if k == nil || k.kind == KindElementary && k.base == "" {
		return false
	}
	for _, name := range []string{k.name, k.also} {
		if name != "" && (r.p.Type(name) != nil || r.p.NamedType(name) != nil || r.lost[fold(name)]) {
			return true
		}
	}
	return false
}

// constantsOf puts in the values of the constants in array limits and lengths.
func (r *reader) constantsOf(t *Type, pos Position) error {
	for i := range t.Dimensions {
		d := &t.Dimensions[i]
		if d.Text == "" {
			continue
		}
		known := r.p.limits(*d)
		if known.Text != "" {
			if err := r.issue(pos, ReasonConstant, "Array["+cut(d.Text)+"]"); err != nil {
				return err
			}
			continue
		}
		*d = known
		r.pos = pos
		if err := r.checkDimensions(t.Dimensions); err != nil {
			return err
		}
	}
	if t.LengthText != "" {
		if n, ok := r.p.number(t.LengthText); ok && n >= 1 && n <= longest(t) {
			t.Length, t.LengthText = n, ""
			return nil
		}
		return r.issue(pos, ReasonConstant, t.Name+"["+cut(t.LengthText)+"]")
	}
	return nil
}

// limits puts in the values of the constants of a dimension. It returns one with a text as
// it is when they are not known.
func (p *Project) limits(d Dimension) Dimension {
	low, high, _ := strings.Cut(d.Text, "..")
	l, okLow := p.number(low)
	h, okHigh := p.number(high)
	if !okLow || !okHigh {
		return d
	}
	return Dimension{Low: l, High: h}
}

// number returns the value of a number, or of a constant or a named value (Type#Name)
// that is one.
func (p *Project) number(text string) (int, bool) {
	// What is a number is one, and not the constant that somebody gave that name.
	if n, err := strconv.ParseInt(text, 10, 32); err == nil {
		return int(n), true
	}
	if c := p.Constant(strings.Trim(text, "\"")); c != nil {
		text = c.Value
	} else if typ, name, ok := strings.Cut(text, "#"); ok {
		if n := p.NamedType(strings.Trim(typ, "\"")); n != nil {
			if i, ok := n.values[fold(strings.Trim(name, "\""))]; ok {
				text = n.Values[i].Value
			}
		}
	}
	n, err := strconv.ParseInt(text, 10, 32)
	return int(n), err == nil
}

// checkDepth refuses types that contain themselves, and those nested too deep.
func (r *reader) checkDepth() error {
	const visiting = -1
	depths := make([]int, len(r.p.Types)) // of the types that were looked at
	var ofType func(t *Type, level int, pos Position) (int, error)
	ofMembers := func(ms []Member, level int, pos Position) (depth int, err error) {
		if level > MaxDepth {
			r.pos = pos
			return 0, r.fail(ErrLimit, "types and structures deeper than %d", MaxDepth)
		}
		for i := range ms {
			d, err := ofType(&ms[i].Type, level+1, ms[i].Pos)
			if err != nil {
				return 0, err
			}
			depth = max(depth, d)
		}
		return depth + 1, nil
	}
	ofType = func(t *Type, level int, pos Position) (int, error) {
		switch t.Kind {
		case KindStruct:
			return ofMembers(t.Members, level, pos)
		case KindUser:
			i := r.p.types[fold(t.Name)]
			u := &r.p.Types[i]
			switch d := depths[i]; {
			case d == visiting:
				r.pos = u.Pos
				return 0, r.fail(ErrSyntax, "type %q contains itself", u.Name)
			case d > 0 && level+d-1 <= MaxDepth:
				return d, nil
			}
			depths[i] = visiting
			d, err := ofMembers(u.Members, level, u.Pos)
			depths[i] = d
			return d, err
		}
		return 0, nil
	}
	for i := range r.p.Types {
		if _, err := ofType(&Type{Kind: KindUser, Name: r.p.Types[i].Name}, 1, r.p.Types[i].Pos); err != nil {
			return err
		}
	}
	for i := range r.p.Blocks {
		b := &r.p.Blocks[i]
		if b.Of != nil {
			if _, err := ofType(b.Of, 1, b.Pos); err != nil {
				return err
			}
		} else if _, err := ofMembers(b.Members, 1, b.Pos); err != nil {
			return err
		}
	}
	return nil
}

// single reports whether a variable of the type is one value.
func (t *Type) single() bool { return t.Kind == KindElementary && len(t.Dimensions) == 0 }

// index finds members by name. It is made for each list of members once.
type index map[*Member]map[string]int

// member returns the number of a member, or -1.
func (ix index) member(ms []Member, name string) int {
	if len(ms) == 0 {
		return -1
	}
	names, ok := ix[&ms[0]]
	if !ok {
		names = make(map[string]int, len(ms))
		for i := range ms {
			names[fold(ms[i].Name)] = i
		}
		ix[&ms[0]] = names
	}
	if i, ok := names[fold(name)]; ok {
		return i
	}
	return -1
}

// membersOf returns the members of a structure or user-defined type.
func (p *Project) membersOf(t *Type) []Member {
	if t.Kind == KindUser {
		if u := p.Type(t.Name); u != nil {
			return u.Members
		}
	}
	return t.Members
}

// find returns the type of what the steps lead to in a variable of type t, with the member
// that is declared for it, or nil, and gives the steps the numbers of their elements.
func (p *Project) find(ix index, t Type, steps []step) (Type, *Member, bool) {
	var m *Member
	for k := range steps {
		s := &steps[k]
		if s.name == "" {
			if len(s.index) != len(t.Dimensions) {
				return t, nil, false
			}
			s.at = 0
			for i, n := range s.index {
				d := t.Dimensions[i]
				if d.Text != "" || n < d.Low || n > d.High {
					return t, nil, false
				}
				s.at = s.at*(d.High-d.Low+1) + n - d.Low // below MaxElements
			}
			t.Dimensions = nil
			continue
		}
		if len(t.Dimensions) > 0 {
			return t, nil, false
		}
		ms := p.membersOf(&t)
		i := ix.member(ms, s.name)
		if i < 0 {
			return t, nil, false
		}
		m = &ms[i]
		t = m.Type
	}
	return t, m, true
}

// StartFrom says where the start value of a variable comes from.
type StartFrom string

const (
	StartFromBlock       StartFrom = "block"       // DataBlock.Starts
	StartFromDeclaration StartFrom = "declaration" // the declaration in the block
	StartFromType        StartFrom = "type"        // a user-defined type: the declaration, or UserType.Starts
	StartFromNone        StartFrom = "none"        // the sources give none: the default of the type
	StartFromUnclear     StartFrom = "unclear"     // the sources give one to the whole array or structure, which is not taken apart
)

// Variable is one value of a data block.
type Variable struct {
	Path  string    // such as Motor[2].Speed
	Type  Type      // never an array, a structure or a type of the sources
	Start string    // as written; "" when From is none or unclear
	From  StartFrom // where Start comes from
	// Member is the declaration that the variable comes from, also for an element
	// of an array. It is nil in a block that is declared of an array.
	Member *Member
	// Retain says that it is declared as retentive, or something around it is. The keywords
	// RETAIN and NON_RETAIN of the block are not in it.
	Retain bool
}

// Variables returns every value of a block, in the order of the declaration, with
// the elements of arrays and the members of types. An array whose limits are not
// known, and a type whose members are not known, is one variable without its parts:
// Type.Kind is then missing or system, or Type.Dimensions is not empty.
//
// The number of variables is not limited: types of arrays of types can make it
// very large. The sequence makes them one at a time, and the caller can stop.
func (p *Project) Variables(b *DataBlock) iter.Seq[Variable] {
	return func(yield func(Variable) bool) {
		w := walker{p: p, b: b}
		w.yield = func(v Variable, _ Offset) bool {
			v.Path = w.path()
			return yield(v)
		}
		w.block(nil)
	}
}

type walker struct {
	p     *Project
	b     *DataBlock
	yield func(Variable, Offset) bool
	empty map[*Member]bool
	given []givenStarts // of the block, and of the types that are walked, the innermost last
	way   []step        // to what is walked
	text  []byte        // the path of the first len(ends) steps of way
	ends  []int         // where each of them ends in text
}

// givenStarts are the start values of a block or type.
type givenStarts struct {
	list  []StartValue
	index startIndex
	from  StartFrom
}

// startPlace is a place in the index of one of walker.given.
type startPlace struct{ given, at int }

func (w *walker) enter(s step) { w.way = append(w.way, s) }

func (w *walker) leave() {
	w.way = w.way[:len(w.way)-1]
	w.ends = w.ends[:min(len(w.ends), len(w.way))]
}

// path returns the path of what is walked. It writes only what is new since the last call.
func (w *walker) path() string {
	n := 0
	if len(w.ends) > 0 {
		n = w.ends[len(w.ends)-1]
	}
	w.text = w.text[:n]
	for _, s := range w.way[len(w.ends):] {
		if s.name == "" {
			w.text = appendIndex(w.text, s.index)
		} else {
			w.text = appendName(w.text, s.name)
		}
		w.ends = append(w.ends, len(w.text))
	}
	return string(w.text)
}

// start returns the start value that the block or a type gives for a variable, and
// which of them does. That of the block and of an outer type is there to replace
// that of an inner one.
func (w *walker) start(in place) (*StartValue, int) {
	for _, s := range in.starts {
		if in.unclear && s.given > in.by {
			break
		}
		g := &w.given[s.given]
		if k := g.index.has[s.at]; k >= 0 {
			return &g.list[k], s.given
		}
	}
	return nil, 0
}

// below returns the places that a step leads to. Most often there are none.
func (w *walker) below(starts []startPlace, name string, at int) (out []startPlace) {
	if len(starts) == 0 {
		return nil
	}
	to := startStep{name: fold(name), at: at}
	for _, s := range starts {
		to.from = s.at
		if next, ok := w.given[s.given].index.next[to]; ok {
			out = append(out, startPlace{s.given, next})
		}
	}
	return out
}

// with returns starts with those of a block or type that is walked from here on.
func (w *walker) with(starts []startPlace, g givenStarts) []startPlace {
	w.given = append(w.given, g)
	if g.index.has == nil {
		return starts
	}
	return append(slices.Clone(starts), startPlace{len(w.given) - 1, 0})
}

// block walks the data block. list has its places, or is nil when they are not known.
func (w *walker) block(list *placedList) {
	w.empty = map[*Member]bool{}
	in := place{list: list, from: StartFromDeclaration, starts: w.with(nil, givenStarts{w.b.Starts, w.b.starts, StartFromBlock})}
	if w.b.Of != nil {
		w.typ(w.b.Of, nil, in)
		return
	}
	w.members(w.b.Members, in)
}

// place is what a value has from those around it.
type place struct {
	at      Offset
	list    *placedList  // of the members in it, nil when there are none or their places are not known
	starts  []startPlace // where the start values for it and for what is in it are
	from    StartFrom    // what a start value in a declaration counts as
	unclear bool         // something around it has a start value for all of it
	by      int          // which of walker.given has that, or has the declaration with it
	element bool         // it is the element of an array, for which the start value in the declaration is not
	retain  bool         // it is retentive
}

// members walks a list of members. It returns false when the caller has stopped.
func (w *walker) members(ms []Member, in place) bool {
	for i := range ms {
		m, of := &ms[i], in
		var from Offset
		from, of.list = in.list.member(i)
		of.at += from
		of.starts = w.below(in.starts, m.Name, 0)
		of.retain = in.retain || m.Retain
		w.enter(step{name: m.Name})
		if !w.typ(&m.Type, m, of) {
			return false
		}
		w.leave()
	}
	return true
}

func (w *walker) typ(t *Type, m *Member, in place) bool {
	in.element = false
	if len(t.Dimensions) == 0 {
		return w.one(t, m, in)
	}
	in = w.whole(m, in)
	in.element = true
	one := *t
	one.Dimensions = nil
	if w.nothing(&one) {
		return true
	}
	index := make([]int, len(t.Dimensions))
	for i, d := range t.Dimensions {
		if d.Text != "" {
			return w.yield(Variable{Type: *t, From: StartFromUnclear, Member: m, Retain: in.retain}, in.at)
		}
		index[i] = d.Low
	}
	steps := in.list.steps(t)
	for n := 0; ; n++ {
		of := in
		for i, k := range index {
			of.at += steps[i] * Offset(k-t.Dimensions[i].Low)
		}
		of.starts = w.below(in.starts, "", n)
		w.enter(step{index: index})
		if !w.one(&one, m, of) {
			return false
		}
		w.leave()
		i := len(index) - 1 // the last index runs first
		for ; i >= 0; i-- {
			if index[i]++; index[i] <= t.Dimensions[i].High {
				break
			}
			index[i] = t.Dimensions[i].Low
		}
		if i < 0 {
			return true
		}
	}
}

// nothing reports whether a type has no values: it is made of structures without
// members. An array of a hundred million of them would keep a caller waiting for
// a value that never comes.
func (w *walker) nothing(t *Type) bool {
	if t.Kind != KindStruct && t.Kind != KindUser {
		return false
	}
	ms := w.p.membersOf(t)
	if len(ms) == 0 {
		return true
	}
	empty, ok := w.empty[&ms[0]]
	if !ok {
		empty = true
		for i := range ms {
			if empty = w.nothing(&ms[i].Type); !empty {
				break
			}
		}
		w.empty[&ms[0]] = empty
	}
	return empty
}

// whole adds to in whether an array or a structure has a start value for all of it.
func (w *walker) whole(m *Member, in place) place {
	if s, by := w.start(in); s != nil {
		in.unclear, in.by = true, by
	} else if !in.unclear && m != nil && m.Start != "" {
		in.unclear, in.by = true, len(w.given)-1
	}
	return in
}

// one walks what is no array.
func (w *walker) one(t *Type, m *Member, in place) bool {
	declared := m
	if in.element {
		declared = nil
	}
	switch t.Kind {
	case KindStruct:
		return w.members(t.Members, w.whole(declared, in))
	case KindUser:
		u := w.p.Type(t.Name)
		in = w.whole(declared, in)
		in.from, in.starts = StartFromType, w.with(in.starts, givenStarts{u.Starts, u.starts, StartFromType})
		more := w.members(u.Members, in)
		w.given = w.given[:len(w.given)-1]
		return more
	}
	v := Variable{Type: *t, From: StartFromNone, Member: m, Retain: in.retain}
	if s, by := w.start(in); s != nil {
		v.Start, v.From = s.Text, w.given[by].from
	} else if in.unclear {
		v.From = StartFromUnclear
	} else if declared != nil && declared.Start != "" {
		v.Start, v.From = declared.Start, in.from
	}
	return w.yield(v, in.at)
}
