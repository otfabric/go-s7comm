// SPDX-License-Identifier: MIT

package project

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// places says where an element of the grammar is in the Sections of a data block, and what
// is around it. %s is the element.
var places = map[string]string{
	"Sections":          `%s`,
	"Section":           `<Sections>%s</Sections>`,
	"Member":            `<Sections><Section Name="Static">%s</Section></Sections>`,
	"AttributeList":     `<Sections><Section Name="Static"><Member Name="m" Datatype="Int">%s</Member></Section></Sections>`,
	"Comment":           `<Sections><Section Name="Static"><Member Name="m" Datatype="Int">%s</Member></Section></Sections>`,
	"StartValue":        `<Sections><Section Name="Static"><Member Name="m" Datatype="Int">%s</Member></Section></Sections>`,
	"AssignedProDiagFB": `<Sections><Section Name="Static"><Member Name="m" Datatype="Int">%s</Member></Section></Sections>`,
	"Subelement":        `<Sections><Section Name="Static"><Member Name="m" Datatype="Array[0..1] of Int">%s</Member></Section></Sections>`,
	"MultiLanguageText": `<Sections><Section Name="Static"><Member Name="m" Datatype="Int"><Comment>%s</Comment></Member></Section></Sections>`,
	"":                  `<Sections><Section Name="Static"><Member Name="m" Datatype="Int"><AttributeList>%s</AttributeList></Member></Section></Sections>`,
}

var samples = map[xmlText]string{textNone: "", textString: "q", textBoolean: "true", textInteger: "5", textReal: "1.5", textDate: "2026-12-31T00:00:00"}

const absent = "-"

// write returns an element with the attributes that it has to have, those given, and more
// in it.
func write(name string, attributes map[string]string, in string) string {
	all := map[string]string{}
	for _, a := range grammar[name].attributes {
		if a.required {
			all[a.name] = "q"
		}
	}
	switch name {
	case "Section":
		all["Name"] = sectionNameStatic
	case "Member":
		all["Datatype"] = "Int"
	case "MultiLanguageText":
		all["Lang"] = "en-US"
	case "Subelement": // it does not have to have one, but nothing is said about a value then
		all["Path"] = "0"
	}
	for k, v := range attributes {
		if all[k] = v; v == absent {
			delete(all, k)
		}
	}
	var b strings.Builder
	b.WriteString("<" + name)
	for k, v := range all {
		fmt.Fprintf(&b, " %s=%q", k, v)
	}
	b.WriteString(">" + samples[grammar[name].text] + in + "</" + name + ">")
	return b.String()
}

func around(name, xml string) string {
	at, ok := places[name]
	if !ok {
		at = places[""]
	}
	return fmt.Sprintf(at, xml)
}

type probe struct {
	name, xml string
	valid     bool // by the schema
}

// probes has documents for everything that the grammar permits, and for what it does not.
func probes() (all []probe) {
	for name, e := range grammar {
		add := func(what string, valid bool, attributes map[string]string, in string) {
			all = append(all, probe{name + " " + what, around(name, write(name, attributes, in)), valid})
		}
		add("alone", true, nil, "")
		add("Other", false, map[string]string{"Other": "1"}, "")
		for _, a := range e.attributes {
			switch {
			case a.values != nil:
				for _, v := range a.values {
					add(a.name+"="+v, true, map[string]string{a.name: v}, "")
				}
				add(a.name+"=bad", false, map[string]string{a.name: "Bad"}, "")
			case a.pattern != nil && name == "Subelement":
				add(a.name+"=0;1", true, map[string]string{a.name: "0;1"}, "")
				add(a.name+" absent", true, map[string]string{a.name: absent}, "")
				add(a.name+" absent, with a value", true, map[string]string{a.name: absent}, "<StartValue>1</StartValue>")
				add(a.name+"=bad", false, map[string]string{a.name: "bad"}, "")
			case a.pattern != nil:
				add(a.name+"=bad", false, map[string]string{a.name: "bad!"}, "")
				add(a.name+"=en-US", true, map[string]string{a.name: "en-US"}, "")
			case a.text == textBoolean:
				for _, v := range []string{"true", "false", "1", "0"} {
					add(a.name+"="+v, true, map[string]string{a.name: v}, "")
				}
				add(a.name+"=bad", false, map[string]string{a.name: "yes"}, "")
			case a.text == textInteger:
				add(a.name+"=5", true, map[string]string{a.name: "5"}, "")
				add(a.name+"=bad", false, map[string]string{a.name: "x"}, "")
			case !a.required:
				add(a.name+"=q", true, map[string]string{a.name: "q"}, "")
			}
			if a.required {
				add(a.name+" absent", false, map[string]string{a.name: absent}, "")
			}
		}
		for child := range grammar {
			i := slices.IndexFunc(e.children, func(c xmlChild) bool { return c.name == child })
			one := write(child, nil, "")
			if e.text != textNone {
				continue // it has no elements at all
			}
			add("with "+child, i >= 0, nil, one)
			if i >= 0 {
				add("with two "+child, e.children[i].many, nil, one+strings.ReplaceAll(one, `Name="q"`, `Name="r"`))
			}
		}
	}
	for _, a := range [][2]string{{"BooleanAttribute", "true"}, {"IntegerAttribute", "64"}} {
		for _, name := range []string{"SetPoint", "Offset", "UserReadOnly", "Version", "Other"} {
			in := fmt.Sprintf("<AttributeList><%s Name=%q>%s</%s></AttributeList>", a[0], name, a[1], a[0])
			all = append(all, probe{"Sections with " + a[0] + " " + name, "<Sections>" + in + "</Sections>", true})
			all = append(all, probe{"Comment with " + a[0] + " " + name, around("Comment", "<Comment>"+strings.TrimSuffix(strings.TrimPrefix(in, "<AttributeList>"), "</AttributeList>")+"</Comment>"), a[0] == "IntegerAttribute"})
		}
	}
	all = append(all, probe{"Comment with NumBLs", around("Comment", `<Comment><IntegerAttribute Name="NumBLs">2</IntegerAttribute></Comment>`), true})
	return all
}

func readSections(t *testing.T, sections string) (*Project, error) {
	t.Helper()
	return Read(sectionsInput(sections))
}

func sectionsInput(sections string) Input {
	sections = strings.Replace(sections, "<Sections", `<Sections xmlns="`+interfaceSpace+schemaVersion+`"`, 1)
	return Input{Name: "x.xml", Data: []byte(`<Document><SW.Blocks.GlobalDB ID="0"><AttributeList><Interface>` + sections +
		`</Interface><MemoryLayout>Standard</MemoryLayout><Name>B</Name></AttributeList></SW.Blocks.GlobalDB></Document>`)}
}

// silent is what a file can say, by the schema, without that this package reports it. Each
// has a reason to be harmless; everything else has to be an issue or an error.
var silent = regexp.MustCompile(`^(` + strings.Join([]string{
	`\S+ alone`, `\S+ (Informative|UId|SystemDefined|Inserted|IsBulkValue)=(0|false)`, // what it is without
	`\S+ (Informative|UId|SystemDefined|Inserted)=.*`,                    // see understood
	`Member Remanence=(Retain|NonRetain)`, `Member Accessibility=Public`, // in the model, or what it is without
	`Member Version=q`,    // in the model
	`Section Name=Static`, // where the members of a data block are
	`Sections with Section`, `Sections with two Section`, `Section with Member`, `Section with two Member`,
	`Member with (AttributeList|StartValue|Comment|two Comment|Sections|two Sections)`, // an empty Sections
	`Comment with (two )?MultiLanguageText`, `Comment with NumBLs`, `MultiLanguageText Lang=en-US`,
	`Sections with AttributeList`, // an empty one
	`Member with (two )?Subelement`, `Subelement with (StartValue|Comment|two Comment)`,
}, "|") + `)$`)

// Everything that the schema lets a file say is used, reported or refused, and so is what
// it does not permit. A new schema with something new in it fails here.
func TestGrammarIsRead(t *testing.T) {
	seen := 0
	for _, p := range probes() {
		got, err := readSections(t, p.xml)
		switch quiet := err == nil && len(got.Issues) == 0; {
		case err != nil && !errors.Is(err, ErrSyntax):
			t.Errorf("%s: %v", p.name, err)
		case quiet && strings.HasPrefix(p.name, "Subelement with ") && strings.HasSuffix(p.name, " AttributeList"):
			// Not in the grammar, and empty. What is in one is reported (TestRestrictionsLeftOut).
		case quiet && (p.name == "MultiLanguageText Lang=bad" || p.name == "MultiLanguageText Lang absent"):
			// The language of a comment restricts nothing.
		case quiet && (!p.valid || !silent.MatchString(p.name)):
			t.Errorf("%s: nothing is reported (valid: %t)\n%s", p.name, p.valid, p.xml)
		}
		seen++
	}
	if seen < 150 {
		t.Errorf("%d documents", seen)
	}
	for _, name := range schemaMemberAttributes {
		value := "q"
		if restricting[fold(name)] { // another word is an issue: TestUnclearSetting in package permit
			value = "true"
		}
		got, err := readSections(t, around("", `<StringAttribute Name="`+name+`">`+value+`</StringAttribute>`))
		switch {
		case name == "At" && !errors.Is(err, ErrSyntax), name != "At" && err != nil:
			t.Errorf("%s: %v", name, err)
		case err == nil && (len(got.Blocks[0].Members[0].Attributes) != 1 || knownAttributes[fold(name)] != (len(got.Issues) == 0)):
			t.Errorf("%s: %v, %v", name, got.Blocks[0].Members, got.Issues)
		}
	}
}

// A limit that is reached ends the reading, wherever that is in an element.
func TestGrammarLimits(t *testing.T) {
	most := 0
	for _, p := range probes() {
		in := sectionsInput(p.xml)
		for parts := 0; ; parts++ {
			got, err := ReadWithin(len(in.Data), parts, in)
			if !errors.Is(err, ErrLimit) {
				if _, all := Read(in); (all == nil) != (err == nil) {
					t.Errorf("%s: %v with %d parts, %v with all", p.name, err, parts, all)
				}
				most = max(most, parts)
				break
			}
			if got != nil || parts > 20 {
				t.Fatalf("%s: %d parts: %v, %v", p.name, parts, got, err)
			}
		}
	}
	if most < 4 {
		t.Errorf("at most %d parts", most)
	}
}

// A schema takes 1 for true. A restriction that is written so is one.
func TestBooleanAsNumber(t *testing.T) {
	for text, want := range map[string]string{"0": "false", " 0 ": "false", "false": "false", "1": "", "true": ""} {
		p, err := readSections(t, around("", `<BooleanAttribute Name="ExternalWritable">`+text+`</BooleanAttribute>`))
		if err != nil || len(p.Issues) != 0 {
			t.Fatalf("%q: %v, %v", text, p, err)
		}
		as := p.Blocks[0].Members[0].Attributes
		if want == "" && len(as) != 0 || want != "" && (len(as) != 1 || as[0].Value != want) {
			t.Errorf("%q: %v", text, as)
		}
	}
	for text, valid := range map[string]bool{"2026-12-31T00:00:00": true, "2026-12-31T00:00:00.1234567Z": true, "2026-12-31T00:00:00+01:00": true, "garbage": false} {
		if textDate.valid(text) != valid {
			t.Errorf("%s: %t", text, !valid)
		}
	}
	if textReal.valid("garbage") || !textReal.valid(" 1.5e3 ") {
		t.Error("reals")
	}
	p, err := readSections(t, around("", `<BooleanAttribute Name="ExternalWritable">no</BooleanAttribute>`))
	if err != nil || len(p.Issues) != 1 || len(p.Blocks[0].Members[0].Attributes) != 1 {
		t.Errorf("%v, %v", p, err)
	}
}

// With OPENNESS_SCHEMAS, the directory with the releases of Siemens' schemas, xmllint says the
// same of every probe as the generated grammar, for each profile, and takes every member
// list of the recorded exports.
func TestGrammarAgainstSchemas(t *testing.T) {
	dir := os.Getenv("OPENNESS_SCHEMAS")
	if dir == "" {
		t.Skip("OPENNESS_SCHEMAS is not set: make openness-check")
	}
	files := t.TempDir()
	valid := map[string]bool{}
	names := map[string]string{}
	save := func(name, xml string, ok bool) {
		path := filepath.Join(files, fmt.Sprintf("%d.xml", len(valid)))
		if err := os.WriteFile(path, []byte(xml), 0o600); err != nil {
			t.Fatal(err)
		}
		valid[path], names[path] = ok, name
	}
	for _, p := range probes() {
		save(p.name, p.xml, p.valid)
	}
	recorded := 0
	list := regexp.MustCompile(`(?s)<Interface>\s*(<Sections) xmlns="[^"]*"(.*?</Sections>)\s*</Interface>`)
	exports, err := filepath.Glob("../testdata/project/exports/*/*.xml")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(exports, "../gen/testdata/writes/Drive.xml") {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range list.FindAllSubmatch(data, -1) {
			save(path, string(m[1])+string(m[2]), true)
			recorded++
		}
	}
	profiles, _ := filepath.Glob(filepath.Join(dir, "*", "PublicAPI", "*", "Schemas"))
	schemas, err := filepath.Glob(filepath.Join(dir, "*", "PublicAPI", "*", "Schemas", "SW.InterfaceSections_"+schemaVersion+".xsd"))
	if err != nil || len(schemas) < 8 || len(schemas) != len(profiles) || recorded < 10 {
		t.Fatalf("%d schemas in %d profiles, %d recorded lists, %v", len(schemas), len(profiles), recorded, err)
	}
	for _, schema := range schemas {
		args := []string{"--nonet", "--noout", "--schema", schema}
		for path := range valid {
			args = append(args, path)
		}
		var out bytes.Buffer
		cmd := exec.Command("xmllint", args...)
		cmd.Stderr = &out
		_ = cmd.Run() // it fails because some are not valid
		checked := 0
		for path, want := range valid {
			good, bad := strings.Contains(out.String(), path+" validates\n"), strings.Contains(out.String(), path+" fails to validate\n")
			if good == bad || good != want {
				t.Errorf("%s: %s is valid: %t, xmllint says %t", schema, names[path], want, good)
			}
			checked++
		}
		t.Logf("%s: %d documents", filepath.Base(filepath.Dir(filepath.Dir(schema))), checked)
	}
}
