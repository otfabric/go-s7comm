// SPDX-License-Identifier: MIT

package project

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Input is one source file: its name, for positions, and its content.
type Input struct {
	Name string
	Data []byte
}

// Read reads the files of one controller, of any of the formats. The order does not
// matter: a block can use a type of a later source. A block, type or tag table that
// several sources define with the same text is there once.
//
// A file whose first character is < is XML. The text is UTF-8, with or without a byte order mark. An error matches ErrSyntax,
// ErrLimit or ErrConflict, and no project is returned with one.
func Read(inputs ...Input) (*Project, error) {
	return readWithin(limits{bytes: MaxBytes, parts: MaxParts}, inputs)
}

// limits are those that tests make smaller.
type limits struct{ bytes, parts int }

func readWithin(most limits, inputs []Input) (*Project, error) {
	r := &reader{p: &Project{types: map[string]int{}, named: map[string]int{}, blocks: map[string]int{}, numbers: map[int]int{}}, most: most, texts: map[string]string{}}
	total := 0
	for i, in := range inputs {
		r.pos = Position{Source: in.Name, Line: 1}
		for _, before := range inputs[:i] {
			if before.Name == in.Name {
				return nil, r.fail(ErrConflict, "two sources of one name")
			}
		}
		if total += len(in.Data); total > most.bytes {
			return nil, r.fail(ErrLimit, "more than %d bytes of sources", most.bytes)
		}
		sum := sha256.Sum256(in.Data)
		r.p.Sources = append(r.p.Sources, Source{Name: in.Name, Format: FormatSource, SHA256: hex.EncodeToString(sum[:]), Size: len(in.Data)})
		if !utf8.Valid(in.Data) {
			return nil, r.fail(ErrSyntax, "the text is not UTF-8")
		}
		read, text := r.source, strings.TrimPrefix(string(in.Data), "\uFEFF")
		if strings.HasPrefix(strings.TrimLeft(text, " \t\r\n"), "<") {
			read, r.p.Sources[i].Format = r.xml, FormatXML
		}
		if err := read(text); err != nil {
			return nil, err
		}
	}
	if err := r.resolve(); err != nil {
		return nil, err
	}
	return r.p, nil
}

// reader reads the sources one after the other. Its methods return an *Error.
type reader struct {
	scanner
	p     *Project
	most  limits
	pos   Position // of the last token taken
	in    string   // the block or type that is read
	at    []string // the member that is read, and those it is in
	said  int      // bytes of the paths of issues
	parts int
	texts map[string]string // of each block and type, by kind and folded name
	lost  map[string]bool   // folded names of the types that were left out
	left  []leftOut
}

func (r *reader) fail(kind error, format string, args ...any) error {
	return &Error{Pos: r.pos, Text: fmt.Sprintf(format, args...), Err: kind}
}

// issue adds an issue about the member that is read.
func (r *reader) issue(pos Position, reason Reason, text string) error {
	var path []byte
	for _, name := range r.at {
		path = appendName(path, name)
	}
	return r.issueAt(pos, string(path), reason, text)
}

func (r *reader) issueAt(pos Position, member string, reason Reason, text string) error {
	if r.said += len(member); r.said > r.most.bytes {
		r.pos = pos
		return r.fail(ErrLimit, "more than %d bytes of issues", r.most.bytes)
	}
	r.p.Issues = append(r.p.Issues, Issue{Pos: pos, In: r.in, Member: member, Reason: reason, Text: text})
	return nil
}

// issueOf adds an issue about the block or type that r.in names, and not about a member. The
// limit is for the paths of members, so that this one always has a place.
func (r *reader) issueOf(pos Position, reason Reason, text string) {
	r.p.Issues = append(r.p.Issues, Issue{Pos: pos, In: r.in, Reason: reason, Text: text})
}

// part counts something that takes memory in the model.
func (r *reader) part() error {
	if r.parts++; r.parts > r.most.parts {
		return r.fail(ErrLimit, "more than %d blocks, members and values", r.most.parts)
	}
	return nil
}

// take returns the next token that is no comment.
func (r *reader) take() token {
	for {
		if t := r.next(); t.kind != tokComment {
			r.pos.Line = t.line
			return t
		}
	}
}

// peek returns the token that take would.
func (r *reader) peek() token {
	ahead := r.scanner
	for {
		if t := ahead.next(); t.kind != tokComment {
			return t
		}
	}
}

func (r *reader) expect(punct string) error {
	if t := r.take(); !t.is(punct) {
		return r.fail(ErrSyntax, "%q expected, found %s", punct, t.describe())
	}
	return nil
}

// accept takes the next token when it is punct.
func (r *reader) accept(punct string) bool {
	if !r.peek().is(punct) {
		return false
	}
	r.take()
	return true
}

func (r *reader) name() (string, error) {
	t := r.take()
	digit := t.kind == tokWord && t.text[0] >= '0' && t.text[0] <= '9' // such a name has quotation marks
	if t.kind != tokWord && t.kind != tokName || t.text == "" || digit {
		return "", r.fail(ErrSyntax, "a name expected, found %s", t.describe())
	}
	if len(t.text) > MaxName {
		return "", r.fail(ErrLimit, "a name of %d bytes", len(t.text))
	}
	return t.text, nil
}

// skipped are the parts of a program that have no data for the model.
var skipped = map[string]string{
	"FUNCTION_BLOCK":     "END_FUNCTION_BLOCK",
	"FUNCTION":           "END_FUNCTION",
	"ORGANIZATION_BLOCK": "END_ORGANIZATION_BLOCK",
	"NAMESPACE":          "END_NAMESPACE",
	"CLASS":              "END_CLASS",
	"INTERFACE":          "END_INTERFACE",
}

func (r *reader) source(text string) error {
	r.scanner = scanner{src: text, line: 1}
	for {
		r.in = ""
		t := r.take()
		start, pos, issues := t.start, r.pos, len(r.p.Issues)
		switch {
		case t.kind == tokEOF:
			return nil
		case t.word("DATA_BLOCK"):
			b, err := r.dataBlock(pos)
			if err != nil {
				return err
			}
			if err := r.addBlock(b, r.src[start:r.scanner.pos], issues); err != nil {
				return err
			}
		case t.word("TYPE"):
			if ok, err := r.namedTypes(pos); err != nil {
				return err
			} else if ok {
				continue
			}
			u, ok, err := r.userType(pos)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if err := r.addType(u, r.src[start:r.scanner.pos], issues); err != nil {
				return err
			}
		default:
			end := skipped[strings.ToUpper(t.text)]
			if t.kind != tokWord || end == "" {
				return r.fail(ErrSyntax, "DATA_BLOCK or TYPE expected, found %s", t.describe())
			}
			if err := r.skip(pos, strings.ToUpper(t.text), end); err != nil {
				return err
			}
		}
	}
}

// addBlock adds a block with its text to the project. issues is how many issues
// there were before it.
func (r *reader) addBlock(b DataBlock, text string, issues int) error {
	known, err := r.known("block", b.Name, text, b.Pos, issues)
	if err == nil && !known {
		r.p.blocks[fold(b.Name)] = len(r.p.Blocks)
		r.p.Blocks = append(r.p.Blocks, b)
	}
	return err
}

func (r *reader) addType(u UserType, text string, issues int) error {
	known, err := r.known("type", u.Name, text, u.Pos, issues)
	if err == nil && !known {
		r.p.types[fold(u.Name)] = len(r.p.Types)
		r.p.Types = append(r.p.Types, u)
	}
	return err
}

// known reports whether a source before had the same definition. The text of the
// first one stays, with what was found in it.
func (r *reader) known(kind, name, text string, pos Position, issues int) (bool, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	key := kind + " " + fold(name)
	before, ok := r.texts[key]
	if !ok {
		r.texts[key] = text
		return false, nil
	}
	if before != text {
		r.pos = pos
		return false, r.fail(ErrConflict, "%s %q was defined differently before", kind, name)
	}
	r.p.Issues = r.p.Issues[:issues]
	return true, nil
}

// skip leaves out a part of a program up to its end word. Its text is not
// checked: quotes and comments only hide what is in them.
func (r *reader) skip(pos Position, what, end string) error {
	if err := r.part(); err != nil {
		return err
	}
	l := leftOut{pos: pos, kind: what}
	if t := r.peek(); t.kind == tokName || t.kind == tokWord {
		l.name = t.text
		what += " " + strconv.Quote(cut(t.text))
	}
	r.left = append(r.left, l)
	for {
		switch t := r.take(); {
		case t.kind == tokEOF:
			r.pos = pos
			return r.fail(ErrSyntax, "%s without %s", what, end)
		case t.word(end):
			r.accept(";")
			return r.issue(pos, ReasonLeftOut, what)
		}
	}
}

func (r *reader) dataBlock(pos Position) (b DataBlock, err error) {
	b = DataBlock{Access: AccessUnspecified, Pos: pos}
	if err := r.part(); err != nil {
		return b, err
	}
	if b.Name, err = r.name(); err != nil {
		return b, err
	}
	r.in = b.Name
	if b.Header, err = r.header(); err != nil {
		return b, err
	}
	if v, ok := attribute(b.Attributes, "S7_Optimized_Access"); ok {
		switch strings.ToUpper(v) {
		case "TRUE":
			b.Access = AccessOptimized
		case "FALSE":
			b.Access = AccessStandard
		default:
			if err := r.issue(pos, ReasonAttribute, "S7_Optimized_Access := "+quote(cut(v))); err != nil {
				return b, err
			}
		}
	}
	switch t := r.peek(); {
	case t.word("VAR"):
		if b.Members, err = r.sections(); err != nil {
			return b, err
		}
	case t.word("STRUCT"):
		r.take()
		if b.Members, err = r.members("END_STRUCT", 1, false); err != nil {
			return b, err
		}
		r.accept(";")
	default:
		of, _, err := r.typ(1)
		if err != nil {
			return b, err
		}
		b.Of = &of
		r.accept(";")
	}
	if r.peek().word("BEGIN") {
		r.take()
		for !r.peek().word("END_DATA_BLOCK") {
			s, err := r.start()
			if err != nil {
				return b, err
			}
			b.Starts = append(b.Starts, s)
		}
	}
	if t := r.take(); !t.word("END_DATA_BLOCK") {
		return b, r.fail(ErrSyntax, "END_DATA_BLOCK expected, found %s", t.describe())
	}
	r.accept(";")
	return b, nil
}

// lose keeps the name of a type that is left out: the project has one, and nothing about
// it is known.
func (r *reader) lose(pos Position, kind, name string) {
	r.left = append(r.left, leftOut{pos: pos, kind: kind, name: name, isType: true})
	if r.lost == nil {
		r.lost = map[string]bool{}
	}
	r.lost[fold(name)] = true
}

// leaveType goes to the end of the TYPE that started at pos, and returns the names in it
// that have a colon after them: those of its types are among them.
func (r *reader) leaveType(pos Position) (names []string, err error) {
	var last token
	for t := r.take(); !t.word("END_TYPE"); t = r.take() {
		if t.kind == tokEOF {
			r.pos = pos
			return nil, r.fail(ErrSyntax, "TYPE without END_TYPE")
		}
		if t.is(":") && (last.kind == tokName || last.kind == tokWord) {
			names = append(names, last.text)
		}
		last = t
	}
	r.accept(";")
	return names, nil
}

// userType reads a type. ok is false for one that is no structure, which is left
// out.
func (r *reader) userType(pos Position) (u UserType, ok bool, err error) {
	u.Pos = pos
	if err := r.part(); err != nil {
		return u, false, err
	}
	if u.Name, err = r.name(); err != nil {
		return u, false, err
	}
	r.in = u.Name
	if u.Header, err = r.header(); err != nil {
		return u, false, err
	}
	if t := r.peek(); !t.word("STRUCT") {
		if t.word("END_TYPE") {
			r.take()
			return u, false, r.fail(ErrSyntax, "a type without a structure")
		}
		r.in = ""
		r.lose(pos, "TYPE", u.Name)
		if _, err := r.leaveType(pos); err != nil {
			return u, false, err
		}
		return u, false, r.issue(pos, ReasonLeftOut, "TYPE "+strconv.Quote(cut(u.Name))+", which is no structure")
	}
	r.take()
	if u.Members, err = r.members("END_STRUCT", 1, false); err != nil {
		return u, false, err
	}
	r.accept(";")
	if t := r.take(); !t.word("END_TYPE") {
		return u, false, r.fail(ErrSyntax, "END_TYPE expected, found %s", t.describe())
	}
	r.accept(";")
	return u, true, nil
}

// header reads what is between the name and the declaration. A comment on a line
// of its own there is the comment of the block.
func (r *reader) header() (h Header, err error) {
	var comments []string
	for {
		ahead := r.scanner
		t := ahead.next()
		if t.kind == tokComment {
			r.scanner = ahead
			comments = append(comments, t.text)
			continue
		}
		h.Comment = strings.Join(comments, "\n")
		switch {
		case t.is("{"):
			at, err := r.attributes()
			if err != nil {
				return h, err
			}
			h.Attributes = append(h.Attributes, at...)
		case t.word("TITLE"):
			r.take()
			if err := r.expect("="); err != nil {
				return h, err
			}
			h.Title = r.restOfLine()
		case t.word("AUTHOR", "FAMILY", "NAME", "VERSION"):
			r.take()
			if err := r.expect(":"); err != nil {
				return h, err
			}
			line, _, _ := strings.Cut(r.restOfLine(), "//")
			*map[string]*string{"AUTHOR": &h.Author, "FAMILY": &h.Family, "NAME": &h.HeaderName, "VERSION": &h.Version}[strings.ToUpper(t.text)] = strings.TrimSpace(line)
		case t.word("NON_RETAIN", "RETAIN", "READ_ONLY", "UNLINKED", "KNOW_HOW_PROTECT"):
			r.take()
			if err := r.part(); err != nil {
				return h, err
			}
			h.Keywords = append(h.Keywords, strings.ToUpper(t.text))
		default:
			return h, nil
		}
	}
}

// knownAttributes are those whose meaning this package knows. All are kept.
var knownAttributes = map[string]bool{
	"s7_optimized_access": true, "instructionname": true, "libversion": true, "s7_setpoint": true,
	"externalaccessible": true, "externalvisible": true, "externalwritable": true,
	"setpoint": true, "uservisible": true, "userreadonly": true, "userdeletable": true, "hmireadonly": true, "codereadonly": true, // of XML files
	"offset": true, "paddedsize": true, "version": true,
	"published": true, // of named value types
}

// attributes reads a list in braces.
func (r *reader) attributes() (out []Attribute, err error) {
	if err := r.expect("{"); err != nil {
		return nil, err
	}
	for !r.accept("}") {
		if err := r.part(); err != nil {
			return nil, err
		}
		var a Attribute
		if a.Name, err = r.name(); err != nil {
			return nil, err
		}
		pos := r.pos
		if err := r.expect(":="); err != nil {
			return nil, err
		}
		if a.Value, err = r.value(";", "}"); err != nil {
			return nil, err
		}
		a.Value = unquote(a.Value)
		r.accept(";")
		if !knownAttributes[fold(a.Name)] {
			if err := r.issue(pos, ReasonAttribute, cut(a.Name)+" := "+quote(cut(a.Value))); err != nil {
				return nil, err
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// value returns the text up to one of the ends, which it leaves, without comments. No
// value goes past the end of a TYPE: the next one would be read again and again.
func (r *reader) value(ends ...string) (string, error) {
	var parts []string
	size := 0
	from, to := -1, 0
	flush := func() {
		if from >= 0 {
			parts, from = append(parts, r.src[from:to]), -1
		}
	}
	for {
		ahead := r.scanner
		t := ahead.next()
		for _, end := range ends {
			if t.is(end) {
				flush()
				if len(parts) == 0 {
					return "", r.fail(ErrSyntax, "a value expected, found %s", t.describe())
				}
				return strings.Join(parts, " "), nil
			}
		}
		if t.word("END_TYPE") {
			return "", r.fail(ErrSyntax, "%q expected, found %s", ends[0], t.describe())
		}
		r.scanner, r.pos.Line = ahead, t.line
		switch t.kind {
		case tokEOF, tokBad:
			return "", r.fail(ErrSyntax, "%q expected, found %s", ends[0], t.describe())
		case tokComment:
			flush()
			continue
		}
		if size += t.end - t.start; size > MaxText {
			return "", r.fail(ErrLimit, "a value of more than %d bytes", MaxText)
		}
		if from < 0 {
			from = t.start
		}
		to = t.end
	}
}

// sections reads the VAR sections of a block.
func (r *reader) sections() (all []Member, err error) {
	for r.peek().word("VAR") {
		r.take()
		retain := false
		if t := r.peek(); t.word("RETAIN", "NON_RETAIN") {
			r.take()
			retain = t.word("RETAIN")
		}
		ms, err := r.members("END_VAR", 1, retain)
		if err != nil {
			return nil, err
		}
		all = append(all, ms...)
		r.accept(";")
	}
	return all, r.unique(all)
}

// unique refuses two members of one name.
func (r *reader) unique(ms []Member) error {
	seen := make(map[string]bool, len(ms))
	for i := range ms {
		k := fold(ms[i].Name)
		if seen[k] {
			r.pos = ms[i].Pos
			return r.fail(ErrSyntax, "a second member %q", ms[i].Name)
		}
		seen[k] = true
	}
	return nil
}

func (r *reader) members(end string, depth int, retain bool) (ms []Member, err error) {
	if depth > MaxDepth {
		return nil, r.fail(ErrLimit, "structures deeper than %d", MaxDepth)
	}
	for !r.peek().word(end) {
		if err := r.part(); err != nil {
			return nil, err
		}
		m := Member{Retain: retain}
		if m.Name, err = r.name(); err != nil {
			return nil, err
		}
		m.Pos = r.pos
		r.at = append(r.at, m.Name)
		if r.peek().is("{") {
			if m.Attributes, err = r.attributes(); err != nil {
				return nil, err
			}
		}
		if err := r.expect(":"); err != nil {
			return nil, err
		}
		if m.Type, m.Comment, err = r.typ(depth); err != nil {
			return nil, err
		}
		if r.accept(":=") {
			if m.Start, err = r.value(";"); err != nil {
				return nil, err
			}
		}
		if err := r.expect(";"); err != nil {
			return nil, err
		}
		if c := r.commentOnLine(); c != "" {
			m.Comment = c
		}
		ms = append(ms, m)
		r.at = r.at[:len(r.at)-1]
	}
	r.take()
	return ms, r.unique(ms)
}

// The longest strings, and the length of one without a length.
const (
	maxString     = 254
	maxWString    = 16382
	defaultString = 254
)

// typ reads a type. note is the comment behind the word Struct.
func (r *reader) typ(depth int) (t Type, note string, err error) {
	if t, err = r.typeName(); err == nil && t.Kind == KindStruct {
		note = r.commentOnLine()
		t.Members, err = r.members("END_STRUCT", depth+1, false)
	}
	return t, note, err
}

// typeName reads a type up to the members of a structure.
func (r *reader) typeName() (t Type, err error) {
	if r.peek().word("ARRAY") {
		r.take()
		if t.Dimensions, err = r.dimensions(); err != nil {
			return t, err
		}
		if of := r.take(); !of.word("OF") {
			return t, r.fail(ErrSyntax, "OF expected, found %s", of.describe())
		}
		if r.peek().word("ARRAY") {
			return t, r.fail(ErrSyntax, "an array of arrays")
		}
	}
	named := r.peek().kind == tokName
	if r.peek().word("STRUCT") {
		r.take()
		t.Kind = KindStruct
		return t, nil
	}
	if t.Name, err = r.name(); err != nil {
		return t, err
	}
	t.Kind = KindMissing // unless a source has it: resolve
	if named {
		return t, nil
	}
	t.Kind = KindSystem
	if k := t.known(); k != nil {
		t.Kind, t.Name = k.kind, k.name
	}
	if t.Kind == KindElementary && (t.Name == "String" || t.Name == "WString") {
		t.Length = defaultString
		if r.accept("[") {
			text, err := r.value("]")
			if err != nil {
				return t, err
			}
			most := longest(&t)
			n, err := strconv.Atoi(text)
			switch {
			case err != nil:
				t.Length, t.LengthText = 0, text
			case n < 1 || n > most:
				return t, r.fail(ErrSyntax, "%s of length %d", t.Name, n)
			default:
				t.Length = n
			}
			r.take()
		}
	}
	return t, nil
}

// longest returns the length of the longest string of a type.
func longest(t *Type) int {
	if t.Name == "WString" {
		return maxWString
	}
	return maxString
}

func (r *reader) dimensions() (ds []Dimension, err error) {
	if err := r.expect("["); err != nil {
		return nil, err
	}
	for {
		if err := r.part(); err != nil {
			return nil, err
		}
		if len(ds) == maxDims {
			return nil, r.fail(ErrSyntax, "an array of more than %d dimensions", maxDims)
		}
		low, err := r.value("..", ",", "]")
		if err != nil {
			return nil, err
		}
		if err := r.expect(".."); err != nil {
			return nil, err
		}
		high, err := r.value(",", "]")
		if err != nil {
			return nil, err
		}
		l, errLow := strconv.ParseInt(low, 10, 32)
		h, errHigh := strconv.ParseInt(high, 10, 32)
		switch {
		case errLow != nil || errHigh != nil:
			ds = append(ds, Dimension{Text: low + ".." + high})
		default:
			ds = append(ds, Dimension{Low: int(l), High: int(h)})
		}
		if err := r.checkDimensions(ds); err != nil {
			return nil, err
		}
		if r.take().is("]") {
			return ds, nil
		}
	}
}

func (r *reader) checkDimensions(ds []Dimension) error {
	elements := int64(1)
	for _, d := range ds {
		if d.Low > d.High {
			return r.fail(ErrSyntax, "array limits %d..%d", d.Low, d.High)
		}
		if elements *= int64(d.High) - int64(d.Low) + 1; elements > MaxElements {
			return r.fail(ErrLimit, "an array of more than %d elements", MaxElements)
		}
	}
	return nil
}

// step is one part of the path of a start value: a member, or an element.
type step struct {
	name  string // "" for an element
	index []int
	at    int // the number of the element, set by Project.find
}

// start reads an assignment after BEGIN.
func (r *reader) start() (s StartValue, err error) {
	if s.Path, s.steps, s.Pos, err = r.path(); err != nil {
		return s, err
	}
	if err := r.expect(":="); err != nil {
		return s, err
	}
	if s.Text, err = r.value(";"); err != nil {
		return s, err
	}
	return s, r.expect(";")
}

// path reads what leads to a variable, and returns it as it is written elsewhere.
func (r *reader) path() (string, []step, Position, error) {
	var path []byte
	var steps []step
	var pos Position
	for {
		if err := r.part(); err != nil {
			return "", nil, pos, err
		}
		if r.accept("[") {
			index, err := r.index()
			if err != nil {
				return "", nil, pos, err
			}
			steps = append(steps, step{index: index})
			path = appendIndex(path, index)
		} else {
			name, err := r.name()
			if err != nil {
				return "", nil, pos, err
			}
			steps = append(steps, step{name: name})
			path = appendName(path, name)
		}
		if len(steps) == 1 {
			pos = r.pos
		}
		if len(steps) > 3*MaxDepth || len(path) > MaxText {
			return "", nil, pos, r.fail(ErrLimit, "a path of %d parts", len(steps))
		}
		switch {
		case r.accept("."):
			if r.peek().is("[") {
				return "", nil, pos, r.fail(ErrSyntax, "an index after a point")
			}
		case !r.peek().is("["):
			return string(path), steps, pos, nil
		}
	}
}

// index reads the numbers after a bracket.
func (r *reader) index() (index []int, err error) {
	for {
		text, err := r.value(",", "]")
		if err != nil {
			return nil, err
		}
		i, err := strconv.ParseInt(text, 10, 32)
		if err != nil || len(index) == maxDims {
			return nil, r.fail(ErrSyntax, "index %q", cut(text))
		}
		index = append(index, int(i))
		if r.take().is("]") {
			return index, nil
		}
	}
}

// appendName adds a member to a path, in quotation marks when it needs them.
func appendName(path []byte, name string) []byte {
	if len(path) > 0 {
		path = append(path, '.')
	}
	other := func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	if first, _ := utf8.DecodeRuneInString(name); strings.IndexFunc(name, other) < 0 && !unicode.IsDigit(first) {
		return append(path, name...)
	}
	return append(append(append(path, '"'), name...), '"')
}

func appendIndex(path []byte, index []int) []byte {
	for i, n := range index {
		path = append(path, "[,"[min(i, 1)])
		path = strconv.AppendInt(path, int64(n), 10)
	}
	return append(path, ']')
}

// commentOnLine takes the comment behind the last token, on its line.
func (r *reader) commentOnLine() string {
	ahead := r.scanner
	if t := ahead.next(); t.kind == tokComment && t.line == r.line {
		r.scanner = ahead
		return t.text
	}
	return ""
}

// fold makes names equal that TIA Portal takes for equal.
func fold(name string) string { return strings.ToLower(name) }

// cut shortens a text for an error or an issue.
func cut(s string) string {
	if len(s) > 80 {
		return strings.ToValidUTF8(s[:80], "") + "..."
	}
	return s
}

func quote(s string) string { return "'" + s + "'" }

// unquote returns the text of a string literal, and any other text as it is.
func unquote(s string) string {
	if len(s) < 2 || s[0] != '\'' || stringLength(s) != len(s) {
		return s
	}
	return strings.NewReplacer("$$", "$", "$'", "'").Replace(s[1 : len(s)-1])
}

func attribute(as []Attribute, name string) (string, bool) {
	for _, a := range as {
		if strings.EqualFold(a.Name, name) {
			return a.Value, true
		}
	}
	return "", false
}
