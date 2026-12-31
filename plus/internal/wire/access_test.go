// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"errors"
	"testing"
)

// Two replies with a level, and one request, are published as recorded from CPUs.
// All three are of sessions of the kind with a session key, which this module does
// not open: none is of a session over TLS. They are in s7commplus-lean at commit
// 68dacdb: the CPU 1214C in fixtures/s7-1200-v4.2-sessionkey-session.json, frames 8
// and 9, and the CPU 1211C in Tests.lean. Where they come from is known by the
// word of that project only. s7commplus-python at commit f5431f5 has the same two in
// tests/test_get_var_substreamed_return_value.py. Its copy of the first is one
// octet shorter, which does not go with the length in the recorded frame.
func TestAccessLevelRecordings(t *testing.T) {
	request := unhex(t, "31 0000 0586 0000 0004 0000039b 34 0000039b 2004018e32000004e88969001200000000896a001300896b00040000 0001 01 00000000")
	if got := ReadAccessLevel(4, 0x39B, 1); !bytes.Equal(got, request) {
		t.Errorf("the request of the session with the CPU 1214C:\n got %x\nwant %x", got, request)
	}
	for _, tt := range []struct {
		cpu, payload string
		want         uint32
	}{
		{"CPU 1214C V4.2", "00000004010500000000", 1},
		{"CPU 1211C V4.5.2", "00000004030300000000", 3},
	} {
		if got, err := DecodeAccessLevel(unhex(t, tt.payload)); err != nil || got != tt.want {
			t.Errorf("%s: %d, %v; want %d", tt.cpu, got, err, tt.want)
		}
	}
	// What the CPU 1211C answered to a request for something else, in the same way.
	challenge := "00001002142624ca79f831c10315161da129e382509eaafbaa0300000000"
	if got, err := DecodeAccessLevel(unhex(t, challenge)); got != 0 || !errors.Is(err, ErrUnsupported) {
		t.Errorf("an array of octets: %d, %v", got, err)
	}
}

func TestDecodeAccessLevel(t *testing.T) {
	for _, tt := range []struct {
		name, in string
		want     uint32
		err      error
	}{
		{"0", "00 00 0004 00 05 00000000", 0, nil},
		{"no level that is known", "00 00 0004 8101 05 00000000", 129, nil},
		{"the largest", "00 00 0004 8fffffff7f 05 00000000", 0xFFFFFFFF, nil},
		{"a long integrity id", "00 00 0004 04 8fffffff7f 00000000", 4, nil},
		{"a positive return value and a level", "05 00 0004 01 05 00000000", 0, ErrUnsupported},
		{"a refusal and a level", "d180b3a08086b9ff89 00 0004 01 05 00000000", 0, ErrUnsupported},
		{"a refusal", "d180b3a08086b9ff89 05 00000000", 0, ErrUnsupported},
		{"another octet in front", "00 01 0004 01 05 00000000", 0, ErrUnsupported},
		{"no octet in front", "00 0004 01 05 00000000", 0, ErrUnsupported},
		{"flags", "00 00 8004 01 05 00000000", 0, ErrUnsupported},
		{"an array", "00 00 1004 01 01 05 00000000", 0, ErrUnsupported},
		{"a DInt", "00 00 0008 01 05 00000000", 0, ErrUnsupported},
		{"a USInt", "00 00 0002 01 05 00000000", 0, ErrUnsupported},
		{"no value", "00 00 0000 05 00000000", 0, ErrUnsupported},
		{"an empty blob", "00 00 0014 00 00 07 00000000", 0, ErrUnsupported},
		{"more than 32 bits", "00 00 0004 9fffffff7f 05 00000000", 0, ErrMalformed},
		{"another end", "00 00 0004 01 05 00000001", 0, ErrMalformed},
		{"too long", "00 00 0004 01 05 00000000 00", 0, ErrMalformed},
		{"without the four zeros, as the test server", "00 00 0004 01 05", 1, nil},
		{"three zeros", "00 00 0004 01 05 000000", 0, ErrMalformed},
		{"no integrity id", "00 00 0004 01", 0, ErrMalformed},
		{"cut off in the level", "00 00 0004 81", 0, ErrMalformed},
		{"no level", "00 00 0004", 0, ErrMalformed},
		{"only the return value", "00", 0, ErrMalformed},
		{"empty", "", 0, ErrMalformed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := DecodeAccessLevel(unhex(t, tt.in)); got != tt.want || !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
				t.Errorf("%d, %v; want %d, %v", got, err, tt.want, tt.err)
			}
		})
	}
}

func FuzzDecodeAccessLevel(f *testing.F) {
	for _, s := range []string{"00000004010500000000", "00000004030300000000", "00 00 0004 8fffffff7f 05 00000000", "d180b3a08086b9ff89 05 00000000"} {
		f.Add(unhex(f, s))
	}
	f.Add(unhex(f, "00000004 8030 3000000000")) // 48, longer than it has to be
	f.Add(unhex(f, "0000000401 05"))
	f.Add(unhex(f, "8000 000004 30 3000000000"))
	f.Fuzz(func(t *testing.T, in []byte) {
		level, err := DecodeAccessLevel(in)
		if err != nil {
			if level != 0 || !errors.Is(err, ErrMalformed) && !errors.Is(err, ErrUnsupported) {
				t.Errorf("%x: %d, %v", in, level, err)
			}
			return
		}
		// What is accepted has the one form. A number may be longer than it has to be.
		c := cursor{b: in}
		if c.vu64() != 0 || !bytes.Equal(c.bytes(3), []byte{0, 0, typeUDInt}) || c.vu32() != level || c.vu32() == 0 && c.err != nil || c.left() > 0 && !bytes.Equal(in[c.off:], make([]byte, 4)) {
			t.Errorf("%x: %d", in, level)
		}
	})
}
