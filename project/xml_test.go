// SPDX-License-Identifier: MIT

package project_test

import (
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

func xmlInput(name, objects string) project.Input {
	return project.Input{Name: name, Data: []byte("\uFEFF<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<Document>\n<Engineering version=\"V18\" />\n" + objects + "\n</Document>\n")}
}

const sections = `<Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5">`

// xmlBlock is a data block with standard access and number 7, its members on line 5
// and after.
func xmlBlock(members string) string { return xmlBlockWith("B", members, "<Number>7</Number>") }

func xmlBlockWith(name, members, attributes string) string {
	return `<SW.Blocks.GlobalDB ID="0"><AttributeList><Interface>` + sections + `<Section Name="Static">` + "\n" + members +
		"\n</Section></Sections></Interface><MemoryLayout>Standard</MemoryLayout><Name>" + name + "</Name>" + attributes + "</AttributeList></SW.Blocks.GlobalDB>"
}

func xmlType(name, members string) string {
	return `<SW.Types.PlcStruct ID="0"><AttributeList><Interface>` + sections + `<Section Name="None">` + members +
		"</Section></Sections></Interface><Name>" + name + "</Name></AttributeList></SW.Types.PlcStruct>"
}

func xmlTags(name, entries string) string {
	return `<SW.Tags.PlcTagTable ID="0"><AttributeList><Name>` + name + `</Name></AttributeList><ObjectList>` + entries + `</ObjectList></SW.Tags.PlcTagTable>`
}

func xmlTag(name, typ, address string) string {
	return `<SW.Tags.PlcTag ID="1" CompositionName="Tags"><AttributeList><DataTypeName>` + typ + `</DataTypeName><LogicalAddress>` + address + `</LogicalAddress><Name>` + name + "</Name></AttributeList></SW.Tags.PlcTag>\n"
}

func xmlConstant(name, typ, value string) string {
	return `<SW.Tags.PlcUserConstant ID="1" CompositionName="UserConstants"><AttributeList><DataTypeName>` + typ + `</DataTypeName><Name>` + name + `</Name><Value>` + value + "</Value></AttributeList></SW.Tags.PlcUserConstant>\n"
}

const everythingXML = `<DocumentInfo><Created>2026-12-30</Created></DocumentInfo>
<SW.Types.PlcStruct ID="0">
  <AttributeList>
    <Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v2"><Section Name="None">
      <Member Name="X" Datatype="Real"><StartValue>1.5</StartValue></Member>
      <Member Name="the y" Datatype="Real"><AttributeList>
        <BooleanAttribute Name="ExternalAccessible" SystemDefined="true">true</BooleanAttribute><BooleanAttribute Name="UserVisible">true</BooleanAttribute>
        <BooleanAttribute Name="ExternalWritable" SystemDefined="true">false</BooleanAttribute>
        <BooleanAttribute Name="SetPoint" SystemDefined="true">false</BooleanAttribute>
      </AttributeList></Member>
      <Member Name="Few" Datatype="Array[0..1] of Int"><Subelement Path="1"><StartValue>5</StartValue></Subelement></Member>
    </Section></Sections></Interface>
    <Name>Point</Name>
  </AttributeList>
</SW.Types.PlcStruct>
<SW.Blocks.GlobalDB ID="0">
  <AttributeList>
    <AutoNumber>true</AutoNumber>
    <HeaderAuthor>Someone</HeaderAuthor><HeaderFamily>Fam</HeaderFamily><HeaderName>Nam</HeaderName><HeaderVersion>1.2</HeaderVersion>
    <Interface>` + sections + `
  <Section Name="Static">
    <Member Name="A" Datatype="Array[-1..1, 0..1] of &quot;POINT&quot;" Remanence="Retain" Accessibility="Public">
      <Comment><MultiLanguageText Lang="de-DE"> </MultiLanguageText><MultiLanguageText Lang="en-US">points &amp; more</MultiLanguageText><MultiLanguageText Lang="nl-NL">punten</MultiLanguageText></Comment>
      <Sections><Section Name="None">
        <Member Name="X" Datatype="Real" /><Member Name="the y" Datatype="Real"><Subelement Path="-1,1"><Comment><MultiLanguageText Lang="en-US">of one</MultiLanguageText></Comment><StartValue>2.5</StartValue></Subelement></Member>
        <Member Name="Few" Datatype="Array[0..1] of Int"><Subelement Path="1,0,1"><StartValue>9</StartValue></Subelement></Member>
      </Section></Sections>
    </Member>
    <Member Name="N" Datatype="Struct" Remanence="NonRetain">
      <Member Name="D" Datatype="Time_Of_Day"><StartValue Informative="true">TOD#12:00:00</StartValue></Member>
      <Member Name="S" Datatype="String[10]" />
      <Member Name="G" Datatype="Array[1..2] of Struct">
        <Member Name="Pos" Datatype="Array[1..3] of Int"><Subelement Path="2,3"><StartValue>23</StartValue></Subelement></Member>
        <Member Name="Same" Datatype="Int"><StartValue>4</StartValue></Member>
      </Member>
    </Member>
    <Member Name="P" Datatype="&quot;Point&quot;"><Sections><Section Name="None"><Member Name="X" Datatype="Real"><StartValue>7.0</StartValue></Member><Member Name="the y" Datatype="Real" /><Member Name="Few" Datatype="Array[0..1] of Int" /></Section></Sections></Member>
    <Member Name="T" Datatype="TON_TIME" Version="1.0"><AttributeList><IntegerAttribute Name="Offset" Informative="true" SystemDefined="true">1024</IntegerAttribute></AttributeList></Member>
  </Section>
</Sections></Interface>
    <MemoryLayout>Standard</MemoryLayout>
    <Name>Everything</Name>
    <Namespace />
    <Number>12</Number>
  </AttributeList>
  <ObjectList>
    <MultilingualText ID="1" CompositionName="Comment"><ObjectList><MultilingualTextItem ID="2" CompositionName="Items"><AttributeList><Culture>en-US</Culture><Text>first
second</Text></AttributeList></MultilingualTextItem></ObjectList></MultilingualText>
    <MultilingualText ID="3" CompositionName="Title"><ObjectList><MultilingualTextItem ID="4" CompositionName="Items"><AttributeList><Culture>en-US</Culture><Text>The block</Text></AttributeList></MultilingualTextItem></ObjectList></MultilingualText>
  </ObjectList>
</SW.Blocks.GlobalDB>
<SW.Blocks.FB ID="0"><AttributeList><Interface><x /></Interface><Name>Motor</Name></AttributeList></SW.Blocks.FB>`

func TestEverythingXML(t *testing.T) {
	p := read(t, xmlInput("e.xml", everythingXML))
	if s := p.Sources[0]; s.Format != project.FormatXML || s.Tool != "V18" {
		t.Errorf("%+v", s)
	}
	var issues []string
	for _, i := range p.Issues {
		issues = append(issues, i.String())
	}
	if want := []string{`e.xml:41: system-type: "Everything" T TON_TIME`, `e.xml:55: left-out: SW.Blocks.FB "Motor"`}; !slices.Equal(issues, want) {
		t.Errorf("issues %q", issues)
	}
	u, b := p.Type("point"), p.Block("everything")
	if u == nil || b == nil {
		t.Fatal("the type or the block is not there")
	}
	if as := u.Members[1].Attributes; len(as) != 1 || as[0] != (project.Attribute{Name: "ExternalWritable", Value: "false"}) {
		t.Errorf("attributes %v: the others are the defaults", as)
	}
	h := b.Header
	if h.Author != "Someone" || h.Family != "Fam" || h.HeaderName != "Nam" || h.Version != "1.2" || h.Title != "The block" || h.Comment != "first\nsecond" ||
		!slices.Equal(h.Attributes, []project.Attribute{{Name: "AutoNumber", Value: "true"}}) {
		t.Errorf("header %+v", h)
	}
	if b.Number != 12 || b.Access != project.AccessStandard || b.Pos.Line != 19 {
		t.Errorf("number %d, access %s, line %d", b.Number, b.Access, b.Pos.Line)
	}
	a, last := b.Members[0], b.Members[3]
	if !a.Retain || a.Comment != "points & more" || a.Pos.Line != 25 || b.Members[1].Retain {
		t.Errorf("%+v", a)
	}
	if v, _ := last.Attribute("version"); v != "1.0" {
		t.Errorf("version %q", v)
	}
	if v, _ := last.Attribute("Offset"); v != "1024" {
		t.Errorf("offset %q", v)
	}
	got := map[string]string{}
	for v := range p.Variables(b) {
		if v.From != project.StartFromNone {
			got[v.Path] = v.Start + " " + string(v.From)
		}
	}
	want := map[string]string{
		`A[-1,1]."the y"`: "2.5 block", "A[1,0].Few[1]": "9 block", "N.D": "TOD#12:00:00 declaration", "N.G[2].Pos[3]": "23 block",
		"N.G[1].Same": "4 declaration", "N.G[2].Same": "4 declaration", "P.X": "7.0 block", "P.Few[1]": "5 type",
	}
	for i := -1; i <= 1; i++ {
		for k := range 2 {
			at := fmt.Sprintf("A[%d,%d]", i, k)
			want[at+".X"] = "1.5 type"
			if i != 1 || k != 0 {
				want[at+".Few[1]"] = "5 type"
			}
		}
	}
	for path, v := range want {
		if got[path] != v {
			t.Errorf("%s starts with %q, want %q", path, got[path], v)
		}
		delete(got, path)
	}
	if len(got) != 0 {
		t.Errorf("other start values: %v", got)
	}
}

// One project in both formats.
func TestBothFormats(t *testing.T) {
	src := read(t, text(`TYPE "Axis" STRUCT Speed : Real := 1.5; On : Bool; END_STRUCT; END_TYPE
DATA_BLOCK "Motor" { S7_Optimized_Access := 'FALSE' } VAR RETAIN Count : Int := 3; END_VAR
VAR Axis : Array[1..2] of "Axis"; Name : String[7]; S : Struct A : Bool; B : Bool; C : Array[0..1, 0..8] of Bool; END_STRUCT; END_VAR
BEGIN Axis[2].Speed := 2.5; END_DATA_BLOCK`))
	x := read(t, xmlInput("t.xml", xmlType("Axis", `<Member Name="Speed" Datatype="Real"><StartValue>1.5</StartValue></Member><Member Name="On" Datatype="Bool" />`)),
		xmlInput("b.xml", xmlBlockWith("Motor", `<Member Name="Count" Datatype="Int" Remanence="Retain"><StartValue>3</StartValue></Member>
<Member Name="Axis" Datatype="Array[1..2] of &quot;Axis&quot;"><Sections><Section Name="None"><Member Name="Speed" Datatype="Real"><Subelement Path="2"><StartValue>2.5</StartValue></Subelement></Member><Member Name="On" Datatype="Bool" /></Section></Sections></Member>
<Member Name="Name" Datatype="String[7]" /><Member Name="S" Datatype="Struct"><Member Name="A" Datatype="Bool" /><Member Name="B" Datatype="Bool" /><Member Name="C" Datatype="Array[0..1, 0..8] of Bool" /></Member>`, "")))
	values := func(p *project.Project) (out []string) {
		for v := range layout(t, p, "Motor", nil).Variables() {
			out = append(out, fmt.Sprint(v.Path, " ", v.Type.Name, v.Type.Length, " ", v.Offset, " ", v.Start, " ", v.From, " ", v.Member.Retain))
		}
		return out
	}
	if a, b := values(src), values(x); len(a) != 26 || !slices.Equal(a, b) {
		t.Errorf("%q\n%q", a, b)
	}
	if a, b := layout(t, src, "Motor", nil).Digest, layout(t, x, "Motor", nil).Digest; a != b || a == "" {
		t.Errorf("digests %q and %q", a, b)
	}
	if len(x.Issues) != 0 {
		t.Errorf("%v", x.Issues)
	}
	// The same block in both formats cannot be compared as text.
	_, err := project.Read(text(`TYPE "Axis" STRUCT Speed : Real; END_STRUCT; END_TYPE`), xmlInput("t.xml", xmlType("Axis", "")))
	if !errors.Is(err, project.ErrConflict) {
		t.Errorf("a type in two formats: %v", err)
	}
}

// A value for all of an array in a type is not taken apart.
func TestStartOfAnArrayInAType(t *testing.T) {
	p := read(t, xmlInput("u.xml", xmlType("U", `<Member Name="x" Datatype="Array[1..2] of Int"><Subelement Path="1"><StartValue>5</StartValue></Subelement></Member>`)),
		xmlInput("b.xml", xmlBlock(`<Member Name="a" Datatype="&quot;U&quot;"><Sections><Section Name="None"><Member Name="x" Datatype="Array[1..2] of Int"><StartValue>[1, 2]</StartValue></Member></Section></Sections></Member>`)))
	for v := range p.Variables(p.Block("B")) {
		if v.From != project.StartFromUnclear {
			t.Errorf("%s starts with %q, %s", v.Path, v.Start, v.From)
		}
	}
	if len(p.Issues) != 1 || p.Issues[0].Reason != project.ReasonStart || p.Issues[0].Member != "a.x" {
		t.Errorf("%v", p.Issues)
	}
}

// A value for all of a member in a type hides those of a type inside it, and not
// the single values that the outer type gives beside it.
func TestWholeInAType(t *testing.T) {
	n := func(path, value string) string {
		return `<Member Name="n" Datatype="Array[1..2] of Int"><Subelement Path="` + path + `"><StartValue>` + value + `</StartValue></Subelement></Member>`
	}
	p := read(t, xmlInput("x.xml", xmlType("W", n("1", "5"))+
		xmlType("V", `<Member Name="w" Datatype="&quot;W&quot;"><StartValue>()</StartValue><Sections><Section Name="None">`+n("2", "6")+`</Section></Sections></Member>`)+
		xmlBlock(`<Member Name="a" Datatype="&quot;V&quot;" />`)))
	var got []string
	for v := range p.Variables(p.Block("B")) {
		got = append(got, fmt.Sprint(v.Path, " ", v.Start, " ", v.From))
	}
	if want := []string{"a.w.n[1]  unclear", "a.w.n[2] 6 type"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// A value for all of a structure hides those that its type gives.
func TestTypeStartsUnderAWhole(t *testing.T) {
	p := read(t, text(`DATA_BLOCK T STRUCT a : "U"; b : "U"; END_STRUCT; BEGIN a := (1); b.x[2] := 6; END_DATA_BLOCK`),
		xmlInput("u.xml", xmlType("U", `<Member Name="x" Datatype="Array[1..2] of Int"><Subelement Path="1"><StartValue>5</StartValue></Subelement></Member>`)))
	var got []string
	for v := range p.Variables(p.Block("T")) {
		got = append(got, fmt.Sprint(v.Path, " ", v.Start, " ", v.From))
	}
	if want := []string{"a.x[1]  unclear", "a.x[2]  unclear", "b.x[1] 5 type", "b.x[2] 6 block"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestIssuesXML(t *testing.T) {
	member := func(name, typ, in string) string {
		return `<Member Name="` + name + `" Datatype="` + typ + `">` + in + "</Member>"
	}
	const one = "<StartValue>1</StartValue>"
	of := func(path string) string { return `<Subelement Path="` + path + `">` + one + "</Subelement>" }
	for name, c := range map[string]struct {
		objects string
		want    []string
	}{
		"attributes": {xmlBlock(`<Member Name="a" Datatype="Int" Remanence="SetInIDB" New="n"><AttributeList><StringAttribute Name="Other">x</StringAttribute></AttributeList><Novelty><x/></Novelty><StartValue ConstantName="C">1</StartValue></Member>`),
			[]string{`5: attribute: "B" a New := 'n'`, `5: attribute: "B" a Other := 'x'`, `5: attribute: "B" a Remanence := 'SetInIDB'`, `5: attribute: "B" a StartValue ConstantName := 'C'`, `5: left-out: "B" a Novelty`}},
		"attribute in a type": {xmlType("U", `<Member Name="a" Datatype="Int" New="n" />`), []string{`4: attribute: "U" a New := 'n'`}},
		"memory layout":       {strings.Replace(xmlBlock(""), "Standard", "Other", 1), []string{`6: attribute: "B" MemoryLayout := 'Other'`}},
		"start values": {xmlBlock(member("a", "Array[1..2] of Int", of("3")+of("1,1")+of("1")+of("1")) + member("b", "Int", of("1")) +
			member("c", "Array[1..2] of &quot;U&quot;", `<Sections><Section Name="None">`+member("d", "Int", one)+"</Section></Sections>")),
			[]string{`5: missing-type: "B" c U`, `5: start: "B" a 1`, `5: start: "B" a[1] 1`, `5: start: "B" a[3] 1`, `5: start: "B" b 1`, `5: start: "B" c.d 1`}},
		"a constant without its value": {xmlBlock(member("a", "Int", `<StartValue ConstantName="K"></StartValue>`) + member("b", "Array[1..2] of Int", `<Subelement Path="1"><StartValue ConstantName="K"> </StartValue></Subelement>`) +
			member("c", "&quot;U&quot;", `<Sections><Section Name="None">`+member("d", "Int", `<StartValue ConstantName="K" />`)+"</Section></Sections>") + member("e", "Int", `<StartValue ConstantName="" />`)),
			[]string{`5: attribute: "B" a StartValue ConstantName := 'K'`, `5: attribute: "B" b StartValue ConstantName := 'K'`, `5: attribute: "B" c.d StartValue ConstantName := 'K'`, `5: attribute: "B" e StartValue ConstantName := ''`,
				`5: missing-type: "B" c U`, `5: start: "B" a the constant 'K' without its value`, `5: start: "B" b the constant 'K' without its value`, `5: start: "B" c.d the constant 'K' without its value`}},
		"objects": {`<SW.Blocks.InstanceDB ID="0"><AttributeList><Name>I</Name></AttributeList><ObjectList><Name>X</Name></ObjectList></SW.Blocks.InstanceDB><SW.Other />`,
			[]string{`4: left-out: SW.Blocks.InstanceDB "I"`, `4: left-out: SW.Other ""`}},
		"tag table": {xmlTags("T", `<SW.Tags.PlcSystemConstant ID="1"><x/></SW.Tags.PlcSystemConstant>`+xmlTag("a", "", "%M0.0")+xmlConstant("c", "&quot;U&quot;", "")),
			[]string{`4: left-out: "T" SW.Tags.PlcSystemConstant`, `4: missing-type: "T" a `, `5: missing-type: "T" c U`}},
		"numbers": {xmlBlockWith("A", member("a", "Int", ""), "<Number>7</Number>") + xmlBlock(member("a", "Int", "")), []string{`4: number: "A" 7`, `6: number: "B" 7`}},
	} {
		p, err := project.Read(xmlInput("x.xml", c.objects))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []string
		for _, i := range p.Issues {
			got = append(got, strings.TrimPrefix(i.String(), "x.xml:"))
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

func TestTags(t *testing.T) {
	good := map[string]string{
		"%I0.1 Bool": "I 0.1", "%QB4 Byte": "Q 4.0", "%QB5 USInt": "Q 5.0", "%MW10 Int": "M 10.0", "%MD20 Real": "M 20.0", "%IW64:P Word": "I 64.0 P", "%Q65535.7:P Bool": "Q 65535.7 P",
		"%T5 Timer": "T5", "%C0 counter": "C0", "%M100.0 LReal": "M 100.0", "%I200.0 &quot;U&quot;": "I 200.0", "%M8.0 Array[0..7] of Bool": "M 8.0", "%QW2 HW_IO": "Q 2.0", "%MD4 Time_Of_Day": "M 4.0",
	}
	bad := []string{
		" Bool", "I0.0 Bool", "% Bool", "%I Bool", "%I0 Bool", "%I0.8 Bool", "%I65536.0 Bool", "%IB Byte", "%IB-1 Byte", "%IB65536 Byte", "%MX0.0 Bool", "%DB1.DBX0.0 Bool", "%E0.0 Bool", "%M0.0:P Bool", "%T Timer", "%T1.0 Timer",
		"%MW0 Bool", "%M0.0 Int", "%MB0 Int", "%MD0 Int", "%M0.1 LReal", "%M0.1 &quot;U&quot;", "%T1 Int", "%M0.0 Timer", "%C1 Timer", "%MW2 Array[0..1] of Int",
	}
	entries := ""
	i := 0
	names := map[string]string{}
	for c, want := range good {
		address, typ, _ := strings.Cut(c, " ")
		names[fmt.Sprint("g", i)] = want
		entries += xmlTag(fmt.Sprint("g", i), typ, address)
		i++
	}
	for k, c := range bad {
		address, typ, _ := strings.Cut(c, " ")
		entries += xmlTag(fmt.Sprint("b", k), typ, address)
	}
	p := read(t, xmlInput("t.xml", xmlTags("Table", entries)), xmlInput("u.xml", xmlType("U", `<Member Name="a" Datatype="Int" />`)))
	for name, want := range names {
		g := p.Tag(strings.ToUpper(name))
		if g == nil || g.State != project.StateGiven {
			t.Errorf("%+v", g)
			continue
		}
		got := fmt.Sprint(string(g.At.Area), " ", g.At.Offset)
		if g.At.Area == project.AreaTimer || g.At.Area == project.AreaCounter {
			got = fmt.Sprint(string(g.At.Area), g.At.Number)
		}
		if g.At.Peripheral {
			got += " P"
		}
		if got != want {
			t.Errorf("%s is at %s, want %s", g.Address, got, want)
		}
	}
	for k, c := range bad {
		if g := p.Tag(fmt.Sprint("b", k)); g.State != project.StateDeclared || g.At != (project.Address{}) {
			t.Errorf("%q: %+v", c, g)
		}
	}
	if len(p.Issues) != len(bad) {
		t.Errorf("%d issues for %d bad addresses: %v", len(p.Issues), len(bad), p.Issues)
	}
	for _, i := range p.Issues {
		if i.Reason != project.ReasonAddress || i.In != "Table" {
			t.Errorf("%s", i)
		}
	}
	p = read(t, xmlInput("t.xml", xmlTags("b", strings.Replace(xmlTag("g", "Int", "%MW0"), "<LogicalAddress>", "<ExternalVisible>true</ExternalVisible><ExternalWritable>false</ExternalWritable><LogicalAddress>", 1))+xmlTags("A", "")))
	if v, _ := p.Tag("g").Attribute("ExternalWritable"); v != "false" || len(p.Tag("g").Attributes) != 1 {
		t.Errorf("%+v", p.Tag("g"))
	}
	if c, err := p.Canonical(); err != nil || strings.Index(string(c), `"name": "A"`) > strings.Index(string(c), `"name": "b"`) || !strings.Contains(string(c), `"area": "M"`) {
		t.Errorf("%s, %v", c, err)
	}
	if p.Tag("other") != nil || p.Constant("other") != nil {
		t.Error("something that is not there")
	}
}

// A limit or a length that is a constant has its value in a tag table.
func TestConstants(t *testing.T) {
	src := text(`DATA_BLOCK T { S7_Optimized_Access := 'FALSE' } STRUCT a : Array["LOW".."High"] of String["LEN"]; END_STRUCT; BEGIN a[2] := 'x'; END_DATA_BLOCK`)
	table := func(low, high, length string) project.Input {
		return xmlInput("c.xml", xmlTags("C", xmlConstant("Low", "Int", low)+xmlConstant("high", "Int", high)+xmlConstant("LEN", "Int", length)))
	}
	p := read(t, src, table("1", "2", "4"))
	got, l := place(t, p, "T", nil)
	if want := []string{"a[1] 0.0 6", "a[2] 6.0 6"}; !slices.Equal(got, want) || l.State != project.StateComputed || len(p.Issues) != 0 {
		t.Errorf("%q, %s, %v", got, l.State, p.Issues)
	}
	if c := p.Constant("low"); c == nil || c.Value != "1" || c.Type.Name != "Int" {
		t.Errorf("%+v", c)
	}
	for _, c := range []struct {
		in     project.Input
		issues int // the array and the start value for it, and the string
	}{{table("x", "2", "4"), 2}, {table("1", "2", "0"), 1}, {table("1", "2", "255"), 1}, {table("1", "2", "n"), 1}} {
		p := read(t, src, c.in)
		if n := len(p.Issues); n != c.issues || layout(t, p, "T", nil).State != project.StateDeclared {
			t.Errorf("issues %v", p.Issues)
		}
	}
	if _, err := project.Read(src, table("3", "2", "4")); !errors.Is(err, project.ErrSyntax) {
		t.Errorf("limits 3..2: %v", err)
	}
	if _, err := project.Read(src, table("1", "134217729", "4")); !errors.Is(err, project.ErrLimit) {
		t.Errorf("too many elements: %v", err)
	}
}

func TestBlockNumbers(t *testing.T) {
	const m = `{"format": "s7-manifest/1", "source": "x", "family": "S7-1500", "blocks": {%s}}`
	const a = `<Member Name="a" Datatype="Int" />`
	p := read(t, xmlInput("x.xml", xmlBlock(a)+xmlBlockWith("C", a, "")))
	if l := layout(t, p, "B", nil); l.Number != 7 || len(l.Notes) != 0 {
		t.Errorf("%+v", l)
	}
	if l := layout(t, p, "C", manifest(t, fmt.Sprintf(m, `"B": {"number": 7}, "C": {"number": 8}`))); l.Number != 8 {
		t.Errorf("%+v", l)
	}
	for blocks, kind := range map[string]error{`"B": {"number": 8}`: project.ErrConflict, `"C": {"number": 7}`: project.ErrManifest} {
		if _, err := p.Layout("B", manifest(t, fmt.Sprintf(m, blocks))); !errors.Is(err, kind) {
			t.Errorf("%s: %v", blocks, err)
		}
	}

	// Two blocks with one number: only a person can say which has it.
	p = read(t, xmlInput("x.xml", xmlBlock(a)+xmlBlockWith("C", a, "<Number>7</Number>")))
	l := layout(t, p, "B", nil)
	if l.Number != 0 || l.State != project.StateComputed || len(l.Notes) != 1 || l.Notes[0].Reason != project.ReasonNumber {
		t.Errorf("%+v", l)
	}
	if l := layout(t, p, "B", manifest(t, fmt.Sprintf(m, `"B": {"number": 7}`))); l.Number != 7 || len(l.Notes) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestProtected(t *testing.T) {
	for _, in := range []project.Input{
		xmlInput("x.xml", xmlBlockWith("B", `<Member Name="a" Datatype="Int" />`, "<IsKnowHowProtected>true</IsKnowHowProtected>")),
		xmlInput("x.xml", xmlBlockWith("B", `<Member Name="a" Datatype="Int" />`, "<IsKnowHowProtected>1</IsKnowHowProtected>")),
		xmlInput("x.xml", xmlBlockWith("B", `<Member Name="a" Datatype="Int" />`, "<IsKnowHowProtected> True </IsKnowHowProtected>")),
		xmlInput("x.xml", xmlBlockWith("B", `<Member Name="a" Datatype="Int" />`, "<IsKnowHowProtected />")),
		text(`DATA_BLOCK B { S7_Optimized_Access := 'FALSE'; IsKnowHowProtected := 'false'; ISKNOWHOWPROTECTED := 'yes' } STRUCT a : Int; END_STRUCT; BEGIN END_DATA_BLOCK`),
		text(`DATA_BLOCK B { S7_Optimized_Access := 'FALSE' } KNOW_HOW_PROTECT STRUCT a : Int; END_STRUCT; BEGIN END_DATA_BLOCK`),
	} {
		if l := layout(t, read(t, in), "B", nil); l.State != project.StateDeclared || len(l.Notes) != 1 || l.Notes[0].Reason != project.ReasonProtected {
			t.Errorf("%+v", l)
		}
	}
	in := xmlInput("x.xml", xmlBlockWith("B", `<Member Name="a" Datatype="Int" />`, "<IsKnowHowProtected>False</IsKnowHowProtected>"))
	if l := layout(t, read(t, in), "B", nil); l.State != project.StateComputed {
		t.Errorf("not protected: %+v", l)
	}
}

func TestSameTwiceXML(t *testing.T) {
	block, types, table := xmlBlock(`<Member Name="a" Datatype="Int" Other="x" />`), xmlType("U", ""), xmlTags("T", xmlTag("a", "Bool", "%M0.0")+xmlConstant("c", "Int", "1"))
	p := read(t, xmlInput("1.xml", block+types+table), xmlInput("2.xml", "<DocumentInfo />"+table+types+block))
	if len(p.Blocks) != 1 || len(p.Types) != 1 || len(p.Tables) != 1 || len(p.Issues) != 1 {
		t.Errorf("%+v", p)
	}
	for _, other := range []string{
		xmlBlock(""), xmlType("u", " "), xmlTags("t", ""),
		xmlTags("Other", xmlTag("A", "Int", "%MW0")), xmlTags("Other", xmlConstant("C", "Int", "2")),
	} {
		if _, err := project.Read(xmlInput("1.xml", block+types+table), xmlInput("2.xml", other)); !errors.Is(err, project.ErrConflict) || !strings.HasPrefix(err.Error(), "2.xml:") {
			t.Errorf("%s: %v", other, err)
		}
	}
}

var xmlErrors = map[string]string{
	"no document":          `<Other />`,
	"nothing":              `<`,
	"no end":               `<Document>`,
	"text":                 `<Document>x</Document>`,
	"something after":      `<Document></Document><Document></Document>`,
	"text after":           `<Document></Document>x`,
	"document type":        `<!DOCTYPE Document [<!ENTITY a "b">]><Document></Document>`,
	"entity":               `<Document>&a;</Document>`,
	"encoding":             `<?xml version="1.0" encoding="utf-16"?><Document></Document>`,
	"no name":              doc(xmlBlockWith("", "", "")),
	"space for a name":     doc(xmlBlockWith(" ", "", "")),
	"two names":            doc(xmlBlockWith("a<x/>", "", "")),
	"quote in a name":      doc(xmlBlockWith("a&quot;b", "", "")),
	"no name element":      doc(`<SW.Blocks.GlobalDB><AttributeList><Interface>` + sections + `</Sections></Interface></AttributeList></SW.Blocks.GlobalDB>`),
	"no interface":         doc(`<SW.Types.PlcStruct><AttributeList><Name>a</Name></AttributeList></SW.Types.PlcStruct>`),
	"two interfaces":       doc(xmlBlockWith("a", "", "<Interface />")),
	"other interface":      doc(strings.Replace(xmlBlock(""), "Interface/v5", "Interface/v99", 1)),
	"no namespace":         doc(strings.Replace(xmlBlock(""), " xmlns=", " x=", 1)),
	"other section":        doc(strings.Replace(xmlBlock(""), "Static", "Input", 1)),
	"no section":           doc(strings.Replace(xmlBlock(""), `<Section Name="Static">`, `<Section Name="Static"></Section><Other>`, 1)),
	"no section, closed":   doc(strings.Replace(xmlBlock(""), `<Section Name="Static">`, `<Other /><Section Name="Static">`, 1)),
	"base class":           doc(xmlBlock(`<Sections><Section Name="None"><Member Name="z" Datatype="Int" /></Section></Sections><Member Name="a" Datatype="Int" />`)),
	"section of a class":   doc(strings.Replace(xmlBlock(""), `<Section Name="Static">`, `<Section Name="Base"></Section><Section Name="Static">`, 1)),
	"path with a letter":   doc(xmlBlock(`<Member Name="s" Datatype="Int"><Subelement Path="1;a" /></Member>`)),
	"no member":            doc(xmlBlock(`<Other />`)),
	"member without name":  doc(xmlBlock(`<Member Datatype="Int" />`)),
	"member without type":  doc(xmlBlock(`<Member Name="a" />`)),
	"type":                 doc(xmlBlock(`<Member Name="a" Datatype="Int;" />`)),
	"array":                doc(xmlBlock(`<Member Name="a" Datatype="Array[2..1] of Int" />`)),
	"two members":          doc(xmlBlock(`<Member Name="a" Datatype="Int" /><Member Name="A" Datatype="Int" />`)),
	"two in a structure":   doc(xmlBlock(`<Member Name="s" Datatype="Struct"><Member Name="a" Datatype="Int" /><Member Name="A" Datatype="Int" /></Member>`)),
	"members in a number":  doc(xmlBlock(`<Member Name="s" Datatype="Int"><Member Name="a" Datatype="Int" /></Member>`)),
	"overlay":              doc(xmlBlock(`<Member Name="s" Datatype="Int"><AttributeList><StringAttribute Name="At">a</StringAttribute></AttributeList></Member>`)),
	"attribute":            doc(xmlBlock(`<Member Name="s" Datatype="Int"><AttributeList><StringAttribute Name="b"><x/></StringAttribute></AttributeList></Member>`)),
	"path":                 doc(xmlBlock(`<Member Name="s" Datatype="Int"><Subelement Path="1,a" /></Member>`)),
	"start value":          doc(xmlBlock(`<Member Name="s" Datatype="Int"><StartValue><x /></StartValue></Member>`)),
	"element value":        doc(xmlBlock(`<Member Name="s" Datatype="Array[1..1] of Int"><Subelement Path="1"><StartValue><x /></StartValue></Subelement></Member>`)),
	"comment":              doc(xmlBlock(`<Member Name="s" Datatype="Int"><Comment><MultiLanguageText><x /></MultiLanguageText></Comment></Member>`)),
	"number":               doc(xmlBlockWith("a", "", "<Number>0</Number>")),
	"large number":         doc(xmlBlockWith("a", "", "<Number>65536</Number>")),
	"number with elements": doc(xmlBlockWith("a", "", "<Number><x /></Number>")),
	"layout with elements": doc(xmlBlockWith("a", "", "<MemoryLayout><x /></MemoryLayout>")),
	"table without name":   doc(`<SW.Tags.PlcTagTable />`),
	"tag without name":     doc(xmlTags("T", `<SW.Tags.PlcTag />`)),
	"structure as a tag":   doc(xmlTags("T", xmlTag("a", "Struct", "%M0.0"))),
	"type of a tag":        doc(xmlTags("T", xmlTag("a", "[", "%M0.0"))),
	"address":              doc(xmlTags("T", xmlTag("a", "Int", "<x />"))),
	"name of an object":    doc(`<SW.Blocks.FC><AttributeList><Name><x /></Name></AttributeList></SW.Blocks.FC>`),
}

func doc(objects string) string { return "<Document>" + objects + "</Document>" }

func TestSyntaxErrorsXML(t *testing.T) {
	for name, src := range xmlErrors {
		p, err := project.Read(project.Input{Name: "x.xml", Data: []byte(src)})
		var e *project.Error
		if p != nil || !errors.Is(err, project.ErrSyntax) || !errors.As(err, &e) || e.Pos.Line < 1 || e.Pos.Line > 3 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLimitsXML(t *testing.T) {
	nested := func(n int) string {
		return xmlBlock(strings.Repeat(`<Member Name="s" Datatype="Struct">`, n) + `<Member Name="x" Datatype="Int" />` + strings.Repeat("</Member>", n))
	}
	member := func(name, in string) string {
		return xmlBlock(`<Member Name="` + name + `" Datatype="Int">` + in + "</Member>")
	}
	name, value := strings.Repeat("n", project.MaxName), strings.Repeat("7", project.MaxText)
	for what, c := range map[string][2]string{
		"depth":    {nested(project.MaxDepth - 1), nested(project.MaxDepth)},
		"elements": {strings.Repeat("<a>", 255) + strings.Repeat("</a>", 255), strings.Repeat("<a>", 256) + strings.Repeat("</a>", 256)},
		"name":     {member(name, ""), member(name+"n", "")},
		"value":    {member("a", "<StartValue>"+value+"</StartValue>"), member("a", "<StartValue>"+value+"7</StartValue>")},
		"type":     {member("a", ""), xmlBlock(`<Member Name="a" Datatype="Int` + strings.Repeat(" ", project.MaxText) + `" />`)},
		"tag":      {`<a b="` + strings.Repeat("c", 1<<20-20) + `" />`, `<a b="` + strings.Repeat("c", 1<<20) + `" />`},
		"text":     {"<DocumentInfo>" + strings.Repeat("c", 1<<20-20) + "</DocumentInfo>", "<DocumentInfo>" + strings.Repeat("c", 1<<20+20) + "</DocumentInfo>"},
	} {
		if _, err := project.Read(xmlInput("x.xml", c[0])); err != nil {
			t.Errorf("%s, within: %v", what, err)
		}
		if _, err := project.Read(xmlInput("x.xml", c[1])); !errors.Is(err, project.ErrLimit) {
			t.Errorf("%s, over: %v", what, err)
		}
	}
	// Everything that takes memory counts.
	for what, src := range map[string]string{
		"objects":    strings.Repeat("<a />", 101),
		"members":    xmlBlock(strings.Repeat(`<Member Name="a" Datatype="Int" />`, 101)),
		"attributes": xmlBlockWith("a", "", strings.Repeat("<a>1</a>", 101)),
		"of members": member("a", "<AttributeList>"+strings.Repeat(`<a Name="Offset">1</a>`, 101)+"</AttributeList>"),
		"starts":     member("a", strings.Repeat(`<Sections><Section><Member Name="a" Datatype="Int"><StartValue>1</StartValue></Member></Section></Sections>`, 40)),
		"tags":       xmlTags("T", strings.Repeat(xmlTag("a", "Int", "%MW0"), 101)),
		"dimensions": xmlBlock(strings.Repeat(`<Member Name="a" Datatype="Array[1..1,1..1,1..1,1..1] of Int" />`, 21)),
	} {
		if _, err := project.ReadWithin(1<<20, 100, xmlInput("x.xml", src)); !errors.Is(err, project.ErrLimit) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// A path has the names of all that a value is in: short values can have long paths.
	in := xmlInput("x.xml", member(name, `<Sections><Section><Member Name="`+name+`" Datatype="Array[0..999] of Int">`+strings.Repeat(`<Subelement Path="1"><StartValue>1</StartValue></Subelement>`, 1000)+"</Member></Section></Sections>"))
	if _, err := project.ReadWithin(len(in.Data), 1<<20, in); !errors.Is(err, project.ErrLimit) || !strings.Contains(err.Error(), "paths") {
		t.Errorf("paths: %v", err)
	}
}

// Exports of real projects, by TIA Portal V16 and V18.
func TestRealExportsXML(t *testing.T) {
	folder := func(name string) (in []project.Input) {
		files, err := os.ReadDir(path.Join(exportsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if path.Ext(f.Name()) == ".xml" {
				in = append(in, input(t, exportsDir, name+"/"+f.Name()))
			}
		}
		return in
	}
	in := folder("Smart_Factory")
	p := read(t, in...)
	if len(p.Types) != 3 || len(p.Blocks) != 4 || len(p.Tables) != 3 {
		t.Fatalf("%d types, %d blocks, %d tables", len(p.Types), len(p.Blocks), len(p.Tables))
	}
	for _, i := range p.Issues {
		if s := i.String(); !strings.HasSuffix(s, `left-out: SW.Blocks.InstanceDB "DB_FB_Coveyor_0"`) && !strings.HasSuffix(s, `"Data" timers TON_TIME`) && !strings.HasSuffix(s, "udt_StoreRowBoxType") {
			t.Errorf("%s", s)
		}
	}
	// Counted in the text, without the reader.
	tags := 0
	for _, f := range in {
		tags += strings.Count(string(f.Data), "<LogicalAddress>")
	}
	given := 0
	for _, table := range p.Tables {
		for _, g := range table.Tags {
			if g.State != project.StateGiven || !regexp.MustCompile(`^%(I|Q)(\d+\.[0-7]|W\d+)$`).MatchString(g.Address) {
				t.Errorf("%+v", g)
			}
			given++
		}
	}
	if given != tags || tags == 0 {
		t.Errorf("%d of %d tags", given, tags)
	}
	l := layout(t, p, "DB_DI", nil)
	if n := len(slices.Collect(l.Variables())); l.Number != 1 || l.State != project.StateComputed || n != 51 || l.Size != 7 {
		t.Errorf("DB%d, %s, %d values, %d bytes", l.Number, l.State, n, l.Size)
	}
	b := p.Block("Data")
	starts := map[string]string{}
	for v := range p.Variables(b) {
		if v.From == project.StartFromBlock {
			starts[v.Path] = v.Start
		}
	}
	if len(starts) != 1 || starts["fifo_boxes.Entrada.longitud"] != "31" {
		t.Errorf("start values of the block: %v", starts)
	}

	p = read(t, folder("PS2001-pal-software")...)
	if len(p.Types) != 3 || len(p.Blocks) != 1 || len(p.Tables) != 1 || len(p.Tables[0].Tags) != 28 || len(p.Issues) != 0 {
		t.Fatalf("%d types, %d blocks, %d tables, issues %v", len(p.Types), len(p.Blocks), len(p.Tables), p.Issues)
	}
	if g := p.Tag("_SysSignals01"); g == nil || g.At != (project.Address{Area: project.AreaMemory}) || g.Type.Name != "Byte" || !strings.HasPrefix(g.Comment, "System signals byte 01") {
		t.Errorf("%+v", g)
	}
	b = p.Block("DB38151_Dy_SubTimeEventRTC")
	if b.Number != 38151 || b.Access != project.AccessOptimized || b.Author != "M_Gledhill" || !strings.HasPrefix(b.Title, "Dynamic DB [SUBROUTINE]") {
		t.Errorf("%+v", b.Header)
	}
	// A type gives values to the members of a type in it.
	if u := p.Type("UT21001_Dy_SysData"); len(u.Starts) != 4 || u.Starts[0].Path != "revInfo.REV_BLOCK" || u.Starts[0].Text != "'UT21001'" {
		t.Errorf("%+v", u.Starts)
	}
}

func TestDamagedXML(t *testing.T) {
	tokens := regexp.MustCompile(`\w+|\s+|.`).FindAllString(string(xmlInput("", everythingXML).Data), -1)
	refused := 0
	for i, token := range tokens {
		others := []string{"", token + token, "<", ">", "/", "\"", "&", "1", "Member", "Sections", "Struct", "\x00"}
		for k := i % 6; k < len(others); k += 6 { // two for each token, every one in turn
			tokens[i] = others[k]
			if !checkRead(t, project.Input{Name: "x", Data: []byte(strings.Join(tokens, ""))}) {
				refused++
			}
		}
		tokens[i] = token
	}
	if refused < 500 {
		t.Errorf("%d files refused", refused)
	}
}

// A restriction that is there for one use of a type, or for one element of an array,
// has no place in the model. It is among the issues: a value that must not be written
// would look like one that can.
func TestRestrictionsLeftOut(t *testing.T) {
	list := func(name, value string) string {
		kind := "BooleanAttribute"
		if name == "Offset" {
			kind = "IntegerAttribute"
		}
		return `<AttributeList><` + kind + ` Name="` + name + `">` + value + `</` + kind + `></AttributeList>`
	}
	read := func(t *testing.T, member string) *project.Project {
		t.Helper()
		src := `<?xml version="1.0" encoding="utf-8"?><Document><Engineering version="V18" /><SW.Blocks.GlobalDB ID="0"><AttributeList><Interface>` +
			`<Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static">` + member + `</Section></Sections></Interface>` +
			`<MemoryLayout>Standard</MemoryLayout><Name>B</Name><Number>5</Number></AttributeList></SW.Blocks.GlobalDB></Document>`
		p, err := project.Read(project.Input{Name: "b.xml", Data: []byte(src)}, project.Input{Name: "u.udt", Data: []byte("TYPE U STRUCT a : Int; b : V; END_STRUCT END_TYPE TYPE V STRUCT c : Int; END_STRUCT END_TYPE")})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	use := func(in string) string {
		return `<Member Name="M" Datatype="&quot;U&quot;"><Sections><Section Name="None">` + in + `</Section></Sections></Member>`
	}
	const a, b = `<Member Name="a" Datatype="Int" />`, `<Member Name="b" Datatype="&quot;V&quot;" />`
	element := func(in string) string {
		return `<Member Name="N" Datatype="Array[0..1] of Int"><Subelement Path="1">` + in + `</Subelement></Member>`
	}
	for name, test := range map[string]struct{ member, at, text string }{
		"a use of a type":      {use(`<Member Name="a" Datatype="Int">` + list("ExternalWritable", "false") + `</Member>` + b), "M.a", "only here: ExternalWritable := 'false'"},
		"a type in it":         {use(a + `<Member Name="b" Datatype="&quot;V&quot;"><Sections><Section Name="None"><Member Name="c" Datatype="Int">` + list("ExternalAccessible", "false") + `</Member></Section></Sections></Member>`), "M.b.c", "only here: ExternalAccessible := 'false'"},
		"one element":          {element(list("ExternalWritable", "false")), "N", "only here: ExternalWritable := 'false'"},
		"read only for a user": {element(list("UserReadOnly", "true")), "N", "only here: UserReadOnly := 'true'"},
		"the default of a use": {use(`<Member Name="a" Datatype="Int">` + list("ExternalWritable", "true") + `</Member>` + b), "", ""},
		"the default of one":   {element(list("ExternalWritable", "true")), "", ""},
		"an offset":            {use(`<Member Name="a" Datatype="Int">` + list("Offset", "16") + `</Member>` + b), "", ""},
		"a member has its own": {`<Member Name="N" Datatype="Int">` + list("ExternalWritable", "false") + `</Member>`, "", ""},
	} {
		p := read(t, test.member)
		if test.text == "" {
			if len(p.Issues) != 0 {
				t.Errorf("%s: %v", name, p.Issues)
			}
			continue
		}
		if len(p.Issues) != 1 || p.Issues[0].In != "B" || p.Issues[0].Member != test.at || p.Issues[0].Reason != project.ReasonAttribute || p.Issues[0].Text != test.text {
			t.Errorf("%s: %+v", name, p.Issues)
		}
	}
}

// Invalid or excessive element-level restriction metadata must stop parsing,
// rather than leave a partially understood project available to the generator.
func TestArrayElementRestrictionErrors(t *testing.T) {
	element := func(contents string) project.Input {
		return xmlInput("array.xml", xmlBlock(`<Member Name="`+strings.Repeat("n", project.MaxName)+`" Datatype="Array[0..1] of Int"><Subelement Path="1"><AttributeList>`+contents+`</AttributeList></Subelement></Member>`))
	}
	if p, err := project.Read(element(`<IntegerAttribute Name="At">0</IntegerAttribute>`)); p != nil || !errors.Is(err, project.ErrSyntax) {
		t.Errorf("ambiguous restriction metadata: %v", err)
	}
	in := element(strings.Repeat(`<BooleanAttribute Name="ExternalWritable">false</BooleanAttribute>`, 100))
	if p, err := project.ReadWithin(len(in.Data), 1<<20, in); p != nil || !errors.Is(err, project.ErrLimit) {
		t.Errorf("excessive restriction metadata: %v", err)
	}
}
