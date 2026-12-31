// SPDX-License-Identifier: MIT

package gen

import (
	"errors"
	"iter"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

// A layout that does not agree with the declaration, or with itself, gives no code.
func TestMeasureDisagrees(t *testing.T) {
	const src = `TYPE T STRUCT a : Int; b : Array[0..1] of Int; END_STRUCT END_TYPE
DATA_BLOCK B { S7_Optimized_Access := 'FALSE' } STRUCT x : T; y : T; z : Array[0..1,0..1] of T; END_STRUCT; END_DATA_BLOCK`
	p, err := project.Read(project.Input{Name: "a.db", Data: []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	l, err := p.Layout("B", nil)
	if err != nil {
		t.Fatal(err)
	}
	root := project.Type{Kind: project.KindStruct, Members: p.Block("B").Members}
	// The values: x.a 0, x.b[0] 2, x.b[1] 4, y.a 6, y.b 8 and 10, z from 12 on.
	for name, tc := range map[string]struct {
		change func([]project.Placed) []project.Placed
		text   string
	}{
		"nothing":             {func(v []project.Placed) []project.Placed { return v }, ""},
		"all moved":           {func(v []project.Placed) []project.Placed { return move(v, 0, 18, 16) }, "starts at 2.0"},
		"one moved":           {func(v []project.Placed) []project.Placed { return move(v, 4, 6, 16) }, "is at 2.0 and at 4.0 of its structure"},
		"a step":              {func(v []project.Placed) []project.Placed { return move(v, 5, 6, 16) }, "has the steps [2.0] and [4.0]"},
		"an element":          {func(v []project.Placed) []project.Placed { return move(v, 15, 18, 16) }, "element 3 of an array is at 32.0 and not at 30.0"},
		"one is missing":      {func(v []project.Placed) []project.Placed { return v[:17] }, "no value for a Int"},
		"the first is absent": {func(v []project.Placed) []project.Placed { return nil }, "no value for a Int"},
		"one too many":        {func(v []project.Placed) []project.Placed { return append(v, v[0]) }, "it also has x.a"},
		"another type":        {func(v []project.Placed) []project.Placed { v[3].Type.Name = "Word"; return v }, "y.a is a Word of 2 bytes and no Int"},
		"another size":        {func(v []project.Placed) []project.Placed { v[3].Size = 4; return v }, "y.a is a Int of 4 bytes and no Int"},
	} {
		m := measures{p: p, members: map[*project.Member]project.Offset{}, steps: map[*project.Type][]project.Offset{}}
		err := m.block("B", &root, withPaths(tc.change(slices.Collect(l.Variables()))))
		if tc.text == "" && err != nil || tc.text != "" && (!errors.Is(err, errMeasure) || !strings.Contains(err.Error(), tc.text)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func move(v []project.Placed, from, to int, by project.Offset) []project.Placed {
	for i := from; i < to; i++ {
		v[i].Offset += by
	}
	return v
}

func TestQuoted(t *testing.T) {
	if s := quoted(strings.Repeat("é", 200)); s != strings.Repeat("é", 100)+"…" {
		t.Error(s)
	}
	if s := quoted("a\nb"); s != `"a\nb"` {
		t.Error(s)
	}
}

// withPaths returns values as project.Layout.Values does.
func withPaths(vs []project.Placed) iter.Seq2[project.Placed, func() string] {
	return func(yield func(project.Placed, func() string) bool) {
		for _, v := range vs {
			if !yield(v, func() string { return v.Path }) {
				return
			}
		}
	}
}
