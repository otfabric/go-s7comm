// SPDX-License-Identifier: MIT

package plus

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// The types of the areas.
const (
	typeInputs, typeOutputs, typeMemory = 0x90010000, 0x90020000, 0x90030000
	typeCounters, typeTimers            = 0x90060000, 0x90050000
)

// tagged is a plant with tags in the areas, one with a structure, and the data block D1.
func tagged() *plant {
	const inner = 0x92020001
	p := oneBlock(decl{name: "x", id: 9, typ: 5})
	p.types[inner] = []decl{{name: "y", id: 1, typ: 5}}
	p.types[typeInputs] = []decl{{name: "Start", id: 9, typ: 1}}
	p.types[typeOutputs] = []decl{{name: "Lamp", id: 9, typ: 2}}
	p.types[typeMemory] = []decl{
		{name: "Alarm", id: 9, typ: 1}, {name: "Level.1", id: 1, typ: 5},
		{name: "Row", id: 11, typ: 4, dims: []Dimension{{0, 2}}}, {name: "Pumps", id: 12, typ: 17, inner: inner, dims: []Dimension{{1, 2}}},
		{name: "Text", id: 13, typ: dataTypeString, length: 2},
	}
	p.types[typeCounters] = []decl{{name: "C1", id: 9, typ: 28}}
	p.types[typeTimers] = []decl{{name: "T1", id: 9, typ: 29}}
	p.values = map[string]string{
		"1.9": "0007 0005", "area80.9": "0001 01", "area81.9": "000a 81", "area82.9": "0001 00", "area82.1": "0007 fff9",
		"area82.11": "100b 02 0001 0002", "area82.11.1": "000b 0002", "area82.12.1.1.1": "0007 0003", "area82.13": "1002 04 02 01 41 00",
	}
	return p
}

// A tag has the sub-area of the areas in its address, and its area as the block. The
// plant refuses every other one. The types of the areas are asked for again after the
// values, and nothing else of them: an area has no other name and no other type.
func TestReadTags(t *testing.T) {
	p := tagged()
	s, program := p.browsed(t)
	names := []string{"inputs.Start", "outputs.Lamp", "bit memory.Alarm", `"bit memory"."Level.1"`, "bit memory.Row", "bit memory.Row[1]",
		"bit memory.Pumps[2].y", "bit memory.Text", "D1.x"}
	results, err := s.Read(t.Context(), variables(t, program, names...)...)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outcomes(results), "bool true; uint8 129; bool false; int16 -7; []uint16 [1 2]; uint16 2; int16 3; string A; int16 5"; got != want {
		t.Errorf("%s; want %s", got, want)
	}
	want := []string{"area80.9 area81.9 area82.9 area82.1 area82.11 area82.11.1 area82.12.1.1.1 area82.13 1.9",
		"8a0e0001", "1.1", "90010000", "90020000", "90030000", "92020001", "92000001"}
	if log := p.requests(); !slices.Equal(log, want) {
		t.Errorf("requests %q, want %q", log, want)
	}
}

// Each tag has its own outcome.
func TestReadTagsRefused(t *testing.T) {
	p := tagged()
	s, program := p.browsed(t)
	p.change(func() {
		p.values["area81.9"] = "!c181d1d0808ba3ffc3"
		p.values["area82.1"] = "0003 0001"
	})
	results, err := s.Read(t.Context(), variables(t, program, "inputs.Start", "outputs.Lamp", `bit memory."Level.1"`)...)
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Value != true || !isRefusal(results[1].Err) || !errors.Is(results[2].Err, ErrValue) {
		t.Error(outcomes(results))
	}
}

// A tag table that was changed after Browse.
func TestReadTagsStale(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*plant)
		want   string
	}{
		"the address of a tag":  {func(p *plant) { p.types[typeMemory][0].id = 14 }, `the member "Alarm" is another one`},
		"the type of a tag":     {func(p *plant) { p.types[typeMemory][0].typ = 40 }, `the member "Alarm" is another one`},
		"a tag that is gone":    {func(p *plant) { p.types[typeMemory][0].name = "Alert" }, `no member "Alarm"`},
		"no tag any more":       {func(p *plant) { delete(p.types, typeMemory) }, "the CPU refused Explore"},
		"nothing of this area":  {func(p *plant) { p.types[typeInputs][0].id = 14 }, ""},
		"the name of the block": {func(p *plant) { p.names[1] = "D2" }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := tagged()
			s, program := p.browsed(t)
			p.change(func() { tt.change(p) })
			results, err := s.Read(t.Context(), variables(t, program, "bit memory.Alarm")...)
			if err != nil {
				t.Fatal(err)
			}
			if got := results[0]; tt.want == "" && got.Value != false || tt.want != "" && (!errors.Is(got.Err, ErrStale) || got.Value != nil || !strings.Contains(got.Err.Error(), tt.want)) {
				t.Errorf("%s; want %s", outcomes(results), tt.want)
			}
		})
	}
}

// A data block may have the name of an area. The name then means the block, also when
// nothing of it can be read.
func TestVariableNameOfAnArea(t *testing.T) {
	p := tagged()
	p.names[1] = "inputs"
	_, program := p.browsed(t)
	if got := addressText(variables(t, program, "inputs.x")[0]); got != "8A0E0001.9" {
		t.Error(got)
	}
	if _, err := program.Variable("inputs.Start"); !errors.Is(err, ErrName) {
		t.Error(err)
	}
	program.Blocks[0].Type, program.Blocks[0].Err = nil, ErrNoType
	if _, err := program.Variable("inputs.Start"); !errors.Is(err, ErrNoType) {
		t.Error(err)
	}
	if got := addressText(variables(t, program, "outputs.Lamp")[0]); got != "00000051.9" {
		t.Error(got)
	}
}
