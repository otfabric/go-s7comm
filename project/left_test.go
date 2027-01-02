// SPDX-License-Identifier: MIT

package project_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

// issues returns the issues that are said of something, without those of a whole file and
// of what was left out.
func issues(p *project.Project) (out []string) {
	for _, i := range p.Issues {
		if i.In != "" {
			out = append(out, fmt.Sprintf("%s %s: %s: %s", i.In, i.Member, i.Reason, i.Text))
		}
	}
	return out
}

// What is left out, and has the name or the number of something in the model, is among the
// issues of that: the sources contradict each other.
func TestContradictions(t *testing.T) {
	object := func(kind, attributes string) string {
		return "<" + kind + ` ID="9"><AttributeList>` + attributes + "</AttributeList></" + kind + ">"
	}
	const same, other = "<Name>b</Name>", "<Name>Other</Name>"
	for name, test := range map[string]struct {
		left string
		want []string
	}{
		"nothing":                     {"", nil},
		"an instance":                 {object("SW.Blocks.InstanceDB", same+"<Number>7</Number>"), []string{"B : left-out: SW.Blocks.InstanceDB with this name", `B : number: 7, and SW.Blocks.InstanceDB "b" can have it too`}},
		"an instance, other name":     {object("SW.Blocks.InstanceDB", other+"<Number>7</Number>"), []string{`B : number: 7, and SW.Blocks.InstanceDB "Other" can have it too`}},
		"an array, other number":      {object("SW.Blocks.ArrayDB", same+"<Number>8</Number>"), []string{"B : left-out: SW.Blocks.ArrayDB with this name"}},
		"another thing":               {object("SW.Blocks.InstanceDB", other+"<Number>8</Number>"), nil},
		"a kind that is not known":    {object("SW.Blocks.NewDB", other+"<Number>7</Number>"), []string{`B : number: 7, and SW.Blocks.NewDB "Other" can have it too`}},
		"no kind of block":            {object("SW.Other", same), []string{"B : left-out: SW.Other with this name"}},
		"a watch table":               {object("SW.WatchAndForceTables.PlcWatchTable", same), nil},
		"a force table without name":  {object("SW.WatchAndForceTables.PlcForceTable", ""), nil},
		"a screen":                    {object("Hmi.Screen.Screen", same+"<Number>7</Number>"), nil},
		"nearly a screen":             {object("HmiScreen", same), []string{"B : left-out: HmiScreen with this name"}},
		"blanks around the name":      {object("SW.Blocks.InstanceDB", "<Name> b </Name>"), []string{"B : left-out: SW.Blocks.InstanceDB with this name"}},
		"a function block":            {object("SW.Blocks.FB", same+"<Number>8</Number>"), []string{"B : left-out: SW.Blocks.FB with this name"}},
		"a function block, number":    {object("SW.Blocks.FB", other+"<Number>7</Number>"), nil},
		"a function, number":          {object("SW.Blocks.FC", other+"<Number>7</Number>"), nil},
		"an organisation block":       {object("SW.Blocks.OB", other+"<Number>7</Number>"), nil},
		"no name":                     {object("SW.Blocks.InstanceDB", "<Number>8</Number>"), []string{"B : left-out: SW.Blocks.InstanceDB without one name, which can be this one"}},
		"two names":                   {object("SW.Blocks.InstanceDB", other+"<Name>C</Name>"), []string{"B : left-out: SW.Blocks.InstanceDB without one name, which can be this one"}},
		"a number that is none":       {object("SW.Blocks.InstanceDB", other+"<Number>x</Number>"), []string{`B : number: 7, and SW.Blocks.InstanceDB "Other" can have it too`}},
		"number 0":                    {object("SW.Blocks.InstanceDB", other+"<Number>0</Number>"), []string{`B : number: 7, and SW.Blocks.InstanceDB "Other" can have it too`}},
		"two numbers":                 {object("SW.Blocks.InstanceDB", other+"<Number>7</Number><Number>8</Number>"), []string{`B : number: 7, and SW.Blocks.InstanceDB "Other" can have it too`}},
		"no number":                   {object("SW.Blocks.InstanceDB", other), nil},
		"a type":                      {object("SW.Types.PlcNamedType", "<Name>u</Name>"), []string{"U : left-out: SW.Types.PlcNamedType with this name"}},
		"a type, name of the block":   {object("SW.Types.PlcNamedType", same), nil},
		"a type without a name":       {object("SW.Types.PlcNamedType", ""), []string{"U : left-out: SW.Types.PlcNamedType without one name, which can be this one"}},
		"a block, name of the type":   {object("SW.Blocks.InstanceDB", "<Name>U</Name>"), nil},
		"the first of two is another": {object("SW.Blocks.InstanceDB", other) + object("SW.Blocks.ArrayDB", same) + object("SW.Blocks.FC", "<Name>Third</Name>"), []string{"B : left-out: SW.Blocks.ArrayDB with this name"}},
	} {
		in := []project.Input{
			xmlInput("b.xml", xmlBlockWith("B", `<Member Name="a" Datatype="&quot;U&quot;" />`, "<Number>7</Number>")+xmlType("U", `<Member Name="x" Datatype="Int" />`)),
			xmlInput("left.xml", test.left),
		}
		for range 2 { // in both orders
			p := read(t, in...)
			if got := issues(p); !slices.Equal(got, test.want) {
				t.Errorf("%s: %q, want %q", name, got, test.want)
			}
			if l := layout(t, p, "B", nil); l.Number != 7 || l.State != project.StateComputed {
				t.Errorf("%s: number %d, %s: it is still read", name, l.Number, l.State)
			}
			slices.Reverse(in)
		}
	}
	// A name is longer than an issue shows, and is compared as a whole.
	long := strings.Repeat("x", 200)
	for name, want := range map[string]int{long: 1, long + "y": 0} {
		if p := read(t, xmlInput("b.xml", xmlBlockWith(long, `<Member Name="a" Datatype="Int" />`, "")+object("SW.Blocks.InstanceDB", "<Name>"+name+"</Name>"))); len(issues(p)) != want {
			t.Errorf("%d bytes: %q", len(name), issues(p))
		}
	}
}

// The same with what a source file has.
func TestContradictionsOfSources(t *testing.T) {
	const model = `TYPE U STRUCT x : Int; END_STRUCT; END_TYPE TYPE n : Int ( A := 1 ); END_TYPE DATA_BLOCK B STRUCT a : U; c : "n"; END_STRUCT; END_DATA_BLOCK `
	for src, want := range map[string][]string{
		"FUNCTION_BLOCK b END_FUNCTION_BLOCK":          {"B : left-out: FUNCTION_BLOCK with this name"},
		`FUNCTION "Other" : Void END_FUNCTION`:         nil,
		"ORGANIZATION_BLOCK ; END_ORGANIZATION_BLOCK":  {"B : left-out: ORGANIZATION_BLOCK without one name, which can be this one"},
		"TYPE u : Array[0..1] of Int; END_TYPE":        {"U : left-out: TYPE with this name"},
		"TYPE N : Array[0..1] of Int; END_TYPE":        {"n : left-out: TYPE with this name"},
		"TYPE Other : Array[0..1] of Int; END_TYPE":    nil,
		"TYPE Other : Int ( A := ); u : Int; END_TYPE": {"U : left-out: TYPE with this name"},
		"FUNCTION u : Void END_FUNCTION":               nil,
		"TYPE b : Array[0..1] of Int; END_TYPE":        nil,
	} {
		if got := issues(read(t, text(model), project.Input{Name: "left.scl", Data: []byte(src)})); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}
