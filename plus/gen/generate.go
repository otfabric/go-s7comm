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

	"github.com/otfabric/go-s7comm/plus/internal/decl"
	"github.com/otfabric/go-s7comm/project"
)

// The kinds of errors of Generate, for errors.Is.
var (
	// ErrName: a name cannot be one of Go, two things have the same one, or nothing
	// has a name that the options give.
	ErrName = errors.New("gen: name")
	// ErrLimit: the code is larger than Options.Size.
	ErrLimit = errors.New("gen: limit reached")
)

// DefaultSize is what Options.Size is when it is 0.
const DefaultSize = 8 << 20

// maxElements is how many values an array in Go has at most, with those of the structures and
// arrays that are its elements. A larger one is a slice. It is the limit of package gen of the root module.
const maxElements = project.MaxBlockBytes * 8

// Limits of package plus for one value. A test compares them with plus.Program.Variable.
const (
	maxParts  = 1 << 12 // addresses
	maxOctets = 1 << 20 // of an array with one address, and elements of it
)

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
	// Size is the most bytes that the code can have; DefaultSize when it is 0.
	Size int
}

// Code is what Generate wrote.
type Code struct {
	// Source is a Go file.
	Source []byte
	// Values are the names, in the order of the file.
	Values []Value
	// Omitted is what has no name, or cannot be read as a whole, with the reason. The
	// file has it as a comment.
	Omitted []Omitted
}

// Value is a typed name in the code.
type Value struct {
	Name string // in the PLC: a block, a block and a member of it, or a tag
	Go   string
	// Group: it is a typed.Group, which is not read as a whole. Every data block is one.
	Group bool
}

// Omitted is a data block, a tag or a member that has no typed name, or one that is a
// typed.Group and no data block.
type Omitted struct {
	Name string
	Why  string
}

// Generate writes the code for a project. An error means that there is no code.
func Generate(p *project.Project, o Options) (*Code, error) {
	if o.Package == "" {
		o.Package = "plc"
	}
	if !token.IsIdentifier(o.Package) || o.Package == "_" {
		return nil, fmt.Errorf("%w: %s is no name for a package", ErrName, quoted(o.Package))
	}
	if o.Size <= 0 {
		o.Size = DefaultSize
	}
	g := &generator{p: p, left: o.Size, done: map[*project.Member]*structure{}, scope: scope{"the package", map[string]string{}}}
	if err := g.renames(o.Rename); err != nil {
		return nil, err
	}
	blocks, tags, err := g.choose(o.Names)
	if err != nil {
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
	for _, name := range slices.Sorted(maps.Keys(g.rename)) {
		if !g.used[name] {
			return nil, fmt.Errorf("%w: nothing to rename is called %s", ErrName, quoted(name))
		}
	}
	return g.source(o)
}

type generator struct {
	p      *project.Project
	rename map[string]string // by fold
	used   map[string]bool
	scope  scope
	left   int                            // of Options.Size
	done   map[*project.Member]*structure // by the first member
	time   bool                           // the code has a type of package time
	values strings.Builder
	out    Code
}

// structure is a Go type.
type structure struct {
	name   string
	fields []field
	source string
	sliced bool   // it is or has an array that is a slice in Go
	count  int    // of the values in it
	why    string // there is none
	parts  int    // the addresses of it, or more than maxParts
	group  string // why it cannot be read as a whole, or ""
}

type field struct {
	plc, id string // the name in the PLC, and the key of it
	name    string
	typ     structure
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
func (g *generator) choose(names []string) (blocks []*project.DataBlock, tags []*project.Tag, err error) {
	wanted := map[string]bool{}
	for _, name := range names {
		if g.p.Block(name) == nil && g.p.Tag(name) == nil {
			return nil, nil, fmt.Errorf("%w: the project has no data block and no tag %s", ErrName, quoted(name))
		}
		wanted[fold(name)] = true
	}
	for i := range g.p.Blocks {
		if b := &g.p.Blocks[i]; len(names) == 0 || wanted[fold(b.Name)] {
			blocks = append(blocks, b)
		}
	}
	for i := range g.p.Tables {
		for k := range g.p.Tables[i].Tags {
			if t := &g.p.Tables[i].Tags[k]; len(names) == 0 || wanted[fold(t.Name)] {
				tags = append(tags, t)
			}
		}
	}
	slices.SortFunc(blocks, func(a, b *project.DataBlock) int { return cmp.Compare(fold(a.Name), fold(b.Name)) })
	slices.SortFunc(tags, func(a, b *project.Tag) int { return cmp.Compare(fold(a.Name), fold(b.Name)) })
	return blocks, tags, nil
}

func (g *generator) value(name, goName, source string, group bool) error {
	if err := g.scope.add(goName, name); err != nil {
		return err
	}
	g.out.Values = append(g.out.Values, Value{Name: name, Go: goName, Group: group})
	g.values.WriteString(source)
	return g.take(len(source))
}

// noName is why something without a usable name is left out.
const noName = "package plus cannot be given an empty name or one with a quotation mark in it"

func usable(name string) bool { return name != "" && !strings.Contains(name, `"`) }

func (g *generator) block(b *project.DataBlock) error {
	t := &project.Type{Kind: project.KindStruct, Members: b.Members}
	switch {
	case isProtected(b):
		return g.omit(b.Name, "know-how protection: the source can lack members")
	case !usable(b.Name):
		return g.omit(b.Name, noName)
	case b.Of != nil && (b.Of.Kind != project.KindUser || len(b.Of.Dimensions) > 0):
		return g.omit(b.Name, "a data block of a function block, of a type of the controller or of an array: nothing shows how a CPU describes it")
	case b.Of != nil:
		t = b.Of
	}
	id := key("", b.Name)
	v := g.name(b.Name, id)
	s, err := g.typ(t, id, v+"DB", "the data block "+quoted(b.Name))
	if err != nil {
		return err
	}
	if s.why != "" {
		return g.omit(b.Name, s.why)
	}
	known := ". The project does not have its number"
	if b.Number != 0 {
		known = ", DB" + strconv.Itoa(b.Number)
	}
	source := fmt.Sprintf("\n// %s is the data block %s%s.\nvar %s = typed.DataBlock[%s](%q, %d)\n", v, quoted(b.Name), known, v, s.name, b.Name, b.Number)
	if err := g.value(b.Name, v, source, true); err != nil {
		return err
	}
	g.values.WriteString("\n// The members of " + v + ".\nvar (\n")
	for _, f := range s.fields {
		call, name := "Member", key(key("", b.Name), f.plc) // f.id has the PLC data type of the block
		if f.typ.group != "" {
			call = "MemberGroup"
			why := "as a whole: " + f.typ.group
			if f.typ.sliced {
				why += fmt.Sprintf("; and the elements of an array with more than %d values have no typed name: plus.Program.Variable reads them", maxElements)
			}
			if err := g.omit(name, why); err != nil {
				return err
			}
		}
		source := fmt.Sprintf("%s%s = typed.%s[%s](%s, %q)\n", v, f.name, call, f.typ.name, v, f.plc)
		if err := g.value(name, v+f.name, source, f.typ.group != ""); err != nil {
			return err
		}
	}
	g.values.WriteString(")\n")
	return nil
}

// isProtected reports whether the export says that the block has know-how protection.
// Any value but false counts.
func isProtected(b *project.DataBlock) bool {
	return slices.Contains(b.Keywords, "KNOW_HOW_PROTECT") || slices.ContainsFunc(b.Attributes, func(a project.Attribute) bool {
		return strings.EqualFold(a.Name, "IsKnowHowProtected") && !strings.EqualFold(a.Value, "false")
	})
}

// areas has the names of package plus for those with tags that it reads.
var areas = map[project.Area]string{project.AreaInput: "inputs", project.AreaOutput: "outputs", project.AreaMemory: "bit memory"}

func (g *generator) tag(t *project.Tag) error {
	switch {
	case t.State != project.StateGiven:
		return g.omit(t.Name, "no address, or one that is not understood or does not fit its type: "+quoted(t.Address))
	case t.At.Peripheral:
		return g.omit(t.Name, quoted(t.Address)+" is past the process image, and nothing shows how a CPU lists that")
	case areas[t.At.Area] == "":
		return g.omit(t.Name, "package plus reads no timers and counters: nothing says how their values travel")
	case !usable(t.Name):
		return g.omit(t.Name, noName)
	case t.Type.Kind == project.KindStruct || t.Type.Kind == project.KindUser || len(t.Type.Dimensions) > 0:
		return g.omit(t.Name, "a tag that is a structure or an array: nothing shows how a CPU lists it")
	}
	s, _ := g.typ(&t.Type, "", "", "") // the error is for structures, and this is none
	if s.why != "" {
		return g.omit(t.Name, s.why)
	}
	id := key("", t.Name)
	v := g.name(t.Name, id)
	return g.value(t.Name, v, fmt.Sprintf("\n// %s is the PLC tag %s, %s.\nvar %s = typed.Tag[%s](%q, %q, %q)\n",
		v, quoted(t.Name), quoted(t.Address), v, g.uses(s.name), t.Name, areas[t.At.Area], declared(&t.Type)), false)
}

// uses returns a type for the source of a value or a field.
func (g *generator) uses(t string) string {
	g.time = g.time || strings.Contains(t, "time.")
	return t
}

// declared returns a type for the code, as package decl reads it.
func declared(t *project.Type) decl.Type {
	out := decl.Type{Name: t.Name, Length: t.Length}
	if t.Kind == project.KindStruct || t.Kind == project.KindUser {
		out = decl.Type{Name: decl.Struct}
	}
	for _, d := range t.Dimensions {
		out.Limits = append(out.Limits, decl.Limits{Low: d.Low, High: d.High})
	}
	return out
}

// typ returns the Go type for one of the PLC, with structure.name as code has it. id and name
// are for a structure that has no name of its own, and of says what it is. The error is for
// all of the code, and structure.why for this type alone.
func (g *generator) typ(t *project.Type, id, name, of string) (structure, error) {
	var s structure
	var err error
	var k decl.Kind
	switch t.Kind {
	case project.KindUser:
		id = key("", t.Name)
		var members []project.Member
		if u := g.p.Type(t.Name); u != nil {
			members = u.Members
		}
		s, err = g.structure(members, id, g.name(t.Name, id), "the PLC data type "+quoted(t.Name))
	case project.KindStruct:
		s, err = g.structure(t.Members, id, name, of)
	case project.KindMissing:
		s.why = "the type " + quoted(t.Name) + " is not known"
	case project.KindSystem:
		s.why = "the project does not have the members of the type " + quoted(t.Name)
	default:
		var ok bool
		k, ok = decl.Lookup(t.Name)
		s = structure{name: k.Go, count: 1, parts: k.Parts}
		switch {
		case t.Of != "":
			s.why = "nothing shows how a CPU describes the named value type " + quoted(t.Name)
		case t.LengthText != "":
			s.why = "the length [" + quoted(t.LengthText) + "] is not known"
		case !ok:
			s.why = "package plus reads no value of the type " + quoted(t.Name)
		}
	}
	if err != nil || s.why != "" {
		return s, err
	}
	for _, d := range t.Dimensions {
		if d.Text != "" {
			s.why = "the limits [" + quoted(d.Text) + "] are not known"
			return s, nil
		}
	}
	text, err := decl.Parse(declared(t).String())
	if err != nil {
		s.why = err.Error() // a project that no source has
		return s, nil
	}
	dims, oneAddress := "", len(text.Limits) == 1 && k.Size > 0
	for _, l := range slices.Backward(text.Limits) { // from the inner one
		n := l.Count()
		if s.count > maxElements/n {
			dims, s.count, s.sliced = "[]"+dims, 1, true
		} else {
			dims, s.count = "["+strconv.Itoa(n)+"]"+dims, s.count*n
		}
		if !oneAddress {
			s.parts = min(s.parts*min(n, maxParts+1), maxParts+1)
		} else if n*k.Size > maxOctets {
			s.group = fmt.Sprintf("package plus reads at most %d octets for one value", maxOctets)
		}
	}
	if s.parts > maxParts {
		s.group = cmp.Or(s.group, fmt.Sprintf("package plus reads at most %d addresses for one value", maxParts))
	}
	s.name = dims + s.name
	return s, nil
}

func (g *generator) structure(ms []project.Member, id, name, of string) (structure, error) {
	if len(ms) == 0 {
		return structure{why: "a structure without members"}, nil
	}
	if s, ok := g.done[&ms[0]]; ok {
		if s.why == "" && s.source == "" {
			return structure{why: "it is in itself"}, nil // a project that no source has
		}
		return *s, nil
	}
	s := &structure{name: name}
	g.done[&ms[0]] = s
	if err := g.scope.add(name, id); err != nil {
		return *s, err
	}
	fields := scope{quoted(id), map[string]string{}}
	var b strings.Builder
	write := func(line string) error {
		b.WriteString(line)
		return g.take(len(line))
	}
	fmt.Fprintf(&b, "\n// %s is %s.\ntype %s struct {\n", name, of, name)
	for i := range ms {
		m := &ms[i]
		f := field{plc: m.Name, id: key(id, m.Name)}
		f.name = g.name(m.Name, f.id)
		var err error
		if f.typ, err = g.typ(&m.Type, f.id, name+f.name, "the structure "+quoted(f.id)); err != nil {
			return *s, err
		}
		if !usable(m.Name) {
			f.typ.why = noName
		}
		if why := f.typ.why; why != "" {
			if err := errors.Join(g.omit(f.id, why), write("_ struct{} "+tags("s7name", m.Name, "s7omitted", why)+"\n")); err != nil {
				return *s, err
			}
			if s.group == "" {
				s.group = "it has the member " + quoted(f.id) + ": " + why
			}
			continue
		}
		if err := fields.add(f.name, f.id); err != nil {
			return *s, err
		}
		if err := write(fmt.Sprintf("%s %s %s\n", f.name, g.uses(f.typ.name), tags("s7type", declared(&m.Type).String(), "s7name", m.Name))); err != nil {
			return *s, err
		}
		s.fields = append(s.fields, f)
		s.count = min(s.count+f.typ.count, maxElements)
		s.parts = min(s.parts+f.typ.parts, maxParts+1)
		s.group = cmp.Or(s.group, f.typ.group)
		s.sliced = s.sliced || f.typ.sliced
	}
	if b.WriteString("}\n"); len(s.fields) == 0 {
		s.why = "none of its members has a type for Go"
		return *s, nil
	}
	s.source = b.String()
	return *s, nil
}

// tags returns the tag of a field, from names and values.
func tags(all ...string) string {
	var parts []string
	for kv := range slices.Chunk(all, 2) {
		parts = append(parts, kv[0]+":"+strconv.Quote(kv[1]))
	}
	tag := strings.Join(parts, " ")
	if strings.ContainsRune(tag, '`') {
		return strconv.Quote(tag)
	}
	return "`" + tag + "`"
}

func (g *generator) source(o Options) (*Code, error) {
	var b strings.Builder
	b.WriteString("// Code generated by go-s7comm/plus/gen from a Siemens PLC project. DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "// Package %s has data blocks, types and tags of a Siemens PLC project, to read them over\n"+
		"// S7commPlus. typed.Bind compares them with a CPU. That they fit does not show that the CPU\n"+
		"// runs that project.\n//\n// It was made from:\n//\n", o.Package)
	sources := slices.Clone(g.p.Sources)
	slices.SortFunc(sources, func(a, b project.Source) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.SHA256, b.SHA256))
	})
	for _, s := range sources {
		// The word before the name keeps a line from being a directive: a file can have the
		// name "+build linux".
		fmt.Fprintf(&b, "//\tfile %s, SHA-256 %s\n", quoted(s.Name), s.SHA256)
	}
	fmt.Fprintf(&b, "package %s\n", o.Package)
	imports := ""
	if g.time {
		imports = "\"time\"\n\n"
	}
	if len(g.out.Values) > 0 {
		imports += "\"github.com/otfabric/go-s7comm/plus/typed\"\n"
	}
	if imports != "" {
		b.WriteString("\nimport (\n" + imports + ")\n")
	}
	b.WriteString(g.values.String())
	for _, s := range slices.SortedFunc(maps.Values(g.done), func(a, b *structure) int { return cmp.Compare(a.name, b.name) }) {
		b.WriteString(s.source)
	}
	if len(g.out.Omitted) > 0 {
		b.WriteString("\n// What has no name, or cannot be read as a whole:\n//\n")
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
