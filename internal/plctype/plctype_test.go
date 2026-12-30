// SPDX-License-Identifier: MIT

package plctype

import (
	"errors"
	"testing"

	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/project"
)

// Every type is written and read back, and takes as many bytes as it says.
func TestTypes(t *testing.T) {
	texts := []string{"String[1]", "String[254]", "WString[5]", "HW_IO", "OB_ANY", "Struct", "Array[1..3] of Struct", "Array[-2..2,0..0,5..9] of String[7]"}
	for name := range elementary {
		texts = append(texts, name, "Array[0..1] of "+name)
	}
	for _, text := range texts {
		typ, err := Parse(text)
		if err != nil || Text(typ) != text {
			t.Errorf("%s: %q, %v", text, Text(typ), err)
			continue
		}
		e, ok := Lookup(typ)
		if ok != (typ.Kind == project.KindElementary) {
			t.Errorf("%s: %t", text, ok)
		}
		if !ok || e.Bool() {
			continue
		}
		if e.Go == "" || e.Type == nil {
			t.Errorf("%s: no Go type", text)
		}
		for _, n := range []int{e.Size - 1, e.Size + 1} {
			if _, err := e.Parse(make([]byte, n)); !errors.Is(err, codec.ErrLength) {
				t.Errorf("%s from %d bytes: %v", text, n, err)
			}
		}
		if v, err := e.Parse(make([]byte, e.Size)); err == nil && v.Type() != e.Type {
			t.Errorf("%s: a value of type %s, not %s", text, v.Type(), e.Type)
		}
	}
	if s := Text(project.Type{Kind: project.KindUser, Name: "T"}); s != "Struct" {
		t.Error(s)
	}
}

func TestParseErrors(t *testing.T) {
	for _, s := range []string{
		"", "real", "X", "String", "String[0]", "String[-1]", "String[2", "String[65536]", "Real[2]", "Struct[1]", "Array[1..2]", "Array[1..2] of ",
		"Array[2..1] of Int", "Array[1] of Int", "Array[a..2] of Int", "Array[1..2,] of Int", "Array[+1..2] of Int", "Array[0..2147483647] of Bool",
		"Array[-2147483648..2147483647] of Bool", "Array[1..2] of Array[1..2] of Int", "Array[] of Int",
	} {
		if typ, err := Parse(s); err == nil {
			t.Errorf("%q: %+v", s, typ)
		}
	}
}

func TestCounter(t *testing.T) {
	for b, want := range map[[2]byte]uint16{{0, 0}: 0, {0x09, 0x99}: 999, {0x01, 0x23}: 123} {
		if v, err := elementary["Counter"].Parse(b[:]); err != nil || v.Interface() != want {
			t.Errorf("% x: %v, %v", b, v, err)
		}
	}
	for _, b := range [][]byte{{0x10, 0}, {0, 0x0A}, {0xFF, 0xFF}} {
		if _, err := elementary["Counter"].Parse(b); !errors.Is(err, codec.ErrOutOfRange) {
			t.Errorf("% x: %v", b, err)
		}
	}
}
