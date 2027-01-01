// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"
)

// Reconnect says how long a Session waits before it connects again: MinWait
// after a connection was lost or could not be made, twice as long after each
// further time, up to MaxWait. Each wait is shortened by a random part, at most
// half of it, so that many clients of one PLC do not come back together. The
// waits start again at MinWait after an operation that left its connection in
// place.
type Reconnect struct {
	MinWait time.Duration // 1 s when 0
	MaxWait time.Duration // 30 s when 0, or MinWait when that is longer
}

// Session connects a Client again when there is something to do and no
// connection. It has no goroutine of its own: nothing is sent, and no lost
// connection is noticed, between two calls.
//
// A Session repeats nothing. After a lost connection the error of the operation
// says what is known about it: ErrOutcomeUnknown (a write that was sent, and no
// answer says what became of it) or ErrNotSent. What to do then is the application's
// decision; reading the values back is the usual way to find out.
//
// The new connection need not reach the same PLC (see Client.Connect). An
// application for which that matters checks it in its operation, for example
// with Client.Identify when SessionStats.Connections has changed.
//
// Its methods can be called from several goroutines. Operations run one at a
// time, so no connection is replaced while one runs. Calls of the Client outside
// the Session are possible and get no such promise.
type Session struct {
	c    *Client
	wait Reconnect
	turn requestLock
	ctx  context.Context // ended by Close
	end  context.CancelFunc

	// Guarded by turn.
	next    time.Duration // the next wait
	retryAt time.Time     // no attempt before; zero when none has to wait
	lastErr error         // why there is no connection

	mu    sync.Mutex
	stats SessionStats
}

// SessionStats counts what a Session did.
type SessionStats struct {
	Connections    uint64 // connections made
	FailedAttempts uint64 // attempts to connect that failed
}

// NewSession returns a session of c, which may be connected or not. It sends
// nothing. The session uses the options of c; WithTimeout bounds each attempt to
// connect.
func NewSession(c *Client, r Reconnect) (*Session, error) {
	if c == nil {
		return nil, &ValidationError{Message: "session without a client"}
	}
	if r.MinWait == 0 {
		r.MinWait = time.Second
	}
	if r.MaxWait == 0 {
		r.MaxWait = max(30*time.Second, r.MinWait)
	}
	if r.MinWait < 0 || r.MaxWait < r.MinWait {
		return nil, &ValidationError{Message: fmt.Sprintf("reconnect waits from %v to %v", r.MinWait, r.MaxWait)}
	}
	s := &Session{c: c, wait: r}
	s.ctx, s.end = context.WithCancel(context.Background())
	return s, nil
}

// Do runs op once, with a connected client, and returns its error. Without a
// connection it first connects, and goes on trying until ctx ends: give ctx a
// deadline to bound that. When no connection could be made, op did not run, and
// the error matches ErrNotSent, the error of ctx and that of the last attempt.
//
// op must give its calls a context itself, and must not call Do of the same
// session: that waits for op to end. When the connection is lost while op runs,
// its further calls return ErrNotConnected; the next Do connects again.
func (s *Session) Do(ctx context.Context, op func(*Client) error) error {
	return s.do(ctx, true, op)
}

// do runs op. With persist false it makes at most one attempt to connect, and
// none while the wait after the last one runs.
func (s *Session) do(ctx context.Context, persist bool, op func(*Client) error) error {
	if s.ctx.Err() != nil {
		return notRun(ErrClosed)
	}
	if err := s.turn.lock(ctx, s.ctx.Done()); err != nil {
		return notRun(err)
	}
	defer s.turn.unlock()
	if err := s.connect(ctx, persist); err != nil {
		return notRun(err)
	}
	defer func() { // also when op panics
		if s.c.connected() {
			s.next = 0
		} else {
			s.lost(ErrNotConnected)
		}
	}()
	return op(s.c)
}

func notRun(err error) error { return fmt.Errorf("%w: %w", ErrNotSent, err) }

// lost notes why there is no connection, and when to try the next one.
func (s *Session) lost(err error) {
	d := max(s.next, s.wait.MinWait)
	if s.next = s.wait.MaxWait; d < s.wait.MaxWait/2 {
		s.next = 2 * d
	}
	s.retryAt, s.lastErr = time.Now().Add(d-rand.N(d/2+1)), err
}

// connect returns nil with a connection in place. The caller holds the turn. An
// attempt that ctx cut off counts as a failed one, so that calls with short
// deadlines do not try more often than Reconnect allows.
func (s *Session) connect(ctx context.Context, persist bool) error {
	both, cancel := context.WithCancel(ctx) // Close ends it too
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()

	for !s.c.connected() {
		if d := time.Until(s.retryAt); d > 0 {
			if !persist {
				return s.lastErr
			}
			t := time.NewTimer(d)
			select {
			case <-t.C:
			case <-both.Done():
				t.Stop()
				if s.ctx.Err() != nil {
					return ErrClosed
				}
				return fmt.Errorf("%w: %w", ctx.Err(), s.lastErr)
			}
		}
		err := s.c.Connect(both)
		if s.ctx.Err() != nil {
			_ = s.c.Close() // it may have been made after Close closed the client
			return ErrClosed
		}
		if err == nil {
			s.count(func(st *SessionStats) { st.Connections++ })
			continue
		}
		if _, invalid := errors.AsType[*ValidationError](err); invalid || errors.Is(err, ErrInDialer) {
			return err // trying again changes nothing
		}
		s.count(func(st *SessionStats) { st.FailedAttempts++ })
		s.lost(err)
	}
	return nil
}

func (s *Session) count(f func(*SessionStats)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.stats)
}

// Stats returns what the session did up to now.
func (s *Session) Stats() SessionStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Close ends the session and closes the connection of its client. A call in
// flight ends as Client.Close describes; calls of the session after it return an
// error that matches ErrClosed. Close does not wait for an operation to return,
// and it can be called from one.
func (s *Session) Close() error {
	s.end()
	return s.c.Close()
}

// connected reports whether a session is in place, as far as the client knows.
func (c *Client) connected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.conn != nil
}
