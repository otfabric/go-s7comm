// SPDX-License-Identifier: MIT

package permit

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/project"
)

// MarkerName is the name of the member that a data block with values to write has. It is a
// direct member, anywhere in the data block, of type Array[0..4] of DWord.
const MarkerName = "BindingMarker"

// Read returns the permission to write the values with these names, each a full one such
// as Motor.Limits.High or Motor.Axis[1].Position. There is no pattern and no "all".
//
// The files are an export of TIA Portal in XML, with each listed data block and every type
// in it. Read takes no source files (.db, .udt): they do not say whether a data block is
// part of a safety program. Instance data blocks are not read either.
//
// When one of the names cannot be written, nothing is permitted. The error then has every
// reason, and matches ErrNotWritable. What is no export is an error of package project.
//
// The fingerprint stands for the list and for the names, types, restrictions and
// classification of its data blocks. When there is no other error and the fingerprint is
// not the right one, the error matches ErrFingerprint and has the right one. Write it into
// the source of the program after somebody has looked at the list and the export. A program
// that takes the fingerprint or the names from a configuration, or the fingerprint from
// this error, has given up what it is for, and Read cannot see that.
func Read(fingerprint string, names []string, export ...project.Input) (*Permit, error) {
	r, err := open(export)
	if err != nil {
		return nil, err
	}
	errs := []error{r.sources()}
	if len(names) == 0 {
		errs = append(errs, fmt.Errorf("%w: the list is empty", ErrNotWritable))
	}
	permit := &Permit{index: map[string]int{}}
	asked := map[*project.DataBlock]bool{}
	for _, name := range names {
		b, steps, why := marker.Find(r.p, name)
		if why == marker.NoBlock {
			if parts, _ := marker.Split(name); r.instances[instance(*parts[0].Name)] {
				why = anInstance
			}
		}
		var way marker.Way
		if why == "" {
			if !asked[b] {
				asked[b] = true
				words, err := r.marked(b)
				errs = append(errs, err)
				permit.blocks = append(permit.blocks, Block{p: r.p, b: b, marker: words})
			}
			way, why = r.ways.Follow(b, &project.Type{Kind: project.KindStruct, Members: b.Members}, steps)
		}
		if k, _ := key(way.Name); why == "" {
			if _, twice := permit.index[k]; twice {
				why = "it is there twice"
			}
			permit.index[k] = 0 // the number comes when they are sorted
		}
		if why != "" {
			errs = append(errs, fmt.Errorf("%w: %s: %s", ErrNotWritable, marker.Quoted(name), why))
			continue
		}
		permit.values = append(permit.values, valueOf(b, way))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	slices.SortFunc(permit.values, func(a, b Value) int { return cmp.Compare(a.name, b.name) })
	slices.SortFunc(permit.blocks, func(a, b Block) int { return cmp.Compare(a.b.Name, b.b.Name) })
	for i, v := range permit.values {
		k, _ := key(v.name)
		permit.index[k] = i
	}
	// Last, so that nobody gets a fingerprint for what is refused.
	if want := r.fingerprint(permit); fingerprint != want {
		has := "no fingerprint"
		if fingerprint != "" {
			has = "the fingerprint " + marker.Quoted(fingerprint)
		}
		return nil, fmt.Errorf("%w: the program has %s, and this list with this export has %s: look at what changed before it goes into the source of the program", ErrFingerprint, has, want)
	}
	return permit, nil
}

// Marker returns the start values for the member BindingMarker of a data block, whose name
// is as Block.Name has it. A person enters them in TIA Portal, and again after each change
// of a name, a type, an order, a limit, a length or a restriction in the data block or in
// a type of it. They do not stand for start values and comments.
//
// The member has to be there, because it is part of what the values stand for. A data block
// that Read refuses for another reason than these values gets none: the error matches
// ErrNotWritable.
//
// The values stop an older program only when they are in the controller, and a download can
// keep those from before: see the documentation of the package.
func Marker(block string, export ...project.Input) ([5]uint32, error) {
	r, err := open(export)
	if err != nil {
		return [5]uint32{}, err
	}
	b := r.p.Block(block)
	if b == nil {
		if r.instances[instance(block)] {
			return [5]uint32{}, fmt.Errorf("%w: the data block %s: %s", ErrNotWritable, marker.Quoted(block), anInstance)
		}
		return [5]uint32{}, fmt.Errorf("%w: the project has no data block %s", ErrNotWritable, marker.Quoted(block))
	}
	words, _, why := r.marker(b)
	if why != "" {
		err = refused(b, why)
	}
	if err := errors.Join(r.sources(), err); err != nil {
		return [5]uint32{}, err
	}
	return words, nil
}

// reader has an export, with the digests of its data blocks.
type reader struct {
	p         *project.Project
	names     *marker.Names
	policy    *marker.Policy
	ways      *marker.Ways
	instances map[string]bool // the instance data blocks that were left out, by instance
}

func open(export []project.Input) (*reader, error) {
	p, err := project.Read(export...)
	if err != nil {
		return nil, fmt.Errorf("permit: %w", err)
	}
	r := &reader{p: p, names: marker.NewNames(p), policy: marker.NewPolicy(p), ways: marker.NewWays(p), instances: map[string]bool{}}
	for _, i := range p.Issues {
		if i.In == "" && i.Reason == project.ReasonLeftOut {
			r.instances[marker.Fold(i.Text)] = true
		}
	}
	return r, nil
}

// sources refuses what is no export in XML. A data block of a source file has no word about
// safety, and would be refused for that. This is for types too: one rule for all files is
// easier to keep than one for some.
func (r *reader) sources() error {
	var errs []error
	for _, s := range r.p.Sources {
		if s.Format != project.FormatXML {
			errs = append(errs, fmt.Errorf("%w: %s is a source file, and only an export in XML says all that is needed", ErrNotWritable, marker.Quoted(s.Name)))
		}
	}
	return errors.Join(errs...)
}

const anInstance = "it is an instance data block. Only values of global data blocks can be written"

// instance returns how an instance data block is among the issues of package project, which
// leaves those out. A name that was too long for that is not found.
func instance(name string) string {
	return marker.Fold("SW.Blocks.InstanceDB " + strconv.Quote(name))
}

func refused(b *project.DataBlock, why string) error {
	return fmt.Errorf("%w: the data block %s: %s", ErrNotWritable, marker.Quoted(b.Name), why)
}

// marker returns what the marker of a data block has to be, and the member for it. why says
// that nothing in the data block can be written, whatever the marker is.
func (r *reader) marker(b *project.DataBlock) (words [marker.Words]uint32, m *project.Member, why string) {
	m = marker.FindBinding(b)
	switch {
	case b.Number == 0:
		why = "it has no number"
	case b.Access != project.AccessOptimized && b.Access != project.AccessStandard:
		why = "the export does not say which access it has"
	default:
		if why = marker.Refuses(r.p, b); why == "" {
			why = marker.Namespaced(r.p, b)
		}
	}
	if why == "" && m == nil {
		why = fmt.Sprintf("it has no member %s : %s of its own. Add one and export the data block again: its start values depend on where it is", MarkerName, marker.Type)
	}
	if why != "" {
		return words, nil, why
	}
	return marker.Binding(r.names.Of(b), r.policy.Of(b)), m, ""
}

// marked returns the marker of a data block, which has to be in its start values.
func (r *reader) marked(b *project.DataBlock) ([marker.Words]uint32, error) {
	words, m, why := r.marker(b)
	if why != "" {
		return words, refused(b, why)
	}
	// Only the marker is looked at, and not what comes before it: that can be very long.
	only := *b
	only.Members = []project.Member{*m}
	var starts []string
	for v := range r.p.Variables(&only) {
		starts = append(starts, v.Start)
	}
	if !marker.Entered(starts, words) {
		return words, refused(b, fmt.Sprintf("its %s is not the one of its names, types and restrictions. Its start values have to be %s", MarkerName, marker.Text(words)))
	}
	return words, nil
}

// fingerprint returns what stands for a permission. The documentation of the package has
// the exact text.
func (r *reader) fingerprint(p *Permit) string {
	var text strings.Builder
	text.WriteString("s7plus-permit/1\n")
	for _, v := range p.values {
		fmt.Fprintf(&text, "value %s\n", marker.Counted(v.name))
	}
	for _, b := range p.blocks {
		fmt.Fprintf(&text, "block %s %s\n", r.names.Of(b.b), r.policy.Of(b.b))
	}
	sum := sha256.Sum256([]byte(text.String()))
	return hex.EncodeToString(sum[:])
}

// valueOf describes the value that a way leads to.
func valueOf(b *project.DataBlock, way marker.Way) Value {
	v := Value{name: way.Name, block: b.Name, place: strings.TrimPrefix(way.Name, marker.PathName(b.Name)+"."), typ: way.Text()}
	for _, part := range way.Parts {
		if part.Member != nil {
			v.way = append(v.way, Step{Member: part.Member.Name})
			continue
		}
		last := &v.way[len(v.way)-1] // a data block of an export is no array
		last.Index = append(last.Index, part.Index)
	}
	return v
}

// key makes names equal that are one value. ok is false for what is no name.
func key(name string) (k string, ok bool) {
	steps, ok := marker.Split(name)
	var b strings.Builder
	for _, s := range steps {
		if s.Name != nil {
			b.WriteString(marker.Counted(marker.Fold(*s.Name)))
		} else {
			fmt.Fprintf(&b, "[%d]", s.Index)
		}
	}
	return b.String(), ok
}
