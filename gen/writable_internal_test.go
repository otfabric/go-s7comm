// SPDX-License-Identifier: MIT

package gen

import (
	"errors"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

func TestWritableDefensiveChecks(t *testing.T) {
	const source = `TYPE T STRUCT a : Int; END_STRUCT END_TYPE
DATA_BLOCK B { S7_Optimized_Access := 'FALSE' } STRUCT x : T; y : T; z : Int; tail : Int; END_STRUCT; END_DATA_BLOCK`
	p, err := project.Read(project.Input{Name: "test.db", Data: []byte(source)})
	if err != nil {
		t.Fatal(err)
	}
	decl := p.Block("B")
	g := &generator{p: p}
	p.Issues = append(p.Issues, project.Issue{In: "T", Reason: project.ReasonAttribute, Text: "unknown attribute"})
	if why := g.unexplained(decl); !strings.Contains(why, "unknown attribute") {
		t.Errorf("issue in shared type was not reported: %q", why)
	}

	// A declaration and the independent layout must agree. Exercise the last
	// guard directly with places that are wrong, without generating any code.
	l, err := p.Layout("B", nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &block{decl: decl, layout: l}
	for v := range l.Variables() {
		b.writable = append(b.writable, target{name: "B." + v.Path, at: v.Offset})
	}
	if err := b.confirm(); err != nil {
		t.Error(err)
	}
	b.writable[0].at, b.writable[2].at = 8, b.writable[0].at // no value, and another one
	if err := b.confirm(); !errors.Is(err, ErrNotWritable) || !strings.Contains(err.Error(), "B.x.a: the layout does not have it at 1.0") || !strings.Contains(err.Error(), "B.z: the layout does not have it at 0.0") {
		t.Errorf("wrong places: %v", err)
	}

	// A duplicate identifier must be reported before a declaration is emitted.
	g.scope = scope{"the package", map[string]string{"BZWritable": "previous declaration"}}
	b.writable = []target{{id: "Z", name: "B.z"}}
	if err := g.writes(b, "B"); !errors.Is(err, ErrName) {
		t.Errorf("duplicate identifier: %v", err)
	}
	if len(g.out.Values) != 0 {
		t.Error("an ambiguous declaration was emitted")
	}
}

// A data block that is made of a type has what the type restricts and what is not understood
// in it, as one with a member of that type. Generate refuses it before it gets here, because
// it cannot end with a marker.
func TestRestrictionsOfTheTypeOfABlock(t *testing.T) {
	const source = `TYPE T STRUCT a { ExternalWritable := 'False' } : Int; END_STRUCT END_TYPE TYPE U STRUCT a : Int; END_STRUCT END_TYPE
DATA_BLOCK B "T" END_DATA_BLOCK DATA_BLOCK C Array[0..1] of "T" END_DATA_BLOCK DATA_BLOCK D "U" END_DATA_BLOCK DATA_BLOCK E Array[0..1] of Struct x : "T"; END_STRUCT END_DATA_BLOCK`
	p, err := project.Read(project.Input{Name: "test.db", Data: []byte(source)})
	if err != nil {
		t.Fatal(err)
	}
	free := newPolicy(p).of(p.Block("D"))
	for _, name := range []string{"B", "C", "E"} {
		if newPolicy(p).of(p.Block(name)) == free {
			t.Errorf("%s: the restriction in its type is lost", name)
		}
	}
	p.Issues = []project.Issue{{In: "T", Reason: project.ReasonAttribute, Text: "unknown attribute"}}
	g := &generator{p: p}
	for name, want := range map[string]bool{"B": true, "C": true, "D": false, "E": true} {
		if why := g.unexplained(p.Block(name)); strings.Contains(why, "unknown attribute") != want {
			t.Errorf("%s: %q", name, why)
		}
	}
}

// No names stand for all data blocks in package project, and here for none.
func TestPlaceNothing(t *testing.T) {
	g := &generator{} // without a project it cannot look at one
	if err := g.place(nil, nil); err != nil {
		t.Error(err)
	}
}
