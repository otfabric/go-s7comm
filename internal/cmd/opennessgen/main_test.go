// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The schemas here were written for this test. They have the forms that Siemens' have.
const common = `<?xml version="1.0"?>
<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema">
  <xs:simpleType name="Place_TE"><xs:restriction base="xs:string"><xs:enumeration value="Here"/><xs:enumeration value="There"/></xs:restriction></xs:simpleType>
  <xs:simpleType name="Path_TP"><xs:annotation><xs:documentation>secret text</xs:documentation></xs:annotation><xs:restriction base="xs:string"><xs:pattern value="\d+"/></xs:restriction></xs:simpleType>
  <xs:element name="Note" type="xs:string"/>
  <xs:element name="Unused" type="Nothing_T"/>
  <xs:simpleType name="Again_TE"><xs:restriction base="Place_TE"><xs:enumeration value="Here"/></xs:restriction></xs:simpleType>
</xs:schema>`

const interfaces = `<?xml version="1.0"?>
<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema">
  <xs:include schemaLocation="Common.xsd"/>
  <xs:include schemaLocation="Common.xsd"/>
  <xs:simpleType name="MemberAttributes_TE"><xs:restriction base="xs:string"><xs:enumeration value="A"/><xs:enumeration value="B"/></xs:restriction></xs:simpleType>
  <xs:element name="Sections" type="Sections_T"/>
  <xs:complexType name="Sections_T">
    <xs:sequence>
      <xs:element ref="Note" minOccurs="0" maxOccurs="1"/>
      <xs:choice minOccurs="0" maxOccurs="unbounded"><xs:element ref="Sections"/><xs:element ref="Value"/></xs:choice>
    </xs:sequence>
    <xs:attribute name="Name" type="xs:string" use="required"/>
    <xs:attribute name="Place" type="Place_TE" default="Here"/>
    <xs:attribute name="Path" type="Path_TP"/>
  </xs:complexType>
  <xs:element name="Value" type="Value_T"/>
  <xs:complexType name="Value_T"><xs:simpleContent><xs:extension base="xs:boolean"><xs:attribute name="UId" type="xs:int"/></xs:extension></xs:simpleContent></xs:complexType>
</xs:schema>`

func schemas(t *testing.T, profiles map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for profile, main := range profiles {
		at := filepath.Join(dir, "tia-v1", "PublicAPI", profile, "Schemas")
		if err := os.MkdirAll(at, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{root: main, "Common.xsd": common} {
			if err := os.WriteFile(filepath.Join(at, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestGenerate(t *testing.T) {
	dir := schemas(t, map[string]string{"V1": interfaces, "V2": strings.ReplaceAll(interfaces, "  ", "\t")})
	file := filepath.Join(t.TempDir(), "out.go")
	var out bytes.Buffer
	if err := run([]string{"-schemas", dir, "-out", file}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "the same in 2 profiles (tia-v1/V1, tia-v1/V2)") {
		t.Errorf("%s", &out)
	}
	code, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(string(code)), " ")
	for _, want := range []string{
		`DO NOT EDIT.`, `const schemaVersion = "v5"`, `placeHere = "Here" placeThere = "There"`, `schemaMemberAttributes = []string{"A", "B"}`,
		`"Note": {text: textString},`,
		`"Sections": {attributes: []xmlAttribute{ {name: "Name", text: textString, required: true}, {name: "Place", text: textString, normal: "Here", values: []string{"Here", "There"}}, {name: "Path", text: textString, pattern: regexp.MustCompile("^(?:\\d+)$")}, }, children: []xmlChild{ {name: "Note"}, {name: "Sections", many: true}, {name: "Value", many: true}, }},`,
		`"Value": {text: textBoolean, attributes: []xmlAttribute{ {name: "UId", text: textInteger}, }},`,
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %s in\n%s", want, code)
		}
	}
	if strings.Contains(flat, "secret") || strings.Contains(flat, "Unused") {
		t.Errorf("too much:\n%s", code)
	}

	if err := run([]string{"-schemas", dir, "-out", file, "-check"}, &out); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(file, append(code, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-schemas", dir, "-out", file, "-check"}, &out); err == nil || !strings.Contains(err.Error(), "is not what the schemas give") {
		t.Errorf("%v", err)
	}
	if err := run([]string{"-schemas", dir, "-out", file + "x", "-check"}, &out); err == nil {
		t.Error("no file to check")
	}
	out.Reset()
	if got := status([]string{"-schemas", dir, "-out", file}, new(bytes.Buffer), &out); got != 0 || out.Len() != 0 {
		t.Errorf("%d, %s", got, &out)
	}
	if got := status(nil, new(bytes.Buffer), &out); got != 1 || !strings.HasPrefix(out.String(), "opennessgen: -schemas and -out") {
		t.Errorf("%d, %s", got, &out)
	}
	if err := run([]string{"-schemas", dir, "-out", t.TempDir()}, &out); err == nil {
		t.Error("a directory was written")
	}
}

// What the generator does not understand ends it: a part of the grammar would be missing.
func TestRefused(t *testing.T) {
	for _, c := range []struct{ from, to, want string }{
		{`<xs:include schemaLocation="Common.xsd"/>`, ``, `"Place_TE" is not understood`},
		{`"Common.xsd"`, `"None.xsd"`, "None.xsd"},
		{`<xs:schema `, `<xs:schema targetNamespace="x" `, `targetNamespace="x" is not understood`},
		{`</xs:schema>`, ``, "syntax error"},
		{`<xs:element name="Value"`, `<xs:notation/><xs:element name="Value"`, "notation is not understood"},
		{`<xs:element name="Value"`, `<xs:element name="Note"`, "a second element Note"},
		{`<xs:element name="Value"`, `<xs:element name="Other"`, "no element Value"},
		{`<xs:element name="Sections"`, `<xs:element name="Other"`, "no element Sections"},
		{`type="Value_T"/>`, `type="Other_T"/>`, `element Value: the type "Other_T" is not understood`},
		{`<xs:element ref="Value"/>`, `<xs:element ref="Note"/>`, "Note is there twice"},
		{`<xs:element ref="Value"/>`, `<xs:any/>`, "any is not understood"},
		{`<xs:extension base="xs:boolean">`, `<xs:extension base="xs:any">`, `"xs:any" is not understood`},
		{`<xs:enumeration value="A"/>`, `<xs:length value="3"/>`, "length is not understood"},
		{`<xs:enumeration value="A"/>`, `<xs:pattern value="x"/>`, "enumeration is not understood"},
		{`<xs:simpleType name="MemberAttributes_TE"><xs:restriction base="xs:string">`, `<xs:simpleType name="MemberAttributes_TE"><xs:restriction base="xs:any">`, `"xs:any" is not understood`},
		{`<xs:attribute name="Path" type="Path_TP"/>`, `<xs:attribute name="Path"/>`, "attribute is not understood"},
		{`<xs:enumeration value="A"/>`, `<xs:pattern value="("/>`, "type MemberAttributes_TE"},
		{`"MemberAttributes_TE"`, `"Other"`, `"MemberAttributes_TE" is not understood`},
		{`type="Path_TP"`, `type="Path_TP" fixed="7"`, `fixed="7" is not understood`},
		{`type="Path_TP"`, `type="Path_TP" use="prohibited"`, `use="prohibited" is not understood`},
		{`type="Path_TP"`, `type="Again_TE"`, "a restriction of a restriction"},
		{`minOccurs="0" maxOccurs="1"/>`, `minOccurs="0" maxOccurs="0"/>`, `maxOccurs="0" is not understood`},
		{`minOccurs="0" maxOccurs="1"/>`, `/>`, "that Note has to be there"},
		{`<xs:choice minOccurs="0" maxOccurs="unbounded">`, `<xs:choice minOccurs="0">`, "a choice of one"},
		{`<xs:choice minOccurs="0" maxOccurs="unbounded">`, `<xs:choice maxOccurs="unbounded">`, "a choice of one"},
		{`base="xs:boolean"`, `base="Place_TE"`, "a text of type Place_TE"},
		{`<xs:element name="Value" type="Value_T"/>`, `<xs:element name="Value" type="Path_TP"/>`, "a text of type Path_TP"},
		{`<xs:element name="Value" type="Value_T"/>`, `<xs:element name="Value" type="Value_T" nillable="true"/>`, `nillable="true"`},
		{`<xs:element name="Value" type="Value_T"/>`, `<xs:element name="Value"><xs:complexType/></xs:element>`, "a type in it"},
		{`<xs:complexType name="Value_T">`, `<xs:complexType name="Value_T" mixed="true">`, `mixed="true"`},
		{`<xs:simpleType name="MemberAttributes_TE">`, `<xs:simpleType name="MemberAttributes_TE" final="x">`, `final="x"`},
		{`<xs:enumeration value="A"/>`, `<xs:enumeration value="A" id="x"/>`, `id="x"`},
		{`schemaLocation="Common.xsd"/>`, `schemaLocation="../other/Common.xsd"/>`, "not in the directory of the profile"},
		{`schemaLocation="Common.xsd"/>`, `schemaLocation="Common.xsd" id="x"/>`, `id="x"`},
		{`<?xml version="1.0"?>
<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema">`, `<xs:schema xmlns:xs="http://example.org/">`, "not a schema"},
		{`<xs:sequence>`, `<xs:all/><xs:sequence>`, "element Sections: all is not understood"},
	} {
		if !strings.Contains(interfaces, c.from) {
			t.Fatalf("no %s", c.from)
		}
		dir := schemas(t, map[string]string{"V1": strings.ReplaceAll(interfaces, c.from, c.to)})
		if err := run([]string{"-schemas", dir, "-out", filepath.Join(t.TempDir(), "x.go")}, new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %s", c.to, err, c.want)
		}
	}
	dir := schemas(t, map[string]string{"V1": interfaces, "V2": strings.Replace(interfaces, `default="Here"`, `default="There"`, 1)})
	other := schemas(t, map[string]string{"V1": interfaces, "V2": interfaces})
	at := filepath.Join(other, "tia-v1", "PublicAPI", "V2", "Schemas")
	if err := os.Rename(filepath.Join(at, root), filepath.Join(at, "SW.InterfaceSections_v6.xsd")); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-schemas", other, "-out", filepath.Join(t.TempDir(), "x.go")}, new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), "profile tia-v1/V2: SW.InterfaceSections_v5.xsd expected") {
		t.Errorf("another version: %v", err)
	}
	for _, args := range [][]string{
		{"-schemas", dir, "-out", "x.go"}, {"-schemas", t.TempDir(), "-out", "x.go"}, {"-out", "x.go"}, {"-schemas", dir}, {"-other"}, {"-schemas", dir, "-out", "x.go", "more"},
	} {
		if err := run(args, new(bytes.Buffer)); err == nil {
			t.Errorf("%v was taken", args)
		}
	}
}
