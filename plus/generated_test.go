// SPDX-License-Identifier: MIT

package plus

import (
	"reflect"
	"strings"
	"testing"

	projecttypes "github.com/otfabric/go-s7comm/plus/internal/decl"
)

// Package decl says for generated code which types this package reads, with which Go types, and
// how: it does so for a project, without a CPU. It must not say anything else than this package.
func TestDeclaredTypes(t *testing.T) {
	known := 0
	for i := range 256 {
		typ := DataType(i)
		member := Member{Name: "x", ID: 9, DataType: typ, Dimensions: nil}
		if typ == dataTypeDTL {
			member.Struct = dtlType()
		}
		if k, _ := projecttypes.Lookup(typ.String()); k.Text {
			member.Length = 10
		}
		array := member
		array.Name, array.ID, array.Dimensions = "a", 10, []Dimension{{0, 4}}
		p := &Program{Blocks: []Block{{ID: 0x8A0E0001, Class: ClassDataBlock, Name: "D", Number: 1, Type: &Type{ID: 0x92000001, Members: []Member{member, array}}}}}
		v, err := p.Variable("D.x")
		k, ok := projecttypes.Lookup(typ.String())
		if ok != (err == nil) {
			t.Errorf("%s: %t, and here %v", typ, ok, err)
		}
		if !ok || err != nil {
			continue
		}
		known++
		of := v.form.value
		if v.shape != nil {
			of = v.shape.typ
		}
		if k.Type != of || k.Parts != max(len(v.parts), 1) {
			t.Errorf("%s is %s with %d parts, and here %s with %d", typ, k.Type, k.Parts, of, len(v.parts))
		}
		if written := strings.NewReplacer("byte", "uint8", "rune", "int32").Replace(k.Go); written != of.String() {
			t.Errorf("%s is %s in code, and here %s", typ, k.Go, of)
		}
		if k.Base != "" {
			if base, _ := projecttypes.Lookup(k.Base); base.Type != k.Type || base.Size != k.Size || base.Base != "" {
				t.Errorf("%s is no name for %s", typ, k.Base)
			}
		}
		if v, err = p.Variable("D.a"); err != nil {
			t.Errorf("%s: %v", typ, err)
			continue
		}
		if size := v.form.size; v.parts == nil && k.Size == 0 || v.parts != nil && k.Size != 0 || v.parts == nil && size != 4*k.Size {
			t.Errorf("an array of 4 %s has the size %d and %d parts here, and an element %d", typ, size, len(v.parts), k.Size)
		}
	}
	if known < 60 {
		t.Errorf("%d types", known)
	}
	if k, _ := projecttypes.Lookup("WChar"); k.Type != reflect.TypeFor[rune]() {
		t.Error(k.Type)
	}
}

// dtlType is what a CPU has for a DTL.
func dtlType() *Type {
	in := &Type{ID: 0x92000002}
	for i, m := range strings.Fields("YEAR UInt MONTH USInt DAY USInt WEEKDAY USInt HOUR USInt MINUTE USInt SECOND USInt NANOSECOND UDInt") {
		if i%2 == 0 {
			in.Members = append(in.Members, Member{Name: m, ID: uint32(i/2 + 1)})
			continue
		}
		for n := range 256 {
			if DataType(n).String() == m {
				in.Members[i/2].DataType = DataType(n)
			}
		}
	}
	return in
}
