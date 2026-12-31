// SPDX-License-Identifier: MIT

package plctype

import (
	"encoding/hex"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/project"
)

// Every type is written and read back, and takes as many bytes as it says.
func TestTypes(t *testing.T) {
	texts := []string{"String[1]", "String[254]", "WString[5]", "HW_IO", "OB_ANY", "Struct", "Array[1..3] of Struct", "Array[-2..2,0..0,5..9] of String[7]"}
	for name := range elementary {
		texts = append(texts, name, "Array[0..1] of "+name)
	}
	for _, text := range texts {
		typ, err := Parse(text)
		if err != nil || Text(typ) != text {
			t.Errorf("%s: %q, %v", text, Text(typ), err)
			continue
		}
		e, ok := Lookup(typ)
		if ok != (typ.Kind == project.KindElementary) {
			t.Errorf("%s: %t", text, ok)
		}
		if !ok || e.Bool() {
			continue
		}
		if e.Go == "" || e.Type == nil {
			t.Errorf("%s: no Go type", text)
		}
		for _, n := range []int{e.Size - 1, e.Size + 1} {
			if _, err := e.Parse(make([]byte, n)); !errors.Is(err, codec.ErrLength) {
				t.Errorf("%s from %d bytes: %v", text, n, err)
			}
		}
		if v, err := e.Parse(make([]byte, e.Size)); err == nil && v.Type() != e.Type {
			t.Errorf("%s: a value of type %s, not %s", text, v.Type(), e.Type)
		}
	}
	if s := Text(project.Type{Kind: project.KindUser, Name: "T"}); s != "Struct" {
		t.Error(s)
	}
}

// The bytes are written down by hand from the forms in the value table of API.md, and those
// that package typed does not write from the forms of the codec.
func TestEncode(t *testing.T) {
	day := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC) // a Thursday, 13,513 days after 1990-01-01
	at := day.Add(8*time.Hour + 30*time.Minute + 1500*time.Millisecond)
	want := map[string]struct {
		v     any
		b     string
		other bool // package typed does not write it
	}{
		"Bool": {true, "01", false}, "Byte": {byte(0xA1), "a1", false}, "USInt": {uint8(200), "c8", false}, "SInt": {int8(-2), "fe", false},
		"Word": {uint16(0xA1B2), "a1b2", false}, "UInt": {uint16(258), "0102", false}, "Int": {int16(-2), "fffe", false},
		"DWord": {uint32(0xA1B2C3D4), "a1b2c3d4", false}, "UDInt": {uint32(16909060), "01020304", false}, "DInt": {int32(-2), "fffffffe", false},
		"LWord": {uint64(0xA1B2C3D4E5F60718), "a1b2c3d4e5f60718", false}, "ULInt": {uint64(258), "0000000000000102", false}, "LInt": {int64(-2), "fffffffffffffffe", false},
		"Real": {float32(25.5), "41cc0000", false}, "LReal": {1.5, "3ff8000000000000", false},
		"Time": {5 * time.Second, "00001388", false}, "LTime": {time.Microsecond, "00000000000003e8", false},

		"Char": {byte('A'), "41", true}, "WChar": {'\u20AC', "20ac", true},
		"S5Time": {1230 * time.Millisecond, "0123", true}, "Timer": {20 * time.Second, "1200", true}, "Counter": {uint16(907), "0907", true},
		"Time_Of_Day": {time.Second, "000003e8", true}, "LTime_Of_Day": {time.Microsecond, "00000000000003e8", true},
		"Date": {day, "34c9", true}, "Date_And_Time": {at, "2612310830015005", true},
		"DTL": {at, "07ea0c1f05081e011dcd6500", true}, "LDT": {time.Unix(1, 0).UTC(), "000000003b9aca00", true},
	}
	for name, e := range elementary {
		test, ok := want[name]
		if !ok || test.other == e.Writable() {
			t.Errorf("%s: writable is %t", name, e.Writable())
			continue
		}
		b, err := e.Encode(test.v)
		if err != nil || hex.EncodeToString(b) != test.b || len(b) != e.Size {
			t.Errorf("%s: %x, %v, want %s", name, b, err, test.b)
			continue
		}
		if e.Bool() {
			continue
		}
		if v, err := e.Parse(b); err != nil || v.Interface() != test.v {
			t.Errorf("%s: read back as %v, %v", name, v, err)
		}
	}
	if b, err := elementary["Bool"].Encode(false); err != nil || hex.EncodeToString(b) != "00" {
		t.Errorf("false: %x, %v", b, err)
	}
	for name, v := range map[string]any{
		"Real": float32(math.NaN()), "LReal": math.Inf(-1), "Time": time.Nanosecond, "Counter": uint16(1000), "Date": at,
		"Timer": time.Millisecond, "S5Time": 3 * time.Hour, "Time_Of_Day": 24 * time.Hour, "WChar": rune(0xD800),
	} {
		if b, err := elementary[name].Encode(v); err == nil || b != nil {
			t.Errorf("%s: %v is %x", name, v, b)
		}
	}
	for text, test := range map[string]struct {
		v, bad any
		b      string
	}{
		"HW_IO": {uint16(258), nil, "0102"}, "OB_ANY": {int16(-2), nil, "fffe"},
		"String[4]": {"ab", "abcde", "040261620000"}, "WString[2]": {"\u20AC", "abc", "0002000120ac0000"},
	} {
		typ, err := Parse(text)
		e, ok := Lookup(typ)
		if err != nil || !ok || e.Writable() {
			t.Errorf("%s can be written, or is no type: %v", text, err)
		}
		if b, err := e.Encode(test.v); err != nil || hex.EncodeToString(b) != test.b {
			t.Errorf("%s: %x, %v, want %s", text, b, err, test.b)
		}
		if test.bad != nil {
			if b, err := e.Encode(test.bad); !errors.Is(err, codec.ErrOutOfRange) {
				t.Errorf("%s: %v is %x, %v", text, test.bad, b, err)
			}
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, s := range []string{
		"", "real", "X", "String", "String[0]", "String[-1]", "String[2", "String[65536]", "Real[2]", "Struct[1]", "Array[1..2]", "Array[1..2] of ",
		"Array[2..1] of Int", "Array[1] of Int", "Array[a..2] of Int", "Array[1..2,] of Int", "Array[+1..2] of Int", "Array[0..2147483647] of Bool",
		"Array[-2147483648..2147483647] of Bool", "Array[1..2] of Array[1..2] of Int", "Array[] of Int",
	} {
		if typ, err := Parse(s); err == nil {
			t.Errorf("%q: %+v", s, typ)
		}
	}
}

func TestCounter(t *testing.T) {
	for b, want := range map[[2]byte]uint16{{0, 0}: 0, {0x09, 0x99}: 999, {0x01, 0x23}: 123} {
		if v, err := elementary["Counter"].Parse(b[:]); err != nil || v.Interface() != want {
			t.Errorf("% x: %v, %v", b, v, err)
		}
	}
	for _, b := range [][]byte{{0x10, 0}, {0, 0x0A}, {0xFF, 0xFF}} {
		if _, err := elementary["Counter"].Parse(b); !errors.Is(err, codec.ErrOutOfRange) {
			t.Errorf("% x: %v", b, err)
		}
	}
}

// A named value type can have the name of the type that it is made of. It is not written
// either, and Text gives the type that Parse knows.
func TestNamedValueType(t *testing.T) {
	for _, name := range []string{"USInt", "nvtMode"} {
		typ := project.Type{Kind: project.KindElementary, Name: name, Of: "USInt", Dimensions: []project.Dimension{{Low: 0, High: 1}}}
		if e, ok := Lookup(typ); !ok || e.Writable() || e.Size != 1 || Text(typ) != "Array[0..1] of USInt" {
			t.Errorf("%s: %+v, %t, %s", name, e, ok, Text(typ))
		}
	}
}
