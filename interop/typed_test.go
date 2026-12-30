//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"bytes"
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/model/codec"
)

// TestSnapInteropTypedItems writes and reads what the fixtures leave out: DINT
// writes, arrays larger than the PDU, more items than one request takes, and
// bits between other items. The bytes are read back with ReadDB, so that a
// server that took a wrong length would show.
func TestSnapInteropTypedItems(t *testing.T) {
	h := newHarness(t)
	if !h.managed {
		t.Skip("needs the servers started with the fixture large-write")
	}
	h.restartWithFixture(t, "large-write.compiled.json")
	for _, srv := range h.servers {
		t.Run(srv.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			c := newClient("127.0.0.1", srv.HostPort, 0, 2)
			if err := c.Connect(ctx); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			size := 0
			for size < 1500 { // the DB of the fixture, as far as it goes
				r, err := c.ReadDB(ctx, 1, size, 4)
				if err != nil || !r.OK() {
					break
				}
				size += 4
			}
			if size < 700 {
				t.Fatalf("DB1 has %d bytes, too few for this test", size)
			}
			r := rand.New(rand.NewPCG(7, 7))
			want := make([]byte, size)
			var writes []client.ItemWrite
			var items []model.Item
			add := func(it model.Item, data []byte) {
				writes = append(writes, client.ItemWrite{Item: it, Data: data})
				items = append(items, it)
				if it.Type == model.TypeBit {
					want[it.Start] |= data[0] << it.Bit
				} else {
					copy(want[it.Start:], data)
				}
			}
			at := func(typ model.ItemType, start, count int) model.Item {
				return model.Item{Area: model.AreaDB, DBNumber: 1, Start: start, Type: typ, Count: count}
			}
			add(at(model.TypeByte, 0, size), make([]byte, size)) // zeros first; items are written in order
			add(at(model.TypeDInt, 0, 1), codec.EncodeDInt(-123456789))
			for b := range 8 {
				it := at(model.TypeBit, 4, 1)
				it.Bit = b
				add(it, []byte{byte(0xA5 >> b & 1)})
			}
			reals := make([]byte, 0, 500)
			for i := range 125 { // 500 bytes: two requests at a PDU of 480
				reals = append(reals, codec.EncodeReal(float32(i)*1.25)...)
			}
			add(at(model.TypeReal, 8, 125), reals)
			for off := 510; off+8 <= size && off < 690; off += 8 {
				typ := []model.ItemType{model.TypeDInt, model.TypeInt, model.TypeChar, model.TypeDWord, model.TypeWord}[r.IntN(5)]
				data := make([]byte, typ.Size()*(1+r.IntN(2)))
				for i := range data {
					data[i] = byte(r.Uint32())
				}
				add(at(typ, off, len(data)/typ.Size()), data)
			}
			// Snap7's server takes the length of REAL and CHAR data, which counts
			// bytes, for bits, and looks for the next item in the wrong place. Its
			// calls end after such an item; python-snap7 gets all items in one.
			for first := 0; first < len(writes); {
				end := len(writes)
				if srv.Name == "native" {
					for end = first + 1; end < len(writes) && items[end-1].Type != model.TypeReal && items[end-1].Type != model.TypeChar; end++ {
					}
				}
				res, err := c.WriteItems(ctx, writes[first:end])
				if err != nil {
					t.Fatal(err)
				}
				for i, w := range res {
					if w.Status != client.WriteStatusWritten {
						t.Errorf("write %d %+v: %+v", first+i, items[first+i], w)
					}
				}
				first = end
			}
			got, err := c.ReadDB(ctx, 1, 0, size)
			if err != nil || !bytes.Equal(got.Data, want) {
				t.Fatalf("DB1 after the writes (%v):\n got % x\nwant % x", err, got.Data, want)
			}
			reads, err := c.ReadItems(ctx, items[1:])
			if err != nil {
				t.Fatal(err)
			}
			for i, rr := range reads {
				if !rr.OK() || !bytes.Equal(rr.Data, writes[i+1].Data) {
					t.Errorf("read %d %+v: %+v, want % x", i, items[i+1], rr, writes[i+1].Data)
				}
			}
		})
	}
}
