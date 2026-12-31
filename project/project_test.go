// SPDX-License-Identifier: MIT

package project_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

func text(s string) project.Input { return project.Input{Name: "a.db", Data: []byte(s)} }

// block puts members into a data block, on line 2 and after.
func block(members string) project.Input {
	return text("DATA_BLOCK \"B\"\nSTRUCT " + members + " END_STRUCT; BEGIN END_DATA_BLOCK")
}

const everything = "\uFEFF" + `TYPE "Point"
TITLE = A point; of "two" numbers
VERSION : 0.1
// not in the plan
   STRUCT
      X : Real := 1.5;   // across
      "the y" { ExternalVisible := 'False'; ExternalWritable := 'False' } : Real;
   END_STRUCT;
END_TYPE

DATA_BLOCK "Everything"
{ InstructionName := 'It$'s $$5'; S7_Optimized_Access := 'FALSE' }
TITLE = The block
AUTHOR : Someone
FAMILY : Fam // of blocks
NAME : Nam
VERSION : 1.2
KNOW_HOW_PROTECT
NON_RETAIN
//first
(* second *)
   VAR RETAIN
      A : Array[-1..1, 0..1] of "POINT";   // points
      N : Struct   // a group
         D : tod := TOD#12:00:00;
         S : String[10] := 'a;b$'c'; (* text *)
      END_STRUCT;
   END_VAR
   VAR
      W : WString;
      Z : Array[0..2] of Int := [1, 2, 3];
      U : Struct
         In : Bool;
      END_STRUCT;
   END_VAR
BEGIN
   A[-1,1]."the y" := /* why */ 2.5;
   n.d := TOD#13:00:00;
   U := ();
   Z[1] := 7;
END_DATA_BLOCK
`

func TestEverything(t *testing.T) {
	p := read(t, text(everything))
	if s := p.Sources[0]; s.Name != "a.db" || s.Format != "tia-source" || s.Size != len(everything) || len(s.SHA256) != 64 {
		t.Errorf("%+v", s)
	}
	u := p.Type("point")
	if u == nil || u.Title != `A point; of "two" numbers` || u.Comment != "not in the plan" || u.Pos.Line != 1 || len(u.Members) != 2 {
		t.Fatalf("%+v", u)
	}
	x := project.Member{Name: "X", Type: project.Type{Kind: project.KindElementary, Name: "Real"}, Start: "1.5", Comment: "across", Pos: project.Position{Source: "a.db", Line: 6}}
	if !reflect.DeepEqual(u.Members[0], x) {
		t.Errorf("%+v", u.Members[0])
	}
	if y := u.Members[1]; y.Name != "the y" || len(y.Attributes) != 2 || y.Start != "" {
		t.Errorf("%+v", y)
	}
	b := p.Block("everything")
	want := project.Header{
		Title: "The block", Author: "Someone", Family: "Fam", HeaderName: "Nam", Version: "1.2", Comment: "first\nsecond",
		Attributes: []project.Attribute{{Name: "InstructionName", Value: "It's $5"}, {Name: "S7_Optimized_Access", Value: "FALSE"}},
		Keywords:   []string{"KNOW_HOW_PROTECT", "NON_RETAIN"},
	}
	if b == nil || !reflect.DeepEqual(b.Header, want) || b.Access != project.AccessStandard {
		t.Fatalf("%+v", b)
	}
	a := b.Members[0]
	if a.Type.Kind != project.KindUser || a.Type.Name != "Point" || !a.Retain || a.Comment != "points" ||
		!slices.Equal(a.Type.Dimensions, []project.Dimension{{Low: -1, High: 1}, {Low: 0, High: 1}}) {
		t.Errorf("%+v", a)
	}
	if n := b.Members[1]; n.Comment != "a group" || n.Type.Members[1].Start != `'a;b$'c'` || n.Type.Members[1].Type.Length != 10 || n.Type.Members[1].Comment != "text" {
		t.Errorf("%+v", n)
	}
	if w := b.Members[2]; w.Retain || w.Type.Length != 254 {
		t.Errorf("%+v", w)
	}

	var got []string
	for v := range p.Variables(b) {
		got = append(got, fmt.Sprintf("%s %s %s %s", v.Path, v.Type.Name, v.From, v.Start))
	}
	wantVars := []string{
		`A[-1,0].X Real type 1.5`, `A[-1,0]."the y" Real none `,
		`A[-1,1].X Real type 1.5`, `A[-1,1]."the y" Real block 2.5`,
		`A[0,0].X Real type 1.5`, `A[0,0]."the y" Real none `,
		`A[0,1].X Real type 1.5`, `A[0,1]."the y" Real none `,
		`A[1,0].X Real type 1.5`, `A[1,0]."the y" Real none `,
		`A[1,1].X Real type 1.5`, `A[1,1]."the y" Real none `,
		`N.D Time_Of_Day block TOD#13:00:00`, `N.S String declaration 'a;b$'c'`,
		`W WString none `,
		`Z[0] Int unclear `, `Z[1] Int block 7`, `Z[2] Int unclear `,
		`U.In Bool unclear `,
	}
	if !slices.Equal(got, wantVars) {
		t.Errorf("variables:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantVars, "\n"))
	}
	// The value for a whole structure is the only thing not taken in.
	if len(p.Issues) != 1 || p.Issues[0].String() != `a.db:39: start: "Everything" U ()` {
		t.Errorf("%v", p.Issues)
	}
}

func TestIssues(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		want []string
	}{
		"system type": {`DATA_BLOCK T IEC_TIMER BEGIN PT := T#1s; END_DATA_BLOCK`,
			[]string{`a.db:1: system-type: "T" IEC_TIMER`, `a.db:1: start: "T" PT T#1s`}},
		"function block": {`DATA_BLOCK "T" "FB" END_DATA_BLOCK`, []string{`a.db:1: missing-type: "T" FB`}},
		"in a structure": {"DATA_BLOCK T STRUCT\na : struct\n b : \"U\"; end_struct; END_STRUCT; BEGIN END_DATA_BLOCK",
			[]string{`a.db:3: missing-type: "T" a.b U`}},
		"constants": {`DATA_BLOCK T STRUCT a : Array["LOW"..5] of String["LEN"]; END_STRUCT; BEGIN a[1] := 'x'; END_DATA_BLOCK`,
			[]string{`a.db:1: constant: "T" a Array["LOW"..5]`, `a.db:1: constant: "T" a String["LEN"]`, `a.db:1: start: "T" a[1] 'x'`}},
		"attributes": {`DATA_BLOCK T { S7_Optimized_Access := 'maybe'; Other := 'x' } STRUCT m { New := 'y' } : Int; END_STRUCT; BEGIN END_DATA_BLOCK`,
			[]string{`a.db:1: attribute: "T" Other := 'x'`, `a.db:1: attribute: "T" S7_Optimized_Access := 'maybe'`, `a.db:1: attribute: "T" m New := 'y'`}},
		"start values": {`DATA_BLOCK T STRUCT a : Int; b : Array[1..2] of Int; c : Struct d : Int; END_STRUCT; END_STRUCT;
BEGIN a := 1; A := 2; b[3] := 1; b[1,1] := 1; b := 1; b.x := 1; c.e := 1; a[1] := 1; c.d := 1; "a.b" := 1; END_DATA_BLOCK`,
			[]string{`a.db:2: start: "T" A 2`, `a.db:2: start: "T" b[3] 1`, `a.db:2: start: "T" b[1,1] 1`, `a.db:2: start: "T" b 1`, `a.db:2: start: "T" b.x 1`,
				`a.db:2: start: "T" c.e 1`, `a.db:2: start: "T" a[1] 1`, `a.db:2: start: "T" "a.b" 1`}},
		"program": {"FUNCTION_BLOCK \"F\"\nBEGIN // it's\n a := 'it$'s'; \" END_FUNCTION_BLOCK\nEND_FUNCTION_BLOCK;\nFUNCTION G : Void END_FUNCTION ORGANIZATION_BLOCK {} END_ORGANIZATION_BLOCK",
			nil},
		"type that is no structure": {`TYPE "E" : (a, b); END_TYPE; TYPE F STRUCT END_STRUCT; END_TYPE;`,
			[]string{`a.db:1: left-out: TYPE "E", which is no structure`}},
	} {
		p, err := project.Read(text(c.src))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []string
		for _, i := range p.Issues {
			got = append(got, i.String())
		}
		if name == "program" {
			if len(got) != 3 || got[0] != `a.db:1: left-out: FUNCTION_BLOCK "F"` || got[2] != `a.db:5: left-out: ORGANIZATION_BLOCK` {
				t.Errorf("%s: %q", name, got)
			}
			continue
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

// syntaxErrors are sources that are refused, with the line of the error.
var syntaxErrors = map[string]int{
	"hello":                                   1,
	"\n\n;":                                   3,
	"\xff\xfeD\x00":                           1, // UTF-16
	"DATA_BLOCK":                              1,
	`DATA_BLOCK ""`:                           1,
	"DATA_BLOCK \"B\nSTRUCT":                  1,
	"DATA_BLOCK B TITLE The":                  1,
	"DATA_BLOCK B VERSION 1":                  1,
	"DATA_BLOCK B { a }":                      1,
	"DATA_BLOCK B { := 1 }":                   1,
	"DATA_BLOCK B { a := }":                   1,
	"DATA_BLOCK B { a := 'x }":                1,
	"DATA_BLOCK B { a := 'x":                  1,
	"DATA_BLOCK B := ":                        1,
	"DATA_BLOCK B Int":                        1,
	"DATA_BLOCK B Int BEGIN":                  1,
	"DATA_BLOCK B Int BEGIN 5 END_DATA_BLOCK": 1,
	"DATA_BLOCK B Int BEGIN a. := 1; END_DATA_BLOCK":                            1,
	"DATA_BLOCK B Int BEGIN a.[1] := 1; END_DATA_BLOCK":                         1,
	"DATA_BLOCK B Int BEGIN a[x] := 1; END_DATA_BLOCK":                          1,
	"DATA_BLOCK B Int BEGIN a[] := 1; END_DATA_BLOCK":                           1,
	"DATA_BLOCK B Int BEGIN a[1,1,1,1,1,1,1] := 1; END_DATA_BLOCK":              1,
	"DATA_BLOCK B Int BEGIN a := ; END_DATA_BLOCK":                              1,
	"DATA_BLOCK B Int BEGIN a := 1 END_DATA_BLOCK":                              1,
	"DATA_BLOCK B VAR a : Int; END_STRUCT":                                      1,
	"DATA_BLOCK B VAR a : Int; END_VAR VAR A : Int; END_VAR":                    1,
	"DATA_BLOCK B STRUCT a : Int;\nA : Int; END_STRUCT":                         2,
	"DATA_BLOCK B STRUCT a { b := 1 : Int; END_STRUCT":                          1,
	"DATA_BLOCK B STRUCT a Int; END_STRUCT":                                     1,
	"DATA_BLOCK B STRUCT a : Int := ; END_STRUCT":                               1,
	"DATA_BLOCK B STRUCT a : Int END_STRUCT":                                    1,
	"DATA_BLOCK B STRUCT a : ; END_STRUCT":                                      1,
	"DATA_BLOCK B STRUCT a : Struct b; END_STRUCT; END_STRUCT":                  1,
	"DATA_BLOCK B STRUCT a : Array 1 of Int; END_STRUCT":                        1,
	"DATA_BLOCK B STRUCT a : Array[] of Int; END_STRUCT":                        1,
	"DATA_BLOCK B STRUCT a : Array[1] of Int; END_STRUCT":                       1,
	"DATA_BLOCK B STRUCT a : Array[1..] of Int; END_STRUCT":                     1,
	"DATA_BLOCK B STRUCT a : Array[2..1] of Int; END_STRUCT":                    1,
	"DATA_BLOCK B STRUCT a : Array[1..1] Int; END_STRUCT":                       1,
	"DATA_BLOCK B STRUCT a : Array[1..1] of Array[1..1] of Int; END":            1,
	"DATA_BLOCK B STRUCT a : Array[1..1,1..1,1..1,1..1,1..1,1..1,1..1] of Int;": 1,
	"DATA_BLOCK B STRUCT a : String[0]; END_STRUCT":                             1,
	"DATA_BLOCK B STRUCT a : String[255]; END_STRUCT":                           1,
	"DATA_BLOCK B STRUCT a : WString[16383]; END_STRUCT":                        1,
	"DATA_BLOCK B STRUCT a : String[; END_STRUCT":                               1,
	"DATA_BLOCK B STRUCT (* a : Int; END_STRUCT":                                1,
	"TYPE":                            1,
	"TYPE T { a } STRUCT":             1,
	"TYPE T END_TYPE":                 1,
	"\nTYPE T : (a, b);\n":            2,
	"TYPE T STRUCT a : Int; END_TYPE": 1,
	"TYPE T STRUCT a : Int; END_STRUCT END_DATA_BLOCK": 1,
	"\nFUNCTION F : Void\n":                            2,
	"TYPE T STRUCT a : T; END_STRUCT; END_TYPE":        1,
	"TYPE T STRUCT a : \"U\"; END_STRUCT; END_TYPE\nTYPE U STRUCT b : Struct a : Array[1..2] of \"t\"; END_STRUCT; END_STRUCT; END_TYPE": 1,
	"\nDATA_BLOCK DB 10\nSTRUCT END_STRUCT BEGIN END_DATA_BLOCK":                                                                         2, // STEP 7 before TIA Portal
	"DATA_BLOCK B STRUCT 1a : Int; END_STRUCT BEGIN END_DATA_BLOCK":                                                                      1,
}

func TestSyntaxErrors(t *testing.T) {
	for src, line := range syntaxErrors {
		p, err := project.Read(text(src))
		var e *project.Error
		if !errors.Is(err, project.ErrSyntax) || !errors.As(err, &e) || p != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		if e.Pos != (project.Position{Source: "a.db", Line: line}) || !strings.HasPrefix(err.Error(), fmt.Sprintf("a.db:%d: not a TIA Portal source: ", line)) {
			t.Errorf("%q: %v, want line %d", src, err, line)
		}
	}
}

func TestLimits(t *testing.T) {
	nested := func(n int) string {
		return strings.Repeat("a : Struct ", n) + "x : Int; " + strings.Repeat("END_STRUCT; ", n)
	}
	chain := func(n int) (in []project.Input) {
		for i := range n {
			of := fmt.Sprintf("%q", fmt.Sprint("T", i+1))
			if i == n-1 {
				of = "Int"
			}
			in = append(in, project.Input{Name: fmt.Sprint(i), Data: fmt.Appendf(nil, "TYPE \"T%d\" STRUCT a : %s; END_STRUCT; END_TYPE", i, of)})
		}
		return in
	}
	name := strings.Repeat("n", project.MaxName)
	value := strings.Repeat("7", project.MaxText)
	for what, c := range map[string]struct{ within, over []project.Input }{
		"depth":                {[]project.Input{block(nested(project.MaxDepth - 1))}, []project.Input{block(nested(project.MaxDepth))}},
		"types":                {chain(project.MaxDepth), chain(project.MaxDepth + 1)},
		"types in a structure": {append(chain(project.MaxDepth-2), block(`s : Struct a : "T0"; END_STRUCT;`)), append(chain(project.MaxDepth-1), block(`s : Struct a : "T0"; END_STRUCT;`))},
		"types in a data block that is an array": {append(chain(project.MaxDepth-1), text(`DATA_BLOCK B Array[0..1] of Struct a : "T0"; END_STRUCT; END_DATA_BLOCK`)),
			append(chain(project.MaxDepth), text(`DATA_BLOCK B Array[0..1] of Struct a : "T0"; END_STRUCT; END_DATA_BLOCK`))},
		"name":     {[]project.Input{block(name + " : Int;")}, []project.Input{block(name + "n : Int;")}},
		"value":    {[]project.Input{block("a : Int := " + value + ";")}, []project.Input{block("a : Int := " + value + "7;")}},
		"elements": {[]project.Input{block("a : Array[1..134217728] of Bool;")}, []project.Input{block("a : Array[0..134217728] of Bool;")}},
		"product":  {[]project.Input{block("a : Array[1..65536, 1..2048] of Bool;")}, []project.Input{block("a : Array[1..65536, 1..2049] of Bool;")}},
		"path": {[]project.Input{text("DATA_BLOCK B Int BEGIN a" + strings.Repeat(".a", 3*project.MaxDepth-1) + " := 1; END_DATA_BLOCK")},
			[]project.Input{text("DATA_BLOCK B Int BEGIN a" + strings.Repeat(".a", 3*project.MaxDepth) + " := 1; END_DATA_BLOCK")}},
	} {
		if _, err := project.Read(c.within...); err != nil {
			t.Errorf("%s, within: %v", what, err)
		}
		if _, err := project.Read(c.over...); !errors.Is(err, project.ErrLimit) {
			t.Errorf("%s, over: %v", what, err)
		}
	}
}

func TestLimitOfBytes(t *testing.T) {
	a, b := project.Input{Name: "a", Data: []byte("    ")}, project.Input{Name: "b", Data: []byte("      ")}
	if _, err := project.ReadWithin(10, 10, a, b); err != nil {
		t.Errorf("within: %v", err)
	}
	if _, err := project.ReadWithin(9, 10, a, b); !errors.Is(err, project.ErrLimit) {
		t.Errorf("over: %v", err)
	}
	if _, err := project.Read(project.Input{Data: make([]byte, project.MaxBytes+1)}); !errors.Is(err, project.ErrLimit) {
		t.Errorf("more than MaxBytes: %v", err)
	}
}

// Everything that takes memory in the model counts, wherever it is. The last case
// is at the limit of Read itself.
func TestLimitOfParts(t *testing.T) {
	const most = 1000
	numbered := func(format string, n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, format, i)
		}
		return b.String()
	}
	for what, src := range map[string]string{
		"blocks":     strings.Repeat("DATA_BLOCK A Int END_DATA_BLOCK ", most+1),
		"types":      strings.Repeat("TYPE A STRUCT END_STRUCT; END_TYPE ", most+1),
		"program":    strings.Repeat("CLASS END_CLASS ", most+1),
		"members":    "DATA_BLOCK A STRUCT " + numbered("a%d:Int;", most+1),
		"attributes": "DATA_BLOCK A {" + strings.Repeat("LibVersion:=1;", most+1),
		"keywords":   "DATA_BLOCK A " + strings.Repeat("RETAIN ", most+1),
		"starts":     "DATA_BLOCK A Int BEGIN " + strings.Repeat("a:=1;", most+1),
		"dimensions": "DATA_BLOCK A STRUCT " + numbered("a%d:Array[0..0] of Int;", most/2+1),
	} {
		if _, err := project.ReadWithin(1<<20, most, text(src)); !errors.Is(err, project.ErrLimit) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := project.ReadWithin(1<<20, most, block(numbered("a%d:Int;", most-1))); err != nil {
		t.Errorf("within: %v", err)
	}
	if _, err := project.Read(text("DATA_BLOCK A " + strings.Repeat("RETAIN ", project.MaxParts))); !errors.Is(err, project.ErrLimit) {
		t.Errorf("more than MaxParts: %v", err)
	}
}

// A long name around many members is in the path of each issue about them. Their
// bytes count too, or a small source would take gigabytes.
func TestLimitOfIssues(t *testing.T) {
	name := strings.Repeat("n", 1000)
	around := func(members string) string { return name + ":Struct " + members + " END_STRUCT;" }
	for what, src := range map[string]project.Input{
		"type of a member":   block(around("a:U; b:U; c:U;")),
		"type in a type":     text("TYPE T STRUCT " + around("a:U; b:U; c:U;") + " END_STRUCT; END_TYPE"),
		"attribute":          block(around("a{x:=1}:Int; b{x:=1}:Int; c{x:=1}:Int;")),
		"limits of an array": block(around("a:Array[0..N] of Int; b:Array[0..N] of Int; c:Array[0..N] of Int;")),
		"length of a string": block(around("a:String[N]; b:String[N]; c:String[N];")),
		"start value":        text("DATA_BLOCK B STRUCT " + around("a:U; b:U;") + "END_STRUCT; BEGIN " + name + ".a:=1; END_DATA_BLOCK"),
	} {
		if _, err := project.ReadWithin(4000, 100, src); err != nil {
			t.Errorf("%s, within: %v", what, err)
		}
		if _, err := project.ReadWithin(2500, 100, src); !errors.Is(err, project.ErrLimit) || !strings.Contains(err.Error(), "bytes of issues") {
			t.Errorf("%s, over: %v", what, err)
		}
	}
}

// Long texts of a source are cut in errors and issues.
func TestLongTexts(t *testing.T) {
	long := strings.Repeat("ü", 1000)
	if _, err := project.Read(text(long)); err == nil || len(err.Error()) > 200 || strings.ContainsRune(err.Error(), 0xFFFD) {
		t.Errorf("%v", err)
	}
	p := read(t, block("a { "+long[:1000]+" := '"+long+"' } : Int;"))
	if len(p.Issues) != 1 || len(p.Issues[0].Text) > 200 || p.Blocks[0].Members[0].Attributes[0].Value != long {
		t.Errorf("%v", p.Issues)
	}
}

// Texts that a reader could look through again and again. Each would take many
// minutes if it did, and takes well under a second.
func TestNoRepeatedReading(t *testing.T) {
	const n = 1 << 20
	for _, c := range []struct{ before, repeated, after string }{
		{"FUNCTION F ", "'$", ""},
		{"FUNCTION F ", "(*", ""},
		{"FUNCTION F ", "(/*", ""},
		{"FUNCTION F ", "/*", ""},
		{"FUNCTION F ", "\"\n", ""},
		{"FUNCTION F ", "'\n", "END_FUNCTION"},
		{"DATA_BLOCK A ", "(**)", "Int END_DATA_BLOCK"},
		{"DATA_BLOCK A STRUCT ", "//\n", "a:Int; END_STRUCT; END_DATA_BLOCK"},
		{"DATA_BLOCK A STRUCT a:Int:=", "(**)", "1; END_STRUCT; END_DATA_BLOCK"},
	} {
		_, err := project.Read(text(c.before + strings.Repeat(c.repeated, n/len(c.repeated)) + c.after))
		if (err == nil) != (c.after != "") {
			t.Errorf("%q: %v", c.repeated, err)
		}
	}
}

func TestSeveralSources(t *testing.T) {
	uses := project.Input{Name: "b.db", Data: []byte("DATA_BLOCK B \"T\" BEGIN a := 1; END_DATA_BLOCK")}
	typ := "TYPE \"T\"\r\nSTRUCT a : Int; b : IEC_TIMER; END_STRUCT;\r\nEND_TYPE"
	has := project.Input{Name: "t.udt", Data: []byte(typ)}
	again := project.Input{Name: "again.udt", Data: []byte(strings.ReplaceAll(typ, "\r\n", "\n") + "\n" + string(uses.Data))}

	p := read(t, uses, has, again)
	if len(p.Sources) != 3 || len(p.Types) != 1 || len(p.Blocks) != 1 || len(p.Issues) != 1 || p.Types[0].Pos.Source != "t.udt" {
		t.Errorf("%+v", p)
	}
	if of := p.Blocks[0].Of; of.Kind != project.KindUser {
		t.Errorf("%+v", of)
	}

	other := project.Input{Name: "other.udt", Data: []byte("\nTYPE t STRUCT a : DInt; END_STRUCT; END_TYPE")}
	_, err := project.Read(has, other)
	if !errors.Is(err, project.ErrConflict) || !strings.HasPrefix(err.Error(), "other.udt:2: ") {
		t.Errorf("another type of the name: %v", err)
	}
	other.Data = []byte("DATA_BLOCK b Int END_DATA_BLOCK")
	if _, err := project.Read(uses, other); !errors.Is(err, project.ErrConflict) {
		t.Errorf("another block of the name: %v", err)
	}
	if _, err := project.Read(has, has); !errors.Is(err, project.ErrConflict) {
		t.Errorf("a source twice: %v", err)
	}
	if p := read(t); len(p.Sources) != 0 || p.Block("B") != nil || p.Type("T") != nil {
		t.Errorf("no source: %+v", p)
	}
}

// A caller can stop the variables of a block that has more than fit in memory.
func TestVariablesStop(t *testing.T) {
	p := read(t, text(`TYPE T STRUCT a : Array[1..100000000] of Struct b : Int; END_STRUCT; END_STRUCT; END_TYPE
DATA_BLOCK B STRUCT t : Array[1..100000000] of T; END_STRUCT; BEGIN END_DATA_BLOCK
DATA_BLOCK A Array[0..1] of Int BEGIN [1] := 5; END_DATA_BLOCK
DATA_BLOCK C STRUCT a : Array[0..N] of Int; END_STRUCT; BEGIN END_DATA_BLOCK`))
	n := 0
	for v := range p.Variables(p.Block("B")) {
		if n++; n == 1000 {
			if v.Path != "t[1].a[1000].b" {
				t.Errorf("variable 1000 is %s", v.Path)
			}
			break
		}
	}
	vs := slices.Collect(p.Variables(p.Block("A")))
	if len(vs) != 2 || vs[1].Path != "[1]" || vs[1].Start != "5" || vs[1].Member != nil {
		t.Errorf("%+v", vs)
	}
	vs = slices.Collect(p.Variables(p.Block("C")))
	if len(vs) != 1 || vs[0].Path != "a" || vs[0].Type.Dimensions[0].Text != "0..N" || vs[0].From != project.StartFromUnclear {
		t.Errorf("%+v", vs)
	}
}

// The package is for offline use: nothing that it imports reaches a network, a
// file or a process, and nothing of this module that talks to a controller.
func TestOffline(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range parsed.Imports {
			if p := strings.Trim(i.Path.Value, `"`); p == "os" || strings.Contains(p, ".") {
				t.Errorf("%s imports %s", f, p)
			}
		}
	}
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range strings.Fields(string(out)) {
		if p == "net" || strings.HasPrefix(p, "net/") || p == "os/exec" || strings.HasPrefix(p, "github.com/") && !strings.HasSuffix(p, "/project") {
			t.Errorf("depends on %s", p)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte(everything), []byte("TYPE Q STRUCT a : \"Point\"; END_STRUCT; END_TYPE"))
	for _, name := range []string{"sources/40_arrays.db", "sources/50_structs.db", "sources/20_strings.db", "sources/60_fb_counter.scl"} {
		f.Add(input(f, truthDir, name).Data, input(f, truthDir, "sources/00_udts.udt").Data)
	}
	f.Add([]byte(colors), []byte("DATA_BLOCK B STRUCT a : nvtColor; b : Array[0..nvtColor#GREEN] of IEC_TIMER; END_STRUCT; END_DATA_BLOCK"))
	for src := range syntaxErrors {
		f.Add([]byte(src), []byte{})
	}
	f.Add(xmlInput("", everythingXML).Data, xmlInput("", xmlTags("T", xmlTag("a", "Int", "%MW2")+xmlConstant("N", "Int", "4"))).Data)
	for _, src := range xmlErrors {
		f.Add([]byte(src), []byte{})
	}
	f.Fuzz(func(t *testing.T, a, b []byte) {
		checkRead(t, project.Input{Name: "a", Data: a}, project.Input{Name: "b", Data: b})
	})
}

// A source with one token left out, doubled, or replaced by another.
func TestDamagedSources(t *testing.T) {
	tokens := regexp.MustCompile(`\w+|\s+|:=|\.\.|.`).FindAllString(everything, -1)
	refused := 0
	for i, token := range tokens {
		for _, other := range []string{"", token + token, ";", ":", ":=", "[", "]", "{", "}", ".", "\"", "'", "(*", "//", "1", "a", "STRUCT", "END_STRUCT", "BEGIN", "END_DATA_BLOCK", "Array", "\x00", "\xff"} {
			tokens[i] = other
			if !checkRead(t, text(strings.Join(tokens, ""))) {
				refused++
			}
		}
		tokens[i] = token
	}
	if refused < 1000 {
		t.Errorf("%d sources refused", refused)
	}
}

// checkRead reads sources and checks what holds for all. It reports whether they
// were taken.
func checkRead(t *testing.T, in ...project.Input) bool {
	t.Helper()
	p, err := project.Read(in...)
	if err != nil {
		var e *project.Error
		if p != nil || !errors.As(err, &e) || e.Pos.Line < 1 || e.Pos.Source == "" {
			t.Fatalf("project %v, error %v", p, err)
		}
		return false
	}
	one, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	two, _ := json.Marshal(read(t, in...))
	if string(one) != string(two) {
		t.Fatal("two results for one input")
	}
	for i := range p.Blocks {
		if p.Block(p.Blocks[i].Name) != &p.Blocks[i] {
			t.Fatalf("block %q is not found", p.Blocks[i].Name)
		}
		n := 0
		seen := map[string]bool{}
		for v := range p.Variables(&p.Blocks[i]) {
			if seen[v.Path] {
				t.Fatalf("two variables %s", v.Path)
			}
			seen[v.Path] = true
			if n++; n > 1000 {
				break
			}
		}
	}
	return true
}
