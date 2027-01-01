// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/model"
)

// A write job given up after its request was sent has an unknown outcome:
// its error matches ErrOutcomeUnknown besides the error that ended the
// exchange. A read, and a write that sent nothing or that the PLC refused,
// does not. outcome_answers_test.go has the answers that cannot be used.

// writeCalls are the calls that send a Write Var job, each in one request; each
// returns, for WriteMulti and WriteItems, the items' errors, and the call's error.
var writeCalls = []struct {
	name string
	call func(ctx context.Context, c *Client) ([]error, error)
}{
	{"WriteDB", func(ctx context.Context, c *Client) ([]error, error) {
		return nil, c.WriteDB(ctx, 1, 0, []byte{1, 2})
	}},
	{"WriteArea", func(ctx context.Context, c *Client) ([]error, error) {
		return nil, c.WriteArea(ctx, model.Address{Area: model.AreaMerkers, Start: 4, Size: 1}, []byte{3})
	}},
	{"WriteBit", func(ctx context.Context, c *Client) ([]error, error) {
		return nil, c.WriteBit(ctx, model.BitAddress{Area: model.AreaOutputs, ByteOffset: 1, BitOffset: 7}, false)
	}},
	{"WriteDBBit", func(ctx context.Context, c *Client) ([]error, error) {
		return nil, c.WriteDBBit(ctx, 1, 0, 3, true)
	}},
	{"WriteMulti", func(ctx context.Context, c *Client) ([]error, error) {
		return c.WriteMulti(ctx, []WriteItem{
			{Addr: model.Address{Area: model.AreaDB, DBNumber: 1}, Data: []byte{1, 2}},
			{Addr: model.Address{Area: model.AreaMerkers, Start: 4}, Data: []byte{3}},
		})
	}},
	{"WriteItems", func(ctx context.Context, c *Client) ([]error, error) {
		res, err := c.WriteItems(ctx, []ItemWrite{
			{model.Item{Area: model.AreaDB, DBNumber: 1, Type: model.TypeInt, Count: 1}, []byte{1, 2}},
			{model.Item{Area: model.AreaMerkers, Start: 4, Type: model.TypeBit, Count: 1}, []byte{1}},
		})
		errs := make([]error, len(res))
		for i, r := range res {
			errs[i] = r.Err
		}
		return errs, err
	}},
}

func TestAWriteGivenUpAfterItWasSentHasAnUnknownOutcome(t *testing.T) {
	for _, tc := range writeCalls {
		t.Run(tc.name+"/timeout", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peers, requests := silentPipePeers(t)
				c := pipeClient(t, peers, WithRequestTimeout(time.Second))
				items, err := tc.call(context.Background(), c)
				if requests.Load() != 1 {
					t.Fatalf("%d requests sent, want 1", requests.Load())
				}
				if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("err = %v, want context.DeadlineExceeded and ErrOutcomeUnknown", err)
				}
				for i, e := range items {
					if !errors.Is(e, ErrOutcomeUnknown) {
						t.Errorf("item %d: %v, want ErrOutcomeUnknown", i, e)
					}
				}
			})
		})
		t.Run(tc.name+"/peer left", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peers := &pipePeers{op: func(uint16, []byte) []byte { return nil }} // leaves without an answer
				t.Cleanup(peers.wait)
				c := pipeClient(t, peers)
				if _, err := tc.call(context.Background(), c); !errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("err = %v, want ErrOutcomeUnknown", err)
				}
			})
		})
		t.Run(tc.name+"/context ended as it was sent", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peers, requests := silentPipePeers(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var armed atomic.Bool
				dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
					conn, err := peers.dial(ctx, network, addr)
					return cancelOnWrite{Conn: conn, armed: &armed, cancel: cancel}, err
				}
				c := New("plc", WithRackSlot(0, 1), WithDialer(dial))
				if err := c.Connect(context.Background()); err != nil {
					t.Fatalf("Connect: %v", err)
				}
				t.Cleanup(func() { _ = c.Close() })
				armed.Store(true)
				_, err := tc.call(ctx, c)
				synctest.Wait()
				if requests.Load() != 1 || !errors.Is(err, context.Canceled) || !errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("err = %v with %d requests sent, want context.Canceled and ErrOutcomeUnknown, one sent", err, requests.Load())
				}
			})
		})
		t.Run(tc.name+"/not sent", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peers, requests := silentPipePeers(t)
				c := pipeClient(t, peers)
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				_, err := tc.call(ctx, c)
				if err == nil || errors.Is(err, ErrOutcomeUnknown) || requests.Load() != 0 {
					t.Errorf("err = %v with %d requests sent, want an error that does not match ErrOutcomeUnknown and none sent", err, requests.Load())
				}
			})
		})
	}
}

// A read given up after its request was sent does not match
// ErrOutcomeUnknown.
func TestAReadGivenUpDoesNotHaveAnUnknownOutcome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peers, _ := silentPipePeers(t)
		c := pipeClient(t, peers, WithRequestTimeout(time.Second))
		res, err := c.ReadDB(context.Background(), 1, 0, 2)
		if err != nil {
			t.Fatal(err)
		}
		if !errors.Is(res.Err(), context.DeadlineExceeded) || errors.Is(res.Err(), ErrOutcomeUnknown) {
			t.Errorf("read: %v, want context.DeadlineExceeded without ErrOutcomeUnknown", res.Err())
		}
	})
}

// cancelOnWrite is a connection whose Write, once armed, writes and then
// ends the call's context: the request was sent, its answer is not read.
type cancelOnWrite struct {
	net.Conn
	armed  *atomic.Bool
	cancel context.CancelFunc
}

func (c cancelOnWrite) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if c.armed.CompareAndSwap(true, false) {
		c.cancel()
	}
	return n, err
}
