// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/wire"
)

// What WriteMulti, WriteItems, ReadMulti and ReadItems say of each item is compared with what the PLC received
// and answered, with items of every size in every order: s is an item of one byte, L one
// that takes three requests at PDU size 480, and - one of no bytes, which is not sent.

// itemOrders has a large item at each position among small ones, several large ones, and
// requests that are full before, between and behind them.
func itemOrders() []string {
	orders := []string{
		"s", "L", "-", "sL", "Ls", "sLs", "LL", "sLL", "LLs", "sLsL", "LsL", "sLsLs", "LsLsL",
		"-L", "s-L", "sL-", "-s-L-s-", strings.Repeat("s", 45) + "L", "L" + strings.Repeat("s", 45),
		strings.Repeat("s", 20) + "L" + strings.Repeat("s", 20), strings.Repeat("s", 25) + "L" + strings.Repeat("s", 25) + "Ls",
	}
	for at := range 5 {
		orders = append(orders, "ssss"[:at]+"L"+"ssss"[at:])
	}
	return orders
}

func itemSize(kind byte) int { return map[byte]int{'s': 1, 'L': 1000, '-': 0}[kind] }

// itemFailures are what can happen to the request at which a call is to fail: the answer
// to one with n items, or nil to end the connection.
var itemFailures = []struct {
	name    string
	write   func(t *testing.T, ref uint16, n int, cancel func()) []byte
	refusal bool // and not an unknown outcome
}{
	{"lost", func(*testing.T, uint16, int, func()) []byte { return nil }, false},
	{"unusable", func(t *testing.T, ref uint16, n int, _ func()) []byte { return written(t, ref, n+1) }, false},
	{"another reference", func(t *testing.T, ref uint16, n int, _ func()) []byte { return written(t, ref+1, n) }, false},
	{"0x00", func(t *testing.T, ref uint16, n int, _ func()) []byte { return writeCodes(t, ref, make([]byte, n)) }, false},
	{"refused as a whole", func(_ *testing.T, ref uint16, _ int, _ func()) []byte {
		return buildAckData(ref, 0x81, 0x04, nil, nil)
	}, true},
	{"refused item by item", func(t *testing.T, ref uint16, n int, _ func()) []byte {
		return writeCodes(t, ref, slices.Repeat([]byte{wire.RetCodeAccessFault}, n))
	}, true},
	{"the context ends", func(t *testing.T, ref uint16, n int, cancel func()) []byte {
		cancel()
		return nil
	}, false},
}

// received is what the PLC got, by item: the octets in all, and those of requests that it
// confirmed. An item has the number of its data block.
type received struct {
	anyOrder   bool  // the parts of an item may come in any
	order      []int // the items, one entry for each part
	sent, good map[int]int
	requests   int
}

// record adds the items of a request, and checks that the parts of one come in order.
func (r *received) record(t *testing.T, specs []wire.VarSpec) {
	t.Helper()
	r.requests++
	for _, s := range specs {
		i := int(s.DBNumber)
		if !r.anyOrder && int(s.StartBit) != 8*r.sent[i] {
			t.Errorf("item %d: bit %d after %d octets", i, s.StartBit, r.sent[i])
		}
		r.order = append(r.order, i)
		r.sent[i] += int(s.Count)
	}
}

func (r *received) confirm(specs []wire.VarSpec) {
	for _, s := range specs {
		r.good[int(s.DBNumber)] += int(s.Count)
	}
}

func newReceived() *received { return &received{sent: map[int]int{}, good: map[int]int{}} }

// An item that was not written has an error when the call has one, and nil says that the
// PLC confirmed every octet, whatever the order of the items and wherever the call
// fails. The requests have the order of the items.
func TestWriteMultiSaysWhatThePLCReceived(t *testing.T) {
	testWritesSayWhatThePLCReceived(t, itemOrders(), func(ctx context.Context, c *Client, order string) ([]error, error) {
		items := make([]WriteItem, len(order))
		for i := range items {
			items[i] = WriteItem{Addr: model.Address{Area: model.AreaDB, DBNumber: i}, Data: make([]byte, itemSize(order[i]))}
		}
		return c.WriteMulti(ctx, items)
	})
}

// WriteItems has no items without data, and says more of each one.
func TestWriteItemsSaysWhatThePLCReceived(t *testing.T) {
	testWritesSayWhatThePLCReceived(t, sizedOrders(), func(ctx context.Context, c *Client, order string) ([]error, error) {
		items := make([]ItemWrite, len(order))
		for i := range items {
			n := itemSize(order[i])
			items[i] = ItemWrite{model.Item{Area: model.AreaDB, DBNumber: i, Type: model.TypeByte, Count: n}, make([]byte, n)}
		}
		results, err := c.WriteItems(ctx, items)
		errs := make([]error, len(results))
		for i, r := range results {
			if errs[i] = r.Err; (r.Status == WriteStatusWritten) != (r.Err == nil) || (r.Status == WriteStatusUnknown) != errors.Is(r.Err, ErrOutcomeUnknown) {
				t.Errorf("%s: item %d: %+v", order, i, r)
			}
		}
		return errs, err
	})
}

// sizedOrders are those of itemOrders in which every item has data.
func sizedOrders() []string {
	return slices.DeleteFunc(itemOrders(), func(order string) bool { return strings.Contains(order, "-") })
}

func testWritesSayWhatThePLCReceived(t *testing.T, orders []string, write func(ctx context.Context, c *Client, order string) ([]error, error)) {
	for _, order := range orders {
		for _, how := range itemFailures {
			for at, more := 1, true; more; at++ {
				name := fmt.Sprintf("%s, %s at request %d", order, how.name, at)
				ctx, cancel := context.WithCancel(t.Context())
				got := newReceived()
				peers := &pipePeers{op: func(ref uint16, req []byte) []byte {
					n := int(binary.BigEndian.Uint16(req[6:8]))
					specs, _, err := wire.ParseWriteVarRequest(req[wire.S7HeaderSize:wire.S7HeaderSize+n], req[wire.S7HeaderSize+n:])
					if err != nil {
						t.Errorf("%s: %v", name, err)
						return nil
					}
					if got.record(t, specs); got.requests == at {
						return how.write(t, ref, len(specs), cancel)
					}
					got.confirm(specs)
					return written(t, ref, len(specs))
				}}
				c := pipeClient(t, peers)
				errs, err := write(ctx, c, order)
				cancel()
				_ = c.Close()
				peers.wait()

				more = got.requests >= at
				if !slices.IsSorted(got.order) {
					t.Errorf("%s: written in the order %v", name, got.order)
				}
				if len(errs) != len(order) || !more && err != nil || more && !how.refusal && !errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("%s: %d errors, %v", name, len(errs), err)
				}
				for i, e := range errs {
					size := itemSize(order[i])
					whole := size > 0 && got.good[i] == size || size == 0 && err == nil
					if (e == nil) != whole {
						t.Errorf("%s: item %d has the error %v; the PLC got %d of %d octets and confirmed %d", name, i, e, got.sent[i], size, got.good[i])
					}
					if more && got.good[i] < got.sent[i] && errors.Is(e, ErrOutcomeUnknown) == how.refusal {
						t.Errorf("%s: item %d was in flight: %v", name, i, e)
					}
				}
			}
		}
	}
}

// The same for ReadMulti: no result is nil, and one is good only when every octet came.
func TestReadMultiSaysWhatThePLCAnswered(t *testing.T) {
	testReadsSayWhatThePLCAnswered(t, itemOrders(), false, func(ctx context.Context, c *Client, order string) ([]*ReadResult, error) {
		addrs := make([]model.Address, len(order))
		for i := range addrs {
			addrs[i] = model.Address{Area: model.AreaDB, DBNumber: i, Size: itemSize(order[i])}
		}
		return c.ReadMulti(ctx, addrs)
	})
}

// ReadItems fills its requests in another order than that of the items, and says so.
func TestReadItemsSaysWhatThePLCAnswered(t *testing.T) {
	testReadsSayWhatThePLCAnswered(t, sizedOrders(), true, func(ctx context.Context, c *Client, order string) ([]*ReadResult, error) {
		items := make([]model.Item, len(order))
		for i := range items {
			items[i] = model.Item{Area: model.AreaDB, DBNumber: i, Type: model.TypeByte, Count: itemSize(order[i])}
		}
		return c.ReadItems(ctx, items)
	})
}

func testReadsSayWhatThePLCAnswered(t *testing.T, orders []string, anyOrder bool, read func(ctx context.Context, c *Client, order string) ([]*ReadResult, error)) {
	failures := map[string]func(t *testing.T, ref uint16, specs []wire.VarSpec, cancel func()) []byte{
		"lost":     func(*testing.T, uint16, []wire.VarSpec, func()) []byte { return nil },
		"unusable": func(t *testing.T, ref uint16, _ []wire.VarSpec, _ func()) []byte { return readAnswer(t, ref, nil) },
		"another reference": func(t *testing.T, ref uint16, specs []wire.VarSpec, _ func()) []byte {
			return answerAll(t)(ref+1, specs)
		},
		"refused as a whole": func(_ *testing.T, ref uint16, _ []wire.VarSpec, _ func()) []byte {
			return buildAckData(ref, 0x81, 0x04, nil, nil)
		},
		"refused item by item": func(t *testing.T, ref uint16, specs []wire.VarSpec, _ func()) []byte {
			return readAnswer(t, ref, slices.Repeat([]wire.ReadVarResult{{ReturnCode: wire.RetCodeAccessFault}}, len(specs)))
		},
		"the context ends": func(_ *testing.T, _ uint16, _ []wire.VarSpec, cancel func()) []byte { cancel(); return nil },
	}
	for _, order := range orders {
		for how, fail := range failures {
			for at, more := 1, true; more; at++ {
				name := fmt.Sprintf("%s, %s at request %d", order, how, at)
				ctx, cancel := context.WithCancel(t.Context())
				got := newReceived()
				got.anyOrder = anyOrder
				peers := &pipePeers{op: func(ref uint16, req []byte) []byte {
					specs, err := wire.ParseReadVarRequest(req[wire.S7HeaderSize:])
					if err != nil {
						t.Errorf("%s: %v", name, err)
						return nil
					}
					if got.record(t, specs); got.requests == at {
						return fail(t, ref, specs, cancel)
					}
					got.confirm(specs)
					return answerAll(t)(ref, specs)
				}}
				c := pipeClient(t, peers)
				results, err := read(ctx, c, order)
				cancel()
				_ = c.Close()
				peers.wait()

				more = got.requests >= at
				if err != nil || len(results) != len(order) || !anyOrder && !slices.IsSorted(got.order) {
					t.Errorf("%s: %d results, %v; read in the order %v", name, len(results), err, got.order)
				}
				for i, r := range results {
					if r == nil {
						t.Errorf("%s: result %d is nil", name, i)
						continue
					}
					size := itemSize(order[i])
					if r.OK() != (got.good[i] == size) || r.RequestedLength != size || r.OK() && len(r.Data) != size {
						t.Errorf("%s: result %d is %s with %d octets; %d of %d were answered", name, i, r.Status, len(r.Data), got.good[i], size)
					}
				}
			}
		}
	}
}
