// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/model"
)

// appStuckConn is a connection a Dialer returns. Once stuck is set, Read
// blocks on gate, ignoring its deadline and Close (mode "read"), or returns
// at once an error whose Is and Timeout methods block on gate (mode
// "errmethod").
type appStuckConn struct {
	net.Conn
	mode  string
	stuck atomic.Bool
	gate  chan struct{}
}

func (c *appStuckConn) Read(b []byte) (int, error) {
	if c.stuck.Load() {
		if c.mode == "read" {
			<-c.gate
			return 0, io.EOF
		}
		return 0, &appSlowErr{gate: c.gate}
	}
	return c.Conn.Read(b)
}

// appSlowErr is an error of the application's transport whose methods block.
type appSlowErr struct{ gate chan struct{} }

func (e *appSlowErr) Error() string      { return "transport failed" }
func (e *appSlowErr) Is(error) bool      { <-e.gate; return false }
func (e *appSlowErr) Timeout() bool      { <-e.gate; return false }
func (e *appSlowErr) Temporary() bool    { return false }
func (e *appSlowErr) Unwrap() error      { return nil }
func (e *appSlowErr) As(target any) bool { <-e.gate; return false }

func readDB(ctx context.Context, c *Client) <-chan error {
	done := make(chan error, 1)
	go func() {
		res, _ := c.ReadArea(ctx, model.Address{Area: model.AreaDB, DBNumber: 1, Size: 1})
		done <- res.Err()
	}()
	return done
}

// Rows C1, C11 for the connection the Dialer returned: a Read that ignores
// its deadline and Close, or an error whose methods block, holds neither
// the client's turn nor Close. The call returns within the bound of its
// context or WithTimeout plus dialerConnGrace, a call waiting for the turn
// with its own context, and once Close was called a call returns
// ErrNotConnected at once and Connect installs again. v0.25.0 ran those
// methods while the call held the turn.
func TestC1DialerConnectionMethodsDoNotHoldTheTurn(t *testing.T) {
	for _, mode := range []string{"read", "errmethod"} {
		t.Run(mode, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				gate := make(chan struct{})
				open := sync.OnceFunc(func() { close(gate) })
				t.Cleanup(open)
				peers := &pipePeers{op: answerReadsAndSZL}
				t.Cleanup(peers.wait)
				var conn *appStuckConn
				dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
					raw, err := peers.dial(ctx, network, addr)
					if err != nil {
						return nil, err
					}
					conn = &appStuckConn{Conn: raw, mode: mode, gate: gate}
					return conn, nil
				}
				c := New("plc", WithRackSlot(0, 1), WithDialer(dial), WithTimeout(time.Second))
				if err := c.Connect(context.Background()); err != nil {
					t.Fatalf("Connect: %v", err)
				}
				conn.stuck.Store(true)

				ctxA, cancelA := context.WithTimeout(context.Background(), time.Second)
				defer cancelA()
				a := readDB(ctxA, c)
				synctest.Wait()
				b := readDB(context.Background(), c)
				time.Sleep(time.Hour)
				synctest.Wait()
				var failures []string
				var waits []<-chan error // the calls that have not returned
				select {
				case err := <-a:
					t.Logf("call a: %v", err)
				default:
					waits = append(waits, a)
					failures = append(failures, "the call whose context ended after 1s (WithTimeout 1s) has not returned after 1h")
				}
				select {
				case err := <-b:
					t.Logf("call b: %v", err)
				default:
					waits = append(waits, b)
					failures = append(failures, "a call with context.Background waiting for the turn has not returned after 1h")
				}
				_ = c.Close()
				synctest.Wait()
				// After Close: "Calls made after Close return ErrNotConnected".
				afterClose := func(when string) {
					after := readDB(context.Background(), c)
					synctest.Wait()
					select {
					case err := <-after:
						if !errors.Is(err, ErrNotConnected) {
							failures = append(failures, "a call after Close "+when+" = "+err.Error()+", want ErrNotConnected")
						}
					default:
						waits = append(waits, after)
						failures = append(failures, "a call made after Close "+when+" has not returned at once, want ErrNotConnected")
					}
				}
				afterClose("once the calls returned")
				reconnect := startConnect(context.Background(), c)
				time.Sleep(time.Hour)
				synctest.Wait()
				select {
				case err := <-reconnect:
					if err != nil {
						failures = append(failures, "Connect after Close = "+err.Error())
					} else {
						// Close while a call is in the held method.
						conn.stuck.Store(true)
						held := readDB(context.Background(), c)
						synctest.Wait()
						_ = c.Close()
						afterClose("with a call in the held method")
						waits = append(waits, held)
					}
				default:
					failures = append(failures, "Connect after Close has not returned after 1h")
				}
				for _, f := range failures {
					t.Error(f)
				}
				open()
				for _, w := range waits {
					t.Logf("a call once released: %v", <-w)
				}
				_ = c.Close()
				synctest.Wait()
			})
		})
	}
}

// Rows C6, C11. The Close of the connection a replacing Connect detached
// is run like every other Close of a Dialer's connection: bounded, counted
// by AbandonedCloses, and never beside another one. v0.25.0 ran it on the
// attempt's goroutine, neither bounded nor counted.
func TestC11ReplacedConnectionCloseIsCounted(t *testing.T) {
	bubble(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open)
		d := newAppDialer(t)
		c := appClient(t, d, WithTimeout(time.Second))
		d.conn(1).closeGate = gate
		d.closeGate = gate // the connections dialled from now on
		if err := c.Connect(context.Background()); err != nil {
			t.Fatalf("replacing Connect: %v", err)
		}
		requireSession(t, c, 2)
		synctest.Wait()
		if got := c.AbandonedCloses(); got != 0 {
			t.Logf("AbandonedCloses with the replaced connection's Close held = %d", got)
		}
		_ = c.Close() // closes connection 2, whose Close is held too
		synctest.Wait()
		running := 0
		for n := int32(1); n <= 2; n++ {
			if d.closed(n) {
				running++
			}
		}
		if running > 1 {
			t.Errorf("%d Closes of the Dialer's connections run at once, want at most 1 (ErrCloseInProgress doc)", running)
		}
		if got := c.AbandonedCloses(); got != running {
			t.Errorf("AbandonedCloses = %d with %d held Closes of the Dialer's connections", got, running)
		}
		open()
		synctest.Wait()
	})
}
