// SPDX-License-Identifier: MIT

package server

import (
	"net"
	"sync"
)

// maxNotices is the number of lines about listeners that wait for the
// notices goroutine at most; one more is dropped and counted.
const maxNotices = 16

// notices writes the Logger's line about each listener Serve starts on,
// on a goroutine of the server, so that Serve does not wait for the
// Logger. Serve queues the listener and wakes the goroutine, which the
// server starts at the first line and Close stops. At most maxNotices
// lines wait: past that, a line is dropped and counted, as are those still
// queued at Close. mu is never held across application code.
type notices struct {
	announce func(ln net.Listener)

	mu      sync.Mutex
	queue   []net.Listener // listeners whose line waits
	dropped uint64         // lines dropped: the queue was full, or Close came first
	started bool           // the goroutine was started
	stopped bool           // Close stopped the goroutine: nothing more is written
	ended   bool           // the goroutine ended: a Logger ended it (runtime.Goexit), or Close
	inApp   bool           // the goroutine is running application code
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
}

func newNotices(announce func(ln net.Listener)) *notices {
	return &notices{announce: announce, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
}

// add queues the line about ln, or drops and counts it when maxNotices
// wait already, or the goroutine has ended or Close has stopped it. It does
// not block and runs no application code.
func (n *notices) add(ln net.Listener) {
	n.mu.Lock()
	if n.stopped || n.ended || len(n.queue) >= maxNotices {
		n.dropped++
		n.mu.Unlock()
		return
	}
	n.queue = append(n.queue, ln)
	start := !n.started
	n.started = true
	n.mu.Unlock()
	if start {
		go n.run()
	}
	select {
	case n.wake <- struct{}{}:
	default: // a wake-up is pending already: it takes this line too
	}
}

// run writes the lines queued at each wake-up, until Close. When it ends,
// also because a Logger ended the goroutine, the lines still queued are
// dropped and counted, and so are those added later.
func (n *notices) run() {
	defer close(n.done)
	defer func() {
		n.mu.Lock()
		n.ended = true
		n.dropped += uint64(len(n.queue))
		n.queue = nil
		n.mu.Unlock()
	}()
	for {
		select {
		case <-n.stop:
			return
		case <-n.wake:
		}
		if !n.deliver() {
			return
		}
	}
}

// deliver writes the lines queued. It returns false when Close stopped the
// goroutine: then it writes nothing more, and counts the lines it did not
// write as dropped. A line whose Logger panics is recovered by announce
// itself; one that ends the goroutine (runtime.Goexit) ends it: the lines
// after it are dropped and counted then, as are those queued later (run).
func (n *notices) deliver() bool {
	n.mu.Lock()
	queue := n.queue
	n.queue = nil
	n.inApp = len(queue) > 0
	n.mu.Unlock()
	written := 0 // lines whose Logger returned
	stopped := false
	defer func() {
		n.mu.Lock()
		n.inApp = false
		if !stopped && written < len(queue) {
			// A Logger ended the goroutine: the lines after its own are
			// dropped.
			n.dropped += uint64(len(queue) - written - 1)
		}
		n.mu.Unlock()
	}()
	for i, ln := range queue {
		n.mu.Lock()
		stopped = n.stopped
		if stopped {
			n.dropped += uint64(len(queue) - i)
		}
		n.mu.Unlock()
		if stopped {
			return false
		}
		n.announce(ln)
		written++
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return !n.stopped
}

// close stops the goroutine, and counts the lines still queued as dropped.
// It waits for the goroutine to end unless it is running application
// code: that call is not waited for, and once it returns the goroutine
// ends and writes nothing more.
func (n *notices) close() {
	n.mu.Lock()
	if n.stopped {
		n.mu.Unlock()
		return
	}
	n.stopped = true
	n.dropped += uint64(len(n.queue))
	n.queue = nil
	started, inApp := n.started, n.inApp
	n.mu.Unlock()
	close(n.stop)
	if started && !inApp {
		<-n.done
	}
}

// running reports whether the goroutine was started and has not ended.
func (n *notices) running() bool {
	n.mu.Lock()
	started := n.started
	n.mu.Unlock()
	if !started {
		return false
	}
	select {
	case <-n.done:
		return false
	default:
		return true
	}
}

// droppedCount returns the lines dropped since New.
func (n *notices) droppedCount() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dropped
}
