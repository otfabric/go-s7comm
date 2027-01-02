// SPDX-License-Identifier: MIT

package project

import (
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	maxToken = 1 << 20 // bytes of one tag, or of one text
	maxNest  = 256     // of XML elements in each other
)

// interfaces are the versions of the format of members that are known: those of
// TIA Portal V14 SP1 to V21. The grammar is of the last one. The schemas of the others are
// not at hand; what they have and the grammar has not is reported.
var interfaces = []string{"v2", "v3", "v4", schemaVersion}

const interfaceSpace = "http://www.siemens.com/automation/Openness/SW/Interface/"

// xmlReader reads one XML file, element by element. A method that is called for an
// element reads all of it.
type xmlReader struct {
	*reader
	file   string
	offset int // of the byte that the decoder reads next
	token  int // where the token starts that it reads
	dec    *xml.Decoder
	nest   int
	levels []level       // of the member that is read, from the outermost
	starts *[]StartValue // of the block or type that is read
}

// level is a member on the way to the one that is read.
type level struct {
	name string
	dims int // of the array that it is
}

var errToken = errors.New("a tag or text of more than " + strconv.Itoa(maxToken) + " bytes")

// ReadByte gives the decoder its input. It ends a token that is too long: the
// decoder itself keeps all of one, and an attribute takes ten times its text.
func (x *xmlReader) ReadByte() (byte, error) {
	switch {
	case x.offset == len(x.file):
		return 0, io.EOF
	case x.offset-x.token >= maxToken:
		return 0, errToken
	}
	x.offset++
	return x.file[x.offset-1], nil
}

// Read is there because the decoder asks for an io.Reader. It uses ReadByte.
func (x *xmlReader) Read([]byte) (int, error) { return 0, errors.ErrUnsupported }

// xml reads a file of TIA Portal Openness.
func (r *reader) xml(text string) error {
	x := &xmlReader{reader: r, file: text}
	x.dec = xml.NewDecoder(x)
	e, ok, err := x.child()
	if err != nil {
		return err
	}
	if !ok || e.Name.Local != "Document" {
		return r.fail(ErrSyntax, "no Document")
	}
	x.in, x.at = "", nil
	if err := x.others(e); err != nil {
		return err
	}
	if err := x.each(x.object); err != nil {
		return err
	}
	_, more, err := x.child()
	if more {
		return r.fail(ErrSyntax, "something after the end")
	}
	return err
}

// step returns the next token, nil at the end of the file.
func (x *xmlReader) step() (xml.Token, error) {
	line, _ := x.dec.InputPos()
	x.pos.Line = line
	x.token = int(x.dec.InputOffset())
	t, err := x.dec.Token()
	switch {
	case errors.Is(err, io.EOF):
		return nil, nil
	case errors.Is(err, errToken):
		return nil, x.fail(ErrLimit, "%v", err)
	case err != nil:
		return nil, x.fail(ErrSyntax, "%v", err)
	}
	switch t.(type) {
	case xml.StartElement:
		if x.nest++; x.nest > maxNest {
			return nil, x.fail(ErrLimit, "elements deeper than %d", maxNest)
		}
	case xml.EndElement:
		x.nest--
	case xml.Directive:
		return nil, x.fail(ErrSyntax, "a document type")
	}
	return t, nil
}

// child returns the next element in the one that is read, or false at its end.
func (x *xmlReader) child() (e xml.StartElement, ok bool, err error) {
	for {
		t, err := x.step()
		if err != nil {
			return e, false, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			return t, true, nil
		case xml.EndElement, nil:
			return e, false, nil
		case xml.CharData:
			if text := strings.TrimSpace(string(t)); text != "" {
				return e, false, x.fail(ErrSyntax, "text between elements: %q", cut(text))
			}
		}
	}
}

// each calls do for every element in the one that is read.
func (x *xmlReader) each(do func(xml.StartElement) error) error {
	for {
		e, ok, err := x.child()
		if err != nil || !ok {
			return err
		}
		if err := do(e); err != nil {
			return err
		}
	}
}

// within calls do for every element in the elements of that name, and leaves out the
// others.
func (x *xmlReader) within(name string, do func(xml.StartElement) error) error {
	return x.each(func(e xml.StartElement) error {
		if e.Name.Local != name {
			return x.leave()
		}
		return x.each(do)
	})
}

// leave goes to the end of the element that is read.
func (x *xmlReader) leave() error {
	for end := x.nest - 1; x.nest > end; {
		if _, err := x.step(); err != nil {
			return err
		}
	}
	return nil
}

// text returns the text of an element without elements in it.
func (x *xmlReader) text() (string, error) {
	var b strings.Builder
	for {
		t, err := x.step()
		if err != nil {
			return "", err
		}
		switch t := t.(type) {
		case xml.StartElement:
			return "", x.fail(ErrSyntax, "element %s in a text", cut(t.Name.Local))
		case xml.EndElement:
			return b.String(), nil
		case xml.CharData:
			if b.Write(t); b.Len() > MaxText {
				return "", x.fail(ErrLimit, "a value of more than %d bytes", MaxText)
			}
		}
	}
}

// name reads the text of an element that is a name.
func (x *xmlReader) name(what string, to *string) error {
	text, err := x.text()
	if err == nil {
		*to, err = x.checkName(what, text)
	}
	return err
}

func (x *xmlReader) checkName(what, name string) (string, error) {
	switch {
	case strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\"\r\n"):
		return "", x.fail(ErrSyntax, "%s has the name %q", what, cut(name))
	case len(name) > MaxName:
		return "", x.fail(ErrLimit, "a name of %d bytes", len(name))
	}
	return name, nil
}

// texts are the elements of a comment or title of a block or type, with the XML attributes
// of each. The schemas do not have them.
var texts = map[string][]string{
	"MultilingualText": {"ID", "CompositionName"}, "ObjectList": nil, "MultilingualTextItem": {"ID", "CompositionName"},
	"AttributeList": nil, "Culture": nil, "Text": nil,
}

// comment keeps the first text that is not empty of the comment of a member.
func (x *xmlReader) comment(e xml.StartElement, to *string) error {
	if err := x.open(e); err != nil {
		return err
	}
	return x.inside("Comment", false, func(e xml.StartElement) error {
		if err := x.open(e); err != nil {
			return err
		}
		text, err := x.text()
		if err != nil {
			return err
		}
		if e.Name.Local == "IntegerAttribute" { // the number of blanks before the comment
			if name := attr(e, "Name"); name != "NumBLs" || !textInteger.valid(text) {
				return x.note(ReasonAttribute, "Comment "+cut(name)+" := "+quote(cut(text)))
			}
			return nil
		}
		if *to == "" {
			*to = strings.TrimSpace(text)
		}
		return nil
	})
}

// words keeps the first text that is not empty of a comment or title: there is one for
// each language. What does not belong in a comment is among the issues.
func (x *xmlReader) words(e xml.StartElement, to *string) error {
	if err := x.others(e, texts[e.Name.Local]...); err != nil {
		return err
	}
	switch e.Name.Local {
	case "Text", "Culture":
		text, err := x.text()
		if *to == "" && e.Name.Local != "Culture" {
			*to = strings.TrimSpace(text)
		}
		return err
	}
	return x.each(func(e xml.StartElement) error {
		if _, ok := texts[e.Name.Local]; !ok {
			return x.unknown(e)
		}
		return x.words(e, to)
	})
}

// first keeps the first text that is not empty of the elements of that name, at any
// depth: a comment has one for each language.
func (x *xmlReader) first(name string, to *string) error {
	for end := x.nest - 1; x.nest > end; {
		t, err := x.step()
		if err != nil {
			return err
		}
		if e, ok := t.(xml.StartElement); !ok || e.Name.Local != name {
			continue
		}
		text, err := x.text()
		if err != nil {
			return err
		}
		if *to == "" {
			*to = strings.TrimSpace(text)
		}
	}
	return nil
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name && a.Name.Space == "" {
			return a.Value
		}
	}
	return ""
}

// object reads what is in the document.
func (x *xmlReader) object(e xml.StartElement) error {
	start, pos, issues := x.token, x.pos, len(x.p.Issues)
	x.in, x.at, x.levels = "", nil, nil
	switch e.Name.Local {
	case "Engineering":
		x.p.Sources[len(x.p.Sources)-1].Tool = cut(attr(e, "version"))
		if err := x.others(e, "version"); err != nil {
			return err
		}
		return x.leave()
	case "DocumentInfo":
		return x.leave()
	}
	if err := x.part(); err != nil {
		return err
	}
	switch e.Name.Local {
	case "SW.Blocks.GlobalDB":
		b, err := x.block(e, pos)
		if err != nil {
			return err
		}
		x.issuesIn(issues, b.Name)
		return x.addBlock(b, x.file[start:x.dec.InputOffset()], issues)
	case "SW.Types.PlcStruct":
		u, err := x.userType(e, pos)
		if err != nil {
			return err
		}
		x.issuesIn(issues, u.Name)
		return x.addType(u, x.file[start:x.dec.InputOffset()], issues)
	case "SW.Tags.PlcTagTable":
		t, err := x.tagTable(pos)
		if err != nil {
			return err
		}
		x.issuesIn(issues, t.Name)
		known, err := x.known("tag table", t.Name, x.file[start:x.dec.InputOffset()], pos, issues)
		if err == nil && !known {
			x.p.Tables = append(x.p.Tables, t)
		}
		return err
	}
	return x.leaveObject(e, pos)
}

// leaveObject leaves out an object, and keeps its name and number: it can be the same thing
// as one that is read.
func (x *xmlReader) leaveObject(e xml.StartElement, pos Position) error {
	l := leftOut{pos: pos, kind: cut(e.Name.Local)}
	names, numbers := 0, 0
	err := x.within("AttributeList", func(a xml.StartElement) error {
		switch a.Name.Local {
		case "Name":
			names++
			return x.name(e.Name.Local, &l.name)
		case "Number":
			numbers++
			text, err := x.text()
			if n, ok := number(text); ok && n != 0 {
				l.number = n
			} else {
				l.number = anyNumber
			}
			return err
		}
		return x.leave()
	})
	if err != nil {
		return err
	}
	text := l.kind + " " + strconv.Quote(cut(l.name))
	if names > 1 { // which of them counts is not known
		l.name = ""
	}
	if numbers > 1 {
		l.number = anyNumber
	}
	if codeBlocks[e.Name.Local] {
		l.number = 0
	}
	if strings.HasPrefix(e.Name.Local, "SW.Types.") {
		x.lose(pos, l.kind, l.name)
	} else if !noBlock(e.Name.Local) {
		x.left = append(x.left, l)
	}
	return x.issueAt(pos, "", ReasonLeftOut, text)
}

// issuesIn says what the issues are in: the name comes after the members.
func (x *xmlReader) issuesIn(from int, name string) {
	for i := range x.p.Issues[from:] {
		x.p.Issues[from+i].In = name
	}
}

func (x *xmlReader) block(e xml.StartElement, pos Position) (DataBlock, error) {
	b := DataBlock{Access: AccessUnspecified, Pos: pos}
	x.starts = &b.Starts
	err := x.interfaceOf(e, "a data block", "Static", &b.Name, &b.Header, &b.Members, func(e xml.StartElement) (bool, error) {
		switch e.Name.Local {
		case "Number":
			text, err := x.text()
			if err != nil {
				return true, err
			}
			n, ok := number(text)
			if !ok || n == 0 {
				return true, x.fail(ErrSyntax, "block number %q", cut(text))
			}
			b.Number = n
			return true, nil
		case "MemoryLayout":
			text, err := x.text()
			if err != nil {
				return true, err
			}
			switch text {
			case "Standard":
				b.Access = AccessStandard
			case "Optimized":
				b.Access = AccessOptimized
			default:
				return true, x.issue(x.pos, ReasonAttribute, "MemoryLayout := "+quote(cut(text)))
			}
			return true, nil
		}
		return false, nil
	})
	return b, err
}

func (x *xmlReader) userType(e xml.StartElement, pos Position) (UserType, error) {
	u := UserType{Pos: pos}
	x.starts = &u.Starts
	err := x.interfaceOf(e, "a type", "None", &u.Name, &u.Header, &u.Members, func(xml.StartElement) (bool, error) { return false, nil })
	return u, err
}

// interfaceOf reads what blocks and types have in common. other reads an attribute
// that only one of them has, and reports whether it did.
func (x *xmlReader) interfaceOf(e xml.StartElement, what, section string, name *string, h *Header, ms *[]Member, other func(xml.StartElement) (bool, error)) error {
	pos, found, seen := x.pos, false, map[string]bool{}
	if err := x.others(e, "ID"); err != nil {
		return err
	}
	err := x.each(func(e xml.StartElement) error {
		switch e.Name.Local {
		case "ObjectList":
			if err := x.others(e); err != nil {
				return err
			}
			return x.each(func(e xml.StartElement) error {
				if e.Name.Local == "MultilingualText" {
					switch attr(e, "CompositionName") {
					case "Comment":
						return x.words(e, &h.Comment)
					case "Title":
						return x.words(e, &h.Title)
					}
				}
				return x.unknown(e)
			})
		case "AttributeList":
			if err := x.others(e); err != nil {
				return err
			}
			return x.each(func(e xml.StartElement) error {
				if err := x.others(e, "ReadOnly"); err != nil {
					return err
				}
				if seen[e.Name.Local] { // which of them counts is not known
					if err := x.note(ReasonAttribute, "a second "+cut(e.Name.Local)); err != nil {
						return err
					}
				}
				seen[e.Name.Local] = true
				if e.Name.Local == "Interface" {
					if found {
						return x.fail(ErrSyntax, "a second Interface")
					}
					found = true
					return x.each(func(e xml.StartElement) (err error) {
						*ms, err = x.sections(e, section)
						return err
					})
				}
				if done, err := other(e); done {
					return err
				}
				return x.attribute(what, e, name, h)
			})
		}
		return x.unknown(e)
	})
	if err != nil {
		return err
	}
	x.pos = pos
	if *name == "" || !found {
		return x.fail(ErrSyntax, "%s without a name or without its Interface", what)
	}
	return x.unique(*ms)
}

// note is issue for what can be there any number of times without a member: it counts.
func (x *xmlReader) note(reason Reason, text string) error {
	if err := x.part(); err != nil {
		return err
	}
	return x.issue(x.pos, reason, text)
}

// unknown leaves out an element that this package does not know, and says so: it can
// have a restriction.
func (x *xmlReader) unknown(e xml.StartElement) error {
	if err := x.note(ReasonLeftOut, cut(e.Name.Local)); err != nil {
		return err
	}
	return x.leave()
}

// others reports the XML attributes of an element that are not among those known.
func (x *xmlReader) others(e xml.StartElement, known ...string) error {
	for _, a := range e.Attr {
		if a.Name.Space == "xmlns" || a.Name.Space == "" && (a.Name.Local == "xmlns" || a.Name.Local == "Informative" || slices.Contains(known, a.Name.Local)) {
			continue
		}
		if err := x.note(ReasonAttribute, cut(e.Name.Local)+" "+cut(a.Name.Local)+" := "+quote(cut(a.Value))); err != nil {
			return err
		}
	}
	return nil
}

// headers are the attributes of a block or type that this package knows, with those
// that TIA Portal adds to an export with the read-only ones. Every other one is among
// the issues. Those that restrict something are for the reader of the model to judge.
var headers = map[string]bool{
	"Access": true, "AutoNumber": true, "DBAccessibleFromOPCUA": true, "DBAccessibleFromWebserver": true,
	"IsFailsafeCompliant": true, "IsKnowHowProtected": true, "IsOnlyStoredInLoadMemory": true, "IsPLCDB": true,
	"IsRetainMemResEnabled": true, "IsWriteProtectedInAS": true, "MemoryReserve": true, "Namespace": true,
	"ProgrammingLanguage": true,

	"CodeModifiedDate": true, "CompileDate": true, "CreationDate": true, "DownloadDate": true,
	"InterfaceModifiedDate": true, "IsConsistent": true, "LoadMemoryLength": true, "ModifiedDate": true,
	"ParameterModified": true, "StructureModified": true, "WorkMemoryLength": true,
}

// protections are the attributes of a block that keep something from others unless they are
// false.
var protections = map[string]bool{"IsKnowHowProtected": true, "IsOnlyStoredInLoadMemory": true, "IsWriteProtectedInAS": true}

// attribute reads an attribute of a block or type.
func (x *xmlReader) attribute(what string, e xml.StartElement, name *string, h *Header) error {
	if e.Name.Local == "Name" {
		return x.name(what, name)
	}
	text, err := x.text()
	if err != nil {
		return err
	}
	if text == "" {
		if strings.HasPrefix(e.Name.Local, "Header") || e.Name.Local == "Namespace" {
			return nil
		}
		if protections[e.Name.Local] { // it can be one, so it is not lost
			h.Attributes = append(h.Attributes, Attribute{Name: e.Name.Local})
		}
		return x.note(ReasonAttribute, cut(e.Name.Local)+" has no value")
	}
	switch e.Name.Local {
	case "HeaderAuthor":
		h.Author = text
	case "HeaderFamily":
		h.Family = text
	case "HeaderName":
		h.HeaderName = text
	case "HeaderVersion":
		h.Version = text
	default:
		h.Attributes = append(h.Attributes, Attribute{Name: e.Name.Local, Value: text})
		if !headers[e.Name.Local] || e.Name.Local == "Access" && text != "Published" {
			return x.note(ReasonAttribute, cut(e.Name.Local)+" := "+quote(cut(text)))
		}
		return x.part()
	}
	return nil
}

// sections reads the members of a block or a type.
func (x *xmlReader) sections(e xml.StartElement, section string) (ms []Member, err error) {
	version, ok := strings.CutPrefix(e.Name.Space, interfaceSpace)
	if e.Name.Local != "Sections" || !ok || !slices.Contains(interfaces, version) {
		return nil, x.fail(ErrSyntax, "an Interface of %q %s, and not Sections of %s%s", cut(e.Name.Space), cut(e.Name.Local), interfaceSpace, strings.Join(interfaces, ", "))
	}
	return ms, x.sectionsIn(e, section, func(e xml.StartElement) error {
		m, err := x.member(e, 1, false)
		ms = append(ms, m)
		return err
	})
}

// sectionsIn calls do for each member in Sections. All have to be in a section of one name,
// or of any when it is "". What the grammar has for the interfaces of functions and classes
// only, such as a base class, ends the reading: members would be missing or misplaced.
func (x *xmlReader) sectionsIn(e xml.StartElement, section string, do func(xml.StartElement) error) error {
	if err := x.open(e); err != nil {
		return err
	}
	return x.inside("Sections", section != "", func(e xml.StartElement) error {
		if e.Name.Local == "AttributeList" { // of all members together
			var of Member
			if err := x.attributeList(&of, e); err != nil {
				return err
			}
			for _, a := range of.Attributes { // the model has no place for them
				if err := x.note(ReasonAttribute, "Sections "+cut(a.Name)+" := "+quote(cut(a.Value))); err != nil {
					return err
				}
			}
			return nil
		}
		if err := x.open(e); err != nil {
			return err
		}
		if name := attr(e, "Name"); section != "" && name != section {
			return x.fail(ErrSyntax, "Section %q, and not %q", cut(name), section)
		}
		return x.inside("Section", true, func(e xml.StartElement) error {
			if e.Name.Local != "Member" {
				return x.fail(ErrSyntax, "%s in a Section", cut(e.Name.Local))
			}
			return do(e)
		})
	})
}

// member reads a member with those in it. inside is true for a member of another
// type, which is there for its start value.
func (x *xmlReader) member(e xml.StartElement, depth int, inside bool) (m Member, err error) {
	if depth > MaxDepth {
		return m, x.fail(ErrLimit, "structures deeper than %d", MaxDepth)
	}
	if err := x.part(); err != nil {
		return m, err
	}
	m.Pos = x.pos
	if m.Name, err = x.checkName("a member", attr(e, "Name")); err != nil {
		return m, err
	}
	x.at = append(x.at, m.Name)
	if m.Type, err = x.datatype(attr(e, "Datatype")); err != nil {
		return m, err
	}
	for _, a := range e.Attr {
		if err := x.mainAttribute(&m, a); err != nil {
			return m, err
		}
	}
	x.levels = append(x.levels, level{name: m.Name, dims: len(m.Type.Dimensions)})
	started := false
	err = x.inside("Member", false, func(e xml.StartElement) error {
		pos := x.pos
		switch e.Name.Local {
		case "AttributeList":
			return x.attributeList(&m, e)
		case "Comment":
			return x.comment(e, &m.Comment)
		case "StartValue":
			if err := x.second(&started); err != nil {
				return err
			}
			text, ok, err := x.startValue(e)
			if err != nil || !ok {
				return err
			}
			if !inside {
				m.Start = text
				return nil
			}
			return x.addStart(pos, nil, text)
		case "Subelement":
			index, err := x.elementIndex(e)
			if err == nil {
				err = x.open(e)
			}
			if err != nil {
				return err
			}
			if index == nil {
				if err := x.note(ReasonStart, "Subelement "+quote(cut(attr(e, "Path")))); err != nil {
					return err
				}
			}
			// An AttributeList is not in the grammar here. A restriction in one is reported
			// as that all the same.
			started := false
			return x.each(func(e xml.StartElement) error {
				switch e.Name.Local {
				case "StartValue":
					if err := x.second(&started); err != nil {
						return err
					}
				case "AttributeList": // of one element
					var of Member
					if err := x.attributeList(&of, e); err != nil {
						return err
					}
					return x.leftOut(pos, of.Attributes)
				case "Comment":
					return x.comment(e, new(string))
				default:
					return x.unknown(e)
				}
				text, ok, err := x.startValue(e)
				if err != nil || !ok {
					return err
				}
				if index == nil {
					return x.issue(pos, ReasonStart, cut(text))
				}
				return x.addStart(pos, index, text)
			})
		case "Member":
			if m.Type.Kind != KindStruct {
				return x.fail(ErrSyntax, "members in a %s", cut(m.Type.Name))
			}
			of, err := x.member(e, depth+1, inside)
			m.Type.Members = append(m.Type.Members, of)
			return err
		case "Sections": // of another type
			return x.sectionsIn(e, "", func(e xml.StartElement) error {
				of, err := x.member(e, depth+1, true)
				m.Type.listed = append(m.Type.listed, of)
				return err
			})
		}
		return x.unknown(e)
	})
	if err == nil && inside {
		// The type has the members, and not this use of it. So a restriction of the use
		// has no place, also when it is an XML attribute of the member.
		err = x.leftOut(m.Pos, m.Attributes)
	}
	if err != nil {
		return m, err
	}
	x.at, x.levels = x.at[:len(x.at)-1], x.levels[:len(x.levels)-1]
	return m, x.unique(m.Type.Members)
}

// datatype reads the type of a member or tag.
func (x *xmlReader) datatype(text string) (Type, error) {
	if len(text) > MaxText {
		return Type{}, x.fail(ErrLimit, "a type of %d bytes", len(text))
	}
	x.scanner = scanner{src: text, line: x.pos.Line}
	t, err := x.typeName()
	if err != nil {
		return t, err
	}
	if end := x.take(); end.kind != tokEOF {
		return t, x.fail(ErrSyntax, "%s after the type", end.describe())
	}
	return t, nil
}

// mainAttribute reads an XML attribute of a member.
func (x *xmlReader) mainAttribute(m *Member, a xml.Attr) error {
	if a.Name.Space == "xmlns" {
		return nil
	}
	if a.Name.Space != "" { // whatever its name is, it is not that of TIA Portal
		return x.note(ReasonAttribute, cut(a.Name.Space)+" "+cut(a.Name.Local)+" := "+quote(cut(a.Value)))
	}
	if s := grammar["Member"].attribute(a.Name.Local); s != nil && s.normal != "" && s.normal == s.text.canonical(a.Value) {
		return nil
	}
	switch a.Name.Local {
	case "Remanence":
		if a.Value == remanenceRetain {
			m.Retain = true
			return nil
		}
	case "Name", "Datatype":
		return nil
	case "Informative":
		if textBoolean.valid(a.Value) {
			return nil
		}
	}
	if unclear(a.Name.Local, a.Value) {
		if err := x.note(ReasonAttribute, cut(a.Name.Local)+" := "+quote(cut(a.Value))); err != nil {
			return err
		}
	}
	return x.addAttribute(&m.Attributes, a.Name.Local, a.Value)
}

// defaults are the values that an entry of an AttributeList has when it is not there. One
// export setting writes them and another does not: both are the same project. The schemas
// do not have them.
var defaults = map[string]string{
	"ExternalAccessible": "true", "ExternalVisible": "true", "ExternalWritable": "true", "SetPoint": "false",
	"UserVisible": "true", "UserReadOnly": "false", "UserDeletable": "true",
}

func (x *xmlReader) addAttribute(to *[]Attribute, name, value string) error {
	if d, ok := defaults[name]; ok && d == value {
		return nil
	}
	if err := x.part(); err != nil {
		return err
	}
	*to = append(*to, Attribute{Name: name, Value: value})
	if !knownAttributes[fold(name)] {
		return x.issue(x.pos, ReasonAttribute, cut(name)+" := "+quote(cut(value)))
	}
	return nil
}

// restricting are the attributes that say who may use a member.
var restricting = map[string]bool{
	"externalaccessible": true, "externalvisible": true, "externalwritable": true,
	"userreadonly": true, "hmireadonly": true, "codereadonly": true,
}

// unclear reports whether a member says neither that it is restricted nor that it is not.
func unclear(name, value string) bool { return restricting[fold(name)] && !textBoolean.valid(value) }

// leftOut reports the restrictions among attributes that the model has no place for:
// those of one element of an array, and those of a member of a type where the type is
// used. Whoever writes to a controller has to know that there is one.
func (x *xmlReader) leftOut(pos Position, as []Attribute) error {
	for _, a := range as {
		if restricting[fold(a.Name)] {
			if err := x.issue(pos, ReasonAttribute, "only here: "+cut(a.Name)+" := "+quote(cut(a.Value))); err != nil {
				return err
			}
		}
	}
	return nil
}

// attributeList reads the AttributeList of a member, or of an element of one.
func (x *xmlReader) attributeList(m *Member, e xml.StartElement) error {
	if err := x.open(e); err != nil {
		return err
	}
	return x.inside("AttributeList", false, func(e xml.StartElement) error { return x.memberAttribute(m, e) })
}

// memberAttribute reads an entry of the AttributeList of a member.
func (x *xmlReader) memberAttribute(m *Member, e xml.StartElement) error {
	if err := x.open(e); err != nil {
		return err
	}
	name := attr(e, "Name")
	if name == "At" { // offsets by the rules would be wrong
		return x.fail(ErrSyntax, "a member of a data block that shares the place of another one")
	}
	text, err := x.text()
	if err != nil {
		return err
	}
	if is := grammar[e.Name.Local].text; is.valid(text) && !unclear(name, text) {
		text = is.canonical(text)
	} else if err := x.note(ReasonAttribute, cut(e.Name.Local)+" "+cut(name)+" := "+quote(cut(text))); err != nil {
		return err
	}
	return x.addAttribute(&m.Attributes, name, text)
}

// second reports a start value after another one: the grammar has room for more than one,
// and does not say which of them counts.
func (x *xmlReader) second(started *bool) error {
	if !*started {
		*started = true
		return nil
	}
	return x.note(ReasonStart, "a second StartValue")
}

// startValue reads a StartValue. ok is false for one that names a constant and has no
// value: that is among the issues, and not as if there were no start value.
func (x *xmlReader) startValue(e xml.StartElement) (text string, ok bool, err error) {
	if err := x.open(e); err != nil {
		return "", false, err
	}
	pos := x.pos
	if text, err = x.text(); err != nil {
		return "", false, err
	}
	if constant := attr(e, "ConstantName"); constant != "" && strings.TrimSpace(text) == "" {
		return "", false, x.issue(pos, ReasonStart, "the constant "+quote(cut(constant))+" without its value")
	}
	return text, true, nil
}

// elementIndex returns the indexes in the Path of a Subelement. There are none when it has
// no Path, or one with a second part: the grammar has both, and nothing says what they mean.
func (x *xmlReader) elementIndex(e xml.StartElement) (index []int, err error) {
	path := attr(e, "Path")
	if s := grammar["Subelement"].attribute("Path"); path == "" || strings.Contains(path, ";") && s.valid(path) {
		return nil, nil
	}
	for text := range strings.SplitSeq(path, ",") {
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 32)
		if err != nil || len(index) == maxDims*MaxDepth {
			return nil, x.fail(ErrSyntax, "Subelement %q", cut(path))
		}
		index = append(index, int(n))
	}
	return index, nil
}

// addStart adds a value for the member that is read. index has the indexes of all
// arrays on the way to it, those of the outermost first.
func (x *xmlReader) addStart(pos Position, index []int, text string) error {
	dims := 0
	for i, l := range x.levels {
		if index != nil || i < len(x.levels)-1 { // without an index the value can be for an array
			dims += l.dims
		}
	}
	if len(index) != dims {
		return x.issue(pos, ReasonStart, cut(text))
	}
	var path []byte
	var steps []step
	for _, l := range x.levels {
		if err := x.part(); err != nil {
			return err
		}
		steps = append(steps, step{name: l.name})
		path = appendName(path, l.name)
		if l.dims > 0 && index != nil {
			steps = append(steps, step{index: index[:l.dims:l.dims]})
			path = appendIndex(path, index[:l.dims])
			index = index[l.dims:]
		}
	}
	if x.said += len(path); x.said > x.most.bytes {
		return x.fail(ErrLimit, "more than %d bytes of paths", x.most.bytes)
	}
	*x.starts = append(*x.starts, StartValue{Path: string(path), Text: text, Pos: pos, steps: steps})
	return nil
}

func (x *xmlReader) tagTable(pos Position) (TagTable, error) {
	t := TagTable{Pos: pos}
	err := x.each(func(e xml.StartElement) error {
		switch e.Name.Local {
		case "AttributeList":
			return x.each(func(e xml.StartElement) error {
				if e.Name.Local != "Name" {
					return x.leave()
				}
				return x.name("a tag table", &t.Name)
			})
		case "ObjectList":
			return x.each(func(e xml.StartElement) error {
				pos := x.pos
				if err := x.part(); err != nil {
					return err
				}
				switch e.Name.Local {
				case "SW.Tags.PlcTag":
					g := Tag{Pos: pos}
					err := x.entry("a tag", "LogicalAddress", &g.Name, &g.Type, &g.Address, &g.Comment, &g.Attributes)
					t.Tags = append(t.Tags, g)
					return err
				case "SW.Tags.PlcUserConstant":
					c, attributes := Constant{Pos: pos}, []Attribute(nil)
					err := x.entry("a constant", "Value", &c.Name, &c.Type, &c.Value, &c.Comment, &attributes)
					t.Constants = append(t.Constants, c)
					return err
				}
				if err := x.issue(pos, ReasonLeftOut, cut(e.Name.Local)); err != nil {
					return err
				}
				return x.leave()
			})
		}
		return x.leave()
	})
	if err != nil {
		return t, err
	}
	if t.Name == "" {
		x.pos = pos
		return t, x.fail(ErrSyntax, "a tag table without a name")
	}
	return t, nil
}

// entry reads a tag or a constant. what says which, and key is the attribute that
// has its address or value.
func (x *xmlReader) entry(what, key string, name *string, typ *Type, value, comment *string, attributes *[]Attribute) error {
	pos := x.pos
	typ.Kind = KindMissing // it can be exported without
	err := x.each(func(e xml.StartElement) error {
		switch e.Name.Local {
		case "ObjectList":
			return x.first("Text", comment)
		case "AttributeList":
			return x.each(func(e xml.StartElement) (err error) {
				if e.Name.Local == "Name" {
					return x.name(what, name)
				}
				text, err := x.text()
				switch {
				case err != nil || text == "":
				case e.Name.Local == key:
					*value = text
				case e.Name.Local == "DataTypeName":
					if *typ, err = x.datatype(text); err == nil && typ.Kind == KindStruct {
						err = x.fail(ErrSyntax, "%s that is a structure", what)
					}
				default:
					err = x.addAttribute(attributes, e.Name.Local, text)
				}
				return err
			})
		}
		return x.leave()
	})
	if err == nil && *name == "" {
		x.pos = pos
		err = x.fail(ErrSyntax, "%s without a name", what)
	}
	return err
}
