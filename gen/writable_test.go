// SPDX-License-Identifier: MIT

package gen_test

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/project"
)

// driveWritable are the values of the sample that its kept code writes.
var driveWritable = []string{
	"Drive.Setpoint", "Drive.Ramp", "Drive.Enable", "Drive.Reset", "Drive.Hold",
	"Drive.Axis[2].Target", `Drive.Axis[1]."Max. speed"`, "Drive.Axis[2].Tool.Number", "Drive.Axis[1].Tool.Locked", "Drive.Grid[1,-1]",
}

func drive(t testing.TB) (sources []project.Input, m *project.Manifest) {
	t.Helper()
	return files(t, "testdata/writes", "*.xml", "*.udt"), manifest(t, "manifest.json", files(t, "testdata/writes", "manifest.json")[0].Data)
}

// change returns the sources with one text replaced, which has to be there once.
func change(t testing.TB, in []project.Input, from, to string) []project.Input {
	t.Helper()
	out, n := slices.Clone(in), 0
	for i := range out {
		n += bytes.Count(out[i].Data, []byte(from))
		out[i].Data = bytes.ReplaceAll(out[i].Data, []byte(from), []byte(to))
	}
	if n != 1 {
		t.Fatalf("%q is there %d times", from, n)
	}
	return out
}

var word = regexp.MustCompile(`(<Subelement Path="(\d)"><StartValue>)[^<]*`)

// mark enters a marker in the sources.
func mark(t testing.TB, in []project.Input, words [5]uint32) []project.Input {
	t.Helper()
	out, n := slices.Clone(in), 0
	for i := range out {
		out[i].Data = word.ReplaceAllFunc(out[i].Data, func(line []byte) []byte {
			part := word.FindSubmatch(line)
			n++
			return fmt.Appendf(nil, "%s16#%08X", part[1], words[part[2][0]-'0'])
		})
	}
	if n != 5 {
		t.Fatalf("%d words", n)
	}
	return out
}

func TestWritable(t *testing.T) {
	sources, m := drive(t)
	code := generate(t, read(t, sources), m, gen.Options{Package: "writes", Writable: driveWritable})
	var got []string
	for _, v := range code.Values {
		if v.Writable {
			got = append(got, v.Name+" "+v.Go+" "+string(v.State))
		}
	}
	want := []string{ // in the order of the data block
		"Drive.Setpoint DriveSetpointWritable verified", "Drive.Ramp DriveRampWritable verified",
		"Drive.Enable DriveEnableWritable verified", "Drive.Reset DriveResetWritable verified",
		`Drive.Axis[1]."Max. speed" DriveAxis_1MaxSpeedWritable verified`, "Drive.Axis[1].Tool.Locked DriveAxis_1ToolLockedWritable verified",
		"Drive.Axis[2].Target DriveAxis_2TargetWritable verified", "Drive.Axis[2].Tool.Number DriveAxis_2ToolNumberWritable verified",
		"Drive.Grid[1,-1] DriveGrid_1_Minus1Writable verified", "Drive.Hold DriveHoldWritable verified",
	}
	if !slices.Equal(got, want) {
		t.Errorf("writable:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	typeCheck(t, code.Source)
	// The order of the list, and how a name is quoted, change nothing.
	list := slices.Clone(driveWritable)
	slices.Reverse(list)
	list[0] = `"Drive"."Grid"[1][-1]`
	if again := generate(t, read(t, sources), m, gen.Options{Package: "writes", Writable: list}); !bytes.Equal(again.Source, code.Source) {
		t.Error("the order of the list changes the code")
	}
}

// One value that cannot be written ends it, with every reason and without code.
func TestNotWritable(t *testing.T) {
	sources, m := drive(t)
	p := read(t, sources)
	reasons := map[string]string{
		"":                            "not the name of a value",
		".Setpoint":                   "not the name of a value",
		"Drive..Setpoint":             "not the name of a value",
		"Drive.Setpoint.":             "not the name of a value",
		`Drive."Setpoint`:             "not the name of a value",
		"Drive.Axis[1":                "not the name of a value",
		"Drive.Axis[x].Target":        "not the name of a value",
		"Drive.Axis[*].Target":        "not the name of a value",
		"Drive.Axis[1]Target":         "not the name of a value",
		"[1].Target":                  "not the name of a value",
		"Drive.*":                     "no member",
		"Motor.Speed":                 "no such data block",
		"Drive":                       "a whole data block",
		"Drive.Speed":                 "no member",
		"Drive.Setpoint[0]":           "no array",
		"Drive.Setpoint.x":            "no member",
		"Drive.Axis":                  "an array",
		"Drive.Axis[1]":               "a structure",
		"Drive.Axis[3].Target":        "3 is not in 1..2",
		"Drive.Axis[0].Target":        "0 is not in 1..2",
		"Drive.Axis.Target":           "without the index",
		"Drive.Grid[1]":               "an array",
		"Drive.Grid[1].x":             "without the index",
		"Drive.Name":                  "values of type String[6]",
		"Drive.Status":                "ExternalWritable",
		"Drive.Status.Running":        "ExternalWritable", // of the structure it lies in
		"Drive.Status.Last.Fault":     "ExternalWritable", // two levels up
		"Drive.Axis[1].Actual":        "ExternalWritable", // of a member of a type
		"Drive.LayoutMarker":          "it is the marker",
		"Drive.LayoutMarker[1]":       "it is the marker",
		"Drive.Axis[1].Tool.Number.x": "no member",
	}
	for name, want := range reasons {
		code, err := gen.Generate(p, m, gen.Options{Writable: []string{"Drive.Setpoint", name}})
		if code != nil || !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	_, err := gen.Generate(p, m, gen.Options{Writable: []string{"Drive.Axis", "Drive.Name", "Drive.Ramp", "drive.ramp"}})
	if err == nil || strings.Count(err.Error(), "gen: not writable") != 3 || strings.Contains(err.Error(), "Setpoint") || !strings.Contains(err.Error(), "twice") {
		t.Errorf("not every reason: %v", err)
	}
	other := append(slices.Clone(sources), project.Input{Name: "o.db", Data: []byte(`DATA_BLOCK Other` + std + `STRUCT a : Int; END_STRUCT; END_DATA_BLOCK`)}, project.Input{Name: "t.xml", Data: []byte(tagXML)})
	p = read(t, other)
	if _, err := gen.Generate(p, m, gen.Options{Names: []string{"Other"}, Writable: []string{"Drive.Setpoint"}}); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "Options.Names") {
		t.Errorf("a data block that has no code: %v", err)
	}
	if _, err := gen.Generate(p, m, gen.Options{Writable: []string{"t"}}); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "a PLC tag") {
		t.Errorf("a tag: %v", err)
	}
}

// The marker for writes by name (ADR 0006) is no value to write either, in any spelling.
// The code of a data block that has both can write everything else, and read it.
func TestBindingMarkerNotWritable(t *testing.T) {
	for _, spelling := range []string{"BindingMarker", "bindingmarker"} {
		m := manifest(t, "m.json", []byte(`{"format": "s7-manifest/1", "source": "a test", "family": "S7-1500", "blocks": {"A": {"number": 5, "size": 42, "offsets": {"n": "0.0", "`+spelling+`": "2.0", "LayoutMarker": "22.0"}}}}`))
		words := ""
		for i := range 5 {
			words += fmt.Sprintf(`<Subelement Path="%d"><StartValue>0</StartValue></Subelement>`, i)
		}
		in := []project.Input{{Name: "a.xml", Data: []byte(`<Document><SW.Blocks.GlobalDB ID="0"><AttributeList><Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static">` +
			`<Member Name="n" Datatype="Int" /><Member Name="` + spelling + `" Datatype="Array[0..4] of DWord" /><Member Name="LayoutMarker" Datatype="Array[0..4] of DWord">` + words + `</Member>` +
			`</Section></Sections></Interface><MemoryLayout>Standard</MemoryLayout><Name>A</Name><Number>5</Number><ProgrammingLanguage>DB</ProgrammingLanguage></AttributeList></SW.Blocks.GlobalDB></Document>`)}}
		marker, err := gen.Marker(read(t, in), m, "A")
		if err != nil {
			t.Fatal(err)
		}
		p := read(t, mark(t, in, marker))
		generate(t, p, m, gen.Options{Writable: []string{"A.n"}})
		for _, name := range []string{"A.BindingMarker", "A.BindingMarker[0]", "a.bindingmarker[4]", `"A"."BindingMarker"[2]`, "A.LayoutMarker[0]"} {
			code, err := gen.Generate(p, m, gen.Options{Writable: []string{"A.n", name}})
			if code != nil || !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "it is the marker") {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

// A restriction of the project cannot be passed by, wherever it is: each case has one,
// and the value, which nothing else restricts, can no longer be written. In every case
// the marker is the one of that project, so that it is not the reason: see TestPolicy.
func TestRestrictions(t *testing.T) {
	const (
		value    = `Drive.Axis[1].Tool.Number`
		language = "<ProgrammingLanguage>DB</ProgrammingLanguage>"
	)
	for name, test := range map[string]struct{ from, to, want string }{
		"nothing":                        {`Name="Ramp"`, `Name="Ramp"`, ""},
		"allowed in words":               {"Number : USInt", "Number { ExternalWritable := 'True'; UserReadOnly := 'False'} : USInt", ""},
		"of a neighbour":                 {"Locked : Bool", "Locked { ExternalWritable := 'False'} : Bool", ""},
		"the value":                      {"Number : USInt", "Number { ExternalWritable := 'False'} : USInt", "ExternalWritable"},
		"the value, not accessible":      {"Number : USInt", "Number { ExternalAccessible := 'false'} : USInt", "ExternalAccessible"},
		"the value, not visible":         {"Number : USInt", "Number { ExternalVisible := 'FALSE'} : USInt", "ExternalVisible"},
		"the value, read only for users": {"Number : USInt", "Number { UserReadOnly := 'True'} : USInt", "UserReadOnly"},
		"the value, read only for HMI":   {"Number : USInt", "Number { HmiReadOnly := 'True'} : USInt", "HmiReadOnly"},
		"the value, read only for code":  {"Number : USInt", "Number { CodeReadOnly := 'True'} : USInt", "CodeReadOnly"},
		"the value, what is no word":     {"Number : USInt", "Number { ExternalWritable := 'maybe'} : USInt", "maybe"},
		"the structure around it":        {`Tool : "UT_Tool"`, `Tool { ExternalWritable := 'False'} : "UT_Tool"`, "Drive.Axis[1].Tool: "},
		"the array around that":          {`&quot;UT_Joint&quot;" />`, `&quot;UT_Joint&quot;"><AttributeList><BooleanAttribute Name="ExternalWritable">false</BooleanAttribute></AttributeList></Member>`, "Drive.Axis: "},
		"the type":                       {"TYPE \"UT_Tool\"\n", "TYPE \"UT_Tool\"\n{ ExternalWritable := 'False' }\n", "UT_Tool"},
		"the type of a type":             {"TYPE \"UT_Joint\"\n", "TYPE \"UT_Joint\"\n{ UserReadOnly := 'True' }\n", "UT_Joint"},
		"the data block":                 {language, language + "<IsWriteProtectedInAS>true</IsWriteProtectedInAS>", "IsWriteProtectedInAS"},
		"the data block, only loaded":    {language, language + "<IsOnlyStoredInLoadMemory>true</IsOnlyStoredInLoadMemory>", "IsOnlyStoredInLoadMemory"},
		"the data block, protected":      {language, language + "<IsKnowHowProtected>true</IsKnowHowProtected>", "no offsets"},
	} {
		t.Run(name, func(t *testing.T) {
			sources, m := drive(t)
			changed := change(t, sources, test.from, test.to)
			if words, err := gen.Marker(read(t, changed), m, "Drive"); err == nil { // not without offsets
				changed = mark(t, changed, words)
			}
			code, err := gen.Generate(read(t, changed), m, gen.Options{Writable: []string{value}})
			switch {
			case test.want == "":
				if err != nil {
					t.Errorf("refused: %v", err)
				}
			case code != nil || !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), test.want):
				t.Errorf("%v, want %q", err, test.want)
			}
		})
	}
}

// The other places that an export in XML has for a restriction.
func TestRestrictionsXML(t *testing.T) {
	const (
		no = `<AttributeList><BooleanAttribute Name="ExternalWritable" SystemDefined="true">false</BooleanAttribute></AttributeList>`
		up = `<AttributeList><BooleanAttribute Name="ExternalWritable" SystemDefined="true">true</BooleanAttribute></AttributeList>`
	)
	export := func(block, structure, value, element, words string) []project.Input {
		if !strings.Contains(block, "<ProgrammingLanguage>") {
			block += "<ProgrammingLanguage>DB</ProgrammingLanguage>"
		}
		return []project.Input{{Name: "A.xml", Data: []byte(`<Document><Engineering version="V18" /><SW.Blocks.GlobalDB ID="0"><AttributeList><Interface>` +
			`<Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static">` +
			`<Member Name="s" Datatype="Struct">` + structure + `<Member Name="a" Datatype="Int">` + value + `</Member></Member>` +
			`<Member Name="l" Datatype="Array[0..1] of Int">` + element + `</Member>` +
			`<Member Name="LayoutMarker" Datatype="Array[0..4] of DWord">` + words + `</Member>` +
			`</Section></Sections></Interface>` + block + `<MemoryLayout>Standard</MemoryLayout><Name>A</Name><Number>5</Number></AttributeList></SW.Blocks.GlobalDB></Document>`)}}
	}
	m := manifest(t, "m.json", []byte(`{"format": "s7-manifest/1", "source": "a test", "family": "S7-1500", "blocks": {"A": {"number": 5, "size": 26, "offsets": {"s": "0.0", "s.a": "0.0", "l": "2.0", "LayoutMarker": "6.0"}}}}`))
	for name, test := range map[string]struct{ block, structure, value, element, want string }{
		"nothing":          {"", "", "", "", ""},
		"allowed in words": {"<IsWriteProtectedInAS>false</IsWriteProtectedInAS><ProgrammingLanguage>DB</ProgrammingLanguage>", up, up, "", ""},
		"the value":        {"", "", no, "", "ExternalWritable"},
		"the structure":    {"", no, "", "", "ExternalWritable"},
		"one element":      {"", "", "", `<Subelement Path="1">` + no + `</Subelement>`, "not understood"},
		"the data block":   {"<IsWriteProtectedInAS>true</IsWriteProtectedInAS>", "", "", "", "IsWriteProtectedInAS"},
		"in load memory":   {"<IsOnlyStoredInLoadMemory>true</IsOnlyStoredInLoadMemory>", "", "", "", "IsOnlyStoredInLoadMemory"},
	} {
		marker, err := gen.Marker(read(t, export(test.block, test.structure, test.value, test.element, "")), m, "A")
		if err != nil {
			t.Fatal(err)
		}
		words := ""
		for i, w := range marker {
			words += fmt.Sprintf(`<Subelement Path="%d"><StartValue>16#%08X</StartValue></Subelement>`, i, w)
		}
		code, err := gen.Generate(read(t, export(test.block, test.structure, test.value, test.element, words)), m, gen.Options{Writable: []string{"A.s.a"}})
		if (test.want == "") != (err == nil) || err != nil && (code != nil || !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: %v, want %q", name, err, test.want)
		}
	}
}

// A data block can be written only when the project says that it is no part of a safety
// program. What says nothing is refused, and so is every language that is not DB.
func TestSafety(t *testing.T) {
	sources, m := drive(t)
	const language = "<ProgrammingLanguage>DB</ProgrammingLanguage>"
	list := gen.Options{Writable: []string{"Drive.Setpoint"}}
	for name, test := range map[string]struct{ to, want string }{
		"a standard block":     {language, ""},
		"a safety block":       {"<ProgrammingLanguage>F_DB</ProgrammingLanguage>", "F_DB"},
		"another language":     {"<ProgrammingLanguage>Motion_DB</ProgrammingLanguage>", "Motion_DB"},
		"another way to write": {"<ProgrammingLanguage>db</ProgrammingLanguage>", "only DB is known"},
		"an empty one":         {"<ProgrammingLanguage></ProgrammingLanguage>", "nothing says"},
		"none":                 {"", "nothing says that it is no part of a safety program"},
		"one of each":          {language + "<ProgrammingLanguage>F_DB</ProgrammingLanguage>", "F_DB"},
	} {
		p, err := project.Read(change(t, sources, language, test.to)...)
		if err != nil { // two of them are no export
			if name != "one of each" {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		code, err := gen.Generate(p, m, list)
		if (test.want == "") != (err == nil) || err != nil && (code != nil || !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: %v, want %q", name, err, test.want)
		}
	}

	// The same data block as a source file: verified, with the right marker, and with
	// no word about safety. It can be read and not written.
	source := func(keyword string) []project.Input {
		words, err := gen.Marker(read(t, sources), m, "Drive")
		if err != nil {
			t.Fatal(err)
		}
		starts := ""
		for i, w := range words {
			starts += fmt.Sprintf("LayoutMarker[%d] := 16#%08X;\n", i, w)
		}
		return append(files(t, "testdata/writes", "*.udt"), project.Input{Name: "blocks.db", Data: []byte(`DATA_BLOCK "Drive" { S7_Optimized_Access := 'FALSE' } ` + keyword + ` STRUCT
Setpoint : Real; Ramp : Real; Enable : Bool; Reset : Bool; Status : Struct Running : Bool; Hours : DInt; Last : Struct Fault : Int; END_STRUCT; END_STRUCT;
Axis : Array[1..2] of "UT_Joint"; Grid : Array[0..1, -1..1] of Int; Hold : Time; Name : String[6]; LayoutMarker : Array[0..4] of DWord; END_STRUCT; BEGIN ` + starts + ` END_DATA_BLOCK`)})
	}
	for keyword, want := range map[string]string{"": "nothing says that it is no part of a safety program", "READ_ONLY": "READ_ONLY", "UNLINKED": "UNLINKED", "KNOW_HOW_PROTECT": "no offsets"} {
		p := read(t, source(keyword))
		if code, err := gen.Generate(p, m, list); code != nil || !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), want) {
			t.Errorf("a source file %s: %v, want %q", keyword, err, want)
		}
		if keyword == "" && generate(t, p, m, gen.Options{}).Values[0].State != project.StateVerified {
			t.Error("the source file has no verified layout, so this shows nothing")
		}
	}
}

// What the reader did not understand of the data block, or of a type in it, can be a
// restriction.
func TestNotUnderstood(t *testing.T) {
	sources, m := drive(t)
	for name, test := range map[string]struct {
		in      string
		refused bool
	}{"the block": {"Drive", true}, "a type": {"UT_Joint", true}, "a type in a type": {"ut_tool", true}, "something else": {"Pump", false}} {
		p := read(t, sources)
		p.Issues = append(p.Issues, project.Issue{In: test.in, Reason: project.ReasonAttribute, Text: "only here: ExternalWritable := 'false'"})
		_, err := gen.Generate(p, m, gen.Options{Writable: []string{"Drive.Setpoint"}})
		if test.refused != errors.Is(err, gen.ErrNotWritable) || test.refused != (err != nil) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Something that is not understood in any type of the data block refuses it, however
// deep the type lies, and also when the data block or another thing has its name: data
// blocks and types have names of their own.
func TestNotUnderstoodInTypes(t *testing.T) {
	export := func(words string) project.Input {
		return project.Input{Name: "A.xml", Data: []byte(`<Document><Engineering version="V18" /><SW.Blocks.GlobalDB ID="0"><AttributeList><Interface>` +
			`<Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static">` +
			`<Member Name="v" Datatype="Int" /><Member Name="x" Datatype="&quot;ABC&quot;" /><Member Name="LayoutMarker" Datatype="Array[0..4] of DWord">` + words + `</Member>` +
			`</Section></Sections></Interface><MemoryLayout>Standard</MemoryLayout><Name>abc</Name><Number>5</Number><ProgrammingLanguage>DB</ProgrammingLanguage></AttributeList></SW.Blocks.GlobalDB></Document>`)}
	}
	// ABC is a type, and for TIA Portal the data block has the same name. In Go it has
	// not, so there is code for both. B is a type in a structure, C one in an array, and
	// D is in two of them.
	types := map[string]string{
		"ABC": "s : Struct b : B; END_STRUCT; d : D;", "B": "c : Array[0..1] of C;", "C": "d : D;", "D": "w : Int;", "Unused": "w : Int;",
	}
	source := func(in, attribute string) project.Input {
		var b strings.Builder
		for _, name := range slices.Sorted(maps.Keys(types)) {
			list := ""
			if name == in {
				list = attribute
			}
			fmt.Fprintf(&b, "TYPE %s %s STRUCT %s END_STRUCT END_TYPE\n", name, list, types[name])
		}
		return project.Input{Name: "t.udt", Data: []byte(b.String())}
	}
	m := manifest(t, "m.json", []byte(`{"format": "s7-manifest/1", "source": "a test", "family": "S7-1500", "blocks": {"abc": {"number": 5, "size": 28, "offsets": {`+
		`"v": "0.0", "x": "2.0", "x.s": "2.0", "x.s.b": "2.0", "x.s.b.c": "2.0", "x.s.b.c[1]": "4.0", "x.s.b.c[0].d": "2.0", "x.s.b.c[0].d.w": "2.0", "x.d": "6.0", "x.d.w": "6.0", "LayoutMarker": "8.0"}}}}`))
	for _, attribute := range []string{"{ LockedForOthers := 'True' }", "{ UserReadOnly := 'True' }"} {
		seen := map[[5]uint32]string{}
		for _, in := range []string{"", "Unused", "ABC", "B", "C", "D"} {
			marker, err := gen.Marker(read(t, []project.Input{export(""), source(in, attribute)}), m, "abc")
			if err != nil {
				t.Fatal(err)
			}
			if other, there := seen[marker]; there != (in == "Unused") {
				t.Errorf("%s in %q has the marker of %q", attribute, in, other)
			}
			seen[marker] = in
			words := ""
			for i, w := range marker {
				words += fmt.Sprintf(`<Subelement Path="%d"><StartValue>16#%08X</StartValue></Subelement>`, i, w)
			}
			// v is in no type. So a restriction of one does not count for it, and only
			// what is not understood refuses the whole data block.
			refused := in != "" && in != "Unused" && strings.Contains(attribute, "Locked")
			code, err := gen.Generate(read(t, []project.Input{export(words), source(in, attribute)}), m, gen.Options{Writable: []string{"abc.v"}})
			if refused != errors.Is(err, gen.ErrNotWritable) || refused != (code == nil) || refused && !strings.Contains(err.Error(), "not understood") {
				t.Errorf("%s in %q: %v", attribute, in, err)
			}
		}
	}
	// What is not understood in the file as a whole can be about each data block.
	whole := export("")
	whole.Data = bytes.Replace(whole.Data, []byte("<Document>"), []byte(`<Document Locked="true">`), 1)
	if _, err := gen.Generate(read(t, []project.Input{whole, source("", "")}), m, gen.Options{Writable: []string{"abc.v"}}); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "not understood") {
		t.Errorf("something of the whole file: %v", err)
	}
}

// Two revisions of the data block with one length: two members of one type changed
// places. The marker has to be renewed before there is code.
func TestRevision(t *testing.T) {
	const setpoint, ramp = `<Member Name="Setpoint" Datatype="Real" />`, `<Member Name="Ramp" Datatype="Real" />`
	sources, m := drive(t)
	list := gen.Options{Writable: []string{"Drive.Setpoint"}}
	old, err := gen.Marker(read(t, sources), m, "Drive")
	if err != nil {
		t.Fatal(err)
	}
	swapped := change(t, sources, setpoint+"\n    "+ramp, ramp+"\n    "+setpoint)
	b := files(t, "testdata/writes", "manifest.json")[0].Data
	b = bytes.Replace(b, []byte(`"Setpoint": "0.0",`), []byte(`"Setpoint": "4.0",`), 1)
	b = bytes.Replace(b, []byte(`"Ramp": "4.0",`), []byte(`"Ramp": "0.0",`), 1)
	next := manifest(t, "next.json", b)
	p := read(t, swapped)
	before, _ := read(t, sources).Layout("Drive", m)
	after, err := p.Layout("Drive", next)
	if err != nil || before.Size != after.Size || after.State != project.StateVerified || before.Digest == after.Digest {
		t.Fatalf("not two revisions of one length: %+v, %+v, %v", before, after, err)
	}

	words, err := gen.Marker(p, next, "Drive") // the values to enter, before they are there
	if err != nil || words == old || words[0] != old[0] {
		t.Fatalf("%x, %x, %v", words, old, err)
	}
	_, err = gen.Generate(p, next, list)
	if !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), fmt.Sprintf("16#%08X", words[4])) {
		t.Errorf("a stale marker: %v", err)
	}
	renewed := read(t, mark(t, swapped, words))
	if again, err := gen.Marker(renewed, next, "Drive"); err != nil || again != words {
		t.Errorf("the marker depends on itself: %x, %v", again, err)
	}
	if code := generate(t, renewed, next, list); !bytes.Contains(code.Source, []byte(`(Drive, "4.0", "Setpoint")`)) {
		t.Error("not the new place")
	}
	// An old manifest does not fit the new project at all.
	if code, err := gen.Generate(renewed, m, list); code != nil || !errors.Is(err, project.ErrConflict) {
		t.Errorf("an old manifest: %v", err)
	}
}

// A revision that only changes who may write has another marker, with the same layout. So,
// once that is in the controller, a program from before finds that its marker is gone,
// also for the values that nobody restricted, and there is no code until somebody
// renewed it.
func TestPolicy(t *testing.T) {
	const (
		setpoint = `<Member Name="Setpoint" Datatype="Real" />`
		ramp     = `<Member Name="Ramp" Datatype="Real" />`
		hold     = `<Member Name="Hold" Datatype="Time">`
		grid     = `<Member Name="Grid" Datatype="Array[0..1, -1..1] of Int" />`
		joint    = `&quot;UT_Joint&quot;" />`
		db       = "<ProgrammingLanguage>DB</ProgrammingLanguage>"
	)
	no := func(name, value string) string {
		return `<AttributeList><BooleanAttribute Name="` + name + `">` + value + `</BooleanAttribute></AttributeList>`
	}
	with := func(member, in string) string { return strings.Replace(member, " />", ">"+in+"</Member>", 1) }
	sources, m := drive(t)
	digest := func(p *project.Project) string {
		l, err := p.Layout("Drive", m)
		if err != nil {
			t.Fatal(err)
		}
		return l.Digest
	}
	marker := func(name string, p *project.Project) [5]uint32 {
		words, err := gen.Marker(p, m, "Drive")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return words
	}
	base := read(t, sources)
	seen := map[[5]uint32]string{marker("", base): "the project before"}
	for name, test := range map[string]struct{ from, to string }{
		"a value":                        {setpoint, with(setpoint, no("ExternalWritable", "false"))},
		"another value":                  {ramp, with(ramp, no("ExternalWritable", "false"))},
		"another restriction":            {setpoint, with(setpoint, no("UserReadOnly", "true"))},
		"one that is no word":            {setpoint, with(setpoint, no("ExternalWritable", "maybe"))},
		"as an XML attribute":            {setpoint, strings.Replace(setpoint, " />", ` ExternalVisible="false" />`, 1)},
		"an array":                       {joint, strings.Replace(joint, " />", ">"+no("ExternalWritable", "false")+"</Member>", 1)},
		"an element":                     {grid, with(grid, `<Subelement Path="0,1">`+no("ExternalWritable", "false")+`</Subelement>`)},
		"a use of a type":                {joint, strings.Replace(joint, " />", `><Sections><Section Name="None"><Member Name="Target" Datatype="LReal" ExternalWritable="false" /></Section></Sections></Member>`, 1)},
		"a member of a type":             {"Target : LReal", "Target { ExternalWritable := 'False'} : LReal"},
		"a member of a type in it":       {"Number : USInt", "Number { ExternalWritable := 'False'} : USInt"},
		"a type":                         {"TYPE \"UT_Joint\"\n", "TYPE \"UT_Joint\"\n{ UserReadOnly := 'True' }\n"},
		"a type in it":                   {"TYPE \"UT_Tool\"\n", "TYPE \"UT_Tool\"\n{ UserReadOnly := 'True' }\n"},
		"one that goes":                  {"Actual { ExternalWritable := 'False'} : LReal", "Actual : LReal"},
		"the data block":                 {db, db + "<IsWriteProtectedInAS>true</IsWriteProtectedInAS>"},
		"the data block, only loaded":    {db, db + "<IsOnlyStoredInLoadMemory>true</IsOnlyStoredInLoadMemory>"},
		"a safety program":               {db, "<ProgrammingLanguage>F_DB</ProgrammingLanguage>"},
		"no word about it":               {db, ""},
		"something that is not known":    {db, db + "<IsLockedForOthers>true</IsLockedForOthers>"},
		"something not known in a value": {setpoint, with(setpoint, no("LockedForOthers", "true"))},
	} {
		changed := change(t, sources, test.from, test.to)
		p := read(t, changed)
		if digest(p) != digest(base) {
			t.Fatalf("%s: the layout is another one, so this shows nothing", name)
		}
		words := marker(name, p)
		if other, there := seen[words]; there {
			t.Errorf("%s: the marker of %q", name, other)
		}
		seen[words] = name
		if again := marker(name, read(t, mark(t, changed, words))); again != words {
			t.Errorf("%s: the marker depends on itself", name)
		}
		// Hold is restricted by none of these but those of the whole data block.
		if code, err := gen.Generate(p, m, gen.Options{Writable: []string{"Drive.Hold"}}); code != nil || !errors.Is(err, gen.ErrNotWritable) {
			t.Errorf("%s: code with the marker from before: %v", name, err)
		}
	}
	// What restricts nothing, and nothing more, leaves the marker as it is.
	for name, test := range map[string]struct{ from, to string }{
		"the default in words": {setpoint, with(setpoint, no("ExternalWritable", "true")+`<Comment><MultiLanguageText Lang="en-US">x</MultiLanguageText></Comment>`)},
		"a set point":          {setpoint, with(setpoint, no("SetPoint", "true"))},
		"a start value":        {hold + "<StartValue>T#5s", hold + "<StartValue>T#6s"},
		"another way to write": {"Actual { ExternalWritable := 'False'}", "Actual { ExternalWritable := 'false'; ExternalVisible := 'TRUE'}"},
		"the block, in words":  {db, db + "<IsWriteProtectedInAS>false</IsWriteProtectedInAS><ModifiedDate>2026-01-01</ModifiedDate>"},
	} {
		p := read(t, change(t, sources, test.from, test.to))
		if marker(name, p) != marker("", base) {
			t.Errorf("%s: another marker", name)
		}
		generate(t, p, m, gen.Options{Writable: []string{"Drive.Setpoint"}})
	}
}

// Two types with one structure, of which one is restricted, change places: every type is
// still there, and used as often.
func TestPolicyOfTypes(t *testing.T) {
	const types = `TYPE T STRUCT a : Int; END_STRUCT END_TYPE TYPE U STRUCT a { ExternalWritable := 'False'} : Int; END_STRUCT END_TYPE TYPE V STRUCT a { ExternalWritable := 'False'} : Int; END_STRUCT END_TYPE `
	m := manifest(t, "m.json", []byte(`{"format": "s7-manifest/1", "source": "a test", "family": "S7-1500", "blocks": {"A": {"number": 1, "size": 26, "offsets": {"x": "0.0", "x.a": "0.0", "y": "2.0", "y.a": "2.0", "z": "4.0", "z.a": "4.0", "LayoutMarker": "6.0"}}}}`))
	marker := func(x, y, z string) [5]uint32 {
		t.Helper()
		words, err := gen.Marker(read(t, text(types+"DATA_BLOCK A"+std+"STRUCT x : "+x+"; y : "+y+"; z : "+z+"; LayoutMarker : Array[0..4] of DWord; END_STRUCT; END_DATA_BLOCK")), m, "A")
		if err != nil {
			t.Fatal(err)
		}
		return words
	}
	if marker("U", "U", "T") == marker("U", "T", "U") {
		t.Error("the restriction moved, and the marker did not change")
	}
	keyword := func(k string) [5]uint32 {
		t.Helper()
		words, err := gen.Marker(read(t, text(types+"DATA_BLOCK A"+std+k+" STRUCT x : T; y : T; z : T; LayoutMarker : Array[0..4] of DWord; END_STRUCT; END_DATA_BLOCK")), m, "A")
		if err != nil {
			t.Fatal(err)
		}
		return words
	}
	if none, one, other := keyword(""), keyword("READ_ONLY"), keyword("UNLINKED"); none == one || one == other || none == other {
		t.Error("a keyword of the data block does not change the marker")
	}
	if marker("U", "T", "T") != marker("V", "T", "T") {
		t.Error("another name for the same restrictions changes the marker")
	}
}

// What a marker has to be in the project.
func TestMarker(t *testing.T) {
	sources, m := drive(t)
	words, err := gen.Marker(read(t, sources), m, "Drive")
	if err != nil {
		t.Fatal(err)
	}
	first := fmt.Sprintf("16#%08X", words[1])
	for name, test := range map[string]struct{ from, to, want string }{
		"with underscores": {first, first[:7] + "_" + first[7:], ""},
		"as a DWord":       {first, "DWORD#" + first, ""},
		"as a DW":          {first, "DW#" + strings.ToLower(first), ""},
		"in decimal":       {first, fmt.Sprint(words[1]), ""},
		"a bit":            {first, fmt.Sprintf("16#%08X", words[1]^1), "Its start values have to be 16#53374D02, " + first},
		"no value":         {`<Subelement Path="1"><StartValue>` + first + `</StartValue></Subelement>`, "", "Its start values have to be"},
		"no number":        {first, "DW#17#1", "Its start values have to be"},
		"another version":  {"16#53374D02", "16#53374D01", "Its start values have to be"},
	} {
		_, err := gen.Generate(read(t, change(t, sources, test.from, test.to)), m, gen.Options{Writable: []string{"Drive.Setpoint"}})
		if (test.want == "") != (err == nil) || err != nil && (!errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}

	number := func(p *project.Project) *project.Manifest { return numbers(t, p) }
	for name, test := range map[string]struct{ block, want string }{
		"computed":   {`STRUCT a : Int; LayoutMarker : Array[0..4] of DWord; END_STRUCT;`, "computed"},
		"no offsets": {`STRUCT a : Int; b : TON_TIME; LayoutMarker : Array[0..4] of DWord; END_STRUCT;`, "no offsets"},
	} {
		p := read(t, text("DATA_BLOCK A"+std+test.block+" END_DATA_BLOCK"))
		if _, err := gen.Marker(p, number(p), "A"); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := gen.Generate(p, number(p), gen.Options{Writable: []string{"A.a"}}); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, test := range map[string]struct {
		members, offsets string
		size             int
	}{
		"none":            {`a : Int; b : Int;`, `"a": "0.0", "b": "2.0"`, 4},
		"alone":           {`LayoutMarker : Array[0..4] of DWord;`, `"LayoutMarker": "0.0"`, 20},
		"not the last":    {`a : Int; LayoutMarker : Array[0..4] of DWord; b : Int;`, `"a": "0.0", "LayoutMarker": "2.0", "b": "22.0"`, 24},
		"too short":       {`a : Int; LayoutMarker : Array[0..3] of DWord;`, `"a": "0.0", "LayoutMarker": "2.0"`, 18},
		"counts from one": {`a : Int; LayoutMarker : Array[1..5] of DWord;`, `"a": "0.0", "LayoutMarker": "2.0"`, 22},
		"in a type":       {`a : Int; b : Struct LayoutMarker : Array[0..4] of DWord; END_STRUCT;`, `"a": "0.0", "b": "2.0", "b.LayoutMarker": "2.0"`, 22},
		"another type":    {`a : Int; LayoutMarker : Array[0..4] of UDInt;`, `"a": "0.0", "LayoutMarker": "2.0"`, 22},
	} {
		p := read(t, text("DATA_BLOCK A"+std+"STRUCT "+test.members+" END_STRUCT; END_DATA_BLOCK"))
		m := manifest(t, "m.json", fmt.Appendf(nil, `{"format": "s7-manifest/1", "source": "a test", "family": "S7-1500", "blocks": {"A": {"number": 1, "size": %d, "offsets": {%s}}}}`, test.size, test.offsets))
		if l, err := p.Layout("A", m); err != nil || l.State != project.StateVerified {
			t.Fatalf("%s: %+v, %v", name, l, err)
		}
		if _, err := gen.Marker(p, m, "A"); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "its last member is not LayoutMarker : Array[0..4] of DWord") {
			t.Errorf("%s: %v", name, err)
		}
	}
	b := bytes.Replace(files(t, "testdata/writes", "manifest.json")[0].Data, []byte(`"number": 20,`), nil, 1)
	if _, err := gen.Marker(read(t, change(t, sources, "<Number>20</Number>", "")), manifest(t, "m.json", b), "Drive"); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "no number") {
		t.Errorf("no number: %v", err)
	}
	if _, err := gen.Marker(read(t, sources), m, "Nothing"); err == nil {
		t.Error("a marker for no data block")
	}
	// A block of 65,536 bytes: no controller can tell that length.
	p := read(t, text("DATA_BLOCK A"+std+"STRUCT a : Array[0..32767] of Byte; b : Array[0..32747] of Byte; LayoutMarker : Array[0..4] of DWord; END_STRUCT; END_DATA_BLOCK"))
	m = manifest(t, "m.json", []byte(`{"format": "s7-manifest/1", "source": "a test", "family": "S7-1500", "blocks": {"A": {"number": 1, "size": 65536, "offsets": {"a": "0.0", "b": "32768.0", "LayoutMarker": "65516.0"}}}}`))
	if _, err = gen.Marker(p, m, "A"); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "too long") {
		t.Errorf("a block that is too long: %v", err)
	}
}

// Two values that get one name in Go are an error, as for reading.
func TestWritableName(t *testing.T) {
	sources, _ := drive(t)
	p := read(t, append(sources, project.Input{Name: "o.db", Data: []byte(`DATA_BLOCK DriveSetpointWritable` + std + `STRUCT a : Int; END_STRUCT; END_DATA_BLOCK`)}))
	data := bytes.Replace(files(t, "testdata/writes", "manifest.json")[0].Data, []byte(`"blocks": {`), []byte(`"blocks": {"DriveSetpointWritable": {"number": 21},`), 1)
	m := manifest(t, "m.json", data)
	if _, err := gen.Generate(p, m, gen.Options{Writable: []string{"Drive.Setpoint"}}); !errors.Is(err, gen.ErrName) {
		t.Errorf("%v", err)
	}
	code := generate(t, p, m, gen.Options{Writable: []string{"Drive.Setpoint"}, Rename: map[string]string{"Drive": "Motion"}})
	if !bytes.Contains(code.Source, []byte("MotionSetpointWritable = ")) {
		t.Errorf("not renamed:\n%s", code.Source)
	}
	// A limit on the size holds for these too.
	p, m = read(t, sources), manifest(t, "m.json", files(t, "testdata/writes", "manifest.json")[0].Data)
	full := len(generate(t, p, m, gen.Options{Writable: driveWritable}).Source)
	for size := full / 2; size < full; size += 7 {
		if code, err := gen.Generate(p, m, gen.Options{Writable: driveWritable, Size: size}); code != nil || !errors.Is(err, gen.ErrLimit) {
			t.Fatalf("with %d bytes: %v", size, err)
		}
	}
}

// Whatever the name of a value is: there is no code, with a reason, or it writes one
// value that the project does not restrict, before the marker.
func FuzzWritable(f *testing.F) {
	for _, name := range append(slices.Clone(driveWritable), "Drive.Status.Hours", "Drive.LayoutMarker[1]", `"Drive"."Grid"[1][-1]`, "Drive.Axis[ 1 ].Actual", "Drive.Axis[1", `Drive."`, "Drive.Grid[1,2,3]") {
		f.Add(name)
	}
	sources, m := drive(f)
	p := read(f, sources)
	line := regexp.MustCompile(`WritableMember\[\w+(?:\.\w+)?\]\(Drive, "(\d+)\.[0-7]", "`)
	f.Fuzz(func(t *testing.T, name string) {
		code, err := gen.Generate(p, m, gen.Options{Writable: []string{name}})
		if err != nil {
			if code != nil || !errors.Is(err, gen.ErrNotWritable) {
				t.Fatalf("%q: %v", name, err)
			}
			return
		}
		found := line.FindAllSubmatch(code.Source, -1)
		if len(found) != 1 || bytes.Count(code.Source, []byte("WritableMember")) != 1 {
			t.Fatalf("%q: not one value to write", name)
		}
		at, err := strconv.Atoi(string(found[0][1]))
		if err != nil || at >= 74 || at >= 10 && at < 18 || at >= 26 && at < 34 || at >= 46 && at < 54 {
			t.Fatalf("%q can be written, at byte %d", name, at)
		}
	})
}

// Something that is not understood in a named value type refuses a write to a data block
// that uses the type, wherever the type is in its file, and changes the marker.
func TestNamedTypeInWritable(t *testing.T) {
	sources, m := drive(t)
	use := func(typ, declared string) []project.Input {
		in := change(t, sources, "Number : USInt;", "Number : "+typ+";")
		return append(in, project.Input{Name: "n.nvt", Data: []byte("TYPE nvtA : Int ( A := 1 ); " + declared + " END_TYPE")})
	}
	const plain = `nvtF : USInt ( X := 1 );`
	words, err := gen.Marker(read(t, use(`"nvtF"`, plain)), m, "Drive")
	if err != nil {
		t.Fatal(err)
	}
	p := read(t, use(`"nvtF"`, `{ ReadOnlyForExternals := 'TRUE' } `+plain))
	if len(p.Issues) != 1 || p.Issues[0].In != "nvtF" {
		t.Fatalf("%v", p.Issues)
	}
	other, err := gen.Marker(p, m, "Drive")
	if err != nil || other == words {
		t.Errorf("the marker does not have what is not understood in the type: %v", err)
	}
	if _, err := gen.Generate(p, m, gen.Options{Package: "p", Writable: []string{"Drive.Setpoint"}}); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "not understood") {
		t.Errorf("%v", err)
	}
	// It is no type for the marker.
	p = read(t, append(change(t, sources, "Array[0..4] of DWord", "Array[0..4] of &quot;nvtD&quot;"), project.Input{Name: "n.nvt", Data: []byte("TYPE nvtD : DWord ( X := 1 ); END_TYPE")}))
	if _, err := gen.Marker(p, m, "Drive"); err == nil || !strings.Contains(err.Error(), "its last member is not") {
		t.Errorf("%v", err)
	}
}
