//go:build interop

// SPDX-License-Identifier: MIT

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
)

// The fixtures ask for the single values of arrays and structures, and for one array as a
// whole. Module plus reads each array and each structure as a whole too, and puts it
// together from its parts. So after the steps of a fixture, every one of them is read as a
// whole, and its single values beside it, each by its own name. This file says what the
// whole has to be from these, without the code of module plus that does it.

// wholes has the arrays and structures of each fixture that are read so, and how: by so
// many parts, or with one address first, and by so many elements after the server refused
// that. A fixture that is not here has none. So one that is no longer found or put together
// is seen, and one that is read in another way. Each of these fixtures has one server.
var wholes = map[string][]string{
	// The server has values for seven of the recorded elements, and refuses the others.
	"recorded-structures": {"Recorded.FlagArr[1]: 1 parts"},
	"structures": {
		"Plant.Ints: refused, 4 elements", "Plant.Matrix: 4 parts", "Plant.Flags: 10 parts", "Plant.Pump: 2 parts", "Plant.Pump.Drive: 1 parts",
		"Plant.Valves: 4 parts", "Plant.Valves[1]: 2 parts", "Plant.Valves[2]: 2 parts",
	},
}

// refusals has the error with which a server refuses a whole array, for the fixtures with
// such an array. When its elements have values, the result does not have that error, but the
// log of the session has.
var refusals = map[string]string{
	// Recorded.IntArr, of which the server has no value, by element neither.
	"recorded-structures": "the CPU refused GetMultiVariables with return value 0x0000000000008104 (code -32508)",
	"structures":          "the CPU refused GetMultiVariables with return value 0x8020AB001992FF01 (code -255)",
}

// refusal returns what the log has of refused arrays: each text once.
func refusal(log string) string {
	var all []string
	for line := range strings.Lines(log) {
		if _, text, ok := strings.Cut(line, `msg="s7commplus: whole arrays refused, asking for their elements"`); ok {
			_, text, _ = strings.Cut(text, "refusal=")
			if text = strings.Trim(text, "\"\n"); !slices.Contains(all, text) {
				all = append(all, text)
			}
		}
	}
	return strings.Join(all, "; ")
}

// indices returns the ends of the names of all elements, those of the last dimension
// first, or one empty end for what is no array.
func indices(dimensions []plus.Dimension) []string {
	names := []string{""}
	for i, d := range dimensions {
		var longer []string
		for _, n := range names {
			for j := range int(d.Count) {
				longer = append(longer, fmt.Sprintf("%s%s%d", n, map[bool]string{true: "[", false: ","}[i == 0], int(d.Lower)+j))
			}
		}
		names = longer
	}
	if len(dimensions) > 0 {
		for i := range names {
			names[i] += "]"
		}
	}
	return names
}

// whole is an array, a structure, or a single value, with what is in it.
type whole struct {
	name    string
	dims    []uint32 // the elements of each dimension of an array
	members []string // the names of the members of a structure
	in      []*whole
}

// tree has what the members of a type hold.
func tree(prefix string, t *plus.Type) (names []string, all []*whole) {
	for _, m := range t.Members {
		one := func(name string) *whole {
			w := &whole{name: name}
			if m.Struct != nil {
				w.members, w.in = tree(name+".", m.Struct)
			}
			return w
		}
		w := one(prefix + m.Name)
		if len(m.Dimensions) > 0 {
			w = &whole{name: prefix + m.Name}
			for _, d := range m.Dimensions {
				w.dims = append(w.dims, d.Count)
			}
			for _, end := range indices(m.Dimensions) {
				w.in = append(w.in, one(w.name+end))
			}
		}
		names, all = append(names, m.Name), append(all, w)
	}
	return names, all
}

// walk calls f for w and for everything in it.
func (w *whole) walk(f func(*whole)) {
	f(w)
	for _, in := range w.in {
		in.walk(f)
	}
}

func (w *whole) single() bool { return w.dims == nil && w.members == nil }

// leaves returns the names of the single values in w, in their order.
func (w *whole) leaves() (all []string) {
	w.walk(func(in *whole) {
		if in.single() {
			all = append(all, in.name)
		}
	})
	return all
}

// of returns the value of w from the single ones: a slice for each dimension, and a
// plus.Structure with the members in the order of the program.
func (w *whole) of(single map[string]any) any {
	switch {
	case w.single():
		return single[w.name]
	case w.dims == nil:
		s := plus.Structure{}
		for i, in := range w.in {
			s = append(s, plus.Field{Name: w.members[i], Value: in.of(single)})
		}
		return s
	}
	var all []any
	for _, in := range w.in {
		all = append(all, in.of(single))
	}
	for _, count := range slices.Backward(w.dims) {
		var rows []any
		for row := range slices.Chunk(all, int(count)) {
			typed := reflect.MakeSlice(reflect.SliceOf(reflect.TypeOf(row[0])), 0, len(row))
			for _, v := range row {
				typed = reflect.Append(typed, reflect.ValueOf(v))
			}
			rows = append(rows, typed.Interface())
		}
		all = rows
	}
	return all[0]
}

// wholes reads every array and every structure of the data blocks as a whole, and compares
// it with its single values. Those have to be the ones that the server declares. When one
// of them is not given, the whole is not given either.
func (c *client) wholes(ctx context.Context) {
	p, err := c.browse(ctx)
	if err != nil {
		return // a step of the fixture has that
	}
	var all []*whole
	var names, singles []string
	for _, b := range p.Blocks {
		if b.Class != plus.ClassDataBlock || b.Type == nil {
			continue
		}
		_, members := tree(b.Name+".", b.Type)
		for _, m := range members {
			if !m.single() {
				singles = append(singles, m.leaves()...)
			}
			m.walk(func(w *whole) {
				if !w.single() {
					all, names = append(all, w), append(names, w.name)
				}
			})
		}
	}
	declared := map[string]want{}
	for _, b := range c.fixture.Server.Blocks {
		if err := values(declared, b.Name+".", b.Members, -1); err != nil {
			c.note("the values that the server declares", nil, err, want{})
		}
	}
	given := map[string]any{}
	got := get(ctx, c.session, p, singles)
	c.subscribe(ctx, c.session, p, singles, got)
	for i, r := range got {
		if r.err == nil {
			given[singles[i]] = r.value
		}
		if w, ok := declared[singles[i]]; ok && (r.err == nil || wholes[c.fixture.ID] != nil) {
			c.note(singles[i]+", by itself", r.value, r.err, w)
		}
	}
	var found []string
	got = get(ctx, c.session, p, names)
	c.subscribe(ctx, c.session, p, names, got)
	for i, r := range got {
		if slices.ContainsFunc(all[i].leaves(), func(n string) bool { return given[n] == nil }) {
			if r.err == nil {
				c.note(names[i]+", as a whole", r.value, nil, want{is: errAbsent})
			}
			continue
		}
		c.note(names[i]+", as a whole", r.value, r.err, want{value: all[i].of(given)})
		way := fmt.Sprintf("%d parts", r.parts)
		if r.planned != r.parts {
			way = fmt.Sprintf("refused, %d elements", r.parts)
		}
		found = append(found, names[i]+": "+way)
	}
	c.note("arrays and structures", found, nil, want{value: wholes[c.fixture.ID]})
	c.note("refusal of a whole array", refusal(c.log.String()), nil, want{value: refusals[c.fixture.ID]})
}

// values adds the value of every single member that a fixture declares to all. element is
// the index in an array of structures, or -1.
func values(all map[string]want, prefix string, members []member, element int) error {
	for _, m := range members {
		var dimensions []plus.Dimension
		for b := range slices.Chunk(m.Bounds, 2) {
			dimensions = append(dimensions, plus.Dimension{Lower: b[0], Count: uint32(b[1] - b[0] + 1)})
		}
		ends, raw := indices(dimensions), []json.RawMessage{m.Value}
		if m.Type == "STRUCT" {
			for i, end := range ends {
				if dimensions == nil {
					i = element
				}
				if err := values(all, prefix+m.Name+end+".", m.Members, i); err != nil {
					return err
				}
			}
			continue
		}
		if element >= 0 {
			raw = m.Values[element : element+1]
		}
		if dimensions != nil {
			if err := json.Unmarshal(raw[0], &raw); err != nil {
				return fmt.Errorf("%s%s: %w", prefix, m.Name, err)
			}
		}
		if len(raw) != len(ends) {
			return fmt.Errorf("%s%s: %d values of %d", prefix, m.Name, len(raw), len(ends))
		}
		for i, end := range ends {
			v := value{Name: prefix + m.Name + end, Type: m.Type, Value: raw[i]}
			if err := v.decode(); err != nil {
				return fmt.Errorf("%s: %w", v.Name, err)
			}
			all[v.Name] = v.want
		}
	}
	return nil
}

// What the whole has to be, without a server: a whole that lacks something, or has it in
// another order, is another value.
func TestWhole(t *testing.T) {
	typ := &plus.Type{Members: []plus.Member{
		{Name: "m", Dimensions: []plus.Dimension{{Lower: 1, Count: 2}, {Lower: -1, Count: 3}}},
		{Name: "s", Dimensions: []plus.Dimension{{Lower: 0, Count: 2}}, Struct: &plus.Type{Members: []plus.Member{{Name: "b"}, {Name: "a"}}}},
	}}
	names, all := tree("D.", typ)
	if !slices.Equal(names, []string{"m", "s"}) {
		t.Fatalf("the members %q", names)
	}
	single := map[string]any{
		"D.m[1,-1]": int16(1), "D.m[1,0]": int16(2), "D.m[1,1]": int16(3), "D.m[2,-1]": int16(4), "D.m[2,0]": int16(5), "D.m[2,1]": int16(6),
		"D.s[0].b": true, "D.s[0].a": "x", "D.s[1].b": false, "D.s[1].a": "y",
	}
	for i, want := range []any{
		[][]int16{{1, 2, 3}, {4, 5, 6}},
		[]plus.Structure{{{Name: "b", Value: true}, {Name: "a", Value: "x"}}, {{Name: "b", Value: false}, {Name: "a", Value: "y"}}},
	} {
		if got := all[i].of(single); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %T %v; want %T %v", all[i].name, got, got, want, want)
		}
	}
}
