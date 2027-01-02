// SPDX-License-Identifier: MIT

package typed

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/decl"
)

// Bound has names of a project that fit a CPU. It does not change, belongs to no session, and
// may be used by several goroutines. But it is for the program that Browse found: after
// plus.ErrStale, and in a session with another CPU, browse and bind again.
type Bound struct {
	variables []*plus.Variable
	at        map[key]int
}

// key tells names apart, by everything that Bind compares: two with the same key are one name.
// The text alone is not enough: a data block can have the name of an area, and another project
// can declare the same name otherwise, with the same Go type. The members of a structure are in
// the tags of the Go type, and so in typ.
type key struct {
	text        string
	typ         reflect.Type
	block, area string
	number      int
	steps       string // each member on the way, with its declared type
}

func (n *name) key() key {
	var steps strings.Builder
	for _, s := range n.steps {
		fmt.Fprintf(&steps, "%q %s;", s.name, s.typ)
	}
	return key{n.text, n.plan.typ, n.block, n.area, n.number, steps.String()}
}

// Bind compares names of a project with what Session.Browse found in a CPU. It sends nothing.
//
// Every step from the data block to the value is compared, with upper and lower case: the
// number of the block when the project has it, and of each member the name, the data type, the
// limits of an array and the length of a text. Of a structure every member is compared, and
// those of the structures in it, and the CPU must have no other one. When one name does
// not fit there is no Bound, and the error has every name that does not, with both sides. It
// matches
//
//   - plus.ErrName when the CPU does not list the name,
//   - ErrDiffers when it describes it otherwise,
//   - ErrNotCompared when not enough is known to say either,
//   - ErrMapping when the Go code is not what the generator writes, and for a name that is nil,
//   - plus.ErrConfig when there is no Program,
//   - and otherwise the error of plus.Program.Variable or of what Browse did not understand.
//
// No error means that these names fit, and not that the CPU runs this project. It sends
// no names of PLC data types, so another type with the same members fits. Not compared are the
// order of members, start values, comments, the address of a tag, and what was not asked for.
func Bind(program *plus.Program, names ...Readable) (*Bound, error) {
	if program == nil {
		return nil, fmt.Errorf("typed: %w: no Program: look at the error of Browse", plus.ErrConfig)
	}
	b := &binder{program: program, same: map[pair]error{}}
	out := &Bound{at: map[key]int{}}
	var errs []error
	for i, r := range names {
		n := described(r)
		if n == nil {
			errs = append(errs, fmt.Errorf("%w: name %d is none", ErrMapping, i))
			continue
		}
		v, err := b.fit(n)
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", n.text, err))
			continue
		}
		if _, twice := out.at[n.key()]; !twice {
			out.at[n.key()] = len(out.variables)
			out.variables = append(out.variables, v)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// Variables returns what the names are for package plus, in the order of Bind, each once.
// A nil Bound has none.
func (b *Bound) Variables() []*plus.Variable {
	if b == nil {
		return nil
	}
	return slices.Clone(b.variables)
}

type binder struct {
	program *plus.Program
	same    map[pair]error // the structures that were compared
}

// pair is a structure of the project and one of the CPU.
type pair struct {
	p *plan
	t *plus.Type
}

func (b *binder) fit(n *name) (*plus.Variable, error) {
	if n.err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMapping, n.err)
	}
	in, err := b.root(n)
	if err != nil {
		return nil, err
	}
	for _, s := range n.steps {
		if in, err = compare(s, in); err != nil {
			return nil, err
		}
	}
	p := n.plan
	if p.elem != nil {
		p = p.elem
	}
	if p.isStruct() {
		if err := b.inside(p, in); err != nil {
			return nil, err
		}
	}
	return b.program.Variable(n.text)
}

// dataBlocks is the upper half of the id of a data block.
const dataBlocks = 0x8A0E

// root returns the type of the data block or the area that a name begins with.
func (b *binder) root(n *name) (*plus.Type, error) {
	if n.area != "" {
		if slices.ContainsFunc(b.program.Blocks, func(d plus.Block) bool { return d.Name == n.area && d.ID>>16 == dataBlocks }) {
			return nil, fmt.Errorf("%w: a data block has the name of the area %q, so the tags there cannot be given", plus.ErrName, n.area)
		}
		i := slices.IndexFunc(b.program.Areas, func(a plus.Area) bool { return a.Name == n.area })
		if i < 0 {
			return nil, fmt.Errorf("%w: the CPU lists no area %q", plus.ErrName, n.area)
		}
		return b.program.Areas[i].Type, b.program.Areas[i].Err
	}
	d, other := find(n.block, b.program.Blocks, func(d plus.Block) string {
		if d.Class != plus.ClassDataBlock {
			return ""
		}
		return d.Name
	})
	switch {
	case d == nil:
		return nil, missing("data block", n.block, other)
	case d.Err != nil:
		return nil, d.Err
	case n.number != 0 && d.Number == 0:
		return nil, fmt.Errorf("%w: the data block is DB%d in the project, and the CPU sent no number", ErrNotCompared, n.number)
	case n.number != 0 && int64(n.number) != int64(d.Number):
		return nil, fmt.Errorf("%w: the data block is DB%d in the project and DB%d in the CPU", ErrDiffers, n.number, d.Number)
	}
	return d.Type, nil
}

// compare compares a member of the project with that of the CPU, and returns the type of
// what is in it.
func compare(s step, in *plus.Type) (*plus.Type, error) {
	var members []plus.Member
	if in != nil {
		members = in.Members
	}
	m, other := find(s.name, members, func(m plus.Member) string { return m.Name })
	if m == nil {
		return nil, missing("member", s.name, other)
	}
	if m.Err != nil {
		return nil, fmt.Errorf("member %q: %w", m.Name, m.Err)
	}
	got, want := describe(m), s.typ.String()
	if got.String() == want {
		return m.Struct, nil
	}
	kind, why := ErrDiffers, ""
	if why = unsure(s.typ, got); why != "" {
		kind, why = ErrNotCompared, ", and "+why
	}
	return nil, fmt.Errorf("%w: member %q is %s in the project and %s in the CPU%s", kind, m.Name, want, got, why)
}

func describe(m *plus.Member) decl.Type {
	t := decl.Type{Name: m.DataType.String(), Length: int(m.Length)}
	for _, d := range m.Dimensions {
		t.Limits = append(t.Limits, decl.Limits{Low: int(d.Lower), High: int(int64(d.Lower) + int64(d.Count) - 1)})
	}
	return t
}

// unsure returns why a member that the CPU describes otherwise than the project may be the
// same after all, or an empty text. No recording of a CPU shows these cases.
func unsure(want, got decl.Type) string {
	arrays := min(len(want.Limits), len(got.Limits))
	base, length := want, want
	if k, _ := decl.Lookup(want.Name); k.Base != "" {
		base.Name = k.Base
	}
	length.Length = got.Length
	switch got.String() {
	case base.String():
		return "a CPU may describe one by the other"
	case length.String():
		if arrays > 1 {
			return "the length of a text in such an array is not known for sure"
		}
	}
	if arrays > 3 {
		return "the limits of so many dimensions are not known for sure"
	}
	return ""
}

// inside compares all members of a structure, in both directions.
func (b *binder) inside(p *plan, t *plus.Type) error {
	at := pair{p, t}
	err, done := b.same[at]
	if !done {
		err = b.members(p, t)
		b.same[at] = err
	}
	return err
}

func (b *binder) members(p *plan, t *plus.Type) error {
	if len(p.left) > 0 {
		return fmt.Errorf("%w: a structure as a whole with the member %q: %s; take its other members with Part", ErrNotCompared, p.left[0].name, p.left[0].why)
	}
	for _, f := range p.fields {
		in, err := compare(step{f.name, f.plan.decl}, t)
		if err != nil {
			return err
		}
		next := f.plan
		if next.elem != nil {
			next = next.elem
		}
		if next.isStruct() {
			if err := b.inside(next, in); err != nil {
				return fmt.Errorf("member %q: %w", f.name, err)
			}
		}
	}
	for _, m := range t.Members { // not nil: p has a field, and it was found
		if !slices.ContainsFunc(p.fields, func(f field) bool { return f.name == m.Name }) {
			return fmt.Errorf("%w: the structure has the member %q in the CPU, and not in the project", ErrDiffers, m.Name)
		}
	}
	return nil
}

// find returns the one of all with a name. When there is none, other is a name that differs in
// capitals only: TIA Portal takes the two for the same, and package plus does not.
func find[T any](name string, all []T, nameOf func(T) string) (found *T, other string) {
	for i := range all {
		switch n := nameOf(all[i]); {
		case n == name:
			return &all[i], ""
		case strings.EqualFold(n, name):
			other = n
		}
	}
	return nil, other
}

func missing(what, name, other string) error {
	if other != "" {
		return fmt.Errorf("%w: the CPU lists the %s %q with these capitals, and the project has %q", plus.ErrName, what, other, name)
	}
	return fmt.Errorf("%w: the CPU lists no %s %q", plus.ErrName, what, name)
}
