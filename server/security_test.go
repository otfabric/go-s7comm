// SPDX-License-Identifier: MIT

package server_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"
)

// facts records what the server reports.
type facts struct {
	mu      sync.Mutex
	conns   []server.ConnectionEvent
	reqs    []server.RequestEvent
	changed chan struct{} // a connection fact arrived
}

func newFacts() *facts { return &facts{changed: make(chan struct{}, 1)} }

// count returns how many connection and request facts were reported.
func (f *facts) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.conns) + len(f.reqs)
}

func (f *facts) conn(ev server.ConnectionEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conns = append(f.conns, ev)
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

func (f *facts) req(ev server.RequestEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, ev)
}

func (f *facts) observe(cfg server.Config) server.Config {
	cfg.OnConnection, cfg.OnRequest = f.conn, f.req
	return cfg
}

// waitConn waits until a connection fact of state st has been reported and
// returns it.
func (f *facts) waitConn(t *testing.T, st server.ConnState) server.ConnectionEvent {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		f.mu.Lock()
		for _, ev := range f.conns {
			if ev.State == st {
				f.mu.Unlock()
				return ev
			}
		}
		f.mu.Unlock()
		select {
		case <-f.changed:
		case <-timeout:
			t.Fatalf("no %v connection fact", st)
		}
	}
}

func (f *facts) outcomes() []server.Outcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []server.Outcome
	for _, ev := range f.reqs {
		out = append(out, ev.Outcome)
	}
	return out
}

func connectErr(port int, opts ...client.Option) error {
	opts = append([]client.Option{client.WithPort(port), client.WithTimeout(2 * time.Second)}, opts...)
	c := client.New("127.0.0.1", opts...)
	defer func() { _ = c.Close() }()
	return c.Connect(context.Background())
}

// dialFreed connects once a connection that has ended gives its place back. The
// fact of its end is reported before that: its goroutine holds the place, and its
// source's share, until it returns.
func dialFreed(t *testing.T, port int) *client.Client {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		c := client.New("127.0.0.1", client.WithPort(port), client.WithRackSlot(0, 2), client.WithTimeout(2*time.Second))
		t.Cleanup(func() { _ = c.Close() })
		err := c.Connect(context.Background())
		if err == nil {
			return c
		}
		if time.Now().After(deadline) {
			t.Fatalf("the place is not given back: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAdmitSeesThePeerAndRefusesWithADisconnect(t *testing.T) {
	f := newFacts()
	var mu sync.Mutex
	var asked []server.Peer
	srv := newServer(t, f.observe(server.Config{Admit: func(_ context.Context, p server.Peer) error {
		mu.Lock()
		asked = append(asked, p)
		mu.Unlock()
		switch p.Slot {
		case 2:
			return nil
		case 3:
			return server.ErrAddressUnknown
		}
		return errors.New("not this one")
	}}))
	port := start(t, srv)

	c := dial(t, port) // rack 0, slot 2
	readDB(t, c, 1, 0, 1)
	opened := f.waitConn(t, server.ConnOpened)
	if opened.Peer.Conn == 0 || opened.Peer.ConnectionType != 3 || opened.Peer.Rack != 0 || opened.Peer.Slot != 2 || opened.Peer.Remote == nil {
		t.Errorf("opened peer = %+v", opened.Peer)
	}
	if !bytes.Equal(opened.Peer.CalledTSAP, []byte{0x03, 0x02}) || !bytes.Equal(opened.Peer.CallingTSAP, []byte{0x01, 0x00}) {
		t.Errorf("TSAPs calling %x called %x", opened.Peer.CallingTSAP, opened.Peer.CalledTSAP)
	}

	for slot, want := range map[int]cotp.DisconnectReason{3: cotp.ReasonAddressUnknown, 4: cotp.ReasonNotSpecified} {
		err := connectErr(port, client.WithRackSlot(1, slot))
		rej, ok := errors.AsType[*cotp.RejectionError](err)
		if !ok || rej.Reason != want {
			t.Errorf("slot %d: Connect = %v, want a disconnect with reason %d", slot, err, want)
		}
	}
	ref := f.waitConn(t, server.ConnRefused)
	if !errors.Is(ref.Err, server.ErrNotAdmitted) || ref.Peer.Rack != 1 {
		t.Errorf("refused fact = %+v", ref)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 3 {
		t.Errorf("Admit asked %d times, want 3", len(asked))
	}
}

func TestAdmitThatFailsRefuses(t *testing.T) {
	for name, admit := range map[string]func(context.Context, server.Peer) error{
		"panic":  func(context.Context, server.Peer) error { panic("admit bug") },
		"Goexit": func(context.Context, server.Peer) error { runtime.Goexit(); return nil },
		"late": func(ctx context.Context, _ server.Peer) error {
			<-ctx.Done()
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFacts()
			var calls int
			var mu sync.Mutex
			srv := newServer(t, f.observe(server.Config{MaxConnections: 1, HandshakeTimeout: 300 * time.Millisecond, Admit: func(ctx context.Context, p server.Peer) error {
				mu.Lock()
				calls++
				first := calls == 1
				mu.Unlock()
				if first {
					return admit(ctx, p)
				}
				return nil
			}}))
			port := start(t, srv)
			if err := connectErr(port); err == nil {
				t.Fatal("first Connect succeeded")
			}
			ev := f.waitConn(t, server.ConnRefused)
			want := server.ErrDecisionFailed
			if name == "Goexit" {
				want = server.ErrCallbackExited
			}
			if !errors.Is(ev.Err, want) {
				t.Errorf("refused fact err = %v, want %v", ev.Err, want)
			}
			// The connection's place becomes free: the next client is served.
			c := dialFreed(t, port)
			readDB(t, c, 1, 0, 1)
		})
	}
}

func TestAdmitAllowingAfterCloseRefuses(t *testing.T) {
	f := newFacts()
	entered := make(chan struct{})
	srv := newServer(t, f.observe(server.Config{Admit: func(ctx context.Context, _ server.Peer) error {
		close(entered)
		<-ctx.Done()
		return nil
	}}))
	port := start(t, srv)
	errc := make(chan error, 1)
	go func() { errc <- connectErr(port) }()
	<-entered
	_ = srv.Close()
	if err := <-errc; err == nil {
		t.Error("Connect succeeded after Close")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ev := range f.conns {
		if ev.State == server.ConnOpened {
			t.Errorf("a connection was opened: %+v", ev)
		}
	}
}

func TestHooksThatPanicRefuseAndTheServerSurvives(t *testing.T) {
	f := newFacts()
	srv := newServer(t, f.observe(server.Config{
		CheckRead: func(it server.Item) byte {
			if it.Start == 4 {
				panic("check bug")
			}
			return wire.RetCodeSuccess
		},
		OnWrite: func(_ context.Context, it server.Item, _ []byte) byte {
			if it.Start == 4 {
				panic("write bug")
			}
			return wire.RetCodeSuccess
		},
	}))
	c := dial(t, start(t, srv))
	ctx := context.Background()
	res, err := c.ReadDB(ctx, 1, 4, 1)
	must(t, err)
	if res.ReturnCode != wire.RetCodeHWFault {
		t.Errorf("read with a panicking CheckRead: %+v, want item code 0x01", res)
	}
	if err := c.WriteDB(ctx, 1, 4, []byte{0x77}); itemCode(err) != wire.RetCodeHWFault {
		t.Errorf("write with a panicking OnWrite: %v, want item code 0x01", err)
	}
	if b, _ := srv.Read(server.AreaDB, 1, 4, 1); b[0] != 5 {
		t.Errorf("refused write changed DB1.DBB4 to %d", b[0])
	}
	// The same connection goes on.
	if got := readDB(t, c, 1, 0, 1); got[0] != 1 {
		t.Errorf("DB1.DBB0 = %d", got[0])
	}
	failed := 0
	for _, o := range f.outcomes() {
		if o == server.OutcomeItemFailed {
			failed++
		}
	}
	if failed != 2 {
		t.Errorf("%d item-failed facts, want 2: %v", failed, f.outcomes())
	}
}

func TestHooksThatEndTheirGoroutineReleaseTheConnection(t *testing.T) {
	for _, name := range []string{"CheckRead", "OnWrite"} {
		t.Run(name, func(t *testing.T) {
			f := newFacts()
			var mu sync.Mutex
			calls := 0
			first := func() bool {
				mu.Lock()
				defer mu.Unlock()
				calls++
				return calls == 1
			}
			cfg := server.Config{MaxConnections: 1}
			if name == "CheckRead" {
				cfg.CheckRead = func(server.Item) byte {
					if first() {
						runtime.Goexit()
					}
					return wire.RetCodeSuccess
				}
			} else {
				cfg.OnWrite = func(context.Context, server.Item, []byte) byte {
					if first() {
						runtime.Goexit()
					}
					return wire.RetCodeSuccess
				}
			}
			srv := newServer(t, f.observe(cfg))
			port := start(t, srv)
			c := dial(t, port)
			ctx := context.Background()
			if name == "CheckRead" {
				res, _ := c.ReadDB(ctx, 1, 0, 1)
				if res.OK() {
					t.Errorf("read answered: %+v", res)
				}
			} else if err := c.WriteDB(ctx, 1, 0, []byte{0x99}); err == nil {
				t.Error("write answered")
			}
			if b, _ := srv.Read(server.AreaDB, 1, 0, 1); b[0] != 1 {
				t.Errorf("DB1.DBB0 = %d after a hook ended its goroutine", b[0])
			}
			ev := f.waitConn(t, server.ConnClosed)
			if !errors.Is(ev.Err, server.ErrCallbackExited) {
				t.Errorf("closed fact err = %v", ev.Err)
			}
			_ = c.Close()
			c2 := dialFreed(t, port)
			readDB(t, c2, 1, 0, 1)
		})
	}
}

func TestOnWriteAllowingAfterCloseIsNotApplied(t *testing.T) {
	f := newFacts()
	entered, closed := make(chan struct{}), make(chan struct{})
	srv := newServer(t, f.observe(server.Config{OnWrite: func(ctx context.Context, _ server.Item, _ []byte) byte {
		close(entered)
		<-ctx.Done()
		<-closed // returns once Close has returned
		return wire.RetCodeSuccess
	}}))
	port := start(t, srv)
	c := dial(t, port)
	errc := make(chan error, 1)
	go func() {
		errs, err := c.WriteMulti(context.Background(), []client.WriteItem{
			{Addr: model.Address{Area: model.AreaDB, DBNumber: 1, Start: 0, Size: 1}, Data: []byte{0x50}},
			{Addr: model.Address{Area: model.AreaDB, DBNumber: 1, Start: 1, Size: 1}, Data: []byte{0x51}},
		})
		errc <- errors.Join(append(errs, err)...)
	}()
	<-entered
	_ = srv.Close()
	reported := f.count()
	close(closed)
	if err := <-errc; err == nil {
		t.Error("the write job succeeded after Close")
	}
	if b, _ := srv.Read(server.AreaDB, 1, 0, 2); !bytes.Equal(b, []byte{1, 2}) {
		t.Errorf("a write allowed after Close was applied: DB1 = %v", b)
	}
	// Nothing is reported after Close: the late allow, and the next item,
	// which is not asked, are counted instead.
	waitAbandoned(t, srv)
	if n := f.count(); n != reported {
		t.Errorf("%d facts reported after Close (outcomes %v), want none", n-reported, f.outcomes())
	}
	if n := srv.ObservationsAfterClose(); n < 2 {
		t.Errorf("ObservationsAfterClose = %d, want at least the two item facts", n)
	}
}

func TestCheckReadAllowingAfterCloseIsRefused(t *testing.T) {
	f := newFacts()
	entered, release := make(chan struct{}), make(chan struct{})
	srv := newServer(t, f.observe(server.Config{CheckRead: func(server.Item) byte {
		close(entered)
		<-release
		return wire.RetCodeSuccess
	}}))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(context.Background(), ln) }()
	c := dial(t, ln.Addr().(*net.TCPAddr).Port)
	go func() { _, _ = c.ReadDB(context.Background(), 1, 0, 1) }()
	<-entered
	closed := make(chan struct{})
	go func() { _ = srv.Close(); close(closed) }()
	if err := <-served; !errors.Is(err, server.ErrServerClosed) { // Serve returns once Close has begun
		t.Errorf("Serve = %v", err)
	}
	<-closed // Close does not wait for the CheckRead it abandoned
	reported := f.count()
	close(release)
	waitAbandoned(t, srv)
	if outs := f.outcomes(); len(outs) != 1 || outs[0] != server.OutcomeSetup {
		t.Errorf("outcomes %v, want setup only: the late allow is not reported after Close", outs)
	}
	if n := f.count(); n != reported {
		t.Errorf("%d facts reported after Close, want none", n-reported)
	}
	// The item-late fact and the connection's closed event, counted.
	if n := srv.ObservationsAfterClose(); n != 2 {
		t.Errorf("ObservationsAfterClose = %d, want 2", n)
	}
}

func TestFactsOfARealExchange(t *testing.T) {
	f := newFacts()
	srv := newServer(t, f.observe(server.Config{
		MaxConnections: 1,
		CheckRead: func(it server.Item) byte {
			if it.Area == server.AreaMerkers {
				return wire.RetCodeAccessFault
			}
			return wire.RetCodeSuccess
		},
	}))
	port := start(t, srv)
	c := dial(t, port)
	ctx := context.Background()
	readDB(t, c, 1, 0, 2)
	res, err := c.ReadMerkers(ctx, 0, 1)
	must(t, err)
	if res.ReturnCode != wire.RetCodeAccessFault {
		t.Errorf("merkers: %+v", res)
	}
	res, err = c.ReadDB(ctx, 9, 0, 1)
	must(t, err)
	if res.ReturnCode != wire.RetCodeNotAvailable {
		t.Errorf("DB9: %+v", res)
	}
	if _, err := c.GetCPUState(ctx); err == nil {
		t.Error("SZL answered")
	}
	// The limit refuses a second client once its connection request was
	// read: the fact names the connection and its TSAPs.
	if err := connectErr(port); err == nil {
		t.Error("second Connect succeeded at MaxConnections 1")
	}
	ref := f.waitConn(t, server.ConnRefused)
	if !errors.Is(ref.Err, server.ErrConnectionLimit) || ref.Peer.Conn == 0 || ref.Peer.Remote == nil || len(ref.Peer.CalledTSAP) == 0 {
		t.Errorf("limit fact = %+v", ref)
	}
	_ = c.Close()
	closed := f.waitConn(t, server.ConnClosed)
	opened := f.waitConn(t, server.ConnOpened)
	if closed.Peer.Conn != opened.Peer.Conn || closed.Err == nil {
		t.Errorf("closed %+v, opened %+v", closed, opened)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	want := []server.Outcome{server.OutcomeSetup, server.OutcomeItemAllowed, server.OutcomeItemDenied, server.OutcomeItemRefused, server.OutcomeNotServed}
	if len(f.reqs) != len(want) {
		t.Fatalf("request facts %+v", f.reqs)
	}
	for i, ev := range f.reqs {
		if ev.Outcome != want[i] || ev.Conn != opened.Peer.Conn || ev.Seq != uint64(i+1) || ev.Remote == nil {
			t.Errorf("fact %d = %+v, want %v with Conn %d Seq %d", i, ev, want[i], opened.Peer.Conn, i+1)
		}
	}
	if s := f.reqs[0]; s.PDUSize != 480 || s.Function != wire.FuncSetupComm || s.Index != -1 {
		t.Errorf("setup fact %+v", s)
	}
	if a := f.reqs[1]; a.Item.Conn != a.Conn || a.Item.Seq != a.Seq || a.Index != 0 || a.Function != wire.FuncReadVar || a.Code != wire.RetCodeSuccess {
		t.Errorf("allowed fact %+v", a)
	}
	if d := f.reqs[2]; d.Code != wire.RetCodeAccessFault || d.Item.Area != server.AreaMerkers {
		t.Errorf("denied fact %+v", d)
	}
	if r := f.reqs[3]; r.Code != wire.RetCodeNotAvailable || r.Item.DB != 9 {
		t.Errorf("refused fact %+v", r)
	}
	if n := f.reqs[4]; !n.Userdata || n.Group != wire.UserdataGroupCPU || n.Subfunction != 0x01 {
		t.Errorf("not-served fact %+v", n)
	}
}

func TestObserversThatPanicChangeNothing(t *testing.T) {
	srv := newServer(t, server.Config{
		OnConnection: func(server.ConnectionEvent) { panic("conn observer bug") },
		OnRequest:    func(server.RequestEvent) { panic("request observer bug") },
		CheckRead:    func(server.Item) byte { return wire.RetCodeSuccess },
	})
	c := dial(t, start(t, srv))
	if got := readDB(t, c, 1, 0, 2); !bytes.Equal(got, []byte{1, 2}) {
		t.Errorf("DB1 = %v", got)
	}
	must(t, c.WriteDB(context.Background(), 1, 0, []byte{3}))
	if got := readDB(t, c, 1, 0, 1); got[0] != 3 {
		t.Errorf("DB1.DBB0 = %d", got[0])
	}
}

func TestObserverArgumentIsACopy(t *testing.T) {
	var mu sync.Mutex
	var seen [][]byte
	twoSeen := make(chan struct{})
	srv := newServer(t, server.Config{
		Admit: func(_ context.Context, p server.Peer) error {
			p.CalledTSAP[1] = 0xEE
			return nil
		},
		OnConnection: func(ev server.ConnectionEvent) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, bytes.Clone(ev.Peer.CalledTSAP))
			ev.Peer.CalledTSAP[0] = 0xEE
			if len(seen) == 2 {
				close(twoSeen)
			}
		},
	})
	c := dial(t, start(t, srv))
	_ = c.Close()
	select {
	case <-twoSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("no closed fact")
	}
	mu.Lock()
	defer mu.Unlock()
	for i, b := range seen {
		if !bytes.Equal(b, []byte{0x03, 0x02}) {
			t.Errorf("fact %d: called TSAP %x", i, b)
		}
	}
}

// waitAbandoned waits, for 5 s at most, until the application code that a
// Close of srv abandoned has returned and its goroutines have ended.
func waitAbandoned(t *testing.T, srv *server.Server) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); srv.AbandonedCallbacks() != 0; {
		if time.Now().After(deadline) {
			t.Fatalf("AbandonedCallbacks = %d 5 s after the code was released, want 0", srv.AbandonedCallbacks())
		}
		time.Sleep(time.Millisecond)
	}
}
