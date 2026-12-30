// SPDX-License-Identifier: MIT

package project

import (
	"cmp"
	"iter"
	"slices"
	"strings"
)

// resolve connects what the sources say about each other: the types that members
// name, and the variables that start values are for.
func (r *reader) resolve() error {
	p := r.p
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
	ix := index{}
	for i := range p.Blocks {
		b := &p.Blocks[i]
		r.in = b.Name
		b.starts = make(map[string]int, len(b.Starts))
		for k := range b.Starts {
			s := &b.Starts[k]
			key := fold(s.Path)
			_, twice := b.starts[key]
			t, ok := p.find(ix, b, s.steps)
			if ok {
				b.starts[key] = k
			}
			if !ok || twice || !t.single() {
				if err := r.issueAt(s.Pos, s.Path, ReasonStart, cut(s.Text)); err != nil {
					return err
				}
			}
		}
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
	switch t.Kind {
	case KindStruct:
		return r.typesOf(t.Members)
	case KindMissing, KindSystem:
		if u := r.p.Type(t.Name); u != nil {
			t.Kind, t.Name = KindUser, u.Name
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
		if _, err := ofMembers(b.Members, 1, b.Pos); err != nil {
			return err
		}
	}
	return nil
}

// single reports whether a variable of the type is one value.
func (t *Type) single() bool { return t.Kind == KindElementary && len(t.Dimensions) == 0 }

// index finds members by name. It is made for each list of members once.
type index map[*Member]map[string]int

func (ix index) member(ms []Member, name string) *Member {
	if len(ms) == 0 {
		return nil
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
		return &ms[i]
	}
	return nil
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

// find returns the type of what the steps lead to in a block.
func (p *Project) find(ix index, b *DataBlock, steps []step) (Type, bool) {
	t := Type{Kind: KindStruct, Members: b.Members}
	if b.Of != nil {
		t = *b.Of
	}
	for _, s := range steps {
		if s.name == "" {
			if len(s.index) != len(t.Dimensions) {
				return t, false
			}
			for i, n := range s.index {
				if d := t.Dimensions[i]; d.Text != "" || n < d.Low || n > d.High {
					return t, false
				}
			}
			t.Dimensions = nil
			continue
		}
		if len(t.Dimensions) > 0 {
			return t, false
		}
		m := ix.member(p.membersOf(&t), s.name)
		if m == nil {
			return t, false
		}
		t = m.Type
	}
	return t, true
}

// StartFrom says where the start value of a variable comes from.
type StartFrom string

const (
	StartFromBlock       StartFrom = "block"       // an assignment after BEGIN
	StartFromDeclaration StartFrom = "declaration" // the declaration in the block
	StartFromType        StartFrom = "type"        // the declaration in a user-defined type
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
		w := walker{p: p, b: b, yield: func(v Variable, _ Offset) bool { return yield(v) }}
		w.block()
	}
}

type walker struct {
	p     *Project
	b     *DataBlock
	pl    *placer // nil when the places are not known
	yield func(Variable, Offset) bool
	empty map[*Member]bool
}

func (w *walker) block() {
	w.empty = map[*Member]bool{}
	if w.b.Of != nil {
		w.typ("", w.b.Of, nil, place{from: StartFromDeclaration})
		return
	}
	w.members("", w.b.Members, place{from: StartFromDeclaration})
}

// place is what a value has from those around it.
type place struct {
	at      Offset
	from    StartFrom // what a start value in a declaration counts as
	unclear bool      // something around it has a start value for all of it
	element bool      // it is the element of an array, for which the start value in the declaration is not
}

// members walks a list of members. It returns false when the caller has stopped.
func (w *walker) members(within string, ms []Member, in place) bool {
	for i := range ms {
		var path strings.Builder
		path.WriteString(within)
		writeName(&path, ms[i].Name)
		if !w.typ(path.String(), &ms[i].Type, &ms[i], place{at: in.at + w.pl.offset(ms, i), from: in.from, unclear: in.unclear}) {
			return false
		}
	}
	return true
}

func (w *walker) typ(path string, t *Type, m *Member, in place) bool {
	if len(t.Dimensions) == 0 {
		return w.one(path, t, m, in)
	}
	in.unclear, in.element = in.unclear || w.whole(path, m), true
	one := *t
	one.Dimensions = nil
	if w.nothing(&one) {
		return true
	}
	index := make([]int, len(t.Dimensions))
	for i, d := range t.Dimensions {
		if d.Text != "" {
			return w.yield(Variable{Path: path, Type: *t, From: StartFromUnclear, Member: m}, in.at)
		}
		index[i] = d.Low
	}
	steps, start := w.pl.strides(t), in.at
	for {
		var element strings.Builder
		element.WriteString(path)
		writeIndex(&element, index)
		in.at = start
		for i, n := range index {
			in.at += steps[i] * Offset(n-t.Dimensions[i].Low)
		}
		if !w.one(element.String(), &one, m, in) {
			return false
		}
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

// whole reports whether an array or a structure has a start value for all of it.
func (w *walker) whole(path string, m *Member) bool {
	_, ok := w.b.starts[fold(path)]
	return ok || m != nil && m.Start != ""
}

// one walks what is no array.
func (w *walker) one(path string, t *Type, m *Member, in place) bool {
	declared := m
	if in.element {
		declared = nil
	}
	switch t.Kind {
	case KindStruct, KindUser:
		in.unclear = in.unclear || w.whole(path, declared)
		if t.Kind == KindUser {
			in.from = StartFromType
		}
		return w.members(path, w.p.membersOf(t), in)
	}
	v := Variable{Path: path, Type: *t, From: StartFromNone, Member: m}
	if i, ok := w.b.starts[fold(path)]; ok {
		v.Start, v.From = w.b.Starts[i].Text, StartFromBlock
	} else if in.unclear {
		v.From = StartFromUnclear
	} else if declared != nil && declared.Start != "" {
		v.Start, v.From = declared.Start, in.from
	}
	return w.yield(v, in.at)
}
