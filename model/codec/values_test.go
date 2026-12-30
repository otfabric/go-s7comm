// SPDX-License-Identifier: MIT

package codec

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// valueType is one S7 type behind untyped functions, so that a table and a fuzz
// target can go over all of them.
type valueType struct {
	size   int
	parse  func([]byte) (any, error)
	encode func(any) ([]byte, error)
}

func fixed[T any](size int, parse func([]byte) (T, error), encode func(T) []byte) valueType {
	return checked(size, parse, func(v T) ([]byte, error) { return encode(v), nil })
}

func checked[T any](size int, parse func([]byte) (T, error), encode func(T) ([]byte, error)) valueType {
	return valueType{size,
		func(b []byte) (any, error) { return parse(b) },
		func(v any) ([]byte, error) { return encode(v.(T)) }}
}

func stringType(n int) valueType {
	return checked(n+2, func(b []byte) (string, error) { return ParseString(b, n) },
		func(s string) ([]byte, error) { return EncodeStringN(s, n) })
}

func wstringType(n int) valueType {
	return checked(2*n+4, func(b []byte) (string, error) { return ParseWString(b, n) },
		func(s string) ([]byte, error) { return EncodeWString(s, n) })
}

var valueTypes = map[string]valueType{
	"BOOL":          fixed(1, func(b []byte) (bool, error) { return ParseBool(b, 0) }, EncodeBool),
	"BYTE":          fixed(1, ParseByte, EncodeByte),
	"WORD":          fixed(2, ParseWord, EncodeWord),
	"DWORD":         fixed(4, ParseDWord, EncodeDWord),
	"LWORD":         fixed(8, ParseLWord, EncodeLWord),
	"SINT":          fixed(1, ParseSInt, EncodeSInt),
	"USINT":         fixed(1, ParseUSInt, EncodeUSInt),
	"INT":           fixed(2, ParseInt, EncodeInt),
	"UINT":          fixed(2, ParseUInt, EncodeUInt),
	"DINT":          fixed(4, ParseDInt, EncodeDInt),
	"UDINT":         fixed(4, ParseUDInt, EncodeUDInt),
	"LINT":          fixed(8, ParseLInt, EncodeLInt),
	"ULINT":         fixed(8, ParseULInt, EncodeULInt),
	"REAL":          fixed(4, ParseReal, EncodeReal),
	"LREAL":         fixed(8, ParseLReal, EncodeLReal),
	"CHAR":          fixed(1, ParseChar, EncodeChar),
	"WCHAR":         checked(2, ParseWChar, EncodeWChar),
	"S5TIME":        checked(2, ParseS5Time, EncodeS5Time),
	"TIME":          checked(4, ParseTime, EncodeTime),
	"LTIME":         fixed(8, ParseLTime, EncodeLTime),
	"DATE":          checked(2, ParseDate, EncodeDate),
	"TIME_OF_DAY":   checked(4, ParseTimeOfDay, EncodeTimeOfDay),
	"LTOD":          checked(8, ParseLTimeOfDay, EncodeLTimeOfDay),
	"DATE_AND_TIME": checked(8, ParseDateAndTime, EncodeDateAndTime),
	"DTL":           checked(12, ParseDTL, EncodeDTL),
	"LDT":           checked(8, ParseLDT, EncodeLDT),
	"STRING":        stringType(10),
	"WSTRING":       wstringType(10),
}

// latin1 writes characters up to U+00FF as one byte each, as the code page of
// the recorded strings does for them.
func latin1(s string) string {
	var b []byte
	for _, r := range s {
		b = append(b, byte(r))
	}
	return string(b)
}

// groundTruth converts a value of the vector file to what Parse returns.
func groundTruth(t *testing.T, typ, text string) any {
	t.Helper()
	fail := func(err error) {
		if err != nil {
			t.Fatalf("%s %s: %v", typ, text, err)
		}
	}
	var s string
	if text[0] == '"' {
		fail(json.Unmarshal([]byte(text), &s))
	}
	integer := func() int64 { v, err := strconv.ParseInt(text, 10, 64); fail(err); return v }
	unsigned := func() uint64 { v, err := strconv.ParseUint(text, 10, 64); fail(err); return v }
	at := func(layout string) time.Time { v, err := time.Parse(layout, s); fail(err); return v }
	switch typ {
	case "BOOL":
		return text == "true"
	case "BYTE", "USINT":
		return uint8(unsigned())
	case "WORD", "UINT":
		return uint16(unsigned())
	case "DWORD", "UDINT":
		return uint32(unsigned())
	case "LWORD", "ULINT":
		return unsigned()
	case "SINT":
		return int8(integer())
	case "INT":
		return int16(integer())
	case "DINT":
		return int32(integer())
	case "LINT":
		return integer()
	case "REAL":
		v, err := strconv.ParseFloat(text, 32)
		fail(err)
		return float32(v)
	case "LREAL":
		v, err := strconv.ParseFloat(text, 64)
		fail(err)
		return v
	case "CHAR":
		return latin1(s)[0]
	case "WCHAR":
		return []rune(s)[0]
	case "S5TIME", "TIME", "TIME_OF_DAY":
		return time.Duration(integer()) * time.Millisecond
	case "LTIME", "LTOD":
		return time.Duration(integer())
	case "DATE":
		return at(time.DateOnly)
	case "DATE_AND_TIME", "DTL", "LDT":
		return at("2006-01-02T15:04:05.999999999")
	case "STRING":
		return latin1(s)
	case "WSTRING":
		return s
	}
	t.Fatalf("type %q of the vector file has no case", typ)
	return nil
}

// Every value of s7-ground-truth decodes from its bytes and encodes to them.
// The vectors come from another project (testdata/project/README.md).
func TestGroundTruthValues(t *testing.T) {
	file, err := os.ReadFile("../../testdata/project/s7-ground-truth/values.tsv")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i, line := range strings.Split(strings.TrimSpace(string(file)), "\n")[1:] {
		f := strings.Split(line, "\t")
		name, declared, _ := strings.Cut(strings.TrimSuffix(f[0], "]"), "[")
		vt, ok := valueTypes[name]
		if !ok {
			t.Fatalf("line %d: no type %s", i+2, name)
		}
		if declared != "" {
			n, err := strconv.Atoi(declared)
			if err != nil {
				t.Fatal(err)
			}
			if vt = stringType(n); name == "WSTRING" {
				vt = wstringType(n)
			}
		}
		seen[name] = true
		raw, err := hex.DecodeString(f[2])
		if err != nil {
			t.Fatal(err)
		}
		want := groundTruth(t, name, f[1])
		got, err := vt.parse(raw)
		if err != nil || got != want {
			t.Errorf("%s % X = %v, %v; want %v", f[0], raw, got, err, want)
		}
		if enc, err := vt.encode(want); err != nil || !bytes.Equal(enc, raw) {
			t.Errorf("%s %v -> % X, %v; want % X", f[0], want, enc, err, raw)
		}
	}
	for name := range valueTypes {
		if !seen[name] {
			t.Errorf("no vector for %s", name)
		}
	}
}

// The typed values that the compiler of the interop harness put into its
// fixtures, as its sources give them (integer-boundaries, floating-point and
// typed-values at harness v0.9.0).
func TestHarnessFixtureValues(t *testing.T) {
	for _, c := range []struct {
		fixture string
		area    int
		offset  int
		typ     string
		want    any
	}{
		{"integer-boundaries", 0, 0, "SINT", int8(-128)},
		{"integer-boundaries", 0, 1, "SINT", int8(127)},
		{"integer-boundaries", 0, 2, "USINT", uint8(255)},
		{"integer-boundaries", 0, 3, "USINT", uint8(0)},
		{"integer-boundaries", 0, 4, "INT", int16(-32768)},
		{"integer-boundaries", 0, 6, "INT", int16(32767)},
		{"integer-boundaries", 0, 8, "UINT", uint16(65535)},
		{"integer-boundaries", 0, 10, "DINT", int32(-2147483648)},
		{"integer-boundaries", 0, 14, "UDINT", uint32(4294967295)},
		{"floating-point", 0, 0, "REAL", float32(12.5)},
		{"floating-point", 0, 4, "REAL", float32(-1)},
		{"floating-point", 0, 8, "LREAL", float64(1)},
		{"typed-values", 0, 0, "WORD", uint16(4660)},
		{"typed-values", 0, 2, "REAL", float32(12.5)},
		{"typed-values", 0, 6, "BOOL", true},
		{"typed-values", 1, 0, "INT", int16(-1)},
	} {
		file, err := os.ReadFile("../../interop/testdata/fixtures/" + c.fixture + ".compiled.json")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Areas []struct {
				DataBase64 []byte `json:"dataBase64"`
			} `json:"areas"`
		}
		if err := json.Unmarshal(file, &doc); err != nil {
			t.Fatal(err)
		}
		vt := valueTypes[c.typ]
		got, err := vt.parse(doc.Areas[c.area].DataBase64[c.offset : c.offset+vt.size])
		if err != nil || got != c.want {
			t.Errorf("%s offset %d: %s = %v, %v; want %v", c.fixture, c.offset, c.typ, got, err, c.want)
		}
	}
}

// Data of any other length is refused, and nothing is decoded from it.
func TestParseWrongLength(t *testing.T) {
	for name, vt := range valueTypes {
		for _, n := range []int{0, vt.size - 1, vt.size + 1} {
			v, err := vt.parse(make([]byte, n))
			if !errors.Is(err, ErrLength) || !strings.HasPrefix(err.Error(), name[:2]) {
				t.Errorf("%s of %d bytes: %v, %v; want ErrLength", name, n, v, err)
			}
		}
	}
}

func TestParseRefusesWhatIsNoValue(t *testing.T) {
	for _, c := range []struct{ typ, data string }{
		{"WCHAR", "D800"}, {"WCHAR", "FFFF"},
		{"S5TIME", "4000"}, {"S5TIME", "8001"}, {"S5TIME", "0A00"}, {"S5TIME", "00A0"}, {"S5TIME", "000A"},
		{"TIME_OF_DAY", "05265C00"}, {"TIME_OF_DAY", "FFFFFFFF"},
		{"LTOD", "00004E94914F0000"}, {"LTOD", "FFFFFFFFFFFFFFFF"},
		{"LDT", "8000000000000000"},
		{"DATE_AND_TIME", "0000000000000000"}, // month 0
		{"DATE_AND_TIME", "2613301234567892"}, // month 13
		{"DATE_AND_TIME", "2602301234567892"}, // 30 February
		{"DATE_AND_TIME", "2602292334567892"}, // 29 February 2026
		{"DATE_AND_TIME", "2611302434567892"}, // hour 24
		{"DATE_AND_TIME", "2611301260567892"}, // minute 60
		{"DATE_AND_TIME", "2611301234607892"}, // second 60
		{"DATE_AND_TIME", "A011301234567892"}, // digits above 9
		{"DATE_AND_TIME", "261130123456F892"},
		{"DATE_AND_TIME", "26113012345678A2"},
		{"DTL", "000000000000000000000000"},
		{"DTL", "07B10C1F0517 3B3B00000000"}, // 1969
		{"DTL", "08D6040B06172F1032F2D800"},  // 1 ns after the last
		{"DTL", "07EA0B1F0000000000000000"},  // 31 November
		{"DTL", "07EA0B1E0018000000000000"},  // hour 24
		{"DTL", "07EA0B1E00000000 3B9ACA00"}, // 10^9 ns
		{"STRING", "090000000000000000000000"},
		{"STRING", "0A0B00000000000000000000"},
		{"WSTRING", "00090000" + strings.Repeat("0000", 10)},
		{"WSTRING", "000A000B" + strings.Repeat("0000", 10)},
		{"WSTRING", "000A0001D800" + strings.Repeat("0000", 9)},
	} {
		raw, err := hex.DecodeString(strings.ReplaceAll(c.data, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		if v, err := valueTypes[c.typ].parse(raw); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("%s %s = %v, %v; want ErrOutOfRange", c.typ, c.data, v, err)
		}
	}
	for _, bit := range []int{-1, 8} {
		if _, err := ParseBool([]byte{0xFF}, bit); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("bit %d: %v", bit, err)
		}
	}
	if v, err := ParseBool([]byte{0x80}, 7); err != nil || !v {
		t.Errorf("bit 7 = %v, %v", v, err)
	}
	for _, n := range []int{-1, MaxStringLen + 1} {
		if _, err := ParseString(make([]byte, max(0, n+2)), n); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("STRING[%d]: %v", n, err)
		}
	}
	for _, n := range []int{-1, MaxWStringLen + 1} {
		if _, err := ParseWString(make([]byte, max(0, 2*n+4)), n); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("WSTRING[%d]: %v", n, err)
		}
	}
}

func TestEncodeRefusesWhatDoesNotFit(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		typ string
		val any
	}{
		{"WCHAR", rune(-1)}, {"WCHAR", rune(0xD800)}, {"WCHAR", '\U0001F600'},
		{"S5TIME", -10 * time.Millisecond}, {"S5TIME", time.Millisecond},
		{"S5TIME", 10010 * time.Millisecond}, {"S5TIME", 100100 * time.Millisecond},
		{"S5TIME", 1001 * time.Second}, {"S5TIME", 10000 * time.Second},
		{"TIME", time.Microsecond}, {"TIME", time.Duration(math.MaxInt32+1) * time.Millisecond},
		{"TIME", time.Duration(math.MinInt32-1) * time.Millisecond},
		{"TIME_OF_DAY", time.Duration(-1)}, {"TIME_OF_DAY", day}, {"TIME_OF_DAY", time.Microsecond},
		{"LTOD", time.Duration(-1)}, {"LTOD", day},
		{"DATE", at("1989-12-31T23:59:59Z")}, {"DATE", at("2169-06-07T00:00:00Z")}, {"DATE", time.Time{}},
		{"DATE_AND_TIME", at("1989-12-31T23:59:59.999Z")}, {"DATE_AND_TIME", at("2090-01-01T00:00:00Z")},
		{"DATE_AND_TIME", at("2026-01-01T00:00:00.0001Z")},
		{"DTL", at("1969-12-31T23:59:59.999999999Z")}, {"DTL", at("2262-04-11T23:47:16.854775808Z")},
		{"LDT", at("1969-12-31T23:59:59.999999999Z")}, {"LDT", at("2262-04-11T23:47:16.854775808Z")},
		{"STRING", "01234567890"}, {"WSTRING", "01234567890"}, {"WSTRING", "\xff"}, {"WSTRING", "\uFF21"},
	} {
		if b, err := valueTypes[c.typ].encode(c.val); !errors.Is(err, ErrOutOfRange) || b != nil {
			t.Errorf("%s %v -> % X, %v; want ErrOutOfRange", c.typ, c.val, b, err)
		}
	}
	for _, n := range []int{-1, MaxStringLen + 1} {
		if _, err := EncodeStringN("", n); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("STRING[%d]: %v", n, err)
		}
	}
	for _, n := range []int{-1, MaxWStringLen + 1} {
		if _, err := EncodeWString("", n); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("WSTRING[%d]: %v", n, err)
		}
	}
}

// Every S5TIME the format can hold survives decoding and encoding as a time,
// and is written with the smallest base.
func TestS5TimeEveryValue(t *testing.T) {
	for v := range 1 << 16 {
		d, err := ParseS5Time(EncodeWord(uint16(v)))
		digits, bad := strconv.Atoi(fmt.Sprintf("%03X", v&0xFFF))
		if ok := bad == nil && v>>12 <= 3; ok != (err == nil) {
			t.Fatalf("16#%04X: %v", v, err)
		} else if !ok {
			continue
		}
		if want := time.Duration(digits) * []time.Duration{10 * time.Millisecond, 100 * time.Millisecond, time.Second, 10 * time.Second}[v>>12]; d != want {
			t.Fatalf("16#%04X = %v, want %v", v, d, want)
		}
		b, err := EncodeS5Time(d)
		if err != nil {
			t.Fatalf("%v: %v", d, err)
		}
		if back, err := ParseS5Time(b); err != nil || back != d || DecodeWord(b)>>12 > uint16(v>>12) {
			t.Fatalf("%v -> % X = %v, %v", d, b, back, err)
		}
	}
}

// The clock that is written is the one val shows, whatever its location, and
// the weekday counts from Sunday = 1.
func TestTimesWriteTheWallClock(t *testing.T) {
	val := time.Date(2026, 11, 29, 1, 2, 3, 4e6, time.FixedZone("east", 5*3600)) // a Sunday; 28 November in UTC
	want := time.Date(2026, 11, 29, 1, 2, 3, 4e6, time.UTC)
	for _, name := range []string{"DATE_AND_TIME", "DTL", "LDT"} {
		b, err := valueTypes[name].encode(val)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := valueTypes[name].parse(b); err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", name, got, err, want)
		}
		if name == "DATE_AND_TIME" && b[7]&0x0F != 1 || name == "DTL" && b[4] != 1 {
			t.Errorf("%s % X: Sunday is not 1", name, b)
		}
	}
	b, err := EncodeDate(val)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ParseDate(b); err != nil || got != want.Truncate(day) {
		t.Errorf("DATE = %v, %v", got, err)
	}
	last := time.Date(2169, 6, 6, 0, 0, 0, 0, time.UTC)
	if got, err := ParseDate([]byte{0xFF, 0xFF}); err != nil || got != last {
		t.Errorf("last DATE = %v, %v; want %v", got, err, last)
	}
}

// A program that fills a DTL or DT field by field may leave the weekday at 0.
func TestWeekdayIsNotChecked(t *testing.T) {
	want := time.Date(2026, 11, 30, 12, 34, 56, 789e6, time.UTC)
	if got, err := ParseDateAndTime([]byte{0x26, 0x11, 0x30, 0x12, 0x34, 0x56, 0x78, 0x90}); err != nil || got != want {
		t.Errorf("DT = %v, %v", got, err)
	}
	if got, err := ParseDTL([]byte{7, 0xEA, 11, 30, 0, 12, 34, 56, 0x2F, 7, 0x26, 0x40}); err != nil || got.Truncate(time.Second) != want.Truncate(time.Second) {
		t.Errorf("DTL = %v, %v", got, err)
	}
}

func TestLongestStrings(t *testing.T) {
	s := strings.Repeat("x", MaxStringLen)
	b, err := EncodeStringN(s, MaxStringLen)
	if err != nil || len(b) != 256 {
		t.Fatal(len(b), err)
	}
	if got, err := ParseString(b, MaxStringLen); err != nil || got != s {
		t.Error(err)
	}
	w := strings.Repeat("Ω", MaxWStringLen)
	b, err = EncodeWString(w, MaxWStringLen)
	if err != nil || len(b) != 2*MaxWStringLen+4 {
		t.Fatal(len(b), err)
	}
	if got, err := ParseWString(b, MaxWStringLen); err != nil || got != w {
		t.Error(err)
	}
}

// FuzzParse feeds any bytes to every type. What is accepted encodes again, and
// that decodes to the same value; where a value has one representation, to the
// same bytes. What is refused returns the zero value.
func FuzzParse(f *testing.F) {
	names := []string{"BYTE", "WORD", "DWORD", "LWORD", "SINT", "USINT", "INT", "UINT", "DINT", "UDINT", "LINT", "ULINT",
		"REAL", "LREAL", "CHAR", "WCHAR", "S5TIME", "TIME", "LTIME", "DATE", "TIME_OF_DAY", "LTOD", "DATE_AND_TIME", "DTL", "LDT", "STRING", "WSTRING"}
	for i, name := range names {
		f.Add(uint8(i), make([]byte, valueTypes[name].size))
	}
	f.Add(uint8(16), []byte{0x39, 0x99})
	f.Add(uint8(22), []byte{0x26, 0x11, 0x30, 0x12, 0x34, 0x56, 0x78, 0x92})
	f.Add(uint8(23), []byte{7, 0xEA, 11, 30, 2, 12, 34, 56, 7, 0x5B, 0xCD, 0x15})
	f.Add(uint8(25), []byte("\x0a\x03abc\x00\x00\x00\x00\x00\x00\x00"))
	f.Add(uint8(26), append([]byte{0, 10, 0, 1, 0x20, 0xAC}, make([]byte, 18)...))
	// The base of a S5TIME, the weekday and the bytes after a string are free.
	free := map[string]bool{"S5TIME": true, "DATE_AND_TIME": true, "DTL": true, "STRING": true, "WSTRING": true}
	f.Fuzz(func(t *testing.T, which uint8, data []byte) {
		name := names[int(which)%len(names)]
		vt := valueTypes[name]
		v, err := vt.parse(data)
		if err != nil {
			if !errors.Is(err, ErrLength) && !errors.Is(err, ErrOutOfRange) {
				t.Fatalf("%s % X: %v", name, data, err)
			}
			if s := fmt.Sprint(v); s != "0" && s != "" && s != "0s" && s != fmt.Sprint(time.Time{}) {
				t.Fatalf("%s % X: refused with %v", name, data, v)
			}
			return
		}
		enc, err := vt.encode(v)
		if err != nil || len(enc) != vt.size {
			t.Fatalf("%s %v -> % X, %v", name, v, enc, err)
		}
		if name == "REAL" || name == "LREAL" {
			return // a signalling NaN may become a quiet one
		}
		if !free[name] && !bytes.Equal(enc, data) {
			t.Fatalf("%s % X -> %v -> % X", name, data, v, enc)
		}
		if back, err := vt.parse(enc); err != nil || back != v {
			t.Fatalf("%s %v -> % X -> %v, %v", name, v, enc, back, err)
		}
	})
}
