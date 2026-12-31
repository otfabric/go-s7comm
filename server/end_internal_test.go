// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"context"
	"testing"

	"github.com/otfabric/go-s7comm/wire"
)

// endsAfter is the context of a connection that ends when somebody has looked at it so many
// times: so a test has the end at every place where the server looks.
type endsAfter struct {
	context.Context
	looks int
}

func (c *endsAfter) Err() error {
	if c.looks == 0 {
		return context.Canceled
	}
	c.looks--
	return nil
}

// countingJob writes 1, 2, 3 and so on, one byte in each item, to the start of DB3. The item at
// position 3 is for DB2, which is read-only.
func countingJob(items int) []byte {
	param, data := []byte{wire.FuncWriteVar, byte(items)}, []byte(nil)
	for i := range items {
		item := any12(wire.TransportSizeByte, 1, 3, wire.AreaDB, uint32(8*i))
		if i == 3 {
			item = any12(wire.TransportSizeByte, 1, 2, wire.AreaDB, 0)
		}
		param = append(param, item...)
		data = append(data, 0, 4, 0, 8, byte(i+1))
		if i < items-1 {
			data = append(data, 0)
		}
	}
	return job(7, param, data)
}

// Close or Disconnect in the middle of a Write Var job: the job is applied as a whole or not
// at all, also with items that are refused, and the codes say which.
func TestEndDuringWriteJob(t *testing.T) {
	const items = 20
	for _, faults := range []bool{false, true} {
		whole := 0
		for looks := range 2*items + 5 {
			s := testSession(t, 480)
			if faults {
				s.srv.SetFaults(func(FaultRequest) Fault { return Fault{Kind: FaultRefuse, Code: 0x05, Items: []int{1, 12}} })
			}
			s.ctx = &endsAfter{context.Background(), looks}
			_, codes := answer(t, s, countingJob(items))
			got, err := s.srv.Read(AreaDB, 3, 0, items)
			if err != nil {
				t.Fatal(err)
			}
			applied := got[0] != 0
			if applied {
				whole++
			}
			want, wantCodes := make([]byte, items), bytes.Repeat([]byte{wire.RetCodeHWFault}, items)
			for i := range items {
				if applied {
					want[i], wantCodes[i] = byte(i+1), wire.RetCodeSuccess
				}
			}
			want[3], wantCodes[3] = 0, wire.RetCodeAccessFault
			if faults && looks > 0 { // the first look is before the function is asked
				want[1], want[12], wantCodes[1], wantCodes[12] = 0, 0, 0x05, 0x05
			}
			if !bytes.Equal(got, want) || !bytes.Equal(codes, wantCodes) {
				t.Errorf("faults %v, the end after %d looks: % x with the codes % x", faults, looks, got, codes)
			}
		}
		if whole == 0 || whole == 2*items+5 {
			t.Errorf("faults %v: applied %d times", faults, whole)
		}
	}
}

// With OnWrite each item is a step of its own. One that OnWrite allowed is not applied when
// the connection ended before it was, and neither is any item after it.
func TestEndDuringItemsWithOnWrite(t *testing.T) {
	const looksOfAnItem = 3 // before OnWrite, after it, and before the item is applied
	for looks := range 4*looksOfAnItem + 1 {
		s := testSession(t, 480)
		s.srv.cfg.OnWrite = func(context.Context, Item, []byte) byte { return wire.RetCodeSuccess }
		s.ctx = &endsAfter{context.Background(), looks}
		_, codes := answer(t, s, countingJob(3))
		got, err := s.srv.Read(AreaDB, 3, 0, 3)
		if err != nil {
			t.Fatal(err)
		}
		want, wantCodes := make([]byte, 3), bytes.Repeat([]byte{wire.RetCodeHWFault}, 3)
		for i := range min(looks/looksOfAnItem, 3) {
			want[i], wantCodes[i] = byte(i+1), wire.RetCodeSuccess
		}
		if !bytes.Equal(got, want) || !bytes.Equal(codes, wantCodes) {
			t.Errorf("the end after %d looks: % x with the codes % x", looks, got, codes)
		}
	}
}
