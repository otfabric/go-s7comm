// SPDX-License-Identifier: MIT

package gen

import (
	"cmp"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/project"
)

// The kinds of errors of Generate, for errors.Is. It also returns those of
// project.Layout.
var (
	// ErrName: a name cannot be one of Go, two things have the same one, or nothing
	// has a name that the options give.
	ErrName = errors.New("gen: name")
	// ErrLimit: the code is larger than Options.Size.
	ErrLimit = errors.New("gen: limit reached")
)

// DefaultSize is what Options.Size is when it is 0.
const DefaultSize = 8 << 20

// maxElements is the largest array of a type without a layout that is an array in Go,
// with all the elements in it; a larger one is a slice. One with a layout is smaller.
const maxElements = project.MaxBlockBytes * 8

// Options say what Generate writes.
type Options struct {
	// Package is the name of the package; "plc" when it is empty.
	Package string
	// Names are the data blocks and PLC tags to write, with the types that they
	// need; all of the project when it is empty. Upper and lower case are the same.
	Names []string
	// Rename gives Go names to names of the PLC, for two that would be the same:
	//
	//	"Motor": "Drive"           a data block, a PLC data type or a tag
	//	"Motor.bOn": "Running"     a member of a block or type
	//	"Motor.Axis.x": "Position" a member of a structure in it
	//
	// A name with a point, a bracket or a quotation mark in it is in quotation marks:
	// Motor."a.b". An entry for which there is nothing is an error.
	Rename map[string]string
	// Writable are the values that the code can also write, each with its full name,
	// such as Motor.Speed, Motor.Limits.High or Motor.Axis[1].Position. Nothing is
	// there by itself, and there is no pattern. One that cannot be written is an
	// error with the reason, ErrNotWritable. That is every one of a source file (.db).
	// See the package documentation.
	Writable []string
	// Size is the most bytes that the code can have; DefaultSize when it is 0.
	Size int
}

// Code is what Generate wrote.
type Code struct {
	// Source is a Go file.
	Source []byte
	// Values are the names that can be read, in the order of the file.
	Values []Value
	// Omitted is what cannot be read, with the reason. The file has it as a comment.
	Omitted []Omitted
}

// Value is a typed name in the code.
type Value struct {
	Name  string // in the PLC: a block, a block and a member of it, or a tag
	Go    string
	State project.State // how its place is known: computed, verified or given
	// Writable: this name writes the value. The one that reads it is another.
	Writable bool
}

// Omitted is a data block, a tag or a member that has no typed name. Its type may be
// in the code.
type Omitted struct {
	Name string
	Why  string
}

// Generate writes the code for a project. The manifest can be nil: it gives the
// numbers of data blocks that the sources do not have, and offsets to compare with.
//
// An error means that there is no code. A data block whose offsets in the manifest
// are not the computed ones is one: it matches project.ErrConflict.
func Generate(p *project.Project, m *project.Manifest, o Options) (*Code, error) {
	if o.Package == "" {
		o.Package = "plc"
	}
	if !token.IsIdentifier(o.Package) || o.Package == "_" {
		return nil, fmt.Errorf("%w: %s is no name for a package", ErrName, quoted(o.Package))
	}
	if o.Size <= 0 {
		o.Size = DefaultSize
	}
	g := &generator{
		policy: newPolicy(p),
		ways:   marker.NewWays(p),
		p:      p, left: o.Size, done: map[*project.Member]*structure{},
		measures: measures{p: p, members: map[*project.Member]project.Offset{}, steps: map[*project.Type][]project.Offset{}},
		scope:    scope{"the package", map[string]string{}},
	}
	if err := g.renames(o.Rename); err != nil {
		return nil, err
	}
	blocks, tags, err := g.choose(o.Names)
	if err != nil {
		return nil, err
	}
	if err := g.place(blocks, m); err != nil {
		return nil, err
	}
	if err := g.writables(o.Writable, blocks); err != nil {
		return nil, err
	}
	for _, b := range blocks {
		if err := g.block(b); err != nil {
			return nil, err
		}
	}
	for _, t := range tags {
		if err := g.tag(t); err != nil {
			return nil, err
		}
	}
	for name := range g.rename {
		if !g.used[name] {
			return nil, fmt.Errorf("%w: nothing to rename is called %s", ErrName, quoted(name))
		}
	}
	return g.source(o, m)
}

// place gives the data blocks their layouts. All are measured before the first is written:
// a type that a block without a layout has can have its offsets from another block.
func (g *generator) place(blocks []*block, m *project.Manifest) error {
	if len(blocks) == 0 {
		return nil // no names stand for all blocks
	}
	names := make([]string, len(blocks))
	for i, b := range blocks {
		names[i] = b.decl.Name
	}
	i := 0
	for l, err := range g.p.Layouts(m, names...) {
		if err == nil {
			err = g.measure(blocks[i], l)
		}
		if err != nil {
			return err
		}
		i++
	}
	return nil
}

func (g *generator) measure(b *block, l *project.Layout) error {
	b.layout, b.typ = l, b.decl.Of
	if b.typ == nil {
		b.typ = &project.Type{Kind: project.KindStruct, Members: b.decl.Members}
	}
	if l.State == project.StateDeclared {
		return nil
	}
	return g.measures.block(b.decl.Name, b.typ, l.Values())
}

type generator struct {
	p        *project.Project
	measures measures
	rename   map[string]string // by fold
	used     map[string]bool
	scope    scope
	policy   *policy
	ways     *marker.Ways
	left     int                            // of Options.Size
	done     map[*project.Member]*structure // by the first member
	time     bool                           // the code has a type of package time
	values   strings.Builder
	out      Code
}

type block struct {
	decl   *project.DataBlock
	layout *project.Layout
	typ    *project.Type

	writable []target
	asked    bool // whether anything in it can be written
}

// structure is a Go type.
type structure struct {
	name   string
	fields []field
	source string
	count  int    // of the values in it
	why    string // there is none
}

type field struct {
	plc, id string // the name in the PLC, and the key of it
	name    string
	typ     string
}

func (g *generator) take(n int) error {
	if g.left -= n; g.left < 0 {
		return fmt.Errorf("%w: more code than Options.Size: choose fewer names", ErrLimit)
	}
	return nil
}

func (g *generator) omit(name, why string) error {
	g.out.Omitted = append(g.out.Omitted, Omitted{name, why})
	return g.take(len(name) + len(why))
}

// choose returns the data blocks and tags, sorted by their names.
func (g *generator) choose(names []string) (blocks []*block, tags []*project.Tag, err error) {
	wanted := map[string]bool{}
	for _, name := range names {
		if g.p.Block(name) == nil && g.p.Tag(name) == nil {
			return nil, nil, fmt.Errorf("%w: the project has no data block and no tag %s", ErrName, quoted(name))
		}
		wanted[fold(name)] = true
	}
	for i := range g.p.Blocks {
		if b := &g.p.Blocks[i]; len(names) == 0 || wanted[fold(b.Name)] {
			blocks = append(blocks, &block{decl: b})
		}
	}
	for i := range g.p.Tables {
		for k := range g.p.Tables[i].Tags {
			if t := &g.p.Tables[i].Tags[k]; len(names) == 0 || wanted[fold(t.Name)] {
				tags = append(tags, t)
			}
		}
	}
	slices.SortFunc(blocks, func(a, b *block) int { return cmp.Compare(fold(a.decl.Name), fold(b.decl.Name)) })
	slices.SortFunc(tags, func(a, b *project.Tag) int { return cmp.Compare(fold(a.Name), fold(b.Name)) })
	return blocks, tags, nil
}

func (g *generator) value(name, goName, source string, state project.State) error {
	if err := g.scope.add(goName, name); err != nil {
		return err
	}
	g.out.Values = append(g.out.Values, Value{Name: name, Go: goName, State: state})
	g.values.WriteString(source)
	return g.take(len(source))
}

func (g *generator) block(b *block) error {
	name, id, l := b.decl.Name, key("", b.decl.Name), b.layout
	v := g.name(name, id)
	t, err := g.typ(b.typ, id, v+"DB", "the data block "+quoted(name))
	if err != nil {
		return err
	}
	if l.State == project.StateDeclared {
		for _, n := range l.Notes {
			where := ""
			if n.Member != "" || fold(n.In) != fold(name) {
				where = strings.TrimSpace(quoted(n.In)+" "+n.Member) + ": "
			}
			if err := g.omit(name, fmt.Sprintf("no offsets (%s): %s%s", n.Reason, where, n.Text)); err != nil {
				return err
			}
		}
		return nil
	}
	if t.why != "" {
		return g.omit(name, t.why)
	}
	if l.Number == 0 {
		return g.omit(name, "no number: the sources do not have it, or give it to several data blocks; a manifest can give it")
	}

	known := "Its offsets are computed from\n// the declaration, and nothing has confirmed them."
	if l.State == project.StateVerified {
		known = "Its offsets are verified:\n// those that the manifest gives are the computed ones."
	}
	of := ""
	if len(b.typ.Dimensions) > 0 {
		of = fmt.Sprintf("Type: %q, Step: %q,\n", plctype.Text(*b.typ), g.step(b.typ))
	}
	policy := ""
	if unmarked(b.decl, l) == "" {
		policy = fmt.Sprintf("Policy: %q,\n", g.policy.of(b.decl))
	}
	source := fmt.Sprintf("\n// %s is %s, DB%d with %d bytes. %s\nvar %s = typed.Whole[%s](typed.Block{\nName: %q, Number: %d, Size: %d, Layout: %q,\nDigest: %q,\n%s%s})\n",
		v, quoted(name), l.Number, l.Size, known, v, g.uses(t.name), name, l.Number, l.Size, l.State, l.Digest, policy, of)
	if err := g.value(name, v, source, l.State); err != nil || of != "" {
		return err
	}
	g.values.WriteString("\n// The members of " + v + ".\nvar (\n")
	for _, f := range t.fields {
		source := fmt.Sprintf("%s%s = typed.Member[%s](%s, %q)\n", v, f.name, f.typ, v, f.plc)
		if err := g.value(f.id, v+f.name, source, l.State); err != nil {
			return err
		}
	}
	g.values.WriteString(")\n")
	return g.writes(b, v)
}

func (g *generator) tag(t *project.Tag) error {
	if t.State != project.StateGiven {
		return g.omit(t.Name, "no address, or one that is not understood or does not fit its type: "+quoted(t.Address))
	}
	if t.At.Peripheral {
		return g.omit(t.Name, quoted(t.Address)+" is past the process image, and classic S7comm reads that")
	}
	e, ok := plctype.Lookup(t.Type)
	if !ok || len(t.Type.Dimensions) > 0 {
		return g.omit(t.Name, "a tag of type "+quoted(plctype.Text(t.Type))+" is not one value")
	}
	at := t.At.Offset.String()
	if t.At.Area == project.AreaTimer || t.At.Area == project.AreaCounter {
		at = strconv.Itoa(t.At.Number)
	}
	name := g.name(t.Name, key("", t.Name))
	return g.value(t.Name, name, fmt.Sprintf("\n// %s is the PLC tag %s, %s.\nvar %s = typed.Tag[%s](%q, %q, %q, %q)\n",
		name, quoted(t.Name), quoted(t.Address), name, g.uses(e.Go), t.Name, t.At.Area, at, plctype.Text(t.Type)), t.State)
}

// uses returns a type for the source of a value or a field.
func (g *generator) uses(t string) string {
	g.time = g.time || strings.Contains(t, "time.")
	return t
}

// typ returns the Go type for one of the PLC, with structure.name as code has it. id
// and name are for a structure that has no name of its own, and of says what it is.
// The error is for all of the code, and structure.why for this type alone.
func (g *generator) typ(t *project.Type, id, name, of string) (structure, error) {
	var s structure
	var err error
	switch t.Kind {
	case project.KindUser:
		id = key("", t.Name)
		s, err = g.structure(membersOf(g.p, t), id, g.name(t.Name, id), "the PLC data type "+quoted(t.Name))
	case project.KindStruct:
		s, err = g.structure(t.Members, id, name, of)
	default:
		e, ok := plctype.Lookup(*t)
		if s = (structure{name: e.Go, count: 1}); ok {
			break
		}
		if s.why = "the type " + quoted(t.Name) + " is not known"; t.Size() > 0 {
			s.why = "Siemens does not document what is where in the " + strconv.Itoa(t.Size()) + " bytes of the type " + t.Name
		}
	}
	if err != nil || s.why != "" {
		return s, err
	}
	dims := ""
	for i := range t.Dimensions {
		d := &t.Dimensions[len(t.Dimensions)-1-i] // from the inner one
		if d.Text != "" {
			s.why = "the limits [" + quoted(d.Text) + "] are not known"
			return s, nil
		}
		n := d.High - d.Low + 1
		if s.count > maxElements/n {
			dims, s.count = "[]"+dims, 1
			continue
		}
		dims, s.count = "["+strconv.Itoa(n)+"]"+dims, s.count*n
	}
	s.name = dims + s.name
	return s, nil
}

func (g *generator) structure(ms []project.Member, id, name, of string) (structure, error) {
	if len(ms) == 0 {
		return structure{why: "a structure without members"}, nil
	}
	if s, ok := g.done[&ms[0]]; ok {
		return *s, nil
	}
	s := &structure{name: name}
	g.done[&ms[0]] = s
	if err := g.scope.add(name, id); err != nil {
		return *s, err
	}
	fields := scope{quoted(id), map[string]string{}}
	var b strings.Builder
	fmt.Fprintf(&b, "\n// %s is %s.", name, of)
	if _, ok := g.measures.members[&ms[0]]; !ok {
		b.WriteString("\n// It has no offsets here, so nothing can read it.")
	}
	fmt.Fprintf(&b, "\ntype %s struct {\n", name)
	for i := range ms {
		m := &ms[i]
		f := field{plc: m.Name, id: key(id, m.Name)}
		f.name = g.name(m.Name, f.id)
		t, err := g.typ(&m.Type, f.id, name+f.name, "the structure "+quoted(f.id))
		if err != nil {
			return *s, err
		}
		if t.why != "" {
			if err := g.omit(f.id, t.why); err != nil {
				return *s, err
			}
			continue
		}
		if err := fields.add(f.name, f.id); err != nil {
			return *s, err
		}
		f.typ = g.uses(t.name)
		line := fmt.Sprintf("%s %s %s\n", f.name, f.typ, g.fieldTag(m))
		b.WriteString(line)
		if err := g.take(len(line)); err != nil {
			return *s, err
		}
		s.fields = append(s.fields, f)
		s.count = min(s.count+t.count, maxElements)
	}
	if b.WriteString("}\n"); len(s.fields) == 0 {
		s.why = "none of its members has a type for Go"
		return *s, nil
	}
	s.source = b.String()
	return *s, nil
}

// fieldTag returns the tag of a field: what the PLC calls it, its type there and,
// when that is known, its place.
func (g *generator) fieldTag(m *project.Member) string {
	tag := ""
	at, ok := g.measures.members[m]
	if ok {
		tag = `s7:"` + at.String() + `" `
	}
	tag += "s7type:" + strconv.Quote(plctype.Text(m.Type))
	if ok && len(m.Type.Dimensions) > 0 {
		tag += ` s7step:"` + g.step(&m.Type) + `"`
	}
	tag += " s7name:" + strconv.Quote(m.Name)
	if strings.ContainsRune(tag, '`') {
		return strconv.Quote(tag)
	}
	return "`" + tag + "`"
}

func (g *generator) step(t *project.Type) string {
	var s []string
	for _, step := range g.measures.steps[t] {
		s = append(s, step.String())
	}
	return strings.Join(s, " ")
}

func (g *generator) source(o Options, m *project.Manifest) (*Code, error) {
	var b strings.Builder
	b.WriteString("// Code generated by go-s7comm/gen from a Siemens PLC project. DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "// Package %s has data blocks, types and tags of a Siemens PLC project. Nothing in it\n// says that a controller runs that project.\n//\n// It was made from:\n//\n", o.Package)
	sources := slices.Clone(g.p.Sources)
	slices.SortFunc(sources, func(a, b project.Source) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.SHA256, b.SHA256))
	})
	for _, s := range sources {
		fmt.Fprintf(&b, "//\t%s, SHA-256 %s\n", fileName(s.Name), s.SHA256)
	}
	if m != nil {
		fmt.Fprintf(&b, "//\t%s, a manifest: %s\n", fileName(m.Name), quoted(m.Source))
	}
	fmt.Fprintf(&b, "package %s\n", o.Package)
	imports := ""
	if g.time {
		imports = "\"time\"\n\n"
	}
	if len(g.out.Values) > 0 {
		imports += "\"github.com/otfabric/go-s7comm/typed\"\n"
	}
	if imports != "" {
		b.WriteString("\nimport (\n" + imports + ")\n")
	}
	b.WriteString(g.values.String())
	for _, s := range slices.SortedFunc(maps.Values(g.done), func(a, b *structure) int { return cmp.Compare(a.name, b.name) }) {
		b.WriteString(s.source)
	}
	if len(g.out.Omitted) > 0 {
		b.WriteString("\n// What cannot be read with this code:\n//\n")
		for _, o := range g.out.Omitted {
			fmt.Fprintf(&b, "//   - %s: %s\n", quoted(o.Name), quoted(o.Why))
		}
	}
	source, err := format.Source([]byte(b.String()))
	if err != nil {
		return nil, fmt.Errorf("gen: the code is no Go: %w", err)
	}
	if len(source) > o.Size {
		return nil, g.take(g.left + 1)
	}
	g.out.Source = source
	return &g.out, nil
}
