// SPDX-License-Identifier: MIT

package project_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

func truthFamily(source string) project.Family {
	switch {
	case strings.HasPrefix(source, "sources/s7-300/"):
		return project.FamilyS7300
	case strings.HasPrefix(source, "sources/s7-1200"):
		return project.FamilyS71200
	}
	return project.FamilyS71500
}

func layout(t testing.TB, p *project.Project, block string, m *project.Manifest) *project.Layout {
	t.Helper()
	l, err := p.Layout(block, m)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// The offset, bit and size of every value that the author of the ground truth
// read from controllers, and the size of every block. The offsets come from the
// file that also has the values read back, not from this package.
func TestGroundTruthLayout(t *testing.T) {
	blocks, values, optimized := 0, 0, 0
	for _, want := range truth(t) {
		if want.Kind != "global DB" && want.Kind != "UDT DB" {
			continue
		}
		p := read(t, input(t, truthDir, truthTypes(want.Source)), input(t, truthDir, want.Source))
		m := &project.Manifest{Family: truthFamily(want.Source)}
		l := layout(t, p, want.Name, m)
		if want.Optimized {
			optimized++
			if l.State != project.StateDeclared || l.Size != 0 || len(l.Notes) != 1 || l.Notes[0].Reason != project.ReasonOptimized || len(slices.Collect(l.Variables())) != 0 {
				t.Errorf("%s: %+v", want.Name, l)
			}
			continue
		}
		blocks++
		if l.State != project.StateComputed || l.Size != want.Size || len(l.Digest) != 64 {
			t.Errorf("%s: state %s, %d bytes, want %d; %v", want.Name, l.State, l.Size, want.Size, l.Notes)
		}
		got := slices.Collect(l.Variables())
		if len(got) != len(want.Leaves) {
			t.Errorf("%s: %d values, want %d", want.Name, len(got), len(want.Leaves))
			continue
		}
		offsets := map[string]project.Offset{}
		for i, w := range want.Leaves {
			values++
			v := got[i]
			if v.Path != strings.TrimPrefix(w.Path, want.Name+".") || v.Offset.Byte() != w.Byte || v.Offset.Bit() != w.Bit || v.Size != w.Size {
				t.Errorf("%s: %s at %s, %d bytes; want %d.%d, %d bytes", w.Path, v.Path, v.Offset, v.Size, w.Byte, w.Bit, w.Size)
			}
			offsets[v.Path] = project.Offset(w.Byte*8 + w.Bit)
		}

		// A manifest with these measured offsets verifies the block, once it also
		// has those of the structures and arrays, which the file has not.
		mb := project.ManifestBlock{Name: want.Name, Number: 7, Size: want.Size}
		for path, at := range l.Required() {
			if measured, ok := offsets[path]; ok {
				at = measured
			}
			mb.Offsets = append(mb.Offsets, project.GivenOffset{Path: path, Offset: at})
		}
		m.Blocks = []project.ManifestBlock{mb}
		if l := layout(t, p, want.Name, m); l.State != project.StateVerified || l.Number != 7 || len(l.Notes) != 0 {
			t.Errorf("%s with a manifest: %+v", want.Name, l)
		}
	}
	if blocks != 31 || values != 663 || optimized != 19 {
		t.Errorf("%d blocks with %d values, %d optimized", blocks, values, optimized)
	}
}

func place(t *testing.T, p *project.Project, block string, m *project.Manifest) (got []string, l *project.Layout) {
	t.Helper()
	l = layout(t, p, block, m)
	for v := range l.Variables() {
		got = append(got, fmt.Sprintf("%s %s %d", v.Path, v.Offset, v.Size))
	}
	return got, l
}

const std = " { S7_Optimized_Access := 'FALSE' } "

// The rules one by one, with cases that the ground truth has not.
func TestLayoutRules(t *testing.T) {
	for name, c := range map[string]struct {
		members string
		size    int
		want    []string
	}{
		"bits, bytes, words": {"a:Bool; b:Bool; c:Byte; d:Bool; e:Int; f:Char;", 7,
			[]string{"a 0.0 1", "b 0.1 1", "c 1.0 1", "d 2.0 1", "e 4.0 2", "f 6.0 1"}},
		"the block is not padded, a structure is": {"a:Struct x:Byte; END_STRUCT; b:Byte;", 3, []string{"a.x 0.0 1", "b 2.0 1"}},
		"array of bits": {"a:Array[1..9] of Bool; b:Bool;", 3, nil},
		"rows of bits start at a byte": {"a:Array[0..1,0..2] of Bool;", 2,
			[]string{"a[0,0] 0.0 1", "a[0,1] 0.1 1", "a[0,2] 0.2 1", "a[1,0] 1.0 1", "a[1,1] 1.1 1", "a[1,2] 1.2 1"}},
		"rows of bytes start at a byte": {"a:Array[0..1,0..2] of Byte; b:Bool;", 7,
			[]string{"a[0,0] 0.0 1", "a[0,1] 1.0 1", "a[0,2] 2.0 1", "a[1,0] 3.0 1", "a[1,1] 4.0 1", "a[1,2] 5.0 1", "b 6.0 1"}},
		"strings of odd length": {"a:Array[0..1] of String[1]; b:WString[1];", 14, []string{"a[0] 0.0 3", "a[1] 4.0 3", "b 8.0 6"}},
		"array of structures":   {"a:Bool; b:Array[-1..0] of Struct x:Bool; END_STRUCT;", 6, []string{"a 0.0 1", "b[-1].x 2.0 1", "b[0].x 4.0 1"}},
		"hardware types":        {"a:Byte; b:HW_IO; c:CONN_R_ID; d:db_any;", 10, []string{"a 0.0 1", "b 2.0 2", "c 4.0 4", "d 8.0 2"}},
	} {
		p := read(t, text("DATA_BLOCK B"+std+"STRUCT "+c.members+" END_STRUCT; END_DATA_BLOCK"))
		got, l := place(t, p, "b", nil)
		if l.State != project.StateComputed || l.Size != c.size || c.want != nil && !slices.Equal(got, c.want) {
			t.Errorf("%s: %s, %d bytes, %v; notes %v", name, l.State, l.Size, got, l.Notes)
		}
	}
	p := read(t, text("DATA_BLOCK B"+std+"Array[0..2] of Byte END_DATA_BLOCK TYPE T STRUCT a:Int; b:Byte; END_STRUCT END_TYPE DATA_BLOCK C"+std+"T END_DATA_BLOCK"))
	if got, l := place(t, p, "B", nil); l.Size != 4 || !slices.Equal(got, []string{"[0] 0.0 1", "[1] 1.0 1", "[2] 2.0 1"}) {
		t.Errorf("block of an array: %d bytes, %v", l.Size, got)
	}
	p2 := read(t, text("TYPE T STRUCT a:Int; b:Byte; END_STRUCT END_TYPE DATA_BLOCK D"+std+"STRUCT t:T; c:Byte; u:Array[0..1] of T; END_STRUCT END_DATA_BLOCK"))
	if got, l := place(t, p2, "D", nil); l.Size != 14 || !slices.Equal(got, []string{"t.a 0.0 2", "t.b 2.0 1", "c 4.0 1", "u[0].a 6.0 2", "u[0].b 8.0 1", "u[1].a 10.0 2", "u[1].b 12.0 1"}) {
		t.Errorf("a type is padded like a structure: %d bytes, %v", l.Size, got)
	}
	if got, l := place(t, p, "C", nil); l.Size != 3 || !slices.Equal(got, []string{"a 0.0 2", "b 2.0 1"}) {
		t.Errorf("block of a type: %d bytes, %v", l.Size, got)
	}
}

func TestLayoutNotes(t *testing.T) {
	const types = "TYPE T STRUCT x:Int; y:TON_TIME; END_STRUCT END_TYPE TYPE E STRUCT END_STRUCT END_TYPE TYPE U STRUCT w:WString; END_STRUCT END_TYPE " +
		"TYPE V STRUCT s:Struct x:Int; y:N; END_STRUCT; END_STRUCT END_TYPE TYPE W STRUCT v:Struct a:V; y:N; END_STRUCT; END_STRUCT END_TYPE\n"
	for name, c := range map[string]struct {
		src    string
		family project.Family
		want   []string
	}{
		"access not stated":         {"DATA_BLOCK B STRUCT a:Int; END_STRUCT", project.FamilyS71500, []string{`access "B" the source does not say whether the access is standard`}},
		"not stated, S7-300":        {"DATA_BLOCK B STRUCT a:Int; END_STRUCT", project.FamilyS7300, nil},
		"not stated, S7-400":        {"DATA_BLOCK B STRUCT a:Int; END_STRUCT", project.FamilyS7400, nil},
		"optimized":                 {"DATA_BLOCK B {S7_Optimized_Access:='TRUE'} STRUCT a:Int; END_STRUCT", "", []string{`optimized "B" optimized access: the controller arranges the members`}},
		"each type once, and all":   {"DATA_BLOCK B" + std + "STRUCT a:T; b:Array[0..9] of T; c:Struct d:N; END_STRUCT; END_STRUCT", "", []string{`system-type "T" y TON_TIME`, `system-type "B" c.d N`}},
		"type that no source has":   {`DATA_BLOCK B` + std + `STRUCT a:"N"; END_STRUCT`, "", []string{`missing-type "B" a N`}},
		"instance of a block":       {`DATA_BLOCK B` + std + `"FB"`, "", []string{`missing-type "B" FB`}},
		"constants":                 {"DATA_BLOCK B" + std + "STRUCT a:Array[0..N] of Int; b:String[N]; END_STRUCT", "", []string{`constant "B" a Array[0..N]`, `constant "B" b String`}},
		"no members":                {"DATA_BLOCK B" + std + "STRUCT a:E; b:Struct END_STRUCT; END_STRUCT", "", []string{`no-size "E" a structure without members`, `no-size "B" b a structure without members`}},
		"empty block":               {"DATA_BLOCK B" + std + "STRUCT END_STRUCT", "", []string{`no-size "B" a structure without members`}},
		"family":                    {"DATA_BLOCK B" + std + "STRUCT a:U; b:LReal; c:LInt; END_STRUCT", project.FamilyS71200, []string{`family "B" c LInt does not exist on the S7-1200`}},
		"old family":                {"DATA_BLOCK B" + std + "STRUCT a:U; b:HW_IO; END_STRUCT", project.FamilyS7400, []string{`family "U" w WString does not exist on the S7-400`, `family "B" b HW_IO does not exist on the S7-400`}},
		"limits of an array":        {"DATA_BLOCK B" + std + "STRUCT a:Array[0..32768] of Bool; b:Array[-32769..0] of Bool; END_STRUCT", "", []string{`too-large "B" a Array[0..32768]: with standard access the limits are -32768 to 32767`, `too-large "B" b Array[-32769..0]: with standard access the limits are -32768 to 32767`}},
		"exactly 64 KiB":            {"DATA_BLOCK B" + std + "STRUCT a:Array[-32768..32767] of Byte; END_STRUCT", "", nil},
		"one bit more":              {"DATA_BLOCK B" + std + "STRUCT a:Array[-32768..32767] of Byte; b:Bool; c:Int; END_STRUCT", "", []string{`too-large "B" b ends after byte 65535`}},
		"array of more than 64 KiB": {"DATA_BLOCK B" + std + "STRUCT a:Array[-32768..32767] of Int; END_STRUCT", "", []string{`too-large "B" a an array of more than 65536 bytes`}},
		// The product of these is a small number again when an int has 32 bits.
		"2 bytes in 32 bits":         {"DATA_BLOCK B" + std + "STRUCT x:Int; a:Array[0..8191,0..16383] of DWord; END_STRUCT", "", []string{`too-large "B" a an array of more than 65536 bytes`}},
		"less than none in 32 bits":  {"DATA_BLOCK B" + std + "STRUCT x:Int; a:Array[0..4095,0..16383] of DWord; END_STRUCT", "", []string{`too-large "B" a an array of more than 65536 bytes`}},
		"LWord in 32 bits":           {"DATA_BLOCK B" + std + "STRUCT x:Int; a:Array[0..16383,0..8191] of LWord; END_STRUCT", "", []string{`too-large "B" a an array of more than 65536 bytes`}},
		"structures in 32 bits":      {"DATA_BLOCK B" + std + "STRUCT x:Int; a:Array[0..511,0..511] of Struct b:Array[0..511] of DWord; END_STRUCT; END_STRUCT", "", []string{`too-large "B" a an array of more than 65536 bytes`}},
		"exactly 64 KiB of rows":     {"DATA_BLOCK B" + std + "STRUCT a:Array[0..255,0..63] of DWord; END_STRUCT", "", nil},
		"a structure in a type":      {"DATA_BLOCK B" + std + "STRUCT a:V; b:Array[0..1] of V; c:W; END_STRUCT", "", []string{`system-type "V" s.y N`, `system-type "W" v.y N`}},
		"arrays of arrays, too many": {"DATA_BLOCK B" + std + "STRUCT a:Array[0..511,0..511,0..511] of String; END_STRUCT", "", []string{`too-large "B" a an array of more than 65536 bytes`}},
	} {
		p := read(t, text(types+c.src+" END_DATA_BLOCK"))
		_, l := place(t, p, "B", &project.Manifest{Family: c.family})
		var got []string
		for _, n := range l.Notes {
			got = append(got, strings.Join(strings.Fields(fmt.Sprintf("%s %q %s %s", n.Reason, n.In, n.Member, n.Text)), " "))
			if n.Pos.Source != "a.db" || n.Pos.Line < 1 {
				t.Errorf("%s: position %s", name, n.Pos)
			}
		}
		state := project.StateComputed
		if c.want != nil {
			state = project.StateDeclared
		}
		if l.State != state || !slices.Equal(got, c.want) {
			t.Errorf("%s: %s, %q, want %q", name, l.State, got, c.want)
		}
		for path := range l.Required() {
			if l.State == project.StateDeclared {
				t.Errorf("%s: requires %s", name, path)
			}
		}
	}
}

const manifestText = `{
  "format": "s7-manifest/1",
  "source": "read off the editor",
  "family": "S7-1500",
  "blocks": {
    "motor": {"number": 12, "size": 23, "offsets": {
      "Speed": "0.0",
      "Axis": "4.0", "Axis[1].Ready": "4.0", "Axis[1].Pos": "6.0", "AXIS[2]": "10.0",
      "\"a b\"": "16.0", "Grid[1,1]": "19.0", "Grid": "18.0",
      "s": "20.0", "s.in": "20.0", "last": "22.0"
    }},
    "Other": {}
  }
}`

const motor = "DATA_BLOCK Motor" + std + `STRUCT Speed : Real; Axis : Array[1..2] of Struct Ready : Bool; Pos : Real; END_STRUCT;
"a b" : Int; Grid : Array[0..1, 0..1] of Bool; s : Struct in : Byte; END_STRUCT; last : Bool; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK Other STRUCT a : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK Opt { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK`

func manifest(t testing.TB, s string) *project.Manifest {
	t.Helper()
	m, err := project.ReadManifest(project.Input{Name: "m.json", Data: []byte(s)})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManifest(t *testing.T) {
	p := read(t, text(motor))
	l := layout(t, p, "MOTOR", nil)
	var required []string
	for path, at := range l.Required() {
		required = append(required, path+" "+at.String())
	}
	want := []string{"Speed 0.0", "Axis 4.0", "Axis[2] 10.0", "Axis[1].Ready 4.0", "Axis[1].Pos 6.0", `"a b" 16.0`, "Grid 18.0", "Grid[1,1] 19.1", "s 20.0", "s.in 20.0", "last 22.0"}
	if !slices.Equal(required, want) {
		t.Errorf("required: %q", required)
	}

	good := strings.Replace(manifestText, `"19.0"`, `"19.1"`, 1)
	m := manifest(t, "\uFEFF"+good)
	if m.Source != "read off the editor" || m.Family != project.FamilyS71500 || len(m.Blocks) != 2 || m.Blocks[0].Pos.Line != 6 || m.Blocks[0].Offsets[2].Pos.Line != 8 {
		t.Errorf("%+v", m)
	}
	verified := layout(t, p, "Motor", m)
	if verified.State != project.StateVerified || verified.Number != 12 || verified.Size != 23 || verified.Notes != nil {
		t.Errorf("%+v", verified)
	}
	if o := layout(t, p, "Other", m); o.State != project.StateDeclared || o.Number != 0 {
		t.Errorf("%+v", o)
	}

	// Without one of them the layout stays computed, and says which.
	for _, entry := range []string{`"Speed": "0.0",`, `"AXIS[2]": "10.0",`, `"s": "20.0",`, `"Grid[1,1]": "19.1",`} {
		l := layout(t, p, "Motor", manifest(t, strings.Replace(good, entry, "", 1)))
		member, _, _ := strings.Cut(strings.ToLower(entry), `":`)
		if l.State != project.StateComputed || len(l.Notes) != 1 || l.Notes[0].Reason != project.ReasonNotGiven || `"`+strings.ToLower(l.Notes[0].Member) != member {
			t.Errorf("without %s: %+v", entry, l)
		}
	}

	// A difference is an error with both numbers, whichever is right.
	for old, c := range map[string][2]string{
		`"19.1"`:        {`"19.0"`, `m.json:9: conflicting definitions: "Motor" Grid[1,1] is at 19.0 in the manifest and at 19.1 by the rules`},
		`"size": 23`:    {`"size": 24`, `m.json:6: conflicting definitions: "Motor" has 24 bytes in the manifest and 23 by the rules`},
		`"last": "22.0`: {`"last": "22.1`, `m.json:10: conflicting definitions: "Motor" last is at 22.1 in the manifest and at 22.0 by the rules`},
	} {
		_, err := p.Layout("Motor", manifest(t, strings.Replace(good, old, c[0], 1)))
		if !errors.Is(err, project.ErrConflict) || err.Error() != c[1] {
			t.Errorf("%s: %v", c[0], err)
		}
	}

	// TIA Portal shows offsets for standard access only, so they say what the source does not.
	o := layout(t, p, "Other", manifest(t, strings.Replace(good, `"Other": {}`, `"Other": {"offsets": {"a": "0.0"}}`, 1)))
	if o.State != project.StateVerified {
		t.Errorf("%+v", o)
	}
}

func TestManifestDoesNotFit(t *testing.T) {
	p := read(t, text(motor))
	for block, want := range map[string]string{
		`"Moter": {}`:                                        `no data block "Moter" in the project`,
		`"Motor": {"offsets": {"Sped": "0.0"}}`:              `"Motor" has no Sped`,
		`"Motor": {"offsets": {"Axis[3]": "0.0"}}`:           `"Motor" has no Axis[3]`,
		`"Motor": {"offsets": {"Axis.Pos": "0.0"}}`:          `"Motor" has no Axis.Pos`,
		`"Motor": {"offsets": {"a b": "0.0"}}`:               `"a b" is not the path of a member`,
		`"Motor": {"offsets": {"": "0.0"}}`:                  `"" is not the path of a member`,
		`"Motor": {"offsets": {"s": "0.0", "\"s\"": "0.0"}}`: `s is there twice`,
		`"Motor": {"number": 1}, "Other": {"number": 1}`:     `"Motor" and "Other" have the number 1`,
		`"Opt": {"size": 2}`:                                 `"Opt" has optimized access`,
		`"Opt": {"offsets": {"a": "0.0"}}`:                   `"Opt" has optimized access`,
	} {
		m := manifest(t, `{"format": "s7-manifest/1", "source": "x", "family": "S7-1500", "blocks": {`+block+`}}`)
		name := "Motor"
		if strings.Contains(block, "Opt") {
			name = "Opt"
		}
		if _, err := p.Layout(name, m); !errors.Is(err, project.ErrManifest) || !strings.HasPrefix(err.Error(), "m.json:1: manifest: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", block, err)
		}
	}
	if _, err := p.Layout("Motor", &project.Manifest{Blocks: []project.ManifestBlock{{Name: "Motor"}, {Name: "motor"}}}); !errors.Is(err, project.ErrManifest) {
		t.Errorf("a block twice: %v", err)
	}
	if _, err := p.Layout("Nothing", nil); err == nil {
		t.Error("a layout of a block that is not there")
	}
	// A block whose offsets cannot be computed: what is given is still checked for its names.
	q := read(t, text("DATA_BLOCK B"+std+"STRUCT a : TON_TIME; END_STRUCT; END_DATA_BLOCK"))
	if _, err := q.Layout("B", &project.Manifest{Blocks: []project.ManifestBlock{{Name: "B", Offsets: []project.GivenOffset{{Path: "b"}}}}}); !errors.Is(err, project.ErrManifest) {
		t.Errorf("%v", err)
	}
	if l := layout(t, q, "B", &project.Manifest{Blocks: []project.ManifestBlock{{Name: "B", Offsets: []project.GivenOffset{{Path: "a"}}}}}); l.State != project.StateDeclared {
		t.Errorf("%+v", l)
	}
}

// badManifests are refused, at the line that is given.
var badManifests = map[string]int{
	"": 1, "[]": 1, "{": 1, "\n\n5": 3, "\xff": 1, "{} {}": 1, "{}": 1, "{5: 5}": 1,
	"{\n\"formats\": \"\"}": 2,
	"{\"format\": 5}":       1,
	"{\"format\": \"s7-manifest/2\", \"source\": \"x\", \"family\": \"S7-300\"}":   1,
	"{\"format\": \"s7-manifest/1\", \"source\": \" \", \"family\": \"S7-300\"}":   1,
	"{\"format\": \"s7-manifest/1\", \"source\": \"x\"}":                           1,
	"{\"format\": \"s7-manifest/1\", \"source\": \"x\", \"family\": \"S7-300\"} 5": 1,
	"{\"format\": \"\", \"format\": \"\"}":                                         1,
	"{\"family\":\n\"S7-200\"}":                                                    2,
	"{\"family\": \"\"}":                                                           1,
	"{\"source\": ":                                                                1,
	"{\"blocks\": 5}":                                                              1,
	"{\"blocks\": {\"a\": {\"numbers\": 5}}}":                                      1,
	"{\"blocks\": {\"a\": {}, \n\"A\": {}}}":                                       2,
	"{\"blocks\": {\"a\": {\"number\": 0}}}":                                       1,
	"{\"blocks\": {\"a\": {\"number\": 65536}}}":                                   1,
	"{\"blocks\": {\"a\": {\"number\": 1.5}}}":                                     1,
	"{\"blocks\": {\"a\": {\"number\": \"5\"}}}":                                   1,
	"{\"blocks\": {\"a\": {\"number\": ":                                           1,
	"{\"blocks\": {\"a\": {\"size\": 65537}}}":                                     1,
	"{\"blocks\": {\"a\": {\"offsets\": {\"b\": 5}}}}":                             1,
	"{\"blocks\": {\"a\": {\"offsets\": {\"b\": \"5\"}}}}":                         1,
	"{\"blocks\": {\"a\": {\"offsets\": {\"b\": \"5.0\", \"B\": \"5.0\"}}}}":       1,
	"{\"blocks\": {\"a\": {\"offsets\": {\"b\"":                                    1,
}

func TestBadManifests(t *testing.T) {
	for s, line := range badManifests {
		m, err := project.ReadManifest(project.Input{Name: "m.json", Data: []byte(s)})
		var e *project.Error
		if m != nil || !errors.Is(err, project.ErrManifest) || !errors.As(err, &e) || e.Pos != (project.Position{Source: "m.json", Line: line}) {
			t.Errorf("%q: %v", s, err)
		}
	}
	if _, err := project.ReadManifest(project.Input{Data: make([]byte, project.MaxBytes+1)}); !errors.Is(err, project.ErrLimit) {
		t.Errorf("too long: %v", err)
	}
	var many strings.Builder
	many.WriteString(`{"blocks": {`)
	for i := range project.MaxParts {
		fmt.Fprintf(&many, "\"%d\":{},", i)
	}
	if _, err := project.ReadManifest(project.Input{Data: []byte(many.String())}); !errors.Is(err, project.ErrLimit) {
		t.Errorf("too many: %v", err)
	}
}

func TestParseOffset(t *testing.T) {
	for s, want := range map[string]project.Offset{"0.0": 0, "4.1": 33, "65535.7": 524287} {
		if o, err := project.ParseOffset(s); err != nil || o != want || o.String() != s {
			t.Errorf("%s: %s, %v", s, o, err)
		}
	}
	for _, s := range []string{"", ".", "4", "4.", ".1", "4.8", "65536.0", "-1.0", "+1.0", "4.1.0", " 4.1", "4,1", "000004.1", "4.01"} {
		if o, err := project.ParseOffset(s); err == nil {
			t.Errorf("%q: %s", s, o)
		}
	}
}

// The digest follows the mapping and nothing else.
func TestDigest(t *testing.T) {
	const types = "TYPE T STRUCT x:Int; y:Bool; END_STRUCT END_TYPE "
	digest := func(src string, number int) string {
		m := &project.Manifest{Blocks: []project.ManifestBlock{{Name: "B", Number: number}}}
		d := layout(t, read(t, text(types+src+" END_DATA_BLOCK")), "B", m).Digest
		if len(d) != 64 {
			t.Fatalf("%s: digest %q", src, d)
		}
		return d
	}
	one := digest("DATA_BLOCK B"+std+"STRUCT a:T; b:Array[0..1] of String[4]; END_STRUCT", 1)
	for _, same := range []string{
		"DATA_BLOCK B" + std + "STRUCT a:Struct x:Int; y:Bool; END_STRUCT; b:Array[0..1] of String[4]; END_STRUCT",
		"// moved\nDATA_BLOCK B" + std + "VAR RETAIN a:T; END_VAR VAR b:Array[0..1] of String[4] := x; // y\n END_VAR BEGIN a.x := 5;",
	} {
		if digest(same, 1) != one {
			t.Errorf("another digest for the same mapping: %s", same)
		}
	}
	seen := map[string]string{one: "the first"}
	for i, other := range []string{
		"DATA_BLOCK B" + std + "STRUCT a:T; b:Array[0..1] of String[4]; END_STRUCT",
		"DATA_BLOCK b" + std + "STRUCT a:T; b:Array[0..1] of String[4]; END_STRUCT",
		"DATA_BLOCK B" + std + "STRUCT a:T; c:Array[0..1] of String[4]; END_STRUCT",
		"DATA_BLOCK B" + std + "STRUCT a:T; b:Array[1..2] of String[4]; END_STRUCT",
		"DATA_BLOCK B" + std + "STRUCT a:T; b:Array[0..1] of String[3]; END_STRUCT",
		"DATA_BLOCK B" + std + "STRUCT a:T; b:Array[0..1] of WString[1]; END_STRUCT",
		"DATA_BLOCK B" + std + "STRUCT b:Array[0..1] of String[4]; a:T; END_STRUCT",
		"DATA_BLOCK B" + std + "STRUCT a:Struct x:Word; y:Bool; END_STRUCT; b:Array[0..1] of String[4]; END_STRUCT",
		"DATA_BLOCK B" + std + "T",
		"DATA_BLOCK B" + std + "Array[0..1] of T",
	} {
		number := 1
		if i == 0 {
			number = 2 // the first differs in its number only
		}
		d := digest(other, number)
		if s, ok := seen[d]; ok {
			t.Errorf("one digest for %s and %s", other, s)
		}
		seen[d] = other
	}
}

func TestCanonical(t *testing.T) {
	a := project.Input{Name: "a.db", Data: []byte("DATA_BLOCK Z STRUCT m:Int; a:\"<T>\"; END_STRUCT; END_DATA_BLOCK DATA_BLOCK A IEC_TIMER END_DATA_BLOCK")}
	b := project.Input{Name: "b.udt", Data: []byte("TYPE \"<T>\" STRUCT x:Int := 5; END_STRUCT; END_TYPE")}
	one, err := read(t, a, b).Canonical()
	if err != nil {
		t.Fatal(err)
	}
	two, _ := read(t, b, a).Canonical()
	if string(one) != string(two) {
		t.Errorf("the order of the sources is in the result:\n%s\n%s", one, two)
	}
	s := string(one)
	if strings.Contains(s, `"pos"`) || !strings.Contains(s, `"name": "<T>"`) || strings.Index(s, `"name": "A"`) > strings.Index(s, `"name": "Z"`) ||
		strings.Index(s, `"name": "m"`) > strings.Index(s, `"name": "a"`) || strings.Index(s, `"blocks"`) > strings.Index(s, `"issues"`) {
		t.Error(s)
	}
	b.Data = append([]byte("// a line more\n\n"), b.Data...)
	three, _ := read(t, a, b).Canonical()
	var differ []string
	was, is := strings.Split(s, "\n"), strings.Split(string(three), "\n")
	for i := range is {
		if len(was) != len(is) || was[i] != is[i] {
			differ = append(differ, strings.TrimSpace(is[i]))
		}
	}
	if len(differ) != 2 { // the digest and the size of the source
		t.Errorf("a line more changes %q", differ)
	}
}

// Structures without members have no values: a walk over a hundred million of
// them ends at once.
func TestVariablesOfNothing(t *testing.T) {
	p := read(t, text(`TYPE T STRUCT a : Array[1..100000000] of Struct b : Array[1..100000000] of Struct END_STRUCT; END_STRUCT; END_STRUCT; END_TYPE
DATA_BLOCK B STRUCT t : Array[1..100000000] of T; n : Int; e : T; END_STRUCT; END_DATA_BLOCK`))
	vs := slices.Collect(p.Variables(p.Block("B")))
	if len(vs) != 1 || vs[0].Path != "n" {
		t.Errorf("%+v", vs)
	}
}

func TestLayoutIsReadByMany(t *testing.T) {
	l := layout(t, read(t, text(motor)), "Motor", nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			n := 0
			for range l.Variables() {
				n++
			}
			for range l.Required() {
				n++
			}
			if n != 12+11 {
				t.Errorf("%d", n)
			}
		})
	}
	wg.Wait()
	for range l.Variables() {
		break
	}
	for i := range 11 {
		n := 0
		for range l.Required() {
			if n++; n > i {
				break
			}
		}
	}
}

// Layouts gives what Layout gives, for all data blocks or for those that are named, also
// when they share types with a reason why there is no place.
func TestLayouts(t *testing.T) {
	p := read(t, text(motor+`
TYPE T STRUCT x : Int; y : Struct z : N; END_STRUCT; END_STRUCT END_TYPE
DATA_BLOCK C`+std+`STRUCT a : T; b : N; c : T; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK D`+std+`T; END_DATA_BLOCK
DATA_BLOCK E`+std+`Array[0..1] of T; END_DATA_BLOCK
TYPE U STRUCT x : Int; y : Array[0..1] of Bool; END_STRUCT END_TYPE
DATA_BLOCK F`+std+`STRUCT a : Bool; b : U; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK G`+std+`U; END_DATA_BLOCK`))
	m := manifest(t, manifestText)
	m.Blocks = slices.DeleteFunc(m.Blocks, func(b project.ManifestBlock) bool { return b.Name != "motor" })
	m.Blocks[0].Offsets = m.Blocks[0].Offsets[:2]
	show := func(l *project.Layout) string {
		s := fmt.Sprintf("%s %d %s %d %s %v", l.Block, l.Number, l.State, l.Size, l.Digest, l.Notes)
		for v := range l.Variables() {
			s += fmt.Sprint(" ", v.Path, v.Offset)
		}
		return s
	}
	var all, some []string
	for l, err := range p.Layouts(m) {
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, show(l))
	}
	var want []string
	for i := range p.Blocks {
		l, err := p.Layout(p.Blocks[i].Name, m)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, show(l))
	}
	if len(all) != 8 || !slices.Equal(all, want) {
		t.Errorf("%q\nwant\n%q", all, want)
	}
	for l, err := range p.Layouts(m, "g", "C") {
		if err != nil {
			t.Fatal(err)
		}
		some = append(some, show(l))
	}
	if !slices.Equal(some, []string{want[7], want[3]}) {
		t.Errorf("%q", some)
	}
	n := 0
	for l, err := range p.Layouts(m, "C", "X", "D") {
		if n++; l != nil || err == nil || !strings.Contains(err.Error(), `"X"`) {
			t.Errorf("%+v, %v", l, err)
		}
	}
	m.Blocks[0].Size = 2 // of Motor, the first one
	for l, err := range p.Layouts(m) {
		if n++; l != nil || !errors.Is(err, project.ErrConflict) {
			t.Errorf("%+v, %v", l, err)
		}
	}
	if n != 2 {
		t.Errorf("%d errors", n)
	}
	for l, err := range p.Layouts(nil) {
		if l == nil || err != nil {
			t.Errorf("%+v, %v", l, err)
		}
		break
	}
}

// The time for all layouts of a project grows with the project, and not with the square of
// it. That shows in what is allocated. One data block shares a type with many members, one of
// which has no place, with all others.
func TestLayoutsBudget(t *testing.T) {
	measure := func(blocks int) uint64 {
		var src strings.Builder
		src.WriteString("TYPE T STRUCT x : N; ")
		for i := range 2000 {
			fmt.Fprintf(&src, "m%d : Int; ", i)
		}
		src.WriteString("END_STRUCT END_TYPE\n")
		m := &project.Manifest{Family: project.FamilyS71500}
		for i := range blocks {
			name := fmt.Sprintf("B%d", i)
			fmt.Fprintf(&src, "DATA_BLOCK %s%sSTRUCT a : Int; %s END_STRUCT; END_DATA_BLOCK\n", name, std, []string{"", "t : T;"}[i%2])
			m.Blocks = append(m.Blocks, project.ManifestBlock{Name: name, Number: i + 1})
		}
		p := read(t, text(src.String()))
		return allocated(func() {
			for _, err := range p.Layouts(m) {
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	few, many := measure(500), measure(2000)
	if many > 6*few {
		t.Errorf("%d bytes for 500 data blocks and %d for 2,000", few, many)
	}
}

// The notes of a data block have a path each, and together they are bounded.
func TestNotesLimit(t *testing.T) {
	name := strings.Repeat("N", project.MaxName)
	for members, want := range map[int]error{10: nil, project.MaxBytes / (30 * project.MaxName): project.ErrLimit} {
		var src strings.Builder
		src.WriteString("DATA_BLOCK B" + std + "STRUCT " + strings.Repeat(name+" : Struct ", 30))
		for i := range members {
			fmt.Fprintf(&src, "m%d : LWord; ", i)
		}
		src.WriteString(strings.Repeat("END_STRUCT; ", 30) + "END_STRUCT; END_DATA_BLOCK")
		l, err := read(t, text(src.String())).Layout("B", &project.Manifest{Family: project.FamilyS7300})
		if !errors.Is(err, want) || (l == nil) != (want != nil) || l != nil && len(l.Notes) != members {
			t.Errorf("%d members: %v", members, err)
		}
	}
}

// allocated returns how many bytes a function allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Values does not write the path of a value that nobody asks for, and gives the path that
// Variables has. A start value costs nothing for the values that it is not for.
func TestValues(t *testing.T) {
	name := strings.Repeat("N", 1000)
	const depth = 25
	src := "DATA_BLOCK B" + std + "STRUCT x : Int; " + strings.Repeat(name+" : Struct ", depth) + "b : Array[0..3,0..4999] of Bool; c : Int := 2; " +
		strings.Repeat("END_STRUCT; ", depth) + "END_STRUCT; BEGIN x := 1; END_DATA_BLOCK"
	p := read(t, text(src))
	l := layout(t, p, "B", nil)
	n, within := 0, strings.Repeat(name+".", depth)
	bytes := allocated(func() {
		for v, path := range l.Values() {
			if n++; v.Path != "" || v.Size == 0 {
				t.Errorf("%+v", v)
			}
			var want, start string
			switch n {
			case 1:
				want, start = "x", "1"
			case 5003:
				want = within + "b[1,1]"
			case 20002:
				want, start = within+"c", "2"
			default:
				continue
			}
			first, again := path(), path()
			if first != want || again != want || v.Start != start {
				t.Errorf("%d: %s, then %s := %q", n, first, again, v.Start)
			}
		}
	})
	if n != 20002 {
		t.Errorf("%d values", n)
	}
	if bytes > 1<<20 { // all paths have 500 MB
		t.Errorf("%d bytes allocated", bytes)
	}
	for range l.Values() {
		break
	}
	i := 0
	l = layout(t, read(t, text(motor)), "Motor", nil)
	vs := slices.Collect(l.Variables())
	for v, path := range l.Values() {
		if v.Path = path(); !reflect.DeepEqual(v, vs[i]) {
			t.Errorf("%+v, want %+v", v, vs[i])
		}
		i++
	}
}

func FuzzLayout(f *testing.F) {
	f.Add([]byte(motor), []byte(manifestText))
	f.Add([]byte(everything), []byte(`{"format": "s7-manifest/1", "source": "x", "family": "S7-300", "blocks": {"Everything": {"number": 5}}}`))
	f.Add(input(f, truthDir, "sources/40_arrays.db").Data, []byte("{}"))
	for s := range badManifests {
		f.Add([]byte(motor), []byte(s))
	}
	f.Fuzz(func(t *testing.T, source, given []byte) {
		m, err := project.ReadManifest(project.Input{Name: "m", Data: given})
		if err != nil {
			var e *project.Error
			if m != nil || !errors.As(err, &e) || e.Pos.Line < 1 {
				t.Fatalf("manifest %v, error %v", m, err)
			}
		}
		p, err := project.Read(project.Input{Name: "s", Data: source})
		if err != nil {
			return
		}
		for i := range p.Blocks {
			l, err := p.Layout(p.Blocks[i].Name, m)
			if err != nil {
				continue
			}
			checkLayout(t, p, l)
		}
	})
}

// checkLayout checks what holds for every layout: the values lie in the block, one
// after the other, and a manifest of its own offsets verifies it.
func checkLayout(t *testing.T, p *project.Project, l *project.Layout) {
	t.Helper()
	if _, err := json.Marshal(l); err != nil {
		t.Fatal(err)
	}
	if l.State == project.StateDeclared {
		if len(l.Notes) == 0 || l.Size != 0 || l.Digest != "" {
			t.Fatalf("%+v", l)
		}
		return
	}
	end, n := project.Offset(0), 0
	for v := range l.Variables() {
		bits := project.Offset(v.Size * 8)
		if v.Type.Name == "Bool" {
			bits = 1
		} else if v.Offset.Bit() != 0 {
			t.Fatalf("%s at %s", v.Path, v.Offset)
		}
		if v.Size == 0 || v.Offset < end || v.Size > 1 && v.Offset.Byte()%2 != 0 {
			t.Fatalf("%s, %d bytes, at %s, after %s", v.Path, v.Size, v.Offset, end)
		}
		end = v.Offset + bits
		if n++; n > 2000 {
			break
		}
	}
	if end > project.Offset(l.Size*8) || l.Size > project.MaxBlockBytes {
		t.Fatalf("a value ends at %s in a block of %d bytes", end, l.Size)
	}
	b := project.ManifestBlock{Name: l.Block, Size: l.Size}
	for path, at := range l.Required() {
		b.Offsets = append(b.Offsets, project.GivenOffset{Path: path, Offset: at})
		if len(b.Offsets) > 500 {
			return
		}
	}
	again, err := p.Layout(l.Block, &project.Manifest{Blocks: []project.ManifestBlock{b}})
	if err != nil || len(b.Offsets) > 0 && again.State != project.StateVerified {
		t.Fatalf("own offsets: %+v, %v", again, err)
	}
}
