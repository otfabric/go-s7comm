// SPDX-License-Identifier: MIT

package gentest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	classic "github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/plus/gen"
	"github.com/otfabric/go-s7comm/project"
)

func TestTypeCheck(t *testing.T) {
	for source, want := range map[string]string{
		"package a": "", "package": "expected 'IDENT'", "package a\nvar x int = true": "cannot use true",
		"package a\nimport \"github.com/otfabric/go-s7comm/plus/typed\"\nvar X = typed.Member[int16](typed.Group[bool]{}, 1)": "cannot use 1",
	} {
		if err := TypeCheck([]byte(source)); want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", source, err)
		}
	}
}

// The comparison is no use when it finds nothing.
func TestSameNames(t *testing.T) {
	read := func(text string) *project.Project {
		p, err := project.Read(project.Input{Name: "a.db", Data: []byte(text)})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	n, err := SameNames(read(`DATA_BLOCK A { S7_Optimized_Access := 'FALSE' } STRUCT x : Int; t : IEC_TIMER; END_STRUCT; BEGIN END_DATA_BLOCK
DATA_BLOCK B { S7_Optimized_Access := 'TRUE' } STRUCT x : Int; END_STRUCT; BEGIN END_DATA_BLOCK
DATA_BLOCK C { S7_Optimized_Access := 'FALSE' } Array[1..2] of Int BEGIN END_DATA_BLOCK`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if n.Both != 6 || len(n.Differ) != 0 || !slices.Equal(n.Plus, []string{"var B", "var BX"}) || !slices.Equal(n.Classic, []string{"var C"}) {
		t.Errorf("%+v", n)
	}
	a := read(`DATA_BLOCK A { S7_Optimized_Access := 'FALSE' } STRUCT x : Int; END_STRUCT; BEGIN END_DATA_BLOCK`)
	if _, err := SameNames(a, map[string]string{"B": "C"}); !errors.Is(err, gen.ErrName) || !errors.Is(err, classic.ErrName) {
		t.Error(err)
	}
	if _, err := SameNames(&project.Project{Blocks: []project.DataBlock{{Name: "A", Number: -1}}}, nil); err == nil {
		t.Error("a data block with the number -1")
	}
	got := declared([]byte("package a\ntype A struct { X [2]int; _ struct{} }\nvar Y = f.G[bool](1)"))
	if len(got) != 3 || got["type A.X"] != "[2]int" || got["var Y"] != "bool" {
		t.Errorf("%q", got)
	}
	if n := compare(map[string]string{"var A": "int16"}, map[string]string{"var A": "uint16"}); n.Both != 0 || !slices.Equal(n.Differ, []string{"var A is int16, and uint16 in the root module"}) {
		t.Errorf("%+v", n)
	}
	defer func() {
		if recover() == nil {
			t.Error("no Go was taken")
		}
	}()
	declared([]byte("}"))
}
