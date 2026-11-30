// SPDX-License-Identifier: MIT

package e2e

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

// TestApplicationPolicyOnLoopback runs an application's policy at the
// server's decision points and the client's tables, over TCP loopback
// through the real COTP and TPKT stack: admission by TSAP, a read refused
// by area, a write refused by area, a read-only client, and the facts that
// join a decision to its connection.
func TestApplicationPolicyOnLoopback(t *testing.T) {
	var mu sync.Mutex
	var opened []server.Peer
	var decided []server.RequestEvent
	srv, err := server.New(server.Config{
		Admit: func(_ context.Context, p server.Peer) error {
			if p.Rack != 0 || p.Slot != 2 {
				return server.ErrAddressUnknown
			}
			return nil
		},
		CheckRead: func(it server.Item) byte {
			if it.Area == server.AreaDB && it.DB == 2 {
				return wire.RetCodeAccessFault
			}
			return wire.RetCodeSuccess
		},
		OnWrite: func(_ context.Context, it server.Item, _ []byte) byte {
			if it.Area == server.AreaOutputs {
				return wire.RetCodeAccessFault
			}
			return wire.RetCodeSuccess
		},
		OnConnection: func(ev server.ConnectionEvent) {
			if ev.State == server.ConnOpened {
				mu.Lock()
				opened = append(opened, ev.Peer)
				mu.Unlock()
			}
		},
		OnRequest: func(ev server.RequestEvent) {
			if ev.Index >= 0 {
				mu.Lock()
				decided = append(decided, ev)
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	must(0, srv.RegisterDB(1, make([]byte, 32), server.AreaOptions{}))
	must(0, srv.RegisterDB(2, make([]byte, 32), server.AreaOptions{}))
	must(0, srv.RegisterArea(server.AreaOutputs, make([]byte, 4), server.AreaOptions{}))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), ln) }()
	defer func() {
		_ = srv.Close()
		if err := <-done; !errors.Is(err, server.ErrServerClosed) {
			t.Errorf("Serve = %v", err)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	dial := func(rack, slot int, opts ...client.Option) (*client.Client, error) {
		c := client.New("127.0.0.1", append([]client.Option{client.WithPort(port), client.WithRackSlot(rack, slot), client.WithTimeout(2 * time.Second)}, opts...)...)
		return c, c.Connect(context.Background())
	}

	if c, err := dial(0, 1); err == nil {
		_ = c.Close()
		t.Fatal("slot 1 was admitted")
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := dial(0, 2)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = c.Close() }()
			for range 25 {
				if err := c.WriteDB(ctx, 1, 0, []byte{1, 2}); err != nil {
					t.Error(err)
				}
				if res, err := c.ReadDB(ctx, 2, 0, 1); err != nil || res.ReturnCode != wire.RetCodeAccessFault {
					t.Errorf("DB2: %v %+v", err, res)
				}
				if err := c.WriteArea(ctx, model.Address{Area: model.AreaOutputs, Size: 1}, []byte{1}); err == nil {
					t.Error("outputs written")
				}
			}
		}()
	}
	wg.Wait()

	ro, err := dial(0, 2, client.WithAllowedJobs(wire.FuncReadVar))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ro.Close() }()
	if err := ro.WriteDB(ctx, 1, 0, []byte{9}); !errors.Is(err, client.ErrNotAllowed) {
		t.Errorf("read-only client wrote: %v", err)
	}
	if b, _ := srv.Read(server.AreaDB, 1, 0, 1); b[0] != 1 {
		t.Errorf("DB1.DBB0 = %d", b[0])
	}
	if b, _ := srv.Read(server.AreaOutputs, 0, 0, 1); b[0] != 0 {
		t.Errorf("outputs changed: %d", b[0])
	}

	mu.Lock()
	defer mu.Unlock()
	conns := map[uint64]bool{}
	for _, p := range opened {
		conns[p.Conn] = true
	}
	if len(conns) != 5 {
		t.Errorf("%d connections opened, want 5", len(conns))
	}
	if len(decided) != 4*25*3 {
		t.Errorf("%d item decisions, want %d", len(decided), 4*25*3)
	}
	for _, ev := range decided {
		if !conns[ev.Conn] || ev.Item.Conn != ev.Conn || ev.Item.Seq != ev.Seq {
			t.Fatalf("decision not keyed to an opened connection: %+v", ev)
		}
	}
}
