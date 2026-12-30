// SPDX-License-Identifier: MIT

package client_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/wire"
)

func db1(typ model.ItemType, start, count int) model.Item {
	return model.Item{Area: model.AreaDB, DBNumber: 1, Start: start, Type: typ, Count: count}
}

// Every type written and read back, alone in its bytes, in one call each way;
// an item that the PLC does not hold or does not let write is refused alone.
func TestItemsOfEveryType(t *testing.T) {
	_, c := multiPLC(t, 240)
	ctx := context.Background()
	bit := db1(model.TypeBit, 0, 1)
	bit.Bit = 3
	writes := []client.ItemWrite{
		{Item: bit, Data: codec.EncodeBool(true)},
		{Item: db1(model.TypeByte, 1, 1), Data: []byte{0xA5}},
		{Item: db1(model.TypeChar, 2, 3), Data: []byte("abc")},
		{Item: db1(model.TypeWord, 6, 2), Data: []byte{1, 2, 3, 4}},
		{Item: db1(model.TypeInt, 10, 1), Data: codec.EncodeInt(-2)},
		{Item: db1(model.TypeDWord, 12, 1), Data: codec.EncodeDWord(0xDEADBEEF)},
		{Item: db1(model.TypeDInt, 16, 1), Data: codec.EncodeDInt(-70000)},
		{Item: db1(model.TypeReal, 20, 150), Data: bytes.Repeat(codec.EncodeReal(1.5), 150)}, // 600 bytes
		{Item: model.Item{Area: model.AreaMerkers, Start: 5, Type: model.TypeBit, Bit: 7, Count: 1}, Data: []byte{1}},
		{Item: model.Item{Area: model.AreaDB, DBNumber: 9, Type: model.TypeByte, Count: 1}, Data: []byte{1}},
		{Item: model.Item{Area: model.AreaDB, DBNumber: 2, Type: model.TypeByte, Count: 1}, Data: []byte{1}},
		{Item: model.Item{Area: model.AreaCounter, Type: model.TypeCounter, Count: 1}, Data: []byte{0, 1}},
	}
	refused := map[int]byte{9: wire.RetCodeNotAvailable, 10: wire.RetCodeAccessFault, 11: wire.RetCodeAccessFault}
	res, err := c.WriteItems(ctx, writes)
	if err != nil {
		t.Fatal(err)
	}
	items := make([]model.Item, len(writes))
	for i, r := range res {
		items[i] = writes[i].Item
		if code, no := refused[i]; no != (r.Status == client.WriteStatusRefused) || r.ReturnCode != code || !no && r.Confirmed != len(writes[i].Data) {
			t.Errorf("write %d: %+v", i, r)
		}
	}
	items = append(items, model.Item{Area: model.AreaTimer, Start: 2, Type: model.TypeTimer, Count: 2}, db1(model.TypeReal, 998, 1))
	got, err := c.ReadItems(ctx, items)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range got {
		switch {
		case i < 9 && (!r.OK() || !bytes.Equal(r.Data, writes[i].Data)):
			t.Errorf("read %d: %+v, want % x", i, r, writes[i].Data)
		case i == 9 && (r.Status != client.ReadStatusRejected || r.ReturnCode != wire.RetCodeNotAvailable):
			t.Errorf("DB9: %+v", r)
		case i == 12 && !bytes.Equal(r.Data, []byte{0, 0x11, 0x12, 0x34}):
			t.Errorf("T2..T3: %+v", r)
		case i == 13 && (r.Status != client.ReadStatusRejected || r.ReturnCode != wire.RetCodeAddressFault):
			t.Errorf("past the end: %+v", r)
		}
	}
	// The bit write left its neighbours alone.
	if r, err := c.ReadDB(ctx, 1, 0, 1); err != nil || r.Data[0] != 0x08 {
		t.Errorf("DB1.DBB0 = %+v, %v, want 08", r, err)
	}
}

func TestItemsInvalid(t *testing.T) {
	_, c := multiPLC(t, 240)
	ctx := context.Background()
	good := client.ItemWrite{Item: db1(model.TypeByte, 0, 1), Data: []byte{0xEE}}
	for name, w := range map[string]client.ItemWrite{
		"no type":      {Item: db1(0, 0, 1), Data: []byte{1}},
		"no elements":  {Item: db1(model.TypeByte, 0, 0)},
		"unknown area": {Item: model.Item{Area: 0x55, Type: model.TypeByte, Count: 1}, Data: []byte{1}},
	} {
		var v *client.ValidationError
		if _, err := c.ReadItems(ctx, []model.Item{good.Item, w.Item}); !errors.As(err, &v) {
			t.Errorf("read, %s: %v", name, err)
		}
		if _, err := c.WriteItems(ctx, []client.ItemWrite{good, w}); !errors.As(err, &v) {
			t.Errorf("write, %s: %v", name, err)
		}
	}
	for name, w := range map[string]client.ItemWrite{
		"short data":  {Item: db1(model.TypeReal, 0, 1), Data: []byte{1, 2, 3}},
		"bit value 2": {Item: db1(model.TypeBit, 0, 1), Data: []byte{2}},
	} {
		var v *client.ValidationError
		if _, err := c.WriteItems(ctx, []client.ItemWrite{good, w}); !errors.As(err, &v) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if r, err := c.ReadDB(ctx, 1, 0, 1); err != nil || r.Data[0] != 0 {
		t.Errorf("an invalid call wrote its valid item: %+v, %v", r, err)
	}
	if r, err := c.ReadItems(ctx, nil); err != nil || len(r) != 0 {
		t.Errorf("no items: %v, %v", r, err)
	}
	if r, err := c.WriteItems(ctx, nil); err != nil || len(r) != 0 {
		t.Errorf("no items: %v, %v", r, err)
	}
}

// A call that sends nothing says so for every item.
func TestItemsNotSent(t *testing.T) {
	_, c := multiPLC(t, 240)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	w := []client.ItemWrite{{Item: db1(model.TypeByte, 0, 1), Data: []byte{1}}}
	r := []model.Item{db1(model.TypeByte, 0, 1)}
	check := func(name string, ctx context.Context, want error) {
		t.Helper()
		res, err := c.WriteItems(ctx, w)
		if !errors.Is(err, want) || len(res) != 1 || res[0].Status != client.WriteStatusNotSent || !errors.Is(res[0].Err, client.ErrNotSent) || !errors.Is(res[0].Err, want) {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
		got, err := c.ReadItems(ctx, r)
		if err != nil || len(got) != 1 || !errors.Is(got[0].Err(), want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	check("ended context", ended, context.Canceled)
	_ = c.Close()
	check("closed client", context.Background(), client.ErrNotConnected)
}

func TestItemsPauseAndAllowedJobs(t *testing.T) {
	addr := startMultiPLC(t)
	ctx := context.Background()
	many := make([]model.Item, 21)
	writes := make([]client.ItemWrite, 21)
	for i := range many {
		many[i] = db1(model.TypeByte, i, 1)
		writes[i] = client.ItemWrite{Item: many[i], Data: []byte{1}}
	}
	slow := addr(client.WithRateLimit(time.Hour))
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	res, err := slow.WriteItems(short, writes)
	if !errors.Is(err, context.DeadlineExceeded) || res[19].Status != client.WriteStatusWritten || res[20].Status != client.WriteStatusNotSent {
		t.Errorf("pause: %+v, %v", res, err)
	}
	short, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	got, err := slow.ReadItems(short, many)
	if err != nil || !got[19].OK() || got[20].Status != client.ReadStatusTimeout {
		t.Errorf("pause: %+v, %v", got, err)
	}
	reader := addr(client.WithAllowedJobs(wire.FuncReadVar))
	if _, err := reader.WriteItems(ctx, writes); !errors.Is(err, client.ErrNotAllowed) {
		t.Errorf("write with reads allowed: %v", err)
	}
	writer := addr(client.WithAllowedJobs(wire.FuncWriteVar))
	if _, err := writer.ReadItems(ctx, many); !errors.Is(err, client.ErrNotAllowed) {
		t.Errorf("read with writes allowed: %v", err)
	}
}

// An array is one item with its number of elements. A structure whose layout is
// known is one item of bytes, so that a PLC answers it from one moment when it
// fits the PDU; its members are decoded from their offsets.
func ExampleClient_ReadItems() {
	var c *client.Client // connected
	if c == nil {
		return
	}
	res, err := c.ReadItems(context.Background(), []model.Item{
		{Area: model.AreaDB, DBNumber: 10, Start: 0, Type: model.TypeReal, Count: 8},   // Speeds : Array[0..7] of Real
		{Area: model.AreaDB, DBNumber: 10, Start: 32, Type: model.TypeByte, Count: 18}, // Motor : Struct (DTL at 0, Real at 12, Int at 16)
	})
	if err != nil || !res[0].OK() || !res[1].OK() {
		return
	}
	for i := range 8 {
		v, _ := codec.ParseReal(res[0].Data[4*i : 4*i+4])
		fmt.Println(v)
	}
	started, err := codec.ParseDTL(res[1].Data[0:12])
	current, _ := codec.ParseReal(res[1].Data[12:16])
	state, _ := codec.ParseInt(res[1].Data[16:18])
	fmt.Println(started, current, state, err)
}
