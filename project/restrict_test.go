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
	} {
		p, err := project.Read(xmlInput("b.xml", u+objects))
		if err != nil || len(p.Issues) > 0 || hasAttribute(p) {
			continue
		}
		t.Errorf("%s: dropped without a word", name)
	}
	// What says that there is none gives no issue, or no export would be without one.
	p, err := project.Read(xmlInput("b.xml", u+xmlBlock(none(member(` Accessibility="Public" Remanence="NonRetain"`, `<AttributeList><BooleanAttribute Name="ExternalWritable" SystemDefined="true">true</BooleanAttribute></AttributeList>`))+array("", `<Comment Informative="true"><MultiLanguageText Lang="en-US">c</MultiLanguageText></Comment><StartValue>1</StartValue>`))))
	if err != nil || len(p.Issues) > 0 || hasAttribute(p) {
		t.Errorf("nothing is restricted: %v, %+v", err, p)
	}
}

// hasAttribute says whether something of a data block or a type has one of the two
// restrictions of the test as an attribute, which is where package gen looks. Another
// attribute does not count: nobody knows that it restricts something.
func hasAttribute(p *project.Project) bool {
	has := func(as []project.Attribute) bool {
		return slices.ContainsFunc(as, func(a project.Attribute) bool {
			return a.Name == "ExternalWritable" && a.Value != "true" || a == project.Attribute{Name: "IsWriteProtectedInAS", Value: "true"}
		})
	}
	var in func(ms []project.Member) bool
	in = func(ms []project.Member) bool {
		return slices.ContainsFunc(ms, func(m project.Member) bool { return has(m.Attributes) || in(m.Type.Members) })
	}
	return slices.ContainsFunc(p.Blocks, func(b project.DataBlock) bool { return has(b.Attributes) || in(b.Members) }) ||
		slices.ContainsFunc(p.Types, func(u project.UserType) bool { return has(u.Attributes) || in(u.Members) })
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
	in.Data = bytes.Replace(in.Data, []byte(`<Section Name="Static"`), []byte(`<Section Name="Static"`+no), 1)
	whole, err := project.Read(in)
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for parts := 1; ; parts++ {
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
