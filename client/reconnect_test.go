// SPDX-License-Identifier: MIT

package client_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
)

// pipeNet is a listener and the dialer to it, over in-memory pipes. It can be
// down, and it records when it was dialed.
type pipeNet struct {
	conns chan net.Conn
	done  chan struct{}
	close func()
	down  atomic.Bool
	left  atomic.Int32 // writes until the connection breaks, when set above 0
	mu    sync.Mutex
	open  []net.Conn
	dials []time.Time
}

var errDown = errors.New("network down")

func newPipeNet() *pipeNet {
	n := &pipeNet{conns: make(chan net.Conn), done: make(chan struct{})}
	n.close = sync.OnceFunc(func() { close(n.done) })
	return n
}

func (n *pipeNet) Accept() (net.Conn, error) {
	select {
	case c := <-n.conns:
		return c, nil
	case <-n.done:
		return nil, net.ErrClosed
	}
}
func (n *pipeNet) Close() error   { n.close(); return nil }
func (n *pipeNet) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 102} }

func (n *pipeNet) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	n.mu.Lock()
	n.dials = append(n.dials, time.Now())
	n.mu.Unlock()
	if n.down.Load() {
		return nil, errDown
	}
	a, b := net.Pipe()
	select {
	case n.conns <- b:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	n.mu.Lock()
	n.open = append(n.open, a)
	n.mu.Unlock()
	return &countedConn{a, n}, nil
}

type countedConn struct {
	net.Conn
	n *pipeNet
}

func (c *countedConn) Write(b []byte) (int, error) {
	if c.n.left.Load() > 0 && c.n.left.Add(-1) == 0 {
		_ = c.Close()
	}
	return c.Conn.Write(b)
}

// cut breaks every connection.
func (n *pipeNet) cut() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, c := range n.open {
		_ = c.Close()
	}
	n.open = nil
}

func (n *pipeNet) dialed() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.dials)
}

type rig struct {
	net *pipeNet
	srv *server.Server
	c   *client.Client
	s   *client.Session
}

// inBubble runs f with a session to a server that holds DB1, on virtual time.
func inBubble(t *testing.T, cfg server.Config, r client.Reconnect, f func(t *testing.T, r *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		n := newPipeNet()
		srv, err := server.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.RegisterDB(1, make([]byte, 16), server.AreaOptions{}); err != nil {
			t.Fatal(err)
		}
		served := make(chan struct{})
		go func() { defer close(served); _ = srv.Serve(context.Background(), n) }()
		c := client.New("plc", client.WithRackSlot(0, 2), client.WithTimeout(5*time.Second), client.WithRequestTimeout(2*time.Second), client.WithDialer(n.dial))
		s, err := client.NewSession(c, r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close(); _ = srv.Close(); <-served }()
		f(t, &rig{n, srv, c, s})
	})
}

var word0 = model.Item{Area: model.AreaDB, DBNumber: 1, Type: model.TypeWord, Count: 1}

func read(ctx context.Context) func(*client.Client) error {
	return func(c *client.Client) error {
		res, err := c.ReadItems(ctx, []model.Item{word0})
		if err != nil {
			return err
		}
		return res[0].Err()
	}
}

func TestSessionConnectsWhenAsked(t *testing.T) {
	inBubble(t, server.Config{}, client.Reconnect{}, func(t *testing.T, r *rig) {
		ctx := context.Background()
		if r.net.dialed() != 0 {
			t.Fatal("dialed before it was asked")
		}
		for range 3 {
			if err := r.s.Do(ctx, read(ctx)); err != nil {
				t.Fatal(err)
			}
		}
		if got := r.s.Stats(); got != (client.SessionStats{Connections: 1}) {
			t.Errorf("stats %+v", got)
		}
		// A lost connection is found by the next operation, which fails and is not
		// repeated; the one after it waits, and gets a new connection.
		r.net.cut()
		time.Sleep(time.Hour)
		if r.net.dialed() != 1 {
			t.Error("connected again without being asked")
		}
		if err := r.s.Do(ctx, read(ctx)); err == nil || errors.Is(err, client.ErrNotSent) {
			t.Errorf("read on a lost connection: %v", err)
		}
		start := time.Now()
		if err := r.s.Do(ctx, read(ctx)); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d < 500*time.Millisecond || d > time.Second {
			t.Errorf("connected again after %v", d)
		}
		if got := r.s.Stats(); got != (client.SessionStats{Connections: 2}) {
			t.Errorf("stats %+v", got)
		}
	})
}

// A write in flight when the connection breaks: applied once, reported as
// unknown, and never sent again.
func TestSessionNeverRepeatsAWrite(t *testing.T) {
	var writes atomic.Int32
	var r *rig
	cfg := server.Config{OnWrite: func(context.Context, server.Item, []byte) byte {
		writes.Add(1)
		r.net.cut() // before the answer
		return 0xFF
	}}
	inBubble(t, cfg, client.Reconnect{}, func(t *testing.T, rr *rig) {
		r = rr
		ctx := context.Background()
		runs := 0
		err := r.s.Do(ctx, func(c *client.Client) error {
			runs++
			res, err := c.WriteItems(ctx, []client.ItemWrite{{Item: word0, Data: []byte{0x12, 0x34}}})
			if res[0].Status != client.WriteStatusUnknown {
				t.Errorf("write %+v", res[0])
			}
			return err
		})
		if !errors.Is(err, client.ErrOutcomeUnknown) || errors.Is(err, client.ErrNotSent) || runs != 1 {
			t.Errorf("run %d times: %v", runs, err)
		}
		if err := r.s.Do(ctx, read(ctx)); err != nil {
			t.Fatal(err)
		}
		if n := writes.Load(); n != 1 {
			t.Errorf("%d writes", n)
		}
	})
}

func TestSessionWaits(t *testing.T) {
	inBubble(t, server.Config{}, client.Reconnect{MinWait: time.Second, MaxWait: 8 * time.Second}, func(t *testing.T, r *rig) {
		r.net.down.Store(true)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		ran := false
		err := r.s.Do(ctx, func(*client.Client) error { ran = true; return nil })
		if ran || !errors.Is(err, client.ErrNotSent) || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errDown) {
			t.Errorf("ran %v, %v", ran, err)
		}
		bounds := []time.Duration{1, 2, 4, 8, 8, 8}
		for i, b := range bounds {
			d := r.net.dials[i+1].Sub(r.net.dials[i])
			if d < b*time.Second/2 || d > b*time.Second {
				t.Errorf("wait %d: %v, want at most %d s and at least half", i, d, b)
			}
		}
		if got := r.s.Stats(); got.Connections != 0 || int(got.FailedAttempts) != r.net.dialed() {
			t.Errorf("stats %+v after %d dials", got, r.net.dialed())
		}
		// Short deadlines do not try more often.
		before := r.net.dialed()
		for range 100 {
			short, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			if err := r.s.Do(short, read(short)); !errors.Is(err, client.ErrNotSent) {
				t.Fatal(err)
			}
			cancel()
		}
		if n := r.net.dialed() - before; n > 1 {
			t.Errorf("%d attempts in one second", n)
		}
		// An operation that leaves its connection in place starts the waits again.
		r.net.down.Store(false)
		bg := context.Background()
		if err := r.s.Do(bg, read(bg)); err != nil {
			t.Fatal(err)
		}
		r.net.cut()
		_ = r.s.Do(bg, read(bg))
		start := time.Now()
		if err := r.s.Do(bg, read(bg)); err != nil || time.Since(start) > time.Second {
			t.Errorf("after %v: %v", time.Since(start), err)
		}
	})
}

// An attempt that the deadline of the call cuts off counts as failed.
func TestSessionAttemptCutOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dials := 0
		c := client.New("plc", client.WithRackSlot(0, 2), client.WithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
			dials++
			<-ctx.Done()
			return nil, ctx.Err()
		}))
		s, err := client.NewSession(c, client.Reconnect{MinWait: time.Minute, MaxWait: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		for range 10 {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			if err := s.Do(ctx, read(ctx)); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, client.ErrNotSent) {
				t.Error(err)
			}
			cancel()
		}
		if dials != 1 {
			t.Errorf("%d attempts in 10 s", dials)
		}
	})
}

func TestSessionRefuses(t *testing.T) {
	c := client.New("plc")
	for name, f := range map[string]func() (*client.Session, error){
		"no client":     func() (*client.Session, error) { return client.NewSession(nil, client.Reconnect{}) },
		"negative wait": func() (*client.Session, error) { return client.NewSession(c, client.Reconnect{MinWait: -1}) },
		"longest too low": func() (*client.Session, error) {
			return client.NewSession(c, client.Reconnect{MaxWait: time.Millisecond})
		},
		"negative longest": func() (*client.Session, error) { return client.NewSession(c, client.Reconnect{MaxWait: -1}) },
	} {
		if s, err := f(); s != nil || err == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Options that no attempt can use end the call at once.
	s, err := client.NewSession(client.New("plc", client.WithPort(-1)), client.Reconnect{MinWait: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	var v *client.ValidationError
	if err := s.Do(context.Background(), func(*client.Client) error { return nil }); !errors.As(err, &v) || !errors.Is(err, client.ErrNotSent) {
		t.Errorf("invalid port: %v", err)
	}
	if err := s.Poll(context.Background(), []model.Item{word0}, time.Second, func(client.PollReport) {}); !errors.As(err, &v) {
		t.Errorf("poll with an invalid port: %v", err)
	}
	for name, err := range map[string]error{
		"interval": s.Poll(context.Background(), []model.Item{word0}, 0, func(client.PollReport) {}),
		"report":   s.Poll(context.Background(), []model.Item{word0}, 1, nil),
		"items":    s.Poll(context.Background(), nil, 1, func(client.PollReport) {}),
		"item":     s.Poll(context.Background(), []model.Item{{}}, 1, func(client.PollReport) {}),
	} {
		if !errors.As(err, &v) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSessionClose(t *testing.T) {
	never := func(*client.Client) error { panic("ran after Close") }
	t.Run("while waiting to connect again", func(t *testing.T) {
		inBubble(t, server.Config{}, client.Reconnect{MinWait: time.Hour}, func(t *testing.T, r *rig) {
			r.net.down.Store(true)
			errs := make(chan error, 2)
			for range 2 { // one waits for the time, the other for its turn
				go func() { errs <- r.s.Do(context.Background(), never) }()
			}
			synctest.Wait()
			_ = r.s.Close()
			for range 2 {
				if err := <-errs; !errors.Is(err, client.ErrClosed) || !errors.Is(err, client.ErrNotSent) {
					t.Error(err)
				}
			}
			if err := r.s.Do(context.Background(), never); !errors.Is(err, client.ErrClosed) {
				t.Errorf("after Close: %v", err)
			}
		})
	})
	t.Run("from an operation", func(t *testing.T) {
		inBubble(t, server.Config{}, client.Reconnect{}, func(t *testing.T, r *rig) {
			ctx := context.Background()
			if err := r.s.Do(ctx, func(c *client.Client) error { _ = r.s.Close(); return read(ctx)(c) }); !errors.Is(err, client.ErrNotConnected) {
				t.Error(err)
			}
		})
	})
	t.Run("while it connects", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			dialing := make(chan struct{})
			c := client.New("plc", client.WithRackSlot(0, 2), client.WithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
				close(dialing)
				<-ctx.Done()
				return nil, ctx.Err()
			}))
			s, _ := client.NewSession(c, client.Reconnect{})
			errs := make(chan error, 1)
			go func() { errs <- s.Do(context.Background(), never) }()
			<-dialing
			_ = s.Close()
			if err := <-errs; !errors.Is(err, client.ErrClosed) {
				t.Error(err)
			}
		})
	})
}

func TestSessionAfterAPanic(t *testing.T) {
	inBubble(t, server.Config{}, client.Reconnect{}, func(t *testing.T, r *rig) {
		func() {
			defer func() { _ = recover() }()
			_ = r.s.Do(context.Background(), func(*client.Client) error { panic("application") })
		}()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := r.s.Do(ctx, read(ctx)); err != nil {
			t.Error(err)
		}
	})
}

// Operations of several goroutines while the connection breaks again and again:
// one at a time, one connection at a time, each run once.
func TestSessionConcurrent(t *testing.T) {
	inBubble(t, server.Config{}, client.Reconnect{MinWait: time.Millisecond, MaxWait: 10 * time.Millisecond}, func(t *testing.T, r *rig) {
		ctx := context.Background()
		var inOp, ran atomic.Int32
		stop := make(chan struct{})
		var cutter, wg sync.WaitGroup
		cutter.Go(func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(3 * time.Millisecond):
					r.net.cut()
				}
			}
		})
		for range 8 {
			wg.Go(func() {
				for range 50 {
					_ = r.s.Do(ctx, func(c *client.Client) error {
						if inOp.Add(1) != 1 {
							t.Error("two operations at once")
						}
						defer inOp.Add(-1)
						ran.Add(1)
						time.Sleep(time.Millisecond)
						return read(ctx)(c)
					})
				}
			})
		}
		wg.Wait()
		close(stop)
		cutter.Wait()
		if ran.Load() != 400 {
			t.Errorf("%d operations ran of 400", ran.Load())
		}
		if st := r.s.Stats(); st.Connections < 5 {
			t.Errorf("stats %+v", st)
		}
	})
}

func TestPollReportsChanges(t *testing.T) {
	inBubble(t, server.Config{}, client.Reconnect{MinWait: time.Second, MaxWait: time.Second}, func(t *testing.T, r *rig) {
		items := []model.Item{word0, {Area: model.AreaDB, DBNumber: 1, Start: 4, Type: model.TypeBit, Bit: 3, Count: 1}, {Area: model.AreaDB, DBNumber: 9, Type: model.TypeByte, Count: 1}}
		ctx, cancel := context.WithCancel(context.Background())
		reports := make(chan client.PollReport)
		ended := make(chan error, 1)
		go func() {
			ended <- r.s.Poll(ctx, items, time.Second, func(p client.PollReport) { reports <- p })
		}()
		start := time.Now()
		next := func(what string, within time.Duration, changed ...int) client.PollReport {
			t.Helper()
			select {
			case p := <-reports:
				if !slices.Equal(p.Changed, changed) || len(p.Results) != 3 {
					t.Errorf("%s: changed %v, want %v", what, p.Changed, changed)
				}
				return p
			case <-time.After(within):
				t.Fatalf("%s: no report", what)
				panic("unreachable")
			}
		}
		none := func(what string) {
			t.Helper()
			select {
			case p := <-reports:
				t.Errorf("%s: report of %v", what, p.Changed)
			case <-time.After(20 * time.Second):
			}
		}
		set := func(at int, b ...byte) {
			t.Helper()
			if err := r.srv.Write(server.AreaDB, 1, at, b); err != nil {
				t.Fatal(err)
			}
		}
		p := next("first", time.Second, 0, 1, 2)
		if !p.Time.Equal(start) || p.Results[2].Status != client.ReadStatusRejected {
			t.Errorf("first report %+v", p)
		}
		p.Results[0].Data[0] = 0xEE // the receiver's
		none("nothing changed")
		set(0, 1, 2)
		if p := next("word", 2*time.Second, 0); !slices.Equal(p.Results[0].Data, []byte{1, 2}) {
			t.Errorf("% x", p.Results[0].Data)
		}
		set(4, 0x08)
		next("bit", 2*time.Second, 1)
		set(4, 0x0A)
		none("another bit of the byte")

		r.net.down.Store(true)
		r.net.cut()
		if p := next("lost", 2*time.Second, 0, 1, 2); p.Results[0].Status != client.ReadStatusTransportErr {
			t.Errorf("lost: %s", p.Results[0].Status)
		}
		none("still away")
		r.net.down.Store(false)
		if p := next("back, with the same values", 3*time.Second, 0, 1, 2); !p.Results[0].OK() || !p.Results[1].OK() {
			t.Errorf("back: %+v", p.Results[0])
		}
		cancel()
		if err := <-ended; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
}

func TestPollEnds(t *testing.T) {
	items := []model.Item{word0}
	inBubble(t, server.Config{}, client.Reconnect{}, func(t *testing.T, r *rig) {
		n := 0
		err := r.s.Poll(context.Background(), items, time.Second, func(client.PollReport) {
			n++
			// report can use the session, and close it.
			if err := r.s.Do(context.Background(), read(context.Background())); err != nil {
				t.Error(err)
			}
			_ = r.s.Close()
		})
		if !errors.Is(err, client.ErrClosed) || n != 1 {
			t.Errorf("%d reports, %v", n, err)
		}
		if err := r.s.Poll(context.Background(), items, time.Second, func(client.PollReport) { t.Error("report after Close") }); !errors.Is(err, client.ErrClosed) {
			t.Error(err)
		}
	})
	// The first attempt fails: reported at once, not only when the PLC is there.
	inBubble(t, server.Config{}, client.Reconnect{}, func(t *testing.T, r *rig) {
		r.net.down.Store(true)
		ctx, cancel := context.WithCancel(context.Background())
		start := time.Now()
		err := r.s.Poll(ctx, items, time.Hour, func(p client.PollReport) {
			if time.Since(start) != 0 || !errors.Is(p.Results[0].Err(), errDown) || !errors.Is(p.Results[0].Err(), client.ErrNotSent) {
				t.Errorf("after %v: %v", time.Since(start), p.Results[0].Err())
			}
			cancel()
		})
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	// A client that may not read says so instead of polling on.
	n := newPipeNet()
	s, err := client.NewSession(client.New("plc", client.WithRackSlot(0, 2), client.WithDialer(n.dial), client.WithAllowedJobs()), client.Reconnect{})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(context.Background(), n) }()
	defer func() { _ = s.Close(); _ = srv.Close() }()
	if err := s.Poll(context.Background(), items, time.Second, func(client.PollReport) { t.Error("report") }); !errors.Is(err, client.ErrNotAllowed) {
		t.Error(err)
	}
}

func TestReadProfile(t *testing.T) {
	inBubble(t, server.Config{}, client.Reconnect{}, func(t *testing.T, r *rig) {
		ctx := context.Background()
		if p, err := r.c.ReadProfile(ctx); p != nil || !errors.Is(err, client.ErrNotConnected) {
			t.Errorf("not connected: %v, %v", p, err)
		}
		var p *client.Profile
		read := func(ctx context.Context) (err error) {
			return r.s.Do(ctx, func(c *client.Client) (err error) { p, err = c.ReadProfile(ctx); return err })
		}
		// A server without the services refuses every part, and that is a profile.
		if err := read(ctx); err != nil {
			t.Fatal(err)
		}
		if len(p.Errors) != 6 || p.Identity != nil || p.State != nil || p.Protection != nil || p.Blocks != nil || p.Diagnostics != nil || p.Connection.PDUSize != 480 {
			t.Errorf("profile of nothing: %+v", p)
		}
		if err := p.Errors[client.ProfileBlocks]; err == nil || !strings.Contains(err.Error(), "not asked for") {
			t.Errorf("blocks: %v", err)
		}
		for _, err := range []error{
			r.srv.SetIdentity(model.DeviceInfo{OrderNumber: "6ES7 315-2EH14-0AB0", ModuleName: "PLC_1"}),
			r.srv.SetCPUState(model.CPUStateStop, time.Now()),
			r.srv.SetBlocks([]server.Block{{Type: byte(model.BlockDB), Number: 7, Info: make([]byte, 78)}, {Type: byte(model.BlockOB), Number: 1, Info: make([]byte, 78)}}),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := read(ctx); err != nil {
			t.Fatal(err)
		}
		if p.Identity == nil || p.Identity.ModuleName != "PLC_1" || p.State == nil || *p.State != model.CPUStateStop || p.BlockCounts[model.BlockDB] != 1 ||
			len(p.Blocks) != 2 || p.Blocks[0].Type != model.BlockOB || p.Blocks[1].Number != 7 {
			t.Errorf("profile %+v", p)
		}
		if len(p.Errors) != 2 || p.Errors[client.ProfileProtection] == nil || p.Errors[client.ProfileDiagnostics] == nil {
			t.Errorf("errors %v", p.Errors)
		}
		// Lost at the start: the error, and no part.
		r.net.cut()
		if err := read(ctx); err == nil || p == nil || len(p.Errors) != 6 || p.Identity != nil {
			t.Errorf("lost: %+v, %v", p, err)
		}
	})
}

// The connection breaks at each request of a profile in turn: the call says so,
// what was read before stays, and every other part has the error.
func TestReadProfileCutShort(t *testing.T) {
	inBubble(t, server.Config{}, client.Reconnect{MinWait: 1, MaxWait: 1}, func(t *testing.T, r *rig) {
		zero := make([]byte, 40)
		zero[7] = 1
		for _, err := range []error{
			r.srv.SetIdentity(model.DeviceInfo{ModuleName: "PLC_1"}),
			r.srv.SetCPUState(model.CPUStateRun, time.Now()),
			r.srv.SetSZL(0x0232, 4, server.SZLList{ID: 0x0232, Index: 4, RecordSize: 40, Records: zero}),
			r.srv.SetSZL(0x00A0, 0, server.SZLList{ID: 0x00A0, RecordSize: 20, Records: zero}),
			r.srv.SetBlocks([]server.Block{{Type: byte(model.BlockDB), Number: 7, Info: make([]byte, 78)}, {Type: byte(model.BlockOB), Number: 1, Info: make([]byte, 78)}}),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
		ctx := context.Background()
		var p *client.Profile
		profile := func(c *client.Client) (err error) { p, err = c.ReadProfile(ctx); return err }
		if err := r.s.Do(ctx, profile); err != nil || p.Errors != nil || len(p.Blocks) != 2 {
			t.Fatalf("%+v, %v", p, err)
		}
		// Requests: identity 2, state, protection, counts, two lists, diagnostics.
		for n, parts := range []int{0, 0, 1, 2, 3, 4, 4, 5} {
			if err := r.s.Do(ctx, read(ctx)); err != nil { // connected
				t.Fatal(err)
			}
			r.net.left.Store(int32(n) + 1)
			err := r.s.Do(ctx, profile)
			if err == nil || p == nil || len(p.Errors) != 6-parts || p.Errors[client.ProfileDiagnostics] == nil || !errors.Is(err, p.Errors[client.ProfileDiagnostics]) {
				t.Errorf("cut at request %d: %+v, %v", n+1, p, err)
			}
			if wantBlocks := map[int]int{6: 1, 7: 2}[n]; len(p.Blocks) != wantBlocks {
				t.Errorf("cut at request %d: %d blocks", n+1, len(p.Blocks))
			}
			_ = r.s.Do(ctx, read(ctx)) // the lost connection is known now, or found here
		}
	})
}

// A PLC that stops answering is the same state as one that is gone.
func TestPollTimeout(t *testing.T) {
	var slow atomic.Bool
	cfg := server.Config{CheckReadContext: func(ctx context.Context, _ server.Item) byte {
		if slow.Load() {
			select {
			case <-time.After(10 * time.Second):
			case <-ctx.Done():
			}
		}
		return 0xFF
	}}
	inBubble(t, cfg, client.Reconnect{MaxWait: time.Second}, func(t *testing.T, r *rig) {
		r.net.down.Store(true)
		slow.Store(true)
		ctx, cancel := context.WithCancel(context.Background())
		reports := 0
		ended := make(chan error)
		go func() {
			ended <- r.s.Poll(ctx, []model.Item{word0}, time.Second, func(client.PollReport) { reports++ })
		}()
		time.Sleep(10 * time.Second)
		r.net.down.Store(false)
		time.Sleep(time.Minute)
		if st := r.s.Stats(); st.Connections < 3 {
			t.Errorf("stats %+v", st)
		}
		for r.net.left.Store(0); ; time.Sleep(time.Millisecond) { // cancel while a read waits
			if n := r.s.Stats().Connections; n > 20 {
				break
			}
		}
		synctest.Wait()
		cancel()
		if err := <-ended; !errors.Is(err, context.Canceled) || reports != 1 {
			t.Errorf("%d reports, %v", reports, err)
		}
	})
}
