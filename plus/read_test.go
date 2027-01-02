// SPDX-License-Identifier: MIT

package plus

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// decl is a member as a CPU declares it.
type decl struct {
	name   string
	id     uint32
	typ    DataType
	length uint16
	dims   []Dimension // in the order of the declaration
	inner  uint32      // the type of a structure
	flags  byte
}

func le32(n uint32) string { return hex.EncodeToString(binary.LittleEndian.AppendUint32(nil, n)) }
func le16(n uint16) string { return hex.EncodeToString(binary.LittleEndian.AppendUint16(nil, n)) }

// encode writes the member in the layout that the recordings have.
func (d decl) encode() string {
	layout, tail := 0x8, ""
	lengths := le16(0) + le16(0)
	if d.typ == dataTypeString || d.typ == dataTypeWString {
		size := d.length + 2
		if len(d.dims) > 0 && d.typ == dataTypeWString {
			size *= 2
		}
		layout, lengths = 0x9, le16(d.length)+le16(size)
	}
	switch len(d.dims) {
	case 0:
	case 1:
		layout, tail = 0xA, le32(uint32(d.dims[0].Lower))+le32(d.dims[0].Count)
	default:
		layout = 0xB
		count, lower, counts := uint32(1), "", ""
		for i := range 6 {
			var x Dimension
			if i < len(d.dims) {
				x = d.dims[len(d.dims)-1-i]
				count *= x.Count
			}
			lower, counts = lower+le32(uint32(x.Lower)), counts+le32(x.Count)
		}
		tail = le32(0) + le32(count) + lower + counts
	}
	if d.inner != 0 {
		layout = 0xC + min(len(d.dims), 2)
		if len(d.dims) > 0 {
			tail += le32(8) + le32(8)
		}
		tail += le32(d.inner) + strings.Repeat("00", 16)
	}
	if layout != 0x8 {
		tail = strings.Repeat("00", 8) + tail
	}
	return le32(d.id) + "11223344" + fmt.Sprintf("%02x%02xc0%02x", uint8(d.typ), layout<<4|0xA, d.flags) + lengths + tail
}

// typeOfDecls is the reply with a type.
func typeOfDecls(id uint32, decls ...decl) string {
	return "00 00000219 05 " + typeObject(id, decls...) + "00000000"
}

// allTypes is the reply with the container of all types, and types in it.
func allTypes(types string) string {
	return "00 00000219 05 a1 00000219 8416 00 00 " + types + "a2 00000000"
}

func typeObject(id uint32, decls ...decl) string {
	lists := [2]string{"ab", "ac"}
	blocks := [2]string{"01000000", ""}
	for i, d := range decls {
		blocks[0] += d.encode()
		blocks[1] += fmt.Sprintf("%02x%x00", len(d.name), d.name)
		for k := range lists {
			if last := i == len(decls)-1; last || len(blocks[k]) > 60000*2 {
				lists[k] += fmt.Sprintf("%04x", len(blocks[k])/2) + blocks[k]
				blocks[k] = ""
			}
		}
	}
	return fmt.Sprintf("a1 %08x 837f 20 00", id) + lists[0] + "0000" + lists[1] + "0000 a2 "
}

// plant is a CPU with a program and with values.
type plant struct {
	mu     sync.Mutex
	names  map[byte]string   // of the data blocks, by number
	kinds  map[byte]uint32   // their types
	types  map[uint32][]decl // by id
	values map[string]string // the PValue, by block or area and path such as "1.9.0" and "area82.9", or an error behind a "!"
	level  string            // the reply to a request for the access level, or empty to refuse it
	log    []string          // the requests: the items of a read, the id of an Explore, or "level"
	// together makes the CPU refuse a type or a block by its id. It then gives the
	// types only in the container of all types, and the blocks only in the program.
	together bool
	longest  int                                            // the octets of the longest request
	reply    func(items []string) (payload string, ok bool) // in place of the values, when set
	// answered gets each request, as in log, with the reply that was made for
	// it, and returns the one to send. It may change p.
	answered func(request, payload string) string
	// trip is how long every reply takes, and wait how much longer the next one does, which
	// answered may set. The time passes when mu is free: a goroutine that waits for a mutex
	// stops the clock of synctest, and then the time would never be over.
	trip, wait time.Duration
	// replied is called after each reply, and before the next request is read.
	replied func()
}

// change does f to p while nothing is answered.
func (p *plant) change(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

// requests returns the requests since the last call.
func (p *plant) requests() (all []string) {
	p.change(func() { all, p.log = p.log, nil })
	return all
}

// answer returns the reply to a request.
func (p *plant) answer(r request) string {
	payload, wait := "", time.Duration(0)
	p.change(func() {
		logged := len(p.log)
		payload = p.payload(r)
		if len(p.log) == logged {
			return
		}
		if p.answered != nil {
			payload = p.answered(p.log[logged], payload)
		}
		wait, p.wait = p.trip+p.wait, 0
	})
	time.Sleep(wait)
	return payload
}

func (p *plant) payload(r request) string {
	p.longest = max(p.longest, 14+len(r.payload))
	switch r.function {
	case wire.FuncDeleteObject:
		return "00"
	case wire.FuncExplore:
		id := binary.BigEndian.Uint32(r.payload)
		p.log = append(p.log, fmt.Sprintf("%08x", id))
		if id == wire.ProgramID {
			blocks := ""
			for n := range byte(255) {
				if p.names[n] != "" {
					blocks += p.block(n)
				}
			}
			return programOf(blocks)
		}
		if p.together && id != wire.TypesID {
			return refused
		}
		if p.together {
			all := ""
			for _, id := range slices.Sorted(maps.Keys(p.types)) {
				all += typeObject(id, p.types[id]...)
			}
			return allTypes(all)
		}
		if n := byte(id); id>>16 == dataBlocks && p.names[n] != "" {
			return "00 00000003 05 " + p.block(n) + "00000000"
		}
		if decls, ok := p.types[id]; ok {
			return typeOfDecls(id, decls...)
		}
		return refused
	case wire.FuncGetVarSubStreamed:
		p.log = append(p.log, "level")
		if p.level == "" {
			return refused
		}
		return p.level
	}
	items := itemsOf(r.payload)
	p.log = append(p.log, strings.Join(items, " "))
	if p.reply != nil {
		if payload, ok := p.reply(items); ok {
			return payload
		}
	}
	values, errs, value := "", "", "00"
	for i, item := range items {
		v, ok := p.values[item]
		if n, isType := strings.CutSuffix(item, ".1"); !ok && isType && !strings.ContainsAny(n, ".a") {
			number, _ := strconv.Atoi(n)
			v = fmt.Sprintf("0012%08x", p.kinds[byte(number)])
		} else if !ok {
			v = "!c181d1d0808ba3ffc3" // as recorded for an offset past the end
		}
		if e, isErr := strings.CutPrefix(v, "!"); isErr {
			errs += fmt.Sprintf("%02x", i+1) + e
			value = "9089f0808082b48013" // as recorded
		} else if v != "" {
			values += fmt.Sprintf("%02x", i+1) + v
		}
	}
	return value + values + "00" + errs + "00 05 00000000"
}

func (p *plant) block(n byte) string {
	return fmt.Sprintf("a1 8a0e00%02x 940e 00 00 a3 8169 0015 %02x %x a3 9359 0003 00%02x a2", n, len(p.names[n]), p.names[n], n)
}

func (p *plant) serve(c *cpu) {
	for {
		r, err := c.read()
		if err != nil {
			return
		}
		c.reply(r, p.answer(r))
		if p.replied != nil {
			p.replied()
		}
	}
}

// itemsOf returns the addresses in a request for values, as in plant.values.
func itemsOf(payload []byte) (items []string) {
	next := func() (n uint32) {
		for {
			b := payload[0]
			payload = payload[1:]
			if n = n<<7 | uint32(b&0x7F); b < 0x80 {
				return n
			}
		}
	}
	payload = payload[4:]
	count, numbers := next(), next()
	for range count {
		if crc := next(); crc != 0 {
			panic("a checksum")
		}
		block := next()
		item, subArea := fmt.Sprint(block&0xFFFF), uint32(2550)
		if block < 1<<16 {
			item, subArea = "area"+item, 3736
		}
		n := next()
		if numbers -= n + 3; next() != subArea {
			panic("another sub-area")
		}
		for range n - 1 {
			item += fmt.Sprintf(".%d", next())
		}
		items = append(items, item)
	}
	if numbers != 0 {
		panic("another count of numbers")
	}
	return items
}

// browsed returns the session with p, and the program in it.
func (p *plant) browsed(t *testing.T) (*Session, *Program) {
	t.Helper()
	s := opened(t, slow(), p.serve)
	program, err := s.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.requests()
	return s, program
}

func variables(t *testing.T, p *Program, names ...string) (all []*Variable) {
	t.Helper()
	for _, name := range names {
		v, err := p.Variable(name)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, v)
	}
	return all
}

// outcomes writes results as text, with the error of each.
func outcomes(results []Result) string {
	var all []string
	for _, r := range results {
		if r.Err != nil {
			if r.Value != nil {
				all = append(all, "A VALUE AND AN ERROR")
			}
			all = append(all, "("+r.Err.Error()+")")
			continue
		}
		all = append(all, fmt.Sprintf("%T %v", r.Value, r.Value))
	}
	return strings.Join(all, "; ")
}

const typeOfBlock = 0x92000001

// oneBlock is a plant with the data block D1.
func oneBlock(decls ...decl) *plant {
	return &plant{names: map[byte]string{1: "D1"}, kinds: map[byte]uint32{1: typeOfBlock},
		types: map[uint32][]decl{typeOfBlock: decls}, values: map[string]string{}}
}

func TestVariable(t *testing.T) {
	const inner, deep = 0x92020001, 0x92030001
	p := oneBlock(
		decl{name: "speed", id: 9, typ: 8},
		decl{name: "axis", id: 10, typ: 17, inner: inner, dims: []Dimension{{1, 3}}},
		decl{name: "one", id: 11, typ: 17, inner: inner},
		decl{name: "a.b", id: 12, typ: 5},
		decl{name: "a[1]", id: 13, typ: 5},
		decl{name: "matrix", id: 14, typ: 7, dims: []Dimension{{1, 2}, {-2, 3}}},
		decl{name: "bits", id: 15, typ: 1, dims: []Dimension{{0, 2}, {0, 2}, {0, 9}}},
		decl{name: "row", id: 16, typ: 1, dims: []Dimension{{3, 10}}},
		decl{name: "bbits", id: 17, typ: 40, dims: []Dimension{{0, 3}, {1, 5}}},
		decl{name: "eight", id: 18, typ: 1, dims: []Dimension{{0, 3}, {0, 8}}},
		decl{name: "names", id: 19, typ: dataTypeString, length: 8, dims: []Dimension{{0, 2}}},
		decl{name: "words", id: 20, typ: 4, dims: []Dimension{{-1, 3}}},
		decl{name: "grid", id: 21, typ: 17, inner: inner, dims: []Dimension{{0, 2}, {0, 3}}},
	)
	p.types[inner] = []decl{{name: "x", id: 1, typ: 5}, {name: "deep", id: 2, typ: 17, inner: deep, dims: []Dimension{{0, 2}}}}
	p.types[deep] = []decl{{name: "y", id: 300, typ: 6, dims: []Dimension{{0, 4}}}}
	_, program := p.browsed(t)
	for _, tt := range []struct {
		name, address string
		typ           DataType
		array         bool
	}{
		{"D1.speed", "9", 8, false},
		{`"D1"."speed"`, "9", 8, false},
		{`D1."speed"`, "9", 8, false},
		{"D1.axis[1].x", "A.0.1.1", 5, false},
		{"D1.axis[3].x", "A.2.1.1", 5, false},
		{`D1."axis"[3]."x"`, "A.2.1.1", 5, false},
		{"D1.one.x", "B.1", 5, false},
		{"D1.one.deep[1].y[2]", "B.2.1.1.12C.2", 6, false},
		{"D1.one.deep[1].y", "B.2.1.1.12C", 6, true},
		{`D1."a.b"`, "C", 5, false},
		{`D1."a[1]"`, "D", 5, false},
		{"D1.matrix[1,-2]", "E.0", 7, false},
		{"D1.matrix[ 2 , 0 ]", "E.5", 7, false},
		{"D1.bits[0,0,8]", "F.8", 1, false},
		{"D1.bits[0,1,0]", "F.10", 1, false},
		{"D1.bits[1,1,8]", "F.38", 1, false},
		{"D1.row[12]", "10.9", 1, false},
		{"D1.bbits[2,5]", "11.14", 40, false},
		{"D1.eight[1,0]", "12.8", 1, false},
		{"D1.names[1]", "13.1", 19, false},
		{"D1.words", "14", 4, true},
		{"D1.words[-1]", "14.0", 4, false},
		{"D1.grid[1,2].x", "15.5.1.1", 5, false},
	} {
		v, err := program.Variable(tt.name)
		if err != nil {
			t.Error(err)
			continue
		}
		if got := addressText(v); got != "8A0E0001."+tt.address || v.Name() != tt.name || v.DataType() != tt.typ {
			t.Errorf("%s: %s, %s, %s; want %s", tt.name, got, v.Name(), v.DataType(), tt.address)
		}
		if d, ok := v.Array(); ok != tt.array || (d.Count != 0) != tt.array {
			t.Errorf("%s: array %+v, %v", tt.name, d, ok)
		}
	}
	if d, _ := variables(t, program, "D1.words")[0].Array(); d != (Dimension{-1, 3}) {
		t.Error(d)
	}
}

// A Variable that no Program made has no name and no type.
func TestVariableZero(t *testing.T) {
	v := &Variable{}
	if d, ok := v.Array(); v.Name() != "" || v.DataType() != 0 || ok || d != (Dimension{}) {
		t.Errorf("%q, %s, %+v, %v", v.Name(), v.DataType(), d, ok)
	}
}

func TestVariableErrors(t *testing.T) {
	const inner = 0x92020001
	long := func(n uint32) []Dimension { return []Dimension{{0, n}} }
	p := oneBlock(
		decl{name: "speed", id: 9, typ: 8},
		decl{name: "one", id: 10, typ: 17, inner: inner},
		decl{name: "many", id: 11, typ: 17, inner: inner, dims: []Dimension{{1, 3}}},
		decl{name: "lost", id: 12, typ: 17, inner: 0x92990001},
		decl{name: "row", id: 13, typ: 5, dims: []Dimension{{-1, 3}}},
		decl{name: "matrix", id: 14, typ: 5, dims: []Dimension{{0, 2}, {5, 2}}},
		decl{name: "bits", id: 15, typ: 1, dims: long(8)},
		decl{name: "bbits", id: 28, typ: 40, dims: long(8)},
		decl{name: "names", id: 16, typ: dataTypeString, length: 8, dims: long(2)},
		decl{name: "wide", id: 17, typ: dataTypeWString, length: 8, dims: long(2)},
		decl{name: "moments", id: 18, typ: dataTypeDateAndTime, dims: long(2)},
		decl{name: "dints", id: 19, typ: 7, dims: long(2)},
		decl{name: "lwords", id: 20, typ: 51, dims: long(2)},
		decl{name: "lreals", id: 21, typ: 48, dims: long(2)},
		decl{name: "pointer", id: 22, typ: 20},
		decl{name: "counter", id: 23, typ: 28},
		decl{name: "most", id: 24, typ: 2, dims: long(1 << 20)},
		decl{name: "more", id: 25, typ: 2, dims: long(1<<20 + 1)},
		decl{name: "large", id: 26, typ: 4, dims: long(1<<19 + 1)},
		decl{name: "huge", id: 27, typ: 5, dims: []Dimension{{0, 1 << 16}, {0, 1 << 15}}},
		decl{name: "pointers", id: 29, typ: 20, dims: long(2)},
		decl{name: "bad", id: 30, typ: 17, inner: inner + 1},
		decl{name: "hole", id: 31, typ: 17, inner: inner + 3},
		decl{name: "empty", id: 32, typ: 17, inner: typeMemory}, // only an area may have no members
		decl{name: "none", id: 33, typ: 5, dims: []Dimension{{0, 2}, {0, 2}}},
		decl{name: "wholes", id: 34, typ: 17, inner: inner + 4, dims: long(3)},
		decl{name: "edge", id: 35, typ: 7, dims: long(4096)},
		decl{name: "over", id: 36, typ: 7, dims: long(4097)},
		decl{name: "odd", id: 37, typ: 67, inner: inner},
	)
	p.types[inner] = []decl{{name: "x", id: 1, typ: 5}}
	p.types[inner+1] = []decl{{name: "x", id: 1, typ: 5}, {name: "deep", id: 2, typ: 17, inner: inner + 2}}
	p.types[inner+2] = []decl{{name: "x", id: 1, typ: 5}, {name: "p", id: 2, typ: 20}}
	p.types[inner+3] = []decl{{name: "x", id: 1, typ: 5}, {name: "gone", id: 2, typ: 17, inner: 0x92990001}}
	p.types[inner+4] = []decl{{name: "x", id: 1, typ: 7, dims: long(2000)}}
	p.names[2], p.names[3], p.names[4], p.names[5] = "Twice", "Twice", "Lost", "None"
	p.kinds[2], p.kinds[3], p.kinds[4] = typeOfBlock, typeOfBlock, 0x92990001
	p.types[typeMemory] = []decl{{name: "bit", id: 1, typ: 5}}
	_, program := p.browsed(t)
	for i := range program.Blocks[0].Type.Members { // what Browse does not give
		switch m := &program.Blocks[0].Type.Members[i]; m.Name {
		case "empty":
			m.Struct = &Type{ID: 5}
		case "none":
			m.Dimensions[1].Count = 0
		}
	}
	program.Blocks = append(program.Blocks, Block{Class: ClassFunctionBlock, ID: 0x8A120001, Name: "FB"}, Block{ID: 0x8A0E0010, Name: "Bare"},
		Block{Class: ClassFunctionBlock, ID: 0x8A120002, Name: "D1"}) // which is no other data block
	for name, want := range map[string]struct {
		err  error
		text string
	}{
		"":                     {ErrName, "an empty name"},
		".":                    {ErrName, "an empty name"},
		"D1.":                  {ErrName, "an empty name"},
		`D1.""`:                {ErrName, "an empty name"},
		"D1.[1]":               {ErrName, "an empty name"},
		`D1."speed`:            {ErrName, "without a second one"},
		`D1.sp"eed"`:           {ErrName, "in place of a point"},
		`D1."speed"x`:          {ErrName, "in place of a point"},
		"D1.row[0]x":           {ErrName, "in place of a point"},
		"D1.row[0][1]":         {ErrName, "in place of a point"},
		"D1.row[0":             {ErrName, "not closed"},
		"D1.row[]":             {ErrName, `the index ""`},
		"D1.row[0,]":           {ErrName, `the index ""`},
		"D1.row[a]":            {ErrName, `the index "a"`},
		"D1.row[2147483648]":   {ErrName, "the index"},
		"D1.row[2]":            {ErrName, "the elements -1 to 1 in dimension 1, and not 2"},
		"D1.row[-2]":           {ErrName, "and not -2"},
		"D1.matrix[1,7]":       {ErrName, "the elements 5 to 6 in dimension 2, and not 7"},
		"D1.matrix[1]":         {ErrName, "2 dimensions, and not 1"},
		"D1.speed[0]":          {ErrName, "0 dimensions, and not 1"},
		"D9.speed":             {ErrName, `no data block and no area "D9"`},
		"d1.speed":             {ErrName, `no data block and no area "d1"`},
		"FB.speed":             {ErrName, `no data block and no area "FB"`},
		"Bare.speed":           {ErrName, `no data block and no area "Bare"`},
		"Twice.speed":          {ErrName, "more than one data block"},
		"D1[1].speed":          {ErrName, "has no elements"},
		"D1.Speed":             {ErrName, `no member "Speed"`},
		"D1.speed.x":           {ErrName, `"speed" has no members`},
		"D1.many.x":            {ErrName, `"many" is an array: say which element`},
		"D1.one.y":             {ErrName, `no member "y"`},
		"Lost.speed":           {nil, "the CPU refused Explore"},
		"None.speed":           {ErrNoType, ""},
		"D1.lost.x":            {nil, `member "lost": the CPU refused Explore`},
		"D1":                   {ErrUnsupported, "a data block as a whole"},
		"D1.one":               {nil, ""},
		"D1.many":              {nil, ""},
		"D1.many[1]":           {nil, ""},
		"bit memory":           {ErrUnsupported, "an area as a whole"},
		"bit memory[1].bit":    {ErrName, "an area has no elements"},
		"bit memory.Bit":       {ErrName, `no member "Bit"`},
		"inputs.bit":           {nil, "the CPU refused Explore"},
		"counters.C1":          {ErrUnsupported, "no source says how its value travels"},
		"timers.T1":            {ErrUnsupported, "no source says how its value travels"},
		"flags.bit":            {ErrName, `no data block and no area "flags"`},
		"D1.matrix":            {nil, ""},
		"D1.bits":              {nil, ""},
		"D1.bbits":             {nil, ""},
		"D1.names":             {nil, ""},
		"D1.wide":              {nil, ""},
		"D1.moments":           {nil, ""},
		"D1.dints":             {nil, ""},
		"D1.lwords":            {nil, ""},
		"D1.lreals":            {nil, ""},
		"D1.pointer":           {ErrUnsupported, "a value of type Pointer"},
		"D1.pointers":          {ErrUnsupported, "a value of type Pointer"},
		"D1.bad":               {ErrUnsupported, `member "deep": member "p": reading this variable is not supported: a value of type Pointer`},
		"D1.bad.deep.x":        {nil, ""},
		"D1.hole":              {nil, `member "gone": the CPU refused Explore`},
		"D1.empty":             {ErrUnsupported, "a structure without members"},
		"D1.none":              {ErrUnsupported, "an array without elements"},
		"D1.huge":              {ErrLimit, "more than 4096 parts"},
		"D1.wholes":            {ErrLimit, "more than 4096 parts"},
		"D1.edge":              {nil, ""},
		"D1.over":              {ErrLimit, "more than 4096 parts"},
		"D1.odd":               {ErrUnsupported, "a DTL with other members than a DTL has"},
		"D1.counter":           {ErrUnsupported, "a value of type Counter"},
		"D1.more":              {ErrLimit, "an array of 1048577 elements"},
		"D1.large":             {ErrLimit, "an array of 1048578 octets"},
		"D1.huge[65535,32767]": {nil, ""},
		"D1.most":              {nil, ""},
		"D1" + strings.Repeat(".x", maxTypeDepth+1): {ErrLimit, "members in each other"},
		"D1" + strings.Repeat(".x", maxTypeDepth):   {ErrName, `no member "x"`},
	} {
		v, err := program.Variable(name)
		if want.err == nil && want.text == "" {
			if err != nil {
				t.Error(err)
			}
			continue
		}
		if v != nil || err == nil || want.err != nil && !errors.Is(err, want.err) || !strings.Contains(err.Error(), want.text) {
			t.Errorf("%q: %v, %v; want %v, %q", name, v, err, want.err, want.text)
		} else if !strings.HasPrefix(err.Error(), fmt.Sprintf("s7commplus: %q: ", name)) {
			t.Error(err)
		}
	}
	// The number of an element has 32 bits.
	large := Member{DataType: 5, Dimensions: []Dimension{{0, math.MaxUint32}, {0, 2}}}
	if n, err := position(large, []int64{math.MaxUint32 / 2, 1}); n != math.MaxUint32 || err != nil {
		t.Error(n, err)
	}
	if _, err := position(large, []int64{math.MaxUint32/2 + 1, 0}); err == nil {
		t.Error("an element with a number over 32 bits")
	}
}

// A Variable does not change with the Program that it is from.
func TestVariableKeepsItsOwn(t *testing.T) {
	p := oneBlock(decl{name: "row", id: 9, typ: 5, dims: []Dimension{{0, 2}}})
	p.values["1.9"] = "1007 02 0001 0002"
	s, program := p.browsed(t)
	v := variables(t, program, "D1.row")[0]
	program.Blocks[0].Type.Members[0].Dimensions[0] = Dimension{5, 5}
	program.Blocks[0].Name = "Other"
	results, err := s.Read(t.Context(), v)
	if err != nil || outcomes(results) != "[]int16 [1 2]" {
		t.Error(outcomes(results), err)
	}
}

// Values as PLCSIM Advanced returned them for a CPU 1511 with firmware V2.9,
// says s7commplus-python, tests/test_s7_values.py: the octets, there without
// what is around them. And ones that are no value, or come in another form.
func TestReadValues(t *testing.T) {
	const (
		str8  = "1002 0a 08"
		wstr4 = "1003 06 0004"
	)
	tests := []struct {
		typ      DataType
		length   uint16
		in, want string // want is a part of the error when it does not begin with a Go type
	}{
		{40, 0, "0001 01", "bool true"},
		{1, 0, "0001 00", "bool false"},
		{1, 0, "0001 02", "(not a value of the type of the variable: Bool cannot be 16#02)"},
		{40, 0, "0001 ff", "cannot be 16#FF"},
		{1, 0, "0002 01", "Bool came as a value of type 0x02, and not as a value of type 0x01"},
		{2, 0, "000a 12", "uint8 18"},
		{2, 0, "0002 12", "Byte came as a value of type 0x02, and not as a value of type 0x0A"},
		{3, 0, "0002 41", "uint8 65"},
		{3, 0, "000a 41", "Char came as a value of type 0x0A"},
		{4, 0, "000b 1234", "uint16 4660"},
		{4, 0, "0003 1234", "came as a value of type 0x03"},
		{5, 0, "0007 fb2e", "int16 -1234"},
		{5, 0, "0003 fb2e", "came as a value of type 0x03"},
		{5, 0, "0008 05", "came as a value of type 0x08"},
		{5, 0, "0000", "came as a value of type 0x00"},
		{5, 0, "1007 01 fb2e", "Int came as an array of type 0x07, and not as a value of type 0x07"},
		{6, 0, "000c 12345678", "uint32 305419896"},
		{7, 0, "0008 f8bb40", "int32 -123456"},
		{7, 0, "0004 05", "came as a value of type 0x04"},
		{8, 0, "000e 40600000", "float32 3.5"},
		{8, 0, "000f 4002000000000000", "came as a value of type 0x0F"},
		{48, 0, "000f 4002000000000000", "float64 2.25"},
		{9, 0, "0003 346f", "time.Time 2026-10-02 00:00:00 +0000 UTC"},
		{9, 0, "0003 0000", "time.Time 1990-01-01 00:00:00 +0000 UTC"},
		{10, 0, "0004 " + vlq(0x02b32980, false), "time.Duration 12h34m56s"},
		{10, 0, "0004 " + vlq(24*3600*1000-1, false), "time.Duration 23h59m59.999s"},
		{10, 0, "0004 " + vlq(24*3600*1000, false), "Time_Of_Day cannot be 16#"},
		{11, 0, "0008 8768", "time.Duration 1s"},
		{11, 0, "0008 ffffec3c", "time.Duration -2.5s"},
		{12, 0, "000b 0200", "time.Duration 2s"},
		{12, 0, "000b 1250", "time.Duration 25s"},
		{12, 0, "000b 2999", "time.Duration 16m39s"},
		{12, 0, "000b 3999", "time.Duration 2h46m30s"},
		{12, 0, "000b 4000", "S5Time cannot be 16#4000"},
		{12, 0, "000b 00fa", "S5Time cannot be 16#00FA"},
		{12, 0, "000b 00a0", "S5Time cannot be 16#00A0"},
		{12, 0, "000b 000a", "S5Time cannot be 16#000A"},
		{12, 0, "000b 0a00", "S5Time cannot be 16#0A00"},
		{14, 0, "1002 08 9001010000000002", "time.Time 1990-01-01 00:00:00 +0000 UTC"},
		{14, 0, "1002 08 2610021234561237", "time.Time 2026-10-02 12:34:56.123 +0000 UTC"},
		{14, 0, "1002 08 8912312359599991", "time.Time 2089-12-31 23:59:59.999 +0000 UTC"},
		{14, 0, "1002 08 9a01010000000002", "Date_And_Time cannot be 16#9A01010000000002"},
		{14, 0, "1002 08 2613010000000002", "cannot be"},
		{14, 0, "1002 08 2600010000000002", "cannot be"},
		{14, 0, "1002 08 2602300000000002", "cannot be"},
		{14, 0, "1002 08 2600000000000002", "cannot be"},
		{14, 0, "1002 08 2604310000000002", "cannot be"},
		{14, 0, "1002 08 2801290000000002", "time.Time 2028-01-29 00:00:00 +0000 UTC"},
		{14, 0, "1002 08 2601012400000002", "cannot be"},
		{14, 0, "1002 08 2601010060000002", "cannot be"},
		{14, 0, "1002 08 2601010000600002", "cannot be"},
		{14, 0, "1002 08 26010100000000a2", "cannot be"},
		{14, 0, "1002 07 90010100000000", "came with 7 elements, and not with 8"},
		{14, 0, "0002 08", "came as a value of type 0x02, and not as an array of type 0x02"},
		{19, 8, str8 + "03 6162630000000000", "string abc"},
		{19, 8, str8 + "00 6162630000000000", "string "},
		{19, 8, str8 + "08 6162636465666768", "string abcdefgh"},
		{19, 8, str8 + "09 6162636465666768", "String cannot be 16#08096162636465666768"},
		{19, 8, "1002 0a 09 03 6162630000000000", "String cannot be"},
		{19, 8, "1002 09 08 03 61626300000000", "came with 9 elements, and not with 10"},
		{19, 8, "1003 05 0803 6162 6300 0000 0000", "came as an array of type 0x03"},
		{19, 20, "1002 16 14 077363726174636800000000000000000000000000", "string scratch"}, // recorded, but for the flag 0x80
		{62, 4, wstr4 + "0003 0077 00e4 0068 0000", "string w\u00e4h"},
		{62, 4, wstr4 + "0005 0077 00e4 0068 0000", "WString cannot be"},
		{62, 4, "1003 06 0005 0003 0077 00e4 0068 0000", "WString cannot be"},
		{62, 4, wstr4 + "0001 d7ff 0000 0000 0000", "string \ud7ff"},
		{62, 4, wstr4 + "0001 d800 0000 0000 0000", "WString cannot be"},
		{62, 10, "9003 0c 000a 0007 0073 0063 0072 0061 0074 0063 0068 0000 0000 0000", "string scratch"}, // recorded
		{62, 10, "9003 0c 000a 000b 0073 0063 0072 0061 0074 0063 0068 0000 0000 0000", "WString cannot be 16#000A000B007300630072006100740063..."},
		{61, 0, "0003 0020", "int32 32"},
		{61, 0, "0003 d7ff", "int32 55295"},
		{61, 0, "0003 d800", "WChar cannot be 16#D800"},
		{49, 0, "0005 " + vlq(12345678901234, false), "uint64 12345678901234"},
		{50, 0, "0009 7f", "int64 -1"},
		{51, 0, "000d 123456789abcdef0", "uint64 1311768467463790320"},
		{52, 0, "0002 c8", "uint8 200"},
		{53, 0, "0003 ea60", "uint16 60000"},
		{54, 0, "0004 " + vlq(4000000000, false), "uint32 4000000000"},
		{55, 0, "0006 fb", "int8 -5"},
		{64, 0, "0011 7e", "time.Duration -2ns"},
		{65, 0, "0005 7f", "time.Duration 127ns"},
		{65, 0, "0005 " + vlq(86399999999999, false), "time.Duration 23h59m59.999999999s"},
		{65, 0, "0005 " + vlq(86400000000000, false), "LTime_Of_Day cannot be"},
		{66, 0, "0010 17979cfe3d85cd15", "time.Time 2023-11-14 22:13:20.123456789 +0000 UTC"},
		{66, 0, "0010 7fffffffffffffff", "time.Time 2262-04-11 23:47:16.854775807 +0000 UTC"},
		{66, 0, "0010 8000000000000000", "cannot be"},
	}
	var decls []decl
	var names []string
	values := map[string]string{}
	for i, tt := range tests {
		id := uint32(i + 9)
		decls = append(decls, decl{name: fmt.Sprintf("m%d", i), id: id, typ: tt.typ, length: tt.length})
		names = append(names, fmt.Sprintf("D1.m%d", i))
		values[fmt.Sprintf("1.%d", id)] = tt.in
	}
	p := oneBlock(decls...)
	p.values = values
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, names...)...)
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		got := outcomes(results[i : i+1])
		if bad := results[i].Err != nil; bad && (!errors.Is(results[i].Err, ErrValue) || !strings.Contains(got, tt.want)) || !bad && got != tt.want {
			t.Errorf("%s 16#%s: %s; want %s", tt.typ, tt.in, got, tt.want)
		}
	}
}

// Every type of the system, with the type of value and the Go type that it has.
// The first octet is over 7F, so that a sign and a type of variable length show.
func TestReadSystemTypes(t *testing.T) {
	const (
		asByte  = "000a fe|uint8 254"
		asWord  = "000b fffe|uint16 65534"
		asInt   = "0007 fffe|int16 -2"
		asDWord = "000c fffffffe|uint32 4294967294"
		asUInt  = "0003 fffe|uint16 65534"
	)
	asUDInt := "0004 " + vlq(4294967294, false) + "|uint32 4294967294"
	tests := []struct {
		typ      DataType
		name, as string
	}{
		{128, "AOM_IDENT", asDWord},
		{129, "EVENT_ANY", asDWord},
		{130, "EVENT_ATT", asDWord},
		{134, "EVENT_HWINT", asDWord},
		{144, "HW_ANY", asWord},
		{145, "HW_IOSYSTEM", asWord},
		{146, "HW_DPMASTER", asWord},
		{147, "HW_DEVICE", asWord},
		{148, "HW_DPSLAVE", asWord},
		{149, "HW_IO", asWord},
		{150, "HW_MODULE", asWord},
		{151, "HW_SUBMODULE", asWord},
		{152, "HW_HSC", asWord},
		{153, "HW_PWM", asWord},
		{154, "HW_PTO", asWord},
		{155, "HW_INTERFACE", asWord},
		{156, "HW_IEPORT", asWord},
		{160, "OB_ANY", asInt},
		{161, "OB_DELAY", asInt},
		{162, "OB_TOD", asInt},
		{163, "OB_CYCLIC", asInt},
		{164, "OB_ATT", asInt},
		{168, "CONN_ANY", asWord},
		{169, "CONN_PRG", asWord},
		{170, "CONN_OUC", asWord},
		{171, "CONN_R_ID", asDWord},
		{173, "PORT", asUInt},
		{174, "RTM", asUInt},
		{175, "PIP", asUInt},
		{192, "OB_PCYCLE", asInt},
		{193, "OB_HWINT", asInt},
		{195, "OB_DIAG", asInt},
		{196, "OB_TIMEERROR", asInt},
		{197, "OB_STARTUP", asInt},
		{200, "OPC_UA_LocalizedTextEncodingMask", asByte},
		{201, "OPC_UA_ByteStringActualLength", asUDInt},
		{208, "DB_ANY", asUInt},
		{209, "DB_WWW", asUInt},
		{210, "DB_DYN", asUInt},
	}
	p, listed := oneBlock(), map[DataType]bool{}
	var names []string
	for i, tt := range tests {
		id := uint32(i + 9)
		p.types[typeOfBlock] = append(p.types[typeOfBlock], decl{name: tt.name, id: id, typ: tt.typ})
		in, _, _ := strings.Cut(tt.as, "|")
		p.values[fmt.Sprintf("1.%d", id)] = in
		names, listed[tt.typ] = append(names, "D1."+tt.name), true
	}
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, names...)...)
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		_, want, _ := strings.Cut(tt.as, "|")
		if got := outcomes(results[i : i+1]); got != want || tt.typ.String() != tt.name {
			t.Errorf("%d, %s, is named %s: %s; want %s", tt.typ, tt.name, tt.typ, got, want)
		}
	}
	const firstOfSystem = 128
	for typ := range kinds {
		if typ >= firstOfSystem && !listed[typ] {
			t.Errorf("%s, %d, is not in this list", typ, typ)
		}
	}
}

func TestReadArrays(t *testing.T) {
	tests := []struct {
		typ      DataType
		count    uint32
		in, want string
	}{
		{2, 3, "100a 03 010203", "[]uint8 [1 2 3]"},
		{5, 2, "1007 02 0001 fffe", "[]int16 [1 -2]"},
		{5, 2, "9007 02 0001 fffe", "[]int16 [1 -2]"}, // the flag that the recorded texts have
		{6, 2, "100c 02 deadbeef 00000001", "[]uint32 [3735928559 1]"},
		{8, 1, "100e 01 40600000", "[]float32 [3.5]"},
		{9, 1, "1003 01 346f", "[]time.Time [2026-10-02 00:00:00 +0000 UTC]"},
		{12, 2, "100b 02 0200 1250", "[]time.Duration [2s 25s]"},
		{12, 2, "100b 02 0200 0a00", "S5Time cannot be 16#02000A00"},
		{61, 1, "1003 01 0041", "[]int32 [65]"},
		{5, 2, "1007 01 0001", "Int came with 1 elements, and not with 2"},
		{5, 2, "1007 03 0001 0002 0003", "Int came with 3 elements, and not with 2"},
		{5, 2, "1003 02 0001 0002", "came as an array of type 0x03, and not as an array of type 0x07"},
		{5, 1, "0007 0001", "came as a value of type 0x07, and not as an array of type 0x07"},
		{4, 9, "100b 09" + strings.Repeat("0000", 9), "[]uint16 [0 0 0 0 0 0 0 0 0]"},
		{12, 9, "100b 09" + strings.Repeat("0000", 8) + "ffff", "cannot be 16#" + strings.Repeat("0", 32) + "..."},
	}
	for i, tt := range tests {
		p := oneBlock(decl{name: "a", id: 9, typ: tt.typ, dims: []Dimension{{0, tt.count}}})
		p.values["1.9"] = tt.in
		s, program := p.browsed(t)
		results, err := s.Read(t.Context(), variables(t, program, "D1.a")...)
		if err != nil {
			t.Fatal(err)
		}
		got := outcomes(results)
		if bad := results[0].Err != nil; bad && (!errors.Is(results[0].Err, ErrValue) || !strings.Contains(got, tt.want)) || !bad && got != tt.want {
			t.Errorf("%d: %s; want %s", i, got, tt.want)
		}
	}
}

func TestValue(t *testing.T) {
	if v, err := Value[int16](Result{Value: int16(5)}); v != 5 || err != nil {
		t.Error(v, err)
	}
	if v, err := Value[int32](Result{Value: int16(5)}); v != 0 || !errors.Is(err, ErrValue) || !strings.Contains(err.Error(), "a int16, and not a int32") {
		t.Error(v, err)
	}
	if v, err := Value[[]int16](Result{Err: ErrStale}); v != nil || err != ErrStale {
		t.Error(v, err)
	}
	if _, err := Value[string](Result{}); !errors.Is(err, ErrValue) {
		t.Error(err)
	}
}
