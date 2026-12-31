// SPDX-License-Identifier: MIT

// Command opennessgen writes the grammar of the members in an export of TIA Portal
// Openness, as Go tables, from Siemens' XML schemas:
//
//	opennessgen -schemas DIR -out FILE [-check]
//
// DIR has <release>/PublicAPI/<profile>/Schemas in it. The schemas are not in this
// repository: their terms do not permit that. What is written are the facts that a reader
// needs: names, normal values, permitted values and patterns, and occurrences. Nothing of
// their documentation is. Every profile has to have the same grammar; when one differs,
// somebody has to decide what the reader does with it. A form of a schema that the
// generator does not know ends it: a part of the grammar would be missing or wrong.
package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	root     = "SW.InterfaceSections_v5.xsd"
	top      = "Sections"            // the element that all others are in
	listed   = "MemberAttributes_TE" // names that no element of the schema refers to
	xsdSpace = "http://www.w3.org/2001/XMLSchema"
)

func main() { os.Exit(status(os.Args[1:], os.Stdout, os.Stderr)) }

func status(args []string, stdout, stderr io.Writer) int {
	if err := run(args, stdout); err != nil {
		_, _ = fmt.Fprintln(stderr, "opennessgen:", err)
		return 1
	}
	return 0
}

func run(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("opennessgen", flag.ContinueOnError)
	flags.SetOutput(stdout)
	dir := flags.String("schemas", "", "the directory with the releases")
	out := flags.String("out", "", "the file to write")
	check := flags.Bool("check", false, "fail when the file is not what the schemas give, and write nothing")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *out == "" || flags.NArg() != 0 {
		return errors.New("-schemas and -out are needed, and nothing else")
	}
	code, profiles, err := load(*dir)
	if err != nil {
		return err
	}
	if *check {
		have, err := os.ReadFile(*out)
		if err != nil {
			return err
		}
		if !bytes.Equal(have, code) {
			return fmt.Errorf("%s is not what the schemas give: run make openness-generate", *out)
		}
	} else if err := os.WriteFile(*out, code, 0o600); err != nil {
		return err
	}
	// Not a file name first: GitHub takes such a line for an error of the compiler.
	_, err = fmt.Fprintf(stdout, "opennessgen: the grammar is the same in %d profiles (%s)\n", len(profiles), strings.Join(profiles, ", "))
	return err
}

// node is an element of a schema with all that is in it.
type node struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Children []*node    `xml:",any"`
}

func (n *node) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name && a.Name.Space == "" {
			return a.Value
		}
	}
	return ""
}

func (n *node) is(names ...string) bool {
	return n.XMLName.Space == xsdSpace && slices.Contains(names, n.XMLName.Local)
}

// forms are the XML attributes that are understood of each element of a schema, with the
// values that are when not all are.
var forms = map[string]map[string][]string{
	"schema": {}, "include": {"schemaLocation": nil}, "complexType": {"name": nil}, "simpleType": {"name": nil},
	"element":  {"name": nil, "type": nil, "ref": nil, "minOccurs": {"0"}, "maxOccurs": {"1", "unbounded"}},
	"sequence": {"minOccurs": {"0", "1"}, "maxOccurs": {"1", "unbounded"}},
	"choice":   {"minOccurs": {"0"}, "maxOccurs": {"unbounded"}},
	"attribute": {
		"name": nil, "type": nil, "use": {"required", "optional"}, "default": nil,
	},
	"simpleContent": {}, "extension": {"base": nil}, "restriction": {"base": nil}, "enumeration": {"value": nil}, "pattern": {"value": nil},
}

// known fails for an element of a schema with something that is not in forms.
func (n *node) known() error {
	form, ok := forms[n.XMLName.Local]
	if !ok || n.XMLName.Space != xsdSpace {
		return fmt.Errorf("%s is not understood", n.XMLName.Local)
	}
	for _, a := range n.Attrs {
		if a.Name.Space == "xmlns" || a.Name.Space == "" && a.Name.Local == "xmlns" {
			continue
		}
		if values, ok := form[a.Name.Local]; !ok || a.Name.Space != "" || values != nil && !slices.Contains(values, a.Value) {
			return fmt.Errorf("%s with %s=%q is not understood", n.XMLName.Local, a.Name.Local, a.Value)
		}
	}
	return nil
}

// parts returns what is in n without its documentation.
func (n *node) parts() []*node {
	return slices.DeleteFunc(slices.Clone(n.Children), func(c *node) bool { return c.is("annotation") })
}

// schema has what one schema file and those that it includes declare, by kind and name.
type schema struct{ named map[string]*node }

// load returns the code for the schema of every profile of every release, and fails when
// two of them differ or one has another version of it.
func load(dir string) (code []byte, profiles []string, err error) {
	dirs, err := filepath.Glob(filepath.Join(dir, "*", "PublicAPI", "*", "Schemas"))
	if err != nil || len(dirs) == 0 {
		return nil, nil, fmt.Errorf("no */PublicAPI/*/Schemas in %s", dir)
	}
	for _, at := range dirs {
		api := filepath.Dir(at)
		profile := filepath.Base(filepath.Dir(filepath.Dir(api))) + "/" + filepath.Base(api)
		stem, _, _ := strings.Cut(root, "_")
		have, err := filepath.Glob(filepath.Join(at, stem+"_*.xsd"))
		if err != nil || len(have) != 1 || filepath.Base(have[0]) != root {
			return nil, nil, fmt.Errorf("profile %s: %s expected and nothing else of its name, found %d files", profile, root, len(have))
		}
		s := &schema{named: map[string]*node{}}
		if err := s.read(at, root, map[string]bool{}); err != nil {
			return nil, nil, fmt.Errorf("profile %s: %w", profile, err)
		}
		c, err := s.code()
		if err != nil {
			return nil, nil, fmt.Errorf("profile %s: %w", profile, err)
		}
		if code == nil {
			code = c
		} else if !bytes.Equal(c, code) {
			return nil, nil, fmt.Errorf("the grammar of profile %s is not that of %s", profile, profiles[0])
		}
		profiles = append(profiles, profile)
	}
	return code, profiles, nil
}

func (s *schema) read(dir, name string, done map[string]bool) error {
	if done[name] {
		return nil
	}
	done[name] = true
	if name != filepath.Base(name) {
		return fmt.Errorf("%q is not in the directory of the profile", name)
	}
	data, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // the directory is the caller's
	if err != nil {
		return err
	}
	var file node
	if err := xml.Unmarshal(data, &file); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if !file.is("schema") {
		return fmt.Errorf("%s: not a schema", name)
	}
	if err := file.known(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	for _, n := range file.parts() {
		if n.is("include") {
			if err := n.known(); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if err := s.read(dir, n.attr("schemaLocation"), done); err != nil {
				return err
			}
			continue
		}
		if !n.is("element", "complexType", "simpleType", "group") {
			return fmt.Errorf("%s: %s is not understood", name, n.XMLName.Local)
		}
		key := n.XMLName.Local + " " + n.attr("name")
		if s.named[key] != nil {
			return fmt.Errorf("%s: a second %s", name, key)
		}
		s.named[key] = n
	}
	return nil
}

// kinds are the built-in types that the schemas use, and what they are in the tables.
var kinds = map[string]string{
	"xs:string": "textString", "xs:boolean": "textBoolean", "xs:integer": "textInteger", "xs:int": "textInteger",
	"xs:double": "textReal", "xs:dateTime": "textDate",
}

// value is what the text of an element or attribute can be.
type value struct {
	of      string // the name of its type in the schema
	kind    string
	enum    []string
	pattern string
}

func (s *schema) value(name string) (v value, err error) {
	if k, ok := kinds[name]; ok {
		return value{of: name, kind: k}, nil
	}
	t := s.named["simpleType "+name]
	if t == nil || len(t.parts()) != 1 || !t.parts()[0].is("restriction") {
		return v, fmt.Errorf("the type %q is not understood", name)
	}
	r := t.parts()[0]
	if err := errors.Join(t.known(), r.known()); err != nil {
		return v, fmt.Errorf("type %s: %w", name, err)
	}
	if v, err = s.value(r.attr("base")); err != nil {
		return v, err
	}
	if len(r.parts()) > 0 && (v.enum != nil || v.pattern != "") {
		return v, fmt.Errorf("type %s: a restriction of a restriction is not understood", name)
	}
	v.of = name
	for _, f := range r.parts() {
		if err := f.known(); err != nil {
			return v, fmt.Errorf("type %s: %w", name, err)
		}
		switch {
		case f.is("enumeration") && v.pattern == "":
			v.enum = append(v.enum, f.attr("value"))
		case f.is("pattern") && v.pattern == "" && v.enum == nil:
			v.pattern = f.attr("value")
			if _, err := regexp.Compile(v.pattern); err != nil {
				return v, fmt.Errorf("type %s: %w", name, err)
			}
		default:
			return v, fmt.Errorf("type %s: %s is not understood", name, f.XMLName.Local)
		}
	}
	return v, nil
}

type attribute struct {
	name, normal string
	required     bool
	value
}

type child struct {
	name string
	many bool
}

type element struct {
	attributes []attribute
	children   []child
	text       value
}

func (s *schema) element(name string) (*element, error) {
	n := s.named["element "+name]
	if n == nil {
		return nil, fmt.Errorf("no element %s", name)
	}
	e := &element{}
	err := n.known()
	if len(n.parts()) > 0 {
		err = errors.New("a type in it is not understood")
	}
	if t := s.named["complexType "+n.attr("type")]; err == nil && t != nil {
		if err = t.known(); err == nil {
			err = s.inside(e, t.parts(), false)
		}
	} else if err == nil {
		err = s.text(e, n.attr("type"))
	}
	if err != nil {
		return nil, fmt.Errorf("element %s: %w", name, err)
	}
	return e, nil
}

// text sets what the text of an element can be. The tables have no room for the values of
// one, so a type that lists them is not understood.
func (s *schema) text(e *element, typ string) (err error) {
	if e.text, err = s.value(typ); err == nil && (e.text.enum != nil || e.text.pattern != "") {
		err = fmt.Errorf("a text of type %s is not understood", typ)
	}
	return err
}

// inside adds what a type has: attributes, elements, a text. many is true in a choice or
// sequence that can come again. The tables do not say what has to be there, or in which
// order, so an element that has to be there is not understood.
func (s *schema) inside(e *element, parts []*node, many bool) (err error) {
	for _, n := range parts {
		if err := n.known(); err != nil {
			return err
		}
		again := many || n.attr("maxOccurs") == "unbounded"
		switch {
		case n.is("choice") && !again, n.is("choice") && n.attr("minOccurs") != "0":
			return errors.New("a choice of one is not understood")
		case n.is("choice"):
			err = s.inside(e, n.parts(), true)
		case n.is("sequence"):
			err = s.inside(e, n.parts(), again)
		case n.is("simpleContent"):
			err = s.inside(e, n.parts(), many)
		case n.is("extension"):
			if err = s.text(e, n.attr("base")); err == nil {
				err = s.inside(e, n.parts(), many)
			}
		case n.is("element") && n.attr("ref") != "" && n.attr("name")+n.attr("type") == "":
			if !many && n.attr("minOccurs") != "0" {
				return fmt.Errorf("that %s has to be there is not understood", n.attr("ref"))
			}
			if slices.ContainsFunc(e.children, func(c child) bool { return c.name == n.attr("ref") }) {
				return fmt.Errorf("%s is there twice", n.attr("ref"))
			}
			e.children = append(e.children, child{name: n.attr("ref"), many: again})
		case n.is("attribute") && n.attr("type") != "":
			a := attribute{name: n.attr("name"), normal: n.attr("default"), required: n.attr("use") == "required"}
			a.value, err = s.value(n.attr("type"))
			e.attributes = append(e.attributes, a)
		default:
			return fmt.Errorf("%s is not understood", n.XMLName.Local)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// reach returns an element and all that can be in it, by name.
func (s *schema) reach(name string) (map[string]*element, error) {
	all := map[string]*element{}
	var add func(string) error
	add = func(name string) error {
		if all[name] != nil {
			return nil
		}
		e, err := s.element(name)
		if err != nil {
			return err
		}
		all[name] = e
		for _, c := range e.children {
			if err := add(c.name); err != nil {
				return err
			}
		}
		return nil
	}
	return all, add(name)
}

// code writes the tables.
func (s *schema) code() ([]byte, error) {
	var b, table bytes.Buffer
	enums := map[string][]string{}
	all, err := s.reach(top)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		e := all[name]
		fmt.Fprintf(&table, "%q: {", name)
		if e.text.kind != "" {
			fmt.Fprintf(&table, "text: %s,", e.text.kind)
		}
		if len(e.attributes) > 0 {
			table.WriteString("attributes: []xmlAttribute{\n")
			for _, a := range e.attributes {
				fmt.Fprintf(&table, "{name: %q, text: %s", a.name, a.kind)
				if a.required {
					table.WriteString(", required: true")
				}
				if a.normal != "" {
					fmt.Fprintf(&table, ", normal: %q", a.normal)
				}
				if a.enum != nil {
					enums[a.of] = a.enum
					fmt.Fprintf(&table, ", values: %#v", a.enum)
				}
				if a.pattern != "" {
					fmt.Fprintf(&table, ", pattern: regexp.MustCompile(%q)", "^(?:"+a.pattern+")$")
				}
				table.WriteString("},\n")
			}
			table.WriteString("},")
		}
		if len(e.children) > 0 {
			table.WriteString("children: []xmlChild{\n")
			for _, c := range e.children {
				fmt.Fprintf(&table, "{name: %q", c.name)
				if c.many {
					table.WriteString(", many: true")
				}
				table.WriteString("},\n")
			}
			table.WriteString("},")
		}
		table.WriteString("},\n")
	}
	list, err := s.value(listed)
	if err != nil {
		return nil, err
	}
	version := strings.TrimSuffix(root[strings.LastIndexByte(root, '_')+1:], ".xsd")
	fmt.Fprintf(&b, `// SPDX-License-Identifier: MIT

// Code generated by internal/cmd/opennessgen from the schemas of TIA Portal Openness. DO NOT EDIT.

package project

import "regexp"

// schemaVersion is the version of the format of members that the grammar is of.
const schemaVersion = %q

`, version)
	for _, t := range slices.Sorted(maps.Keys(enums)) {
		stem := strings.TrimSuffix(t, "_TE")
		fmt.Fprintf(&b, "// The values of the type %s.\nconst (\n", stem)
		for _, v := range enums[t] {
			fmt.Fprintf(&b, "%s%s = %q\n", strings.ToLower(stem[:1])+stem[1:], v, v)
		}
		b.WriteString(")\n\n")
	}
	fmt.Fprintf(&b, "// schemaMemberAttributes are the names for the AttributeList of a member that the schema\n// lists. Exports have others too.\nvar schemaMemberAttributes = %#v\n\n", list.enum)
	fmt.Fprintf(&b, "// grammar has the elements that can be in %s.\nvar grammar = map[string]*xmlElement{\n%s}\n", top, &table)
	return format.Source(b.Bytes())
}
