// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestReadValues(t *testing.T) {
	addresses := []Address{
		{Block: 0x8A0E0001, Path: []uint32{9}},
		{Block: 0x8A0E0029, Path: []uint32{0x2C, 0x12}},
		{Block: 0x8A0E0001, Path: []uint32{300, 2, 1, 70000}},
	}
	got := ReadValues(6, 0x3B3, 3, addresses...)
	want := unhex(t, "31 0000 054c 0000 0006 000003b3 34 00000000 03 13"+
		"00 88d0b88001 02 9376 09"+
		"00 88d0b88029 03 9376 2c 12"+
		"00 88d0b88001 05 9376 822c 02 01 84a270"+
		"000004e8 8969 0012 00000000 896a 0013 00 896b 0004 00 00 03 00000000")
	if !bytes.Equal(got, want) {
		t.Errorf("\n got %x\nwant %x", got, want)
	}
	size := 0
	for _, a := range addresses {
		size += a.Size()
	}
	if around := len(got) - size; around > ReadOverhead {
		t.Errorf("%d octets around the addresses", around)
	}
	// The largest numbers.
	if n := len(ReadValues(6, 0x3B3, 0xFFFFFFFF, make([]Address, 0x3FFF)...)) - 0x3FFF*(Address{}).Size(); n > ReadOverhead {
		t.Errorf("%d octets around the addresses", n)
	}
}

// A tag has another sub-area than a value of a data block: 3736 in place of 2550. The
// blocks beside the areas are no areas.
func TestReadValuesOfAreas(t *testing.T) {
	addresses := []Address{
		{Block: 80, Path: []uint32{9}}, {Block: 82, Path: []uint32{300}}, {Block: 84, Path: []uint32{9, 1}},
		{Block: 79, Path: []uint32{9}}, {Block: 85, Path: []uint32{9}},
	}
	got := ReadValues(6, 0x3B3, 3, addresses...)
	want := unhex(t, "31 0000 054c 0000 0006 000003b3 34 00000000 05 1a"+
		"00 50 02 9d18 09"+"00 52 02 9d18 822c"+"00 54 03 9d18 09 01"+"00 4f 02 9376 09"+"00 55 02 9376 09"+
		"000004e8 8969 0012 00000000 896a 0013 00 896b 0004 00 00 03 00000000")
	if !bytes.Equal(got, want) {
		t.Errorf("\n got %x\nwant %x", got, want)
	}
}

// describe writes the outcome of each item.
func describe(items []Item) string {
	var all []string
	for _, i := range items {
		switch {
		case !i.Answered:
			all = append(all, "nothing")
		case i.Refused != 0:
			all = append(all, fmt.Sprintf("refused %d", i.Refused.Code()))
		case i.Value.Array:
			all = append(all, fmt.Sprintf("%02x[%d] %x", i.Value.Type, i.Value.Count, i.Value.Raw))
		case i.Value.Raw == nil:
			all = append(all, fmt.Sprintf("%02x %d", i.Value.Type, int64(i.Value.Num)))
		default:
			all = append(all, fmt.Sprintf("%02x %x", i.Value.Type, i.Value.Raw))
		}
	}
	return strings.Join(all, ", ")
}

// What CPUs answered. The first four are in the file, which says that the
// session was over TLS. The array is in s7commplus-python, tests/test_s7_codec.py,
// TestCapturedDwordArray; the others in s7commplus-lean, Tests.lean,
// testArrayFlag80 and the read replies of 2026-12-06. Those are sessions with
// a key, or of a kind that is not said.
func TestDecodeValuesRecordings(t *testing.T) {
	raw, err := os.ReadFile("testdata/s7commplus-lean/multiread-partial-failure.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Replies []struct{ Label, Hex string }
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, in string
		n        int
		want     string
	}{
		{"missing DB in the middle", "", 3, "14 000a, refused -12, 14 42f6e666"},
		{"offset past end", "", 3, "14 000a, refused -61, 14 42f6e666"},
		{"only failing", "", 2, "refused -12, refused -61"},
		{"failing first", "", 2, "refused -12, 14 000a"},
		{"Array[0..99] of DWord, CPU 1214C FW V4.2", "00 01 100c 64 deadbeef abcdefab abcdabcd" + zeros(97*4) + "00 00 06 00000000", 1,
			"0c[100] deadbeefabcdefababcdabcd" + zeros(97*4)},
		{"String[20], CPU 1512SP F-1 PN FW V1.8.4", "00 01 9002 16 14077363726174636800000000000000000000000000 00 00 61 00000000", 1,
			"02[22] 14077363726174636800000000000000000000000000"},
		{"WString[10], CPU 1512SP F-1 PN FW V1.8.4", "00 01 9003 0c 000a00070073006300720061007400630068000000000000 00 00 63 00000000", 1,
			"03[12] 000a00070073006300720061007400630068000000000000"},
		{"4 octets, CPU 1511-1 PN FW V2.9.9", "00 01 0014 00 04 02000000 00 00 05 00000000", 1, "14 02000000"},
		{"refused, the same CPU", "9089f0808082b48013 00 01 c181d1d0808ba3ffc3 00 05 00000000", 1, "refused -61"},
	}
	for i, r := range file.Replies {
		if tests[i].name != r.Label {
			t.Fatalf("reply %d is %q, want %q", i, r.Label, tests[i].name)
		}
		tests[i].in = r.Hex
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, err := DecodeValues(unhex(t, tt.in), tt.n)
			if err != nil {
				t.Fatal(err)
			}
			if got := describe(items); got != tt.want {
				t.Errorf("\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestDecodeValues(t *testing.T) {
	const end = " 05 00000000"
	tests := []struct {
		name, in string
		n        int
		want     string
		err      error
	}{
		{"every width", "00 01 0001 01 02 0007 fb2e 03 000e 40600000 04 000f 4002000000000000 00 00" + end, 4,
			"01 01, 07 fb2e, 0e 40600000, 0f 4002000000000000", nil},
		{"numbers of variable length", "00 01 0004 8f ff ff ff 7f 02 0008 7f 03 0011 7e 04 0005 05 00 00" + end, 4,
			"04 4294967295, 08 -1, 11 -2, 05 5", nil},
		{"in another order", "00 02 0002 02 01 0002 01 00 00" + end, 2, "02 01, 02 02", nil},
		{"nothing for one", "00 02 0002 02 00 00" + end, 2, "nothing, 02 02", nil},
		{"an empty array", "00 01 1002 00 00 00" + end, 1, "02[0] ", nil},
		{"an empty value", "00 01 0000 00 00" + end, 1, "00 ", nil},
		{"an empty value and an error", "00 01 0000 00 01 05 00" + end, 1, "refused 5", nil},
		{"item 3 of 2", "00 03 0002 02 00 00" + end, 2, "", ErrMalformed},
		{"error of item 3 of 2", "00 00 03 05 00" + end, 2, "", ErrMalformed},
		{"two values of one", "00 01 0002 02 01 0002 02 00 00" + end, 1, "", ErrMalformed},
		{"two empty values of one", "00 01 0000 01 0000 00 00" + end, 1, "", ErrMalformed},
		{"two errors of one", "00 00 01 05 01 05 00" + end, 1, "", ErrMalformed},
		{"a value and an error", "00 01 0002 02 00 01 05 00" + end, 1, "", ErrMalformed},
		{"an error that is none", "00 00 01 00 00" + end, 1, "", ErrMalformed},
		{"another end", "00 01 0002 02 00 00 05 00000001", 1, "", ErrMalformed},
		{"more after the end", "00 01 0002 02 00 00 05 00000000 00", 1, "", ErrMalformed},
		{"no end", "00 01 0002 02 00 00 05 000000", 1, "", ErrMalformed},
		{"a structure", "00 01 0017 00000001 00 00 00" + end, 1, "", ErrUnsupported},
		{"sparse", "00 01 4014 01 00 01 41 00 00 00" + end, 1, "", ErrUnsupported},
		{"an array of LWord", "00 01 100d 01 0000000000000001 00 00" + end, 1, "", ErrUnsupported},
		{"an array of LReal", "00 01 100f 01 0000000000000001 00 00" + end, 1, "", ErrUnsupported},
		{"an array of DInt", "00 01 1008 01 01 00 00" + end, 1, "", ErrUnsupported},
		{"an array of nothing", "00 01 1000 01 00 00" + end, 1, "", ErrUnsupported},
		{"an array that is not there", "00 01 1002 05 01 00 00", 1, "", ErrMalformed},
		{"a value that is not there", "00 01 0007 fb", 1, "", ErrMalformed},
		{"no type", "00 01 00", 1, "", ErrMalformed},
		{"empty", "", 1, "", ErrMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, err := DecodeValues(unhex(t, tt.in), tt.n)
			if got := describe(items); got != tt.want || !errors.Is(err, tt.err) {
				t.Errorf("%q, %v; want %q, %v", got, err, tt.want, tt.err)
			}
		})
	}
}

func FuzzDecodeValues(f *testing.F) {
	for _, s := range []string{
		"00 01 0001 01 02 0007 fb2e 00 00 05 00000000",
		"9089f0808082b480130100140002000a020000030014000442f6e6660002c08895b080e6a5fff4000a00000000",
		"00 01 900308 000600030041004200430000 00000000 00 00 05 00000000",
		"00 01 0008 7f 02 0011 8080808080808080ff 00 00 05 00000000",
	} {
		f.Add(unhex(f, s), byte(3))
	}
	f.Fuzz(func(t *testing.T, in []byte, n byte) {
		items, err := DecodeValues(in, int(n))
		if err != nil {
			if items != nil {
				t.Error("items with an error")
			}
			return
		}
		if len(items) != int(n) || len(in) < 5 || !bytes.HasSuffix(in, make([]byte, 4)) {
			t.Errorf("%x: %d items", in, len(items))
		}
		// The least that this can take: an error has a number and a return value, a value has
		// a number, flags and a type. Around them are the return value, two ends of lists, the
		// integrity id and four octets.
		least := 1 + 2 + 1 + 4
		for _, i := range items {
			switch {
			case !i.Answered:
				if i.Refused != 0 || i.Value.Type != 0 {
					t.Errorf("%x: %+v", in, i)
				}
			case i.Refused != 0:
				least += 2
			default:
				least += 3
			}
			if i.Refused != 0 && (i.Value.Type != 0 || i.Value.Raw != nil) {
				t.Errorf("%x: an error with a value: %+v", in, i)
			}
			if v := i.Value; !bytes.Contains(in, v.Raw) || !v.Array && v.Count != 0 || v.Array && v.Count > len(v.Raw) {
				t.Errorf("%x: %+v", in, v)
			}
		}
		if least > len(in) {
			t.Errorf("%x: answers that take %d octets", in, least)
		}
	})
}

func TestDecodeTypeID(t *testing.T) {
	tests := []struct {
		name, in string
		id       uint32
		refused  ReturnValue
		err      error
	}{
		{"id", "00 01 0012 92000029 00 00 05 00000000", 0x92000029, 0, nil},
		{"no type", "00 01 0012 00000000 00 00 05 00000000", 0, 0, nil},
		{"with flags", "00 01 8012 92000029 00 00 05 00000000", 0x92000029, 0, nil},
		{"refused", "00 00 01 d180b3a08086b9ff89 00 05 00000000", 0, 0xA2019A00019CFF89, nil},
		{"neither", "00 00 00 05 00000000", 0, 0, ErrMalformed},
		{"both", "00 01 0012 92000029 00 01 05 00", 0, 0, ErrMalformed},
		{"another item", "00 02 0012 92000029 00 00", 0, 0, ErrMalformed},
		{"twice", "00 01 0012 92000029 01 0012 92000029 00 00", 0, 0, ErrMalformed},
		{"error of another item", "00 00 02 05 00", 0, 0, ErrMalformed},
		{"two errors", "00 00 01 05 01 05 00", 0, 0, ErrMalformed},
		{"a number", "00 01 0004 05 00 00 05 00000000", 0, 0, ErrUnsupported},
		{"an array", "00 01 1012 01 92000029 00 00 05 00000000", 0, 0, ErrUnsupported},
		{"no end", "00 01 0012 92000029 00 00", 0, 0, ErrMalformed},
		{"cut off", "00 01 0012 9200", 0, 0, ErrMalformed},
		{"no errors", "00 01 0012 92000029 00", 0, 0, ErrMalformed},
		{"empty", "", 0, 0, ErrMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, refused, err := DecodeTypeID(unhex(t, tt.in))
			if id != tt.id || refused != tt.refused || !errors.Is(err, tt.err) {
				t.Errorf("%08X, %v, %v; want %08X, %v, %v", id, refused, err, tt.id, tt.refused, tt.err)
			}
		})
	}
}

func FuzzDecodeTypeID(f *testing.F) {
	for _, s := range []string{"00 01 0012 92000029 00 00 05 00000000", "00 00 01 d180b3a08086b9ff89 00 05 00000000"} {
		f.Add(unhex(f, s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		id, refused, err := DecodeTypeID(in)
		if id != 0 && (refused != 0 || err != nil) || id != 0 && !strings.Contains(hex.EncodeToString(in), fmt.Sprintf("%08x", id)) {
			t.Errorf("%x: %08X, %v, %v", in, id, refused, err)
		}
	})
}
