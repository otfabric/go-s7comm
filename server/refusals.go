// SPDX-License-Identifier: MIT

package server

import (
	"net"
	"sync"
)

// refusals counts the connections Serve closes on accept at the bound of
// the connections in their handshake, and reports them off the accept loop.
// The goroutine that closed the refused connection only counts the
// refusal and wakes the reporter, a goroutine the server starts at the
// first refusal and Close stops: Serve never runs application code
// (Config.Logger, Config.OnConnection, the connection's methods) for a
// refusal.
//
// The server has two: one delivers what was counted since its previous
// report as one ConnectionEvent (Count, and the Peer of the last refusal),
// the other as one Warn log line, so that neither consumer holds back the
// other (policy 1.11, OBS-R03). While a reporter is inside the
// application's code, further refusals are counted and reported together
// once it returns. mu is never held across application code.
type refusals struct {
	mu      sync.Mutex
	total   uint64   // refusals since New
	pending int      // counted, not reported yet
	last    net.Addr // remote address of the last refusal
	started bool     // the reporter goroutine was started
	stopped bool     // Close stopped the reporter: nothing more is reported
	inApp   bool     // the reporter is running application code
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
}

func newRefusals() *refusals {
	return &refusals{wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
}

// count records one refusal from remote and wakes the reporter, starting
// it at the first refusal. It does not block and runs no application code.
func (r *refusals) count(remote net.Addr, report func(n int, last net.Addr)) {
	r.mu.Lock()
	r.total++
	r.pending++
	r.last = remote
	start := !r.started && !r.stopped
	r.started = r.started || start
	r.mu.Unlock()
	if start {
		go r.run(report)
	}
	select {
	case r.wake <- struct{}{}:
	default: // a wake-up is pending already: the reporter takes this one too
	}
}

// run is the reporter: it reports what was counted at each wake-up, until
// Close.
func (r *refusals) run(report func(n int, last net.Addr)) {
	defer close(r.done)
	for {
		select {
		case <-r.stop:
			return
		case <-r.wake:
		}
		if !r.deliver(report) {
			return
		}
	}
}

// deliver reports the refusals counted and not reported yet. It returns
// false when Close stopped the reporter: then it reports nothing more. A
// report that panics is recovered by report itself; one that ends the
// goroutine (runtime.Goexit) ends the reporter: refusals are still counted
// (Server.HandshakeRefusals), and no further one is reported.
func (r *refusals) deliver(report func(n int, last net.Addr)) bool {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return false
	}
	n, last := r.pending, r.last
	r.pending, r.last = 0, nil
	if n == 0 {
		r.mu.Unlock()
		return true
	}
	r.inApp = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.inApp = false
		r.mu.Unlock()
	}()
	report(n, last)
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.stopped
}

// close stops the reporter. It waits for the reporter to end unless the
// reporter is running application code: that call is not waited for, and
// once it returns the reporter ends and reports nothing more.
func (r *refusals) close() {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	started, inApp := r.started, r.inApp
	r.mu.Unlock()
	close(r.stop)
	if started && !inApp {
		<-r.done
	}
}

// running reports whether the reporter goroutine was started and has not
// ended.
func (r *refusals) running() bool {
	r.mu.Lock()
	started := r.started
	r.mu.Unlock()
	if !started {
		return false
	}
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

// totalCount returns the refusals counted since New.
func (r *refusals) totalCount() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
}
