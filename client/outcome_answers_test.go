// SPDX-License-Identifier: MIT

package client

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/wire"
)

// An answer to a write that cannot be used says nothing about the write. The
// error matches ErrOutcomeUnknown, as when no answer came; only a clear refusal
// by the PLC does not.

// written is the answer to a Write Var request with n items that were all written.
func written(t *testing.T, ref uint16, n int) []byte {
	return writeCodes(t, ref, bytes.Repeat([]byte{wire.RetCodeSuccess}, n))
}

// unusableAnswers are answers to a Write Var request with n items.
var unusableAnswers = []struct {
	name   string
	answer func(t *testing.T, ref uint16, n int) []byte
}{
	{"another reference", func(t *testing.T, ref uint16, n int) []byte { return written(t, ref+1, n) }},
	{"a refusal of another reference", func(_ *testing.T, ref uint16, _ int) []byte {
		return buildAckData(ref+1, 0x81, 0x04, nil, nil)
	}},
	{"longer than the PDU", func(t *testing.T, ref uint16, n int) []byte {
		return append(written(t, ref, n), make([]byte, 480)...)
	}},
	{"a cut header", func(t *testing.T, ref uint16, n int) []byte { return written(t, ref, n)[:11] }},
	{"another protocol", func(t *testing.T, ref uint16, n int) []byte {
		b := written(t, ref, n)
		b[0] = 0x33
		return b
	}},
	{"a cut payload", func(t *testing.T, ref uint16, n int) []byte {
		b := written(t, ref, n)
		return b[:len(b)-1]
	}},
	{"a job", func(_ *testing.T, ref uint16, n int) []byte {
		return pduOfType(wire.ROSCTRJob, ref, []byte{wire.FuncWriteVar, byte(n)}, nil)
	}},
	{"user data", func(_ *testing.T, ref uint16, n int) []byte {
		return pduOfType(wire.ROSCTRUserdata, ref, []byte{wire.FuncWriteVar, byte(n)}, nil)
	}},
	{"another function", func(_ *testing.T, ref uint16, n int) []byte {
		return buildAckData(ref, 0, 0, []byte{wire.FuncReadVar, byte(n)}, bytes.Repeat([]byte{wire.RetCodeSuccess}, n))
	}},
	{"no parameters", func(_ *testing.T, ref uint16, n int) []byte {
		return buildAckData(ref, 0, 0, nil, bytes.Repeat([]byte{wire.RetCodeSuccess}, n))
	}},
	{"a short parameter", func(_ *testing.T, ref uint16, n int) []byte {
		return buildAckData(ref, 0, 0, []byte{wire.FuncWriteVar}, bytes.Repeat([]byte{wire.RetCodeSuccess}, n))
	}},
	{"no items", func(_ *testing.T, ref uint16, _ int) []byte {
		return buildAckData(ref, 0, 0, []byte{wire.FuncWriteVar, 0}, nil)
	}},
	{"fewer codes than it says", func(_ *testing.T, ref uint16, n int) []byte {
		return buildAckData(ref, 0, 0, []byte{wire.FuncWriteVar, byte(n)}, bytes.Repeat([]byte{wire.RetCodeSuccess}, n-1))
	}},
	{"one code more", func(t *testing.T, ref uint16, n int) []byte { return written(t, ref, n+1) }},
	{"one code more, all refused", func(t *testing.T, ref uint16, n int) []byte {
		return writeCodes(t, ref, bytes.Repeat([]byte{wire.RetCodeAccessFault}, n+1))
	}},
	{"a code that is no result", func(t *testing.T, ref uint16, n int) []byte {
		codes := bytes.Repeat([]byte{wire.RetCodeSuccess}, n)
		codes[n-1] = 0
		return writeCodes(t, ref, codes)
	}},
}

// refusals are answers in which the PLC refuses every item.
var refusals = []struct {
	name   string
	answer func(t *testing.T, ref uint16, n int) []byte
}{
	{"error class", func(_ *testing.T, ref uint16, _ int) []byte { return buildAckData(ref, 0x81, 0x04, nil, nil) }},
	{"error code alone", func(_ *testing.T, ref uint16, _ int) []byte { return buildAckData(ref, 0, 0x04, nil, nil) }},
	{"error class in an Ack", func(_ *testing.T, ref uint16, _ int) []byte {
		b := buildAckData(ref, 0x85, 0, nil, nil)
		b[1] = byte(wire.ROSCTRAck)
		return b
	}},
	{"item code", func(t *testing.T, ref uint16, n int) []byte {
		return writeCodes(t, ref, bytes.Repeat([]byte{wire.RetCodeAccessFault}, n))
	}},
	{"item code that has no name", func(t *testing.T, ref uint16, n int) []byte {
		return writeCodes(t, ref, bytes.Repeat([]byte{0x42}, n))
	}},
}

// answeringPeer answers the Write Var request number at (from 1) with answer,
// and says of every other one that it was written. It counts the requests.
func answeringPeer(t *testing.T, at int64, answer func(t *testing.T, ref uint16, n int) []byte) (*pipePeers, *atomic.Int64) {
	var requests atomic.Int64
	peers := &pipePeers{op: func(ref uint16, req []byte) []byte {
		n := int(req[wire.S7HeaderSize+1])
		if requests.Add(1) == at {
			return answer(t, ref, n)
		}
		return written(t, ref, n)
	}}
	t.Cleanup(peers.wait)
	return peers, &requests
}

// requireUnknown checks an error of a write after an answer that cannot be used:
// what it matched before and ErrOutcomeUnknown, said once and at the end.
func requireUnknown(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrOutcomeUnknown) || !errors.Is(err, ErrProtocolFailure) {
		t.Errorf("err = %v, want ErrOutcomeUnknown and ErrProtocolFailure", err)
		return
	}
	if text := err.Error(); strings.Count(text, "outcome unknown") != 1 || !strings.HasSuffix(text, ": "+ErrOutcomeUnknown.Error()) {
		t.Errorf("text %q, want the outcome once, at its end", text)
	}
}

func TestAWriteWithAnAnswerThatCannotBeUsedHasAnUnknownOutcome(t *testing.T) {
	for _, tc := range writeCalls {
		for _, a := range unusableAnswers {
			t.Run(tc.name+"/"+a.name, func(t *testing.T) {
				peers, requests := answeringPeer(t, 1, a.answer)
				c := pipeClient(t, peers)
				items, err := tc.call(t.Context(), c)
				requireUnknown(t, err)
				for _, e := range items {
					requireUnknown(t, e)
				}
				if _, ok := errors.AsType[*PDURefMismatchError](err); ok != strings.Contains(a.name, "another reference") {
					t.Errorf("err = %v: PDURefMismatchError is %v", err, ok)
				}
				if n := requests.Load(); n != 1 {
					t.Errorf("%d requests, want 1: nothing is sent again", n)
				}
				// The session is still open and the next answer is that of its request.
				if items, err := tc.call(t.Context(), c); err != nil || errors.Join(items...) != nil || requests.Load() != 2 {
					t.Errorf("the next write: %v, %v after %d requests", items, err, requests.Load())
				}
			})
		}
	}
}

func TestAWriteThatThePLCRefusedHasAKnownOutcome(t *testing.T) {
	for _, tc := range writeCalls {
		for _, a := range refusals {
			t.Run(tc.name+"/"+a.name, func(t *testing.T) {
				peers, requests := answeringPeer(t, 1, a.answer)
				items, err := tc.call(t.Context(), pipeClient(t, peers))
				if items == nil {
					items = []error{err}
				}
				for i, e := range items {
					if _, ok := errors.AsType[*wire.S7Error](e); !ok || errors.Is(e, ErrOutcomeUnknown) || errors.Is(e, ErrProtocolFailure) {
						t.Errorf("item %d: %v, want the refusal alone", i, e)
					}
				}
				if errors.Is(err, ErrOutcomeUnknown) || requests.Load() != 1 {
					t.Errorf("err = %v after %d requests", err, requests.Load())
				}
			})
		}
	}
}

// A write in several requests: what is unknown is the part in flight. Nothing is
// sent after it, and a refusal or an end between two parts is no unknown outcome.
func TestAWriteInPartsSaysWhenThePartInFlightIsUnknown(t *testing.T) {
	data := make([]byte, 1000) // three requests at PDU size 480
	calls := []struct {
		name string
		call func(ctx context.Context, c *Client) ([]error, error)
	}{
		{"WriteArea", func(ctx context.Context, c *Client) ([]error, error) {
			return nil, c.WriteArea(ctx, model.Address{Area: model.AreaMerkers}, data)
		}},
		{"WriteDB", func(ctx context.Context, c *Client) ([]error, error) {
			return nil, c.WriteDB(ctx, 1, 0, data)
		}},
		{"WriteMulti", func(ctx context.Context, c *Client) ([]error, error) {
			return c.WriteMulti(ctx, []WriteItem{{Addr: model.Address{Area: model.AreaDB, DBNumber: 1}, Data: data}})
		}},
		{"WriteItems", func(ctx context.Context, c *Client) ([]error, error) {
			res, err := c.WriteItems(ctx, []ItemWrite{{model.Item{Area: model.AreaDB, DBNumber: 1, Type: model.TypeByte, Count: len(data)}, data}})
			if len(res) != 1 || res[0].Confirmed == 0 || res[0].Confirmed >= len(data) {
				t.Errorf("WriteItems: %+v, want the first part confirmed", res)
			}
			return []error{res[0].Err}, err
		}},
	}
	for _, tc := range calls {
		for _, a := range unusableAnswers {
			t.Run(tc.name+"/"+a.name, func(t *testing.T) {
				peers, requests := answeringPeer(t, 2, a.answer)
				items, err := tc.call(t.Context(), pipeClient(t, peers))
				requireUnknown(t, err)
				for _, e := range items {
					requireUnknown(t, e)
				}
				if n := requests.Load(); n != 2 {
					t.Errorf("%d requests, want 2: nothing after the part in flight", n)
				}
			})
		}
		for _, a := range refusals {
			t.Run(tc.name+"/refused, "+a.name, func(t *testing.T) {
				peers, requests := answeringPeer(t, 2, a.answer)
				items, err := tc.call(t.Context(), pipeClient(t, peers))
				err = errors.Join(append(items, err)...)
				if err == nil || errors.Is(err, ErrOutcomeUnknown) || requests.Load() != 2 {
					t.Errorf("err = %v after %d requests, want the refusal, after 2", err, requests.Load())
				}
			})
		}
		t.Run(tc.name+"/ended between two parts", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peers, requests := answeringPeer(t, 0, nil)
				c := pipeClient(t, peers, WithRateLimit(time.Second))
				ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
				defer cancel()
				_, err := tc.call(ctx, c)
				if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrOutcomeUnknown) || requests.Load() != 2 {
					t.Errorf("err = %v after %d requests, want the end of the context alone, after 2", err, requests.Load())
				}
			})
		})
	}
}

// WriteMulti: the items of the requests before keep their outcome, and those
// after the request in flight are not sent.
func TestWriteMultiKeepsTheOutcomesBeforeAnUnknownOne(t *testing.T) {
	for _, a := range unusableAnswers {
		t.Run(a.name, func(t *testing.T) {
			peers, requests := answeringPeer(t, 2, a.answer)
			errs, err := pipeClient(t, peers).WriteMulti(t.Context(), oneByteItems(45)) // 20, 20 and 5
			requireUnknown(t, err)
			for i, e := range errs {
				if (e == nil) != (i < 20) {
					t.Errorf("item %d: %v", i, e)
				}
			}
			if n := requests.Load(); n != 2 {
				t.Errorf("%d requests, want 2", n)
			}
		})
	}
}

// The same answers to a read: nothing was to be written.
func TestAReadNeverHasAnUnknownOutcome(t *testing.T) {
	for _, a := range unusableAnswers {
		t.Run(a.name, func(t *testing.T) {
			peers := &pipePeers{op: func(ref uint16, req []byte) []byte { return a.answer(t, ref, 1) }}
			t.Cleanup(peers.wait)
			c := pipeClient(t, peers)
			res, err := c.ReadDB(t.Context(), 1, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			_, bit := c.ReadDBBit(t.Context(), 1, 0, 0)
			for _, err := range []error{res.Err(), bit} {
				if err == nil || errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("a read: %v, want an error that does not match ErrOutcomeUnknown", err)
				}
			}
		})
	}
}
