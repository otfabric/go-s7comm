// SPDX-License-Identifier: MIT

package typed

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/decl"
)

// plan says what the project declares for a Go type, and how a value of package plus becomes
// one of it. It is one of three things: an array with elem, a structure with fields, or
// a value of its own.
type plan struct {
	typ  reflect.Type
	decl decl.Type

	elem   *plan // one element, without any dimension
	fields []field
	left   []omitted
}

// field is a member of a structure that the Go type has.
type field struct {
	name  string // in the PLC
	index int    // in Go
	plan  *plan
}

// omitted is a member that the Go type does not have.
type omitted struct{ name, why string }

// isStruct reports whether p has members of its own.
func (p *plan) isStruct() bool { return p.elem == nil && p.decl.Name == decl.Struct }

// planner has the structures that were planned: the plan of one follows from its type. One
// that is nil is being planned.
type planner map[reflect.Type]*plan

func planOf(rt reflect.Type, text string) (*plan, error) { return planner{}.plan(rt, text) }

func (ps planner) plan(rt reflect.Type, text string) (*plan, error) {
	t, err := decl.Parse(text)
	if err != nil {
		return nil, err
	}
	if len(t.Limits) == 0 {
		return ps.element(rt, t)
	}
	p, in := &plan{typ: rt, decl: t}, rt
	for _, l := range t.Limits {
		if in.Kind() != reflect.Slice && (in.Kind() != reflect.Array || in.Len() != l.Count()) {
			return nil, fmt.Errorf("the Go type %s for %s", rt, t)
		}
		in = in.Elem()
	}
	t.Limits = nil
	p.elem, err = ps.element(in, t)
	return p, err
}

func (ps planner) element(rt reflect.Type, t decl.Type) (*plan, error) {
	if t.Name == decl.Struct {
		return ps.structure(rt, t)
	}
	if k, _ := decl.Lookup(t.Name); rt != k.Type { // Parse has looked
		return nil, fmt.Errorf("the Go type %s for %s", rt, t)
	}
	return &plan{typ: rt, decl: t}, nil
}

func (ps planner) structure(rt reflect.Type, t decl.Type) (*plan, error) {
	if p, ok := ps[rt]; ok {
		if p == nil {
			return nil, fmt.Errorf("%s is in itself", rt)
		}
		return p, nil
	}
	if rt.Kind() != reflect.Struct || rt.NumField() == 0 {
		return nil, fmt.Errorf("the Go type %s for a structure", rt)
	}
	ps[rt] = nil
	p, names := &plan{typ: rt, decl: t}, map[string]bool{}
	for f := range rt.Fields() {
		name := f.Tag.Get("s7name")
		if names[name] || !usable(name) && f.Name != "_" {
			return nil, fmt.Errorf("%s.%s has the name %q", rt, f.Name, name)
		}
		names[name] = true
		if f.Name == "_" {
			p.left = append(p.left, omitted{name, f.Tag.Get("s7omitted")})
			continue
		}
		in, err := ps.plan(f.Type, f.Tag.Get("s7type"))
		if err == nil && !f.IsExported() {
			err = errors.New("it is not exported")
		}
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", rt, f.Name, err)
		}
		p.fields = append(p.fields, field{name, f.Index[0], in})
	}
	ps[rt] = p
	return p, nil
}

// usable reports whether package plus can be given a name.
func usable(name string) bool { return name != "" && !strings.Contains(name, `"`) }

var errForm = fmt.Errorf("%w: package plus gave it in another form", plus.ErrValue)

// set puts a value of package plus into one of Go, as a copy.
func (p *plan) set(into reflect.Value, value any) error {
	if p.elem != nil {
		return p.rows(into, reflect.ValueOf(value), len(p.decl.Limits))
	}
	if p.decl.Name != decl.Struct {
		v := reflect.ValueOf(value)
		if !v.IsValid() || v.Type() != p.typ {
			return fmt.Errorf("%w: %T for %s", errForm, value, p.decl)
		}
		into.Set(v)
		return nil
	}
	s, ok := value.(plus.Structure)
	if !ok || len(s) != len(p.fields) {
		return fmt.Errorf("%w: %T with %d members for a structure of %d", errForm, value, len(s), len(p.fields))
	}
	at := make(map[string]any, len(s))
	for _, f := range s {
		at[f.Name] = f.Value
	}
	for _, f := range p.fields {
		if err := f.plan.set(into.Field(f.index), at[f.name]); err != nil {
			return fmt.Errorf("member %q: %w", f.name, err)
		}
	}
	return nil
}

// rows puts a slice into an array or a slice that has so many dimensions.
func (p *plan) rows(into, from reflect.Value, dimensions int) error {
	count := p.decl.Limits[len(p.decl.Limits)-dimensions].Count()
	if from.Kind() != reflect.Slice || from.Len() != count {
		return fmt.Errorf("%w: it is no slice of %d for %s", errForm, count, p.decl)
	}
	if into.Kind() == reflect.Slice {
		into.Set(reflect.MakeSlice(into.Type(), count, count))
	}
	if from.Type().Elem() == into.Type().Elem() && dimensions == 1 {
		reflect.Copy(into, from)
		return nil
	}
	for i := range count {
		var err error
		if dimensions > 1 {
			err = p.rows(into.Index(i), from.Index(i), dimensions-1)
		} else {
			err = p.elem.set(into.Index(i), from.Index(i).Interface())
		}
		if err != nil {
			return err
		}
	}
	return nil
}
