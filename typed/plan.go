// SPDX-License-Identifier: MIT

package typed

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/project"
)

// maxBits is the end of the longest data block.
const maxBits = project.MaxBlockBytes * 8

// plan says how the bytes of a value become a Go value. It is one of three things:
// an array with elem, a structure with fields, or a value of its own.
type plan struct {
	typ  reflect.Type
	bits int // from the start of the value to the end of its last part

	elem             *plan
	count, step, low int
	fields           []field
	value            plctype.Elementary
	text             string // of the type of value
}

type field struct {
	name  string // in the PLC
	index int    // in Go
	at    int    // in bits from the start of the structure
	plan  *plan
}

// bit reports whether a value can start in the middle of a byte.
func (p *plan) bit() bool {
	for p.elem != nil {
		p = p.elem
	}
	return p.fields == nil && p.value.Bool()
}

func (p *plan) holds(t reflect.Type) error {
	if p.typ != t {
		return fmt.Errorf("it is a %s and not a %s", p.typ, t)
	}
	return nil
}

func typeOf[T any]() reflect.Type { return reflect.TypeFor[T]() }

func planOf[T any](text, step string) (*plan, error) {
	return planner{}.plan(typeOf[T](), text, step)
}

// planner has the structures that were planned: the plan of one follows from its type.
type planner map[reflect.Type]*plan

func (ps planner) plan(rt reflect.Type, text, step string) (*plan, error) {
	t, err := plctype.Parse(text)
	if err != nil {
		return nil, err
	}
	steps := strings.Fields(step)
	if len(steps) != len(t.Dimensions) {
		return nil, fmt.Errorf("%d steps for a type %s", len(steps), text)
	}
	return ps.array(rt, t, steps)
}

func (ps planner) array(rt reflect.Type, t project.Type, steps []string) (*plan, error) {
	if len(steps) == 0 {
		return ps.element(rt, t)
	}
	d := t.Dimensions[0]
	p := &plan{typ: rt, count: d.High - d.Low + 1, low: d.Low}
	step, err := project.ParseOffset(steps[0])
	if err != nil {
		return nil, err
	}
	if rt.Kind() != reflect.Array || rt.Len() != p.count {
		return nil, fmt.Errorf("%s for an array of %d", rt, p.count)
	}
	t.Dimensions = t.Dimensions[1:]
	if p.elem, err = ps.array(rt.Elem(), t, steps[1:]); err != nil {
		return nil, err
	}
	p.step = int(step)
	if !p.elem.bit() && p.step%8 != 0 || p.count > 1 && p.step < p.elem.bits || p.count > 1 && p.step > (maxBits-p.elem.bits)/(p.count-1) {
		return nil, fmt.Errorf("%d elements of %d bits with a step of %s", p.count, p.elem.bits, step)
	}
	p.bits = p.step*(p.count-1) + p.elem.bits
	return p, nil
}

func (ps planner) element(rt reflect.Type, t project.Type) (*plan, error) {
	if t.Kind == project.KindStruct {
		return ps.structure(rt)
	}
	e, _ := plctype.Lookup(t) // Parse has looked
	if rt != e.Type {
		return nil, fmt.Errorf("%s for a %s", rt, plctype.Text(t))
	}
	p := &plan{typ: rt, value: e, bits: e.Size * 8, text: plctype.Text(t)}
	if e.Bool() {
		p.bits = 1
	}
	return p, nil
}

func (ps planner) structure(rt reflect.Type) (*plan, error) {
	if p, ok := ps[rt]; ok {
		return p, nil
	}
	if rt.Kind() != reflect.Struct || rt.NumField() == 0 {
		return nil, fmt.Errorf("%s for a structure", rt)
	}
	p := &plan{typ: rt}
	for i := range rt.NumField() {
		f := rt.Field(i)
		at, err := project.ParseOffset(f.Tag.Get("s7"))
		if err != nil || !f.IsExported() {
			return nil, fmt.Errorf("the field %s of %s has no offset, or is not exported", f.Name, rt)
		}
		fp, err := ps.plan(f.Type, f.Tag.Get("s7type"), f.Tag.Get("s7step"))
		if err == nil && (!fp.bit() && at%8 != 0 || int(at) < p.bits || int(at) > maxBits-fp.bits) {
			err = fmt.Errorf("it cannot be at %s", at)
		}
		if err != nil {
			return nil, fmt.Errorf("the field %s of %s: %w", f.Name, rt, err)
		}
		p.fields = append(p.fields, field{f.Tag.Get("s7name"), i, int(at), fp})
		p.bits = int(at) + fp.bits
	}
	ps[rt] = p
	return p, nil
}

// decode sets what v points to, and returns a ValueErrors for what is no value.
func (p *plan) decode(b []byte, at int, v any, name string) error {
	if len(b) < bytes(at+p.bits) {
		return errors.New("an answer that is too short") // the client has compared it
	}
	d := decoder{b: b, path: []part{{name: name}}}
	d.decode(p, at, reflect.ValueOf(v).Elem())
	if d.errs != nil {
		return d.errs
	}
	return nil
}

type decoder struct {
	b    []byte
	path []part
	errs ValueErrors
}

// part is a member, or an element of an array when it has no name.
type part struct {
	name  string
	index int
}

func (d *decoder) name() string {
	var b strings.Builder
	for i, p := range d.path {
		switch {
		case p.name == "":
			fmt.Fprintf(&b, "[%d]", p.index)
		case i > 0:
			b.WriteString("." + p.name)
		default:
			b.WriteString(p.name)
		}
	}
	return b.String()
}

func (d *decoder) decode(p *plan, at int, v reflect.Value) {
	n := len(d.path)
	d.path = append(d.path, part{})
	switch {
	case p.elem != nil:
		for i := range p.count {
			d.path[n].index = p.low + i
			d.decode(p.elem, at+i*p.step, v.Index(i))
		}
	case p.fields != nil:
		for _, f := range p.fields {
			d.path[n].name = f.name
			d.decode(f.plan, at+f.at, v.Field(f.index))
		}
	case p.value.Bool():
		v.SetBool(d.b[at/8]>>(at%8)&1 == 1)
	default:
		got, err := p.value.Parse(d.b[at/8 : at/8+p.value.Size])
		if err != nil {
			d.path = d.path[:n]
			d.errs = append(d.errs, ValueError{d.name(), err})
			return
		}
		v.Set(got)
	}
	d.path = d.path[:n]
}
