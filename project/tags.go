// SPDX-License-Identifier: MIT

package project

import (
	"fmt"
	"strconv"
	"strings"
)

// TagTable is a PLC tag table. TIA Portal divides the tags of a controller over
// tables; the names are unique over all of them.
type TagTable struct {
	Name      string     `json:"name"`
	Tags      []Tag      `json:"tags,omitempty"`
	Constants []Constant `json:"constants,omitempty"`
	Pos       Position   `json:"pos"`
}

// Tag is a PLC tag: a name for an address outside the data blocks.
type Tag struct {
	Name    string `json:"name"`
	Type    Type   `json:"type"`
	Address string `json:"address,omitempty"` // as written, such as %MW10
	// State is StateGiven for a tag whose address was understood and fits its type,
	// and StateDeclared for another one, which the issues name.
	State      State       `json:"state"`
	At         Address     `json:"at,omitzero"` // when State is StateGiven
	Comment    string      `json:"comment,omitempty"`
	Attributes []Attribute `json:"attributes,omitempty"`
	Pos        Position    `json:"pos"`
}

// Attribute returns the value of an attribute, such as ExternalWritable.
func (t *Tag) Attribute(name string) (value string, ok bool) { return attribute(t.Attributes, name) }

// Constant is a user constant.
type Constant struct {
	Name    string   `json:"name"`
	Type    Type     `json:"type"`
	Value   string   `json:"value"` // as written
	Comment string   `json:"comment,omitempty"`
	Pos     Position `json:"pos"`
}

// Area is a memory area of a controller, by its letter in an address.
type Area string

const (
	AreaInput   Area = "I"
	AreaOutput  Area = "Q"
	AreaMemory  Area = "M"
	AreaTimer   Area = "T"
	AreaCounter Area = "C"
)

// Address is the place of a tag.
type Address struct {
	Area       Area   `json:"area"`
	Offset     Offset `json:"offset,omitempty"`     // in the area; not of a timer or counter
	Number     int    `json:"number,omitempty"`     // of a timer or counter
	Peripheral bool   `json:"peripheral,omitempty"` // with :P, past the process image
}

// parseAddress reads an address as TIA Portal writes it: %I0.1, %QB4, %MW10, %MD20,
// %IW64:P, %T5 and %C5. width is its number of bits, or 0 for a timer or counter.
func parseAddress(s string) (a Address, width Offset, err error) {
	bad := fmt.Errorf("address %q is not understood", cut(s))
	rest, ok := strings.CutPrefix(s, "%")
	if !ok || rest == "" {
		return a, 0, bad
	}
	a.Area, rest = Area(rest[:1]), rest[1:]
	switch a.Area {
	case AreaTimer, AreaCounter:
		n, ok := number(rest)
		if !ok {
			return a, 0, bad
		}
		a.Number = n
		return a, 0, nil
	case AreaInput, AreaOutput:
		rest, a.Peripheral = strings.CutSuffix(rest, ":P")
	case AreaMemory:
	default:
		return a, 0, bad
	}
	if rest != "" {
		width = map[byte]Offset{'B': 8, 'W': 16, 'D': 32}[rest[0]]
	}
	if width == 0 {
		at, err := ParseOffset(rest)
		if err != nil {
			return a, 0, bad
		}
		a.Offset = at
		return a, 1, nil
	}
	n, ok := number(rest[1:])
	if !ok {
		return a, 0, bad
	}
	a.Offset = Offset(n * 8)
	return a, width, nil
}

// number reads digits, without a sign.
func number(s string) (int, bool) {
	n, err := strconv.ParseUint(s, 10, 16)
	return int(n), err == nil
}

// tables connects the tags and constants of all tables, before the rest: array
// limits can be constants.
func (r *reader) tables() error {
	p := r.p
	p.tags, p.constants = map[string]*Tag{}, map[string]*Constant{}
	for i := range p.Tables {
		t := &p.Tables[i]
		for k := range t.Constants {
			c := &t.Constants[k]
			if before := p.Constant(c.Name); before != nil {
				r.pos = c.Pos
				return r.fail(ErrConflict, "a second constant %q, after that of %s", cut(c.Name), before.Pos)
			}
			p.constants[fold(c.Name)] = c
		}
		for k := range t.Tags {
			g := &t.Tags[k]
			if before := p.Tag(g.Name); before != nil {
				r.pos = g.Pos
				return r.fail(ErrConflict, "a second tag %q, after that of %s", cut(g.Name), before.Pos)
			}
			p.tags[fold(g.Name)] = g
		}
	}
	for i := range p.Tables {
		t := &p.Tables[i]
		r.in = t.Name
		for k := range t.Tags {
			g := &t.Tags[k]
			r.at = []string{g.Name}
			if err := r.tag(g); err != nil {
				return err
			}
		}
		for k := range t.Constants {
			c := &t.Constants[k]
			r.at = []string{c.Name}
			if err := r.typeOf(&c.Type, c.Pos); err != nil {
				return err
			}
		}
		r.at = nil
	}
	return nil
}

// tag finds the type of a tag, and reads its address.
func (r *reader) tag(g *Tag) error {
	area := Area("")
	switch fold(g.Type.Name) {
	case "timer":
		area = AreaTimer
	case "counter":
		area = AreaCounter
	}
	if area != "" && g.Type.Kind == KindSystem { // here it is a value of its own
		g.Type.Kind, g.Type.Name = KindElementary, map[Area]string{AreaTimer: "Timer", AreaCounter: "Counter"}[area]
	} else if err := r.typeOf(&g.Type, g.Pos); err != nil {
		return err
	}
	g.State = StateDeclared
	if g.Address == "" {
		return r.issue(g.Pos, ReasonAddress, "no address")
	}
	at, width, err := parseAddress(g.Address)
	if err != nil {
		return r.issue(g.Pos, ReasonAddress, err.Error())
	}
	if !fits(&g.Type, area, at, width) {
		return r.issue(g.Pos, ReasonAddress, cut(g.Address)+" is no address for a "+cut(g.Type.Name))
	}
	g.State, g.At = StateGiven, at
	return nil
}

// fits reports whether a tag of type t can have an address. area is that of a
// timer or counter. A type that is no bit, byte, word or double word has the
// address of its first bit.
func fits(t *Type, area Area, at Address, width Offset) bool {
	if width == 0 || area != "" {
		return at.Area == area
	}
	size, _, ok := elementaryBits(t)
	if ok && len(t.Dimensions) == 0 && (size == 1 || size == 8 || size == 16 || size == 32) {
		return width == size
	}
	return width == 1 && at.Offset%8 == 0
}
