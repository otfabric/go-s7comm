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

// policy works out what a project says about who may write.
type policy struct{ rules *marker.Policy }

func newPolicy(p *project.Project) *policy { return &policy{marker.NewPolicy(p)} }

// of returns the digest of it for a data block.
func (w *policy) of(b *project.DataBlock) string { return w.rules.Of(b) }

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
		missing[t.at] = strings.TrimPrefix(t.name, marker.PathName(b.decl.Name)+".")
	}
	for v, path := range b.layout.Values() {
		if name, ok := missing[v.Offset]; ok && name == path() {
			delete(missing, v.Offset)
		}
	}
	var errs []error
	for _, at := range slices.Sorted(maps.Keys(missing)) {
		errs = append(errs, fmt.Errorf("%w: %s.%s: the layout does not have it at %s", ErrNotWritable, marker.PathName(b.decl.Name), missing[at], at))
	}
	return errors.Join(errs...)
}

// find returns the data block of a value, and the way to the value in it.
func (g *generator) find(name string, blocks []*block) (*block, []marker.Step, string) {
	decl, steps, why := marker.Find(g.p, name)
	if why != "" {
		return nil, nil, why
	}
	i := slices.IndexFunc(blocks, func(b *block) bool { return b.decl == decl })
	if i < 0 {
		return nil, nil, "its data block is not among Options.Names"
	}
	return blocks[i], steps, ""
}

// refuses says why nothing in a data block can be written.
func (g *generator) refuses(b *block) string {
	why := unverified(b.layout)
	if why == "" {
		why = marker.Refuses(g.p, b.decl)
	}
	if why == "" {
		why = unmarked(b.decl, b.layout)
	}
	if why == "" {
		why = g.stale(b)
	}
	return why
}

// unexplained returns what the project did not understand of a data block.
func (g *generator) unexplained(b *project.DataBlock) string { return marker.Unexplained(g.p, b) }

// stale compares the start values of the marker with the layout.
func (g *generator) stale(b *block) string {
	var starts []string
	for v := range b.layout.Values() {
		if v.Member == &b.decl.Members[len(b.decl.Members)-1] {
			starts = append(starts, v.Start)
		}
	}
	want := marker.Of(b.layout.Digest, g.policy.of(b.decl))
	if marker.Entered(starts, want) {
		return ""
	}
	return fmt.Sprintf("its %s is not the one of this layout with its restrictions. Its start values have to be %s", marker.Name, marker.Text(want))
}

// follow goes from a data block to one value in it, and adds up where that lies.
func (g *generator) follow(b *block, steps []marker.Step) (target, string) {
	way, why := marker.Follow(g.p, b.decl, b.typ, steps, &b.decl.Members[len(b.decl.Members)-1])
	if why != "" {
		return target{}, why
	}
	t := target{name: way.Name, typ: way.Type}
	id := key("", b.decl.Name)
	for _, s := range way.Parts {
		if s.Member == nil {
			t.at += g.measures.steps[s.In][s.Dimension] * project.Offset(s.Index-s.In.Dimensions[s.Dimension].Low)
			t.id += strings.Replace("_"+strconv.Itoa(s.Index), "-", "Minus", 1)
			t.path = append(t.path, strconv.Itoa(s.Index))
			continue
		}
		if s.In.Kind == project.KindUser {
			id = key("", s.In.Name)
		}
		id = key(id, s.Member.Name)
		t.at += g.measures.members[s.Member]
		t.id += g.name(s.Member.Name, id)
		t.path = append(t.path, strconv.Quote(s.Member.Name))
	}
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
