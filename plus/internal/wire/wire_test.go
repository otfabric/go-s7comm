// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
)

// The requests octet by octet. InitSSL is the frame that the public clients
// send; the others follow the layout that the comments in session.go name.
func TestRequests(t *testing.T) {
	const qualifier = "000004e8 8969 0012 00000000 896a 0013 00 896b 0004 00 00"
	tests := []struct {
		name string
		got  []byte
		want string
	}{
		{"InitSSL", InitSSL(0), "31 0000 05b3 0000 0000 00000000 30 00000000"},
		{"CreateSession", CreateSession(1), "31 0000 04ca 0000 0001 00000120 36" +
			"0000011d 0004 00 00000000" +
			"a1 000000d3 821f 00 00" +
			"a3 822c 0012 80c3c901" +
			"a1 000000d3 817f 00 00 a2" +
			"a2 00000000"},
		{"SetupSession", SetupSession(2, 0x3B3, []byte{0, typeUDInt, 5}), "31 0000 0542 0000 0002 000003b3 34" +
			"000003b3 01 01 8232 01 0004 05 00" + qualifier + "00000000"},
		{"DeleteSession", DeleteSession(3, 0x3B3, 0x81), "31 0000 04d4 0000 0003 000003b3 34" +
			"000003b3 00" + qualifier + "8101 00000000"},
		{"Explore", Explore(4, 0x3B3, ProgramID, 1, AttrName, AttrNumber), "31 0000 04bb 0000 0004 000003b3 34" +
			"00000003 00 01 01 00 00 02 8169 9359 01 00000000 00"},
		{"Explore of everything", Explore(4, 0x3B3, 0x92000029, 0x80), "31 0000 04bb 0000 0004 000003b3 34" +
			"92000029 00 01 01 00 00 00 8100 00000000 00"},
		{"ReadAccessLevel", ReadAccessLevel(6, 0x3B3, 0x81), "31 0000 0586 0000 0006 000003b3 34" +
			"000003b3 20 04 01 8e32" + qualifier + "0001 8101 00000000"},
		{"ReadTypeID", ReadTypeID(5, 0x3B3, 0x8A0E0029, 2), "31 0000 054c 0000 0005 000003b3 34" +
			"00000000 01 05 00 88d0b88029 02 9376 01" + qualifier + "02 00000000"},
	}
	for _, tt := range tests {
		if want := unhex(t, tt.want); !bytes.Equal(tt.got, want) {
			t.Errorf("%s:\n got %x\nwant %x", tt.name, tt.got, want)
		}
	}
}

func TestAppendVLQ(t *testing.T) {
	for v, want := range map[uint32]string{0: "00", 1: "01", 0x7F: "7f", 0x80: "8100", 306: "8232", 0x3FFF: "ff7f", 0x4000: "818000", math.MaxUint32: "8fffffff7f"} {
		got := appendVLQ(nil, v)
		if !bytes.Equal(got, unhex(t, want)) {
			t.Errorf("%d: %x, want %s", v, got, want)
		}
		c := cursor{b: got}
		if back := c.vu32(); back != v || c.err != nil || c.left() != 0 {
			t.Errorf("%d read back as %d, %v", v, back, c.err)
		}
	}
}

func TestFrames(t *testing.T) {
	data := []byte{1, 2, 3, 4, 5}
	tests := []struct {
		size int
		data []byte
		want []string
	}{
		{5, data, []string{"72020005010203040572020000"}},
		{2, data, []string{"720200020102", "720200020304", "720200010572020000"}},
		{0, data[:2], []string{"7202000101", "720200010272020000"}},
		{1 << 20, data[:1], []string{"720200010172020000"}},
	}
	for _, tt := range tests {
		got := Frames(Version2, tt.data, tt.size)
		if len(got) != len(tt.want) {
			t.Fatalf("size %d: %d frames, want %d", tt.size, len(got), len(tt.want))
		}
		for i := range got {
			if !bytes.Equal(got[i], unhex(t, tt.want[i])) {
				t.Errorf("size %d, frame %d: %x, want %s", tt.size, i, got[i], tt.want[i])
			}
		}
		m, err := readAll(bytes.Join(got, nil))
		if err != nil || m.Version != Version2 || !bytes.Equal(m.Data, tt.data) {
			t.Errorf("size %d: read back %v, %v", tt.size, m, err)
		}
	}
}

func TestReaderEventBetweenFragments(t *testing.T) {
	stream := unhex(t, "7202 0002 0102"+"72fe 0003 aabbcc"+"72fe 0000"+"7202 0001 03"+"7202 0000"+"72fe 0001 dd")
	r := NewReader(iotest.OneByteReader(bytes.NewReader(stream)), 100)
	want := []Message{
		{Version: VersionEvent, Data: []byte{0xAA, 0xBB, 0xCC}},
		{Version: Version2, Data: []byte{1, 2, 3}},
		{Version: VersionEvent, Data: []byte{0xDD}},
	}
	for i, w := range want {
		m, err := r.Next()
		if err != nil || m.Version != w.Version || !bytes.Equal(m.Data, w.Data) {
			t.Fatalf("message %d: %v, %v; want %v", i, m, err, w)
		}
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("at the end: %v", err)
	}
}

// fragments is a stream of one message of length octets in large fragments. It counts
// what was read of it.
type fragments struct {
	length, read int
	frame        []byte
}

func (f *fragments) Read(b []byte) (int, error) {
	if len(f.frame) == 0 {
		n := min(f.length, 0xFFFF)
		f.length -= n
		f.frame = append([]byte{protocolID, Version2, byte(n >> 8), byte(n)}, make([]byte, n)...)
	}
	n := copy(b, f.frame)
	f.frame = f.frame[n:]
	f.read += n
	return n, nil
}

// Passing over has an end: a message that is larger than MaxPassed is an error, however
// much of it there is, and so is every one over the limit after PassNoMore.
func TestReaderPassesNoFurther(t *testing.T) {
	in := &fragments{length: MaxPassed}
	r, found := NewReader(in, 40), 0
	r.SetLimit(40, func() { found++ })
	if m, err := r.Next(); err != nil || !m.Cut || found != 1 || in.length != 0 {
		t.Errorf("a message of MaxPassed octets: cut %v, %v; told %d times", m.Cut, err, found)
	}
	in.length = math.MaxInt
	in.read = 0
	if _, err := r.Next(); !errors.Is(err, ErrLimit) || found != 2 || in.read > MaxPassed+headerSize*(MaxPassed/0xFFFF+2) {
		t.Errorf("a message without an end: %v after %d octets; told %d times", err, in.read, found)
	}

	in = &fragments{length: 1000}
	r = NewReader(in, 40)
	r.SetLimit(40, func() {})
	if m, err := r.Next(); err != nil || !m.Cut || r.PassNoMore() {
		t.Errorf("after a message that was passed over: cut %v, %v, or it is still passed over", m.Cut, err)
	}

	in = &fragments{length: math.MaxInt}
	r = NewReader(in, 40)
	r.SetLimit(40, func() { // while it is passed over
		if !r.PassNoMore() {
			t.Error("it is not passing over a message")
		}
	})
	if _, err := r.Next(); !errors.Is(err, ErrLimit) || in.read > headerSize+keptOfCut {
		t.Errorf("after PassNoMore: %v after %d octets", err, in.read)
	}
	r = NewReader(&fragments{length: 40}, 40)
	r.SetLimit(40, func() {})
	if r.PassNoMore() {
		t.Error("it is passing over a message that did not begin")
	}
	if m, err := r.Next(); err != nil || m.Cut || len(m.Data) != 40 {
		t.Errorf("a message within the limit after PassNoMore: %v", err)
	}
}

// A message over the limit that is to be passed over is no error. The messages before and
// behind it, and an event inside it, come as they are.
func TestReaderPassesOver(t *testing.T) {
	head := strings.Repeat("ab", 90)
	for name, tt := range map[string]struct {
		stream string
		want   int // octets that are kept of it
	}{
		"one fragment":         {"7202 005a " + head + "7202 0000", keptOfCut},
		"small ones":           {strings.Repeat("7202 0005 ababababab", 18) + "7202 0000", 40},
		"with an event inside": {"7202 001e " + head[:60] + "7202 001e " + head[:60] + "72fe 0001 dd 7202 001e " + head[:60] + "7202 0000", keptOfCut},
	} {
		for _, slow := range []bool{false, true} {
			var in io.Reader = bytes.NewReader(unhex(t, "7202 0001 01 7202 0000"+tt.stream+"7202 0028"+head[:80]+"7202 0000"+"7202 005a "+head+"7202 0000"))
			if slow {
				in = iotest.OneByteReader(in)
			}
			r := NewReader(in, 40)
			r.SetLimit(40, func() {})
			var got []Message
			for range 3 {
				m, err := r.Next()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if m.Version == VersionEvent {
					if m.Cut || len(m.Data) != 1 {
						t.Errorf("%s: event %+v", name, m)
					}
					if m, err = r.Next(); err != nil {
						t.Fatalf("%s: %v", name, err)
					}
				}
				got = append(got, m)
			}
			if got[0].Cut || len(got[0].Data) != 1 || !got[1].Cut || len(got[1].Data) < min(tt.want, keptOfCut) || len(got[1].Data) > keptOfCut || got[2].Cut || len(got[2].Data) != 40 {
				t.Errorf("%s: %+v", name, got)
			}
			if strings.Trim(hex.EncodeToString(got[1].Data), "ab") != "" {
				t.Errorf("%s: %x", name, got[1].Data)
			}
			r.SetLimit(40, nil)
			if _, err := r.Next(); !errors.Is(err, ErrLimit) {
				t.Errorf("%s: then %v", name, err)
			}
		}
	}
	for name, tt := range map[string]struct {
		in   string
		want error
	}{
		"ends in the part that is kept":    {"7202 005a 0102", io.ErrUnexpectedEOF},
		"ends in the part that is dropped": {"7202 005a " + head[:170], io.ErrUnexpectedEOF},
		"ends before its trailer":          {"7202 005a " + head, io.ErrUnexpectedEOF},
		"another version inside":           {"7202 005a " + head + "7201 0001 01", ErrMalformed},
		"something else inside":            {"7202 005a " + head + "0000 0000", ErrMalformed},
	} {
		r := NewReader(bytes.NewReader(unhex(t, tt.in)), 40)
		r.SetLimit(40, func() {})
		if _, err := r.Next(); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReaderErrors(t *testing.T) {
	tests := []struct {
		name, in string
		want     error
	}{
		{"nothing", "", io.EOF},
		{"part of a header", "7202", io.ErrUnexpectedEOF},
		{"part of a fragment", "7202000401", io.ErrUnexpectedEOF},
		{"no data of a fragment", "72020004", io.ErrUnexpectedEOF},
		{"no trailer", "7202000101", io.ErrUnexpectedEOF},
		{"no data of an event", "72fe0005", io.ErrUnexpectedEOF},
		{"not a frame", "03000016", ErrMalformed},
		{"unknown version", "7204000101", ErrMalformed},
		{"version 0", "7200000101", ErrMalformed},
		{"version changes", "720100010172020001", ErrMalformed},
		{"trailer of another version", "720100010172020000", ErrMalformed},
		{"trailer alone", "72010000", ErrMalformed},
		{"session key", "72030024", ErrProtectedFrame},
		{"fragment over the limit", "7202000b", ErrLimit},
		{"fragments over the limit", "72020006000000000000" + "72020005", ErrLimit},
		{"event over the limit", "72fe000b", ErrLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := NewReader(bytes.NewReader(unhex(t, tt.in)), 10).Next()
			if !errors.Is(err, tt.want) {
				t.Fatalf("%v, %v; want %v", m, err, tt.want)
			}
		})
	}
}

// allocated is the number of octets that f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A length is not a reason to allocate: only octets that arrived are.
func TestHostileLengthsAllocateLittle(t *testing.T) {
	const budget = 16 << 10
	session := "00 01 05 a1 00000001 00 00 00 a3 8232 "
	tests := []struct {
		name string
		f    func() error
	}{
		{"frame", func() error {
			_, err := NewReader(bytes.NewReader([]byte{0x72, 2, 0xFF, 0xFF, 1}), 1<<20).Next()
			return err
		}},
	}
	for name, value := range map[string]string{
		"text":                      "0015 8fffffff7f",
		"blob":                      "0014 00 8fffffff7f",
		"array":                     "1010 8fffffff7f",
		"array of blobs":            "1014 8fffffff7f 0000",
		"array of 2^29 of 8 octets": "1010 8280808000",
	} {
		in := unhex(t, session+value)
		tests = append(tests, struct {
			name string
			f    func() error
		}{name, func() error { _, err := DecodeSessionReply(in); return err }})
	}
	for name, in := range map[string]string{
		"list of members": typeStart + "ab ffff 01000000",
		"list of names":   typeStart + "ac ffff ff 41",
		"attributes":      typeStart + "a3 8169 0015 8fffffff7f",
		"items":           "00 8fffffff7f 0012",
		"array in item":   "00 01 100c 8fffffff7f 00",
	} {
		in, decode := unhex(t, in), func(b []byte) error { _, err := DecodeExplore(b); return err }
		if strings.Contains(name, "item") {
			decode = func(b []byte) error { _, _, err := DecodeTypeID(b); return err }
		}
		tests = append(tests, struct {
			name string
			f    func() error
		}{name, func() error { return decode(in) }})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var err error
			if n := allocated(func() { err = tt.f() }); n > budget {
				t.Errorf("%d octets allocated, budget %d", n, budget)
			}
			if err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestDecodeResponse(t *testing.T) {
	for _, op := range []string{"32", "02"} {
		r, err := DecodeResponse(unhex(t, op+"0000 04ca 0000 0102 36 aabb"))
		if err != nil || r.Function != FuncCreateObject || r.Sequence != 0x102 || !bytes.Equal(r.Payload, []byte{0xAA, 0xBB}) || r.Notification {
			t.Errorf("operation %s: %+v, %v", op, r, err)
		}
	}
	if r, err := DecodeResponse(unhex(t, "33 000003e8 000000000000")); err != nil || !r.Notification {
		t.Errorf("notification: %+v, %v", r, err)
	}
	for _, in := range []string{"", "32", "32 0000 04ca 0000 0102", "31 0000 04ca 0000 0102 36"} {
		if r, err := DecodeResponse(unhex(t, in)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: %+v, %v", in, r, err)
		}
	}
}

func TestFunctionNames(t *testing.T) {
	for f, want := range map[Function]string{
		FuncCreateObject: "CreateObject", FuncDeleteObject: "DeleteObject", FuncSetMultiVariables: "SetMultiVariables",
		FuncInitSSL: "InitSSL", FuncExplore: "Explore", FuncGetMultiVariables: "GetMultiVariables",
		FuncGetVarSubStreamed: "GetVarSubStreamed",
		funcError:             "Error", funcError2: "Error", 0x04CB: "function 0x04CB",
	} {
		if f.String() != want || f.IsError() != (want == "Error") {
			t.Errorf("0x%04X: %s, error %v", uint16(f), f, f.IsError())
		}
	}
}

func TestReturnValue(t *testing.T) {
	tests := []struct {
		in     string
		want   ReturnValue
		failed bool
	}{
		{"00", 0, false},
		{"11", 17, false},
		{"a0a08080808080" + "8011", 0x4080000000000011, false}, // usable, with a warning
		{"d180b3a08086b9ff89", 0xA2019A00019CFF89, true},
		{"83ff7f", 0xFFFF, true},                   // code -1
		{"c0808080808080" + "8000", 1 << 63, true}, // bit 63 alone
	}
	for _, tt := range tests {
		v, err := DecodeReturnValue(append(unhex(t, tt.in), 0xFF))
		if err != nil || v != tt.want || v.Failed() != tt.failed {
			t.Errorf("%s: %s, failed %v, %v; want %s", tt.in, v, v.Failed(), err, tt.want)
		}
	}
	if s := ReturnValue(0xA2019A00019CFF89).String(); s != "0xA2019A00019CFF89 (code -119)" {
		t.Error(s)
	}
	for _, in := range []string{"", "80", "ffffffffffffffff"} {
		if _, err := DecodeReturnValue(unhex(t, in)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestDecodeEvent(t *testing.T) {
	fixed := strings.Repeat("00", 16)
	ret := func(v string) string { return fixed + "00000017 00000001 00009d71 0000 0009" + v }
	tests := []struct {
		name, in string
		want     Event
		err      error
	}{
		{"nothing more", fixed, Event{}, nil},
		{"text", fixed + "4c4f474f5554", Event{Text: "LOGOUT"}, nil},
		{"short text", fixed + "4c4f47", Event{Text: "LOG"}, nil},
		{"value 0", ret("0000000000000000"), Event{}, nil},
		{"value 1", ret("0000000000000001"), Event{Return: 1}, nil},
		{"value -2", ret("fffffffffffffffe"), Event{Fatal: true, Return: -2}, nil},
		{"after other members", fixed + "00000017 00000001 00000001 0000 0004 00000009 00000002 0000 0005 0000000000000001 00000003 0000 0001 01" +
			"00009d71 0000 0009 ffffffffffffffff", Event{Fatal: true, Return: -1}, nil},
		{"structure without one", fixed + "00000017 00000001 00000000", Event{Fatal: true}, nil},
		{"empty structure", fixed + "00000017 00000001", Event{Fatal: true}, nil},
		{"short", fixed[2:], Event{}, ErrMalformed},
		{"no id", fixed + "00000017 0000", Event{}, ErrMalformed},
		{"member ends early", fixed + "00000017 00000001 00000001 0000", Event{}, ErrMalformed},
		{"value ends early", ret("00000000"), Event{}, ErrMalformed},
		{"value of another type", fixed + "00000017 00000001 00009d71 0000 0004 00000000", Event{}, ErrMalformed},
		{"member with flags", fixed + "00000017 00000001 00000001 0010 0004 00000000", Event{}, ErrUnsupported},
		{"member of type text", fixed + "00000017 00000001 00000001 0000 0015 00000000", Event{}, ErrUnsupported},
		{"member of type null", fixed + "00000017 00000001 00000001 0000 0000", Event{}, ErrUnsupported},
		{"member of no type", fixed + "00000017 00000001 00000001 0000 0104 00000000", Event{}, ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeEvent(unhex(t, tt.in))
			if got != tt.want || !errors.Is(err, tt.err) {
				t.Errorf("%+v, %v; want %+v, %v", got, err, tt.want, tt.err)
			}
		})
	}
}

func TestValue(t *testing.T) {
	tests := []struct {
		in     string
		single bool
		err    error
	}{
		{"0001 01", true, nil},
		{"8002 01", true, nil},
		{"0011 7f", true, nil}, // a time span of -1
		{"0014 00 02 aabb", true, nil},
		{"0014 02 0000000000000000 03 01 aa", true, nil},
		{"0014 02 0000000000000000 04 01 aa", true, ErrUnsupported},
		{"1002 03 010203", false, nil},
		{"9003 02 01020304", false, nil},
		{"100c 01 deadbeef", false, nil}, // as recorded, see TestDecodeValuesRecordings
		{"100d 01 0000000000000001", false, ErrUnsupported},
		{"1014 02 00 01 aa 00 00", false, nil},
		{"4015 01 01 41 05 00 00", false, nil},
		{"4014 01 00 01 41 00", false, nil},
		{"4015 01 01 41", false, ErrMalformed},
		{"4004 01 01 00", false, ErrUnsupported},
		{"1004 01 01", false, ErrUnsupported}, // elements of variable length
		{"1000 01", false, ErrUnsupported},
		{"1003 02 0102", false, ErrMalformed},
		{"2004 01 01", true, ErrUnsupported},
		{"0016 00", true, ErrUnsupported},
		{"0003 01", true, ErrMalformed},
		{"00", false, ErrMalformed},
		{"", false, ErrMalformed},
	}
	for _, tt := range tests {
		c := cursor{b: unhex(t, tt.in)}
		_, single := c.value()
		if !errors.Is(c.err, tt.err) || single != tt.single || c.err == nil && c.left() != 0 {
			t.Errorf("%s: single %v, %v, %d octets left; want %v, %v", tt.in, single, c.err, c.left(), tt.single, tt.err)
		}
	}
}

const (
	replyIDs = "00 02 8733 8734 "
	replyObj = "a1 00000120 821f 00 00 "
	replyEnd = "a2 00000000"
	version  = "0017 0000013a 823b 0004 05 823f 0015 05 313b413b42 8241 0003 0003 00 "
)

func TestDecodeSessionReply(t *testing.T) {
	const stripped = "0017 0000013a 823b 0004 05 823f 0015 00 8241 0003 0003 00"
	tests := []struct {
		name, in, version, device string
	}{
		{"structure", replyIDs + replyObj + "a3 8232 " + version + replyEnd, stripped, "1;A;B"},
		{"number", replyIDs + replyObj + "a3 8232 0004 05" + replyEnd, "0004 05", ""},
		{"text without a device", replyIDs + replyObj + "a3 8232 0017 0000013a 823b 0004 05 00" + replyEnd, "0017 0000013a 823b 0004 05 00", ""},
		{"device that is no text", replyIDs + replyObj + "a3 8232 0017 0000013a 823f 0004 05 00" + replyEnd, "0017 0000013a 823f 0004 05 00", ""},
		{"the last one counts", replyIDs + replyObj + "a3 8232 " + version + "a3 8232 0004 05" + replyEnd, "0004 05", ""},
		{"structure in a structure", replyIDs + replyObj + "a3 8232 0017 0000013a 01 0017 00000001 823f 0015 01 41 00 00" + replyEnd,
			"0017 0000013a 01 0017 00000001 823f 0015 01 41 00 00", ""},
		{"other elements", replyIDs + "a1 00000120 821f 00 05 07" + "a4 05 00000001" + "a3 01 0017 00000001 823f 0015 01 41 00" +
			"a1 000000d3 817f 00 00 a3 8232 0002 01 a2" + "a3 8232 " + version + replyEnd, stripped, "1;A;B"},
		{"warning", "a0a08080808080 8011 01 8733" + replyObj + "a3 8232 " + version + replyEnd, stripped, "1;A;B"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := DecodeSessionReply(unhex(t, tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if r.Session != 0x3B3 || !bytes.Equal(r.Version, unhex(t, tt.version)) || r.Device != tt.device || r.Return.Failed() {
				t.Errorf("%+v, version %x", r, r.Version)
			}
		})
	}
}

func TestDecodeSessionReplyRefused(t *testing.T) {
	r, err := DecodeSessionReply(unhex(t, "d180b3a08086b9ff89"))
	if err != nil || r.Return != 0xA2019A00019CFF89 || r.Session != 0 || r.Version != nil {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestDecodeSessionReplyErrors(t *testing.T) {
	start := replyIDs + replyObj
	tests := []struct {
		name, in string
		want     error
	}{
		{"empty", "", ErrMalformed},
		{"no id", "00 00 " + replyObj + replyEnd, ErrMalformed},
		{"id 0", "00 01 00 " + replyObj + "a3 8232 0004 05" + replyEnd, ErrMalformed},
		{"more ids than octets", "00 ff 01 01", ErrMalformed},
		{"no object", replyIDs + "00000000", ErrMalformed},
		{"no version", start + replyEnd, ErrMalformed},
		{"version in an inner object only", start + "a1 000000d3 817f 00 00 a3 8232 0002 01 a2" + replyEnd, ErrMalformed},
		{"unknown element", start + "ab" + replyEnd, ErrUnsupported},
		{"packed structure", start + "a3 01 0017 02000001 00" + replyEnd, ErrUnsupported},
		{"packed structure, other ids", start + "a3 01 0017 90000001 00" + replyEnd, ErrUnsupported},
		{"objects nested deeply", start + strings.Repeat("a1 000000d3 817f 00 00", maxDepth), ErrLimit},
		{"structures nested deeply", start + "a3 01" + strings.Repeat("0017 00000001 01", maxDepth), ErrLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if r, err := DecodeSessionReply(unhex(t, tt.in)); !errors.Is(err, tt.want) {
				t.Errorf("%+v, %v; want %v", r, err, tt.want)
			}
		})
	}
	whole := unhex(t, start+"a3 8232 "+version+"a2")
	for n := range whole {
		if r, err := DecodeSessionReply(whole[:n]); !errors.Is(err, ErrMalformed) {
			t.Errorf("first %d octets: %+v, %v", n, r, err)
		}
	}
}

func TestSessionReplyKeepsNoInput(t *testing.T) {
	in := unhex(t, replyIDs+replyObj+"a3 8232 "+version+replyEnd)
	r, err := DecodeSessionReply(in)
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(r.Version)
	clear(in)
	if !bytes.Equal(r.Version, want) || r.Device != "1;A;B" {
		t.Error("the reply shares memory with the input")
	}
}

func FuzzIntegers(f *testing.F) {
	corpus := loadCorpus(f)
	for _, kind := range []string{"u32", "u64", "i32", "i64"} {
		for _, c := range corpus[kind][:20] {
			f.Add(unhex(f, c.Input))
		}
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		u32, u64, i32, i64 := cursor{b: in}, cursor{b: in}, cursor{b: in}, cursor{b: in}
		a, b := u32.vu32(), u64.vu64()
		x, y := i32.vi32(), i64.vi64()
		if u32.err == nil && (uint64(a) != b || u32.off != u64.off) {
			t.Errorf("%x: 32 bits %d, 64 bits %d", in, a, b)
		}
		if i32.err == nil && (int64(x) != y || i32.off != i64.off) {
			t.Errorf("%x: 32 bits %d, 64 bits %d", in, x, y)
		}
		if u32.err == nil {
			back := cursor{b: appendVLQ(nil, a)}
			if v := back.vu32(); v != a || back.off > u32.off {
				t.Errorf("%d written as %x", a, back.b)
			}
		}
		for _, c := range []cursor{u32, u64, i32, i64} {
			if c.off > min(9, len(in)) {
				t.Errorf("%x: %d octets read", in, c.off)
			}
		}
	})
}

func FuzzReader(f *testing.F) {
	for _, c := range loadCorpus(f)["reassemble"] {
		if c.Expected.Status == "accept" {
			f.Add(unhex(f, c.Input))
		}
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		const limit = 1000
		whole, single := NewReader(bytes.NewReader(in), limit), NewReader(iotest.OneByteReader(bytes.NewReader(in)), limit)
		pass := len(in)%2 == 0
		if pass {
			whole.SetLimit(limit, func() {})
			single.SetLimit(limit, func() {})
		}
		total := 0
		for {
			a, errA := whole.Next()
			b, errB := single.Next()
			if (errA == nil) != (errB == nil) || errA == nil && (a.Version != b.Version || a.Cut != b.Cut || !bytes.Equal(a.Data, b.Data)) {
				t.Fatalf("read at once: %v, %v; octet by octet: %v, %v", a, errA, b, errB)
			}
			if errA != nil {
				return
			}
			if len(a.Data) == 0 || len(a.Data) > limit || a.Cut && (!pass || len(a.Data) > keptOfCut) {
				t.Fatalf("message of %d octets", len(a.Data))
			}
			if total += len(a.Data); total > len(in) {
				t.Fatal("more data than input")
			}
		}
	})
}

func FuzzDecodeResponse(f *testing.F) {
	f.Add(InitSSL(1))
	f.Add(unhex(f, "32 0000 05b3 0000 0000 00 00 00000000"))
	f.Add(unhex(f, "33 000003e8 000000000000"))
	f.Fuzz(func(t *testing.T, in []byte) {
		r, err := DecodeResponse(in)
		if err != nil || r.Notification {
			return
		}
		if len(r.Payload) != len(in)-responseHeaderSize || binary.BigEndian.Uint16(in[7:]) != r.Sequence {
			t.Errorf("%x: %+v", in, r)
		}
		if v, err := DecodeReturnValue(r.Payload); err == nil && v.Failed() != (v.Code() < 0 || uint64(v) >= 1<<63) {
			t.Errorf("%s", v)
		}
	})
}

func FuzzDecodeReturnValue(f *testing.F) {
	f.Add(unhex(f, "d180b3a08086b9ff89"))
	f.Add([]byte{0})
	f.Fuzz(func(t *testing.T, in []byte) {
		c := cursor{b: in}
		want := c.vu64()
		if got, err := DecodeReturnValue(in); uint64(got) != want || (err == nil) != (c.err == nil) {
			t.Errorf("%x: %s, %v", in, got, err)
		}
	})
}

func FuzzDecodeEvent(f *testing.F) {
	f.Add(make([]byte, 16))
	f.Add(append(make([]byte, 16), "LOGOUT"...))
	f.Add(unhex(f, strings.Repeat("00", 16)+"00000017 00000001 00009d71 0000 0009 fffffffffffffffe"))
	f.Fuzz(func(t *testing.T, in []byte) {
		e, err := DecodeEvent(in)
		if err != nil && e != (Event{}) || len(e.Text) > len(in) || e.Return < 0 && !e.Fatal {
			t.Errorf("%x: %+v, %v", in, e, err)
		}
	})
}

func FuzzValue(f *testing.F) {
	for _, c := range loadCorpus(f)["pvalue"][:100] {
		f.Add(unhex(f, c.Input))
	}
	for _, s := range []string{"1002 03 010203", "1014 02 00 01 aa 00 00", "4015 01 01 41 05 00 00"} {
		f.Add(unhex(f, s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		c := cursor{b: in}
		s, _ := c.value()
		if c.off > len(in) || len(s.raw) > c.off {
			t.Errorf("%x: %+v at %d", in, s, c.off)
		}
	})
}

func FuzzDecodeSessionReply(f *testing.F) {
	for _, c := range loadCorpus(f)["createobj"] {
		if c.Expected.Status == "accept" {
			f.Add(unhex(f, c.Input))
		}
	}
	f.Add(unhex(f, replyIDs+replyObj+"a3 8232 "+version+replyEnd))
	f.Fuzz(func(t *testing.T, in []byte) {
		r, err := DecodeSessionReply(in)
		if err != nil || r.Return.Failed() {
			if r.Version != nil || r.Session != 0 {
				t.Errorf("%x: %+v, %v", in, r, err)
			}
			return
		}
		if r.Session == 0 || len(r.Version)+len(r.Device) > len(in) {
			t.Errorf("%x: %+v", in, r)
		}
		// The version is a complete value, and naming no device is stable.
		again := append(unhex(t, "00 01 01 a1 00000001 00 00 00 a3 8232"), r.Version...)
		s, err := DecodeSessionReply(append(again, elemObjectEnd))
		if err != nil || !bytes.Equal(s.Version, r.Version) || s.Device != "" {
			t.Errorf("version %x read back as %x, %q, %v", r.Version, s.Version, s.Device, err)
		}
	})
}
