// SPDX-License-Identifier: MIT

package client

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/wire"
)

func randomItems(r *rand.Rand, n int) []model.Item {
	types := []model.ItemType{model.TypeBit, model.TypeByte, model.TypeChar, model.TypeWord, model.TypeInt, model.TypeDWord, model.TypeDInt, model.TypeReal, model.TypeTimer}
	items := make([]model.Item, n)
	for i := range items {
		it := model.Item{Area: model.AreaDB, DBNumber: 1, Start: r.IntN(1000), Type: types[r.IntN(len(types))], Count: 1 + r.IntN(4)}
		switch {
		case it.Type == model.TypeBit:
			it.Count, it.Bit = 1, r.IntN(8)
		case it.Type == model.TypeTimer:
			it.Area, it.DBNumber = model.AreaTimer, 0
		case r.IntN(8) == 0:
			it.Count = 1 + r.IntN(700)
		}
		items[i] = it
	}
	return items
}

// Whatever the items and the PDU size: every element is in exactly one part,
// every request and its answer fit the PDU and the item limit, and the parts of
// writes keep their order.
func TestItemPlans(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 400 {
		pdu := []int{112, 240, 241, 480, 960, 65535}[r.IntN(6)]
		items := randomItems(r, r.IntN(60))
		writes := make([]ItemWrite, len(items))
		for i, it := range items {
			writes[i] = ItemWrite{it, make([]byte, it.Size())}
		}
		for name, plan := range map[string][][]itemPart{"read": planItemReads(items, pdu), "write": planItemWrites(writes, pdu)} {
			seen := make([][]bool, len(items))
			for i, it := range items {
				seen[i] = make([]bool, it.Count)
			}
			prev := itemPart{}
			for _, g := range plan {
				if len(g) == 0 || len(g) > maxItemsPerRequest {
					t.Fatalf("%s: %d items in a request", name, len(g))
				}
				var specs []wire.S7AnyItem
				var values []wire.WriteVarTypedItem
				answer := wire.AckDataHeaderSize + 2
				for _, p := range g {
					if name == "write" && (p.item < prev.item || p.item == prev.item && p.first < prev.first) {
						t.Fatalf("write part %+v after %+v", p, prev)
					}
					prev = p
					s := wireItem(items[p.item], p.first, p.count)
					specs = append(specs, s)
					values = append(values, wire.WriteVarTypedItem{Item: s, Value: make([]byte, s.Size())})
					answer += 4 + s.Size() + s.Size()%2
					for e := p.first; e < p.first+p.count; e++ {
						if seen[p.item][e] {
							t.Fatalf("%s: element %d of item %d twice", name, e, p.item)
						}
						seen[p.item][e] = true
					}
				}
				req, err := wire.EncodeReadVarTypedRequest(1, specs)
				if name == "write" {
					req, err = wire.EncodeWriteVarTypedRequest(1, values)
					answer = 0
				}
				if err != nil || len(req) > pdu || answer > pdu {
					t.Fatalf("%s, PDU %d: request %d, answer %d, %v", name, pdu, len(req), answer, err)
				}
			}
			for i := range seen {
				for e, ok := range seen[i] {
					if !ok {
						t.Fatalf("%s: element %d of item %d in no request", name, e, i)
					}
				}
			}
		}
	}
}

// A read fills the room that a large item leaves in an earlier request.
func TestItemReadsFillEarlierRequests(t *testing.T) {
	w := func(count int) model.Item {
		return model.Item{Area: model.AreaDB, DBNumber: 1, Type: model.TypeWord, Count: count}
	}
	if n := len(planItemReads([]model.Item{w(60), w(60), w(40), w(40)}, 240)); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
	if n := len(planItemWrites([]ItemWrite{{w(60), nil}, {w(60), nil}, {w(40), nil}, {w(40), nil}}, 240)); n != 3 {
		t.Errorf("%d write requests, want 3, in order", n)
	}
}

func bytesItems(n int) []model.Item {
	items := make([]model.Item, n)
	for i := range items {
		items[i] = model.Item{Area: model.AreaDB, DBNumber: 1, Start: i, Type: model.TypeByte, Count: 1}
	}
	return items
}

func answerItems(t *testing.T, code func(i int) byte, data func(s wire.VarSpec) wire.ReadVarResult) func(uint16, []wire.VarSpec) []byte {
	return func(ref uint16, specs []wire.VarSpec) []byte {
		res := make([]wire.ReadVarResult, len(specs))
		for i, s := range specs {
			if c := code(i); c != wire.RetCodeSuccess {
				res[i] = wire.ReadVarResult{ReturnCode: c}
				continue
			}
			res[i] = data(s)
		}
		b, err := wire.EncodeReadVarResponse(ref, res)
		if err != nil {
			t.Error(err)
		}
		return b
	}
}

func oneByte(wire.VarSpec) wire.ReadVarResult {
	return wire.ReadVarResult{ReturnCode: wire.RetCodeSuccess, TransportSize: wire.DataTransportSizeByte, RawLength: 8, Data: []byte{7}}
}

func allOK(int) byte { return wire.RetCodeSuccess }

// 45 items are three requests. The second goes wrong; the third is sent only
// when the session goes on.
func TestReadItemsWhenARequestFails(t *testing.T) {
	good := answerItems(t, allOK, oneByte)
	for _, c := range []struct {
		name     string
		second   func(ref uint16, specs []wire.VarSpec) []byte
		status   ReadStatus
		thirdOK  bool
		requests int
	}{
		{"refused as a whole", func(ref uint16, _ []wire.VarSpec) []byte {
			b, _ := wire.EncodeAckData(ref, 0x85, 0x00, nil, nil)
			return b
		}, ReadStatusRejected, true, 3},
		{"an item missing", func(ref uint16, s []wire.VarSpec) []byte { return good(ref, s[1:]) }, ReadStatusProtocolErr, true, 3},
		{"does not parse", func(ref uint16, _ []wire.VarSpec) []byte {
			b, _ := wire.EncodeAckData(ref, 0, 0, []byte{wire.FuncReadVar, 20}, nil)
			return b
		}, ReadStatusProtocolErr, true, 3},
		{"connection ends", func(uint16, []wire.VarSpec) []byte { return nil }, ReadStatusTransportErr, false, 2},
	} {
		n := 0
		m := &multiPeer{read: func(ref uint16, s []wire.VarSpec) []byte {
			if n++; n == 2 {
				return c.second(ref, s)
			}
			return good(ref, s)
		}}
		res, err := multiClient(t, m).ReadItems(context.Background(), bytesItems(45))
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range res {
			switch {
			case i < 20 || i >= 40 && c.thirdOK:
				if !r.OK() || !bytes.Equal(r.Data, []byte{7}) {
					t.Errorf("%s: item %d: %+v", c.name, i, r)
				}
			case r.Status != c.status || r.Err() == nil || r.RequestedLength != 1:
				t.Errorf("%s: item %d: %+v, want %s", c.name, i, r, c.status)
			}
		}
		if got := m.requests(); len(got) != c.requests {
			t.Errorf("%s: requests %v, want %d", c.name, got, c.requests)
		}
	}
}

// An answer item that is not of its item fails that item alone.
func TestReadItemsAnswerOfAnotherShape(t *testing.T) {
	items := []model.Item{
		{Area: model.AreaMerkers, Type: model.TypeBit, Count: 1},
		{Area: model.AreaMerkers, Type: model.TypeReal, Count: 1},
		{Area: model.AreaMerkers, Type: model.TypeByte, Count: 1},
	}
	m := &multiPeer{read: answerItems(t, allOK, oneByte)} // no BIT data, and one byte for a REAL
	res, err := multiClient(t, m).ReadItems(context.Background(), items)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []ReadStatus{ReadStatusProtocolErr, ReadStatusProtocolErr, ReadStatusSuccess} {
		if res[i].Status != want || want != ReadStatusSuccess && (len(res[i].Data) != 0 || !errors.Is(res[i].Err(), ErrProtocolFailure)) {
			t.Errorf("item %d: %+v, want %s", i, res[i], want)
		}
	}
}

// 45 writes are three requests. What is known of each item after the second
// goes wrong, and that nothing is sent after an answer that says nothing.
func TestWriteItemsWhenARequestFails(t *testing.T) {
	codes := func(ref uint16, n int) []byte {
		b, err := wire.EncodeWriteVarResponse(ref, bytes.Repeat([]byte{wire.RetCodeSuccess}, n))
		if err != nil {
			t.Error(err)
		}
		return b
	}
	for _, c := range []struct {
		name          string
		second        func(ref uint16, n int) []byte
		status, third WriteStatus
		requests      int
	}{
		{"refused as a whole", func(ref uint16, _ int) []byte {
			b, _ := wire.EncodeAckData(ref, 0x81, 0x04, nil, nil)
			return b
		}, WriteStatusRefused, WriteStatusWritten, 3},
		{"a code missing", func(ref uint16, n int) []byte { return codes(ref, n-1) }, WriteStatusUnknown, WriteStatusNotSent, 2},
		{"does not parse", func(ref uint16, _ int) []byte {
			b, _ := wire.EncodeAckData(ref, 0, 0, []byte{wire.FuncWriteVar, 20}, nil)
			return b
		}, WriteStatusUnknown, WriteStatusNotSent, 2},
		{"another reference", func(ref uint16, n int) []byte { return codes(ref+1, n) }, WriteStatusUnknown, WriteStatusNotSent, 2},
		{"connection ends", func(uint16, int) []byte { return nil }, WriteStatusUnknown, WriteStatusNotSent, 2},
	} {
		n := 0
		m := &multiPeer{write: func(ref uint16, items int) []byte {
			if n++; n == 2 {
				return c.second(ref, items)
			}
			return codes(ref, items)
		}}
		var items []ItemWrite
		for _, it := range bytesItems(45) {
			items = append(items, ItemWrite{it, []byte{1}})
		}
		res, err := multiClient(t, m).WriteItems(context.Background(), items)
		if (err != nil) != (c.status == WriteStatusUnknown) {
			t.Errorf("%s: call error %v", c.name, err)
		}
		for i, r := range res {
			want := WriteStatusWritten
			if i >= 40 {
				want = c.third
			} else if i >= 20 {
				want = c.status
			}
			if r.Status != want || (r.Err == nil) != (want == WriteStatusWritten) || (r.Confirmed == 1) != (want == WriteStatusWritten) ||
				errors.Is(r.Err, ErrOutcomeUnknown) != (want == WriteStatusUnknown) || errors.Is(r.Err, ErrNotSent) != (want == WriteStatusNotSent) {
				t.Errorf("%s: item %d: %+v, want %s", c.name, i, r, want)
			}
		}
		if got := m.requests(); len(got) != c.requests {
			t.Errorf("%s: requests %v, want %d", c.name, got, c.requests)
		}
	}
}

// An item in several requests: its second part is refused. What the PLC
// confirmed is counted, its third part is not sent, and the next item is.
func TestWriteItemsPartlyWritten(t *testing.T) {
	n := 0
	m := &multiPeer{write: func(ref uint16, items int) []byte {
		codes := bytes.Repeat([]byte{wire.RetCodeSuccess}, items)
		if n++; n == 2 {
			codes[0] = wire.RetCodeAddressFault
		}
		b, _ := wire.EncodeWriteVarResponse(ref, codes)
		return b
	}}
	big := model.Item{Area: model.AreaDB, DBNumber: 1, Type: model.TypeReal, Count: 400} // 1600 bytes at PDU 480
	res, err := multiClient(t, m).WriteItems(context.Background(), []ItemWrite{
		{big, make([]byte, big.Size())},
		{model.Item{Area: model.AreaMerkers, Type: model.TypeBit, Count: 1}, []byte{1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	first := (480 - wire.WriteVarRequestOverhead) / 4 * 4
	if r := res[0]; r.Status != WriteStatusRefused || r.Confirmed != first || r.ReturnCode != wire.RetCodeAddressFault {
		t.Errorf("large item: %+v, want refused after %d bytes", r, first)
	}
	if res[1].Status != WriteStatusWritten {
		t.Errorf("next item: %+v", res[1])
	}
	if got := m.requests(); len(got) != 3 || got[2] != 1 {
		t.Errorf("requests %v: a part went out after the refusal", got)
	}
}

// An item read in several requests fails as a whole with its first failure,
// and the item that shares a request with it is read.
func TestReadItemsPartOfAnItemRefused(t *testing.T) {
	n := 0
	m := &multiPeer{read: func(ref uint16, specs []wire.VarSpec) []byte {
		n++
		return answerItems(t, func(i int) byte {
			if n < 3 && i == 0 { // the first two of three parts
				return []byte{wire.RetCodeAddressFault, wire.RetCodeAccessFault}[n-1]
			}
			return wire.RetCodeSuccess
		}, func(s wire.VarSpec) wire.ReadVarResult {
			size := int(s.Count) * wire.TransportElementSize(s.TransportSize)
			return wire.ReadVarResult{ReturnCode: wire.RetCodeSuccess, TransportSize: wire.DataTransportSizeByte, RawLength: uint16(size * 8), Data: make([]byte, size)}
		})(ref, specs)
	}}
	res, err := multiClient(t, m).ReadItems(context.Background(), []model.Item{
		{Area: model.AreaDB, DBNumber: 1, Type: model.TypeWord, Count: 600},
		{Area: model.AreaDB, DBNumber: 1, Type: model.TypeByte, Count: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := res[0]; r.Status != ReadStatusRejected || r.ReturnCode != wire.RetCodeAddressFault || r.RequestedLength != 1200 || len(r.Data) != 0 {
		t.Errorf("large item: %+v, want the first refusal and no data", r)
	}
	if !res[1].OK() {
		t.Errorf("small item: %+v", res[1])
	}
}
