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
	// guard directly with a missing mapping, without generating any code.
	name := "z"
	b := &block{decl: decl, typ: &project.Type{Kind: project.KindStruct, Members: decl.Members}}
	if _, why := g.follow(b, []step{{name: &name}}); !strings.Contains(why, "the layout does not have it") {
		t.Errorf("missing mapping: %q", why)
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
