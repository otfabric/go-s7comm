// SPDX-License-Identifier: MIT

package project_test

import (
	"slices"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

// Variable.Retain is what the declaration says of the value, or of something around it, and
// not what the block says.
func TestVariableRetain(t *testing.T) {
	p, err := project.Read(project.Input{Name: "a.db", Data: []byte(`TYPE T STRUCT x : Int; END_STRUCT; END_TYPE
DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } NON_RETAIN
VAR RETAIN a : Int; s : Struct b : Struct c : Bool; END_STRUCT; END_STRUCT; t : "T"; l : Array[0..1] of "T"; END_VAR
VAR d : Int; u : "T"; m : Array[0..1] of Int; n : Array[0.."Missing"] of Int; END_VAR
VAR RETAIN o : Array[0.."Missing"] of Int; END_VAR
END_DATA_BLOCK
DATA_BLOCK E { S7_Optimized_Access := 'FALSE' } RETAIN "T" END_DATA_BLOCK`)})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := range p.Blocks {
		b := &p.Blocks[i]
		for v := range p.Variables(b) {
			if v.Retain {
				got = append(got, b.Name+"."+v.Path)
			}
		}
	}
	if want := []string{"D.a", "D.s.b.c", "D.t.x", "D.l[0].x", "D.l[1].x", "D.o"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
