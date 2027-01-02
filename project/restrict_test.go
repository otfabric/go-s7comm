// SPDX-License-Identifier: MIT

package project_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

// A restriction, or something that can be one, is never dropped without a word: in each
// place of a data block and of a type in an XML export it is an attribute of the model,
// or an issue, or the file is refused. Whoever makes writes from a project relies on it.
func TestRestrictionNeverDropped(t *testing.T) {
	const (
		no   = ` ExternalWritable="false"`
		list = `<AttributeList><BooleanAttribute Name="ExternalWritable">false</BooleanAttribute></AttributeList>`
	)
	member := func(attr, in string) string { return `<Member Name="a" Datatype="Int"` + attr + `>` + in + `</Member>` }
	use := func(in string) string {
		return `<Member Name="M" Datatype="&quot;U&quot;"><Sections>` + in + `</Sections></Member>`
	}
	none := func(in string) string { return use(`<Section Name="None">` + in + `</Section>`) }
	array := func(attr, in string) string {
		return `<Member Name="N" Datatype="Array[0..1] of Int"><Subelement Path="1"` + attr + `>` + in + `</Subelement></Member>`
	}
	group := func(in string) string { return `<Member Name="s" Datatype="Struct">` + in + `</Member>` }
	inBlock := func(attributes string) string {
		return xmlBlockWith("B", member("", ""), "<Number>7</Number>"+attributes)
	}
	u := xmlType("U", member("", "")+group(member("", "")))
	objectList := func(objects, text, item, culture, leaf string) string {
		return strings.Replace(inBlock(""), "</SW.Blocks.GlobalDB>", `<ObjectList`+objects+`><MultilingualText ID="1" CompositionName="Comment"`+text+`><ObjectList><MultilingualTextItem ID="2" CompositionName="Items"`+item+
			`><AttributeList><Culture`+culture+`>en-US</Culture><Text`+leaf+`>c</Text></AttributeList></MultilingualTextItem></ObjectList></MultilingualText></ObjectList></SW.Blocks.GlobalDB>`, 1)
	}
	for name, objects := range map[string]string{
		"a member":                              xmlBlock(member("", list)),
		"a member, as an XML attribute":         xmlBlock(member(no, "")),
		"in a structure":                        xmlBlock(group(member("", list))),
		"in a structure, as an XML attribute":   xmlBlock(group(member(no, ""))),
		"of a structure":                        xmlBlock(group(list + member("", ""))),
		"in a use of a type":                    xmlBlock(none(member("", list))),
		"in a use, as an XML attribute":         xmlBlock(none(member(no, ""))),
		"in a use, both ways":                   xmlBlock(none(member(no, `<AttributeList></AttributeList>`))),
		"in a use, in a structure":              xmlBlock(none(group(member("", list)))),
		"in a use, in a structure, attribute":   xmlBlock(none(group(member(no, "")))),
		"in a use, of a structure, attribute":   xmlBlock(none(`<Member Name="s" Datatype="Struct"` + no + `></Member>`)),
		"in a use in a use":                     xmlBlock(none(strings.Replace(none(member(no, "")), `"M"`, `"a"`, 1))),
		"in a use in an array element":          xmlBlock(none(strings.Replace(array("", list), `"N"`, `"a"`, 1))),
		"in a use, beside the section":          xmlBlock(use(list + `<Section Name="None">` + member("", "") + `</Section>`)),
		"in a use, of the section":              xmlBlock(use(`<Section Name="None"` + no + `>` + member("", "") + `</Section>`)),
		"in a use, in the section":              xmlBlock(use(`<Section Name="None">` + list + member("", "") + `</Section>`)),
		"in a use, of the sections":             xmlBlock(strings.Replace(none(member("", "")), "<Sections>", "<Sections"+no+">", 1)),
		"of an element":                         xmlBlock(array("", list)),
		"of an element, as an XML attribute":    xmlBlock(array(no, "")),
		"of an element, in something unknown":   xmlBlock(array("", `<Restrictions>`+list+`</Restrictions>`)),
		"of a list":                             xmlBlock(member("", `<AttributeList`+no+`></AttributeList>`)),
		"of an entry of a list":                 xmlBlock(member("", `<AttributeList><BooleanAttribute Name="Offset"`+no+`>8</BooleanAttribute></AttributeList>`)),
		"an entry without a name":               xmlBlock(member("", `<AttributeList><ExternalWritable>false</ExternalWritable></AttributeList>`)),
		"an entry without a value":              xmlBlock(member("", `<AttributeList><BooleanAttribute Name="ExternalWritable"></BooleanAttribute></AttributeList>`)),
		"in something unknown in a member":      xmlBlock(member("", `<Restrictions>`+list+`</Restrictions>`)),
		"in something unknown in a use":         xmlBlock(none(member("", `<Restrictions>`+list+`</Restrictions>`))),
		"of the section":                        strings.Replace(xmlBlock(member("", "")), `<Section Name="Static"`, `<Section Name="Static"`+no, 1),
		"of the sections":                       strings.Replace(xmlBlock(member("", "")), `<Sections `, `<Sections`+no+` `, 1),
		"of the data block":                     inBlock("<IsWriteProtectedInAS>true</IsWriteProtectedInAS>"),
		"of the data block, without a value":    inBlock("<IsWriteProtectedInAS></IsWriteProtectedInAS>"),
		"of the data block, unknown":            inBlock("<IsLockedForOthers>true</IsLockedForOthers>"),
		"of the data block, unknown, no value":  inBlock("<IsLockedForOthers />"),
		"of the data block, beside its list":    strings.Replace(inBlock(""), "</SW.Blocks.GlobalDB>", "<Restrictions>"+list+"</Restrictions></SW.Blocks.GlobalDB>", 1),
		"of the data block, among its objects":  strings.Replace(inBlock(""), "</SW.Blocks.GlobalDB>", "<ObjectList><Restrictions>"+list+"</Restrictions></ObjectList></SW.Blocks.GlobalDB>", 1),
		"of a type, unknown":                    strings.Replace(xmlType("V", member("", "")), "<Name>V", "<IsLockedForOthers>true</IsLockedForOthers><Name>V", 1),
		"of a type, a use in it, XML attribute": xmlType("V", none(member(no, ""))),
		// The containers of a data block and of a type.
		"the block element":             strings.Replace(inBlock(""), `<SW.Blocks.GlobalDB `, `<SW.Blocks.GlobalDB`+no+` `, 1),
		"the list of the block":         strings.Replace(inBlock(""), `<AttributeList>`, `<AttributeList`+no+`>`, 1),
		"the interface":                 strings.Replace(inBlock(""), `<Interface>`, `<Interface`+no+`>`, 1),
		"the name":                      strings.Replace(inBlock(""), `<Name>`, `<Name`+no+`>`, 1),
		"the number":                    strings.Replace(inBlock(""), `<Number>`, `<Number`+no+`>`, 1),
		"the memory layout":             strings.Replace(inBlock(""), `<MemoryLayout>`, `<MemoryLayout`+no+`>`, 1),
		"a header":                      inBlock(`<HeaderAuthor` + no + `>x</HeaderAuthor>`),
		"a header without a value":      inBlock(`<HeaderAuthor` + no + `></HeaderAuthor>`),
		"an attribute of the block":     inBlock(`<AutoNumber` + no + `>true</AutoNumber>`),
		"a second language":             inBlock(`<ProgrammingLanguage>DB</ProgrammingLanguage><ProgrammingLanguage>F_DB</ProgrammingLanguage>`),
		"a second memory layout":        inBlock(`<MemoryLayout>Standard</MemoryLayout>`),
		"the objects":                   objectList(no, "", "", "", ""),
		"a text among the objects":      objectList("", no, "", "", ""),
		"an item of a text":             objectList("", "", no, "", ""),
		"the culture":                   objectList("", "", "", no, ""),
		"the text itself":               objectList("", "", "", "", no),
		"a list in a comment":           strings.Replace(objectList("", "", "", "", ""), "<Culture>", `<BooleanAttribute Name="ExternalWritable">false</BooleanAttribute><Culture>`, 1),
		"another object with that name": strings.Replace(objectList("", "", "", "", ""), "MultilingualText ", "Restriction ", 1),
		"the comment of a member":       xmlBlock(member("", `<Comment`+no+`><MultiLanguageText Lang="en-US">c</MultiLanguageText></Comment>`)),
		"a text of that comment":        xmlBlock(member("", `<Comment><MultiLanguageText Lang="en-US"`+no+`>c</MultiLanguageText></Comment>`)),
		"a list in that comment":        xmlBlock(member("", `<Comment>`+list+`</Comment>`)),
		"a list in one of an element":   xmlBlock(array("", `<Comment>`+list+`</Comment>`)),
		"the comment of an element":     xmlBlock(array("", `<Comment`+no+`></Comment>`)),
		"a start value":                 xmlBlock(member("", `<StartValue`+no+`>1</StartValue>`)),
		"a list in the supervision":     xmlBlock(member("", `<AssignedProDiagFB>`+list+`</AssignedProDiagFB>`)),
		"the supervision":               xmlBlock(member("", `<AssignedProDiagFB`+no+`></AssignedProDiagFB>`)),
		"a name of another namespace":   xmlBlock(member(` xmlns:o="other" o:Name="x"`, "")),
		"a path of another namespace":   xmlBlock(array(` xmlns:o="other" o:Path="x"`, "")),
		"the type element":              strings.Replace(xmlType("V", member("", "")), `<SW.Types.PlcStruct `, `<SW.Types.PlcStruct`+no+` `, 1),
		"the list of a type":            strings.Replace(xmlType("V", member("", "")), `<AttributeList>`, `<AttributeList`+no+`>`, 1),
		"the interface of a type":       strings.Replace(xmlType("V", member("", "")), `<Interface>`, `<Interface`+no+`>`, 1),
		"the name of a type":            strings.Replace(xmlType("V", member("", "")), `<Name>`, `<Name`+no+`>`, 1),
		"beside the list of a type":     strings.Replace(xmlType("V", member("", "")), "</SW.Types.PlcStruct>", list+"<Other /></SW.Types.PlcStruct>", 1),
		"a member of a type":            xmlType("V", member("", list)),
	} {
		in := "B"
		if strings.HasPrefix(objects, "<SW.Types") {
			in = "V"
		}
		p, err := project.Read(xmlInput("b.xml", u+objects))
		if err != nil {
			continue
		}
		// Most of these uses list only the member with the restriction. That is an issue of
		// its own (TestUses), and it must not stand in for the one that is asked for.
		p.Issues = slices.DeleteFunc(p.Issues, func(i project.Issue) bool { return i.Reason == project.ReasonOtherType })
		// It has to be said of that data block or type, and of no other one.
		if n := issuesIn(p, in); n != len(p.Issues) || n == 0 && !hasAttribute(p, in) {
			t.Errorf("%s: %d of %d issues are in %s: %v", name, n, len(p.Issues), in, p.Issues)
		}
	}
	// Of the file: it can be about each of them.
	for name, in := range map[string]project.Input{
		"the document": {Name: "b.xml", Data: bytes.Replace(xmlInput("", u).Data, []byte("<Document>"), []byte("<Document"+no+">"), 1)},
		"the version":  {Name: "b.xml", Data: bytes.Replace(xmlInput("", u).Data, []byte("<Engineering "), []byte("<Engineering"+no+" "), 1)},
	} {
		p, err := project.Read(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Issues) != 1 || p.Issues[0].In != "" || p.Issues[0].Reason != project.ReasonAttribute {
			t.Errorf("%s: %v", name, p.Issues)
		}
	}
	// What says that there is none gives no issue, or no export would be without one.
	p, err := project.Read(xmlInput("b.xml", u+xmlBlock(none(member(` Accessibility="Public" Remanence="NonRetain"`, `<AttributeList><BooleanAttribute Name="ExternalWritable" SystemDefined="true">true</BooleanAttribute></AttributeList>`)+group(member("", "")))+array("", `<Comment Informative="true"><MultiLanguageText Lang="en-US">c</MultiLanguageText></Comment><StartValue>1</StartValue>`))))
	if err != nil || len(p.Issues) > 0 || hasAttribute(p, "B") {
		t.Errorf("nothing is restricted: %v, %+v", err, p)
	}
}

// issuesIn counts the issues that are said of a data block or type.
func issuesIn(p *project.Project, name string) (n int) {
	for _, i := range p.Issues {
		if i.In == name {
			n++
		}
	}
	return n
}

// hasAttribute says whether something of that data block or type has one of the two
// restrictions of the test as an attribute, which is where package gen looks. Another
// attribute does not count: nobody knows that it restricts something.
func hasAttribute(p *project.Project, name string) bool {
	has := func(as []project.Attribute) bool {
		return slices.ContainsFunc(as, func(a project.Attribute) bool {
			return a.Name == "ExternalWritable" && a.Value != "true" || a == project.Attribute{Name: "IsWriteProtectedInAS", Value: "true"}
		})
	}
	var in func(ms []project.Member) bool
	in = func(ms []project.Member) bool {
		return slices.ContainsFunc(ms, func(m project.Member) bool { return has(m.Attributes) || in(m.Type.Members) })
	}
	return slices.ContainsFunc(p.Blocks, func(b project.DataBlock) bool { return b.Name == name && (has(b.Attributes) || in(b.Members)) }) ||
		slices.ContainsFunc(p.Types, func(u project.UserType) bool { return u.Name == name && (has(u.Attributes) || in(u.Members)) })
}

// The limit of parts ends the read wherever it is reached, also between an unknown
// thing and its issue: there is no project that has only some of them.
func TestRestrictionLimit(t *testing.T) {
	const (
		no   = ` Other="x"`
		list = `<AttributeList` + no + `><BooleanAttribute Name="ExternalWritable"` + no + `>false</BooleanAttribute></AttributeList>`
	)
	in := xmlInput("b.xml", strings.Replace(strings.Replace(xmlBlockWith("B",
		`<Member Name="a" Datatype="Int"`+no+`>`+list+`</Member>`+
			`<Member Name="N" Datatype="Array[0..1] of Int"><Subelement Path="1"`+no+`>`+list+`<Other /></Subelement></Member>`+
			`<Member Name="M" Datatype="&quot;U&quot;"><Sections`+no+`><Other /><Section Name="None"`+no+`><Member Name="a" Datatype="Int" ExternalWritable="false">`+list+`<Other /></Member></Section></Sections></Member>`,
		"<Number>7</Number><Other>x</Other><IsWriteProtectedInAS />"),
		"</SW.Blocks.GlobalDB>", "<Other /><ObjectList><Other /></ObjectList></SW.Blocks.GlobalDB>", 1),
		`<Sections xmlns`, `<Sections`+no+` xmlns`, 1)+xmlType("U", `<Member Name="a" Datatype="Int" />`))
	for _, pair := range [][2]string{
		{`<Section Name="Static"`, `<Section Name="Static"` + no}, {`<Document>`, `<Document` + no + `>`}, {`<Engineering`, `<Engineering` + no},
		{`<SW.Blocks.GlobalDB`, `<SW.Blocks.GlobalDB` + no}, {`<SW.Types.PlcStruct`, `<SW.Types.PlcStruct` + no}, {`<AttributeList><Interface>`, `<AttributeList` + no + `><Interface` + no + `>`},
		{`<Number>7</Number>`, `<Number` + no + `>7</Number><Number>7</Number>`},
		{`<ObjectList><Other />`, `<ObjectList` + no + `><Other /><MultilingualText CompositionName="Title"` + no + `><Other /></MultilingualText>`},
		{`<Other /></Subelement>`, `<Other /><StartValue` + no + `>1</StartValue><Comment` + no + `/></Subelement>`},
	} {
		if !bytes.Contains(in.Data, []byte(pair[0])) {
			t.Fatalf("no %s", pair[0])
		}
		in.Data = bytes.Replace(in.Data, []byte(pair[0]), []byte(pair[1]), 1)
	}
	whole, err := project.Read(in)
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for parts := 0; ; parts++ {
		p, err := project.ReadWithin(len(in.Data), parts, in)
		if err == nil {
			if len(p.Issues) != len(whole.Issues) {
				t.Errorf("%d parts: %d issues of %d", parts, len(p.Issues), len(whole.Issues))
			}
			break
		}
		if p != nil || !errors.Is(err, project.ErrLimit) {
			t.Fatalf("%d parts: %v", parts, err)
		}
		refused++
	}
	if refused <= len(whole.Issues) || len(whole.Issues) < 15 {
		t.Errorf("%d limits, %d issues", refused, len(whole.Issues))
	}
}
