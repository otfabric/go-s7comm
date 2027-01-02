// SPDX-License-Identifier: MIT

package project

import (
	"strconv"
	"strings"
)

// leftOut is something that a source has and the model has not. When it has the name or the
// number of something in the model, the sources contradict each other, and which of them is
// right is not known. The left out one can be a block of a safety program.
type leftOut struct {
	pos    Position
	kind   string // such as SW.Blocks.InstanceDB, or FUNCTION_BLOCK
	name   string // "" when the source does not say, or says two
	number int    // as a data block: 0 when it has none, and anyNumber when that is not understood
	isType bool
}

const anyNumber = -1

// codeBlocks have numbers of their own: a function block and a data block can have the same
// one. Whatever else has a number can be a data block.
var codeBlocks = map[string]bool{"SW.Blocks.FB": true, "SW.Blocks.FC": true, "SW.Blocks.OB": true}

// noBlock reports whether an object is neither a block nor a type, by its kind. Tables to
// watch values and screens of a panel often have the name of the data block that they show.
// Every other kind, and one that nobody knows, can contradict a data block.
func noBlock(kind string) bool {
	return strings.HasPrefix(kind, "SW.WatchAndForceTables.") || strings.HasPrefix(kind, "Hmi.")
}

// sameName is a name for a comparison. Who formats an XML file can put blanks around it.
func sameName(name string) string { return fold(strings.TrimSpace(name)) }

// contradictions reports, for each block and type of the model, one thing that was left out
// and can be the same. A data block and a type can have one name.
func (r *reader) contradictions() error {
	blocks, types, numbers := map[string]leftOut{}, map[string]leftOut{}, map[int]leftOut{}
	for _, l := range r.left {
		if l.isType {
			types[sameName(l.name)] = l
			continue
		}
		blocks[sameName(l.name)], numbers[l.number] = l, l
	}
	named := func(among map[string]leftOut, name string) error {
		r.in = name
		if l, ok := among[sameName(name)]; ok {
			return r.issueAt(l.pos, "", ReasonLeftOut, l.kind+" with this name")
		}
		if l, ok := among[""]; ok {
			return r.issueAt(l.pos, "", ReasonLeftOut, l.kind+" without one name, which can be this one")
		}
		return nil
	}
	for i := range r.p.Types {
		if err := named(types, r.p.Types[i].Name); err != nil {
			return err
		}
	}
	for i := range r.p.NamedTypes {
		if err := named(types, r.p.NamedTypes[i].Name); err != nil {
			return err
		}
	}
	for i := range r.p.Blocks {
		b := &r.p.Blocks[i]
		if err := named(blocks, b.Name); err != nil {
			return err
		}
		if b.Number == 0 {
			continue
		}
		l, ok := numbers[b.Number]
		if !ok {
			l, ok = numbers[anyNumber]
		}
		if ok {
			if err := r.issueAt(l.pos, "", ReasonNumber, strconv.Itoa(b.Number)+", and "+l.kind+" "+strconv.Quote(cut(l.name))+" can have it too"); err != nil {
				return err
			}
		}
	}
	return nil
}
