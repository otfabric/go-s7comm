// SPDX-License-Identifier: MIT

package project

import (
	"encoding/xml"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The grammar of the members in an XML file is generated from Siemens' schemas
// (zz_openness.go, by make openness-generate). It says what can be there. What it means is
// not in a schema, and is here: understood has the attributes that this package uses, or
// that change nothing. Whatever else a file says is reported.

// xmlText is what the text of an element or attribute can be.
type xmlText uint8

const (
	textNone xmlText = iota // it has elements
	textString
	textBoolean
	textInteger
	textReal
	textDate
)

type xmlElement struct {
	text       xmlText
	attributes []xmlAttribute
	children   []xmlChild
}

type xmlAttribute struct {
	name     string
	text     xmlText
	required bool
	normal   string // its value when it is not there, "" for none
	values   []string
	pattern  *regexp.Regexp
}

type xmlChild struct {
	name string
	many bool // it can be there more than once
}

func (e *xmlElement) attribute(name string) *xmlAttribute {
	for i := range e.attributes {
		if e.attributes[i].name == name {
			return &e.attributes[i]
		}
	}
	return nil
}

// valid reports whether a text can have a value.
func (t xmlText) valid(text string) bool {
	switch t {
	case textBoolean:
		text = t.canonical(text)
		return text == "true" || text == "false"
	case textInteger:
		_, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		return err == nil
	case textReal:
		_, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		return err == nil
	case textDate:
		text, _ = strings.CutSuffix(strings.TrimSpace(text), "Z")
		_, err := time.Parse("2006-01-02T15:04:05", text) // it takes a fraction too
		if err != nil {
			_, err = time.Parse("2006-01-02T15:04:05Z07:00", text)
		}
		return err == nil
	}
	return true
}

// canonical returns a boolean as true or false: a schema takes 1 and 0 too, and a
// restriction must not be missed because of that.
func (t xmlText) canonical(text string) string {
	if t == textBoolean {
		switch text = strings.TrimSpace(text); text {
		case "1":
			return "true"
		case "0":
			return "false"
		}
	}
	return text
}

func (a *xmlAttribute) valid(text string) bool {
	return a.text.valid(text) && (a.values == nil || slices.Contains(a.values, text)) && (a.pattern == nil || a.pattern.MatchString(text))
}

// understood are the attributes of elements that this package uses or can do without:
// UId numbers an element, Informative marks what an import leaves out, SystemDefined says
// who made an attribute, and Inserted how a comment is written.
var understood = map[string]bool{
	"UId": true, "Informative": true,
	"Section Name": true, "Subelement Path": true,
	"Comment Inserted":      true,
	"BooleanAttribute Name": true, "BooleanAttribute SystemDefined": true,
	"IntegerAttribute Name": true, "IntegerAttribute SystemDefined": true,
	"RealAttribute Name": true, "RealAttribute SystemDefined": true,
	"StringAttribute Name": true, "StringAttribute SystemDefined": true,
	"DateAttribute Name": true, "DateAttribute SystemDefined": true,
}

// open reports the attributes of an element of the grammar that are not in it, have no
// value that it permits, or are not understood and differ from what they normally are, and
// those that have to be there and are not. Those of a Member are read by mainAttribute.
func (x *xmlReader) open(e xml.StartElement) error {
	g := grammar[e.Name.Local]
	for _, a := range g.attributes {
		if a.required && a.name != "Lang" && !slices.ContainsFunc(e.Attr, func(have xml.Attr) bool { return have.Name.Local == a.name && have.Name.Space == "" }) {
			if err := x.note(ReasonAttribute, e.Name.Local+" without "+a.name); err != nil {
				return err
			}
		}
	}
	for _, a := range e.Attr {
		if e.Name.Local == "MultiLanguageText" && a.Name.Local == "Lang" && a.Name.Space == "" {
			continue // whatever it is: the language of a comment restricts nothing
		}
		if a.Name.Space == "xmlns" || a.Name.Space == "" && a.Name.Local == "xmlns" {
			continue
		}
		if s := g.attribute(a.Name.Local); s != nil && a.Name.Space == "" && s.valid(a.Value) &&
			(s.normal != "" && s.text.canonical(a.Value) == s.normal || understood[a.Name.Local] || understood[e.Name.Local+" "+a.Name.Local]) {
			continue
		}
		if err := x.note(ReasonAttribute, cut(e.Name.Local)+" "+cut(a.Name.Local)+" := "+quote(cut(a.Value))); err != nil {
			return err
		}
	}
	return nil
}

// inside calls do for every element in the one that is read, of the name in. An element
// that the grammar does not have there is reported, and so is a second one of what can be
// there once. When strict is true the first of the two ends the reading: it is for the
// members of a data block, where one that is not read moves all others.
func (x *xmlReader) inside(in string, strict bool, do func(xml.StartElement) error) error {
	seen := map[string]bool{}
	return x.each(func(e xml.StartElement) error {
		name := e.Name.Local
		i := slices.IndexFunc(grammar[in].children, func(c xmlChild) bool { return c.name == name })
		if i < 0 && strict {
			return x.fail(ErrSyntax, "%s in %s", cut(name), in)
		}
		if i < 0 {
			return x.unknown(e)
		}
		if seen[name] && !grammar[in].children[i].many {
			return x.unknown(e)
		}
		seen[name] = true
		return do(e)
	})
}
