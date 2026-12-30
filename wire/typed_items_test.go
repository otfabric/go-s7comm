// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"errors"
	"math"
	"testing"
)

// Every Read Var and Write Var job of the recordings whose items are S7ANY is
// built again from its decoded fields, byte for byte (the reserved octet of a
// write item aside, which clients set to 0x00 or 0xFF). Counted by transport
// size, so that the types without a recording are known.
func TestCapturesTypedItemsEncodeAsRecorded(t *testing.T) {
	reads, writes := map[byte]int{}, map[byte]int{}
	for _, f := range captureFiles(t) {
		for _, conv := range readCapture(t, f) {
		pdus:
			for _, p := range conv.PDUs {
				if !p.FromClient {
					continue
				}
				h, _, err := ParseS7Header(p.Data)
				if err != nil || !h.ROSCTR.IsJob() {
					continue
				}
				_, param, data := splitPDU(t, p.Data)
				if len(param) == 0 || param[0] != FuncReadVar && param[0] != FuncWriteVar {
					continue
				}
				var specs []VarSpec
				var values []WriteVarData
				if param[0] == FuncReadVar {
					specs, err = ParseReadVarRequest(param)
				} else {
					specs, values, err = ParseWriteVarRequest(param, data)
				}
				if err != nil {
					t.Fatalf("%s frame %d: %v", f, p.Frame, err)
				}
				items := make([]S7AnyItem, len(specs))
				for i, s := range specs {
					if s.Syntax != SyntaxIDS7Any {
						continue pdus
					}
					items[i] = S7AnyItem{Area: s.Area, TransportSize: s.TransportSize, DBNumber: int(s.DBNumber), Start: int(s.StartBit >> 3), Bit: int(s.StartBit & 7), Count: int(s.Count)}
					if IsElementArea(s.Area) {
						items[i].Start, items[i].Bit = int(s.StartBit), 0
					}
				}
				var got []byte
				if param[0] == FuncReadVar {
					got, err = EncodeReadVarTypedRequest(h.PDURef, items)
				} else {
					w := make([]WriteVarTypedItem, len(items))
					off := S7HeaderSize + len(param)
					for i := range items {
						w[i] = WriteVarTypedItem{items[i], values[i].Data}
					}
					got, err = EncodeWriteVarTypedRequest(h.PDURef, w)
					for i := range items { // the reserved octets as recorded
						if err == nil {
							got[off] = values[i].ReturnCode
							off += 4 + len(values[i].Data) + len(values[i].Data)%2
						}
					}
				}
				if err != nil || !bytes.Equal(got, p.Data) {
					t.Fatalf("%s frame %d:\n got % x, %v\nwant % x", f, p.Frame, got, err, p.Data)
				}
				count := reads
				if param[0] == FuncWriteVar {
					count = writes
				}
				for _, it := range items {
					count[it.TransportSize]++
				}
			}
		}
	}
	for _, ts := range []byte{TransportSizeBit, TransportSizeByte, TransportSizeWord, TransportSizeDWord, TransportSizeReal, AreaTimer, AreaCounter} {
		if reads[ts] == 0 {
			t.Errorf("no recorded read of transport size 0x%02X", ts)
		}
	}
	for _, ts := range []byte{TransportSizeBit, TransportSizeByte, TransportSizeWord, TransportSizeReal, AreaTimer, AreaCounter} {
		if writes[ts] == 0 {
			t.Errorf("no recorded write of transport size 0x%02X", ts)
		}
	}
	t.Logf("reads %v, writes %v", reads, writes)
}

func TestTypedItemsRefused(t *testing.T) {
	ok := S7AnyItem{Area: AreaDB, TransportSize: TransportSizeReal, DBNumber: 1, Start: 4, Count: 2}
	if _, err := EncodeS7AnyItem(ok); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*S7AnyItem){
		"unknown transport size": func(i *S7AnyItem) { i.TransportSize = 0x09 },
		"DB number below 0":      func(i *S7AnyItem) { i.DBNumber = -1 },
		"DB number above 65535":  func(i *S7AnyItem) { i.DBNumber = math.MaxUint16 + 1 },
		"start below 0":          func(i *S7AnyItem) { i.Start = -1 },
		"start too large":        func(i *S7AnyItem) { i.Start = MaxS7AnyByteOffset + 1 },
		"count 0":                func(i *S7AnyItem) { i.Count = 0 },
		"count above 65535":      func(i *S7AnyItem) { i.Count = math.MaxUint16 + 1 },
		"end past the last byte": func(i *S7AnyItem) { i.Start = MaxS7AnyByteOffset - 6 },
		"timer type in a DB":     func(i *S7AnyItem) { i.TransportSize = AreaTimer },
		"byte type on timers":    func(i *S7AnyItem) { i.Area, i.TransportSize = AreaTimer, TransportSizeByte },
		"counter type on timers": func(i *S7AnyItem) { i.Area, i.TransportSize = AreaTimer, AreaCounter },
		"last timer":             func(i *S7AnyItem) { i.Area, i.TransportSize, i.Start = AreaTimer, AreaTimer, MaxS7AnyByteOffset },
		"two bits":               func(i *S7AnyItem) { i.TransportSize = TransportSizeBit },
		"bit 8":                  func(i *S7AnyItem) { i.TransportSize, i.Count, i.Bit = TransportSizeBit, 1, 8 },
		"bit below 0":            func(i *S7AnyItem) { i.TransportSize, i.Count, i.Bit = TransportSizeBit, 1, -1 },
		"bit of a REAL":          func(i *S7AnyItem) { i.Bit = 1 },
	} {
		it := ok
		change(&it)
		if b, err := EncodeS7AnyItem(it); !errors.Is(err, ErrOutOfRange) || b != nil {
			t.Errorf("%s: % x, %v", name, b, err)
		}
		if _, err := EncodeReadVarTypedRequest(1, []S7AnyItem{ok, it}); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("%s in a read: %v", name, err)
		}
	}
	bit := S7AnyItem{Area: AreaMerkers, TransportSize: TransportSizeBit, Count: 1}
	big := S7AnyItem{Area: AreaDB, TransportSize: TransportSizeByte, DBNumber: 1, Count: MaxWriteVarBytes + 1}
	for name, items := range map[string][]WriteVarTypedItem{
		"none":        nil,
		"256 items":   make([]WriteVarTypedItem, MaxReadVarItems+1),
		"short value": {{ok, make([]byte, 7)}},
		"long value":  {{ok, make([]byte, 9)}},
		"bit value 2": {{bit, []byte{2}}},
		"too large":   {{big, make([]byte, MaxWriteVarBytes+1)}},
	} {
		if _, err := EncodeWriteVarTypedRequest(1, items); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := EncodeReadVarTypedRequest(1, nil); !errors.Is(err, ErrOutOfRange) {
		t.Errorf("no items: %v", err)
	}
}

// A typed write is what the server codec reads back: same address, same data.
func FuzzEncodeTypedItem(f *testing.F) {
	f.Add(byte(AreaDB), byte(TransportSizeDInt), 1, 100, 0, 3)
	f.Add(byte(AreaMerkers), byte(TransportSizeBit), 0, 7, 5, 1)
	f.Add(byte(AreaTimer), byte(AreaTimer), 0, 7, 0, 2)
	f.Add(byte(AreaDB), byte(TransportSizeByte), 65535, MaxS7AnyByteOffset, 0, 1)
	f.Fuzz(func(t *testing.T, area, ts byte, db, start, bit, count int) {
		it := S7AnyItem{Area: area, TransportSize: ts, DBNumber: db, Start: start, Bit: bit, Count: count}
		if _, err := EncodeS7AnyItem(it); err != nil {
			if !errors.Is(err, ErrOutOfRange) {
				t.Fatal(err)
			}
			return
		}
		value := make([]byte, it.Size())
		for i := range value {
			value[i] = byte(i) & 1
		}
		req, err := EncodeWriteVarTypedRequest(1, []WriteVarTypedItem{{it, value}})
		if err != nil {
			if !errors.Is(err, ErrOutOfRange) {
				t.Fatal(err)
			}
			return // larger than one PDU can hold
		}
		h, rest, err := ParseS7Header(req)
		if err != nil {
			t.Fatal(err)
		}
		specs, data, err := ParseWriteVarRequest(rest[:h.ParamLength], rest[h.ParamLength:])
		if err != nil || len(specs) != 1 || !bytes.Equal(data[0].Data, value) {
			t.Fatalf("%+v: % x: %+v, %v", it, req, data, err)
		}
		wantStart := uint32(start)<<3 | uint32(bit)
		if IsElementArea(area) {
			wantStart = uint32(start)
		}
		if s := specs[0]; s.Area != area || s.TransportSize != ts || int(s.DBNumber) != db || int(s.Count) != count || s.StartBit != wantStart {
			t.Fatalf("%+v decodes as %+v", it, s)
		}
	})
}

// Every odd value but the last is padded, and the length counts it without.
func TestTypedWritePadding(t *testing.T) {
	b := S7AnyItem{Area: AreaMerkers, TransportSize: TransportSizeByte, Count: 1}
	c := S7AnyItem{Area: AreaMerkers, TransportSize: TransportSizeChar, Count: 3}
	req, err := EncodeWriteVarTypedRequest(1, []WriteVarTypedItem{{b, []byte{0xAA}}, {c, []byte("xyz")}})
	want := []byte{0xFF, 0x04, 0, 8, 0xAA, 0, 0xFF, 0x09, 0, 3, 'x', 'y', 'z'}
	if err != nil || !bytes.Equal(req[S7HeaderSize+2+24:], want) {
		t.Fatalf("% x, %v, want data % x", req, err, want)
	}
}
