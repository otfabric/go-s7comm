// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// The application's listener and connections are closed with no lock of
// the server held (policy 1.8, requirement 1; C1): a Close of theirs that
// blocks holds only the Close that called it. Real time with bounded waits:
// the failure looked for is a goroutine blocked on the server's mutex,
// which a synctest bubble does not see as blocked.

// heldCloseListener is a pipe listener whose first Close is held.
type heldCloseListener struct {
	*pipeListener
	once    sync.Once
	entered chan struct{}
	gate    chan struct{}
}

func (l *heldCloseListener) Close() error {
	held := false
	l.once.Do(func() { held = true })
	if held {
		close(l.entered)
		<-l.gate
	}
	return l.pipeListener.Close()
}

// C1. While the listener's Close is held inside Server.Close, the server's
// other methods return: AbandonedCallbacks, a second Close, Read and Write.
func TestAHeldListenerCloseHoldsOnlyClose(t *testing.T) {
	srv, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.RegisterDB(1, make([]byte, 4), AreaOptions{}); err != nil {
		t.Fatal(err)
	}
	ln := &heldCloseListener{pipeListener: newPipeListener(), entered: make(chan struct{}), gate: make(chan struct{})}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(context.Background(), ln) }()
	// Serve is running once a connection can be handed to it.
	ln.dial(t)

	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	<-ln.entered
	within := func(name string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { f(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Errorf("%s is blocked while the listener's Close is held: the server holds its lock across it", name)
		}
	}
	within("AbandonedCallbacks", func() { _ = srv.AbandonedCallbacks() })
	within("a second Close", func() {
		if err := srv.Close(); err != nil {
			t.Errorf("a second Close: %v", err)
		}
	})
	within("Write", func() { _ = srv.Write(AreaDB, 1, 0, []byte{1}) })
	close(ln.gate)
	if err := <-closed; err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := <-served; !errors.Is(err, ErrServerClosed) {
		t.Errorf("Serve = %v, want ErrServerClosed", err)
	}
}
