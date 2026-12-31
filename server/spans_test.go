// SPDX-License-Identifier: MIT

package server_test

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
)

// spansServer has DB1 with 4 bytes, a read-only DB2 and M with 2.
func spansServer(t *testing.T) *server.Server {
	t.Helper()
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(srv.RegisterDB(1, []byte{1, 2, 3, 4}, server.AreaOptions{}), srv.RegisterDB(2, []byte{5, 6}, server.AreaOptions{ReadOnly: true}),
		srv.RegisterArea(server.AreaMerkers, []byte{0xF0, 0x0F}, server.AreaOptions{})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func wantSpans(t *testing.T, name string, srv *server.Server, db1, db2, m []byte) {
	t.Helper()
	for _, a := range []struct {
		area server.Area
		db   int
		want []byte
	}{{server.AreaDB, 1, db1}, {server.AreaDB, 2, db2}, {server.AreaMerkers, 0, m}} {
		if got, err := srv.Read(a.area, a.db, 0, len(a.want)); err != nil || !bytes.Equal(got, a.want) {
			t.Errorf("%s: %s%d has % x, %v, want % x", name, a.area, a.db, got, err, a.want)
		}
	}
}

func TestWriteSpans(t *testing.T) {
	srv := spansServer(t)
	data := []byte{0xAA, 0xBB}
	if err := srv.WriteSpans(
		server.Span{Area: server.AreaDB, DB: 1, Start: 1, Data: data},
		server.Span{Area: server.AreaDB, DB: 1, Start: 2, Data: []byte{0xCC, 0xDD}}, // over the one before it
		server.Span{Area: server.AreaDB, DB: 2, Start: 1, Data: []byte{7}},          // read-only for clients
		server.Span{Area: server.AreaMerkers, DB: 9, Data: []byte{0xFF, 0x00}, Mask: []byte{0x01, 0x03}},
		server.Span{Area: server.AreaMerkers, Start: 1, Data: []byte{0xFF}, Mask: []byte{0x80}}, // beside the one before it
		server.Span{Area: server.AreaDB, DB: 1, Start: 4},                                       // nothing, at the end
		server.Span{Area: server.AreaDB, DB: 1, Mask: []byte{}},
	); err != nil {
		t.Fatal(err)
	}
	want := func(name string) {
		t.Helper()
		wantSpans(t, name, srv, []byte{1, 0xAA, 0xCC, 0xDD}, []byte{5, 7}, []byte{0xF1, 0x8C})
	}
	want("all")
	data[0] = 0xEE
	want("after the slice of the caller changed")
	if err := srv.WriteSpans(); err != nil {
		t.Error(err)
	}

	// One that does not fit, at each place in the list: nothing of the others is there.
	good := server.Span{Area: server.AreaDB, DB: 1, Data: []byte{0, 0, 0, 0}}
	for name, tc := range map[string]struct {
		span server.Span
		want error
	}{
		"past the end":      {server.Span{Area: server.AreaDB, DB: 1, Start: 1, Data: make([]byte, 4)}, server.ErrOutOfRange},
		"after the end":     {server.Span{Area: server.AreaDB, DB: 1, Start: 5}, server.ErrOutOfRange},
		"before the start":  {server.Span{Area: server.AreaDB, DB: 1, Start: -1, Data: []byte{0}}, server.ErrOutOfRange},
		"no such block":     {server.Span{Area: server.AreaDB, DB: 3, Data: []byte{0}}, server.ErrUnknownArea},
		"no such area":      {server.Span{Area: server.AreaInputs, Data: []byte{0}}, server.ErrUnknownArea},
		"a mask too short":  {server.Span{Area: server.AreaDB, DB: 1, Data: []byte{0, 0}, Mask: []byte{1}}, server.ErrOutOfRange},
		"a mask too long":   {server.Span{Area: server.AreaDB, DB: 1, Data: []byte{0}, Mask: []byte{1, 1}}, server.ErrOutOfRange},
		"a mask of nothing": {server.Span{Area: server.AreaDB, DB: 1, Data: []byte{0}, Mask: []byte{}}, server.ErrOutOfRange},
	} {
		for at := range 3 {
			spans := []server.Span{good, good, good}
			spans[at] = tc.span
			if err := srv.WriteSpans(spans...); !errors.Is(err, tc.want) {
				t.Errorf("%s at %d: %v", name, at, err)
			}
			want(name)
		}
	}
}

// Requests of clients with several items see all of a call of WriteSpans or nothing of it,
// and what they write beside its bits stays.
func TestWriteSpansIsOneStep(t *testing.T) {
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(srv.RegisterDB(1, make([]byte, 64), server.AreaOptions{}), srv.RegisterDB(2, make([]byte, 64), server.AreaOptions{}),
		srv.RegisterArea(server.AreaMerkers, make([]byte, 1), server.AreaOptions{})); err != nil {
		t.Fatal(err)
	}
	port := start(t, srv)
	stop := make(chan struct{})
	var steps, clients sync.WaitGroup
	for range 2 {
		steps.Go(func() {
			for n := byte(0); ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				if err := srv.WriteSpans(
					server.Span{Area: server.AreaDB, DB: 1, Data: bytes.Repeat([]byte{n}, 64)},
					server.Span{Area: server.AreaMerkers, Data: []byte{n}, Mask: []byte{0x0F}},
					server.Span{Area: server.AreaDB, DB: 2, Data: bytes.Repeat([]byte{n}, 64)},
				); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	for i := range 4 {
		c := dial(t, port)
		clients.Go(func() {
			bit := byte(0x10) << i
			for n := range 300 {
				r, err := c.ReadMulti(t.Context(), []model.Address{
					{Area: model.AreaDB, DBNumber: 2, Size: 64}, {Area: model.AreaDB, DBNumber: 1, Size: 64},
				})
				if err != nil || len(r) != 2 {
					t.Errorf("%v, %v", r, err)
					return
				}
				all := append(bytes.Clone(r[0].Data), r[1].Data...)
				if len(all) != 128 || !bytes.Equal(all, bytes.Repeat(all[:1], 128)) {
					t.Errorf("a part of a step: % x", all)
					return
				}
				on := n%2 == 0
				if err := srv.WriteSpans(server.Span{Area: server.AreaMerkers, Data: []byte{map[bool]byte{true: bit}[on]}, Mask: []byte{bit}}); err != nil {
					t.Error(err)
				}
				if b, err := srv.Read(server.AreaMerkers, 0, 0, 1); err != nil || (b[0]&bit != 0) != on {
					t.Errorf("the bit %x is not what was written: % x, %v", bit, b, err)
				}
			}
		})
	}
	clients.Wait()
	close(stop)
	steps.Wait()
}
