// SPDX-License-Identifier: MIT

package project

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// Canonical returns the project as JSON for comparing: the same sources give the
// same bytes, in whatever order they were read. Keys are sorted, and so are
// sources, types, blocks and tables by name; members and start values keep the order of
// the source. Lines are left out, so that a line added at the top of a source is no
// change of everything below it.
//
// It has the names of the sources as they were given to Read: give names without
// the directories of a machine.
func (p *Project) Canonical() ([]byte, error) {
	c := Project{
		Sources: slices.Clone(p.Sources), Types: slices.Clone(p.Types),
		Blocks: slices.Clone(p.Blocks), Tables: slices.Clone(p.Tables), Issues: slices.Clone(p.Issues),
		NamedTypes: slices.Clone(p.NamedTypes),
	}
	slices.SortFunc(c.Sources, func(a, b Source) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(c.Types, func(a, b UserType) int { return strings.Compare(fold(a.Name), fold(b.Name)) })
	slices.SortFunc(c.NamedTypes, func(a, b NamedType) int { return strings.Compare(fold(a.Name), fold(b.Name)) })
	slices.SortFunc(c.Blocks, func(a, b DataBlock) int { return strings.Compare(fold(a.Name), fold(b.Name)) })
	slices.SortFunc(c.Tables, func(a, b TagTable) int { return strings.Compare(fold(a.Name), fold(b.Name)) })
	slices.SortFunc(c.Issues, func(a, b Issue) int {
		return cmp.Or(strings.Compare(a.In, b.In), strings.Compare(a.Member, b.Member), cmp.Compare(a.Reason, b.Reason), strings.Compare(a.Text, b.Text))
	})
	return canonical(c)
}

// canonical writes a value as JSON with sorted keys and without positions.
func canonical(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, err
	}
	withoutPositions(tree)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err = enc.Encode(tree) // a map is written with sorted keys
	return out.Bytes(), err
}

func withoutPositions(v any) {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			withoutPositions(e)
		}
	case map[string]any:
		delete(v, "pos")
		for _, e := range v {
			withoutPositions(e)
		}
	}
}
