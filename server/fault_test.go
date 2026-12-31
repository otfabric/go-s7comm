// SPDX-License-Identifier: MIT

package server_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

// on makes a fault for the requests of one operation.
func on(o server.Operation, f server.Fault) func(server.FaultRequest) server.Fault {
	return func(r server.FaultRequest) server.Fault {
		if r.Operation == o {
			return f
		}
		return server.Fault{}
	}
}

func tryRead(ctx context.Context, c *client.Client, db int) error {
	res, err := c.ReadDB(ctx, db, 0, 1)
	if err == nil {
		err = res.Err()
	}
	return err
}

func stored(t *testing.T, srv *server.Server) []byte {
	t.Helper()
	b, err := srv.Read(server.AreaDB, 1, 0, 2)
	must(t, err)
	return b
}

// What a client sees of each fault, and whether a write took effect.
func TestFaults(t *testing.T) {
	for _, tt := range []struct {
		name    string
		fault   server.Fault
		applied bool
		unknown bool // the outcome of the write, for the client
		code    byte
		next    bool // the connection serves the next request
	}{
		{"refuse", server.Fault{Kind: server.FaultRefuse, Code: 0x03}, false, false, 0x03, true},
		{"a refusal without a code", server.Fault{Kind: server.FaultRefuse, Code: wire.RetCodeSuccess}, false, false, wire.RetCodeHWFault, true},
		{"delay", server.Fault{Kind: server.FaultDelay, Delay: 60 * time.Millisecond}, true, false, 0, true},
		{"silence", server.Fault{Kind: server.FaultSilence}, false, true, 0, false},
		{"lose answer", server.Fault{Kind: server.FaultLoseAnswer}, true, true, 0, false},
		{"disconnect", server.Fault{Kind: server.FaultDisconnect}, false, true, 0, false},
		{"cut answer", server.Fault{Kind: server.FaultCutAnswer}, true, true, 0, false},
		{"none", server.Fault{}, true, false, 0, true},
		{"a kind that is not known", server.Fault{Kind: 7}, true, false, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ends := make(chan error, 8)
			srv := newServer(t, server.Config{OnConnection: func(e server.ConnectionEvent) {
				if e.State == server.ConnClosed {
					ends <- e.Err
				}
			}})
			srv.SetFaults(on(server.OperationWrite, tt.fault))
			c := dial(t, start(t, srv))
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			before := time.Now()
			err := c.WriteDB(ctx, 1, 0, []byte{9, 8})
			if took := time.Since(before); took < tt.fault.Delay {
				t.Errorf("the answer came after %v", took)
			}
			if (err == nil) != (tt.code == 0 && !tt.unknown) || errors.Is(err, client.ErrOutcomeUnknown) != tt.unknown || itemCode(err) != tt.code {
				t.Errorf("the client has %v", err)
			}
			if got := bytes.Equal(stored(t, srv), []byte{9, 8}); got != tt.applied {
				t.Errorf("applied: %v", got)
			}
			if tt.next {
				readDB(t, c, 1, 0, 2)
			}
			if tt.fault.Kind == server.FaultDisconnect || tt.fault.Kind == server.FaultCutAnswer {
				if err := <-ends; !errors.Is(err, server.ErrDisconnected) {
					t.Errorf("the reason is %v", err)
				}
				must(t, srv.Close())
				waitAbandoned(t, srv) // Close does not wait for OnConnection, which may still be returning
				if n := len(ends); n > 0 {
					t.Errorf("it ended %d times more", n)
				}
			}
		})
	}
}

// A refusal is for the items that it names, with and without hooks. None of the refused
// ones reaches a hook, and the facts tell them apart.
func TestFaultRefusesItems(t *testing.T) {
	for _, hooks := range []bool{false, true} {
		var asked seen
		var mu sync.Mutex
		var facts []server.Outcome
		cfg := server.Config{OnRequest: func(e server.RequestEvent) {
			mu.Lock()
			defer mu.Unlock()
			if e.Outcome == server.OutcomeItemFault || e.Outcome == server.OutcomeItemRefused {
				facts = append(facts, e.Outcome)
			}
		}}
		if hooks {
			cfg.CheckRead = func(it server.Item) byte { asked.read(it); return wire.RetCodeSuccess }
			cfg.OnWrite = func(_ context.Context, it server.Item, data []byte) byte {
				asked.write(it, data)
				return wire.RetCodeSuccess
			}
		}
		srv := newServer(t, cfg)
		var got []server.FaultRequest
		srv.SetFaults(func(r server.FaultRequest) server.Fault {
			if len(r.Items) == 0 {
				return server.Fault{Kind: server.FaultRefuse, Code: 0x05} // for a request without items it is none
			}
			got = append(got, r)
			return server.Fault{Kind: server.FaultRefuse, Code: 0x05, Items: []int{1}}
		})
		c := dial(t, start(t, srv))
		at := func(start int) model.Address {
			return model.Address{Area: model.AreaDB, DBNumber: 1, Start: start, Size: 2}
		}
		reads, err := c.ReadMulti(t.Context(), []model.Address{at(0), at(2), {Area: model.AreaDB, DBNumber: 77, Size: 2}})
		must(t, err)
		if reads[0].Err() != nil || reads[1].ReturnCode != 0x05 || reads[2].ReturnCode != 0x0A {
			t.Errorf("reads: %v, %v, %v", reads[0].Err(), reads[1].Err(), reads[2].Err())
		}
		writes, err := c.WriteMulti(t.Context(), []client.WriteItem{{Addr: at(0), Data: []byte{7, 7}}, {Addr: at(2), Data: []byte{6, 6}}})
		must(t, err)
		if writes[0] != nil || itemCode(writes[1]) != 0x05 {
			t.Errorf("writes: %v", writes)
		}
		if b, _ := srv.Read(server.AreaDB, 1, 0, 4); !bytes.Equal(b, []byte{7, 7, 3, 4}) {
			t.Errorf("memory % x", b)
		}
		if hooks && (len(asked.reads) != 1 || len(asked.writes) != 1) {
			t.Errorf("hooks: %v, %v", asked.reads, asked.writes)
		}
		if want := []server.Outcome{server.OutcomeItemFault, server.OutcomeItemRefused, server.OutcomeItemFault}; !reflect.DeepEqual(facts, want) {
			t.Errorf("facts %v", facts)
		}
		if len(got) != 2 || got[0].Operation != server.OperationRead || got[1].Operation != server.OperationWrite || len(got[0].Items) != 3 || got[0].Items[2].DB != 77 || got[1].Items[1].Start != 2 || got[1].Items[1].Size != 2 || got[0].Conn == 0 || got[0].Client == nil || got[1].Seq != got[0].Seq+1 {
			t.Errorf("asked %+v", got)
		}
	}
}

// half reads what is left of a connection, and returns it.
func half(t *testing.T, c net.Conn) []byte {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	b, err := io.ReadAll(c)
	if err != nil {
		t.Error(err)
	}
	return b
}

func raw(t *testing.T, port int) net.Conn {
	t.Helper()
	c, err := net.DialTCP("tcp", nil, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	must(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestFaultCutsTheAnswer(t *testing.T) {
	reasons := make(chan error, 4)
	srv := newServer(t, server.Config{OnConnection: func(e server.ConnectionEvent) {
		if e.State == server.ConnClosed {
			reasons <- e.Err
		}
	}})
	srv.SetFaults(on(server.OperationOther, server.Fault{Kind: server.FaultCutAnswer}))
	c := raw(t, start(t, srv))
	_, err := c.Write([]byte{3, 0, 0, 22, 17, 0xE0, 0, 0, 0, 1, 0, 0xC0, 1, 10, 0xC1, 2, 1, 0, 0xC2, 2, 1, 2})
	must(t, err)
	head := make([]byte, 4)
	_, err = io.ReadFull(c, head)
	must(t, err)
	_, err = io.ReadFull(c, make([]byte, head[3]-4))
	must(t, err)
	setup, err := wire.EncodeSetupCommRequest(1, 1, 1, 480)
	must(t, err)
	_, err = c.Write(append([]byte{3, 0, 0, byte(7 + len(setup)), 2, 0xF0, 0x80}, setup...))
	must(t, err)
	if b := half(t, c); len(b) == 0 || len(b) < 4 || int(b[3]) <= len(b) {
		t.Errorf("% x is no part of an answer", b)
	}
	if err := <-reasons; !errors.Is(err, server.ErrDisconnected) {
		t.Error(err)
	}
}

// A function that panics ends its connection, and no other. One that hangs holds its own
// connection and neither the others nor Close.
func TestFaultFunctionThatFails(t *testing.T) {
	srv := newServer(t, server.Config{})
	entered, release := make(chan struct{}), make(chan struct{})
	var mode atomic.Int32
	srv.SetFaults(func(r server.FaultRequest) server.Fault {
		if r.Operation != server.OperationWrite {
			return server.Fault{}
		}
		switch mode.Load() {
		case 0:
			panic("p")
		case 1:
			runtime.Goexit()
		}
		close(entered)
		<-release
		return server.Fault{}
	})
	port := start(t, srv)
	other := dial(t, port)
	for range 2 {
		c := dial(t, port)
		if err := c.WriteDB(t.Context(), 1, 0, []byte{9}); !errors.Is(err, client.ErrOutcomeUnknown) {
			t.Error(err)
		}
		readDB(t, other, 1, 0, 1)
		mode.Add(1)
	}
	hangs := dial(t, port)
	done := make(chan error)
	go func() { done <- hangs.WriteDB(context.Background(), 1, 0, []byte{9}) }()
	<-entered
	readDB(t, other, 1, 0, 1)
	must(t, srv.Close())
	// The other connections may still be in the Close of their socket, which counts too.
	for deadline := time.Now().Add(5 * time.Second); srv.AbandonedCallbacks() > 1 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if n := srv.AbandonedCallbacks(); n != 1 {
		t.Errorf("%d abandoned", n)
	}
	if err := <-done; err == nil {
		t.Error("the write succeeded")
	}
	close(release)
	waitAbandoned(t, srv)
	if b := stored(t, srv); b[0] != 1 {
		t.Errorf("memory % x: a write after Close", b)
	}
}

func TestSetFaultsTakesThemAway(t *testing.T) {
	srv := newServer(t, server.Config{})
	c := dial(t, start(t, srv))
	srv.SetFaults(on(server.OperationRead, server.Fault{Kind: server.FaultRefuse, Code: 1}))
	if tryRead(t.Context(), c, 1) == nil {
		t.Error("no fault")
	}
	srv.SetFaults(nil)
	readDB(t, c, 1, 0, 1)
}

// Close does not wait for the time of a delay, and neither does Disconnect.
func TestDelayEndsWithTheConnection(t *testing.T) {
	for _, end := range []func(*server.Server){func(s *server.Server) { _ = s.Close() }, (*server.Server).Disconnect} {
		srv := newServer(t, server.Config{})
		asked := make(chan struct{})
		srv.SetFaults(func(r server.FaultRequest) server.Fault {
			if r.Operation != server.OperationRead {
				return server.Fault{}
			}
			close(asked)
			return server.Fault{Kind: server.FaultDelay, Delay: time.Hour}
		})
		c := dial(t, start(t, srv), client.WithRequestTimeout(time.Minute))
		done := make(chan error)
		go func() { done <- tryRead(context.Background(), c, 1) }()
		<-asked
		end(srv)
		if err := <-done; err == nil {
			t.Error("an answer")
		}
	}
}

func TestDisconnect(t *testing.T) {
	reasons := make(chan error, 4)
	srv := newServer(t, server.Config{OnConnection: func(e server.ConnectionEvent) {
		if e.State != server.ConnOpened {
			reasons <- e.Err
		}
	}})
	port := start(t, srv)
	shaking := raw(t, port) // in its handshake: it was accepted before the next one
	c := dial(t, port)
	srv.Disconnect()
	for range 2 {
		if err := <-reasons; !errors.Is(err, server.ErrDisconnected) {
			t.Error(err)
		}
	}
	half(t, shaking)
	if tryRead(t.Context(), c, 1) == nil {
		t.Error("the connection is there")
	}
	readDB(t, dial(t, port), 1, 0, 1)
	must(t, srv.Close())
	srv.Disconnect() // does nothing
}

func TestSetReachable(t *testing.T) {
	reasons := make(chan server.ConnectionEvent, 8)
	srv := newServer(t, server.Config{OnConnection: func(e server.ConnectionEvent) { reasons <- e }})
	port := start(t, srv)
	c := dial(t, port)
	<-reasons
	srv.SetReachable(true) // it is
	readDB(t, c, 1, 0, 1)
	for range 2 {
		srv.SetReachable(false)
	}
	if e := <-reasons; e.State != server.ConnClosed || !errors.Is(e.Err, server.ErrDisconnected) {
		t.Errorf("%+v", e)
	}
	if b := half(t, raw(t, port)); len(b) > 0 {
		t.Errorf("an answer: % x", b)
	}
	if e := <-reasons; e.State != server.ConnRefused || !errors.Is(e.Err, server.ErrDisconnected) {
		t.Errorf("%+v", e)
	}
	srv.SetReachable(true)
	readDB(t, dial(t, port), 1, 0, 1)
}

func TestFaultNames(t *testing.T) {
	for want, got := range map[string]string{
		"none": server.FaultKind(0).String(), "refuse": server.FaultRefuse.String(), "delay": server.FaultDelay.String(), "silence": server.FaultSilence.String(),
		"lose answer": server.FaultLoseAnswer.String(), "disconnect": server.FaultDisconnect.String(), "cut answer": server.FaultCutAnswer.String(), "FaultKind(-1)": server.FaultKind(-1).String(), "FaultKind(7)": server.FaultKind(7).String(),
		"read": server.OperationRead.String(), "write": server.OperationWrite.String(), "other": server.OperationOther.String(), "Operation(0)": server.Operation(0).String(),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// What the function remembers in State belongs to one connection, and is gone with it.
func TestFaultState(t *testing.T) {
	srv := newServer(t, server.Config{})
	var mu sync.Mutex
	counted := map[uint64][]int{}
	srv.SetFaults(func(r server.FaultRequest) server.Fault {
		n, _ := (*r.State).(int)
		if first := *r.State == nil; first != (r.Seq == 1) {
			t.Errorf("connection %d, request %d: %v", r.Conn, r.Seq, *r.State)
		}
		*r.State = n + 1
		mu.Lock()
		defer mu.Unlock()
		counted[r.Conn] = append(counted[r.Conn], n)
		return server.Fault{}
	})
	port := start(t, srv)
	a, b := dial(t, port), dial(t, port)
	for range 2 {
		must(t, tryRead(t.Context(), a, 1))
		must(t, tryRead(t.Context(), b, 1))
	}
	must(t, a.Close())
	must(t, tryRead(t.Context(), dial(t, port), 1))
	mu.Lock()
	defer mu.Unlock()
	if want := map[uint64][]int{1: {0, 1, 2}, 2: {0, 1, 2}, 3: {0, 1}}; !reflect.DeepEqual(counted, want) {
		t.Errorf("%v", counted)
	}
}
