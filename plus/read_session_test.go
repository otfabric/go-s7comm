// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// ints is a plant whose block D1 has n members m0, m1 and so on of type Int,
// with the values 0, 1 and so on. Their numbers begin with 100.
func ints(n int) *plant {
	p := oneBlock()
	for i := range n {
		p.types[typeOfBlock] = append(p.types[typeOfBlock], decl{name: fmt.Sprintf("m%d", i), id: uint32(100 + i), typ: 5})
		p.values[fmt.Sprintf("1.%d", 100+i)] = fmt.Sprintf("0007%04x", i)
	}
	return p
}

// numbered returns the names of the first n members of ints.
func numbered(n int) (names []string) {
	for i := range n {
		names = append(names, fmt.Sprintf("D1.m%d", i))
	}
	return names
}

// What describes the block again, after the values.
var described = []string{"8a0e0001", "1.1", "92000001"}

func TestReadRequests(t *testing.T) {
	p := ints(45)
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, numbered(45)...)...)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if r.Err != nil || r.Value != int16(i) {
			t.Errorf("%d: %v, %v", i, r.Value, r.Err)
		}
	}
	var sizes []int
	log := p.requests()
	for _, items := range log[:max(len(log)-3, 0)] {
		sizes = append(sizes, len(strings.Fields(items)))
	}
	if !slices.Equal(sizes, []int{20, 20, 5}) || !slices.Equal(log[len(log)-3:], described) {
		t.Errorf("requests: %q", log)
	}

	// None at all, and what no Program made.
	if results, err := s.Read(t.Context()); len(results) != 0 || err != nil {
		t.Error(results, err)
	}
	results, err = s.Read(t.Context(), nil, &Variable{})
	if err != nil || len(results) != 2 || !errors.Is(results[0].Err, ErrName) || !errors.Is(results[1].Err, ErrName) {
		t.Error(results, err)
	}
	if log := p.requests(); len(log) != 0 {
		t.Errorf("requests: %q", log)
	}

	// The same one twice, with others between them.
	v := variables(t, program, "D1.m7", "D1.m1")
	results, err = s.Read(t.Context(), v[0], nil, v[1], v[0])
	if err != nil || results[0].Value != int16(7) || results[1].Err == nil || results[2].Value != int16(1) || results[3].Value != int16(7) {
		t.Error(outcomes(results), err)
	}
	if log := p.requests(); !slices.Equal(log, append([]string{"1.107 1.101 1.107"}, described...)) {
		t.Errorf("requests: %q", log)
	}
}

// Blocks and types are described once for all variables, and only those that
// are on the way to one.
func TestReadDescribesOnce(t *testing.T) {
	const inner, other = 0x92020001, 0x92030001
	p := oneBlock(decl{name: "a", id: 9, typ: 17, inner: inner}, decl{name: "b", id: 10, typ: 17, inner: inner}, decl{name: "c", id: 11, typ: 17, inner: other})
	p.types[inner] = []decl{{name: "x", id: 1, typ: 5}, {name: "y", id: 2, typ: 5}}
	p.types[other] = p.types[inner]
	p.names[2], p.kinds[2] = "D2", typeOfBlock
	for _, item := range []string{"1.9.1", "1.9.2", "1.10.1", "2.9.1"} {
		p.values[item] = "0007 0001"
	}
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, "D1.a.x", "D1.a.y", "D1.b.x", "D2.a.x", "D2.c.x")...)
	if got, want := outcomes(results), strings.Repeat("int16 1; ", 4)+"(the CPU refused GetMultiVariables with return value 0xC1D1D08002D0FFC3 (code -61))"; err != nil || !strings.HasPrefix(got, want[:60]) || !strings.Contains(got, "(code -61)") {
		t.Error(got, err)
	}
	if log, want := p.requests(), []string{"1.9.1 1.9.2 1.10.1 2.9.1 2.11.1", "8a0e0001", "8a0e0002", "1.1 2.1", "92000001", "92020001"}; !slices.Equal(log, want) {
		t.Errorf("requests %q, want %q", log, want)
	}
}

// manyBlocks is a plant with n data blocks, each with a type of its own and the variable x.
func manyBlocks(n int) (*plant, []string) {
	p := &plant{names: map[byte]string{}, kinds: map[byte]uint32{}, types: map[uint32][]decl{}, values: map[string]string{}}
	var names []string
	for i := range byte(n) {
		kind := uint32(typeOfBlock) + uint32(i)
		p.names[i+1], p.kinds[i+1], p.types[kind] = fmt.Sprintf("D%d", i+1), kind, []decl{{name: "x", id: 9, typ: 5}}
		p.values[fmt.Sprintf("%d.9", i+1)] = fmt.Sprintf("0007%04x", i+1)
		names = append(names, fmt.Sprintf("D%d.x", i+1))
	}
	return p, names
}

// The types of the blocks are asked for together, 20 in a request. That takes nothing
// from the check: each answer comes after the values, and each block has its own.
func TestReadTypesOfBlocksTogether(t *testing.T) {
	kinds := func(log []string) (sizes []int) {
		for _, r := range log {
			if strings.HasSuffix(r, ".1") {
				sizes = append(sizes, len(strings.Fields(r)))
			}
		}
		return sizes
	}
	tests := []struct {
		name   string
		blocks int
		change func(p *plant)
		sizes  []int
		stale  map[int]string
	}{
		{"45 blocks", 45, func(*plant) {}, []int{20, 20, 5}, nil},
		{"21 blocks", 21, func(*plant) {}, []int{20, 1}, nil},
		{"one with another type", 3, func(p *plant) { p.kinds[2] = p.kinds[1] }, []int{3}, map[int]string{1: "type 0x92000001, and not 0x92000002"}},
		{"one refused", 3, func(p *plant) { p.values["2.1"] = "!c181d1d0808ba3ffc3" }, []int{3}, map[int]string{1: "refused GetMultiVariables"}},
		{"one not answered", 3, func(p *plant) { p.values["3.1"] = "" }, []int{3}, map[int]string{2: "neither a value nor an error"}},
		{"one that is gone", 3, func(p *plant) { delete(p.names, 1) }, []int{2}, map[int]string{0: "refused Explore"}},
		{"all refused together", 3, func(p *plant) {
			p.reply = func(items []string) (string, bool) { return refused, len(items) == 3 && items[0] == "1.1" }
		}, []int{3, 1, 1, 1}, nil},
		{"one that spoils the reply", 3, func(p *plant) { p.values["2.1"] = "0017 00000001 00" }, []int{3, 1, 1, 1}, map[int]string{1: "unexpected S7commPlus data"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, names := manyBlocks(tt.blocks)
			s, program := p.browsed(t)
			v := variables(t, program, names...)
			p.change(func() { tt.change(p) })
			results, err := s.Read(t.Context(), v...)
			if err != nil {
				t.Fatal(err)
			}
			for i, r := range results {
				if want := tt.stale[i]; want == "" && r.Value != int16(i+1) || want != "" && (r.Value != nil || !errors.Is(r.Err, ErrStale) || !strings.Contains(r.Err.Error(), want)) {
					t.Errorf("%s: %s; want %q", names[i], outcomes(results[i:i+1]), want)
				}
			}
			if got := kinds(p.requests()); !slices.Equal(got, tt.sizes) {
				t.Errorf("requests with %v types, want %v", got, tt.sizes)
			}
		})
	}

	// The end of ctx in that request, and in one for a single block after it.
	for _, at := range []string{"1.1 2.1 3.1", "2.1"} {
		p, names := manyBlocks(3)
		s, program := p.browsed(t)
		v := variables(t, program, names...)
		ctx, cancel := context.WithCancel(t.Context())
		returned := make(chan struct{})
		p.change(func() {
			p.reply = func(items []string) (string, bool) {
				return refused, at == "2.1" && len(items) == 3 && items[0] == "1.1"
			}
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
		if results != nil || !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v, %v", at, results, err)
		}
		cancel()
	}
}

// A request has 900 octets at most.
func TestReadLongRequests(t *testing.T) {
	const depth = 19
	p := oneBlock(decl{name: "x", id: 1 << 30, typ: 17, inner: 0x92020000})
	item := "1.1073741824"
	for i := range uint32(depth) {
		d := decl{name: "x", id: 1 << 30, typ: 17, inner: 0x92020001 + i, dims: []Dimension{{0, 2}}}
		if i == depth-1 {
			d = decl{name: "x", id: 1 << 30, typ: 5}
		}
		p.types[0x92020000+i] = []decl{d}
		if item += ".1073741824"; i < depth-1 {
			item += ".1.1"
		}
	}
	p.values[item] = "0007 0005"
	s, program := p.browsed(t)
	v := variables(t, program, "D1.x"+strings.Repeat(".x[1]", depth-1)+".x")[0]
	size := v.address().Size()
	fit := (maxRequestOctets - wire.ReadOverhead) / size
	results, err := s.Read(t.Context(), slices.Repeat([]*Variable{v}, fit+1)...)
	if err != nil || outcomes(results) != strings.Repeat("int16 5; ", fit)+"int16 5" {
		t.Fatal(outcomes(results), err)
	}
	// One more would fit if the request had nothing else in it.
	if fit != maxRequestOctets/size-1 || p.longest > maxRequestOctets || p.longest < maxRequestOctets-size {
		t.Errorf("%d variables of %d octets in %d", fit, size, p.longest)
	}
	log := p.requests()
	if fit >= maxRequestVariables || len(strings.Fields(log[0])) != fit || len(strings.Fields(log[1])) != 1 {
		t.Errorf("%d variables fit: %q", fit, log)
	}
}

// How many requests a CPU can cause that refuses all of them: one for each
// request that has several variables, one for each variable alone, and one for the
// access level.
func TestReadRequestsOfARefusingCPU(t *testing.T) {
	p := ints(45)
	s, program := p.browsed(t)
	p.change(func() { p.reply = func([]string) (string, bool) { return refused, true } })
	results, err := s.Read(t.Context(), variables(t, program, numbered(45)...)...)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if refused := (*RefusedError)(nil); r.Value != nil || !errors.As(r.Err, &refused) {
			t.Error(r)
		}
	}
	if log := p.requests(); len(log) != 3+45+1 || log[48] != "level" {
		t.Errorf("%d requests: %q", len(log), log)
	}

	// The numbers in the README. The address of the second one is so long that
	// two of them fit into a request, which is the worst.
	short := variables(t, program, "D1.m0")[0]
	long := &Variable{steps: slices.Repeat([]step{{member: &Member{ID: 1 << 30}, index: 1 << 30, hasIndex: true}}, 32), form: short.form}
	for _, tt := range []struct {
		v    *Variable
		want int
	}{{short, 17204}, {long, 24576}} {
		all, err := newReader(s, slices.Repeat([]*Variable{tt.v}, maxReadVariables)).batches()
		if got := len(all) + maxReadVariables; err != nil || got != tt.want {
			t.Errorf("%d requests, %v; want %d", got, err, tt.want)
		}
	}
}

// Large values, and the limits of one Read.
func TestReadLimits(t *testing.T) {
	const half = maxValueOctets / 2
	array := func(name string, id, octets uint32) decl {
		return decl{name: name, id: id, typ: 2, dims: []Dimension{{0, octets}}}
	}
	p := oneBlock(array("whole", 9, maxValueOctets), array("half", 10, half), array("rest", 11, half+1))
	for item, n := range map[string]int{"1.9": maxValueOctets, "1.10": half, "1.11": half + 1} {
		p.values[item] = "100a" + vlq(uint64(n), false) + strings.Repeat("ab", n)
	}
	s, program := p.browsed(t)
	v := variables(t, program, "D1.half", "D1.half", "D1.half", "D1.rest", "D1.whole")
	results, err := s.Read(t.Context(), v...)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if b, err := Value[[]byte](r); err != nil || len(b) != v[i].form.size || slices.ContainsFunc(b, func(o byte) bool { return o != 0xAB }) {
			t.Errorf("%d: %d octets, %v", i, len(b), err)
		}
	}
	if log := p.requests(); !slices.Equal(log[:4], []string{"1.10 1.10", "1.10", "1.11", "1.9"}) {
		t.Errorf("requests: %q", log)
	}

	moment := int(reflect.TypeFor[time.Time]().Size()) // 24, or 20 with 32 bits
	for typ, want := range map[DataType]int{1: 1, 8: 4, 9: moment, 12: 8, 14: moment, 19: 12, 61: 4, 62: 36, 66: moment, 11: 8} {
		if f, _ := formOf(typ, 10); f.kept != want {
			t.Errorf("%s takes %d octets, want %d", typ, f.kept, want)
		}
	}
	whole, one := v[4], variables(t, ints(1).program(t), "D1.m0")[0]
	for name, tt := range map[string]struct {
		variables []*Variable
		good      bool
	}{
		"the most octets":   {slices.Repeat([]*Variable{whole}, maxReadOctets/maxValueOctets), true},
		"too many octets":   {append(slices.Repeat([]*Variable{whole}, maxReadOctets/maxValueOctets), one), false},
		"the most numbers":  {slices.Repeat([]*Variable{one}, maxReadVariables), true},
		"too many of them":  {slices.Repeat([]*Variable{one}, maxReadVariables+1), false},
		"too many, not one": {make([]*Variable, maxReadVariables+1), false},
	} {
		_, err := newReader(s, tt.variables).batches()
		if (err == nil) != tt.good || err != nil && !errors.Is(err, errTooMuch) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A date takes 2 octets in a reply, and many more here.
	dates, _ := arrayFormOf(9, 1<<18)
	date := &Variable{steps: []step{{member: &Member{}}}, form: dates}
	if _, err := newReader(s, []*Variable{date, date}).batches(); err != nil || dates.kept != moment<<18 {
		t.Error(dates.kept, err)
	}
	if _, err := newReader(s, []*Variable{date, date, date, date}).batches(); !errors.Is(err, errTooMuch) {
		t.Error(err)
	}
	p.requests()
	if results, err := s.Read(t.Context(), slices.Repeat([]*Variable{whole}, 17)...); results != nil || !errors.Is(err, ErrLimit) {
		t.Error(len(results), err)
	}
	if log := p.requests(); len(log) != 0 || s.Err() != nil {
		t.Errorf("requests %q, session %v", log, s.Err())
	}
}

// program returns what Browse finds.
func (p *plant) program(t *testing.T) *Program {
	_, program := p.browsed(t)
	return program
}

// What goes wrong with one variable stays with it.
func TestReadOutcomes(t *testing.T) {
	const (
		tail  = " 05 00000000"
		good  = "00 01 0007 0000 02 0007 0001 03 0007 0002 00 00" + tail
		m0    = "int16 0"
		m1    = "int16 1"
		m2    = "int16 2"
		all   = "1.100 1.101 1.102"
		again = "1.100|1.101|1.102"
	)
	tests := []struct {
		name   string
		value  string // of m1
		reply  string // to the request for all, when it is not to be as usual
		want   []string
		single bool // whether each is asked for alone
	}{
		{"good", "0007 0001", "", []string{m0, m1, m2}, false},
		{"refused", "!c181d1d0808ba3ffc3", "", []string{m0, "(the CPU refused GetMultiVariables with return value 0x", m2}, false},
		{"no answer", "", "", []string{m0, "(unexpected S7commPlus data: neither a value nor an error)", m2}, false},
		{"another type", "0003 0001", "", []string{m0, "(not a value of the type of the variable: Int came as", m2}, false},
		{"a value that is not understood", "0017 00000001 00", "", []string{m0, "(unexpected S7commPlus data: ", m2}, true},
		{"an array that is not understood", "1008 01 01", "", []string{m0, "(unexpected S7commPlus data: ", m2}, true},
		{"refused as a whole", "0007 0001", refused, []string{m0, m1, m2}, true},
		{"refused, and one refuses all", "!c08895b080e6a5fff4", refused, []string{m0, "(the CPU refused GetMultiVariables", m2}, true},
		{"a return value and no error", "0007 0001", "9089f0808082b48013" + good[2:], []string{m0, m1, m2}, true},
		{"cut off", "0007 0001", strings.ReplaceAll(good, " ", "")[:20], []string{m0, m1, m2}, true},
		{"one too many", "0007 0001", "00 04 0007 0003 00 00" + tail, []string{m0, m1, m2}, true},
		{"nothing", "0007 0001", "", []string{m0, m1, m2}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := ints(3)
			p.values["1.101"] = strings.ReplaceAll(tt.value, " ", "")
			if tt.reply != "" {
				p.reply = func(items []string) (string, bool) { return tt.reply, len(items) == 3 }
			}
			s, program := p.browsed(t)
			results, err := s.Read(t.Context(), variables(t, program, numbered(3)...)...)
			if err != nil || s.Err() != nil {
				t.Fatal(err, s.Err())
			}
			for i, r := range results {
				if got := outcomes([]Result{r}); !strings.HasPrefix(got, tt.want[i]) {
					t.Errorf("m%d: %s; want %s", i, got, tt.want[i])
				}
			}
			want := []string{all}
			if tt.single {
				want = append(want, strings.Split(again, "|")...)
			}
			if log := p.requests(); !slices.Equal(log, append(want, described...)) {
				t.Errorf("requests: %q", log)
			}
		})
	}

	// Without a single value, nothing has to be described.
	p := ints(3)
	p.values = map[string]string{}
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, numbered(3)...)...)
	if err != nil || strings.Count(outcomes(results), "code -61") != 3 {
		t.Error(outcomes(results), err)
	}
	if log := p.requests(); !slices.Equal(log, []string{all, "level"}) {
		t.Errorf("requests: %q", log)
	}
	if refused := (*RefusedError)(nil); !errors.As(results[0].Err, &refused) || refused.Return&0xFFFF != 0xFFC3 || refused.Request != "GetMultiVariables" {
		t.Errorf("%+v", results[0].Err)
	}
}

// The program of the CPU changes between Browse and Read, and what is there
// after that has a value of the same type for each address.
func TestReadStale(t *testing.T) {
	const inner, other = 0x92020001, 0x92030001
	member := func(p *plant, kind uint32, i int) *decl { return &p.types[kind][i] }
	tests := []struct {
		name   string
		change func(*plant)
		x, y   string // the errors of D1.s[1].x and D1.y, or "" for the value
	}{
		{"nothing", func(*plant) {}, "", ""},
		{"a member that is not read", func(p *plant) { member(p, inner, 1).id = 77 }, "", ""},
		{"settings", func(p *plant) { member(p, typeOfBlock, 1).flags = 0x80 }, "", ""},
		{"another order", func(p *plant) { slices.Reverse(p.types[typeOfBlock]) }, "", ""},
		{"name of the block", func(p *plant) { p.names[1] = "D7" }, `name "D7", and not "D1"`, `name "D7", and not "D1"`},
		{"type of the block", func(p *plant) { p.kinds[1] = 0x92000002; p.types[0x92000002] = p.types[typeOfBlock] },
			"type 0x92000002, and not 0x92000001", "type 0x92000002, and not 0x92000001"},
		{"no type of the block", func(p *plant) { p.kinds[1] = 0 }, "type 0x00000000, and not", "type 0x00000000, and not"},
		{"no block", func(p *plant) { delete(p.names, 1) }, "refused Explore", "refused Explore"},
		{"no type", func(p *plant) { delete(p.types, typeOfBlock) }, "refused Explore", "refused Explore"},
		{"number of a member", func(p *plant) { member(p, typeOfBlock, 1).id = 77 }, "", `member "y" is another one`},
		{"name of a member", func(p *plant) { member(p, typeOfBlock, 1).name = "z" }, "", `no member "y"`},
		{"names that change places", func(p *plant) {
			member(p, typeOfBlock, 1).name, member(p, typeOfBlock, 2).name = "z", "y"
		}, "", `member "y" is another one`},
		{"type of a member", func(p *plant) { member(p, typeOfBlock, 1).typ = 4 }, "", `member "y" is another one`},
		{"a member that is not understood", func(p *plant) { member(p, typeOfBlock, 1).typ = 254 }, "", "a member of an unknown type"},
		{"a name twice", func(p *plant) { member(p, typeOfBlock, 2).name = "y" }, "", "the name or the number of another one"},
		{"a member less", func(p *plant) { p.types[typeOfBlock] = p.types[typeOfBlock][:1] }, "", `no member "y"`},
		{"dimensions", func(p *plant) { member(p, typeOfBlock, 0).dims = []Dimension{{0, 3}} }, `member "s" is another one`, ""},
		{"lower bound", func(p *plant) { member(p, typeOfBlock, 0).dims = []Dimension{{1, 2}} }, `member "s" is another one`, ""},
		{"type of a structure", func(p *plant) { member(p, typeOfBlock, 0).inner = other }, `member "s" is another one`, ""},
		{"type in a structure", func(p *plant) { member(p, inner, 0).typ = 4 }, `member "x" is another one`, ""},
		{"number in a structure", func(p *plant) { member(p, inner, 0).id = 77 }, `member "x" is another one`, ""},
		{"no structure", func(p *plant) { delete(p.types, inner) }, "refused Explore", ""},
	}
	for i := range 2 * len(tests) {
		tt, together := tests[i/2], i%2 == 1
		name := tt.name
		if together { // what is not there is then not in the reply for all
			name += ", all together"
			tt.x, tt.y = strings.Replace(tt.x, "refused Explore", "among all", 1), strings.Replace(tt.y, "refused Explore", "among all", 1)
		}
		t.Run(name, func(t *testing.T) {
			p := oneBlock(decl{name: "s", id: 9, typ: 17, inner: inner, dims: []Dimension{{0, 2}}}, decl{name: "y", id: 10, typ: 5}, decl{name: "other", id: 11, typ: 5})
			p.types[inner] = []decl{{name: "x", id: 1, typ: 5}, {name: "more", id: 2, typ: 5}}
			p.types[other] = slices.Clone(p.types[inner])
			p.values["1.9.1.1.1"], p.values["1.10"] = "00070001", "00070002"
			p.together = together
			s, program := p.browsed(t)
			v := variables(t, program, "D1.s[1].x", "D1.y")
			p.change(func() { tt.change(p) })
			results, err := s.Read(t.Context(), v...)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range []string{tt.x, tt.y} {
				r := results[i]
				switch {
				case want == "" && (r.Err != nil || r.Value != int16(i+1)),
					want != "" && (r.Value != nil || !errors.Is(r.Err, ErrStale) || !strings.Contains(r.Err.Error(), want)):
					t.Errorf("%s: %s; want %q", v[i].Name(), outcomes(results[i:i+1]), want)
				}
			}
			// A Program that is made now has the right variables again.
			p.change(func() { p.names[2], p.kinds[2] = "D2", typeOfBlock })
			if program, err = s.Browse(t.Context()); err != nil {
				t.Fatal(err)
			}
			if v, err := program.Variable("D1.y"); err == nil {
				if results, err = s.Read(t.Context(), v); err != nil || errors.Is(results[0].Err, ErrStale) {
					t.Error(outcomes(results), err)
				}
			}
		})
	}
}

// Limitation: the comparison is no guarantee that the value is of the variable
// that was asked for. When the program is changed after Browse and changed back
// before the CPU has answered the last request of the comparison on the way to
// the variable, Read returns a wrong value, with no error. The README says so,
// and this test keeps what it says true. With the change still there for that
// last request, the value is dropped.
func TestReadLimitationChangedBackDuringTheComparison(t *testing.T) {
	const inner = 0x92020001
	const values, last = "1.9.1", "92020001"
	for _, tt := range []struct{ back, want string }{
		{values, "int16 2"},
		{"8a0e0001", "int16 2"},
		{"1.1", "int16 2"},
		{"92000001", "int16 2"},
		{last, `(the CPU no longer describes the variable as it did for Browse: the member "x" is another one)`},
		{"not at all", `(the CPU no longer describes the variable as it did for Browse: the member "x" is another one)`},
	} {
		t.Run("changed back after "+tt.back, func(t *testing.T) {
			p := oneBlock(decl{name: "s", id: 9, typ: 17, inner: inner})
			before := []decl{{name: "x", id: 1, typ: 5}, {name: "y", id: 2, typ: 5}}
			p.types[inner] = before
			s, program := p.browsed(t)
			v := variables(t, program, "D1.s.x")
			p.change(func() {
				// x is 1 all the time. The number that it had is that of y now.
				p.types[inner] = []decl{{name: "y", id: 1, typ: 5}, {name: "x", id: 2, typ: 5}}
				p.values["1.9.1"], p.values["1.9.2"] = "00070002", "00070001"
				p.answered = func(request, payload string) string {
					if request == tt.back {
						p.types[inner] = before
						p.values["1.9.1"], p.values["1.9.2"] = "00070001", "00070002"
					}
					return payload
				}
			})
			results, err := s.Read(t.Context(), v...)
			if got := outcomes(results); err != nil || got != tt.want {
				t.Errorf("%s, %v; want %s", got, err, tt.want)
			}
			if log, want := p.requests(), []string{values, "8a0e0001", "1.1", "92000001", last}; !slices.Equal(log, want) {
				t.Errorf("requests %q, want %q", log, want)
			}
		})
	}
}

// A comparison that has no result drops the value: the CPU refuses one of its
// requests, or the reply to it is not understood or has something else in it.
// Missing blocks and types are in TestReadStale, and a context or a session
// that ends meanwhile in TestReadInterrupted.
func TestReadWithoutAComparison(t *testing.T) {
	const inner = 0x92020001
	replies := map[string]func(payload string) string{
		"refused":   func(string) string { return refused },
		"nothing":   func(string) string { return "" },
		"no object": func(string) string { return "00 00000003 05 00000000" },
		"cut off":   func(payload string) string { p := strings.ReplaceAll(payload, " ", ""); return p[:len(p)/4*2] },
		"a value":   func(string) string { return "00 01 0007 0001 00 00 05 00000000" },
	}
	for _, request := range []string{"8a0e0001", "1.1", "92000001", "92020001"} {
		for name, reply := range replies {
			t.Run(name+" for "+request, func(t *testing.T) {
				p := oneBlock(decl{name: "s", id: 9, typ: 17, inner: inner})
				p.types[inner] = []decl{{name: "x", id: 1, typ: 5}}
				p.names[2], p.kinds[2], p.types[0x92000002] = "D2", 0x92000002, []decl{{name: "z", id: 9, typ: 5}}
				p.values["1.9.1"], p.values["2.9"] = "00070001", "00070002"
				s, program := p.browsed(t)
				v := variables(t, program, "D1.s.x", "D2.z")
				p.change(func() {
					p.answered = func(r, payload string) string {
						switch {
						case request == "1.1" && r == "1.1 2.1" && name == "a value": // for the first of the two
							return "00 01 0007 0001 02 0012 92000002 00 00 05 00000000"
						case r == request || request == "1.1" && r == "1.1 2.1": // the types of both are asked for at once
							return reply(payload)
						}
						if r == "00000003" { // the other way to ask for a block
							return refused
						}
						return payload
					}
				})
				results, err := s.Read(t.Context(), v...)
				if err != nil {
					t.Fatal(err)
				}
				if results[0].Value != nil || !errors.Is(results[0].Err, ErrStale) || outcomes(results[1:]) != "int16 2" {
					t.Error(outcomes(results))
				}
			})
		}
	}
}

// The declared length of a text is a part of the description.
func TestReadStaleText(t *testing.T) {
	p := oneBlock(decl{name: "a", id: 9, typ: dataTypeString, length: 4}, decl{name: "row", id: 10, typ: dataTypeString, length: 4, dims: []Dimension{{0, 2}}})
	p.values["1.9"], p.values["1.10.1"] = "100206 0402 41420000", "100206 0402 41420000"
	s, program := p.browsed(t)
	v := variables(t, program, "D1.a", "D1.row[1]")
	if results, err := s.Read(t.Context(), v...); err != nil || outcomes(results) != "string AB; string AB" {
		t.Fatal(outcomes(results), err)
	}
	p.change(func() { p.types[typeOfBlock][0].length, p.types[typeOfBlock][1].length = 5, 5 })
	results, err := s.Read(t.Context(), v...)
	if err != nil || !errors.Is(results[0].Err, ErrStale) || !errors.Is(results[1].Err, ErrStale) {
		t.Error(outcomes(results), err)
	}
}

// Replies to the request that describes the block again.
func TestReadStaleReplies(t *testing.T) {
	block := func(id, attributes string) string {
		return "00 00000003 05 a1 " + id + " 940e 00 00 " + attributes + " a2 00000000"
	}
	for name, tt := range map[string]struct{ reply, want string }{
		"another block":  {block("8a0e0002", "a3 8169 0015 02 4431"), "no data block 0x8A0E0001 in the reply"},
		"no block":       {"00 00000003 05 00000000", "no data block 0x8A0E0001 in the reply"},
		"no name":        {block("8a0e0001", ""), `the name ""`},
		"an unknown one": {block("8a0e0001", "a3 8169 0014 00 01 41"), "attribute 233 in an unknown form"},
		"nothing":        {"", "malformed"},
		"the same":       {block("8a0e0001", "a3 8169 0015 02 4431"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := ints(1)
			first := true
			s := opened(t, slow(), func(c *cpu) {
				for {
					r, err := c.read()
					if err != nil {
						return
					}
					answer := p.answer(r)
					if r.function == wire.FuncExplore && !first && strings.HasPrefix(fmt.Sprintf("%x", r.payload), "8a0e0001") {
						answer = tt.reply
					}
					first = false
					c.reply(r, answer)
				}
			})
			program, err := s.Browse(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			results, err := s.Read(t.Context(), variables(t, program, "D1.m0")...)
			if err != nil {
				t.Fatal(err)
			}
			if got := results[0]; tt.want == "" && got.Value != int16(0) ||
				tt.want != "" && (!errors.Is(got.Err, ErrStale) || got.Value != nil || !strings.Contains(got.Err.Error(), tt.want)) {
				t.Errorf("%s; want %q", outcomes(results), tt.want)
			}
		})
	}
}

// The context ends, or the connection, or Close is called, at each request of
// a Read. It returns no results then, and after a context the session goes on,
// with the next reply for the next request.
func TestReadInterrupted(t *testing.T) {
	const requests = 5 // two with values, and three that describe
	for at := range requests {
		for name, want := range map[string]error{"context": context.Canceled, "deadline": context.DeadlineExceeded, "connection": ErrDisconnected, "close": ErrClosed} {
			t.Run(fmt.Sprintf("%s at %d", name, at), func(t *testing.T) {
				p := ints(21)
				asked, answer := make(chan struct{}), make(chan struct{})
				browsing := true
				count := 0
				var mu sync.Mutex
				s := opened(t, slow(), func(c *cpu) {
					for {
						r, err := c.read()
						if err != nil {
							return
						}
						mu.Lock()
						stop := !browsing && count == at
						if !browsing {
							count++
						}
						mu.Unlock()
						if stop {
							close(asked)
							if name == "connection" {
								_ = c.raw.Close()
								return
							}
							<-answer
						}
						c.reply(r, p.answer(r))
					}
				})
				program, err := s.Browse(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				browsing = false
				mu.Unlock()
				v := variables(t, program, numbered(21)...)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var wg sync.WaitGroup
				if name == "deadline" {
					ctx = endsLater{ctx, asked}
				}
				wg.Go(func() {
					<-asked
					switch name {
					case "context":
						cancel()
					case "close":
						wg.Go(func() { _ = s.Close() })
						for closed := false; !closed; time.Sleep(time.Millisecond) {
							s.mu.Lock()
							closed = s.closed
							s.mu.Unlock()
						}
						close(answer)
					}
				})
				results, err := s.Read(ctx, v...)
				if name == "close" && at == requests-1 && err == nil {
					// The last reply was there before the session ended.
					if len(results) != 21 || results[20].Value != int16(20) {
						t.Error(outcomes(results))
					}
				} else if results != nil || !errors.Is(err, want) || !strings.HasPrefix(err.Error(), "s7commplus: read: ") {
					t.Errorf("%d results, %v; want %v", len(results), err, want)
				}
				wg.Wait()
				if name == "connection" || name == "close" {
					if _, err := s.Read(t.Context(), v...); !errors.Is(err, want) {
						t.Errorf("a Read after it: %v", err)
					}
					return
				}
				close(answer)
				results, err = s.Read(t.Context(), v...)
				if err != nil {
					t.Fatal(err)
				}
				for i, r := range results {
					if r.Err != nil || r.Value != int16(i) {
						t.Errorf("m%d: %v, %v", i, r.Value, r.Err)
					}
				}
			})
		}
	}
	// It ends while each variable is asked for alone.
	p := ints(3)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.reply = func(items []string) (string, bool) {
		if len(items) == 1 && items[0] == "1.101" {
			cancel()
		}
		return refused, len(items) == 3
	}
	s, program := p.browsed(t)
	if results, err := s.Read(ctx, variables(t, program, numbered(3)...)...); results != nil || !errors.Is(err, context.Canceled) {
		t.Error(results, err)
	}

	// A context that has ended already sends nothing.
	p = ints(1)
	s, program = p.browsed(t)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if results, err := s.Read(ended, variables(t, program, "D1.m0")...); results != nil || !errors.Is(err, context.Canceled) {
		t.Error(results, err)
	}
	if log := p.requests(); len(log) != 0 {
		t.Errorf("requests: %q", log)
	}
}

// endsLater is a context whose deadline passes when a channel is closed.
type endsLater struct {
	context.Context
	done <-chan struct{}
}

func (c endsLater) Done() <-chan struct{} { return c.done }

func (c endsLater) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// Read and Browse from many goroutines, with contexts that end at any moment.
// Each value depends on its address, so that the reply to another request
// would be seen.
func TestReadManyAtOnce(t *testing.T) {
	p := ints(60)
	s, program := p.browsed(t)
	s.writeGrace = time.Minute
	v := variables(t, program, numbered(60)...)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 30 {
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(rand.IntN(8000))*time.Microsecond)
				if rand.IntN(5) == 0 {
					if _, err := s.Browse(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
						t.Error(err)
					}
					cancel()
					continue
				}
				first, n := rand.IntN(40), 1+rand.IntN(20)
				results, err := s.Read(ctx, v[first:first+n]...)
				cancel()
				if err != nil {
					if results != nil || !errors.Is(err, context.DeadlineExceeded) {
						t.Error(results, err)
					}
					continue
				}
				for i, r := range results {
					if r.Err != nil || r.Value != int16(first+i) {
						t.Errorf("m%d: %v, %v", first+i, r.Value, r.Err)
					}
				}
			}
		})
	}
	wg.Wait()
	results, err := s.Read(t.Context(), v...)
	if err != nil || len(results) != 60 || results[59].Value != int16(59) {
		t.Error(outcomes(results), err)
	}
}

func FuzzParseName(f *testing.F) {
	for _, s := range []string{"D1.speed", `"D 1"."a.b"[1, -2].x`, "D1.a[", `D1."`, "D1.a[1]b", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		parts, err := parseName(s)
		if err != nil {
			if parts != nil || !errors.Is(err, ErrName) {
				t.Errorf("%q: %v, %v", s, parts, err)
			}
			return
		}
		// Written again in quotation marks, it is the same name.
		var again strings.Builder
		for i, p := range parts {
			if p.name == "" || strings.Contains(p.name, `"`) {
				t.Errorf("%q: %q", s, p.name)
			}
			if i > 0 {
				again.WriteByte('.')
			}
			again.WriteString(`"` + p.name + `"`)
			if len(p.index) > 0 {
				again.WriteString(strings.ReplaceAll(fmt.Sprint(p.index), " ", ","))
			}
		}
		same, err := parseName(again.String())
		if err != nil || len(same) != len(parts) {
			t.Fatalf("%q: %q, %v", s, again.String(), err)
		}
		for i := range parts {
			if same[i].name != parts[i].name || !slices.Equal(same[i].index, parts[i].index) {
				t.Errorf("%q: %+v, %+v", s, parts[i], same[i])
			}
		}
	})
}

// Whatever a CPU sends as a value, it is one of the type or an error.
func FuzzValues(f *testing.F) {
	f.Add(byte(19), uint16(4), uint16(0), unhex("1002 06 0402 41420000"))
	f.Add(byte(62), uint16(2), uint16(0), unhex("1003 04 0002 0001 0041 0000"))
	f.Add(byte(14), uint16(0), uint16(0), unhex("1002 08 2610021234561237"))
	f.Add(byte(5), uint16(0), uint16(2), unhex("1007 02 0001 0002"))
	f.Add(byte(12), uint16(0), uint16(0), unhex("000b 1250"))
	f.Add(byte(66), uint16(0), uint16(0), unhex("0010 17979cfe3d85cd15"))
	f.Fuzz(func(t *testing.T, typ byte, length, count uint16, in []byte) {
		if typ == byte(dataTypeString) && length > 254 || typ == byte(dataTypeWString) && length > 16382 {
			return // Browse gives no such length
		}
		want, ok := formOf(DataType(typ), length)
		if count > 0 {
			want, ok = arrayFormOf(DataType(typ), int(count))
		}
		if !ok {
			return
		}
		payload := append(append([]byte{0, 1}, in...), 0, 0, 5, 0, 0, 0, 0)
		items, err := wire.DecodeValues(payload, 1)
		if err != nil || !items[0].Answered || items[0].Refused != 0 {
			return
		}
		value, err := want.decode(DataType(typ), items[0].Value)
		if err != nil {
			if value != nil || !errors.Is(err, ErrValue) {
				t.Errorf("%v, %v", value, err)
			}
			return
		}
		switch v := value.(type) {
		case string:
			if len([]rune(v)) > int(length) && typ == byte(dataTypeWString) || len(v) > int(length) && typ == byte(dataTypeString) {
				t.Errorf("%q in a text of length %d", v, length)
			}
		case time.Time:
			if y := v.Year(); y < 1970 || y > 2262 {
				t.Error(v)
			}
		case nil:
			t.Errorf("no value for %x", in)
		}
	})
}

// TestReadCost has the numbers of the table in the README, for one Read and so for
// one round of polling.
func TestReadCost(t *testing.T) {
	const blocks = 20
	many := func(sameType bool) (*plant, []string) {
		p := &plant{names: map[byte]string{}, kinds: map[byte]uint32{}, types: map[uint32][]decl{}, values: map[string]string{}}
		var names []string
		for n := range byte(blocks) {
			kind := uint32(typeOfBlock)
			if !sameType {
				kind += uint32(n)
			}
			p.names[n+1], p.kinds[n+1] = fmt.Sprintf("D%d", n+1), kind
			p.types[kind] = []decl{{name: "x", id: 9, typ: 5}}
			p.values[fmt.Sprintf("%d.9", n+1)] = "00070001"
			names = append(names, fmt.Sprintf("D%d.x", n+1))
		}
		return p, names
	}
	nested := oneBlock(decl{name: "a", id: 9, typ: 17, inner: 0x92020001})
	nested.types[0x92020001] = []decl{{name: "b", id: 1, typ: 17, inner: 0x92020002}}
	nested.types[0x92020002] = []decl{{name: "x", id: 1, typ: 5}}
	nested.values["1.9.1.1"] = "00070001"
	rows := oneBlock(decl{name: "whole", id: 9, typ: 5, dims: []Dimension{{0, 100}}}, decl{name: "refused", id: 10, typ: 5, dims: []Dimension{{0, 100}}},
		decl{name: "at", id: 11, typ: dataTypeDTL, inner: typeDTL})
	rows.types[typeDTL] = dtl()
	rows.setMoment("1.11", dtlValues(2026, 10, 2, 6, 12, 34, 56, 0))
	rows.values["1.9"], rows.values["1.10"] = "1007 64"+strings.Repeat("0001", 100), "!"+vlq(0x8020AB001992FF01, false)
	for i := range 100 {
		rows.values[fmt.Sprintf("1.10.%d", i)] = "00070001"
	}
	own, ownNames := many(false)
	all, allNames := many(false)
	all.together, all.level = true, levelReply(1)
	same, sameNames := many(true)

	// The array that is refused takes one for the whole, one for the access level, as
	// nothing else is good, and five for its elements.
	tests := map[string]struct {
		p             *plant
		names         []string
		values, check int // requests
	}{
		"1 variable":                                   {ints(1), numbered(1), 1, 3},
		"20 variables of one block":                    {ints(20), numbered(20), 1, 3},
		"100 variables of one block":                   {ints(100), numbered(100), 5, 3},
		"1 variable, two structures deep":              {nested, []string{"D1.a.b.x"}, 1, 5},
		"1 DTL":                                        {rows, []string{"D1.at"}, 1, 4},
		"1 whole array of 100 Int":                     {rows, []string{"D1.whole"}, 1, 3},
		"1 array of 100 Int, when refused":             {rows, []string{"D1.refused"}, 7, 3},
		"1 variable of each of 20 blocks, one type":    {same, sameNames, 1, 22},
		"1 variable of each of 20 blocks, own types":   {own, ownNames, 1, 41},
		"1 variable of each of 20 blocks, together":    {all, allNames, 1, 3},
		"100 variables of 20 blocks, five of each one": {own, slices.Repeat(ownNames, 5), 5, 41},
	}
	// A round in which nothing comes, because every variable is refused, asks for the
	// level too. That is one more request in each round, and there is nothing to check.
	t.Run("1 variable that is refused", func(t *testing.T) {
		p := ints(1)
		p.level = levelReply(1)
		clear(p.values)
		s, program := p.browsed(t)
		v := variables(t, program, "D1.m0")
		for range 2 {
			results, err := s.Read(t.Context(), v...)
			if err != nil || !isRefusal(results[0].Err) {
				t.Fatal(outcomes(results), err)
			}
			if got := p.requests(); !slices.Equal(got, []string{"1.100", "level"}) {
				t.Errorf("%q", got)
			}
		}
	})
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s, program := tt.p.browsed(t)
			v := variables(t, program, tt.names...)
			if tt.p.together { // the first one finds out how to ask for a block
				if _, err := s.Read(t.Context(), v...); err != nil {
					t.Fatal(err)
				}
				if got := len(tt.p.requests()); got != tt.values+tt.check+2 {
					t.Errorf("%d requests in the first one", got)
				}
			}
			for range 2 { // the second one costs the same: nothing is kept
				results, err := s.Read(t.Context(), v...)
				if err != nil || slices.ContainsFunc(results, func(r Result) bool { return r.Err != nil }) {
					t.Fatal(outcomes(results), err)
				}
				if got := len(tt.p.requests()); got != tt.values+tt.check {
					t.Errorf("%d requests, want %d and %d", got, tt.values, tt.check)
				}
			}
		})
	}
}

// The return value with which a CPU refused a whole array is in the log: the result has the
// elements then, and nothing of the refusal.
func TestReadWholeArrayRefusedLog(t *testing.T) {
	p := oneBlock(decl{name: "a", id: 9, typ: 5, dims: []Dimension{{0, 2}}}, decl{name: "b", id: 10, typ: 5, dims: []Dimension{{0, 1}}})
	p.values["1.9"], p.values["1.10"] = "!"+vlq(0x8020AB001992FF01, false), "!"+vlq(0x8020AB001992FF02, false)
	p.values["1.9.0"], p.values["1.9.1"], p.values["1.10.0"] = "00070005", "00070006", "00070007"
	s, program := p.browsed(t)
	var log bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	results, err := s.Read(t.Context(), variables(t, program, "D1.a", "D1.b")...)
	if err != nil || results[0].Err != nil || results[0].Parts != 2 || results[1].Parts != 1 {
		t.Errorf("%s, %v", outcomes(results), err)
	}
	const want = `msg="s7commplus: whole arrays refused, asking for their elements" arrays=2 elements=3 refusal="the CPU refused GetMultiVariables with return value 0x8020AB001992FF01 (code -255)"`
	if !strings.Contains(log.String(), want) || strings.Count(log.String(), "refused") != 2 {
		t.Errorf("%s", log.String())
	}
}

// A CPU may refuse a whole array and give its elements. Read asks for these in its
// place, once, and the result says so. When it refuses one of them, the array has no
// value, and the error has both refusals.
func TestReadWholeArrayRefused(t *testing.T) {
	p := oneBlock(decl{name: "a", id: 9, typ: 5, dims: []Dimension{{0, 3}}})
	p.values["1.9"] = "!" + vlq(0x8020AB001992FF01, false)
	p.values["1.9.1"] = "00070005"
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, "D1.a", "D1.a[1]")...)
	refused := (*RefusedError)(nil)
	if err != nil || !errors.As(results[0].Err, &refused) || refused.Return != 0x8020AB001992FF01 || results[0].Value != nil || results[1].Value != int16(5) {
		t.Errorf("%s, %v", outcomes(results), err)
	}
	if log := p.requests(); !slices.Equal(log, append([]string{"1.9 1.9.1", "1.9.0 1.9.1 1.9.2"}, described...)) {
		t.Errorf("%q", log)
	}
	if got := outcomes(results); results[0].Parts != 3 || results[1].Parts != 0 || !strings.Contains(got, `and by its elements: 2 of 3 parts have no value, the first: "D1.a[0]": `) {
		t.Errorf("%d and %d parts, %s", results[0].Parts, results[1].Parts, got)
	}

	// They are asked for, and no result of their own.
	if all, err := newReader(s, variables(t, program, "D1.a", "D1.a[1]")).read(t.Context()); err != nil || len(all) != 2 {
		t.Errorf("%d results, %v", len(all), err)
	}
	p.requests()

	// Only a refusal leads to them. A value that is not understood stays an error.
	whole := p.values["1.9"]
	p.change(func() { p.values["1.9"] = "00070005" })
	results, err = s.Read(t.Context(), variables(t, program, "D1.a", "D1.a[1]")...)
	if err != nil || !errors.Is(results[0].Err, ErrValue) || results[0].Parts != 0 || results[1].Value != int16(5) {
		t.Errorf("%+v, %v", results, err)
	}
	if log := p.requests(); !slices.Equal(log, append([]string{"1.9 1.9.1"}, described...)) {
		t.Errorf("%q", log)
	}
	p.change(func() { p.values["1.9"] = whole })

	// With all of them there is a value of the same type, in every Read by the same way.
	p.change(func() { p.values["1.9.0"], p.values["1.9.2"] = "00070004", "0007fffa" })
	for range 2 {
		results, err = s.Read(t.Context(), variables(t, program, "D1.a", "D1.a[1]")...)
		if err != nil || outcomes(results) != "[]int16 [4 5 -6]; int16 5" || results[0].Parts != 3 || results[1].Parts != 0 {
			t.Errorf("%+v, %v", results, err)
		}
		if log := p.requests(); !slices.Equal(log, append([]string{"1.9 1.9.1", "1.9.0 1.9.1 1.9.2"}, described...)) {
			t.Errorf("%q", log)
		}
	}
}
