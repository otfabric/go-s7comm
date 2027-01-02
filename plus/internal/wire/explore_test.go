// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
)

// recordings are replies of a CPU, from the tests of s7commplus-python.
func recordings(t testing.TB) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/s7commplus-python/recordings.json")
	if err != nil {
		t.Fatal(err)
	}
	var text map[string]string
	if err := json.Unmarshal(raw, &text); err != nil {
		t.Fatal(err)
	}
	all := map[string][]byte{}
	for name, s := range text {
		all[name] = unhex(t, s)
	}
	return all
}

// How far the member behind a matrix of Bool is from it, in the recordings. A
// decoder skips these offsets. The distances fit rows that are filled up to
// eight elements, in standard access with an element in a bit, and in optimized
// access with an element in an octet. They show the room that a matrix takes,
// and not the number of an element in an address. In optimized access they also
// fit a matrix that is filled up to 16 octets as a whole, as the array of ten
// before it is.
func TestRecordedMatrixOfBool(t *testing.T) {
	all := recordings(t)
	offset := func(recording, member string) int {
		_, rest, ok := bytes.Cut(all[recording], unhex(t, member))
		if !ok {
			t.Fatalf("%s: no %s", recording, member)
		}
		return int(binary.LittleEndian.Uint32(rest))
	}
	for _, tt := range []struct {
		what, recording, member, next string // number, checksum, type, flags, lengths
		want                          int
	}{
		{"aBool2d : Array[0..2, 0..4] of Bool, to the next word", "types_scalars_and_arrays",
			"2c000000 2ded9922 01bac008 00000000", "2d000000 467bef0b 058ac008", 3 + 1},
		{"BoolArr : Array[0..9] of Bool", "types_structures",
			"15000000 4ebe6a78 28aac000 00000000", "16000000 99e7dd41 28bac000 00000000", 16},
		{"BoolMatrix : Array[0..1, 0..2] of Bool", "types_structures",
			"16000000 99e7dd41 28bac000 00000000", "17000000 0fb3d183 11dac000 00000000", 2 * 8},
	} {
		from := offset(tt.recording, tt.member)
		to := offset(tt.recording, tt.next)
		if tt.recording == "types_scalars_and_arrays" {
			to &= 0xFFFF // the next member is a single one, with two offsets of 16 bits
		}
		if to-from != tt.want {
			t.Errorf("%s takes %d, want %d", tt.what, to-from, tt.want)
		}
	}
}

// What the recordings have. The names and types of the members are compared
// with their declarations in TestBrowseRecordings of package plus.
func TestDecodeExploreRecordings(t *testing.T) {
	want := map[string]string{
		"program":                  "00000003/2520 PLCProgram, 8A0E0001/2574 Read_only no 1, 8A0E0002/2574 Data_block_2 no 2",
		"types_scalars_and_arrays": "00000219/534, 92000029/511 37 members",
		"types_structures": "00000219/534, 92040069/511 2 members, 9102000F/511 1 members, 9101000F/511 1 members, 92020069/511 1 members, " +
			"92030069/511 2 members, 9100000F/511 3 members, 92000069/511 17 members, 9200006B/511 6 members",
		"types_system":            "00000219/534, 92000053/511 7 members, 92000054/511 16 members",
		"types_iec_timer":         "00000219/534, 0200401F/511 6 members",
		"types_structure_of_bool": "00000219/534, 9205006C/511 10 members",
		"types_standard_block":    "00000219/534, 92000001/511 22 members",
	}
	all := recordings(t)
	if len(all) != len(want) {
		t.Errorf("%d recordings, want %d", len(all), len(want))
	}
	for name, in := range all {
		objects, err := DecodeExplore(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []string
		for _, o := range objects {
			s := fmt.Sprintf("%08X/%d", o.ID, o.Class)
			if o.Name != "" {
				s += " " + o.Name
			}
			if o.HasNumber {
				s += fmt.Sprintf(" no %d", o.Number)
			}
			if len(o.Members) > 0 {
				s += fmt.Sprintf(" %d members", len(o.Members))
			}
			if len(o.Members) != len(o.Names) || o.Err != nil {
				t.Errorf("%s: %s with %d names, %v", name, s, len(o.Names), o.Err)
			}
			got = append(got, s)
		}
		if s := strings.Join(got, ", "); s != want[name] {
			t.Errorf("%s:\n got %s\nwant %s", name, s, want[name])
		}
		for n := range in {
			if _, err := DecodeExplore(in[:n]); !errors.Is(err, ErrMalformed) {
				t.Fatalf("%s, first %d octets: %v", name, n, err)
			}
		}
	}
}

// member is one member on the wire: number 9, with the type and flags given.
func member(typ byte, flags uint16, rest string) string {
	return fmt.Sprintf("09000000 11223344 %02x %04x 88 %s", typ, flags, rest)
}

const (
	twoOffsets = "0a000000 14000000 "
	fourSizes  = "01000000 02000000 03000000 04000000 "
	noBounds   = "00000000 00000000 00000000 00000000 00000000 00000000 "
)

func TestDecodeMember(t *testing.T) {
	const structID = "0f000091 "
	matrix := func(count, lower, counts string) string { return twoOffsets + "00000000 " + count + lower + counts }
	tests := []struct {
		name    string
		in      string
		want    Member
		problem string // in Err
	}{
		{"plain", member(5, 0x8AC0, "0200 0200"), Member{Type: 5, Flags: 0x8AC0}, ""},
		{"plain, inner", member(1, 0x1A83, "0200 0200"), Member{Type: 1, Flags: 0x1A83}, ""},
		{"text", member(19, 0x9AC0, "0a00 0c00"+twoOffsets), Member{Type: 19, Flags: 0x9AC0, Length: 10}, ""},
		{"text, inner, numbers swapped", member(19, 0x2A80, "2200 2000"+twoOffsets), Member{Type: 19, Flags: 0x2A80, Length: 32}, ""},
		{"wide text", member(62, 0x9AC0, "fe00 0001"+twoOffsets), Member{Type: 62, Flags: 0x9AC0, Length: 254}, ""},
		{"text of length 0", member(19, 0x9AC0, "0000 0200"+twoOffsets), Member{Type: 19, Flags: 0x9AC0}, ""},
		{"text with other numbers", member(19, 0x9AC0, "0a00 0d00"+twoOffsets), Member{Type: 19, Flags: 0x9AC0}, "declared length"},
		{"text in the layout of a number", member(19, 0x8AC0, "0a00 0c00"), Member{Type: 19, Flags: 0x8AC0}, "declared length"},
		{"array", member(5, 0xAAC0, "0200 0200"+twoOffsets+"feffffff 05000000"),
			Member{Type: 5, Flags: 0xAAC0, Dimensions: []Dimension{{-2, 5}}}, ""},
		{"array, inner", member(5, 0x3A80, "0200 0200"+twoOffsets+"01000000 05000000"),
			Member{Type: 5, Flags: 0x3A80, Dimensions: []Dimension{{1, 5}}}, ""},
		{"array of texts", member(19, 0xAAC0, "0800 0a00"+twoOffsets+"00000000 02000000"),
			Member{Type: 19, Flags: 0xAAC0, Length: 8, Dimensions: []Dimension{{0, 2}}}, ""},
		{"array of wide texts", member(62, 0xAAC0, "0400 0c00"+twoOffsets+"00000000 02000000"),
			Member{Type: 62, Flags: 0xAAC0, Length: 4, Dimensions: []Dimension{{0, 2}}}, ""},
		// What the Java server of monindo sends for String[10], String[2] and WString[4].
		{"array of texts without a size", member(19, 0xAAC0, "0a00 0000"+twoOffsets+"00000000 02000000"),
			Member{Type: 19, Flags: 0xAAC0, Dimensions: []Dimension{{0, 2}}}, "declared length"},
		{"array of texts without a size, 2", member(19, 0xAAC0, "0200 0000"+twoOffsets+"00000000 02000000"),
			Member{Type: 19, Flags: 0xAAC0, Dimensions: []Dimension{{0, 2}}}, "declared length"},
		{"array of wide texts without a size", member(62, 0xAAC0, "0400 0000"+twoOffsets+"00000000 02000000"),
			Member{Type: 62, Flags: 0xAAC0, Dimensions: []Dimension{{0, 2}}}, "declared length"},
		{"matrix of texts without a size", member(19, 0xBAC0, "0200 0000"+matrix("06000000 ", noBounds, "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 19, Flags: 0xBAC0, Dimensions: []Dimension{{0, 2}, {0, 3}}}, "declared length"},
		{"array of the longest wide texts", member(62, 0xAAC0, "fe3f 0080"+twoOffsets+"00000000 02000000"),
			Member{Type: 62, Flags: 0xAAC0, Length: 0x3FFE, Dimensions: []Dimension{{0, 2}}}, ""},
		{"array of wide texts with a size in characters", member(62, 0xAAC0, "0400 0600"+twoOffsets+"00000000 02000000"),
			Member{Type: 62, Flags: 0xAAC0, Dimensions: []Dimension{{0, 2}}}, "declared length"},
		{"array of two dimensions", member(5, 0xBAC0, "0200 0200"+matrix("06000000 ", "05000000 ffffffff 00000000 00000000 00000000 00000000 ", "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 5, Flags: 0xBAC0, Dimensions: []Dimension{{-1, 2}, {5, 3}}}, ""},
		{"array of six dimensions, inner", member(5, 0x4A80, "0200 0200"+matrix("40000000 ", noBounds, "02000000 02000000 02000000 02000000 02000000 02000000")),
			Member{Type: 5, Flags: 0x4A80, Dimensions: []Dimension{{0, 2}, {0, 2}, {0, 2}, {0, 2}, {0, 2}, {0, 2}}}, ""},
		{"dimensions that do not make the number", member(5, 0xBAC0, "0200 0200"+matrix("07000000 ", noBounds, "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 5, Flags: 0xBAC0}, "number of its elements"},
		{"dimensions whose product wraps", member(5, 0xBAC0, "0200 0200"+matrix("00000000 ", noBounds, "00000080 00000080 00000080 00000080 00000080 00000080")),
			Member{Type: 5, Flags: 0xBAC0}, "number of its elements"},
		{"a dimension left out", member(5, 0xBAC0, "0200 0200"+matrix("03000000 ", noBounds, "00000000 03000000 00000000 00000000 00000000 00000000")),
			Member{Type: 5, Flags: 0xBAC0}, "number of its elements"},
		{"no dimension", member(5, 0xBAC0, "0200 0200"+matrix("01000000 ", noBounds, noBounds)), Member{Type: 5, Flags: 0xBAC0}, "number of its elements"},
		{"structure", member(17, 0xCAC0, "0000 0000"+twoOffsets+structID+fourSizes), Member{Type: 17, Flags: 0xCAC0, Struct: 0x9100000F}, ""},
		{"structure, inner", member(17, 0x5A80, "0000 0000"+twoOffsets+structID+fourSizes), Member{Type: 17, Flags: 0x5A80, Struct: 0x9100000F}, ""},
		{"array of structures", member(17, 0xDAC0, "0000 0000"+twoOffsets+"01000000 02000000 08000000 08000000"+structID+fourSizes),
			Member{Type: 17, Flags: 0xDAC0, Struct: 0x9100000F, Dimensions: []Dimension{{1, 2}}}, ""},
		{"array of structures, inner", member(17, 0x6A80, "0000 0000"+twoOffsets+"01000000 02000000 08000000 08000000"+structID+fourSizes),
			Member{Type: 17, Flags: 0x6A80, Struct: 0x9100000F, Dimensions: []Dimension{{1, 2}}}, ""},
		{"structures in two dimensions", member(17, 0xEAC0, "0000 0000"+matrix("06000000 ", noBounds, "03000000 02000000 00000000 00000000 00000000 00000000")+"08000000 08000000"+structID+fourSizes),
			Member{Type: 17, Flags: 0xEAC0, Struct: 0x9100000F, Dimensions: []Dimension{{0, 2}, {0, 3}}}, ""},
		{"structures in two dimensions, inner", member(17, 0x7A80, "0000 0000"+matrix("06000000 ", noBounds, "03000000 02000000 00000000 00000000 00000000 00000000")+"08000000 08000000"+structID+fourSizes),
			Member{Type: 17, Flags: 0x7A80, Struct: 0x9100000F, Dimensions: []Dimension{{0, 2}, {0, 3}}}, ""},
		{"array of texts, inner", member(19, 0x3A80, "0800 0a00"+twoOffsets+"00000000 02000000"),
			Member{Type: 19, Flags: 0x3A80, Length: 8, Dimensions: []Dimension{{0, 2}}}, ""},
		{"texts in two dimensions", member(19, 0xBAC0, "0800 0a00"+matrix("06000000 ", noBounds, "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 19, Flags: 0xBAC0, Length: 8, Dimensions: []Dimension{{0, 2}, {0, 3}}}, ""},
		{"wide texts in two dimensions", member(62, 0xBAC0, "0400 0c00"+matrix("06000000 ", noBounds, "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 62, Flags: 0xBAC0, Length: 4, Dimensions: []Dimension{{0, 2}, {0, 3}}}, ""},
		{"wide texts in two dimensions with a size in characters", member(62, 0xBAC0, "0400 0600"+matrix("06000000 ", noBounds, "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 62, Flags: 0xBAC0, Dimensions: []Dimension{{0, 2}, {0, 3}}}, "declared length"},
		{"text longer than there are", member(19, 0x9AC0, "ff00 0101"+twoOffsets), Member{Type: 19, Flags: 0x9AC0}, "declared length"},
		{"wide text longer than there are", member(62, 0x9AC0, "ff3f 0140"+twoOffsets), Member{Type: 62, Flags: 0x9AC0}, "declared length"},
		{"array of nothing", member(5, 0xAAC0, "0200 0200"+twoOffsets+"00000000 00000000"), Member{Type: 5, Flags: 0xAAC0}, "dimensions"},
		{"array up to the last index", member(5, 0xAAC0, "0200 0200"+twoOffsets+"feffff7f 02000000"),
			Member{Type: 5, Flags: 0xAAC0, Dimensions: []Dimension{{math.MaxInt32 - 1, 2}}}, ""},
		{"array over the last index", member(5, 0xAAC0, "0200 0200"+twoOffsets+"ffffff7f 02000000"), Member{Type: 5, Flags: 0xAAC0}, "dimensions"},
		{"array of all numbers there are", member(5, 0xAAC0, "0200 0200"+twoOffsets+"00000080 ffffffff"),
			Member{Type: 5, Flags: 0xAAC0, Dimensions: []Dimension{{math.MinInt32, math.MaxUint32}}}, ""},
		{"second dimension over the last index", member(5, 0xBAC0, "0200 0200"+matrix("06000000 ", "00000000 ffffff7f 00000000 00000000 00000000 00000000 ", "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 5, Flags: 0xBAC0}, "dimensions"},
		{"bound of a dimension that is not there", member(5, 0xBAC0, "0200 0200"+matrix("06000000 ", "00000000 00000000 01000000 00000000 00000000 00000000 ", "03000000 02000000 00000000 00000000 00000000 00000000")),
			Member{Type: 5, Flags: 0xBAC0}, "dimensions"},
		{"array of structures over the last index", member(17, 0xDAC0, "0000 0000"+twoOffsets+"ffffff7f 02000000 08000000 08000000"+structID+fourSizes),
			Member{Type: 17, Flags: 0xDAC0, Struct: 0x9100000F}, "dimensions"},
		{"structure without a type", member(17, 0xCAC0, "0000 0000"+twoOffsets+"00000000"+fourSizes), Member{Type: 17, Flags: 0xCAC0}, "without the type"},
		{"structure in the layout of a number", member(17, 0x8AC0, "0000 0000"), Member{Type: 17, Flags: 0x8AC0}, "without the type"},
		{"number in the layout of a text", member(5, 0x9AC0, "0a00 0c00"+twoOffsets), Member{Type: 5, Flags: 0x9AC0}, "does not fit"},
		{"text in the layout of a structure", member(19, 0xCAC0, "0a00 0c00"+twoOffsets+structID+fourSizes), Member{Type: 19, Flags: 0xCAC0, Struct: 0x9100000F}, "does not fit"},
		{"function block", member(21, 0xFAC0, "0000 0000"+twoOffsets+structID+fourSizes+"05000000 06000000"), Member{Type: 21, Flags: 0xFAC0, Struct: 0x9100000F}, ""},
		{"array of function blocks", member(21, 0x0AC0, "0000 0000"+twoOffsets+structID+fourSizes+noBounds+noBounds+noBounds),
			Member{Type: 21, Flags: 0x0AC0, Struct: 0x9100000F}, "function block instances"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := unhex(t, tt.in)
			c := cursor{b: in}
			got := decodeMember(&c)
			if c.err != nil || c.left() != 0 {
				t.Fatalf("%v, %d octets left", c.err, c.left())
			}
			if err := got.Err; (err != nil) != (tt.problem != "") || err != nil && (!errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), tt.problem)) {
				t.Errorf("Err is %v; want %q", err, tt.problem)
			}
			tt.want.ID, tt.want.Checksum, tt.want.BitFlags, tt.want.Err = 9, 0x44332211, 0x88, got.Err
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("\n got %+v\nwant %+v", got, tt.want)
			}
			for n := range in {
				c := cursor{b: in[:n]}
				if decodeMember(&c); !errors.Is(c.err, ErrMalformed) {
					t.Errorf("first %d octets: %v", n, c.err)
				}
			}
		})
	}
}

const (
	typeStart = "00 00000000 05 a1 92000001 837f 20 00 "
	typeEnd   = "a2 00000000"
)

func block(content string) string {
	n := len(strings.ReplaceAll(content, " ", "")) / 2
	return fmt.Sprintf("%04x %s ", n, content)
}

func TestDecodeExplore(t *testing.T) {
	a, b := member(5, 0x8AC0, "0000 0000"), member(1, 0x8AC0, "0200 0200")
	want := []Object{{ID: 0x92000001, Class: 511, Names: []string{"A", "Ü"}, HasMembers: true, HasNames: true,
		Members: []Member{{ID: 9, Checksum: 0x44332211, Type: 5, Flags: 0x8AC0, BitFlags: 0x88}, {ID: 9, Checksum: 0x44332211, Type: 1, Flags: 0x8AC0, BitFlags: 0x88}}}}
	tests := []struct {
		name, in string
		want     []Object
	}{
		{"one block", typeStart + "ab" + block("01000000"+a+b) + "0000 ac" + block("01 41 00 02 c39c 00") + "0000" + typeEnd, want},
		{"two blocks", typeStart + "ab" + block("01000000"+a) + block(b) + "0000 ac" + block("01 41 00") + block("02 c39c 00") + "0000" + typeEnd, want},
		{"no integrity id in front", "00 a1 92000001 837f 20 00 ab" + block("01000000"+a+b) + "0000 ac" + block("01 41 00 02 c39c 00") + "0000" + typeEnd + "8105", want},
		{"no members", typeStart + "ab0000 ac0000" + typeEnd, []Object{{ID: 0x92000001, Class: 511, HasMembers: true, HasNames: true}}},
		{"no lists", typeStart + typeEnd, []Object{{ID: 0x92000001, Class: 511}}},
		{"objects in objects", "00 00000003 05 a1 00000001 01 00 00 a1 00000002 01 00 00 a1 00000003 01 00 00 a2 a2 a1 00000004 01 00 00 a2 a2 a1 00000005 01 00 00 a2 00000000",
			[]Object{{ID: 1, Class: 1}, {ID: 2, Class: 1, Depth: 1}, {ID: 3, Class: 1, Depth: 2}, {ID: 4, Class: 1, Depth: 1}, {ID: 5, Class: 1}}},
		{"nothing", "00 00000000 05 00000000", nil},
		{"two objects side by side", "00 00000003 05 a1 00000001 01 00 00 a2 a1 00000002 02 00 05 07 a2 00000000", []Object{{ID: 1, Class: 1}, {ID: 2, Class: 2}}},
		{"names and numbers", "00 00000003 05 a1 00000003 9358 00 00 a3 8169 0015 02 5859" +
			"a1 8a0e0001 940e 00 00 a3 8169 0015 04 00410042 a3 9359 0003 0001 a2" + // UTF-16
			"a1 8a0e0002 940e 00 00 a3 9359 0004 8100 a4 05 00000001 a3 01 0017 00000001 8169 0015 01 41 00 a2" + // a name in a structure is another thing
			"a2 00000000",
			[]Object{{ID: 3, Class: 2520, Name: "XY"}, {ID: 0x8A0E0001, Class: 2574, Depth: 1, Name: "AB", Number: 1, HasNumber: true}, {ID: 0x8A0E0002, Class: 2574, Depth: 1, Number: 128, HasNumber: true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeExplore(unhex(t, tt.in))
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("%v\n got %+v\nwant %+v", err, got, tt.want)
			}
		})
	}
}

// An attribute in an unknown form concerns its object only.
func TestDecodeExploreAttributes(t *testing.T) {
	for in, want := range map[string]error{
		"8169 0014 00 01 41":                ErrUnsupported, // a blob
		"8169 1014 01 00 01 41":             ErrUnsupported, // an array
		"8169 0017 00000001 00":             ErrUnsupported, // a structure
		"8169 0015 8801" + zeros(maxName+1): ErrLimit,
		"9359 0001 01":                      ErrUnsupported,
		"9359 1003 01 0001":                 ErrUnsupported,
	} {
		objects, err := DecodeExplore(unhex(t, "00 00000003 05 a1 00000003 9358 00 00 a3 "+in+"a1 00000004 9358 00 00 a3 8169 0015 01 41 a2 a2 00000000"))
		if err != nil || len(objects) != 2 || !errors.Is(objects[0].Err, want) || objects[0].Name != "" || objects[0].HasNumber || objects[1].Name != "A" || objects[1].Err != nil {
			t.Errorf("%.20s: %+v, %v", in, objects, err)
		}
	}
	if objects, err := DecodeExplore(unhex(t, "00 00000003 05 a1 00000003 9358 00 00 a3 8169 0015 8800"+strings.Repeat("41", maxName)+"a2 00000000")); err != nil || len(objects[0].Name) != maxName {
		t.Errorf("the longest name: %v", err)
	}
}

func zeros(n int) string { return strings.Repeat("00", n) }

func TestDecodeExploreErrors(t *testing.T) {
	m := member(5, 0x8AC0, "0000 0000")
	tests := []struct {
		name, in string
		want     error
	}{
		{"empty", "", ErrMalformed},
		{"no object", "00 00000003 05 a2 00000000", ErrMalformed},
		{"other end", typeStart + "a2 00000001", ErrMalformed},
		{"octets behind the end", typeStart + typeEnd + "05 05", ErrMalformed},
		{"unknown element", typeStart + "ad 0000" + typeEnd, ErrUnsupported},
		{"unreadable attribute", typeStart + "a3 01 1004 01 01" + typeEnd, ErrUnsupported},
		{"member over the end of its block", typeStart + "ab 0010 01000000" + m + "0000" + typeEnd, ErrMalformed},
		{"block over the end", typeStart + "ab ffff 01000000" + m, ErrMalformed},
		{"block too short for its number", typeStart + "ab 0002 0100 0000" + typeEnd, ErrMalformed},
		{"name over the end of its block", typeStart + "ac 0003 05 41 42 43 44 45 00 0000" + typeEnd, ErrMalformed},
		{"name without its end", typeStart + "ac 0003 01 41 42 0000" + typeEnd, ErrMalformed},
		{"deeply nested", "00 00000003 05" + strings.Repeat("a1 00000001 01 00 00", maxDepth+1), ErrLimit},
		{"structures nested deeply", typeStart + "a3 01" + strings.Repeat("0017 00000001 01", maxDepth), ErrLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if o, err := DecodeExplore(unhex(t, tt.in)); !errors.Is(err, tt.want) || o != nil {
				t.Errorf("%+v, %v; want %v", o, err, tt.want)
			}
		})
	}
}

// The three counts are limited, each just above what is still accepted, and
// over all lists of a reply together.
func TestDecodeExploreLimits(t *testing.T) {
	start := unhex(t, "00 00000003 05 a1 92000001 837f 20 00")
	end := unhex(t, typeEnd)
	list := func(element byte, prefix, item []byte, n int) []byte {
		out := []byte{element}
		for n > 0 {
			step := min(n, 1000)
			b := bytes.Repeat(item, step)
			if n -= step; len(out) == 1 {
				b = append(bytes.Clone(prefix), b...)
			}
			out = append(binary.BigEndian.AppendUint16(out, uint16(len(b))), b...)
		}
		return append(out, 0, 0)
	}
	name, m := []byte{0, 0}, unhex(t, member(5, 0x8AC0, "0000 0000"))
	for what, make := range map[string]func(n int) []byte{
		"objects": func(n int) []byte { return bytes.Repeat(unhex(t, "a1 00000001 01 00 00 a2"), n-1) },
		"names":   func(n int) []byte { return append(list(elemNames, nil, name, 10), list(elemNames, nil, name, n-10)...) },
		"members": func(n int) []byte {
			first := []byte{1, 0, 0, 0}
			return append(list(elemMembers, first, m, 10), list(elemMembers, first, m, n-10)...)
		},
	} {
		if _, err := DecodeExplore(bytes.Join([][]byte{start, make(maxItems), end}, nil)); err != nil {
			t.Errorf("%d %s: %v", maxItems, what, err)
		}
		if _, err := DecodeExplore(bytes.Join([][]byte{start, make(maxItems + 1), end}, nil)); !errors.Is(err, ErrLimit) {
			t.Errorf("%d %s: %v", maxItems+1, what, err)
		}
		// The reply for all types has the same number of objects, and more in them.
		limit := maxTypeItems
		if what == "objects" {
			limit = maxItems
		}
		if _, err := DecodeTypes(bytes.Join([][]byte{start, make(limit), end}, nil)); err != nil {
			t.Errorf("all types, %d %s: %v", limit, what, err)
		}
		if objects, err := DecodeTypes(bytes.Join([][]byte{start, make(limit + 1), end}, nil)); objects != nil || !errors.Is(err, ErrLimit) {
			t.Errorf("all types, %d %s: %v", limit+1, what, err)
		}
	}
}

func TestDecodeExploreKeepsNoInput(t *testing.T) {
	in := bytes.Clone(recordings(t)["program"])
	objects, err := DecodeExplore(in)
	if err != nil {
		t.Fatal(err)
	}
	clear(in)
	if objects[1].Name != "Read_only" {
		t.Error("the names share memory with the input")
	}
}

func FuzzDecodeExplore(f *testing.F) {
	for _, in := range recordings(f) {
		if len(in) < 1500 { // the larger one has nothing more for the fuzzer
			f.Add(in)
		}
	}
	for _, c := range loadCorpus(f)["typeobject"] {
		if c.Expected.Status == "accept" && !strings.Contains(c.ID, "-truncated-") {
			f.Add(unhex(f, c.Input)[4:])
		}
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		objects, err := DecodeExplore(in)
		if err != nil {
			if objects != nil {
				t.Errorf("%x: %+v, %v", in, objects, err)
			}
			return
		}
		// Everything takes room: 8 octets for an object, 16 for a member and 2
		// for a name with nothing in it.
		size := 0
		for _, o := range objects {
			size += 8 + 16*len(o.Members)
			for _, n := range o.Names {
				size += 2 + len(n)
			}
			for _, m := range o.Members {
				for _, d := range m.Dimensions {
					if d.Count == 0 || int64(d.Lower)+int64(d.Count)-1 > math.MaxInt32 {
						t.Errorf("%x: %+v", in, m)
					}
				}
				if m.Err == nil && hasMembers(m.Type) != (m.Struct != 0) {
					t.Errorf("%x: %+v", in, m)
				}
				if len(m.Dimensions) > arrayRanks || m.Length != 0 && m.Type != memberString && m.Type != memberWString {
					t.Errorf("%x: %+v", in, m)
				}
			}
		}
		if size > len(in) {
			t.Errorf("%x: %d objects from %d octets", in, len(objects), len(in))
		}
	})
}

func FuzzDecodeMember(f *testing.F) {
	for layout := range uint16(16) {
		f.Add(append(unhex(f, member(19, layout<<12, "0a00 0c00")), make([]byte, 100)...))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		c := cursor{b: in}
		m := decodeMember(&c)
		if c.err != nil {
			return
		}
		if c.off < 16 || c.off > 116 || c.off%4 != 0 {
			t.Errorf("%x: %d octets", in, c.off)
		}
		if layout := m.Flags >> 12; layout == 0 && m.Err == nil {
			t.Errorf("%x: %+v", in, m)
		}
	})
}
