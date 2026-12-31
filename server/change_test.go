// SPDX-License-Identifier: MIT

package server_test

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

func dbs(size int, fill byte, numbers ...int) (c server.Content) {
	c.Blocks = []server.Block{}
	for _, n := range numbers {
		info, _ := wire.EncodeBlockInfoRecord(wire.BlockInfoData{Number: n, MC7Size: size})
		c.Areas = append(c.Areas, server.AreaData{Area: server.AreaDB, DB: n, Data: bytes.Repeat([]byte{fill}, size)})
		c.Blocks = append(c.Blocks, server.Block{Type: wire.BlockTypeDB, Number: n, Info: info})
	}
	return c
}

func TestReplace(t *testing.T) {
	srv := newServer(t, server.Config{})
	c := dial(t, start(t, srv))
	content := dbs(20, 0x77, 1, 9)
	content.Areas[0].Keep = make([]byte, 20)
	content.Areas[0].Keep[1], content.Areas[0].Keep[2] = 0xFF, 0x01
	content.Areas = append(content.Areas, server.AreaData{Area: server.AreaInputs, Data: make([]byte, 6), Keep: bytes.Repeat([]byte{0xFF}, 6), Options: server.AreaOptions{ReadOnly: true}})
	must(t, srv.Replace(content))
	content.Areas[1].Data[0] = 0 // it has a copy
	if b := readDB(t, c, 1, 0, 20); !bytes.Equal(b[:4], []byte{0x77, 2, 0x77, 0x77}) {
		t.Errorf("% x", b)
	}
	if b := readDB(t, c, 9, 0, 1); b[0] != 0x77 {
		t.Errorf("% x", b)
	}
	if b, err := srv.Read(server.AreaInputs, 0, 0, 6); err != nil || !bytes.Equal(b, []byte{0x11, 0x22, 0x33, 0x44, 0, 0}) {
		t.Errorf("% x, %v", b, err)
	}
	if err := c.WriteArea(t.Context(), model.Address{Area: model.AreaInputs, Size: 1}, []byte{1}); itemCode(err) != 0x03 {
		t.Error(err)
	}
	for _, db := range []int{2, 1} { // DB2 is gone, and DB1 is shorter
		if res, err := c.ReadDB(t.Context(), db, 19, 2); err == nil && res.Err() == nil {
			t.Errorf("DB%d is as before", db)
		}
	}
	if i, err := c.GetBlockInfo(t.Context(), model.BlockDB, 1); err != nil || i.MC7Size != 20 {
		t.Errorf("%+v, %v", i, err)
	}
	must(t, srv.Replace(server.Content{Areas: content.Areas}))
	if _, err := c.ListBlocks(t.Context(), model.BlockDB); err == nil {
		t.Error("it lists blocks")
	}
	must(t, srv.RegisterDB(2, []byte{1}, server.AreaOptions{}))
	readDB(t, c, 2, 0, 1)
	// The largest area, and one byte more.
	for more := range 2 {
		large := server.Content{Areas: []server.AreaData{{Area: server.AreaDB, DB: 1, Data: make([]byte, server.MaxAreaSize+more)}}}
		if err := srv.Replace(large); errors.Is(err, server.ErrOutOfRange) != (more == 1) || (err == nil) != (more == 0) {
			t.Errorf("%d more: %v", more, err)
		}
	}
}

// With an error nothing changes, and no connection ends.
func TestReplaceIsWholeOrNothing(t *testing.T) {
	srv := newServer(t, server.Config{})
	c := dial(t, start(t, srv))
	for name, tt := range map[string]struct {
		change func(*server.Content)
		want   error
	}{
		"no such number": {func(c *server.Content) { c.Areas[1].DB = 0 }, server.ErrUnknownArea},
		"no such area":   {func(c *server.Content) { c.Areas[1].Area = 1 }, server.ErrUnknownArea},
		"no bytes":       {func(c *server.Content) { c.Areas[1].Data = nil }, server.ErrOutOfRange},
		"twice":          {func(c *server.Content) { c.Areas[1].DB = 1 }, server.ErrAreaExists},
		"a short Keep":   {func(c *server.Content) { c.Areas[1].Keep = make([]byte, 7) }, server.ErrOutOfRange},
		"a block":        {func(c *server.Content) { c.Blocks[1].Info = nil }, nil},
	} {
		content := dbs(8, 0x77, 1, 9)
		content.Disconnect = true
		tt.change(&content)
		if err := srv.Replace(content); err == nil || tt.want != nil && !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", name, err)
		}
		if b := readDB(t, c, 1, 0, 1); b[0] != 1 {
			t.Errorf("%s: % x", name, b)
		}
	}
}

// A request of several items has one content, whichever it is, also with a hook that lets
// Replace come between the check of an item and its bytes.
func TestReplaceUnderReads(t *testing.T) {
	for _, hook := range []bool{false, true} {
		cfg := server.Config{}
		var srv *server.Server
		if hook {
			n := byte(0)
			var mu sync.Mutex
			cfg.CheckRead = func(server.Item) byte {
				mu.Lock()
				defer mu.Unlock()
				n++
				if srv.Replace(dbs(int(n%5)*10+8, n, 1, 2)) != nil {
					return wire.RetCodeHWFault
				}
				return wire.RetCodeSuccess
			}
		}
		srv = newServer(t, cfg)
		must(t, srv.Replace(dbs(8, 0, 1, 2)))
		port := start(t, srv)
		stop, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			for i := 0; !hook; i++ {
				select {
				case <-stop:
					return
				default:
					_ = srv.Replace(dbs(i%5*10+8, byte(i), 1, 2))
					runtime.Gosched() // the reader has its turn on one processor too
				}
			}
		}()
		c := dial(t, port)
		for range 300 {
			got, err := c.ReadMulti(t.Context(), []model.Address{{Area: model.AreaDB, DBNumber: 1, Size: 8}, {Area: model.AreaDB, DBNumber: 2, Size: 8}, {Area: model.AreaDB, DBNumber: 1, Start: 1, Size: 7}})
			must(t, err)
			for i, r := range got {
				if r.Err() != nil || r.Data[0] != got[0].Data[0] || r.Data[len(r.Data)-1] != got[0].Data[0] {
					t.Fatalf("item %d: % x and % x, %v", i, got[0].Data, r.Data, r.Err())
				}
			}
		}
		close(stop)
		<-stopped
	}
}

// What OnWrite allowed for the old content is not written into the new one.
func TestReplaceDuringOnWrite(t *testing.T) {
	var srv *server.Server
	change := func() error { return srv.Replace(dbs(8, 0x77, 1)) }
	srv = newServer(t, server.Config{OnWrite: func(context.Context, server.Item, []byte) byte {
		if change() != nil {
			return wire.RetCodeAccessFault
		}
		return wire.RetCodeSuccess
	}})
	port := start(t, srv)
	if err := dial(t, port).WriteDB(t.Context(), 1, 0, []byte{5}); itemCode(err) != wire.RetCodeHWFault {
		t.Error(err)
	}
	if b := stored(t, srv); b[0] != 0x77 {
		t.Errorf("% x", b)
	}
	// The same when the hook ends its connection.
	change = func() error { srv.Disconnect(); return nil }
	if err := dial(t, port).WriteDB(t.Context(), 1, 0, []byte{5}); !errors.Is(err, client.ErrOutcomeUnknown) {
		t.Error(err)
	}
	if b := stored(t, srv); b[0] != 0x77 {
		t.Errorf("% x", b)
	}
}

// Nothing that a connection from before asks for is in the new content, also when the
// request is there already.
func TestReplaceDisconnects(t *testing.T) {
	srv := newServer(t, server.Config{})
	port := start(t, srv)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for i := 0; i < 200; i++ {
				c := client.New("127.0.0.1", client.WithPort(port), client.WithRackSlot(0, 2))
				if c.Connect(context.Background()) == nil {
					for c.WriteDB(context.Background(), 1, 0, []byte{0xEE}) == nil {
						i++
					}
				}
				_ = c.Close()
			}
		})
	}
	for i := range 50 {
		content := dbs(8, byte(i), 1)
		content.Disconnect = true
		must(t, srv.Replace(content))
	}
	srv.SetReachable(false) // from here on nobody writes
	must(t, srv.Replace(dbs(8, 0x55, 1)))
	for range 200 {
		if b := stored(t, srv); b[0] != 0x55 {
			t.Fatalf("% x", b)
		}
	}
	srv.SetReachable(true)
	must(t, srv.Close())
	wg.Wait()
}
