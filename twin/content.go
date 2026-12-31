// SPDX-License-Identifier: MIT

package twin

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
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
}

type block struct {
	layout   *project.Layout
	readOnly bool
	data     []byte
}

type area struct {
	area server.Area
	size int // in bytes
}

func (c *content) omit(name, why string) {
	c.report.Omitted = append(c.report.Omitted, Omitted{name, why})
}

// place finds the data blocks that have a place, and adds up their lengths before there is
// memory for one of them.
func (c *content) place(p *project.Project, m *project.Manifest, l Limits) error {
	if len(p.Blocks) > l.Blocks {
		return fmt.Errorf("%w: %d data blocks, and Limits.Blocks is %d", ErrLimit, len(p.Blocks), l.Blocks)
	}
	left := l.BlockBytes
	for i := range p.Blocks {
		b := &p.Blocks[i]
		y, err := p.Layout(b.Name, m)
		if err != nil {
			return fmt.Errorf("twin: %w", err)
		}
		switch {
		case y.State == project.StateDeclared:
			for _, n := range y.Notes {
				c.omit(b.Name, fmt.Sprintf("no offsets (%s): %s", n.Reason, strings.TrimSpace(n.Member+" "+n.Text)))
			}
			continue
		case y.Number == 0:
			c.omit(b.Name, "no number: the sources do not have it, or give it to several data blocks; a manifest can give it")
			continue
		case y.Size > left:
			return fmt.Errorf("%w: the data blocks have more than the %d bytes of Limits.BlockBytes", ErrLimit, l.BlockBytes)
		}
		left -= y.Size
		c.blocks = append(c.blocks, block{layout: y, readOnly: readOnly(b)})
	}
	return nil
}

// readOnly reports whether the project has write protection for a data block in the
// controller: the keyword of a source file, or the attribute of an export in XML.
func readOnly(b *project.DataBlock) bool {
	return slices.Contains(b.Keywords, "READ_ONLY") || slices.ContainsFunc(b.Attributes, func(a project.Attribute) bool {
		return strings.EqualFold(a.Name, "IsWriteProtectedInAS") && strings.EqualFold(a.Value, "true")
	})
}

// start fills the data blocks with their start values.
func (c *content) start(p *project.Project, codePage func(rune) (byte, bool), l Limits) error {
	r := &startval.Reader{Project: p, CodePage: codePage}
	for i := range c.blocks {
		b := &c.blocks[i]
		data, unused, err := r.Image(b.layout)
		if err == nil && len(unused) > l.Unused-len(c.report.Unused) {
			err = fmt.Errorf("%w: more start values that are not understood than the %d of Limits.Unused", ErrLimit, l.Unused)
		}
		if err != nil {
			return err
		}
		for _, u := range unused {
			c.report.Unused = append(c.report.Unused, Unused{b.layout.Block, u.Path, u.Text, u.Err.Error()})
		}
		b.data = data
	}
	return nil
}

// units has the areas with the number of bytes that one of AreaSizes stands for.
var units = []struct {
	tag  project.Area
	area server.Area
	unit int
	size func(AreaSizes) int
}{
	{project.AreaInput, server.AreaInputs, 1, func(s AreaSizes) int { return s.Inputs }},
	{project.AreaOutput, server.AreaOutputs, 1, func(s AreaSizes) int { return s.Outputs }},
	{project.AreaMemory, server.AreaMerkers, 1, func(s AreaSizes) int { return s.Markers }},
	{project.AreaTimer, server.AreaTimers, 2, func(s AreaSizes) int { return s.Timers }},
	{project.AreaCounter, server.AreaCounters, 2, func(s AreaSizes) int { return s.Counters }},
}

// reach finds how large the areas are: as an option says, or up to the end of the last tag.
func (c *content) reach(p *project.Project, sizes AreaSizes, l Limits) error {
	left, given := l.AreaBytes, map[project.Area]int{}
	for _, u := range units {
		n := u.size(sizes)
		switch {
		case n < 0:
			return fmt.Errorf("%w: a size of %d for the area %s", ErrOptions, n, u.area)
		case n > left/u.unit:
			return tooFar(l)
		}
		given[u.tag] = n * u.unit
		left -= n * u.unit
	}
	ends := map[project.Area]int{}
	for i := range p.Tables {
		for k := range p.Tables[i].Tags {
			t := &p.Tables[i].Tags[k]
			end, why := endOf(t)
			most := given[t.At.Area]
			if why == "" && most > 0 && end > most {
				why = fmt.Sprintf("%q ends after the %d bytes that Options.Areas gives the area", t.Address, most)
			}
			if why != "" {
				c.omit(t.Name, why)
				continue
			}
			ends[t.At.Area] = max(ends[t.At.Area], end)
		}
	}
	for _, u := range units {
		size := given[u.tag]
		if size == 0 {
			if size = ends[u.tag]; size > left {
				return tooFar(l)
			}
			left -= size
		}
		if size > 0 {
			c.areas = append(c.areas, area{u.area, size})
		}
	}
	return nil
}

func tooFar(l Limits) error {
	return fmt.Errorf("%w: the areas I, Q, M, T and C have more than the %d bytes of Limits.AreaBytes", ErrLimit, l.AreaBytes)
}

// endOf returns the first byte after a tag in its area, or why that is not known.
func endOf(t *project.Tag) (end int, why string) {
	size := t.Type.Size()
	switch {
	case t.State != project.StateGiven:
		return 0, "no address, or one that is not understood or does not fit its type: " + strconv.Quote(t.Address)
	case t.At.Peripheral:
		return 0, strconv.Quote(t.Address) + " is past the process image, and classic S7comm reads that"
	case t.At.Area == project.AreaTimer || t.At.Area == project.AreaCounter:
		return 2 * (t.At.Number + 1), ""
	case size == 0 || len(t.Type.Dimensions) > 0:
		return 0, "the length of its type is not known here: " + strconv.Quote(plctype.Text(t.Type)) + "; Options.Areas can give the size of the area"
	}
	return t.At.Offset.Byte() + size, ""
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
			c.omit(b.layout.Block, fmt.Sprintf("the length in the block information: %d bytes do not fit it", size))
			continue
		}
		info, err := wire.EncodeBlockInfoRecord(wire.BlockInfoData{Flags: flagDB, Language: languageDB, SubBlockType: subTypeDB, Number: n, MC7Size: size})
		errs = errors.Join(errs, err)
		out = append(out, server.Block{Type: wire.BlockTypeDB, Number: n, Info: info})
	}
	return out, errs
}
