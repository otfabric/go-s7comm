// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/model"
)

// The Closes of the connections a Dialer returns are counted by the client
// across its Connects (policy 1.10, CONC-R01/R02; rows C6, C11). Close and
// a failed call wait for such a Close at most the bound of WithTimeout; one
// that has not returned then is counted in AbandonedCloses, and no session
// is installed while it runs, so they do not accumulate.

// C6, C11. Close and Connect repeated while the Close of every connection
// is held: one Close runs, counted; each Connect waits for it at most the
// bound and returns ErrCloseInProgress without dialling. Released, nothing
// is left and Connect succeeds.
func TestC6RepeatedCloseTimeoutsDoNotAccumulate(t *testing.T) {
	bubble(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open)
		d := newAppDialer(t)
		d.closeGate = gate
		c := appClient(t, d, WithTimeout(time.Second))
		base := newBubbleBaseline()
		for i := range 5 {
			start := time.Now()
			err := c.Close()
			if i == 0 && (!errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second) {
				t.Errorf("Close = %v after %v, want context.DeadlineExceeded after 1s", err, time.Since(start))
			}
			if i > 0 && (err != nil || time.Since(start) != 0) {
				t.Errorf("Close %d = %v after %v, want nil at once: no session", i, err, time.Since(start))
			}
			start = time.Now()
			if err := c.Connect(context.Background()); !errors.Is(err, ErrCloseInProgress) || time.Since(start) != time.Second {
				t.Errorf("Connect %d = %v after %v, want ErrCloseInProgress after 1s", i, err, time.Since(start))
			}
			synctest.Wait()
			base.requireOnlyApplication(t, 1, fmt.Sprintf("after %d cycles", i+1))
			if got := c.AbandonedCloses(); got != 1 {
				t.Errorf("AbandonedCloses after %d cycles = %d, want 1", i+1, got)
			}
			if n := d.dials.Load(); n != 1 {
				t.Errorf("after %d cycles: %d dials, want 1", i+1, n)
			}
		}
		open()
		synctest.Wait()
		base.requireOnlyApplication(t, 0, "after the release")
		if got := c.AbandonedCloses(); got != 0 {
			t.Errorf("AbandonedCloses after the release = %d, want 0", got)
		}
		if err := c.Connect(context.Background()); err != nil {
			t.Fatalf("Connect after the release: %v", err)
		}
		requireSession(t, c, 2)
	})
}

// C6. A Connect that waits for a held Close dials once that Close returns
// within the bound; it ends with its context, or with Close, before then.
func TestAConnectWaitsForACloseInProgress(t *testing.T) {
	for _, end := range []string{"returned", "context", "Close"} {
		t.Run(end, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				gate := make(chan struct{})
				open := sync.OnceFunc(func() { close(gate) })
				t.Cleanup(open)
				d := newAppDialer(t)
				d.closeGate = gate
				c := appClient(t, d, WithTimeout(time.Hour))
				closed := make(chan error, 1)
				go func() { closed <- c.Close() }()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				synctest.Wait()
				connected := startConnect(ctx, c)
				synctest.Wait()
				switch end {
				case "returned":
					notYet(t, connected, "Connect while the Close of the previous connection is held")
					open()
					if err := <-connected; err != nil {
						t.Errorf("Connect once the Close returned = %v", err)
					}
					requireSession(t, c, 2)
				case "context":
					cancel()
					if err := <-connected; !errors.Is(err, context.Canceled) {
						t.Errorf("Connect = %v, want context.Canceled", err)
					}
				default:
					if err := c.Close(); err != nil {
						t.Errorf("a second Close: %v", err)
					}
					if err := <-connected; !errors.Is(err, ErrClosed) {
						t.Errorf("Connect = %v, want ErrClosed", err)
					}
				}
				open()
				if err := <-closed; err != nil {
					t.Errorf("the first Close: %v", err)
				}
			})
		})
	}
}

// C6. A Connect that replaces a session, during whose dial a failed call
// ends the session in place with a held Close: the new session is not
// installed (ErrCloseInProgress), its connection is closed, and the held
// Close stays the only one.
func TestAReplacementIsNotInstalledWhileACloseRuns(t *testing.T) {
	bubble(t, func(t *testing.T) {
		gate := make(chan struct{})
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open)
		arrived, stop := make(chan struct{}, 1), make(chan struct{})
		d := newAppDialer(t, 2)
		t.Cleanup(func() { close(stop) }) // before the peers are waited for
		d.op = func(uint16, []byte) []byte {
			arrived <- struct{}{}
			<-stop
			return nil
		}
		c := appClient(t, d, WithTimeout(time.Second))
		d.conn(1).closeGate = gate
		reconnect := startConnect(context.Background(), c)
		<-d.held
		ctx, cancel := context.WithCancel(context.Background())
		read := make(chan error, 1)
		go func() {
			res, _ := c.ReadArea(ctx, model.Address{Area: model.AreaDB, DBNumber: 1, Size: 1})
			read <- res.Err()
		}()
		<-arrived
		cancel()
		if err := <-read; !errors.Is(err, context.Canceled) {
			t.Errorf("the cancelled read = %v, want context.Canceled", err)
		}
		if got := c.AbandonedCloses(); got != 1 {
			t.Errorf("AbandonedCloses = %d, want 1", got)
		}
		d.release()
		if err := <-reconnect; !errors.Is(err, ErrCloseInProgress) {
			t.Errorf("the replacing Connect = %v, want ErrCloseInProgress", err)
		}
		synctest.Wait()
		if !d.closed(2) {
			t.Error("the connection of the refused replacement is open")
		}
		requireDisconnected(t, c)
		open()
		synctest.Wait()
		if got := c.AbandonedCloses(); got != 0 {
			t.Errorf("AbandonedCloses after the release = %d, want 0", got)
		}
	})
}
