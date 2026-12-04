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
	"github.com/otfabric/go-s7comm/wire"
)

// Application code and the client's turn (policy 1.8, CONC-R01 and
// CONC-R02). The tests run in a testing/synctest bubble over pipePeers: a
// callback is held on a gate the test opens, synctest.Wait returns once
// every goroutine is blocked, and nothing sleeps. When a test ends, the
// bubble requires every goroutine to have returned: the held callback, once
// released, and any goroutine of the client.

// C1 and C11. A Dialer that ignores its context blocks the Connect that
// runs it, which holds the turn. Close does not wait for it: Close returns,
// and every call that waits for its turn behind that Connect, a second
// Connect included, returns ErrClosed (a read: status transport-error) at
// once, without sending anything, while the Dialer is still held. Released
// afterwards, the Dialer's Connect returns ErrClosed and installs nothing.
func TestCloseEndsACallWaitingBehindADialer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peers, requests := readWritePipePeers(t)
		gate, held := make(chan struct{}), make(chan struct{})
		var dials atomic.Int32
		c := New("plc", WithRackSlot(0, 1), WithDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dials.Add(1) == 2 {
				close(held)
				<-gate // ignores ctx, which Close ends
			}
			return peers.dial(ctx, network, addr)
		}))
		if err := c.Connect(context.Background()); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		released := false
		release := func() {
			if !released {
				released = true
				close(gate)
			}
		}
		t.Cleanup(release)

		reconnect := make(chan error, 1)
		go func() { reconnect <- c.Connect(context.Background()) }()
		<-held

		type result struct {
			name   string
			status ReadStatus
			err    error
		}
		waiters := make(chan result, len(oneRequestCalls)+1)
		for _, tc := range oneRequestCalls {
			go func() {
				status, err := tc.call(context.Background(), c)
				waiters <- result{tc.name, status, err}
			}()
		}
		go func() { waiters <- result{"Connect", "", c.Connect(context.Background())} }()
		synctest.Wait() // every call waits for its turn behind the held Dialer
		select {
		case r := <-waiters:
			t.Fatalf("%s returned %v before Close", r.name, r.err)
		default:
		}

		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		synctest.Wait()
		for range len(oneRequestCalls) + 1 {
			select {
			case r := <-waiters:
				if !errors.Is(r.err, ErrClosed) {
					t.Errorf("%s: err = %v, want ErrClosed", r.name, r.err)
				}
				if r.status != "" && r.status != ReadStatusTransportErr {
					t.Errorf("%s: status %s, want transport-error", r.name, r.status)
				}
			default:
				t.Fatal("a call waiting for its turn behind the held Dialer did not return when Close was called")
			}
		}
		select {
		case err := <-reconnect:
			t.Fatalf("the Connect that runs the held Dialer returned %v", err)
		default:
		}

		release()
		if err := <-reconnect; !errors.Is(err, ErrClosed) {
			t.Errorf("Connect of the released Dialer: err = %v, want ErrClosed", err)
		}
		if n := requests.Load(); n != 0 {
			t.Errorf("the peer received %d requests, want 0", n)
		}
		requireDisconnected(t, c)
	})
}

// Close wakes only the calls that wait for their turn when it is called: a
// call made after Close returns ErrNotConnected, not ErrClosed, also after a
// second Close, and after Connect the client works again.
func TestACallAfterCloseIsNotEndedByIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peers, _ := readWritePipePeers(t)
		c := pipeClient(t, peers)
		for range 2 {
			if err := c.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if _, err := c.GetCPUState(context.Background()); !errors.Is(err, ErrNotConnected) || errors.Is(err, ErrClosed) {
				t.Errorf("call after Close: err = %v, want ErrNotConnected alone", err)
			}
		}
		if err := c.Connect(context.Background()); err != nil {
			t.Fatalf("Connect after Close: %v", err)
		}
		if st, err := c.GetCPUState(context.Background()); err != nil || st != model.CPUStateRun {
			t.Errorf("call after a new Connect = %v, %v; want RUN", st, err)
		}
	})
}

// gatedLogger holds its first Debug call until gate is closed, and reports
// on held that it is held.
type gatedLogger struct {
	gate, held chan struct{}
	calls      atomic.Int32
}

func (l *gatedLogger) Debug(string, ...any) {
	if l.calls.Add(1) == 1 {
		close(l.held)
		<-l.gate
	}
}
func (l *gatedLogger) Info(string, ...any)  {}
func (l *gatedLogger) Error(string, ...any) {}

// C1. The Logger of UploadBlock's cleanup runs after the upload gave its turn
// back: while it is held, another call of the client is answered, and Close
// returns. Released, UploadBlock returns its block.
func TestABlockedLoggerDoesNotHoldTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peers := &pipePeers{op: uploadPeer}
		t.Cleanup(peers.wait)
		logger := &gatedLogger{gate: make(chan struct{}), held: make(chan struct{})}
		c := pipeClient(t, peers, WithLogger(logger))
		released := false
		release := func() {
			if !released {
				released = true
				close(logger.gate)
			}
		}
		t.Cleanup(release)

		type upload struct {
			block *model.BlockData
			err   error
		}
		done := make(chan upload, 1)
		go func() {
			block, err := c.UploadBlock(context.Background(), model.BlockDB, 1)
			done <- upload{block, err}
		}()
		<-logger.held

		call := make(chan error, 1)
		go func() {
			st, err := c.GetCPUState(context.Background())
			if err == nil && st != model.CPUStateRun {
				err = errors.New("state is not RUN")
			}
			call <- err
		}()
		synctest.Wait()
		select {
		case err := <-call:
			if err != nil {
				t.Errorf("call while the Logger is held: %v", err)
			}
		default:
			t.Error("a call waits for the turn while the Logger of UploadBlock is held")
		}
		if err := c.Close(); err != nil {
			t.Errorf("Close while the Logger is held: %v", err)
		}

		release()
		if got := <-done; got.err != nil || got.block == nil || len(got.block.Data) != 4 {
			t.Errorf("UploadBlock = %+v, %v; want the block of 4 bytes", got.block, got.err)
		}
		requireDisconnected(t, c)
	})
}

// operatingLogger calls an operation of its client from its first Debug
// call and reports the outcome on result.
type operatingLogger struct {
	c      *Client
	result chan error
	calls  atomic.Int32
}

func (l *operatingLogger) Debug(string, ...any) {
	if l.calls.Add(1) != 1 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	st, err := l.c.GetCPUState(ctx)
	if err == nil && st != model.CPUStateRun {
		err = errors.New("state is not RUN")
	}
	l.result <- err
}
func (l *operatingLogger) Info(string, ...any)  {}
func (l *operatingLogger) Error(string, ...any) {}

// C2. A Logger may call an operation of its own client: the Logger of
// UploadBlock's cleanup runs with the turn given back, so the operation is
// answered at once instead of waiting for the call that logs.
func TestALoggerMayCallAnOperationOfItsClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peers := &pipePeers{op: uploadPeer}
		t.Cleanup(peers.wait)
		logger := &operatingLogger{result: make(chan error, 1)}
		c := pipeClient(t, peers, WithLogger(logger))
		logger.c = c
		start := time.Now()
		block, err := c.UploadBlock(context.Background(), model.BlockDB, 1)
		if err != nil || block == nil || len(block.Data) != 4 {
			t.Errorf("UploadBlock = %+v, %v; want the block of 4 bytes", block, err)
		}
		if err := <-logger.result; err != nil {
			t.Errorf("operation from the Logger: %v", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("the operation from the Logger returned after %v, want at once", elapsed)
		}
	})
}

// debugLogger sends the format of each Debug call.
type debugLogger struct{ debug chan string }

func (l *debugLogger) Debug(msg string, _ ...any) { l.debug <- msg }
func (l *debugLogger) Info(string, ...any)        {}
func (l *debugLogger) Error(string, ...any)       {}

// The cleanup of UploadBlock logs whether its end-upload was sent: a peer
// that ends the connection at the end-upload makes it fail, and the block
// is returned all the same.
func TestUploadCleanupLogsItsOutcome(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  bool
		want string
	}{
		{"sent", true, "upload cleanup: end-upload sent"},
		{"failed", false, "upload cleanup: end-upload failed (best-effort): %v"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peers := &pipePeers{op: func(ref uint16, req []byte) []byte {
					if req[wire.S7HeaderSize] == wire.FuncUploadEnd && !tc.end {
						return nil // ends the connection
					}
					return uploadPeer(ref, req)
				}}
				t.Cleanup(peers.wait)
				logger := &debugLogger{debug: make(chan string, 1)}
				c := pipeClient(t, peers, WithLogger(logger))
				block, err := c.UploadBlock(context.Background(), model.BlockDB, 1)
				if err != nil || block == nil || len(block.Data) != 4 {
					t.Errorf("UploadBlock = %+v, %v; want the block of 4 bytes", block, err)
				}
				select {
				case got := <-logger.debug:
					if got != tc.want {
						t.Errorf("logged %q, want %q", got, tc.want)
					}
				default:
					t.Error("the cleanup logged nothing")
				}
			})
		})
	}
}
