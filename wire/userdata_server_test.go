// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

// The record of a real block, built from its decoded fields. The recorded
// records that a caller cannot rebuild are those of SDBs: they pad their texts
// with spaces and have four bytes after the checksum.
func TestBlockInfoRecordAsRecorded(t *testing.T) {
	built, sdb := 0, 0
	seen := map[string]bool{}
	for _, f := range captureFiles(t) {
		for _, conv := range readCapture(t, f) {
			for _, p := range conv.PDUs {
				h, _, err := ParseS7Header(p.Data)
				if err != nil || p.FromClient || !h.ROSCTR.IsUserdata() {
					continue
				}
				_, param, data := splitPDU(t, p.Data)
				up, err := ParseUserdataParam(param)
				if err != nil || up.Group != UserdataGroupBlock || up.Subfunction != UserdataBlockInfo || up.ErrorCode != 0 {
					continue
				}
				rec, err := ParseUserdataData(data)
				if err != nil {
					t.Fatal(err)
				}
				if seen[string(rec)] {
					continue
				}
				seen[string(rec)] = true
				if rec[11] == subBlockSDB {
					sdb++
					continue
				}
				d, err := ParseBlockInfoResponse(rec)
				if err != nil {
					t.Fatal(err)
				}
				if y := d.CodeTime.Year(); y < 1994 || y > 2016 {
					t.Errorf("block changed in %d: % x", y, rec)
				}
				got, err := EncodeBlockInfoRecord(d)
				if err != nil || !bytes.Equal(got, rec) {
					t.Errorf("record %v\n got % x\nwant % x", err, got, rec)
				}
				built++
			}
		}
	}
	if built != 19 || sdb != 3 {
		t.Fatalf("%d records built, %d of SDBs, want 19 and 3", built, sdb)
	}
}

func TestBlockInfoRecordRefused(t *testing.T) {
	for name, d := range map[string]BlockInfoData{
		"number":        {Number: 1 << 16},
		"length":        {MC7Size: -1},
		"load memory":   {LoadMemory: -1},
		"author":        {Author: "123456789"},
		"version":       {Version: "16.0"},
		"minor version": {Version: "1"},
		"before 1984":   {CodeTime: time.Date(1983, 12, 31, 0, 0, 0, 0, time.UTC)},
		"after 2163":    {InterfaceTime: time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		if b, err := EncodeBlockInfoRecord(d); !errors.Is(err, ErrOutOfRange) || b != nil {
			t.Errorf("%s: % x, %v", name, b, err)
		}
	}
	for typ, want := range map[byte][3]byte{0x0A: {0x22, 0x00, 1}, 0x0B: {0x22, 0x00, 3}, 0x0D: {0x42, 0x30, 1}, 0x0F: {0x42, 0x30, 1}} {
		if b, err := EncodeBlockInfoRecord(BlockInfoData{SubBlockType: typ}); err != nil || [3]byte{b[4], b[5], b[8]} != want {
			t.Errorf("sub block type %02X: % x, %v", typ, b[:12], err)
		}
	}
}

func TestUserdataResponseTooLong(t *testing.T) {
	if _, err := EncodeUserdataResponse(1, UserdataParam{}, make([]byte, 1<<16)); !errors.Is(err, ErrOutOfRange) {
		t.Error(err)
	}
}

// The request decoders take what the encoders build, and nothing they would
// not build again.
func FuzzParseUserdataRequest(f *testing.F) {
	info, _ := EncodeBlockInfoRequest(1, BlockTypeDB, 300)
	for _, m := range [][]byte{EncodeSZLRequest(1, 0x11, 0), EncodeBlockListRequest(1, BlockTypeOB), info, EncodeUserdataFollowUp(1, 4, 1, 2)} {
		h, rest, _ := ParseS7Header(m)
		f.Add(rest[:h.ParamLength], rest[h.ParamLength:])
	}
	f.Fuzz(func(t *testing.T, param, data []byte) {
		r, err := ParseUserdataRequest(param)
		if err != nil {
			if !errors.Is(err, ErrMalformedRequest) {
				t.Fatal(err)
			}
			return
		}
		if r.FollowUp {
			return
		}
		var again []byte
		switch {
		case r.Group == UserdataGroupCPU && r.Subfunction == UserdataSZL:
			id, index, err := ParseSZLRequest(data)
			if err != nil {
				return
			}
			again = EncodeSZLRequest(1, id, index)
		case r.Group == UserdataGroupBlock && r.Subfunction == UserdataBlockList:
			typ, err := ParseBlockListRequest(data)
			if err != nil {
				return
			}
			again = EncodeBlockListRequest(1, typ)
		case r.Group == UserdataGroupBlock && r.Subfunction == UserdataBlockInfo:
			typ, num, fs, err := ParseBlockInfoRequest(data)
			if err != nil || !validBlockType(typ) {
				return
			}
			if again, err = EncodeBlockInfoRequest(1, typ, num); err != nil {
				t.Fatal(err)
			}
			again[len(again)-1] = fs
		default:
			return
		}
		h, rest, err := ParseS7Header(again)
		if err != nil {
			t.Fatal(err)
		}
		got := bytes.Clone(rest[h.ParamLength:])
		copy(got[1:2], data[1:2]) // the transport size is not looked at,
		if len(got) > 4 {
			got[4] = data[4] // nor the '0' before the block type
		}
		if r.Subfunction == UserdataSZL && r.Group == UserdataGroupCPU {
			got = rest[h.ParamLength:]
			got[1] = data[1]
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("% x decodes as % x", data, got)
		}
	})
}

func TestUserdataRequestsMalformed(t *testing.T) {
	ok := []byte{0x00, 0x01, 0x12, 0x04, 0x11, 0x44, 0x01, 0x00}
	if r, err := ParseUserdataRequest(ok); err != nil || r != (UserdataRequest{Group: 4, Subfunction: 1}) {
		t.Fatalf("%+v, %v", r, err)
	}
	for name, p := range map[string][]byte{
		"empty": nil, "cut": ok[:7], "one byte more": append(bytes.Clone(ok), 0),
		"a response":           {0x00, 0x01, 0x12, 0x08, 0x12, 0x84, 0x01, 1, 0, 0, 0, 0},
		"another method":       {0x00, 0x01, 0x12, 0x04, 0x12, 0x44, 0x01, 0},
		"not a user data head": {0x00, 0x02, 0x12, 0x04, 0x11, 0x44, 0x01, 0},
	} {
		if _, err := ParseUserdataRequest(p); !errors.Is(err, ErrMalformedRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, d := range map[string][]byte{
		"empty": nil, "return code": {0x0A, 9, 0, 4, 0, 0x11, 0, 0}, "length": {0xFF, 9, 0, 3, 0, 0x11, 0, 0}, "cut": {0xFF, 9, 0, 4, 0, 0x11, 0},
		"block address": {0xFF, 9, 0, 8, '0', 'A', '0', '0', 'x', '0', '1', 'A'},
	} {
		if _, _, _, err := ParseBlockInfoRequest(d); !errors.Is(err, ErrMalformedRequest) {
			t.Errorf("block info, %s: %v", name, err)
		}
		if _, _, err := ParseSZLRequest(d); !errors.Is(err, ErrMalformedRequest) {
			t.Errorf("SZL, %s: %v", name, err)
		}
		if _, err := ParseBlockListRequest(d); !errors.Is(err, ErrMalformedRequest) {
			t.Errorf("block list, %s: %v", name, err)
		}
	}
}

func TestUserdataResponseRoundTrip(t *testing.T) {
	for _, want := range []UserdataParam{
		{Group: 4, Subfunction: 1, Sequence: 2, UnitRef: 9, More: true},
		{Group: 3, Subfunction: 3},
		{Group: 4, Subfunction: 1, Sequence: 1, ErrorCode: 0xD402},
	} {
		msg, err := EncodeUserdataResponse(7, want, []byte{1, 2, 3})
		if err != nil {
			t.Fatal(err)
		}
		h, param, data := splitPDU(t, msg)
		got, err := ParseUserdataParam(param)
		if err != nil || h.PDURef != 7 || *got != want {
			t.Errorf("%+v, %v, want %+v", got, err, want)
		}
		payload, err := ParseUserdataData(data)
		if refused := want.ErrorCode != 0; refused != (err != nil) || !refused && !bytes.Equal(payload, []byte{1, 2, 3}) {
			t.Errorf("%+v: payload % x, %v", want, payload, err)
		}
	}
}
