// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	typePump  = 0x92020001
	typeDrive = 0x92030001
	typeDTL   = 0x02000043
)

// dtl is the type of a DTL, with the numbers that its members have in the plant.
func dtl() (all []decl) {
	for i, m := range momentMembers {
		all = append(all, decl{name: m.name, id: uint32(i + 1), typ: m.typ})
	}
	return all
}

// dtlValues are those of a DTL, in the order of its members.
func dtlValues(year, month, day, weekday, hour, minute, second, nano int) (all []string) {
	all = []string{fmt.Sprintf("0003%04x", year)}
	for _, n := range []int{month, day, weekday, hour, minute, second} {
		all = append(all, fmt.Sprintf("0002%02x", n))
	}
	return append(all, "0004"+vlq(uint64(nano), false))
}

func (p *plant) setMoment(item string, values []string) {
	for i, v := range values {
		p.values[fmt.Sprintf("%s.%d", item, i+1)] = v
	}
}

// pumps is a plant with everything that is read by its parts.
func pumps() *plant {
	p := oneBlock(
		decl{name: "pump", id: 9, typ: 17, inner: typePump},
		decl{name: "pumps", id: 10, typ: 17, inner: typePump, dims: []Dimension{{1, 2}}},
		decl{name: "at", id: 11, typ: dataTypeDTL, inner: typeDTL},
		decl{name: "ats", id: 12, typ: dataTypeDTL, inner: typeDTL, dims: []Dimension{{0, 2}}},
		decl{name: "matrix", id: 13, typ: 5, dims: []Dimension{{1, 2}, {-1, 3}}},
		decl{name: "flags", id: 14, typ: 1, dims: []Dimension{{0, 2}, {0, 3}}},
		decl{name: "names", id: 15, typ: dataTypeString, length: 2, dims: []Dimension{{0, 2}}},
		decl{name: "days", id: 16, typ: dataTypeDateAndTime, dims: []Dimension{{0, 1}}},
		decl{name: "dints", id: 17, typ: 7, dims: []Dimension{{5, 2}}},
		decl{name: "a.b", id: 18, typ: 17, inner: typeDrive, dims: []Dimension{{0, 1}, {0, 2}}},
	)
	p.types[typePump] = []decl{{name: "on", id: 3, typ: 1}, {name: "drive", id: 2, typ: 17, inner: typeDrive}, {name: "row", id: 1, typ: 4, dims: []Dimension{{0, 2}}}}
	p.types[typeDrive] = []decl{{name: "the.speed", id: 1, typ: 8}}
	p.types[typeDTL] = dtl()
	for _, pump := range []string{"1.9", "1.10.0.1", "1.10.1.1"} {
		p.values[pump+".3"], p.values[pump+".2.1"], p.values[pump+".1"] = "000101", "000ec0200000", "100b0200010002"
	}
	p.values["1.10.1.1.3"] = "000100"
	p.setMoment("1.11", dtlValues(2026, 10, 2, 6, 12, 34, 56, 123456789))
	p.setMoment("1.12.0.1", dtlValues(1970, 1, 1, 5, 0, 0, 0, 0))
	p.setMoment("1.12.1.1", dtlValues(2262, 4, 11, 6, 23, 47, 16, 854775807))
	for i := range 6 {
		p.values[fmt.Sprintf("1.13.%d", i)] = fmt.Sprintf("0007%04x", i)
		p.values[fmt.Sprintf("1.14.%d", i/3*8+i%3)] = fmt.Sprintf("0001%02x", i%2)
	}
	p.values["1.15.0"], p.values["1.15.1"] = "1002040201 4100", "1002040202 4142"
	p.values["1.16.0"] = "1002 08 2610021234561237"
	p.values["1.17.0"], p.values["1.17.1"] = "00087f", "000805"
	p.values["1.18.0.1.1"], p.values["1.18.1.1.1"] = "000e3f800000", "000e40000000"
	return p
}

// Everything that has parts, with its value, and how many addresses it takes.
func TestReadParts(t *testing.T) {
	pump := func(on bool) Structure {
		return Structure{{"on", on}, {"drive", Structure{{"the.speed", float32(-2.5)}}}, {"row", []uint16{1, 2}}}
	}
	tests := []struct {
		name  string
		parts int
		want  any
		typ   DataType
		dims  []Dimension
	}{
		{"D1.pump", 3, pump(true), 17, nil},
		{"D1.pumps", 6, []Structure{pump(true), pump(false)}, 17, []Dimension{{1, 2}}},
		{"D1.pumps[2]", 3, pump(false), 17, nil},
		{"D1.pumps[2].drive", 1, Structure{{"the.speed", float32(-2.5)}}, 17, nil},
		{"D1.at", 8, time.Date(2026, 10, 2, 12, 34, 56, 123456789, time.UTC), 67, nil},
		{"D1.ats", 16, []time.Time{firstMoment, lastMoment}, 67, []Dimension{{0, 2}}},
		{"D1.ats[1]", 8, lastMoment, 67, nil},
		{"D1.matrix", 6, [][]int16{{0, 1, 2}, {3, 4, 5}}, 5, []Dimension{{1, 2}, {-1, 3}}},
		{"D1.flags", 6, [][]bool{{false, true, false}, {true, false, true}}, 1, []Dimension{{0, 2}, {0, 3}}},
		{"D1.names", 2, []string{"A", "AB"}, 19, []Dimension{{0, 2}}},
		{"D1.days", 1, []time.Time{time.Date(2026, 10, 2, 12, 34, 56, 123e6, time.UTC)}, 14, []Dimension{{0, 1}}},
		{"D1.dints", 2, []int32{-1, 5}, 7, []Dimension{{5, 2}}},
		{`D1."a.b"`, 2, [][]Structure{{{{"the.speed", float32(1)}}, {{"the.speed", float32(2)}}}}, 17, []Dimension{{0, 1}, {0, 2}}},
		{"D1.pump.row", 0, []uint16{1, 2}, 4, []Dimension{{0, 2}}},
		{"D1.pump.on", 0, true, 1, nil},
	}
	s, program := pumps().browsed(t)
	var all []*Variable
	for _, tt := range tests {
		v := variables(t, program, tt.name)[0]
		all = append(all, v)
		if d, ok := v.Array(); v.Name() != tt.name || v.DataType() != tt.typ || len(v.Parts()) != tt.parts || !slices.Equal(v.Dimensions(), tt.dims) ||
			ok != (tt.dims != nil) || ok && d != tt.dims[0] {
			t.Errorf("%s: %q, %s, %d parts, %v", tt.name, v.Name(), v.DataType(), len(v.Parts()), v.Dimensions())
		}
		// Each part has a name that gives the same variable again.
		for _, part := range v.Parts() {
			again, err := program.Variable(part.Name())
			if err != nil || again.Parts() != nil || addressText(again) != addressText(part) || again.DataType() != part.DataType() {
				t.Errorf("%s: part %s: %v", tt.name, part.Name(), err)
			}
		}
		one, err := s.Read(t.Context(), v)
		if err != nil || !reflect.DeepEqual(one, []Result{{Value: tt.want, Parts: tt.parts}}) {
			t.Errorf("%s: %+v, %v; want %#v", tt.name, one, err, tt.want)
		}
		if len(v.Parts()) == 0 {
			continue
		}
		parts, err := s.Read(t.Context(), v.Parts()...)
		if err != nil || len(parts) != tt.parts || slices.ContainsFunc(parts, func(r Result) bool { return r.Err != nil || r.Parts != 0 }) {
			t.Errorf("%s: its parts are %+v, %v", tt.name, parts, err)
		}
	}
	results, err := s.Read(t.Context(), all...)
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		if !reflect.DeepEqual(results[i], Result{Value: tt.want, Parts: tt.parts}) {
			t.Errorf("%s with the others: %+v", tt.name, results[i])
		}
	}
	if got, want := all[1].Parts()[4].Name(), `D1.pumps[2].drive."the.speed"`; got != want {
		t.Errorf("%s, want %s", got, want)
	}

	// The value of a member, as Value takes it.
	drive, err := Value[Structure](results[0].Value.(Structure).Member("drive"))
	if err != nil {
		t.Fatal(err)
	}
	if speed, err := Value[float32](drive.Member("the.speed")); speed != -2.5 || err != nil {
		t.Error(speed, err)
	}
	if r := drive.Member("speed"); r.Value != nil || !errors.Is(r.Err, ErrName) {
		t.Error(r)
	}
	// What is given is the caller's.
	all[0].Parts()[0], all[7].Dimensions()[0] = nil, Dimension{}
	if all[0].Parts()[0] == nil || all[7].Dimensions()[0] != (Dimension{1, 2}) {
		t.Error("a Variable was changed from outside")
	}
}

// Numbers that are no DTL.
func TestReadMoments(t *testing.T) {
	for _, tt := range []struct {
		values []string
		want   string // the time, or a part of the error
	}{
		{dtlValues(2028, 2, 29, 9, 23, 59, 59, 999999999), "2028-02-29 23:59:59.999999999 +0000 UTC"}, // the day of the week is not looked at
		{dtlValues(2026, 2, 29, 1, 0, 0, 0, 0), "DTL cannot be 2026, 2, 29, 1, 0, 0, 0, 0"},
		{dtlValues(2026, 0, 1, 1, 0, 0, 0, 0), "cannot be"},
		{dtlValues(2026, 13, 1, 1, 0, 0, 0, 0), "cannot be"},
		{dtlValues(2026, 1, 0, 1, 0, 0, 0, 0), "cannot be"},
		{dtlValues(2026, 1, 32, 1, 0, 0, 0, 0), "cannot be"},
		{dtlValues(2026, 1, 1, 1, 24, 0, 0, 0), "cannot be"},
		{dtlValues(2026, 1, 1, 1, 0, 60, 0, 0), "cannot be"},
		{dtlValues(2026, 1, 1, 1, 0, 0, 60, 0), "cannot be"},
		{dtlValues(2026, 1, 1, 1, 0, 0, 0, 1e9), "cannot be"},
		{dtlValues(1969, 12, 31, 1, 23, 59, 59, 999999999), "cannot be"},
		{dtlValues(2262, 4, 11, 1, 23, 47, 16, 854775808), "cannot be"},
		{dtlValues(0, 0, 0, 0, 0, 0, 0, 0), "cannot be"},
	} {
		p := oneBlock(decl{name: "s", id: 9, typ: 17, inner: typePump})
		p.types[typePump], p.types[typeDTL] = []decl{{name: "at", id: 1, typ: dataTypeDTL, inner: typeDTL}}, dtl()
		p.setMoment("1.9.1", tt.values)
		s, program := p.browsed(t)
		results, err := s.Read(t.Context(), variables(t, program, "D1.s.at", "D1.s")...)
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range results {
			at := r
			if i == 1 && r.Err == nil {
				at = r.Value.(Structure).Member("at")
			}
			if got := outcomes([]Result{at}); at.Err != nil && (at.Value != nil || !errors.Is(at.Err, ErrValue)) || !strings.Contains(got, tt.want) || r.Parts != 8 ||
				i == 1 && r.Err != nil && !strings.Contains(got, `member "at": `) {
				t.Errorf("%v: %s, want %s", tt.values, got, tt.want)
			}
		}
	}
}

// One element that is no DTL leaves nothing of an array, and of what it is in.
func TestReadMomentsInArrays(t *testing.T) {
	p := oneBlock(decl{name: "grid", id: 9, typ: dataTypeDTL, inner: typeDTL, dims: []Dimension{{0, 2}, {0, 1}}}, decl{name: "s", id: 10, typ: 17, inner: typePump})
	p.types[typeDTL] = dtl()
	p.types[typePump] = []decl{{name: "row", id: 1, typ: dataTypeDTL, inner: typeDTL, dims: []Dimension{{0, 1}}}}
	p.setMoment("1.9.0.1", dtlValues(2026, 1, 1, 5, 0, 0, 0, 0))
	p.setMoment("1.9.1.1", dtlValues(2026, 13, 1, 5, 0, 0, 0, 0))
	p.setMoment("1.10.1.0.1", dtlValues(2026, 13, 1, 5, 0, 0, 0, 0))
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, "D1.grid", "D1.s", "D1.grid[0,0]")...)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results[:2] {
		if r.Value != nil || !errors.Is(r.Err, ErrValue) {
			t.Errorf("%d: %+v", i, r)
		}
	}
	if results[2].Value != time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) {
		t.Error(outcomes(results[2:]))
	}
}

// Every DTL is asked for in one request, as far as it fits. So are the parts of other
// variables with no such order.
func TestReadMomentsInOneRequest(t *testing.T) {
	p := pumps()
	for i := range 20 {
		p.types[typeOfBlock] = append(p.types[typeOfBlock], decl{name: fmt.Sprintf("m%d", i), id: uint32(100 + i), typ: 5})
		p.values[fmt.Sprintf("1.%d", 100+i)] = "00070001"
	}
	s, program := p.browsed(t)
	for _, tt := range []struct {
		before int
		want   []int
	}{{0, []int{8}}, {12, []int{20}}, {13, []int{13, 8}}, {20, []int{20, 8}}} {
		names := append(numbered(tt.before), "D1.at")
		if results, err := s.Read(t.Context(), variables(t, program, names...)...); err != nil || results[tt.before].Err != nil {
			t.Fatal(results, err)
		}
		var sizes []int
		log := p.requests()
		for _, r := range log[:len(log)-4] {
			sizes = append(sizes, len(strings.Fields(r)))
		}
		if !slices.Equal(sizes, tt.want) {
			t.Errorf("%d before it: %v, want %v", tt.before, sizes, tt.want)
		}
	}

	// By the octets: of addresses so long that six fit, a DTL is not kept together, and
	// of some that are a little shorter it is.
	address := func(steps int) *Variable {
		return &Variable{steps: slices.Repeat([]step{{member: &Member{ID: 1 << 30}}}, steps)}
	}
	for _, tt := range []struct {
		steps int
		want  [][]int
	}{{18, [][]int{{0}, {1, 2, 3, 4, 5, 6, 7, 8}}}, {25, [][]int{{0, 1, 2, 3, 4, 5}, {6, 7, 8}}}} {
		at := &Variable{moments: []int{0}}
		for range 8 {
			at.parts = append(at.parts, address(tt.steps))
		}
		if got, err := newReader(s, []*Variable{address(tt.steps), at}).batches(); err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%d octets: %v, %v; want %v", at.parts[0].address().Size(), got, err, tt.want)
		}
	}
}

// A part of a DTL is a variable like any other when it is read by itself, wherever it
// stands: what belongs together is known of the DTL only.
func TestReadPartsOfAMoment(t *testing.T) {
	p := pumps()
	s, program := p.browsed(t)
	v := variables(t, program, "D1.pump.on", "D1.at", "D1.ats")
	on, at := v[0], v[1].Parts()
	want := []any{uint16(2026), uint8(10), uint8(2), uint8(6), uint8(12), uint8(34), uint8(56), uint32(123456789)}
	read := func(what string, want []any, v ...*Variable) {
		t.Helper()
		results, err := s.Read(t.Context(), v...)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		for i, r := range results {
			if r.Err != nil || r.Value != want[i] || r.Parts != 0 {
				t.Errorf("%s: %d: %+v, want %v", what, i, r, want[i])
			}
		}
	}
	for i, part := range at {
		read(part.Name(), []any{true, want[i]}, on, part)
		for _, before := range []int{12, 13, 19, 20} { // around the end of a request
			all, values := append(slices.Repeat([]*Variable{on}, before), part), append(slices.Repeat([]any{true}, before), want[i])
			read(fmt.Sprintf("%d before %s", before, part.Name()), values, all...)
		}
	}
	read("the month before the year", []any{want[1], want[0]}, at[1], at[0])
	back, values := slices.Clone(at), slices.Clone(want)
	slices.Reverse(back)
	slices.Reverse(values)
	read("the other way round", values, back...)
	last := v[2].Parts()[8] // the year of the last of two
	read("the year of an element", []any{true, uint16(2262)}, on, last)
}

// The number of parts counts every address, also those of an array in a structure that
// was refused as a whole.
func TestReadPartsWithARefusedArray(t *testing.T) {
	p := pumps()
	p.values["1.9.1"] = "!" + vlq(0x8020AB001992FF01, false)
	p.values["1.9.1.0"], p.values["1.9.1.1"] = "000b0001", "000b0002"
	s, program := p.browsed(t)
	v := variables(t, program, "D1.pump", "D1.pump.row", "D1.pumps[1]")
	results, err := s.Read(t.Context(), v...)
	if err != nil || results[0].Err != nil || results[0].Parts != 4 || results[1].Parts != 2 || results[2].Parts != 3 {
		t.Fatalf("%+v, %v", results, err)
	}
	if row := results[0].Value.(Structure).Member("row"); !reflect.DeepEqual(row.Value, []uint16{1, 2}) || row.Parts != 0 {
		t.Errorf("%+v", row)
	}
	// Also when one of them has no value.
	p.change(func() { delete(p.values, "1.9.1.1") })
	results, err = s.Read(t.Context(), v[0])
	if err != nil || results[0].Parts != 4 || !isRefusal(results[0].Err) || !strings.Contains(results[0].Err.Error(), `1 of 3 parts have no value, the first: "D1.pump.row": `) ||
		!strings.Contains(results[0].Err.Error(), `1 of 2 parts have no value, the first: "D1.pump.row[1]": `) {
		t.Errorf("%+v, %v", results, err)
	}
}

// A name with a quotation mark in it cannot be given. A part with it would have the name
// of another variable.
func TestPartsWithAQuotationMark(t *testing.T) {
	const inner, deep = 0x92020001, 0x92030001
	p := oneBlock(decl{name: "s", id: 9, typ: 17, inner: inner}, decl{name: "t", id: 10, typ: 17, inner: deep}, decl{name: `q"`, id: 11, typ: 17, inner: deep})
	p.types[inner] = []decl{{name: `a"."b`, id: 1, typ: 5}, {name: "a", id: 2, typ: 17, inner: deep}}
	p.types[deep] = []decl{{name: "b", id: 1, typ: 5}, {name: "c.d", id: 2, typ: 5}}
	_, program := p.browsed(t)
	if v, err := program.Variable("D1.s"); v != nil || !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "quotation mark") {
		t.Errorf("%v, %v", v, err)
	}
	for _, name := range []string{`D1.q"`, `D1."q""`, `D1."q"".b`, `D1.s.a"`} { // nor can the name itself
		if v, err := program.Variable(name); v != nil || !errors.Is(err, ErrName) {
			t.Errorf("%s: %v, %v", name, v, err)
		}
	}
	for _, name := range []string{"D1.s.a", "D1.t"} { // what is beside it has its parts
		for _, part := range variables(t, program, name)[0].Parts() {
			if again, err := program.Variable(part.Name()); err != nil || addressText(again) != addressText(part) {
				t.Errorf("%s: %v", part.Name(), err)
			}
		}
	}
}

// When one part has no value there is none at all, and the error has each reason.
func TestReadPartsMissing(t *testing.T) {
	p := pumps()
	s, program := p.browsed(t)
	p.change(func() {
		p.values["1.10.0.1.3"] = "!c181d1d0808ba3ffc3"
		p.values["1.10.1.1.3"] = "000102"
		p.answered = func(r, payload string) string {
			if r == "92030001" {
				p.types[typeDrive][0].id = 7
				return p.payload(request{function: 0x04BB, payload: unhex("92030001")})
			}
			return payload
		}
	})
	results, err := s.Read(t.Context(), variables(t, program, "D1.pumps", "D1.matrix", "D1.pumps[1].row")...)
	if err != nil {
		t.Fatal(err)
	}
	r := results[0]
	if r.Value != nil || r.Parts != 6 || !isRefusal(r.Err) || !errors.Is(r.Err, ErrValue) || !errors.Is(r.Err, ErrStale) ||
		!strings.HasPrefix(r.Err.Error(), `4 of 6 parts have no value, the first: "D1.pumps[1].on": the CPU refused`) {
		t.Errorf("%+v", r)
	}
	if results[1].Err != nil || results[2].Err != nil {
		t.Errorf("the others: %s", outcomes(results[1:]))
	}
}

// A structure that has one member more or less is another one, also when those that were
// read are as they were. A variable in it is not.
func TestReadPartsStale(t *testing.T) {
	more := decl{name: "more", id: 77, typ: 5}
	for name, tt := range map[string]struct {
		change func(*plant)
		want   string
	}{
		"nothing":           {func(*plant) {}, ""},
		"another order":     {func(p *plant) { slices.Reverse(p.types[typePump]) }, ""},
		"more in it":        {func(p *plant) { p.types[typePump] = append(p.types[typePump], more) }, "a structure has 4 members, and not 3"},
		"more, deeper":      {func(p *plant) { p.types[typeDrive] = append(p.types[typeDrive], more) }, "a structure has 2 members, and not 1"},
		"less":              {func(p *plant) { p.types[typePump] = p.types[typePump][:2] }, `no member "row"`},
		"more in the block": {func(p *plant) { p.types[typeOfBlock] = append(p.types[typeOfBlock], more) }, ""},
		"more elements":     {func(p *plant) { p.types[typeOfBlock][1].dims[0].Count++ }, `the member "pumps" is another one`},
	} {
		t.Run(name, func(t *testing.T) {
			p := pumps()
			s, program := p.browsed(t)
			v := variables(t, program, "D1.pumps", "D1.pump.on")
			p.change(func() { tt.change(p) })
			results, err := s.Read(t.Context(), v...)
			if err != nil {
				t.Fatal(err)
			}
			got := results[0]
			if tt.want == "" && got.Err != nil || tt.want != "" && (got.Value != nil || got.Parts != 6 || !errors.Is(got.Err, ErrStale) || !strings.Contains(got.Err.Error(), tt.want)) {
				t.Errorf("%s; want %s", outcomes(results), tt.want)
			}
			if results[1].Value != true {
				t.Error(outcomes(results[1:]))
			}
		})
	}
}

// At AccessNone a refused array is not asked for by its elements. When something else
// is good, or the level is another one, it is.
func TestReadWholeArrayRefusedAtNoAccess(t *testing.T) {
	refusal := "!" + vlq(0x8020AB001992FF01, false)
	for name, tt := range map[string]struct {
		level string
		names []string
		want  []string
		login bool
	}{
		"no access":         {levelReply(4), []string{"D1.a", "D1.b"}, []string{"1.9 1.10", "level"}, true},
		"read access":       {levelReply(2), []string{"D1.a", "D1.b"}, []string{"1.9 1.10", "level", "1.9.0 1.9.1 1.10.0"}, false},
		"level not known":   {"", []string{"D1.a", "D1.b"}, []string{"1.9 1.10", "level", "1.9.0 1.9.1 1.10.0"}, false},
		"something is good": {levelReply(4), []string{"D1.a", "D1.x"}, []string{"1.9 1.11", "1.9.0 1.9.1"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := oneBlock(decl{name: "a", id: 9, typ: 5, dims: []Dimension{{0, 2}}}, decl{name: "b", id: 10, typ: 4, dims: []Dimension{{0, 1}}}, decl{name: "x", id: 11, typ: 5})
			p.values = map[string]string{"1.9": refusal, "1.10": refusal, "1.9.0": "00070001", "1.9.1": "00070002", "1.10.0": "000b0003", "1.11": "00070004"}
			p.level = tt.level
			s, program := p.browsed(t)
			results, err := s.Read(t.Context(), variables(t, program, tt.names...)...)
			if tt.login != errors.Is(err, ErrAuthenticationRequired) || !tt.login && err != nil || len(results) != 2 {
				t.Fatal(results, err)
			}
			want := tt.want
			if tt.login {
				if results[0].Parts != 0 || !errors.Is(results[0].Err, ErrAuthenticationRequired) {
					t.Error(outcomes(results))
				}
			} else {
				want = append(slices.Clone(want), described...)
				if results[0].Err != nil || results[0].Parts != 2 || results[1].Err != nil {
					t.Error(outcomes(results))
				}
			}
			if log := p.requests(); !slices.Equal(log, want) {
				t.Errorf("requests %q, want %q", log, want)
			}
		})
	}
}

// Read asks for elements within the limits only. What is over them keeps the refusal.
func TestReadWholeArrayRefusedLimits(t *testing.T) {
	refusal := "!" + vlq(0x8020AB001992FF01, false)
	row := func(name string, id, n uint32) decl {
		return decl{name: name, id: id, typ: 5, dims: []Dimension{{0, n}}}
	}
	p := oneBlock(row("long", 9, maxParts+1), row("most", 10, maxParts), decl{name: "x", id: 11, typ: 5})
	p.values["1.9"], p.values["1.10"], p.values["1.11"] = refusal, refusal, "00070001"
	for i := range maxParts {
		p.values[fmt.Sprintf("1.10.%d", i)] = fmt.Sprintf("0007%04x", i)
	}
	s, program := p.browsed(t)
	v := variables(t, program, "D1.long", "D1.most", "D1.most", "D1.most", "D1.most", "D1.x")
	results, err := s.Read(t.Context(), v...)
	if err != nil {
		t.Fatal(err)
	}
	if r := results[0]; !isRefusal(r.Err) || r.Parts != 0 || !strings.Contains(r.Err.Error(), "its elements are not asked for: a limit of this package is exceeded: more than 4096 parts") {
		t.Errorf("%+v", r)
	}
	for i := 1; i <= 3; i++ {
		if all, err := Value[[]int16](results[i]); err != nil || len(all) != maxParts || all[maxParts-1] != maxParts-1 || results[i].Parts != maxParts {
			t.Errorf("%d: %d elements, %d parts, %v", i, len(all), results[i].Parts, err)
		}
	}
	if r := results[4]; !isRefusal(r.Err) || r.Parts != 0 || !strings.Contains(r.Err.Error(), fmt.Sprintf("more than %d parts", maxReadVariables-6-3*maxParts)) {
		t.Errorf("%+v", r)
	}
	if results[5].Value != int16(1) {
		t.Error(outcomes(results[5:]))
	}
}

// An array without elements, which Browse does not give, has none to ask for: it keeps the
// refusal, and is not an empty value.
func TestReadWholeArrayRefusedWithoutElements(t *testing.T) {
	p := oneBlock(decl{name: "a", id: 9, typ: 5, dims: []Dimension{{0, 1}}}, decl{name: "x", id: 11, typ: 5})
	p.values["1.9"], p.values["1.11"] = "!"+vlq(0x8020AB001992FF01, false), "00070001"
	s, program := p.browsed(t)
	program.Blocks[0].Type.Members[0].Dimensions[0].Count = 0
	results, err := s.Read(t.Context(), variables(t, program, "D1.a", "D1.x")...)
	if err != nil || results[0].Value != nil || results[0].Parts != 0 || !isRefusal(results[0].Err) || !strings.Contains(results[0].Err.Error(), "an array without elements") {
		t.Errorf("%+v, %v", results, err)
	}
}

// The end of ctx while the elements are asked for, and while the level is.
func TestReadWholeArrayRefusedInterrupted(t *testing.T) {
	for _, at := range []string{"level", "1.9.0 1.9.1", "8a0e0001"} {
		t.Run(at, func(t *testing.T) {
			p := oneBlock(decl{name: "a", id: 9, typ: 5, dims: []Dimension{{0, 2}}})
			p.values = map[string]string{"1.9": "!" + vlq(0x8020AB001992FF01, false), "1.9.0": "00070001", "1.9.1": "00070002"}
			s, program := p.browsed(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			v := variables(t, program, "D1.a")
			returned := make(chan struct{})
			p.change(func() {
				p.answered = func(request, payload string) string {
					if request == at {
						cancel()
						<-returned // the reply comes too late
					}
					return payload
				}
			})
			results, err := s.Read(ctx, v...)
			close(returned)
			if !errors.Is(err, context.Canceled) {
				t.Fatal(results, err)
			}
			// As without an array: the first refusal is beside the end.
			if at == "level" && (len(results) != 1 || !isRefusal(results[0].Err) || !isRefusal(err)) || at != "level" && results != nil {
				t.Errorf("%+v, %v", results, err)
			}
		})
	}
}

// A Read of many parts has the limits of one of many variables.
func TestReadPartsLimits(t *testing.T) {
	p := oneBlock(decl{name: "most", id: 9, typ: 7, dims: []Dimension{{0, maxParts}}})
	s, program := p.browsed(t)
	v := variables(t, program, "D1.most")[0]
	most := slices.Repeat([]*Variable{v}, maxReadVariables/maxParts)
	if _, err := newReader(s, most).batches(); err != nil {
		t.Error(err)
	}
	if results, err := s.Read(t.Context(), append(most, v.Parts()[0])...); results != nil || !errors.Is(err, errTooMuch) {
		t.Error(len(results), err)
	}
	// They are not put together before it is known that they are too many.
	if r := newReader(s, slices.Repeat(most, 1000)); len(r.variables) > maxReadVariables+maxParts {
		t.Error(len(r.variables))
	}
	if log := p.requests(); len(log) != 0 {
		t.Errorf("%d requests", len(log))
	}
}

// The number of elements of all dimensions may have more than 64 bits, or be 0 in 64.
func TestPartsOfHugeArrays(t *testing.T) {
	for name, dims := range map[string][]Dimension{
		"0 in 64 bits": {{0, 1 << 16}, {0, 1 << 16}, {0, 1 << 16}, {0, 1 << 16}},
		"1 in 64 bits": {{0, 641}, {0, 6700417}, {0, 1<<32 - 1}, {0, 641}, {0, 6700417}, {0, 1<<32 - 1}},
		"4,097":        {{0, 17}, {0, 241}},
	} {
		p := oneBlock(decl{name: "a", id: 9, typ: 7, dims: []Dimension{{0, 1}}})
		_, program := p.browsed(t)
		program.Blocks[0].Type.Members[0].Dimensions = dims
		if v, err := program.Variable("D1.a"); v != nil || !errors.Is(err, ErrLimit) {
			t.Errorf("%s: %v, %v", name, v, err)
		}
	}
}

// However much a CPU declares on the way to few values, and however long its names are,
// the parts take little.
func TestPartsAllocations(t *testing.T) {
	const levels = maxTypeDepth - 1
	deep := &Type{ID: 1, Members: []Member{{Name: "x", ID: 1, DataType: 5}}}
	for i := range uint32(levels - 1) {
		deep = &Type{ID: 2 + i, Members: []Member{{Name: "s", ID: 1, DataType: 17, Struct: deep, Dimensions: []Dimension{{0, 1}}}}}
	}
	deeper := &Type{ID: 99, Members: []Member{{Name: "s", ID: 1, DataType: 17, Struct: deep}}}
	oneMore := &Type{ID: 1, Members: []Member{{Name: "a", ID: 1, DataType: 7, Dimensions: []Dimension{{0, maxParts}}}, {Name: "x", ID: 2, DataType: 5}}}
	long := &Type{ID: 1, Members: []Member{{Name: strings.Repeat("x", 60000), ID: 1, DataType: 5}}}
	wide := &Type{ID: 1, Members: make([]Member, 1<<19)}
	self := &Type{ID: 1, Members: []Member{{Name: "s", ID: 1, DataType: 17}}}
	self.Members[0].Struct = self
	for name, tt := range map[string]struct {
		in    *Type
		count uint32
		want  error
	}{
		"deep":           {deep, maxParts, nil},
		"one too deep":   {deeper, 1, ErrLimit},
		"one too many":   {oneMore, 1, ErrLimit},
		"long names":     {long, maxParts, ErrLimit},
		"many members":   {wide, 1, ErrLimit},
		"many elements":  {long, 1<<32 - 1, ErrLimit},
		"a type in self": {self, 1, ErrLimit},
	} {
		t.Run(name, func(t *testing.T) {
			program := &Program{Blocks: []Block{{ID: 0x8A0E0001, Name: "D1", Type: &Type{ID: typeOfBlock, Members: []Member{
				{Name: "a", ID: 9, DataType: 17, Struct: tt.in, Dimensions: []Dimension{{0, tt.count}}}}}}}}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			v, err := program.Variable("D1.a")
			runtime.ReadMemStats(&after)
			if !errors.Is(err, tt.want) || tt.want == nil && len(v.Parts()) != maxParts {
				t.Errorf("%v", err)
			}
			if octets := after.TotalAlloc - before.TotalAlloc; octets > 64<<20 {
				t.Errorf("%d octets", octets)
			}
		})
	}
}

// The limits are for one Read too: many refused arrays, deep in structures and with long
// names, take little, and so do their errors. A name is made when an error is printed.
func TestReadRefusedArraysAllocations(t *testing.T) {
	const levels, arrays, elements = maxTypeDepth - 1, 273, 60
	name := strings.Repeat("x", 60000)
	in := &Type{ID: 1, Members: []Member{{Name: name, ID: 1, DataType: 5, Dimensions: []Dimension{{-1, elements}}}}}
	path := "D1"
	for i := range uint32(levels - 1) {
		in = &Type{ID: 2 + i, Members: []Member{{Name: "s", ID: 1, DataType: 17, Struct: in}}}
		path += ".s"
	}
	program := &Program{Blocks: []Block{{ID: 0x8A0E0001, Name: "D1", Type: in}}}
	v, err := program.Variable(path + "." + name)
	if err != nil {
		t.Fatal(err)
	}
	refusal := refusedItem(1)
	all := make([]Result, arrays)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := range all {
		array, err := v.byElements(maxReadVariables)
		if err != nil {
			t.Fatal(err)
		}
		all[i] = array.together(slices.Repeat([]Result{{Err: refusal}}, elements))
	}
	runtime.ReadMemStats(&after)
	if octets := after.TotalAlloc - before.TotalAlloc; octets > 32<<20 {
		t.Errorf("%d octets", octets)
	}
	if text := all[0].Err.Error(); !strings.Contains(text, `60 of 60 parts have no value, the first: "`+path+"."+name+`[-1]": the CPU refused`) || !isRefusal(all[0].Err) {
		t.Error(text[:100], text[len(text)-200:])
	}
}

// Whatever a CPU declares, the parts of it have values of the types that the whole has.
func FuzzParts(f *testing.F) {
	f.Add([]byte{17, 0, 2, 5, 1, 3, 67, 0, 14, 0})
	f.Add([]byte{17, 2, 2, 1, 2, 19, 0})
	f.Add([]byte{67, 1, 5, 2, 20, 0})
	f.Fuzz(func(t *testing.T, in []byte) {
		take := func() (b byte) {
			if len(in) > 0 {
				b, in = in[0], in[1:]
			}
			return b
		}
		types := uint32(0)
		var typeOf func(depth int, moment bool) *Type
		member := func(depth, i int) Member {
			m := Member{Name: fmt.Sprintf("m.%d", i), ID: uint32(i + 1), DataType: DataType(take()), Length: 3}
			for range take() % 4 {
				m.Dimensions = append(m.Dimensions, Dimension{int32(int8(take())), uint32(take() % 5)})
			}
			if m.DataType == 17 || m.DataType == dataTypeDTL {
				m.Struct = typeOf(depth+1, m.DataType == dataTypeDTL && take() < 200)
			}
			return m
		}
		typeOf = func(depth int, moment bool) *Type {
			types++
			r := &Type{ID: types}
			if moment {
				for i, m := range momentMembers {
					r.Members = append(r.Members, Member{Name: m.name, ID: uint32(i), DataType: m.typ})
				}
				return r
			}
			if depth < 40 {
				for i := range take() % 4 {
					r.Members = append(r.Members, member(depth, int(i)))
				}
			}
			return r
		}
		program := &Program{Blocks: []Block{{ID: 0x8A0E0001, Name: "D1", Type: &Type{Members: []Member{member(0, 0)}}}}}
		v, err := program.Variable(`D1."m.0"`)
		if err != nil {
			if v != nil || !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrLimit) {
				t.Fatal(v, err)
			}
			return
		}
		if v.parts == nil {
			return
		}
		if len(v.parts) == 0 || len(v.parts) > maxParts {
			t.Fatalf("%d parts", len(v.parts))
		}
		results := make([]Result, len(v.parts))
		for i, part := range v.parts {
			again, err := program.Variable(part.name)
			if err != nil || addressText(again) != addressText(part) {
				t.Fatalf("%s: %v", part.name, err)
			}
			if results[i].Value == nil {
				results[i].Value = reflect.Zero(part.form.value).Interface()
			}
			if slices.Contains(v.moments, i) && take() < 200 { // the year of a moment that exists
				for k, n := range []any{uint16(2000), uint8(1 + take()%12), uint8(1 + take()%28), take(), take() % 24, take() % 60, take() % 60, uint32(take())} {
					results[i+k].Value = n
				}
			}
		}
		for i, part := range v.parts { // what was set ahead is not lost
			if reflect.TypeOf(results[i].Value) != part.form.value {
				t.Fatalf("%s has a %T", part.name, results[i].Value)
			}
		}
		got := v.together(results)
		if got.Err == nil && reflect.TypeOf(got.Value) != v.shape.typ || got.Err != nil && (got.Value != nil || !errors.Is(got.Err, ErrValue)) || got.Parts != len(v.parts) {
			t.Fatalf("%+v", got)
		}
	})
}

// A DTL is the moment that its numbers say, or none.
func FuzzMoment(f *testing.F) {
	f.Add(uint16(2026), uint8(10), uint8(2), uint8(6), uint8(12), uint8(34), uint8(56), uint32(123456789))
	f.Add(uint16(2026), uint8(2), uint8(30), uint8(6), uint8(24), uint8(60), uint8(60), uint32(1e9))
	f.Fuzz(func(t *testing.T, year uint16, month, day, weekday, hour, minute, second uint8, nano uint32) {
		at, err := moment(Structure{{"", year}, {"", month}, {"", day}, {"", weekday}, {"", hour}, {"", minute}, {"", second}, {"", nano}})
		if err != nil {
			if !at.IsZero() || !errors.Is(err, ErrValue) {
				t.Error(at, err)
			}
			return
		}
		if at.Year() != int(year) || at.Month() != time.Month(month) || at.Day() != int(day) || at.Hour() != int(hour) || at.Minute() != int(minute) ||
			at.Second() != int(second) || at.Nanosecond() != int(nano) || at.UnixNano() < 0 {
			t.Errorf("%v of %d, %d, %d, %d, %d, %d, %d", at, year, month, day, hour, minute, second, nano)
		}
	})
}
