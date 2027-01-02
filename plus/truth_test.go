// SPDX-License-Identifier: MIT

package plus

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// vlq writes a number of variable length, with a sign or without.
func vlq(n uint64, signed bool) string {
	size := 1
	for ; size < 9; size++ {
		if shift := 64 - 7*size; signed && int64(n)<<shift>>shift == int64(n) || !signed && n<<shift>>shift == n {
			break
		}
	}
	var b []byte
	if size == 9 {
		b, n, size = []byte{byte(n)}, n>>8, 8
		n |= 1 << 63 // every group but the last octet goes on
		for i := range size {
			b = append([]byte{byte(n>>(7*i)) | 0x80}, b...)
		}
		return hex.EncodeToString(b)
	}
	for i := range size {
		o := byte(n>>(7*i)) & 0x7F
		if i > 0 {
			o |= 0x80
		}
		b = append([]byte{o}, b...)
	}
	return hex.EncodeToString(b)
}

// How the tests send the types in s7-ground-truth: the number of the data type,
// the type of the value, and its form. This is what S7CommPlusDriver expects.
var truthTypes = map[string]struct {
	typ  DataType
	wire byte
	form string
}{
	"BOOL": {1, 0x01, "fixed"}, "BYTE": {2, 0x0A, "fixed"}, "CHAR": {3, 0x02, "fixed"}, "WORD": {4, 0x0B, "fixed"}, "INT": {5, 0x07, "fixed"},
	"DWORD": {6, 0x0C, "fixed"}, "DINT": {7, 0x08, "signed"}, "REAL": {8, 0x0E, "fixed"}, "DATE": {9, 0x03, "fixed"},
	"TIME_OF_DAY": {10, 0x04, "number"}, "TIME": {11, 0x08, "signed"}, "S5TIME": {12, 0x0B, "fixed"}, "DATE_AND_TIME": {14, 0x02, "array"},
	"STRING": {19, 0x02, "array"}, "LREAL": {48, 0x0F, "fixed"}, "ULINT": {49, 0x05, "number"}, "LINT": {50, 0x09, "signed"}, "LWORD": {51, 0x0D, "fixed"},
	"USINT": {52, 0x02, "fixed"}, "UINT": {53, 0x03, "fixed"}, "UDINT": {54, 0x04, "number"}, "SINT": {55, 0x06, "fixed"},
	"WCHAR": {61, 0x03, "fixed"}, "WSTRING": {62, 0x03, "wide"}, "LTIME": {64, 0x11, "signed"}, "LTOD": {65, 0x05, "number"}, "LDT": {66, 0x10, "fixed"},
	"DTL":       {67, 0, "members"},
	"EVENT_ANY": {129, 0x0C, "fixed"}, "HW_IO": {149, 0x0B, "fixed"}, "OB_ANY": {160, 0x07, "fixed"}, "CONN_R_ID": {171, 0x0C, "fixed"},
	"OPC_UA_LOCALIZEDTEXTENCODINGMASK": {200, 0x0A, "fixed"}, "OPC_UA_BYTESTRINGACTUALLENGTH": {201, 0x04, "number"}, "DB_ANY": {208, 0x03, "fixed"},
}

// truthValue is the value in the file as the Go type of the data type.
func truthValue(t *testing.T, typ string, raw json.RawMessage) any {
	t.Helper()
	text := strings.Trim(string(raw), `"`)
	number := func() int64 { n, err := strconv.ParseInt(text, 10, 64); must(err); return n }
	unsigned := func() uint64 { n, err := strconv.ParseUint(text, 10, 64); must(err); return n }
	moment := func(layout string) time.Time { v, err := time.Parse(layout, text); must(err); return v }
	var s string
	switch typ {
	case "BOOL":
		return text == "true"
	case "BYTE", "USINT", "OPC_UA_LOCALIZEDTEXTENCODINGMASK":
		return uint8(unsigned())
	case "WORD", "UINT", "HW_IO", "DB_ANY":
		return uint16(unsigned())
	case "DWORD", "UDINT", "EVENT_ANY", "CONN_R_ID", "OPC_UA_BYTESTRINGACTUALLENGTH":
		return uint32(unsigned())
	case "LWORD", "ULINT":
		return unsigned()
	case "SINT":
		return int8(number())
	case "INT", "OB_ANY":
		return int16(number())
	case "DINT":
		return int32(number())
	case "LINT":
		return number()
	case "REAL":
		v, err := strconv.ParseFloat(text, 32)
		must(err)
		return float32(v)
	case "LREAL":
		v, err := strconv.ParseFloat(text, 64)
		must(err)
		return v
	case "TIME", "S5TIME", "TIME_OF_DAY":
		return time.Duration(number()) * time.Millisecond
	case "LTIME", "LTOD":
		return time.Duration(number())
	case "DATE":
		return moment("2006-01-02")
	case "DATE_AND_TIME", "LDT", "DTL":
		return moment("2006-01-02T15:04:05")
	case "CHAR":
		must(json.Unmarshal(raw, &s))
		return byte([]rune(s)[0])
	case "WCHAR":
		must(json.Unmarshal(raw, &s))
		return []rune(s)[0]
	case "STRING", "WSTRING":
		must(json.Unmarshal(raw, &s))
		if typ == "STRING" { // the characters as they are, of the code page Windows-1252
			b := make([]byte, 0, len(s))
			for _, r := range s {
				b = append(b, byte(r))
			}
			s = string(b)
		}
		return s
	}
	t.Fatalf("type %s", typ)
	return nil
}

// The values of s7-ground-truth, with the octets that its author read from the
// memory of CPUs. The fake CPU puts them in values as the sources say.
func TestReadGroundTruth(t *testing.T) {
	raw, err := os.ReadFile("testdata/s7-ground-truth/values.json")
	must(err)
	var truth []struct {
		Path, Datatype string
		Raw            string `json:"raw_hex"`
		Value          json.RawMessage
	}
	must(json.Unmarshal(raw, &truth))
	if len(truth) != 216 {
		t.Fatalf("%d values", len(truth))
	}
	var decls []decl
	var names []string
	values, seen := map[string]string{}, map[string]bool{}
	p := oneBlock()
	for i, v := range truth {
		name, length, _ := strings.Cut(strings.TrimSuffix(v.Datatype, "]"), "[")
		tt, ok := truthTypes[name]
		if !ok {
			t.Fatalf("type %s", name)
		}
		seen[name] = true
		n, _ := strconv.Atoi(length)
		octets := unhex(v.Raw)
		number := new(big8).set(octets)
		value := fmt.Sprintf("00%02x", tt.wire)
		switch tt.form {
		case "fixed":
			value += v.Raw
		case "number":
			value += vlq(number.unsigned, false)
		case "signed":
			value += vlq(uint64(number.signed), true)
		case "array":
			value = fmt.Sprintf("10%02x", tt.wire) + vlq(uint64(len(octets)), false) + v.Raw
		case "wide":
			value = fmt.Sprintf("10%02x", tt.wire) + vlq(uint64(len(octets)/2), false) + v.Raw
		}
		id := uint32(i + 100)
		d := decl{name: fmt.Sprintf("m%d", i), id: id, typ: tt.typ, length: uint16(n)}
		if tt.form == "members" {
			d.inner, p.types[typeDTL] = typeDTL, dtl()
			for k, size := range []int{2, 1, 1, 1, 1, 1, 1, 4} {
				member := new(big8).set(octets[:size])
				octets = octets[size:]
				values[fmt.Sprintf("1.%d.%d", id, k+1)] = []string{fmt.Sprintf("0002%02x", member.unsigned), fmt.Sprintf("0003%04x", member.unsigned), "", "0004" + vlq(member.unsigned, false)}[size-1]
			}
		}
		decls = append(decls, d)
		names = append(names, fmt.Sprintf("D1.m%d", i))
		values[fmt.Sprintf("1.%d", id)] = value
	}
	if len(seen) != len(truthTypes) {
		t.Errorf("%d types", len(seen))
	}
	p.types[typeOfBlock], p.values = decls, values
	s, program := p.browsed(t)
	results, err := s.Read(t.Context(), variables(t, program, names...)...)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		typ, _, _ := strings.Cut(truth[i].Datatype, "[")
		if want := truthValue(t, typ, truth[i].Value); r.Err != nil || !reflect.DeepEqual(r.Value, want) {
			t.Errorf("%s %s 16#%.40s: %T %v, %v; want %T %v", truth[i].Path, truth[i].Datatype, truth[i].Raw, r.Value, r.Value, r.Err, want, want)
		}
	}
}

// big8 is a number of up to eight octets.
type big8 struct {
	unsigned uint64
	signed   int64
}

func (n *big8) set(b []byte) *big8 {
	if len(b) == 0 || len(b) > 8 {
		return n
	}
	for _, o := range b {
		n.unsigned = n.unsigned<<8 | uint64(o)
	}
	shift := 64 - 8*len(b)
	n.signed = int64(n.unsigned<<shift) >> shift
	return n
}

// addressText writes an address as TIA Portal and the corpus of s7commplus-lean do.
func addressText(v *Variable) string {
	a := v.address()
	s := fmt.Sprintf("%08X", a.Block)
	for _, n := range a.Path {
		s += fmt.Sprintf(".%X", n)
	}
	return s
}

// The addresses of elements that TIA Portal shows for the block of the
// recording, as s7commplus-python has them: tests/fixtures/s7_1500_db_alltypes_std.py.
func TestVariableAddressesInTIAPortal(t *testing.T) {
	s := opened(t, pinned(), project{map[uint32]string{wire.ProgramID: programOf(dataBlock(41)), 0x92000029: recordings(t)["types_scalars_and_arrays"]},
		map[uint32]string{0x8A0E0029: typeID(0x92000029)}}.serve)
	p, err := s.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"aBool[0]": "28.0", "aBool[7]": "28.7", "aBool[8]": "28.8", "aBool[9]": "28.9",
		"aInt[-2]": "29.0", "aInt2d[0,0]": "2A.0", "aString[0]": "2B.0",
		"aBool2d[0,0]": "2C.0", "aBool2d[0,4]": "2C.4", "aBool2d[1,0]": "2C.8", "aBool2d[1,4]": "2C.C",
		"aBool2d[2,0]": "2C.10", "aBool2d[2,2]": "2C.12", "aBool2d[2,4]": "2C.14", "aAfter2d": "2D",
	} {
		v, err := p.Variable("DY." + name)
		if err != nil {
			t.Error(err)
		} else if got := addressText(v); got != "8A0E0029."+want {
			t.Errorf("%s is %s, want %s", name, got, want)
		}
	}
}

// everyValue calls f with the name of each single value in t, as the corpus
// writes it, and the address that this package gives it. It goes on where Browse
// sets Err: the programs of the corpus are made up, with texts that have no
// length and members that share a name, and only the addresses count here.
func everyValue(t *Type, block uint32, name string, steps []step, f func(name, address string)) {
	for _, m := range t.Members {
		m.Err = nil
		one := Type{Members: []Member{m}}
		count := uint32(1)
		for _, d := range m.Dimensions {
			count *= d.Count
		}
		for n := range count {
			part, index := namePart{name: m.Name}, ""
			for i := range m.Dimensions { // the last one is the fastest
				d := m.Dimensions[len(m.Dimensions)-1-i]
				at := int64(d.Lower) + int64(n%d.Count)
				part.index = append([]int64{at}, part.index...)
				index = fmt.Sprintf(",%d", at) + index
				n /= d.Count
			}
			if index != "" {
				index = "[" + index[1:] + "]"
			}
			s, in, err := one.step(part)
			must(err)
			steps, name := append(slices.Clone(steps), s), name+"."+m.Name+index
			if in != nil {
				everyValue(in, block, name, steps, f)
			} else {
				f(name, addressText(&Variable{id: block, steps: steps}))
			}
		}
	}
}

// The small programs in the corpus of s7commplus-lean, for which that project
// gives the address of each value.
func TestVariableAddressesInCorpus(t *testing.T) {
	raw, err := os.ReadFile("internal/wire/testdata/s7commplus-lean/decode.json")
	must(err)
	var cases []struct {
		ID, Kind string
		Input    string `json:"input_hex"`
		Expected struct{ Status, Result string }
	}
	must(json.Unmarshal(raw, &cases))
	programs, same, refused, positions := 0, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range cases {
		if c.Kind != "tags" {
			continue
		}
		programs++
		in := unhex(c.Input)
		take := func(n int) []byte { b := in[:n]; in = in[n:]; return b }
		id := func() uint32 { return binary.BigEndian.Uint32(take(4)) }
		list := func() string { // up to the empty block at its end
			start := in
			for {
				if n := int(binary.BigEndian.Uint16(take(2))); n > 0 {
					take(n)
					continue
				}
				return hex.EncodeToString(start[:len(start)-len(in)])
			}
		}
		explore, kinds, blocks := map[uint32]string{}, map[uint32]string{}, ""
		for range take(1)[0] {
			typ := id()
			take(4) // its size
			explore[typ] = fmt.Sprintf("00 00000219 05 a1 %08x 837f 20 00 ab %s ac %s a2 00000000", typ, list(), list())
		}
		for range take(1)[0] {
			name := take(int(binary.BigEndian.Uint16(take(2))))
			block, typ := id(), id()
			if block>>16 != dataBlocks {
				continue
			}
			kinds[block] = typeID(typ)
			blocks += fmt.Sprintf("a1 %08x 940e 00 00 a3 8169 0015 %02x %x a3 9359 0003 %04x a2", block, len(name), name, block&0xFFFF)
		}
		explore[wire.ProgramID] = programOf(blocks)
		s := opened(t, pinned(), project{explore, kinds}.serve)
		p, err := s.Browse(t.Context())
		if err != nil {
			t.Fatal(c.ID, err)
		}
		have := map[string][]string{}
		for _, b := range p.Blocks {
			if b.Type != nil {
				everyValue(b.Type, b.ID, b.Name, nil, func(name, address string) { have[name] = append(have[name], address) })
			}
		}
		for entry := range strings.SplitSeq(c.Expected.Result, ";") {
			f := strings.Split(entry, "/") // the name, the address, the data type and more, or none of that
			if len(f) < 7 || !strings.HasPrefix(f[1], "8A0E") {
				continue
			}
			name := string(unhex(f[0]))
			key := c.ID + name + f[1]
			// The number of an element, from the bounds that the corpus gives,
			// with the last dimension first. Those of an element that is in one
			// of another array come together with the others, and are left out.
			if start := strings.LastIndex(name, "["); f[6] != "" && strings.HasSuffix(name, "]") && strings.Count(name[start:], ",") == strings.Count(f[6], ",") {
				m := Member{DataType: DataType(atoi(f[2]))}
				for d := range strings.SplitSeq(f[6], ",") {
					lower, count, _ := strings.Cut(d, "+")
					m.Dimensions = append([]Dimension{{int32(atoi(lower)), uint32(atoi(count))}}, m.Dimensions...)
				}
				var index []int64
				for i := range strings.SplitSeq(strings.Trim(name[start:], "[]"), ",") {
					index = append(index, atoi(i))
				}
				got, err := position(m, index)
				if want := f[1][strings.LastIndex(f[1], ".")+1:]; err != nil || fmt.Sprintf("%X", got) != want {
					t.Errorf("%s: %s is element %X, %v; want %s", c.ID, name, got, err, want)
				}
				positions[key] = true
			}
			// Browse refuses more of what was made up than the corpus does.
			switch found := have[name]; {
			case len(found) == 0:
				refused[key] = true
			case !slices.Contains(found, f[1]):
				t.Errorf("%s: %s is %s, and in the corpus %s", c.ID, name, found, f[1])
			default:
				same[key] = true
			}
		}
	}
	if programs != 12 || len(same) != 64 || len(refused) != 265 || len(positions) != 278 {
		t.Errorf("%d programs: %d addresses are the same, %d are not there; %d positions", programs, len(same), len(refused), len(positions))
	}
}

func atoi(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	must(err)
	return n
}
