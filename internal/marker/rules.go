// SPDX-License-Identifier: MIT

package marker

import (
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/project"
)

// The rules of ADR 0004 for what may be written. They return why not, or "". Packages gen
// and permit both ask them, and neither has one of its own that could differ.

// Refuses says why nothing in a data block may be written, as far as that does not depend
// on offsets or a marker.
func Refuses(p *project.Project, b *project.DataBlock) string {
	why := restricted(b.Attributes, b.Keywords)
	if why == "" {
		why = unclassified(b.Attributes)
	}
	if why == "" {
		why = Unexplained(p, b)
	}
	return why
}

// restrictions are the attributes that keep others from a value, or the program of the
// PLC from having it changed, with the value that does not.
var restrictions = map[string]string{
	"externalaccessible": "true", "externalvisible": "true", "externalwritable": "true",
	"userreadonly": "false", "hmireadonly": "false", "codereadonly": "false",
	"iswriteprotectedinas": "false", "isonlystoredinloadmemory": "false", "isknowhowprotected": "false",
}

// restricting are the keywords of a source file that do the same.
var restricting = map[string]bool{"READ_ONLY": true, "UNLINKED": true, "KNOW_HOW_PROTECT": true}

// language is the attribute that says whether a data block is one of a safety program.
const language = "ProgrammingLanguage"

// restricted says which attribute or keyword restricts a member, a type or a block.
func restricted(as []project.Attribute, keywords []string) string {
	for _, a := range as {
		if free, ok := restrictions[Fold(a.Name)]; ok && Fold(a.Value) != free {
			return "it has " + Quoted(a.Name) + " := " + Quoted(a.Value)
		}
	}
	for _, k := range keywords {
		if restricting[k] {
			return "it is " + k
		}
	}
	return ""
}

// Free reports whether a list of attributes has no restriction of this name. TIA Portal
// does not write one that is as it is by default, and that is free.
func Free(as []project.Attribute, name string) bool {
	return !slices.ContainsFunc(as, func(a project.Attribute) bool {
		return Fold(a.Name) == Fold(name) && Fold(a.Value) != restrictions[Fold(name)]
	})
}

// unclassified says why a data block may belong to a safety program. An export in XML
// has its language, which begins with F_ for a block of such a program (TIA Portal
// Openness, "Exporting failsafe blocks"). A source file has none. That is no permission:
// only DB, in words, is.
func unclassified(as []project.Attribute) string {
	found := false
	for _, a := range as {
		if a.Name != language {
			continue
		}
		if found = true; a.Value != "DB" {
			return "it has " + language + " := " + Quoted(a.Value) + ", and only DB is known to be no part of a safety program"
		}
	}
	if !found {
		return "nothing says that it is no part of a safety program: a source file cannot, and an export in XML has " + language
	}
	return ""
}

// Unexplained returns what the project did not understand of a data block and of the
// types in it. It may be a restriction.
//
// A data block and a type can have the same name. So a type that was visited is known
// by itself and not by its name. An issue has only a name: one of a type with the name
// of the data block, or the other way round, counts for both.
func Unexplained(p *project.Project, b *project.DataBlock) string {
	in := map[string]bool{Fold(b.Name): true}
	for name := range typesIn(p, b) {
		in[Fold(name)] = true
	}
	for _, i := range p.Issues {
		if in[Fold(i.In)] || ofFile(i) {
			return "the project has something in it that is not understood: " + Quoted(i.String())
		}
	}
	return ""
}

// Namespaced says why the names of a data block in a controller are not known: it has a
// namespace, or a type in it has one. Nobody has shown what a controller makes of that.
func Namespaced(p *project.Project, b *project.DataBlock) string {
	if namespaced(b.Attributes) {
		return "it has a Namespace, and its name in a controller is not known then"
	}
	for _, name := range slices.Sorted(maps.Keys(typesIn(p, b))) {
		if u := p.Type(name); u != nil && namespaced(u.Attributes) {
			return "its type " + Quoted(u.Name) + " has a Namespace, and its name in a controller is not known then"
		}
	}
	return ""
}

func namespaced(as []project.Attribute) bool {
	return slices.ContainsFunc(as, func(a project.Attribute) bool { return Fold(a.Name) == "namespace" }) // package project leaves out an empty one
}

// typesIn returns the names of the PLC data types and named value types in a data block.
func typesIn(p *project.Project, b *project.DataBlock) map[string]bool {
	in, visited := map[string]bool{}, map[*project.UserType]bool{}
	var add func(ms []project.Member)
	add = func(ms []project.Member) {
		for i := range ms {
			t := &ms[i].Type
			if t.Of != "" {
				in[t.Name] = true
			}
			if t.Kind != project.KindUser {
				add(t.Members)
				continue
			}
			if u := p.Type(t.Name); !visited[u] {
				visited[u] = true
				in[u.Name] = true
				add(u.Members)
			}
		}
	}
	add(b.Members)
	if b.Of != nil {
		add([]project.Member{{Type: *b.Of}})
	}
	return in
}

// ofFile says that an issue is about a whole file, and so about everything in it.
// What was left out has no name either, but it is a thing of its own.
func ofFile(i project.Issue) bool { return i.In == "" && i.Reason == project.ReasonAttribute }

// NoBlock is the reason of Find for a name that no data block and no PLC tag has.
const NoBlock = "the project has no such data block"

// Find returns the data block of a value with a full name, and the steps from there.
func Find(p *project.Project, name string) (*project.DataBlock, []Step, string) {
	steps, ok := Split(name)
	if !ok || steps[0].Name == nil {
		return nil, nil, "this is not the name of a value, such as Motor.Axis[1].Position"
	}
	b := p.Block(*steps[0].Name)
	if b == nil {
		if p.Tag(*steps[0].Name) != nil {
			return nil, nil, "a PLC tag: only values of data blocks can be written"
		}
		return nil, nil, NoBlock
	}
	return b, steps[1:], ""
}

// Way is the way from a data block to one value.
type Way struct {
	Name  string // of the value, in the one normal form, with the data block
	Parts []Part
	Type  plctype.Elementary
	typ   *project.Type
}

// Part is a member on a way, or one index of an array.
type Part struct {
	In        *project.Type   // what has it: a structure or an array
	Member    *project.Member // nil for an index
	Index     int
	Dimension int // the number of it in In.Dimensions
}

// Text is the type of the value as TIA Portal shows it.
func (w Way) Text() string {
	return plctype.Text(project.Type{Kind: w.typ.Kind, Name: w.typ.Name, Length: w.typ.Length})
}

// Ways finds the ways to values. It keeps the members that it has looked at by their names,
// because a data block can have very many, and a list too. It is for one goroutine.
type Ways struct {
	p       *project.Project
	members map[*project.Member]map[string]int // of a list, by its first one and by folded name
}

// NewWays returns the ways of a project.
func NewWays(p *project.Project) *Ways {
	return &Ways{p: p, members: map[*project.Member]map[string]int{}}
}

// member returns the member with a name, or nil.
func (w *Ways) member(ms []project.Member, name string) *project.Member {
	if len(ms) == 0 {
		return nil
	}
	names, ok := w.members[&ms[0]]
	if !ok {
		names = make(map[string]int, len(ms))
		for i := range ms {
			names[Fold(ms[i].Name)] = i // project.Read takes no two of one name
		}
		w.members[&ms[0]] = names
	}
	if i, ok := names[Fold(name)]; ok {
		return &ms[i]
	}
	return nil
}

// Follow goes from a data block, which is of type typ, to one value in it. Each member on
// the way, and each type, can restrict it. Neither of the markers can be written.
func (ways *Ways) Follow(b *project.DataBlock, typ *project.Type, steps []Step) (Way, string) {
	p, w := ways.p, Way{Name: PathName(b.Name)}
	index := 0 // how many dimensions of typ have an index
	for k, s := range steps {
		if s.Name == nil {
			if index == len(typ.Dimensions) {
				return w, "an index for what is no array"
			}
			d := typ.Dimensions[index]
			if s.Index < d.Low || s.Index > d.High {
				return w, fmt.Sprintf("%d is not in %d..%d", s.Index, d.Low, d.High)
			}
			w.Name += string("[,"[min(index, 1)]) + strconv.Itoa(s.Index)
			w.Parts = append(w.Parts, Part{In: typ, Index: s.Index, Dimension: index})
			if index++; index == len(typ.Dimensions) {
				w.Name += "]"
			}
			continue
		}
		if index < len(typ.Dimensions) {
			return w, "a member of an array, without the index of the element"
		}
		m := ways.member(MembersOf(p, typ), *s.Name)
		if m == nil {
			return w, "there is no member " + Quoted(*s.Name)
		}
		if k == 0 && reserved(m.Name) {
			return w, "it is the marker"
		}
		w.Name += "." + PathName(m.Name)
		w.Parts = append(w.Parts, Part{In: typ, Member: m})
		if why := restricted(m.Attributes, nil); why != "" {
			return w, w.Name + ": " + why
		}
		if typ, index = &m.Type, 0; typ.Kind == project.KindUser {
			u := p.Type(typ.Name)
			if why := restricted(u.Attributes, u.Keywords); why != "" {
				return w, "its type " + Quoted(u.Name) + ": " + why
			}
		}
	}
	w.typ = typ
	var ok bool
	w.Type, ok = plctype.Lookup(*typ)
	switch {
	case len(steps) == 0:
		return w, "a whole data block"
	case index < len(typ.Dimensions):
		return w, "an array: only one value can be written"
	case typ.Kind != project.KindElementary:
		return w, "a structure: only one value can be written"
	case !ok || !w.Type.Writable():
		return w, "values of type " + Quoted(w.Text()) + " are not written"
	}
	return w, ""
}

// MembersOf returns the members of a structure or a PLC data type.
func MembersOf(p *project.Project, t *project.Type) []project.Member {
	if t.Kind == project.KindUser {
		if u := p.Type(t.Name); u != nil {
			return u.Members
		}
	}
	return t.Members
}
