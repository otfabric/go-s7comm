// SPDX-License-Identifier: MIT

package typed

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/otfabric/go-s7comm/plus/internal/decl"
)

var (
	// ErrMapping: the Go type, or its tags, do not describe the value. Generated code does
	// not have this error unless somebody changed it, and Part has it for a function that
	// returns no pointer to a member or an element.
	ErrMapping = errors.New("typed: the mapping does not fit the Go type")
	// ErrDiffers: the CPU lists the name, and describes it otherwise than the project.
	ErrDiffers = errors.New("typed: the CPU does not fit the project")
	// ErrNotCompared: the project does not say enough about the name, or the CPU does not,
	// or it is not known how a CPU describes it. So this is no difference, and no match either.
	ErrNotCompared = errors.New("typed: not enough is known to compare the project and the CPU")
	// ErrAbsent: the Values have nothing for the name. It was not given to Bind, or an Update
	// does not have it because it did not change.
	ErrAbsent = errors.New("typed: the values do not have the name")
)

// ReadOnly is the name of a value of type T: a member of a data block, a part of one, or a
// PLC tag. It is what the project says, and knows nothing of a CPU: Bind compares the two. It
// does not change, and goes with any session. Bind refuses the zero ReadOnly with ErrMapping.
type ReadOnly[T any] struct{ n *name }

// Name returns the name in the PLC as plus.Program.Variable takes it, such as
// Motor.Axis[2].Speed, or inputs.Start for a tag.
func (r ReadOnly[T]) Name() string { return r.n.String() }

func (r ReadOnly[T]) described() *name { return r.holds(nil) }
func (r ReadOnly[T]) holds(*T) *name   { return r.n }

// Group is the name of something that is not read as a whole, and has members of type T: a
// data block, a structure with a member that cannot be read or compared, or an array with
// more than one value can have. Member and Part name what is in it, but not in an array that is
// a slice in Go: see Part.
type Group[T any] struct{ n *name }

// Name returns the name in the PLC.
func (g Group[T]) Name() string { return g.holds(nil).String() }

func (g Group[T]) holds(*T) *name { return g.n }

// Readable is a ReadOnly of any type. Nothing else is one, and a Group is none.
type Readable interface {
	Name() string
	described() *name
}

// described returns what r is, and nil when it is nothing, or a pointer to nothing.
func described(r Readable) *name {
	if absent(r) {
		return nil
	}
	return r.described()
}

// held is described for a Holder.
func held[T any](h Holder[T]) *name {
	if absent(h) {
		return nil
	}
	return h.holds(nil)
}

func absent(a any) bool {
	v := reflect.ValueOf(a)
	return !v.IsValid() || v.Kind() == reflect.Pointer && v.IsNil()
}

// Holder is a ReadOnly or a Group with members or elements. Nothing else is one.
type Holder[T any] interface {
	Name() string
	holds(*T) *name
}

// name is where a value is in the project, and everything that it says on the way.
type name struct {
	text   string
	block  string
	area   string // of a tag, in place of block
	number int    // of the block, or 0 when it is not known
	steps  []step
	plan   *plan
	err    error
}

func (n *name) String() string {
	if n == nil {
		return ""
	}
	return n.text
}

// step is a member on the way to a value.
type step struct {
	name string
	typ  decl.Type
}

// in returns the name of a member of n, which is a structure.
func (n *name) in(f field) *name {
	next := *n
	next.text += "." + quoted(f.name)
	next.steps = append(slices.Clip(n.steps), step{f.name, f.plan.decl})
	next.plan = f.plan
	return &next
}

// quoted returns a name as package plus takes it.
func quoted(name string) string {
	if strings.ContainsAny(name, ".[") {
		return `"` + name + `"`
	}
	return name
}

// DataBlock returns a data block whose members are the fields of T. number is 0 when the
// project does not have it: then it is not compared.
//
// Each field of T has the tags s7name, the name in the PLC, and s7type, the declaration, such
// as Real, String[20], Struct or Array[1..3, 0..7] of Struct. A blank field with s7name and
// s7omitted, a reason, stands for a member that T lacks.
func DataBlock[T any](block string, number int) Group[T] {
	n := &name{text: quoted(block), block: block, number: number}
	if n.plan, n.err = planOf(reflect.TypeFor[T](), decl.Struct); n.err == nil && (!usable(block) || number < 0) {
		n.err = fmt.Errorf("a data block with the name %q and the number %d", block, number)
	}
	return Group[T]{n}
}

// Member returns a member of a structure by the name that it has in the PLC.
func Member[T, W any](in Holder[W], name string) ReadOnly[T] {
	return ReadOnly[T]{member(held(in), name, reflect.TypeFor[T]())}
}

// MemberGroup is Member for one that is not read as a whole.
func MemberGroup[T, W any](in Holder[W], name string) Group[T] {
	return Group[T]{member(held(in), name, reflect.TypeFor[T]())}
}

func member(n *name, member string, rt reflect.Type) *name {
	if n == nil || n.err != nil {
		return n
	}
	i := slices.IndexFunc(n.plan.fields, func(f field) bool { return f.name == member })
	if i < 0 {
		return &name{text: n.text + "." + quoted(member), err: fmt.Errorf("no member %q", member)}
	}
	next := n.in(n.plan.fields[i])
	if next.plan.typ != rt {
		next.err = fmt.Errorf("it is a %s, and not a %s", next.plan.typ, rt)
	}
	return next
}

// Tag returns a PLC tag. area is the name that package plus gives to where it is: inputs,
// outputs or bit memory. typ is the type in the project, as in the tag s7type.
func Tag[T any](tag, area, typ string) ReadOnly[T] {
	n := &name{text: area + "." + quoted(tag), area: area}
	if n.plan, n.err = planOf(reflect.TypeFor[T](), typ); n.err != nil {
		return ReadOnly[T]{n}
	}
	if !usable(tag) || !slices.Contains([]string{"inputs", "outputs", "bit memory"}, area) {
		n.err = fmt.Errorf("a tag %q in the area %q", tag, area)
	}
	n.steps = []step{{tag, n.plan.decl}}
	return ReadOnly[T]{n}
}

// Part returns the name of a part of an array or a structure. choose gets a pointer to a T
// with zero values, and returns one to the part that is meant:
//
//	speed := typed.Part(plc.MotorAxis, func(a *[2]plc.UTAxis) *float32 { return &a[1].Speed })
//
// An index counts from 0, as in the value that is read, and Name has the one of the PLC: with
// Array[1..2], a[1] is Motor.Axis[2]. choose is called once, before Part returns. A row of an
// array with more dimensions has no name.
//
// An array with more than 524,288 values in it, with those of the structures and arrays that
// are its elements, is a slice in Go. It has no elements here, so choose panics when it takes
// one, and the elements have no typed name. plus.Program.Variable reads them.
func Part[T, W any](in Holder[W], choose func(*W) *T) ReadOnly[T] {
	n := held(in)
	if n == nil || n.err != nil {
		return ReadOnly[T]{n}
	}
	whole := new(W)
	defer func() {
		if r := recover(); r != nil {
			panic(fmt.Sprintf("typed: the function for a part of %s panicked: %v (an array that is a slice has no elements here: read them with plus.Program.Variable)", n.text, r))
		}
	}()
	part := choose(whole)
	if part == nil {
		return ReadOnly[T]{n.bad("a part that is nil")}
	}
	return ReadOnly[T]{n.part(reflect.ValueOf(whole).Elem(), reflect.ValueOf(part))}
}

func (n *name) bad(why string) *name {
	return &name{text: n.text, err: errors.New(why)}
}

// part returns the name of what a pointer into whole points to. Two things at one address
// have different types: one is the first part of the other.
func (n *name) part(whole, pointer reflect.Value) *name {
	at, rt := pointer.Pointer(), pointer.Type().Elem()
	inside := func(v reflect.Value) bool {
		start := v.Addr().Pointer()
		return at >= start && at-start < v.Type().Size()
	}
	for v := whole; inside(v); {
		p := n.plan
		if p.typ == rt && at == v.Addr().Pointer() {
			return n
		}
		if p.elem != nil {
			next, text := *n, []byte(n.text)
			for i, l := range p.decl.Limits {
				if v.Kind() == reflect.Slice {
					return n.bad("a part of a slice")
				}
				index := int((at - v.Addr().Pointer()) / v.Type().Elem().Size())
				text = strconv.AppendInt(append(text, "[,"[min(i, 1)]), int64(l.Low+index), 10)
				v = v.Index(index)
			}
			next.text, next.plan = string(append(text, ']')), p.elem
			n = &next
			continue
		}
		i := slices.IndexFunc(p.fields, func(f field) bool { return inside(v.Field(f.index)) })
		if i < 0 {
			break
		}
		n, v = n.in(p.fields[i]), v.Field(p.fields[i].index)
	}
	return n.bad(fmt.Sprintf("the pointer to a %s is to no member and no element", rt))
}
