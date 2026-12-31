// SPDX-License-Identifier: MIT

package project_test

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/project"
)

// typeRow is a row of the tables in docs/DATA-TYPES.md.
type typeRow struct {
	names    []string
	families string // such as "1200 1500"
	bytes    int    // 0 when the row gives no plain number
	base     string
	how      string
}

// typeRows reads docs/DATA-TYPES.md: name, families, bytes, values of, here.
func typeRows(t *testing.T) (rows []typeRow) {
	t.Helper()
	text, err := os.ReadFile("../docs/DATA-TYPES.md")
	if err != nil {
		t.Fatal(err)
	}
	code := regexp.MustCompile("`([^`]+)`")
	for line := range strings.Lines(string(text)) {
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 5 || !strings.Contains(cells[0], "`") {
			continue
		}
		r := typeRow{families: strings.TrimSpace(cells[1]), how: strings.TrimSpace(cells[4])}
		for _, m := range code.FindAllStringSubmatch(cells[0], -1) {
			r.names = append(r.names, m[1])
		}
		r.bytes, _ = strconv.Atoi(strings.TrimSpace(cells[2]))
		if m := code.FindStringSubmatch(cells[3]); m != nil {
			r.base = m[1]
		}
		rows = append(rows, r)
	}
	return rows
}

// Every type of the document does here what the document says: its length, the values it
// has, and the CPU families that have it. What is not supported has no length.
func TestTypes(t *testing.T) {
	families := map[string][]project.Family{"300/400": {project.FamilyS7300, project.FamilyS7400}, "1200": {project.FamilyS71200}, "1500": {project.FamilyS71500}}
	seen := map[string]bool{}
	counts := map[string]int{}
	for _, r := range typeRows(t) {
		for _, name := range r.names {
			if seen[strings.ToLower(name)] {
				t.Errorf("%s is there twice", name)
			}
			seen[strings.ToLower(name)] = true
			counts[r.how]++
			p := read(t, text("DATA_BLOCK B"+std+"STRUCT a:Byte; b:"+name+"; c:Array[0..1] of "+name+"; d:Byte; END_STRUCT; END_DATA_BLOCK"))
			l := layout(t, p, "B", nil)
			typ := p.Block("B").Members[1].Type
			switch r.how {
			case "read":
				if typ.Kind != project.KindElementary || l.State != project.StateComputed {
					t.Errorf("%s: %s, %v", name, typ.Kind, l.Notes)
				}
			case "place only":
				if typ.Kind != project.KindSystem || l.State != project.StateComputed || len(p.Issues) != 2 {
					t.Errorf("%s: %s, %v, %v", name, typ.Kind, l.Notes, p.Issues)
				}
			default:
				if typ.Size() != 0 || l.State != project.StateDeclared || len(r.how) < 20 {
					t.Errorf("%s: %d bytes, %s, %q", name, typ.Size(), l.State, r.how)
				}
				continue
			}
			if r.bytes != 0 && typ.Size() != r.bytes {
				t.Errorf("%s: %d bytes, want %d", name, typ.Size(), r.bytes)
			}
			if want := r.base; want != "" && typ.Base() != want || want == "" && typ.Base() != typ.Name {
				t.Errorf("%s has the values of %s, want %q", name, typ.Base(), want)
			}
			for text, fs := range families {
				for _, f := range fs {
					l := layout(t, p, "B", &project.Manifest{Family: f})
					has := !slices.ContainsFunc(l.Notes, func(n project.Issue) bool { return n.Reason == project.ReasonFamily })
					if want := slices.Contains(strings.Fields(r.families), text); has != want {
						t.Errorf("%s on %s: %t, want %t", name, f, has, want)
					}
				}
			}
		}
	}
	for _, name := range project.KnownTypes() {
		if !seen[strings.ToLower(name)] {
			t.Errorf("docs/DATA-TYPES.md has no %s", name)
		}
	}
	if counts["read"] < 60 || counts["place only"] < 21 {
		t.Errorf("%v", counts)
	}
}

// A type of the controller starts at an even byte and ends at one, as a structure does.
func TestSystemTypeLayout(t *testing.T) {
	p := read(t, text("DATA_BLOCK B"+std+"STRUCT a:Bool; b:IEC_SCOUNTER; c:Byte; d:Array[1..2] of iec_scounter; e:IEC_Timer; f:Struct g:ErrorStruct; END_STRUCT; h:Int; END_STRUCT; END_DATA_BLOCK"))
	got, l := place(t, p, "B", nil)
	want := []string{"a 0.0 1", "b 2.0 3", "c 6.0 1", "d[1] 8.0 3", "d[2] 12.0 3", "e 16.0 16", "f.g 32.0 28", "h 60.0 2"}
	if l.State != project.StateComputed || l.Size != 62 || !slices.Equal(got, want) {
		t.Errorf("%d bytes, %v, %v", l.Size, got, l.Notes)
	}
	// No byte is after the last one, as in a block of a type of the project.
	if l := layout(t, read(t, text("DATA_BLOCK B"+std+"IEC_SCOUNTER END_DATA_BLOCK")), "B", nil); l.Size != 3 {
		t.Errorf("%d bytes", l.Size)
	}
}

// A type of the project with the name of one of the controller. With quotation marks it
// is that of the project. Without them nobody can tell, and there is no place.
func TestTypeNamesTwice(t *testing.T) {
	for _, name := range project.KnownTypes() {
		of := read(t, text("DATA_BLOCK B STRUCT a:"+name+"; END_STRUCT; END_DATA_BLOCK")).Blocks[0].Members[0].Type
		own := of.Kind == project.KindElementary && of.Base() == of.Name // a word of the language
		for size, declared := range map[int]string{3: `STRUCT x:Bool; y:Real; END_STRUCT`, 8: `: LInt ( A := 1 );`} {
			p := read(t, text(`TYPE "`+name+`" `+declared+" END_TYPE DATA_BLOCK B"+std+"STRUCT a:"+name+"; END_STRUCT; END_DATA_BLOCK DATA_BLOCK C"+std+`STRUCT a:"`+name+`"; END_STRUCT; END_DATA_BLOCK`))
			l := layout(t, p, "B", nil)
			if own && (l.State != project.StateComputed || p.Block("B").Members[0].Type.Base() != of.Name) ||
				!own && (l.State != project.StateDeclared || len(p.Issues) != 1 || !strings.Contains(p.Issues[0].Text, "have a type of this name")) {
				t.Errorf("%s %s: %s, %v", name, declared, l.State, p.Issues)
			}
			if l := layout(t, p, "C", nil); size == 8 && l.Size != 8 || size == 3 && l.Size != 6 {
				t.Errorf("%s %s: %+v", name, declared, l)
			}
		}
	}
}

// A type that was left out is one of the project all the same.
func TestLostTypeNames(t *testing.T) {
	for name, src := range map[string]string{
		"OPC_UA_LocalizedTextEncodingMask": `TYPE Other : Int ( A := 1 ); "OPC_UA_LocalizedTextEncodingMask" : USInt ( X = 1 ); END_TYPE`,
		"HW_IO":                            `TYPE "HW_IO" : DInt; END_TYPE`,
	} {
		p := read(t, text(src+" DATA_BLOCK B"+std+"STRUCT a:"+name+"; b:Int; END_STRUCT; END_DATA_BLOCK"))
		if l := layout(t, p, "B", nil); l.State != project.StateDeclared || len(p.Issues) != 2 || !strings.Contains(p.Issues[0].Text, name) || p.Issues[1].Reason != project.ReasonMissingType {
			t.Errorf("%s: %s, %v", name, l.State, p.Issues)
		}
	}
	p := read(t, xmlInput("t.xml", `<SW.Types.Other ID="0"><AttributeList><Name>HW_IO</Name></AttributeList></SW.Types.Other>`), text("DATA_BLOCK B"+std+"STRUCT a:HW_IO; END_STRUCT; END_DATA_BLOCK"))
	if l := layout(t, p, "B", nil); l.State != project.StateDeclared {
		t.Errorf("%v", p.Issues)
	}
}

func TestTypeSize(t *testing.T) {
	for _, name := range []string{"TIMER", "timer", "Counter", "COUNTER"} {
		p := read(t, xmlInput("t.xml", xmlTags("T", xmlTag("a", name, map[bool]string{true: "%T1", false: "%C1"}[strings.EqualFold(name, "timer")]))))
		if typ := p.Tag("a").Type; typ.Size() != 0 || typ.Kind != project.KindElementary || typ.Name != "Timer" && typ.Name != "Counter" {
			t.Errorf("%s: %+v", name, typ)
		}
	}
	for want, typ := range map[int]project.Type{
		0: {Kind: project.KindElementary, Name: "Foo"}, 1: {Kind: project.KindElementary, Name: "Bool"},
		12: {Kind: project.KindElementary, Name: "String", Length: 10}, 16: {Kind: project.KindSystem, Name: "IEC_TIMER"},
	} {
		if typ.Size() != want {
			t.Errorf("%+v: %d bytes, want %d", typ, typ.Size(), want)
		}
	}
	if size := (project.Type{Kind: project.KindSystem, Name: "Foo"}).Size() + (project.Type{Kind: project.KindStruct}).Size(); size != 0 {
		t.Errorf("%d bytes", size)
	}
}

func TestLimitNames(t *testing.T) {
	// A constant can have the character in its name that a named value has between two.
	p := read(t, text("DATA_BLOCK B"+std+"STRUCT a:Array[0..\"N#1\"] of Int; END_STRUCT; END_DATA_BLOCK"), xmlInput("t.xml", xmlTags("T", xmlConstant("N#1", "Int", "4"))))
	if l := layout(t, p, "B", nil); l.Size != 10 {
		t.Errorf("%+v", l)
	}
	// What is a number is no constant.
	p = read(t, text("DATA_BLOCK B"+std+"STRUCT a:Array[0..N] of Int; b:Array[1..N] of Int; c:Int; END_STRUCT; END_DATA_BLOCK"),
		xmlInput("t.xml", xmlTags("T", xmlConstant("N", "Int", "4")+xmlConstant("0", "Int", "3")+xmlConstant("1", "Int", "2"))))
	if l := layout(t, p, "B", nil); l.Size != 20 {
		t.Errorf("%d bytes", l.Size)
	}
	// Many limits by the names of one long type take a time that grows with the source.
	const n = 20000
	var src strings.Builder
	src.WriteString("TYPE N : Int ( v := 1")
	for i := range n {
		src.WriteString(", v" + strconv.Itoa(i) + " := 1")
	}
	src.WriteString("); END_TYPE DATA_BLOCK B" + std + "STRUCT ")
	for i := range n {
		src.WriteString("m" + strconv.Itoa(i) + ":Array[0..N#v" + strconv.Itoa(n-1) + "] of Bool; ")
	}
	src.WriteString("END_STRUCT; END_DATA_BLOCK")
	start := time.Now()
	if p := read(t, text(src.String())); len(p.Issues) != 0 {
		t.Errorf("%d issues", len(p.Issues))
	}
	if d := time.Since(start); d > 6*time.Second { // 60 ms; it was 7.7 s with a search for each
		t.Errorf("it took %v", d)
	}
}

// A TYPE that is not understood is read once, and not up to the end of a later one.
func TestLeftOutTime(t *testing.T) {
	src := strings.Repeat(strings.Repeat("TYPE a:INT(b:=1 END_TYPE ", 2400)+"TYPE z:INT(b:=1) END_TYPE ", 16)
	start := time.Now()
	if p := read(t, text(src)); len(p.Issues) != 16*2401 {
		t.Errorf("%d issues", len(p.Issues))
	}
	if d := time.Since(start); d > 7*time.Second { // 0.1 s; it was 8.4 s
		t.Errorf("it took %v", d)
	}
}

func TestCanonicalNamedTypes(t *testing.T) {
	a, b := project.Input{Name: "a", Data: []byte("TYPE b : Int ( x := 1 ); END_TYPE")}, project.Input{Name: "b", Data: []byte("TYPE A : Int ( x := 1 ); END_TYPE")}
	one, err1 := read(t, a, b).Canonical()
	two, err2 := read(t, b, a).Canonical()
	if err1 != nil || err2 != nil || string(one) != string(two) || !strings.Contains(string(one), `"namedTypes"`) {
		t.Errorf("%v, %v\n%s\n%s", err1, err2, one, two)
	}
}

const colors = `TYPE
   { PUBLISHED := 'TRUE' }
   nvtColor : usint // of the lamp
   (
      RED := 1, GREEN := 2, "dark blue" := 16#03
   ) := GREEN;
   nvtMode : DInt ( OFF := -1 );
END_TYPE
`

func TestNamedTypes(t *testing.T) {
	src := colors + `DATA_BLOCK B` + std + `STRUCT a:nvtcolor; b:"nvtMode"; c:Array[nvtMode#OFF.."nvtColor"#GREEN] of nvtColor; d:String[nvtColor#RED]; END_STRUCT;
BEGIN a := nvtColor#RED; END_DATA_BLOCK`
	p := read(t, text(src))
	n := p.NamedType("NVTCOLOR")
	if n == nil || n.Name != "nvtColor" || n.Base != "USInt" || n.Default != "GREEN" || n.Pos.Line != 3 || len(n.Attributes) != 1 || len(p.NamedTypes) != 2 || p.NamedType("x") != nil ||
		!slices.Equal(n.Values, []project.NamedValue{{Name: "RED", Value: "1"}, {Name: "GREEN", Value: "2"}, {Name: "dark blue", Value: "16#03"}}) {
		t.Fatalf("%+v", p.NamedTypes)
	}
	if m := p.NamedType("nvtMode"); m.Base != "DInt" || m.Default != "" || m.Values[0].Value != "-1" {
		t.Errorf("%+v", m)
	}
	if a := p.Block("B").Members[0].Type; a.Kind != project.KindElementary || a.Name != "nvtColor" || a.Base() != "USInt" || a.Size() != 1 {
		t.Errorf("%+v", a)
	}
	got, l := place(t, p, "B", nil)
	want := []string{"a 0.0 1", "b 2.0 4", "c[-1] 6.0 1", "c[0] 7.0 1", "c[1] 8.0 1", "c[2] 9.0 1", "d 10.0 3"}
	if l.State != project.StateComputed || !slices.Equal(got, want) || len(p.Issues) != 0 {
		t.Errorf("%v, %v, %v", got, l.Notes, p.Issues)
	}
	if l := layout(t, p, "B", &project.Manifest{Family: project.FamilyS71200}); l.State != project.StateDeclared || l.Notes[0].Reason != project.ReasonFamily {
		t.Errorf("%+v", l)
	}
	// Values of another kind are another mapping.
	q := read(t, text(strings.Replace(src, "usint", "byte", 1)))
	if m := layout(t, q, "B", nil); m.Digest == l.Digest {
		t.Error("another type of the values gives the same digest")
	}
	// The same text twice is one type, and another text is a conflict.
	twice := []project.Input{{Name: "a.nvt", Data: []byte(colors)}, {Name: "b.nvt", Data: []byte(colors)}}
	if p := read(t, twice...); len(p.NamedTypes) != 2 {
		t.Errorf("%+v", p.NamedTypes)
	}
	twice[1].Data = []byte(strings.Replace(colors, "1", "9", 1))
	if _, err := project.Read(twice...); err == nil {
		t.Error("two types of one name")
	}
}

// A TYPE that is not understood is left out whole, with the reason, and what is after it is read.
func TestNamedTypesLeftOut(t *testing.T) {
	const first = "TYPE\n{ Other := 'x' } a : Int ( x := 1 );\n"
	for src, want := range map[string]string{
		"TYPE a : Real ( x := 1 );":                 `an integer or a bit string expected, found "Real" in line 1`,
		"TYPE a : Other ( x := 1 );":                `an integer or a bit string expected, found "Other" in line 1`,
		"TYPE a : Int (0..100);":                    `a name expected, found "0" in line 1`,
		"TYPE a : Int ( x := 1, X := 2 );":          `a second value "X" in line 1`,
		"TYPE a : Int ( x = 1 );":                   `":=" expected, found "=" in line 1`,
		"TYPE a : Int ( x := );":                    `a value expected, found ")" in line 1`,
		"TYPE a : Int ( x := 1 ) := ;":              `a value expected, found ";" in line 1`,
		"TYPE a : Int ( x := 1 )":                   `";" expected, found "END_TYPE" in line 1`,
		first + "b":                                 `":" expected, found "END_TYPE" in line 3`,
		first + "b : Int;":                          `"(" expected, found ";" in line 3`,
		first + ":= 1;":                             `a name expected, found ":=" in line 3`,
		first + "{ A := } c : Int ( x := 1 );":      `a value expected, found "}" in line 3`,
		"TYPE { A := 'x' } a : LReal ( x := 1.0 );": `an integer or a bit string expected, found "LReal" in line 1`,
	} {
		p, err := project.Read(text(src + " END_TYPE;\nDATA_BLOCK B STRUCT m : \"a\"; END_STRUCT; END_DATA_BLOCK"))
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		if len(p.Issues) != 2 || p.Issues[0].Reason != project.ReasonLeftOut || !strings.HasPrefix(p.Issues[0].Text, "TYPE with named values \"a") || !strings.HasSuffix(p.Issues[0].Text, "\": "+want) || p.Issues[0].Pos.Line != 1 ||
			p.Issues[1].Reason != project.ReasonMissingType || len(p.NamedTypes) != 0 || p.NamedType("a") != nil {
			t.Errorf("%s: %v, %v, want %s", src, p.Issues, p.NamedTypes, want)
		}
	}
	// What was left out does not count as a definition.
	p := read(t, text("TYPE a : Int ( x := 1 ); b : Int; END_TYPE TYPE a : Int ( x := 2 ); END_TYPE"))
	if n := p.NamedType("a"); n == nil || n.Values[0].Value != "2" {
		t.Errorf("%+v", p.NamedTypes)
	}
	for src, line := range map[string]int{"\nTYPE a : Int ( x := 1 );\n": 2, "TYPE\n{ A": 2} {
		var e *project.Error
		if _, err := project.Read(text(src)); !errors.As(err, &e) || e.Pos.Line != line {
			t.Errorf("%s: %v", src, err)
		}
	}
	// An attribute that is not known belongs to the type behind it.
	p = read(t, text(first+"{ Second := 'y' } b : Int ( x := 1 ); END_TYPE"))
	if len(p.Issues) != 2 || p.Issues[0].In != "a" || p.Issues[1].In != "b" {
		t.Errorf("%v", p.Issues)
	}
	if _, err := project.Read(text("TYPE a STRUCT x : Int; END_STRUCT END_TYPE\nTYPE A : Int ( x := 1 ); END_TYPE")); !errors.Is(err, project.ErrConflict) || !strings.HasPrefix(err.Error(), "a.db:2") {
		t.Errorf("a structure and a named value type of one name: %v", err)
	}
	// A limit counts each type and value.
	for parts := range 4 {
		if _, err := project.ReadWithin(1000, parts, text("TYPE a : Int ( x := 1, y := 2, z := 3 ); END_TYPE")); err == nil {
			t.Errorf("%d parts are enough", parts)
		}
	}
	// A named value that is not there, or no number, is no limit of an array.
	for _, limit := range []string{"nvtColor#PINK", "nvtColor#\"dark blue\"", "nvtNone#RED"} {
		p := read(t, text(colors+"DATA_BLOCK B"+std+"STRUCT a:Array[0.."+limit+"] of Int; END_STRUCT; END_DATA_BLOCK"))
		if len(p.Issues) != 1 || p.Issues[0].Reason != project.ReasonConstant {
			t.Errorf("%s: %v", limit, p.Issues)
		}
	}
}
