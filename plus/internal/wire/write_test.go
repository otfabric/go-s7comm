// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The block and the member in the tests of requests, and a published checksum.
var (
	somewhere    = Address{Block: 0x8A0E0001, Path: []uint32{9}}
	someChecksum = uint32(0x4CA70840)
)

// The requests that s7commplus-python 0.11.0 (MIT) builds for the same values, by
// _build_symbolic_write_payload. It adds the integrity id later; here it stands where
// WriteValue has it, in front of the last four octets. So two implementations agree. No CPU
// has answered one of these.
func TestWriteValueAsInPython(t *testing.T) {
	const (
		tail   = "00 000004e8 8969 0012 00000000 896a 0013 00 896b 0004 00 00 03 00000000"
		simple = "00000000 01 05 84e59c9040 88d0b88001 02 9376 09 01 "
	)
	for _, tt := range []struct {
		name   string
		member byte
		v      any
		path   []uint32
		want   string
	}{
		{"Bool", 1, true, nil, simple + "0001 01"},
		{"Int", 5, int16(-2), nil, simple + "0007 fffe"},
		{"DInt", 7, int32(-70000), nil, simple + "0008 fbdd10"},
		{"UDInt", 54, uint32(math.MaxUint32), nil, simple + "0004 8fffffff7f"},
		{"LWord", 51, uint64(0x0001020304050607), nil, simple + "000d 0001020304050607"},
		{"ULInt", 49, uint64(math.MaxUint64), nil, simple + "0005 ffffffffffffffffff"},
		{"LTime", 64, int64(math.MinInt64), nil, simple + "0011 c08080808080808000"},
		{"Real in a structure in an array", 8, float32(1.5), []uint32{300, 2, 1, 70000},
			"00000000 01 08 84e59c9040 88d0b88001 05 9376 822c 02 01 84a270 01 000e 3fc00000"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := somewhere
			if tt.path != nil {
				a.Path = tt.path
			}
			w, err := NewWrite(a, someChecksum, tt.member, tt.v)
			if err != nil {
				t.Fatal(err)
			}
			got := WriteValue(0x1234, 0x3B3, 3, w)
			want := append(unhex(t, "31 0000 0542 0000 1234 000003b3 34"), unhex(t, tt.want+tail)...)
			if !bytes.Equal(got, want) {
				t.Errorf("\n got %x\nwant %x", got, want)
			}
		})
	}
}

// sent is what WriteValue sends as the value, read with the decoder for values of a CPU,
// which the recordings and the corpus test.
func sent(t testing.TB, w Write) scalar {
	t.Helper()
	b := WriteValue(1, 2, 3, w)
	c := cursor{b: b[requestHeaderSize:]}
	c.bytes(4)
	if n := c.vu32(); n != 1 {
		t.Fatalf("%x: %d values", b, n)
	}
	for range c.vu32() {
		c.vu32() // the address
	}
	if n := c.vu32(); n != 1 {
		t.Fatalf("%x: value %d", b, n)
	}
	s := c.scalar()
	if rest := append(appendQualifier([]byte{0}), 3, 0, 0, 0, 0); c.err != nil || !bytes.Equal(c.b[c.off:], rest) {
		t.Fatalf("%x: %v, after the value %x", b, c.err, c.b[c.off:])
	}
	return s
}

// boundaries has for each type of member the type on the wire, and values with their octets
// there. The ones of variable length are those that s7commplus-python 0.11.0 gives, where
// another number of octets begins.
var boundaries = map[byte]struct {
	typ    byte
	values map[any]string
}{
	1:  {0x01, map[any]string{false: "00", true: "01"}},
	40: {0x01, map[any]string{false: "00", true: "01"}},
	2:  {0x0A, map[any]string{uint8(0): "00", uint8(255): "ff"}},
	4:  {0x0B, map[any]string{uint16(0): "0000", uint16(0x1234): "1234", uint16(65535): "ffff"}},
	5:  {0x07, map[any]string{int16(-32768): "8000", int16(-1): "ffff", int16(0): "0000", int16(32767): "7fff"}},
	6:  {0x0C, map[any]string{uint32(0): "00000000", uint32(0x12345678): "12345678", uint32(math.MaxUint32): "ffffffff"}},
	7:  {0x08, signed32},
	8: {0x0E, map[any]string{float32(0): "00000000", float32(math.MaxFloat32): "7f7fffff", float32(-math.MaxFloat32): "ff7fffff",
		float32(math.SmallestNonzeroFloat32): "00000001"}},
	11: {0x08, signed32},
	48: {0x0F, map[any]string{0.0: "0000000000000000", math.MaxFloat64: "7fefffffffffffff", -math.MaxFloat64: "ffefffffffffffff",
		math.SmallestNonzeroFloat64: "0000000000000001"}},
	49: {0x05, map[any]string{uint64(0): "00", uint64(127): "7f", uint64(128): "8100", uint64(1<<56 - 1): "ffffffffffffff7f",
		uint64(1 << 56): "80c080808080808000", uint64(math.MaxUint64): "ffffffffffffffffff"}},
	50: {0x09, signed64},
	51: {0x0D, map[any]string{uint64(0): "0000000000000000", uint64(math.MaxUint64): "ffffffffffffffff"}},
	52: {0x02, map[any]string{uint8(0): "00", uint8(255): "ff"}},
	53: {0x03, map[any]string{uint16(0): "0000", uint16(65535): "ffff"}},
	54: {0x04, map[any]string{uint32(0): "00", uint32(127): "7f", uint32(128): "8100", uint32(math.MaxUint32): "8fffffff7f"}},
	55: {0x06, map[any]string{int8(-128): "80", int8(-1): "ff", int8(0): "00", int8(127): "7f"}},
	64: {0x11, signed64},
}

var (
	signed32 = map[any]string{int32(0): "00", int32(63): "3f", int32(64): "8040", int32(-64): "40", int32(-65): "ff3f",
		int32(math.MaxInt32): "87ffffff7f", int32(math.MinInt32): "f880808000"}
	signed64 = map[any]string{int64(0): "00", int64(-1): "7f", int64(1<<55 - 1): "bfffffffffffff7f", int64(1 << 55): "80a080808080808000",
		int64(-1 << 55): "c080808080808000", int64(-1<<55 - 1): "ffdfffffffffffffff", int64(1 << 62): "a08080808080808000",
		int64(math.MaxInt64): "bfffffffffffffffff", int64(math.MinInt64): "c08080808080808000"}
)

func TestWriteBoundaries(t *testing.T) {
	if got, want := slices.Sorted(maps.Keys(writable)), slices.Sorted(maps.Keys(boundaries)); !slices.Equal(got, want) {
		t.Fatalf("types of members %d, want %d", got, want)
	}
	for member, b := range boundaries {
		for v, want := range b.values {
			w, err := NewWrite(somewhere, someChecksum, member, v)
			if err != nil {
				t.Errorf("type %d, %v: %v", member, v, err)
				continue
			}
			if s := sent(t, w); s.typ != b.typ || fmt.Sprintf("%x", w.value[2:]) != want {
				t.Errorf("type %d, %v: type %02x and %x, want %02x and %s", member, v, s.typ, w.value[2:], b.typ, want)
			} else if got := number(s); got != asNumber(v) {
				t.Errorf("type %d, %v: %x arrives", member, v, got)
			}
		}
	}
}

// number is a value as a number of 64 bits, with the sign of a signed one.
func number(s scalar) uint64 {
	switch {
	case s.raw == nil:
		return s.num
	case s.typ == typeSInt:
		return uint64(int8(s.raw[0]))
	case s.typ == typeInt:
		return uint64(int16(binary.BigEndian.Uint16(s.raw)))
	}
	return binary.BigEndian.Uint64(append(make([]byte, 8-len(s.raw)), s.raw...))
}

func asNumber(v any) uint64 {
	switch r := reflect.ValueOf(v); {
	case r.Kind() == reflect.Bool && r.Bool():
		return 1
	case r.Kind() == reflect.Bool:
		return 0
	case r.Kind() == reflect.Float32:
		return uint64(math.Float32bits(v.(float32)))
	case r.CanFloat():
		return math.Float64bits(r.Float())
	case r.CanInt():
		return uint64(r.Int())
	default:
		return r.Uint()
	}
}

// Every type of the corpus that NewWrite takes, with the numbers that the corpus has for the
// three kinds of variable length: what is encoded is read as the same number, and in no more
// octets than the corpus takes.
func TestVariableLengthInCorpus(t *testing.T) {
	corpus := loadCorpus(t)
	for kind, encode := range map[string]func(c *cursor) []byte{
		"u64": func(c *cursor) []byte { return appendValue(nil, typeULInt, c.vu64()) },
		"i32": func(c *cursor) []byte { return appendValue(nil, typeDInt, int32(c.vi32())) },
		"i64": func(c *cursor) []byte { return appendValue(nil, typeLInt, int64(c.vi64())) },
	} {
		n := 0
		for _, c := range corpus[kind] {
			if c.Expected.Status != "accept" {
				continue
			}
			n++
			in := cursor{b: unhex(t, c.Input)}
			out := encode(&in)
			if got, used, err := decodeCase(kind, out); err != nil || got != c.Expected.Result || used != len(out) || used > c.Expected.Consumed {
				t.Errorf("%s: %s is %x, which is %s, %v", c.ID, c.Expected.Result, out, got, err)
			}
		}
		if n < 50 {
			t.Errorf("%s: %d cases", kind, n)
		}
	}
}

func TestNewWriteRefuses(t *testing.T) {
	type text string
	for _, tt := range []struct {
		name     string
		a        Address
		checksum uint32
		member   byte
		v        any
		want     error
	}{
		{"no checksum", somewhere, 0, 5, int16(1), ErrUnsupported},
		{"no path", Address{Block: 0x8A0E0001}, 1, 5, int16(1), ErrUnsupported},
		{"the type of the block", Address{Block: 0x8A0E0001, Path: []uint32{lidTypeInfo}}, 1, 54, uint32(1), ErrUnsupported},
		{"the area of the flags", Address{Block: 0x52, Path: []uint32{9}}, 1, 5, int16(1), ErrUnsupported},
		{"the session", Address{Block: 0x3B3, Path: []uint32{9}}, 1, 5, int16(1), ErrUnsupported},
		{"another block", Address{Block: 0x8A0F0001, Path: []uint32{9}}, 1, 5, int16(1), ErrUnsupported},
		{"NaN", somewhere, 1, 8, float32(math.NaN()), ErrValue},
		{"infinity", somewhere, 1, 8, float32(math.Inf(1)), ErrValue},
		{"negative infinity", somewhere, 1, 8, float32(math.Inf(-1)), ErrValue},
		{"NaN in an LReal", somewhere, 1, 48, math.NaN(), ErrValue},
		{"infinity in an LReal", somewhere, 1, 48, math.Inf(1), ErrValue},
		{"negative infinity in an LReal", somewhere, 1, 48, math.Inf(-1), ErrValue},
		{"nothing", somewhere, 1, 5, nil, ErrValue},
		{"int", somewhere, 1, 5, 1, ErrValue},
		{"a pointer", somewhere, 1, 5, new(int16), ErrValue},
		{"octets", somewhere, 1, 5, []byte{0, 1}, ErrValue},
		{"a type of its own", somewhere, 1, 5, text("1"), ErrValue},
	} {
		w, err := NewWrite(tt.a, tt.checksum, tt.member, tt.v)
		if !errors.Is(err, tt.want) || !reflect.DeepEqual(w, Write{}) {
			t.Errorf("%s: %+v, %v; want %v", tt.name, w, err, tt.want)
		}
	}
	if b := WriteValue(1, 2, 3, Write{}); b != nil {
		t.Errorf("a request without a value: %x", b)
	}
	// Every other type of a member: characters, dates, texts, structures, and whatever is added.
	refused := 0
	for member := range 256 {
		if _, ok := boundaries[byte(member)]; ok {
			continue
		}
		refused++
		for _, b := range boundaries {
			for v := range b.values {
				if _, err := NewWrite(somewhere, 1, byte(member), v); !errors.Is(err, ErrUnsupported) {
					t.Errorf("type %d, %T: %v", member, v, err)
				}
			}
		}
	}
	if refused != 256-18 {
		t.Errorf("%d types are refused", refused)
	}
	// Every type with the values of the others.
	for member, b := range boundaries {
		for _, other := range boundaries {
			for v := range other.values {
				fits := false
				for own := range b.values {
					fits = fits || reflect.TypeOf(own) == reflect.TypeOf(v)
				}
				if _, err := NewWrite(somewhere, 1, member, v); fits != (err == nil) || !fits && !errors.Is(err, ErrValue) {
					t.Errorf("type %d, %T: %v", member, v, err)
				}
			}
		}
	}
}

// writeReplies are the replies of a CPU to writes, from the tests of s7commplus-python.
func writeReplies(t testing.TB) map[string]writeReply {
	t.Helper()
	raw, err := os.ReadFile("testdata/s7commplus-python/write-replies.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]struct {
		Values  int
		Payload string
	}
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	replies := map[string]writeReply{}
	for name, r := range all {
		replies[name] = writeReply{r.Values, unhex(t, r.Payload)}
	}
	return replies
}

type writeReply struct {
	values  int
	payload []byte
}

// What the recorded replies have: some of the values were refused, and the value is not of
// the type of the member.
const (
	recordedPartly  ReturnValue = 0x202C800000E50013
	recordedRefused ReturnValue = 0x800989001176FFFE
)

func TestDecodeWriteRepliesRecorded(t *testing.T) {
	const r = recordedRefused
	replies := writeReplies(t)
	want := map[string][]ReturnValue{
		"good, good": {0, 0}, "good, bad": {0, r}, "bad, good": {r, 0}, "good, bad, good": {0, r, 0}, "bad, bad": {r, r},
	}
	for name, want := range want {
		in := replies[name]
		value, refused, err := decodeWrites(in.payload, in.values)
		if err != nil || !slices.Equal(refused, want) || (value != 0) != slices.Contains(want, r) || value != 0 && value != recordedPartly {
			t.Errorf("%s: %s, %v, %v", name, value, refused, err)
		}
		for n := range in.payload {
			if _, refused, err := decodeWrites(in.payload[:n], in.values); !errors.Is(err, ErrMalformed) || refused != nil {
				t.Errorf("%s, first %d octets: %v, %v", name, n, refused, err)
			}
		}
		// For a request with one value, this is none of its replies, or it is for another.
		got, err := DecodeWriteReply(in.payload)
		if other := slices.Contains(want[1:], r); other != (err != nil) || other && got.Outcome != WriteUnclear {
			t.Errorf("%s, as the reply for one value: %+v, %v", name, got, err)
		}
	}

	// The one reply to a request with one value is published without its end.
	one := replies["one value, refused"]
	if got, err := DecodeWriteReply(one.payload); !errors.Is(err, ErrMalformed) || got != (WriteReply{Return: recordedPartly}) {
		t.Errorf("without its end: %+v, %v", got, err)
	}
	whole := append(bytes.Clone(one.payload), 0x81, 0x42, 0, 0, 0, 0) // as the others have it
	if got, err := DecodeWriteReply(whole); err != nil || got != (WriteReply{WriteRefused, recordedPartly, r}) {
		t.Errorf("with an end: %+v, %v", got, err)
	}
	if len(replies) != len(want)+1 {
		t.Errorf("%d replies", len(replies))
	}
}

func TestDecodeWriteReply(t *testing.T) {
	const (
		partly = "908b90808083ca8013 "
		wrong  = "c082b19080c5edfffe "
		end    = " 8142 00000000"
	)
	refused := WriteReply{WriteRefused, recordedPartly, recordedRefused}
	for _, tt := range []struct {
		name, in string
		want     WriteReply
		err      error
		problem  string
	}{
		{"acknowledged", "00 00" + end, WriteReply{Outcome: WriteAcknowledged}, nil, ""},
		{"refused", partly + "01" + wrong + "00" + end, refused, nil, ""},

		{"nothing", "", WriteReply{}, ErrMalformed, ""},
		{"success and a refusal", "00 01" + wrong + "00" + end, WriteReply{}, ErrMalformed, "1 values"},
		{"the code and no list", partly + "00" + end, WriteReply{Return: recordedPartly}, ErrMalformed, "0 values"},
		{"another value", partly + "02" + wrong + "00" + end, WriteReply{Return: recordedPartly}, ErrMalformed, "item 2, and only 1"},
		{"this one and another", partly + "01" + wrong + "02" + wrong + "00" + end, WriteReply{Return: recordedPartly}, ErrMalformed, "item 2, and only 1"},
		{"twice", partly + "01" + wrong + "01" + wrong + "00" + end, WriteReply{Return: recordedPartly}, ErrMalformed, "second error"},
		{"an error that is none", partly + "01 00 00" + end, WriteReply{Return: recordedPartly}, ErrMalformed, "that is none"},
		{"an error that is no failure", partly + "01 13 00" + end, WriteReply{Return: recordedPartly}, ErrUnsupported, "nothing shows"},
		{"another error with the same code", partly + "01 c082b19080c5edfefe 00" + end, WriteReply{Return: recordedPartly}, ErrUnsupported, "nothing shows"},
		{"the same code alone", "13 01" + wrong + "00" + end, WriteReply{Return: 0x13}, ErrMalformed, "1 values"},
		{"the same code for a read", "9089f0808082b48013 01" + wrong + "00" + end, WriteReply{Return: 0x20278000009A0013}, ErrMalformed, "1 values"},
		// What some sources take for a refusal of the whole request. 0x8318890001B3FFFE is of
		// a login that a CPU refused.
		{"refused as a whole", "c1c691908086e7fffe 00" + end, WriteReply{Return: 0x8318890001B3FFFE}, ErrUnsupported, "nothing shows"},
		{"a failure without a list", "ffffffffffffffffff 00" + end, WriteReply{Return: math.MaxUint64}, ErrUnsupported, "nothing shows"},
		{"a failure with a list", "ffffffffffffffffff 01" + wrong + "00" + end, WriteReply{Return: math.MaxUint64}, ErrMalformed, "1 values"},
		{"the code of another part of the CPU", "908b90809683ca8013 01" + wrong + "00" + end, WriteReply{Return: 0x202C8002C0E50013}, ErrMalformed, "1 values"},
		{"no failure, and no success", "01 00" + end, WriteReply{Return: 1}, ErrUnsupported, "nothing shows"},
		{"more after the end", "00 00" + end + "00", WriteReply{}, ErrMalformed, "octets too many"},
		{"another end", "00 00 8142 00000001", WriteReply{}, ErrMalformed, "in place of the end"},
		{"no integrity id", "00 00 00000000", WriteReply{}, ErrMalformed, ""},
		{"refused, and more after the end", partly + "01" + wrong + "00" + end + "00", WriteReply{Return: recordedPartly}, ErrMalformed, "octets too many"},
		{"refused, and another end", partly + "01" + wrong + "00 8142 01000000", WriteReply{Return: recordedPartly}, ErrMalformed, "in place of the end"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := unhex(t, tt.in)
			got, err := DecodeWriteReply(in)
			if got != tt.want || !errors.Is(err, tt.err) || err != nil && !strings.Contains(err.Error(), tt.problem) {
				t.Errorf("%+v, %v; want %+v, %v %q", got, err, tt.want, tt.err, tt.problem)
			}
			if tt.problem == "octets too many" {
				return // without them it is a reply
			}
			for n := range in {
				if got, err := DecodeWriteReply(in[:n]); err == nil || got.Outcome != WriteUnclear || got.Refused != 0 {
					t.Errorf("first %d octets: %+v, %v", n, got, err)
				}
			}
		})
	}
}

// There is no return value with which a CPU is known to refuse a whole request. This is what
// one would do in the table.
func TestRefusedAsAWhole(t *testing.T) {
	if len(refusedWhole) != 0 {
		t.Fatalf("%v: each needs its own test with what was recorded", refusedWhole)
	}
	const made ReturnValue = 0x8000000000000001
	refusedWhole[made] = "made up for this test"
	defer delete(refusedWhole, made)
	in := unhex(t, "c08080808080808001 00 05 00000000")
	if got, err := DecodeWriteReply(in); err != nil || got != (WriteReply{WriteRefused, made, made}) {
		t.Errorf("%+v, %v", got, err)
	}
	if _, refused, err := decodeWrites(in, 2); err != nil || !slices.Equal(refused, []ReturnValue{made, made}) {
		t.Errorf("%v, %v", refused, err)
	}
	with := unhex(t, "c08080808080808001 01 c082b19080c5edfffe 00 05 00000000")
	if got, err := DecodeWriteReply(with); !errors.Is(err, ErrMalformed) || got.Outcome != WriteUnclear {
		t.Errorf("with a list: %+v, %v", got, err)
	}
}

// The replies to writes in the corpus of s7commplus-lean are made up. Their octets are used
// here, and not what it says about them: it takes any failure for a refusal, and for the
// error of a value numbers that no CPU is known to send. So only three answers are left: what
// the corpus takes for written is written, what it does not read is not read here, and for
// all others nothing is known. None is a refusal.
func TestWriteRepliesInCorpus(t *testing.T) {
	written, unread, unclear := 0, 0, 0
	for _, c := range loadCorpus(t)["writereply"] {
		in := unhex(t, c.Input)
		if len(in) == 0 {
			unread++ // no number of values
			continue
		}
		list := cursor{b: in[1:]}
		list.vu64()
		refused, _ := list.refusals(int(in[0]))
		whole := append(bytes.Clone(in[1:1+list.off]), 5, 0, 0, 0, 0) // the corpus does not look at the end
		value, got, err := decodeWrites(whole, int(in[0]))
		switch {
		case c.Expected.Status != "accept":
			if unread++; err == nil {
				t.Errorf("%s %s: %s, %v", c.ID, c.Input, value, got)
			}
		case strings.Trim(c.Expected.Result, "-,") == "":
			if written++; err != nil || value != 0 || slices.ContainsFunc(got, func(r ReturnValue) bool { return r != 0 }) {
				t.Errorf("%s %s: %s, %v, %v", c.ID, c.Input, value, got, err)
			}
		default:
			if unclear++; err == nil {
				t.Errorf("%s %s: %s, %v", c.ID, c.Input, value, got)
			}
			if c.Expected.Result == "refused" {
				break
			}
			var all []string // the numbers in the list are the same
			for _, r := range refused {
				if r == 0 {
					all = append(all, "-")
				} else {
					all = append(all, strconv.FormatUint(uint64(r), 10))
				}
			}
			if text := strings.Join(all, ","); list.err != nil || text != c.Expected.Result {
				t.Errorf("%s %s: the list is %s, %v", c.ID, c.Input, text, list.err)
			}
		}
	}
	if written != 21 || unread != 78 || unclear != 78 {
		t.Errorf("%d written, %d not read, %d not clear", written, unread, unclear)
	}
}

// A list goes on for as long as the reply does, and each value is in it once: what is
// allocated goes with the request, and not with what is in the reply.
func TestWriteRepliesAllocateLittle(t *testing.T) {
	const budget = 16 << 10
	again := strings.Repeat("01c082b19080c5edfffe", 1<<16)
	for name, in := range map[string]string{
		"a long list":      "13" + again,
		"a high number":    "13 8fffffff7f c082b19080c5edfffe",
		"octets after it":  "00 00 05 00000000" + again,
		"a return value":   strings.Repeat("ff", 1<<20),
		"an integrity id":  "00 00" + strings.Repeat("ff", 1<<20),
		"zeros":            strings.Repeat("00", 1<<20),
		"a cut list":       "13 01 c082",
		"success and list": "00" + again,
	} {
		b := unhex(t, in)
		var err error
		if n := allocated(func() { _, err = DecodeWriteReply(b) }); err == nil || n > budget {
			t.Errorf("%s: %d octets allocated, %v", name, n, err)
		}
	}
}

func FuzzDecodeWriteReply(f *testing.F) {
	for _, r := range writeReplies(f) {
		f.Add(r.payload, uint8(r.values))
	}
	for _, c := range loadCorpus(f)["writereply"] {
		if in := unhex(f, c.Input); len(in) > 0 && c.Expected.Status == "accept" {
			f.Add(append(in[1:], 5, 0, 0, 0, 0), in[0])
		}
	}
	f.Fuzz(func(t *testing.T, in []byte, values uint8) {
		one, err := DecodeWriteReply(in)
		if (err != nil) != (one.Outcome == WriteUnclear) || (one.Outcome == WriteRefused) != (one.Refused == recordedRefused) {
			t.Errorf("%x: %+v, %v", in, one, err)
		}
		if one.Outcome == WriteAcknowledged {
			rest, zeros := in, 0
			for zeros < 2 { // the return value and the end of the list, each in any length
				after, ok := bytes.CutPrefix(bytes.TrimLeft(rest, "\x80"), []byte{0})
				if !ok {
					t.Fatalf("%x: %+v", in, one)
				}
				rest, zeros = after, zeros+1
			}
			if one.Return != 0 || len(rest) < 5 || len(rest) > 9 {
				t.Errorf("%x: %+v", in, one)
			}
		}
		value, refused, err := decodeWrites(in, int(values))
		if err != nil {
			if refused != nil {
				t.Errorf("%x: %v, %v", in, refused, err)
			}
			return
		}
		listed := slices.ContainsFunc(refused, ReturnValue.Failed)
		if len(refused) != int(values) || listed != (value != 0) || value != 0 && value != recordedPartly || !bytes.HasSuffix(in, make([]byte, 4)) {
			t.Errorf("%x: %s, %v", in, value, refused)
		}
		// Nothing shorter and nothing longer is a reply as well.
		for n := range in {
			if _, _, err := decodeWrites(in[:n], int(values)); err == nil {
				t.Fatalf("%x: the first %d octets are good too", in, n)
			}
		}
		if _, _, err := decodeWrites(append(bytes.Clone(in), 0), int(values)); err == nil {
			t.Errorf("%x: good with one more", in)
		}
	})
}

func FuzzWriteValue(f *testing.F) {
	for member, b := range boundaries {
		for v := range b.values {
			f.Add(member, asNumber(v), someChecksum, uint32(9), uint32(1))
		}
	}
	f.Add(byte(19), uint64(1), uint32(0), uint32(1), uint32(0))
	f.Fuzz(func(t *testing.T, member byte, n uint64, checksum, first, second uint32) {
		v := map[byte]any{1: n&1 != 0, 2: uint8(n), 4: uint16(n), 5: int16(n), 6: uint32(n), 7: int32(n), 8: math.Float32frombits(uint32(n)),
			48: math.Float64frombits(n), 49: n, 50: int64(n), 51: n, 52: uint8(n), 53: uint16(n), 54: uint32(n), 55: int8(n),
			11: int32(n), 40: n&1 != 0, 64: int64(n)}[member]
		w, err := NewWrite(Address{Block: 0x8A0E0000 | second&0xFFFF, Path: []uint32{first, second}}, checksum, member, v)
		good := v != nil && checksum != 0 && first != lidTypeInfo
		if f, ok := v.(float32); ok {
			good = good && !math.IsNaN(float64(f)) && !math.IsInf(float64(f), 0)
		} else if f, ok := v.(float64); ok {
			good = good && !math.IsNaN(f) && !math.IsInf(f, 0)
		}
		if good != (err == nil) {
			t.Fatalf("type %d, %v: %v", member, v, err)
		}
		if err != nil {
			return
		}
		if got := sent(t, w); got.typ != boundaries[member].typ || number(got) != asNumber(v) {
			t.Errorf("type %d, %v: %+v", member, v, got)
		}
		a := cursor{b: w.address}
		if got := []uint32{a.vu32(), a.vu32(), a.vu32(), a.vu32(), a.vu32(), a.vu32()}; a.err != nil || a.left() != 0 ||
			!slices.Equal(got, []uint32{checksum, 0x8A0E0000 | second&0xFFFF, 3, idActualValue, first, second}) {
			t.Errorf("%x: %x, %v", w.address, got, a.err)
		}
	})
}
