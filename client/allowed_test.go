// SPDX-License-Identifier: MIT

package client_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

// countingPLC is a test server that counts the PDUs it receives after
// Setup Communication. sent closes the client and returns the count once
// the server has seen the connection close, so every PDU sent before has
// been taken.
func countingPLC(t *testing.T, opts ...client.Option) (*client.Client, func() int) {
	t.Helper()
	var mu sync.Mutex
	pdus := 0
	closed := make(chan struct{})
	srv, err := server.New(server.Config{OnConnection: func(ev server.ConnectionEvent) {
		if ev.State == server.ConnClosed {
			close(closed)
		}
	}, OnRequest: func(ev server.RequestEvent) {
		if ev.Outcome == server.OutcomeSetup {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		pdus = max(pdus, int(ev.Seq)-1)
	},
		// Hooks that allow, so that every PDU served gives a fact.
		CheckRead: func(server.Item) byte { return wire.RetCodeSuccess },
		OnWrite:   func(context.Context, server.Item, []byte) byte { return wire.RetCodeSuccess },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.RegisterDB(1, make([]byte, 16), server.AreaOptions{}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(context.Background(), ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	c := client.New("127.0.0.1", append([]client.Option{client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithTimeout(2 * time.Second), client.WithRequestTimeout(2 * time.Second)}, opts...)...)
	if err := c.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, func() int {
		_ = c.Close()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal("the server did not see the connection close")
		}
		mu.Lock()
		defer mu.Unlock()
		return pdus
	}
}

// TestAllowedTablesRefuseEveryOperation calls every operation of a client
// whose tables allow nothing: each fails with ErrNotAllowed and the server
// receives nothing after Setup Communication.
func TestAllowedTablesRefuseEveryOperation(t *testing.T) {
	c, sent := countingPLC(t, client.WithAllowedJobs(), client.WithAllowedUserdata())
	ctx := context.Background()
	db := model.Address{Area: model.AreaDB, DBNumber: 1, Start: 0, Size: 2}
	resultErr := func(r *client.ReadResult, err error) error {
		if err != nil {
			return err
		}
		return r.Cause
	}
	ops := map[string]func() error{
		"ReadArea":    func() error { return resultErr(c.ReadArea(ctx, db)) },
		"ReadDB":      func() error { return resultErr(c.ReadDB(ctx, 1, 0, 2)) },
		"ReadInputs":  func() error { return resultErr(c.ReadInputs(ctx, 0, 1)) },
		"ReadOutputs": func() error { return resultErr(c.ReadOutputs(ctx, 0, 1)) },
		"ReadMerkers": func() error { return resultErr(c.ReadMerkers(ctx, 0, 1)) },
		"ReadMulti":   func() error { _, err := c.ReadMulti(ctx, []model.Address{db}); return err },
		"ReadBit":     func() error { _, err := c.ReadBit(ctx, model.BitAddress{Area: model.AreaDB, DBNumber: 1}); return err },
		"ReadDBBit":   func() error { _, err := c.ReadDBBit(ctx, 1, 0, 0); return err },
		"WriteArea":   func() error { return c.WriteArea(ctx, db, []byte{1, 2}) },
		"WriteDB":     func() error { return c.WriteDB(ctx, 1, 0, []byte{1}) },
		"WriteBit":    func() error { return c.WriteBit(ctx, model.BitAddress{Area: model.AreaDB, DBNumber: 1}, true) },
		"WriteDBBit":  func() error { return c.WriteDBBit(ctx, 1, 0, 0, true) },
		"WriteMulti": func() error {
			_, err := c.WriteMulti(ctx, []client.WriteItem{{Addr: db, Data: []byte{1, 2}}})
			return err
		},
		"UploadBlock":  func() error { _, err := c.UploadBlock(ctx, model.BlockOB, 1); return err },
		"ListBlocks":   func() error { _, err := c.ListBlocks(ctx, model.BlockOB); return err },
		"BlockCounts":  func() error { _, err := c.BlockCounts(ctx); return err },
		"ListAll":      func() error { _, err := c.ListAllBlocks(ctx); return err },
		"GetBlockInfo": func() error { _, err := c.GetBlockInfo(ctx, model.BlockOB, 1); return err },
		"Identify":     func() error { _, err := c.Identify(ctx); return err },
		"CPUState":     func() error { _, err := c.GetCPUState(ctx); return err },
		"Protection":   func() error { _, err := c.GetProtectionLevel(ctx); return err },
		"DiagRaw":      func() error { _, err := c.ReadDiagBufferRaw(ctx); return err },
		"Diag":         func() error { _, err := c.ReadDiagBuffer(ctx); return err },
		"ProbeRanges": func() error {
			_, err := c.ProbeReadableRanges(ctx, client.RangeProbeRequest{Area: model.AreaDB, DBNumber: 1, Start: 0, End: 4, Step: 2, ProbeSize: 2})
			return err
		},
	}
	for name, op := range ops {
		err := op()
		if !errors.Is(err, client.ErrNotAllowed) {
			t.Errorf("%s: %v, want ErrNotAllowed", name, err)
		}
	}
	if n := sent(); n != 0 {
		t.Errorf("the server received %d PDUs after Setup", n)
	}
}

func TestAllowedTablesLetTheListedRequestsThrough(t *testing.T) {
	c, sent := countingPLC(t, client.WithAllowedJobs(wire.FuncReadVar), client.WithAllowedUserdata(wire.UserdataGroupBlock))
	ctx := context.Background()
	res, err := c.ReadDB(ctx, 1, 0, 2)
	if err != nil || !res.OK() {
		t.Fatalf("allowed read: %v %+v", err, res)
	}
	err = c.WriteDB(ctx, 1, 0, []byte{1})
	var na *client.NotAllowedError
	if !errors.As(err, &na) || na.Userdata || na.Function != wire.FuncWriteVar || !strings.Contains(err.Error(), "0x05") {
		t.Errorf("write: %v", err)
	}
	_, err = c.GetCPUState(ctx)
	if !errors.As(err, &na) || !na.Userdata || na.Group != wire.UserdataGroupCPU || !strings.Contains(err.Error(), "group 0x4") {
		t.Errorf("SZL: %v", err)
	}
	// The block functions are allowed: the server refuses them itself.
	if _, err := c.ListBlocks(ctx, model.BlockOB); err == nil || errors.Is(err, client.ErrNotAllowed) {
		t.Errorf("allowed block list: %v", err)
	}
	// An upload needs all three upload codes.
	if _, err := c.UploadBlock(ctx, model.BlockOB, 1); !errors.Is(err, client.ErrNotAllowed) {
		t.Errorf("upload: %v", err)
	}
	// The session stayed open.
	if res, err := c.ReadDB(ctx, 1, 0, 1); err != nil || !res.OK() {
		t.Errorf("read after refusals: %v %+v", err, res)
	}
	if n := sent(); n != 3 {
		t.Errorf("the server received %d PDUs after Setup, want 3", n)
	}
}
