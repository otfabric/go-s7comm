// SPDX-License-Identifier: MIT

package twin

import (
	"bytes"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strings"

	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/internal/startval"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

// content is what a project gives a controller.
type content struct {
	blocks []block
	areas  []area
	report Report
	limits Limits
	left   int // of Limits.ReportBytes
}

type block struct {
	layout   *project.Layout
	readOnly bool
	data     []byte
	keep     []byte // the bits that a restart keeps; nil is none
}

type area struct {
	area server.Area
	size int // in bytes
	keep []byte
}

func (c *content) omit(name, why string) error {
	c.report.Omitted = append(c.report.Omitted, Omitted{name, why})
	return c.said(name, why)
}

func (c *content) limit(name, why string) error {
	c.report.Limited = append(c.report.Limited, Limited{name, why})
	return c.said(name, why)
}

// said counts the bytes of an entry of the report.
func (c *content) said(name, why string) error {
	if c.left -= len(name) + len(why); c.left < 0 {
		return fmt.Errorf("%w: the report has more than the %d bytes of Limits.ReportBytes", ErrLimit, c.limits.ReportBytes)
	}
	return nil
}

// place finds the data blocks that have a place, and adds up their lengths before there is
// memory for one of them.
func (c *content) place(p *project.Project, m *project.Manifest) error {
	l := c.limits
	if len(p.Blocks) > l.Blocks {
		return fmt.Errorf("%w: %d data blocks, and Limits.Blocks is %d", ErrLimit, len(p.Blocks), l.Blocks)
	}
	left := l.BlockBytes
	for y, err := range p.Layouts(m) {
		if err != nil {
			return fmt.Errorf("twin: %w", err)
		}
		switch {
		case y.State == project.StateDeclared:
			for _, n := range y.Notes {
				where := n.Member
				if n.In != y.Block { // a path in a type, and the data block can have the same one
					where = n.In + " " + where
				}
				if err := c.omit(y.Block, fmt.Sprintf("no offsets (%s): %s", n.Reason, strings.TrimSpace(where+" "+n.Text))); err != nil {
					return err
				}
			}
			continue
		case y.Number == 0:
			if err := c.omit(y.Block, "no number: the sources do not have it, or give it to several data blocks; a manifest can give it"); err != nil {
				return err
			}
			continue
		case y.Size > left:
			return fmt.Errorf("%w: the data blocks have more than the %d bytes of Limits.BlockBytes", ErrLimit, l.BlockBytes)
		}
		left -= y.Size
		c.blocks = append(c.blocks, block{layout: y, readOnly: readOnly(p.Block(y.Block))})
	}
	return nil
}

// readOnly reports whether the project has write protection for a data block in the
// controller: the keyword of a source file, or the attribute of an export in XML. A value
// of the attribute that is not known counts as protection.
func readOnly(b *project.DataBlock) bool {
	return slices.Contains(b.Keywords, "READ_ONLY") || slices.ContainsFunc(b.Attributes, func(a project.Attribute) bool {
		return strings.EqualFold(a.Name, "IsWriteProtectedInAS") && !strings.EqualFold(a.Value, "false")
	})
}

// start fills the data blocks with their start values.
func (c *content) start(p *project.Project, codePage func(rune) (byte, bool)) error {
	r, most := &startval.Reader{Project: p, CodePage: codePage}, &startval.Most{Unused: c.limits.Unused, Bytes: c.left}
	for i := range c.blocks {
		b := &c.blocks[i]
		data, unused, err := r.Image(b.layout, most)
		if err != nil {
			return fmt.Errorf("%w: %w: more than the %d of Limits.Unused, or a report of more than the %d bytes of Limits.ReportBytes", ErrLimit, err, c.limits.Unused, c.limits.ReportBytes)
		}
		for _, u := range unused {
			c.report.Unused = append(c.report.Unused, Unused{b.layout.Block, u.Path, u.Text, u.Err.Error()})
		}
		b.data = data
	}
	c.left = most.Bytes
	return nil
}

// retain finds what a restart keeps.
func (c *content) retain(p *project.Project, r Retentive) error {
	says := &retention{p: p, types: map[string]said{}}
	for i := range c.blocks {
		b := &c.blocks[i]
		decl := p.Block(b.layout.Block)
		switch {
		case slices.Contains(decl.Keywords, "NON_RETAIN"):
			continue
		case slices.Contains(decl.Keywords, "RETAIN"):
			b.keep = bytes.Repeat([]byte{0xFF}, len(b.data))
			continue
		}
		has := says.members(decl.Members)
		if has.retain {
			b.keep = keepOf(b.layout)
		}
		why := ""
		switch {
		case has.other != "":
			why = fmt.Sprintf("a member has Remanence := %.80q", has.other)
		case !has.retain && !says.always(decl):
			why = "the source file has neither RETAIN nor NON_RETAIN"
		default:
			continue
		}
		name, why := b.layout.Block, "taken as not retentive: "+why
		c.report.Assumed = append(c.report.Assumed, Assumed{name, why})
		if err := c.said(name, why); err != nil {
			return err
		}
	}
	for _, a := range []struct {
		area    server.Area
		n, unit int
	}{{server.AreaMerkers, r.Markers, 1}, {server.AreaTimers, r.Timers, 2}, {server.AreaCounters, r.Counters, 2}} {
		if a.n < 0 {
			return fmt.Errorf("%w: %d retentive ones of the area %s", ErrOptions, a.n, a.area)
		}
		for i := range c.areas {
			if to := &c.areas[i]; to.area == a.area && a.n > 0 {
				to.keep = append(bytes.Repeat([]byte{0xFF}, min(a.n, to.size/a.unit)*a.unit), make([]byte, to.size)...)[:to.size]
			}
		}
	}
	return nil
}

// said is what members say about what is retentive.
type said struct {
	retain bool   // one is
	other  string // a Remanence that is not known, or that is given somewhere else
}

// retention asks each type once.
type retention struct {
	p     *project.Project
	types map[string]said
}

// always reports whether the file of a data block says of each member what it is: an export in
// XML does, where one that says nothing is not retentive.
func (r *retention) always(b *project.DataBlock) bool {
	return slices.ContainsFunc(r.p.Sources, func(s project.Source) bool { return s.Name == b.Pos.Source && s.Format == project.FormatXML })
}

func (r *retention) members(ms []project.Member) (all said) {
	for i := range ms {
		m := &ms[i]
		var in said
		switch m.Type.Kind {
		case project.KindStruct:
			in = r.members(m.Type.Members)
		case project.KindUser:
			var known bool
			if in, known = r.types[m.Type.Name]; !known {
				in = r.members(r.p.Type(m.Type.Name).Members)
				r.types[m.Type.Name] = in
			}
		}
		if other, ok := m.Attribute("Remanence"); ok {
			in.other = other
		}
		all.retain = all.retain || m.Retain || in.retain
		if all.other == "" {
			all.other = in.other
		}
	}
	return all
}

// keepOf returns the bits of the values that are declared as retentive.
func keepOf(l *project.Layout) []byte {
	keep := make([]byte, l.Size)
	for v := range l.Values() {
		switch at := keep[v.Offset.Byte():]; {
		case !v.Retain:
		case v.Type.Name == "Bool":
			at[0] |= 1 << v.Offset.Bit()
		default:
			for i := range v.Size {
				at[i] = 0xFF
			}
		}
	}
	return keep
}

// unit is an area with the number of bytes that one of AreaSizes stands for.
type unit struct {
	tag  project.Area
	area server.Area
	unit int
	size func(AreaSizes) int
}

var units = []unit{
	{project.AreaInput, server.AreaInputs, 1, func(s AreaSizes) int { return s.Inputs }},
	{project.AreaOutput, server.AreaOutputs, 1, func(s AreaSizes) int { return s.Outputs }},
	{project.AreaMemory, server.AreaMerkers, 1, func(s AreaSizes) int { return s.Markers }},
	{project.AreaTimer, server.AreaTimers, 2, func(s AreaSizes) int { return s.Timers }},
	{project.AreaCounter, server.AreaCounters, 2, func(s AreaSizes) int { return s.Counters }},
}

// reach finds how large the areas are: as an option says, or up to the end of the last tag.
// Only then is it known which of the tags are there.
func (c *content) reach(p *project.Project, sizes AreaSizes) error {
	left, given := c.limits.AreaBytes, map[project.Area]int{}
	for _, u := range units {
		n := u.size(sizes)
		switch {
		case n < 0:
			return fmt.Errorf("%w: a size of %d for the area %s", ErrOptions, n, u.area)
		case n > left/u.unit:
			return c.tooFar()
		}
		given[u.tag] = n * u.unit
		left -= n * u.unit
	}
	ends := map[project.Area]int{}
	for t := range tags(p) {
		if s := spanOf(t); s.none == "" && s.unknown == "" {
			ends[t.At.Area] = max(ends[t.At.Area], s.end)
		}
	}
	has := map[project.Area]int{}
	for _, u := range units {
		size := given[u.tag]
		if size == 0 {
			if size = ends[u.tag]; size > left {
				return c.tooFar()
			}
			left -= size
		}
		if has[u.tag] = size; size > 0 {
			c.areas = append(c.areas, area{area: u.area, size: size})
		}
	}
	for t := range tags(p) {
		if err := c.tag(t, has[t.At.Area], given[t.At.Area] > 0); err != nil {
			return err
		}
	}
	return nil
}

func tags(p *project.Project) iter.Seq[*project.Tag] {
	return func(yield func(*project.Tag) bool) {
		for i := range p.Tables {
			for k := range p.Tables[i].Tags {
				if !yield(&p.Tables[i].Tags[k]) {
					return
				}
			}
		}
	}
}

// tag reports a tag that is not there in its area of size bytes, or not all of it. given
// says that Options.Areas has that size.
func (c *content) tag(t *project.Tag, size int, given bool) error {
	s := spanOf(t)
	what, advice := "that Options.Areas gives the area", ""
	if !given {
		what, advice = "of the area", "; Options.Areas can give the size of the area"
	}
	switch {
	case s.none != "":
		return c.omit(t.Name, s.none)
	case s.start >= size && size == 0:
		return c.omit(t.Name, s.unknown+", so it gives the area no size, and nothing else does"+advice)
	case s.start >= size:
		return c.omit(t.Name, fmt.Sprintf("%.80q is after the %d bytes %s%s", t.Address, size, what, advice))
	case s.unknown != "":
		return c.limit(t.Name, fmt.Sprintf("%s: it starts at %.80q in the %d bytes %s, and nothing says whether all of it is there%s", s.unknown, t.Address, size, what, advice))
	case s.end > size:
		return c.limit(t.Name, fmt.Sprintf("%.80q starts in the %d bytes %s and ends after them: the rest is not there", t.Address, size, what))
	}
	return nil
}

func (c *content) tooFar() error {
	return fmt.Errorf("%w: the areas I, Q, M, T and C have more than the %d bytes of Limits.AreaBytes", ErrLimit, c.limits.AreaBytes)
}

// span is where a tag lies in its area.
type span struct {
	start, end int    // in bytes; end is after it
	none       string // why it has no place
	unknown    string // why end is not known
}

func spanOf(t *project.Tag) span {
	size := t.Type.Size()
	switch {
	case t.State != project.StateGiven:
		return span{none: fmt.Sprintf("no address, or one that is not understood or does not fit its type: %.80q", t.Address)}
	case t.At.Peripheral:
		return span{none: fmt.Sprintf("%.80q is past the process image, and classic S7comm reads that", t.Address)}
	case t.At.Area == project.AreaTimer || t.At.Area == project.AreaCounter:
		return span{start: 2 * t.At.Number, end: 2 * (t.At.Number + 1)}
	case size == 0 || len(t.Type.Dimensions) > 0:
		return span{start: t.At.Offset.Byte(), unknown: fmt.Sprintf("the length of its type %.80q is not known here", plctype.Text(t.Type))}
	}
	return span{start: t.At.Offset.Byte(), end: t.At.Offset.Byte() + size}
}

// The block information of a data block. The seven recorded ones all have this flag and
// this type, and five of them this language.
const (
	flagDB     = 0x01
	languageDB = 0x05
	subTypeDB  = 0x0A
)

// infos returns what a controller tells about the data blocks: the number and the length.
// The rest of the record is zero, because the project does not have it.
func (c *content) infos() ([]server.Block, error) {
	var errs error
	out := make([]server.Block, 0, len(c.blocks))
	for _, b := range c.blocks {
		n, size := b.layout.Number, b.layout.Size
		if size > math.MaxUint16 {
			errs = errors.Join(errs, c.limit(b.layout.Block, fmt.Sprintf("no client can learn its length: %d bytes do not fit the block information. "+
				"So the list of the data blocks does not have it, and their number does not count it", size)))
			continue
		}
		info, err := wire.EncodeBlockInfoRecord(wire.BlockInfoData{Flags: flagDB, Language: languageDB, SubBlockType: subTypeDB, Number: n, MC7Size: size})
		errs = errors.Join(errs, err)
		out = append(out, server.Block{Type: wire.BlockTypeDB, Number: n, Info: info})
	}
	return out, errs
}
