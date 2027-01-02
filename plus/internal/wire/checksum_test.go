// SPDX-License-Identifier: MIT

package wire

import (
	"errors"
	"hash/crc32"
	"maps"
	"math/bits"
	"slices"
	"strings"
	"testing"
)

// otherChecksum is the same CRC by package hash/crc32, which has the lowest bit first and
// turns all bits of the start and of the result.
func otherChecksum(octets []byte) uint32 {
	turned := make([]byte, len(octets))
	for i, o := range octets {
		turned[i] = bits.Reverse8(o)
	}
	table := crc32.MakeTable(bits.Reverse32(0xF4ACFB13))
	return bits.Reverse32(^crc32.Update(^uint32(0), table, turned))
}

func TestChecksum(t *testing.T) {
	// The check value of this CRC, over the text that such values are for.
	if got := checksum(0, []byte("123456789")...); got != 0x6C9F84A8 {
		t.Errorf("%08X", got)
	}
	if got := otherChecksum([]byte("123456789")); got != 0x6C9F84A8 {
		t.Errorf("by hash/crc32 %08X", got)
	}
}

// Every member in the recorded types has the checksum that MemberChecksum gives.
func TestMemberChecksumRecorded(t *testing.T) {
	type key struct {
		name     string
		typ      byte
		checksum uint32
		scalar   bool
	}
	seen, types, ranks := map[key]bool{}, map[byte]bool{}, map[int]bool{}
	for recording, in := range recordings(t) {
		if !strings.HasPrefix(recording, "types") {
			continue
		}
		objects, err := DecodeExplore(in)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range objects {
			for i, m := range o.Members {
				got, err := MemberChecksum(o.Names[i], m.Type, m.Dimensions)
				if err != nil || got != m.Checksum {
					t.Errorf("%s: %s, type %d, %v: %08X, %v; the CPU has %08X", recording, o.Names[i], m.Type, m.Dimensions, got, err, m.Checksum)
				}
				seen[key{o.Names[i], m.Type, m.Checksum, len(m.Dimensions) == 0}] = true
				types[m.Type] = true
				ranks[len(m.Dimensions)] = true
			}
		}
	}
	if len(seen) != 123 {
		t.Errorf("%d different members, want 123", len(seen))
	}
	// The types that count as another one, and how many of the members have them.
	others := 0
	for k := range seen {
		if checksumTypes[k.typ] == k.typ {
			continue
		}
		others++
		for code := range 256 { // no other number fits
			if crc := checksum(checksum(0, []byte(k.name)...), byte(code)); k.scalar && (crc == k.checksum) != (byte(code) == checksumTypes[k.typ]) {
				t.Errorf("%s, type %d: number %d", k.name, k.typ, code)
			}
		}
	}
	if others != 18 {
		t.Errorf("%d members have a type that counts as another one, want 18", others)
	}
	// Nothing is in the list of types that is not recorded.
	if got, want := slices.Sorted(maps.Keys(checksumTypes)), slices.Sorted(maps.Keys(types)); !slices.Equal(got, want) {
		t.Errorf("types %d, recorded are %d", got, want)
	}
	if got := slices.Sorted(maps.Keys(ranks)); !slices.Equal(got, []int{0, 1, 2, 3}) {
		t.Errorf("numbers of dimensions: %d", got)
	}
}

func TestMemberChecksum(t *testing.T) {
	sum := func(name string, typ byte, d ...Dimension) uint32 {
		t.Helper()
		got, err := MemberChecksum(name, typ, d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// What is in it, and what is not.
	one := sum("A", 5, Dimension{0, 4})
	for name, other := range map[string]uint32{
		"name": sum("B", 5, Dimension{0, 4}), "type": sum("A", 7, Dimension{0, 4}), "lower bound": sum("A", 5, Dimension{1, 4}), "no array": sum("A", 5),
	} {
		if other == one {
			t.Errorf("another %s has the same checksum", name)
		}
	}
	if sum("A", 5, Dimension{0, 5}) != one {
		t.Error("the upper bound of the first dimension is in the checksum")
	}
	if sum("A", 5, Dimension{0, 4}, Dimension{0, 2}) == sum("A", 5, Dimension{0, 4}, Dimension{0, 3}) {
		t.Error("the upper bound of the second dimension is not in the checksum")
	}
	if got, err := MemberChecksum("A", 13, nil); !errors.Is(err, ErrUnsupported) || got != 0 {
		t.Errorf("a type that is not recorded: %08X, %v", got, err)
	}
}

// Not recorded. These are numbers from the tests and the documents of two public
// implementations, node-red-contrib-s7-plus and OpenPEData. They show that two programs
// calculate the same, and not what a CPU compares.
func TestPathChecksumPublished(t *testing.T) {
	member := func(name string, typ byte, d ...Dimension) uint32 {
		t.Helper()
		got, err := MemberChecksum(name, typ, d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	test2 := member("Test2", 7)
	if test2 != 0x9E858004 {
		t.Errorf("Test2: %08X", test2)
	}
	for _, tt := range []struct {
		name    string
		members []uint32
		want    uint32
	}{
		{"node-red: Test2, DInt", []uint32{test2}, 0x4CA70840},
		{"node-red: TEST 3, Array[0..6] of Bool", []uint32{member("TEST 3", 1, Dimension{0, 7})}, 0x0CC865FB},
		{"node-red: TEST 4.T4ChildBool", []uint32{member("TEST 4", 17), member("T4ChildBool", 1)}, 0x1AC12998},
		{"OpenPEData", []uint32{0x840BB8CB}, 0x4E659108},
		{"OpenPEData", []uint32{0x12914DEE}, 0xCBF1731B},
		{"OpenPEData, two levels", []uint32{0x176EF137, 0x546F3B48}, 0xD452DB10},
	} {
		if got, err := PathChecksum(tt.members...); err != nil || got != tt.want {
			t.Errorf("%s: %08X, %v; want %08X", tt.name, got, err, tt.want)
		}
	}
}

// A CPU that gets a 0 compares nothing, so 0 is no checksum.
func TestPathChecksumIsNot0(t *testing.T) {
	const first = 0x176EF137
	last := bits.ReverseBytes32(checksum(checksum32(0, first), nextLevel)) // brings it to 0
	for name, members := range map[string][]uint32{
		"no member": {}, "a member without": {0}, "the first without": {0, first}, "the last without": {first, 0}, "a result of 0": {first, last},
	} {
		if got, err := PathChecksum(members...); !errors.Is(err, ErrUnsupported) || got != 0 {
			t.Errorf("%s: %08X, %v", name, got, err)
		}
	}
	if got, err := PathChecksum(first, last+1); err != nil || got == 0 {
		t.Errorf("the member beside it: %08X, %v", got, err)
	}
}

// Against the same CRC by another package, with the octets put together by hand.
func FuzzPathChecksum(f *testing.F) {
	f.Add("Test2", byte(7), int32(0), uint32(0), uint32(0x546F3B48))
	f.Add("TEST 3", byte(1), int32(-3), uint32(7), uint32(0))
	f.Add("", byte(40), int32(1<<31-1), uint32(1), uint32(1))
	f.Fuzz(func(t *testing.T, name string, typ byte, lower int32, count, next uint32) {
		le := func(v uint32) []byte { return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)} }
		octets := []byte(name)
		var d []Dimension
		if count > 0 { // [0..0, lower..lower+count-1]
			d = []Dimension{{0, 1}, {lower, count}}
			octets = append(octets, 0x10)
		}
		got, err := MemberChecksum(name, typ, d)
		code, ok := checksumTypes[typ]
		if ok != (err == nil) {
			t.Fatalf("type %d: %v", typ, err)
		}
		if err != nil {
			return
		}
		octets = append(octets, code)
		if count > 0 {
			octets = slices.Concat(octets, le(uint32(lower)), le(uint32(lower)+count-1), le(0))
		}
		if want := otherChecksum(octets); got != want {
			t.Fatalf("%q, type %d, %v: %08X, want %08X", name, typ, d, got, want)
		}
		want := otherChecksum(slices.Concat(le(got), []byte{0x89}, le(next)))
		path, err := PathChecksum(got, next)
		if bad := got == 0 || next == 0 || want == 0; bad != (err != nil) || !bad && path != want {
			t.Errorf("%08X, %08X: %08X, %v; want %08X", got, next, path, err, want)
		}
	})
}
