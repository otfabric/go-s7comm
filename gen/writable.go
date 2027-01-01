// SPDX-License-Identifier: MIT

package gen

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/project"
)

// ErrNotWritable: a value in Options.Writable cannot be written, or a data block has
// no place for a marker. The text says why.
var ErrNotWritable = errors.New("gen: not writable")

// MarkerName is the name of the member that a data block with writable values ends
// with. Its type is Array[0..4] of DWord.
const MarkerName = marker.Name

// Marker returns the start values for the member LayoutMarker of a data block. A
// person enters them in TIA Portal, and again after each change of the data block:
// they stand for its layout, with the member itself, and for every restriction of who
// may write to it. They stop a program that was built before only when they are in the
// controller, and a download can keep the ones from before: read them back, see
// typed.Block.CheckMarker. They do not stand for the start values of the data
// block. Take them from the same export that the code is made from: a source file does
// not have all restrictions.
//
// The error matches ErrNotWritable when the layout is not a verified one with a
// number, or when the data block does not end with such a member.
func Marker(p *project.Project, m *project.Manifest, block string) ([marker.Words]uint32, error) {
	l, err := p.Layout(block, m)
	if err != nil {
		return [marker.Words]uint32{}, err
	}
	why := unverified(l)
	if why == "" {
		why = unmarked(p.Block(block), l)
	}
	if why != "" {
		return [marker.Words]uint32{}, fmt.Errorf("%w: %s: %s", ErrNotWritable, quoted(l.Block), why)
	}
	return marker.Of(l.Digest, newPolicy(p).of(p.Block(block))), nil
}

func unverified(l *project.Layout) string {
	switch {
	case l.State == project.StateComputed:
		return "its offsets are computed and nothing has confirmed them: a manifest can give them"
	case l.State != project.StateVerified:
		return "it has no offsets"
	case l.Number == 0:
		return "it has no number"
	}
	return ""
}

// unmarked says why a data block does not end with a member for the marker.
func unmarked(b *project.DataBlock, l *project.Layout) string {
	if n := len(b.Members); n < 2 || b.Members[n-1].Name != marker.Name || b.Members[n-1].Type.Of != "" || plctype.Text(b.Members[n-1].Type) != marker.Type {
		return fmt.Sprintf("its last member is not %s : %s", marker.Name, marker.Type)
	}
	if l.Size >= project.MaxBlockBytes {
		return "it is too long: no controller can tell its length"
	}
	return ""
}

// target is a value that will be written.
type target struct {
	name string // in the PLC, with the data block
	id   string // the Go name, without that of the data block
	typ  plctype.Elementary
	at   project.Offset
	path []string // for the code
}

// writables finds the values of Options.Writable. The error has every one that cannot
// be written, each with the reason.
func (g *generator) writables(names []string, blocks []*block) error {
	var errs []error
	refused := map[*block]bool{} // each is named once, and not for each of its values
	for _, name := range names {
		b, steps, why := g.find(name, blocks)
		if why == "" && !b.asked {
			b.asked = true
			if why := g.refuses(b); why != "" {
				refused[b] = true
				errs = append(errs, fmt.Errorf("%w: the data block %s: %s", ErrNotWritable, quoted(b.decl.Name), why))
			}
		}
		if refused[b] {
			continue
		}
		var t target
		if why == "" {
			t, why = g.follow(b, steps)
		}
		if why == "" && slices.ContainsFunc(b.writable, func(o target) bool { return o.name == t.name }) {
			why = "it is there twice"
		}
		if why != "" {
			errs = append(errs, fmt.Errorf("%w: %s: %s", ErrNotWritable, quoted(name), why))
			continue
		}
		b.writable = append(b.writable, t)
	}
	for _, b := range blocks {
		errs = append(errs, b.confirm())
		slices.SortFunc(b.writable, func(a, b target) int { return cmp.Compare(a.at, b.at) })
	}
	return errors.Join(errs...)
}

// confirm compares the places of the values to write, which were put together from parts,
// with the layout: that has to have each as a whole.
func (b *block) confirm() error {
	if len(b.writable) == 0 {
		return nil
	}
	missing := map[project.Offset]string{}
	for _, t := range b.writable {
		missing[t.at] = strings.TrimPrefix(t.name, pathName(b.decl.Name)+".")
	}
	for v, path := range b.layout.Values() {
		if name, ok := missing[v.Offset]; ok && name == path() {
			delete(missing, v.Offset)
		}
	}
	var errs []error
	for _, at := range slices.Sorted(maps.Keys(missing)) {
		errs = append(errs, fmt.Errorf("%w: %s.%s: the layout does not have it at %s", ErrNotWritable, pathName(b.decl.Name), missing[at], at))
	}
	return errors.Join(errs...)
}

// find returns the data block of a value, and the way to the value in it.
func (g *generator) find(name string, blocks []*block) (*block, []step, string) {
	steps, ok := split(name)
	if !ok || steps[0].name == nil {
		return nil, nil, "this is not the name of a value, such as Motor.Axis[1].Position"
	}
	decl := g.p.Block(*steps[0].name)
	if decl == nil {
		if g.p.Tag(*steps[0].name) != nil {
			return nil, nil, "a PLC tag: only values of data blocks can be written"
		}
		return nil, nil, "the project has no such data block"
	}
	i := slices.IndexFunc(blocks, func(b *block) bool { return b.decl == decl })
	if i < 0 {
		return nil, nil, "its data block is not among Options.Names"
	}
	return blocks[i], steps[1:], ""
}

// refuses says why nothing in a data block can be written.
func (g *generator) refuses(b *block) string {
	why := unverified(b.layout)
	if why == "" {
		why = restricted(b.decl.Attributes, b.decl.Keywords)
	}
	if why == "" {
		why = unclassified(b.decl.Attributes)
	}
	if why == "" {
		why = g.unexplained(b.decl)
	}
	if why == "" {
		why = unmarked(b.decl, b.layout)
	}
	if why == "" {
		why = g.stale(b)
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
		if free, ok := restrictions[fold(a.Name)]; ok && fold(a.Value) != free {
			return "it has " + quoted(a.Name) + " := " + quoted(a.Value)
		}
	}
	for _, k := range keywords {
		if restricting[k] {
			return "it is " + k
		}
	}
	return ""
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
			return "it has " + language + " := " + quoted(a.Value) + ", and only DB is known to be no part of a safety program"
		}
	}
	if !found {
		return "nothing says that it is no part of a safety program: a source file cannot, and an export in XML has " + language
	}
	return ""
}

// unexplained returns what the project did not understand of a data block and of the
// types in it. It may be a restriction.
//
// A data block and a type can have the same name. So a type that was visited is known
// by itself and not by its name. An issue has only a name: one of a type with the name
// of the data block, or the other way round, counts for both.
func (g *generator) unexplained(b *project.DataBlock) string {
	in, visited := map[string]bool{fold(b.Name): true}, map[*project.UserType]bool{}
	var add func(ms []project.Member)
	add = func(ms []project.Member) {
		for i := range ms {
			t := &ms[i].Type
			if t.Of != "" {
				in[fold(t.Name)] = true
			}
			if t.Kind != project.KindUser {
				add(t.Members)
				continue
			}
			if u := g.p.Type(t.Name); !visited[u] {
				visited[u] = true
				in[fold(u.Name)] = true
				add(u.Members)
			}
		}
	}
	add(b.Members)
	if b.Of != nil {
		add([]project.Member{{Type: *b.Of}})
	}
	for _, i := range g.p.Issues {
		if in[fold(i.In)] || ofFile(i) {
			return "the project has something in it that is not understood: " + quoted(i.String())
		}
	}
	return ""
}

// ofFile says that an issue is about a whole file, and so about everything in it.
// What was left out has no name either, but it is a thing of its own.
func ofFile(i project.Issue) bool { return i.In == "" && i.Reason == project.ReasonAttribute }

// stale compares the start values of the marker with the layout.
func (g *generator) stale(b *block) string {
	want, i, same := marker.Of(b.layout.Digest, g.policy.of(b.decl)), 0, true
	for v := range b.layout.Values() {
		if v.Member != &b.decl.Members[len(b.decl.Members)-1] {
			continue
		}
		got, ok := doubleWord(v.Start)
		same = same && ok && got == want[i]
		i++
	}
	if same {
		return ""
	}
	var words []string
	for _, w := range want {
		words = append(words, fmt.Sprintf("16#%08X", w))
	}
	return fmt.Sprintf("its %s is not the one of this layout with its restrictions. Its start values have to be %s", marker.Name, strings.Join(words, ", "))
}

// doubleWord reads a start value such as 16#53374D01.
func doubleWord(s string) (uint32, bool) {
	s = strings.ToUpper(strings.ReplaceAll(s, "_", ""))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "DWORD#"), "DW#")
	base := 10
	if hex, ok := strings.CutPrefix(s, "16#"); ok {
		s, base = hex, 16
	}
	n, err := strconv.ParseUint(s, base, 32)
	return uint32(n), err == nil
}

// follow goes from a data block to one value in it. Each member on the way, and each
// type, can restrict it.
func (g *generator) follow(b *block, steps []step) (target, string) {
	typ := b.typ
	t := target{name: pathName(b.decl.Name)}
	id := key("", b.decl.Name)
	last := &b.decl.Members[len(b.decl.Members)-1]
	index := 0 // how many dimensions of typ have an index
	for _, s := range steps {
		if s.name == nil {
			if index == len(typ.Dimensions) {
				return t, "an index for what is no array"
			}
			d := typ.Dimensions[index]
			if s.index < d.Low || s.index > d.High {
				return t, fmt.Sprintf("%d is not in %d..%d", s.index, d.Low, d.High)
			}
			t.at += g.measures.steps[typ][index] * project.Offset(s.index-d.Low)
			t.name += string("[,"[min(index, 1)]) + strconv.Itoa(s.index)
			t.id += strings.Replace("_"+strconv.Itoa(s.index), "-", "Minus", 1)
			t.path = append(t.path, strconv.Itoa(s.index))
			if index++; index == len(typ.Dimensions) {
				t.name += "]"
			}
			continue
		}
		if index < len(typ.Dimensions) {
			return t, "a member of an array, without the index of the element"
		}
		ms := membersOf(g.p, typ)
		i := slices.IndexFunc(ms, func(m project.Member) bool { return fold(m.Name) == fold(*s.name) })
		if i < 0 {
			return t, "there is no member " + quoted(*s.name)
		}
		m := &ms[i]
		if m == last {
			return t, "it is the marker"
		}
		if typ.Kind == project.KindUser {
			id = key("", typ.Name)
		}
		id = key(id, m.Name)
		t.at += g.measures.members[m]
		t.name += "." + pathName(m.Name)
		t.id += g.name(m.Name, id)
		t.path = append(t.path, strconv.Quote(m.Name))
		if why := restricted(m.Attributes, nil); why != "" {
			return t, t.name + ": " + why
		}
		if typ, index = &m.Type, 0; typ.Kind == project.KindUser {
			u := g.p.Type(typ.Name)
			if why := restricted(u.Attributes, u.Keywords); why != "" {
				return t, "its type " + quoted(u.Name) + ": " + why
			}
		}
	}
	e, ok := plctype.Lookup(*typ)
	switch {
	case len(steps) == 0:
		return t, "a whole data block"
	case index < len(typ.Dimensions):
		return t, "an array: only one value can be written"
	case typ.Kind != project.KindElementary:
		return t, "a structure: only one value can be written"
	case !ok || !e.Writable():
		return t, "values of type " + quoted(plctype.Text(project.Type{Kind: typ.Kind, Name: typ.Name, Length: typ.Length})) + " are not written"
	}
	t.typ = e
	return t, ""
}

// writes writes the names for the values of a data block that can be written. v is the
// name of the data block in Go.
func (g *generator) writes(b *block, v string) error {
	if len(b.writable) == 0 {
		return nil
	}
	fmt.Fprintf(&g.values, "\n// These values of %s can be written, when the data block in the controller carries\n"+
		"// the %s of this layout and the program authorizes each write. That does not\n"+
		"// say that a write is safe: the interlocks are in the program of the PLC.\nvar (\n", v, marker.Name)
	for _, t := range b.writable {
		name := v + t.id + "Writable"
		if err := g.scope.add(name, t.name+", to write"); err != nil {
			return err
		}
		source := fmt.Sprintf("%s = typed.WritableMember[%s](%s, %q, %s)\n", name, g.uses(t.typ.Go), v, t.at, strings.Join(t.path, ", "))
		g.out.Values = append(g.out.Values, Value{Name: t.name, Go: name, State: b.layout.State, Writable: true})
		g.values.WriteString(source)
		if err := g.take(len(source)); err != nil {
			return err
		}
	}
	g.values.WriteString(")\n")
	return nil
}

// step is a part of a name: a member, or the index of an array.
type step struct {
	name  *string
	index int
}

// split takes a name such as Motor."a.b"[1,2].x apart.
func split(s string) (steps []step, ok bool) {
	for first := true; s != ""; first = false {
		if rest, isIndex := strings.CutPrefix(s, "["); isIndex {
			list, after, closed := strings.Cut(rest, "]")
			if first || !closed {
				return nil, false
			}
			for text := range strings.SplitSeq(list, ",") {
				n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 32)
				if err != nil {
					return nil, false
				}
				steps = append(steps, step{index: int(n)})
			}
			s = after
			continue
		}
		if !first {
			rest, isMember := strings.CutPrefix(s, ".")
			if !isMember {
				return nil, false
			}
			s = rest
		}
		var name string
		if quotedName, isQuoted := strings.CutPrefix(s, `"`); isQuoted {
			var closed bool
			if name, s, closed = strings.Cut(quotedName, `"`); !closed {
				return nil, false
			}
		} else {
			end := strings.IndexAny(s, `.["`)
			if end < 0 {
				end = len(s)
			}
			name, s = s[:end], s[end:]
		}
		if name == "" {
			return nil, false
		}
		steps = append(steps, step{name: &name})
	}
	return steps, len(steps) > 0
}

// pathName writes a name as the paths of package project have it.
func pathName(name string) string {
	other := func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	if first, _ := utf8.DecodeRuneInString(name); strings.IndexFunc(name, other) < 0 && !unicode.IsDigit(first) {
		return name
	}
	return `"` + name + `"`
}
