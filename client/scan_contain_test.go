// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/wire"
)

// The scan helpers run the application's Dialer, and the connection it
// returns, on goroutines of their own (policy 1.8, failure semantics; C10).
// Application code there that panics or ends its goroutine
// (runtime.Goexit) fails its candidate only: the call returns, every other
// candidate is scanned, and the process goes on. The peers are in-memory
// pipes (pipePeers); the package's goleak check finds no goroutine left.

// scanFailures are the two abnormal ends of application code.
var scanFailures = []struct {
	name string
	fail func()
	want string // in the candidate's error
}{
	{"panic", func() { panic("dialer failed") }, "application code panicked: dialer failed"},
	{"Goexit", runtime.Goexit, "application code ended its goroutine"},
}

// failingWriteConn is a connection whose n-th Write runs fail.
type failingWriteConn struct {
	net.Conn
	n      int32
	writes atomic.Int32
	fail   func()
}

func (c *failingWriteConn) Write(b []byte) (int, error) {
	if c.writes.Add(1) == c.n {
		c.fail()
	}
	return c.Conn.Write(b)
}

// failingDialer dials peers, except for the address bad: there it runs
// fail at once (n 0), or returns a connection whose n-th Write runs fail.
func failingDialer(peers *pipePeers, bad string, n int32, fail func()) Dialer {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != bad {
			return peers.dial(ctx, network, addr)
		}
		if n == 0 {
			fail()
		}
		raw, err := peers.dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &failingWriteConn{Conn: raw, n: n, fail: fail}, nil
	}
}

// C10. Discover: the host whose Dialer fails is not S7 (Connect returns the
// failure as an error); the other host is found by the same worker.
func TestDiscoverContainsAFailingDialer(t *testing.T) {
	for _, f := range scanFailures {
		t.Run(f.name, func(t *testing.T) {
			peers := &pipePeers{}
			t.Cleanup(peers.wait)
			results, err := Discover(context.Background(), "192.0.2.0/30",
				WithDiscoverRackSlotRange(0, 0, 1, 1),
				WithDiscoverParallel(1),
				WithDiscoverDialer(failingDialer(peers, "192.0.2.1:102", 0, f.fail)),
			)
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			if len(results) != 2 {
				t.Fatalf("results = %+v, want 2", results)
			}
			if r := results[0]; r.IP != "192.0.2.1" || r.IsS7 || r.Error == "" {
				t.Errorf("the failing host: %+v, want not S7 with an error", r)
			}
			if r := results[1]; r.IP != "192.0.2.2" || !r.IsS7 {
				t.Errorf("the other host: %+v, want S7", r)
			}
		})
	}
}

// C10. ProbeRackSlots: a candidate whose application code fails at a stage
// gets that stage's failure status and the error; the others are probed.
func TestProbeRackSlotsContainsFailingApplicationCode(t *testing.T) {
	for _, stage := range []struct {
		name   string
		n      int32 // 0: the Dialer; else the n-th Write of its connection
		strict bool
		stage  ProbeStage
		status ProbeStatus
	}{
		{"tcp", 0, false, ProbeStageTCP, StatusUnreachable},
		{"cotp", 1, false, ProbeStageCOTP, StatusTCPOnly},
		{"setup", 2, false, ProbeStageSetup, StatusCOTPOnly},
		{"query", 3, true, ProbeStageQuery, StatusValidConnect},
	} {
		for _, f := range scanFailures {
			t.Run(stage.name+"/"+f.name, func(t *testing.T) {
				peers := &pipePeers{op: func(uint16, []byte) []byte { return nil }} // a follow-up ends the connection
				t.Cleanup(peers.wait)
				var dials atomic.Int32
				inner := failingDialer(peers, "plc:102", stage.n, f.fail)
				dialer := func(ctx context.Context, network, addr string) (net.Conn, error) {
					if dials.Add(1) == 1 {
						return inner(ctx, network, addr)
					}
					return peers.dial(ctx, network, addr)
				}
				res, err := ProbeRackSlots(context.Background(), RackSlotProbeRequest{
					Address: "plc", Port: 102, RackMin: 0, RackMax: 0, SlotMin: 1, SlotMax: 2,
					Parallelism: 1, Strict: stage.strict, Dialer: dialer,
				})
				if err != nil {
					t.Fatalf("ProbeRackSlots: %v", err)
				}
				if len(res.Candidates) != 2 {
					t.Fatalf("candidates = %+v, want 2", res.Candidates)
				}
				c := res.Candidates[0]
				if c.Stage != stage.stage || c.Status != stage.status || !strings.Contains(c.Error, f.want) {
					t.Errorf("the failing candidate: stage %s status %s error %q, want %s, %s, %q", c.Stage, c.Status, c.Error, stage.stage, stage.status, f.want)
				}
				if c := res.Candidates[1]; c.Status == "" || strings.Contains(c.Error, "application code") {
					t.Errorf("the other candidate: %+v, want it probed", c)
				}
			})
		}
	}
}

// C10. CompareRead: the candidate whose Dialer fails gets a failed result
// with the failure; the other is read.
func TestCompareReadContainsAFailingDialer(t *testing.T) {
	for _, f := range scanFailures {
		t.Run(f.name, func(t *testing.T) {
			peers := &pipePeers{op: func(ref uint16, _ []byte) []byte { return buildReadVarResponse(ref, 8, []byte{7}) }}
			t.Cleanup(peers.wait)
			var dials atomic.Int32
			dialer := func(ctx context.Context, network, addr string) (net.Conn, error) {
				if dials.Add(1) == 1 {
					f.fail()
				}
				return peers.dial(ctx, network, addr)
			}
			out, err := CompareRead(context.Background(), CompareReadRequest{
				Address: "plc", Candidates: []RackSlot{{0, 1}, {0, 2}}, Area: model.AreaDB, DBNumber: 1, Size: 1,
				Parallelism: 1, Dialer: dialer,
			})
			if err != nil {
				t.Fatalf("CompareRead: %v", err)
			}
			if r := out.ByCandidate[0].Result; r.OK() || !strings.Contains(r.Message, f.want) {
				t.Errorf("the failing candidate: %+v, want failed with %q", r, f.want)
			}
			if r := out.ByCandidate[1].Result; !r.OK() {
				t.Errorf("the other candidate: %+v, want read", r)
			}
		})
	}
}

// C10. A connection from the Dialer that panics or ends its goroutine
// during Connect's S7 setup is closed: Connect returns the failure as an
// error, and no connection is left open.
func TestConnectClosesAConnectionThatPanicsInSetup(t *testing.T) {
	for _, f := range scanFailures {
		t.Run(f.name, func(t *testing.T) {
			peers := &pipePeers{}
			t.Cleanup(peers.wait)
			c := New("plc", WithRackSlot(0, 1), WithDialer(failingDialer(peers, "plc:102", 2, f.fail)))
			if err := c.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), f.want) {
				t.Errorf("Connect = %v, want the connection's failure %q", err, f.want)
			}
			waitConnectIdle(t, c)
			ended := make(chan struct{})
			go func() { peers.wg.Wait(); close(ended) }()
			select {
			case <-ended:
			case <-time.After(2 * time.Second):
				t.Error("the connection whose setup failed was left open: its peer still serves it")
			}
			requireDisconnected(t, c)
		})
	}
}

// A candidate that connects but whose read is refused before it is sent (a
// DB number past the S7ANY range, which CompareRead does not check) is
// reported as failed, with its connection closed.
func TestCompareReadReportsARefusedRead(t *testing.T) {
	peers := &pipePeers{}
	t.Cleanup(peers.wait)
	out, err := CompareRead(context.Background(), CompareReadRequest{
		Address: "plc", Candidates: []RackSlot{{0, 1}}, Area: model.AreaDB, DBNumber: wire.MaxS7AnyDBNumber + 1, Size: 1,
		Parallelism: 1, Dialer: peers.dial,
	})
	if err != nil {
		t.Fatalf("CompareRead: %v", err)
	}
	if r := out.ByCandidate[0].Result; r.OK() || !strings.Contains(r.Message, "DB number") {
		t.Errorf("the candidate: %+v, want failed with the read's error", r)
	}
}
