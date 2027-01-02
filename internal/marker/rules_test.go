// SPDX-License-Identifier: MIT

package marker_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/project"
)

const plant = `TYPE T { ExternalVisible := 'True' } STRUCT
	a : Int; b { ExternalWritable := 'False' } : Int; "c.d" : Array[0..1, -1..1] of Real;
END_STRUCT END_TYPE
TYPE U { UserReadOnly := 'True' } STRUCT a : Int; END_STRUCT END_TYPE
DATA_BLOCK "My block" { S7_Optimized_Access := 'FALSE'; ProgrammingLanguage := 'DB' } STRUCT
	t : Array[1..2] of T; u : U; s : Struct x : LReal; END_STRUCT; text : String[8]; id : HW_IO; d : DTL;
	BindingMarker : Array[0..4] of DWord; layoutmarker : Int;
END_STRUCT; END_DATA_BLOCK`

// read returns a project without the issues of its text: a source file cannot have the
// language of a data block, and these tests are not about that.
func read(t *testing.T, text string) *project.Project {
	t.Helper()
	p, err := project.Read(project.Input{Name: "test.db", Data: []byte(text)})
	if err != nil {
		t.Fatal(err)
	}
	p.Issues = nil
	return p
}

func TestFollow(t *testing.T) {
	p := read(t, plant)
	ways := marker.NewWays(p)
	for name, want := range map[string]string{
		`"my BLOCK".t[2].A`:           `"My block".t[2].a Int`,
		`"My block".T[1]."C.D"[1][0]`: `"My block".t[1]."c.d"[1,0] Real`,
		`"My block".s.x`:              `"My block".s.x LReal`,
		"":                            "this is not the name",
		"[1].a":                       "this is not the name",
		"My block.s.x":                `"My block".s.x LReal`, "My.s.x": "no such data block",
		`"My block"`:                  "a whole data block",
		`"My block".t[2].b`:           `"My block".t[2].b: it has ExternalWritable := False`,
		`"My block".u.a`:              "its type U: it has UserReadOnly := True",
		`"My block".t[3].a`:           "3 is not in 1..2",
		`"My block".t[0].a`:           "0 is not in 1..2",
		`"My block".t.a`:              "without the index",
		`"My block".s[1]`:             "no array",
		`"My block".t`:                "an array",
		`"My block".s`:                "a structure",
		`"My block".text`:             "values of type String[8]",
		`"My block".id`:               "values of type HW_IO",
		`"My block".d`:                "values of type DTL",
		`"My block".y`:                "there is no member y",
		`"My block".BindingMarker[0]`: "it is the marker",
		`"My block".layoutmarker`:     "it is the marker",
	} {
		b, steps, why := marker.Find(p, name)
		var way marker.Way
		if why == "" {
			way, why = ways.Follow(b, &project.Type{Kind: project.KindStruct, Members: b.Members}, steps)
		}
		if why == "" {
			why = way.Name + " " + way.Text()
			if !way.Type.Writable() || len(way.Parts) != len(steps) {
				t.Errorf("%s: %+v", name, way)
			}
		}
		if !strings.Contains(why, want) {
			t.Errorf("%s: %q, want %q", name, why, want)
		}
	}
	// Only a direct member is a marker, and a structure can have no members.
	p = read(t, "DATA_BLOCK B STRUCT s : Struct LayoutMarker : DWord; bindingmarker : DWord; END_STRUCT; e : Struct END_STRUCT; END_STRUCT; END_DATA_BLOCK")
	ways = marker.NewWays(p)
	for name, want := range map[string]string{"B.s.LayoutMarker": "", "B.s.BindingMarker": "", "B.e.x": "there is no member x"} {
		b, steps, _ := marker.Find(p, name)
		if _, why := ways.Follow(b, &project.Type{Kind: project.KindStruct, Members: b.Members}, steps); why != want {
			t.Errorf("%s: %q", name, why)
		}
	}
}

func TestSplit(t *testing.T) {
	for name, want := range map[string]int{
		"a": 1, `"a.b"`: 1, "a.b": 2, "a[1]": 2, "a[1,2]": 3, "a[1][2].b": 4, `"a"."b"`: 2, "a[ -1 ]": 2,
		"": -1, ".": -1, "a.": -1, ".a": -1, "a..b": -1, `"a`: -1, `""`: -1, `a""`: -1, "[1]": -1, "a[1": -1, "a]": 1, "a[]": -1, "a[x]": -1, "a[1]b": -1, "a[1,]": -1, "a[2147483648]": -1,
	} {
		steps, ok := marker.Split(name)
		if ok != (want >= 0) || ok && len(steps) != want {
			t.Errorf("%q: %d steps, %v, want %d", name, len(steps), ok, want)
		}
	}
}

func TestRefuses(t *testing.T) {
	block := func(attributes, members string) *project.Project {
		return read(t, `TYPE nvt : Int ( A := 1 ); END_TYPE TYPE T STRUCT a : "nvt"; END_STRUCT END_TYPE DATA_BLOCK B { S7_Optimized_Access := 'TRUE'`+attributes+` } `+members+` END_DATA_BLOCK`)
	}
	const db, members = "; ProgrammingLanguage := 'DB'", "STRUCT t : Array[0..1] of Struct u : T; END_STRUCT; v : T; END_STRUCT;"
	issue := func(in string, reason project.Reason) []project.Issue {
		return []project.Issue{{In: in, Reason: reason, Text: "x"}}
	}
	for name, test := range map[string]struct {
		p      *project.Project
		issues []project.Issue
		want   string
	}{
		"nothing":               {block(db, members), nil, ""},
		"no language":           {block("", members), nil, "nothing says"},
		"a safety block":        {block("; ProgrammingLanguage := 'F_DB'", members), nil, "F_DB"},
		"restricted":            {block(db+"; IsWriteProtectedInAS := 'true'", members), nil, "IsWriteProtectedInAS"},
		"a keyword":             {block(db+" } READ_ONLY { S7_Optimized_Access := 'TRUE'", members), nil, "it is READ_ONLY"},
		"in the block":          {block(db, members), issue("b", project.ReasonStart), "not understood"},
		"in a type":             {block(db, members), issue("t", project.ReasonStart), "not understood"},
		"in a type with a name": {block(db, members), issue("NVT", project.ReasonStart), "not understood"},
		"in the file":           {block(db, members), issue("", project.ReasonAttribute), "not understood"},
		"left out":              {block(db, members), issue("", project.ReasonLeftOut), ""},
		"somewhere else":        {block(db, members), issue("X", project.ReasonAttribute), ""},
		"in the type of it":     {block(db, `"T"`), issue("T", project.ReasonStart), "not understood"},
	} {
		base := marker.NewPolicy(test.p).Of(test.p.Block("B"))
		test.p.Issues = test.issues
		if why := marker.Refuses(test.p, test.p.Block("B")); (why == "") != (test.want == "") || !strings.Contains(why, test.want) {
			t.Errorf("%s: %q, want %q", name, why, test.want)
		}
		// What is not understood is in the digest too.
		if changed := marker.NewPolicy(test.p).Of(test.p.Block("B")) != base; changed != (test.want == "not understood") {
			t.Errorf("%s: another digest: %v", name, changed)
		}
	}
}

// Every restriction is in the digest of the policy, with the place that it is at.
func TestPolicy(t *testing.T) {
	seen := map[string]string{}
	for _, text := range []string{
		"STRUCT a : Int; b : Int; t : T; END_STRUCT;", "STRUCT a { ExternalWritable := 'False' } : Int; b : Int; t : T; END_STRUCT;", "STRUCT a : Int; b { ExternalWritable := 'False' } : Int; t : T; END_STRUCT;",
		"STRUCT a : Int; b { ExternalVisible := 'False' } : Int; t : T; END_STRUCT;", "STRUCT a : Int; b : Int; t : U; END_STRUCT;", "STRUCT a : Int; b : Int; t : V; END_STRUCT;",
		"STRUCT a : Int; b : Int; t : Struct x { ExternalWritable := 'False' } : Int; END_STRUCT; END_STRUCT;", `"U"`,
	} {
		p := read(t, "TYPE T STRUCT x : Int; END_STRUCT END_TYPE TYPE U { UserReadOnly := 'True' } STRUCT x : Int; END_STRUCT END_TYPE TYPE V STRUCT x : Array[0..1] of U; y : U; END_STRUCT END_TYPE DATA_BLOCK B { S7_Optimized_Access := 'TRUE' } "+text+" END_DATA_BLOCK")
		digest := marker.NewPolicy(p).Of(p.Block("B"))
		if other := seen[digest]; other != "" || len(digest) != 64 {
			t.Errorf("%s\nhas the digest %s of\n%s", text, digest, other)
		}
		seen[digest] = text
	}
}

// The types that no export in XML has: a second program has worked this out as well, see
// permit/testdata/reference.py.
func TestNames(t *testing.T) {
	b, err := os.ReadFile("../../permit/testdata/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var want struct{ Others string }
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	p := read(t, `TYPE nvtMode : USInt ( A := 1 ); END_TYPE DATA_BLOCK "Other" { S7_Optimized_Access := 'FALSE' } STRUCT Mode : "nvtMode"; Timer : IEC_TIMER; Modes : Array[1..3] of "nvtMode"; END_STRUCT; END_DATA_BLOCK`)
	p.Block("Other").Number = 7
	if got := marker.NewNames(p).Of(p.Block("Other")); got != want.Others {
		t.Errorf("%s, want %s", got, want.Others)
	}
}

// No two descriptions have one text: a name cannot take the place of what follows it.
func TestNamesAreCounted(t *testing.T) {
	digest := func(name, members string) string {
		p := read(t, "DATA_BLOCK "+name+" { S7_Optimized_Access := 'TRUE' } STRUCT "+members+" END_STRUCT; END_DATA_BLOCK")
		return marker.NewNames(p).Of(&p.Blocks[0])
	}
	seen := map[string]string{}
	for _, test := range [][2]string{
		{`"B"`, `a : Int; b : Int;`}, {`"B"`, `"a 0 elementary 3:Int" : Int;`}, {`"B 0"`, `a : Int; b : Int;`}, {`"B"`, `"a : Int; b" : Int;`},
		{`"B"`, `a : Struct b : Int; END_STRUCT;`}, {`"B"`, `a : Struct END_STRUCT; b : Int;`}, {`"B"`, `a : String; b : Int;`}, {`"B"`, `a : WString[254]; b : Int;`},
		{`"B"`, `a : Array[0..1] of Int; b : Int;`}, {`"B"`, `a : Int; b : Array[0..1] of Int;`}, {`"B"`, `a : Array[0..1, 2..3] of Int; b : Int;`}, {`"B"`, `a : Array[0..1] of Int; "2..3" : Int;`},
	} {
		d := digest(test[0], test[1])
		if other := seen[d]; other != "" {
			t.Errorf("%s has the digest of %s", test, other)
		}
		seen[d] = strings.Join(test[:], " ")
	}
	if digest("B", "a : String; ") != digest(`"B"`, `"a" : String[254];`) {
		t.Error("the default length, in words, is another digest")
	}
	if marker.Counted("é:1") != "4:é:1" {
		t.Error(marker.Counted("é:1"))
	}
}

// The member for the marker has one name and one type. A type with a name of its own for the
// same values is another one.
func TestFindBinding(t *testing.T) {
	for members, want := range map[string]bool{
		"a : Int; BindingMarker : Array[0..4] of DWord; b : Int;": true, "BindingMarker : Array[0..4] of DWord;": true,
		`BindingMarker : Array[0..4] of "nvt";`: false, "BindingMarker : Array[0..4] of UDInt;": false, "BindingMarker : Array[0..3] of DWord;": false, "BindingMarker : DWord;": false,
		"Bindingmarker : Array[0..4] of DWord;": false, "LayoutMarker : Array[0..4] of DWord;": false, "s : Struct BindingMarker : Array[0..4] of DWord; END_STRUCT;": false,
	} {
		p := read(t, "TYPE nvt : DWord ( A := 1 ); END_TYPE DATA_BLOCK B { S7_Optimized_Access := 'TRUE' } STRUCT "+members+" END_STRUCT; END_DATA_BLOCK")
		if m := marker.FindBinding(p.Block("B")); (m != nil) != want || m != nil && m.Name != marker.BindingName {
			t.Errorf("%s: %v", members, m)
		}
	}
}

func TestBinding(t *testing.T) {
	// printf 's7plus-marker/1\n%s\n%s' bb33…9917 0712…1abc | shasum -a 256 | cut -c1-32
	want := [marker.Words]uint32{0x53375001, 0xc1f8e05d, 0x6f0d177c, 0x2a37fbac, 0x144710d2}
	got := marker.Binding(digest, policy)
	if got != want {
		t.Errorf("%s, want %s", marker.Text(got), marker.Text(want))
	}
	if classic := marker.Of(digest, policy); slices.Equal(classic[1:], got[1:]) || classic[0]>>8 == got[0]>>8 {
		t.Error("the marker of ADR 0004 for the same digests")
	}
}

func TestEntered(t *testing.T) {
	want := [marker.Words]uint32{0x53375001, 1, 0xFFFFFFFF, 10, 0}
	good := []string{"16#5337_5001", "1", "dw#16#ffffffff", "DWORD#10", "0"}
	if !marker.Entered(good, want) {
		t.Error("refused")
	}
	for i := range good {
		for _, bad := range []string{"", "x", "2", "16#1_0000_0000", "-1", "2#1", "16#"} {
			words := slices.Clone(good)
			words[i] = bad
			if marker.Entered(words, want) {
				t.Errorf("%d is %q", i, bad)
			}
		}
	}
	if marker.Entered(good[:4], want) || marker.Entered(append(good, "0"), want) || marker.Entered(nil, want) {
		t.Error("another number of words")
	}
	if s := marker.Text(want); s != "16#53375001, 16#00000001, 16#FFFFFFFF, 16#0000000A, 16#00000000" {
		t.Error(s)
	}
}

func TestQuoted(t *testing.T) {
	for name, want := range map[string]string{"Motor data": "Motor data", "": `""`, "a\nb": `"a\nb"`, strings.Repeat("é", 200): strings.Repeat("é", 100) + "…"} {
		if got := marker.Quoted(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{"a_1": "a_1", "1a": `"1a"`, "a b": `"a b"`, "Größe": "Größe"} {
		if got := marker.PathName(name); got != want {
			t.Errorf("%q: %s, want %s", name, got, want)
		}
	}
}
