// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"testing"

	"github.com/otfabric/go-s7comm/wire"
)

// The decisions of the connect path that only a race between Close, the
// end of a Connect's context and an attempt reaches, each checked directly.

// A Close between the start of a Connect and its taking the connect slot:
// the attempt does not start, and the slot is given back.
func TestStartAttemptAfterCloseGivesTheSlotBack(t *testing.T) {
	c := New("plc")
	gen := c.closeGen
	_ = c.Close()
	if err := c.connectSlot.lock(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	a := c.startAttempt(context.Background(), gen, 0, 1, false)
	if err := <-a.result; !errors.Is(err, ErrClosed) {
		t.Errorf("the attempt's outcome = %v, want ErrClosed", err)
	}
	if !connectSlotFree(c) || c.attempt != nil {
		t.Error("the slot was kept, or an attempt was recorded")
	}
}

// A Connect whose context ends just after its attempt installed the
// session returns nil: the Connect succeeded. One that ends before marks the
// attempt abandoned and returns its error.
func TestAbandonAfterInstall(t *testing.T) {
	c := New("plc")
	installed := &connectAttempt{installed: true, cancel: func() {}}
	if err := c.abandon(installed, context.Canceled); err != nil {
		t.Errorf("abandon of an installed attempt = %v, want nil", err)
	}
	running := &connectAttempt{cancel: func() {}}
	if err := c.abandon(running, context.Canceled); !errors.Is(err, context.Canceled) || !running.abandoned {
		t.Errorf("abandon = %v, abandoned %v; want context.Canceled and abandoned", err, running.abandoned)
	}
}

// An attempt that failed matches ErrClosed when Close was called since its
// Connect started, and not otherwise.
func TestAttemptErrorAfterClose(t *testing.T) {
	c := New("plc")
	a := &connectAttempt{gen: c.closeGen}
	errDial := errors.New("dial failed")
	if err := c.attemptError(a, errDial); err != errDial {
		t.Errorf("before Close: %v", err)
	}
	if err := c.attemptError(a, nil); err != nil {
		t.Errorf("success: %v", err)
	}
	_ = c.Close()
	if err := c.attemptError(a, errDial); !errors.Is(err, ErrClosed) || !errors.Is(err, errDial) {
		t.Errorf("after Close: %v, want ErrClosed and the dial error", err)
	}
	if err := c.attemptError(a, ErrClosed); err != ErrClosed {
		t.Errorf("ErrClosed itself: %v", err)
	}
}

// install installs nothing for an attempt whose Connect started before a
// Close, or whose Connect has returned, and leaves the session as it was.
func TestInstallRefusesAStaleAttempt(t *testing.T) {
	c := New("plc")
	s := session{setup: &wire.SetupCommResponse{PDUSize: 240}}
	closed := &connectAttempt{gen: c.closeGen}
	_ = c.Close()
	if err := c.install(context.Background(), closed, s); !errors.Is(err, ErrClosed) || closed.installed {
		t.Errorf("install after Close = %v, installed %v", err, closed.installed)
	}
	abandoned := &connectAttempt{gen: c.closeGen, abandoned: true}
	if err := c.install(context.Background(), abandoned, s); !errors.Is(err, context.Canceled) || abandoned.installed {
		t.Errorf("install of an abandoned attempt = %v, installed %v", err, abandoned.installed)
	}
	if c.PDUSize() != 0 {
		t.Errorf("PDU size %d, want no session", c.PDUSize())
	}
}
