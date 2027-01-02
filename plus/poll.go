// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// DefaultRoundTimeout is the limit for a round of Poll when PollConfig has none.
const DefaultRoundTimeout = 10 * time.Second

// PollConfig says how Poll polls.
type PollConfig struct {
	// Interval is the time from the beginning of a round to that of the next one. It
	// has to be given: nothing says how often a CPU can be asked. Begin with a second
	// or more, and look at how long a round takes.
	Interval time.Duration
	// RoundTimeout is the limit for the Read of a round, DefaultRoundTimeout when it is
	// 0. Without one, a CPU that does not answer would hold a round for as long as the
	// connection lasts.
	RoundTimeout time.Duration
}

// PollRound is one round of Poll.
type PollRound struct {
	// Began is when the round began. The values came after that.
	Began time.Time
	// Missed is the number of rounds that were due before this one and were left out,
	// because the round before and its report took longer than the interval. It is
	// 2,147,483,647 at most.
	Missed int
	// Results has the outcome for each variable, in their order. It is the receiver's.
	Results []Result
}

// Poll reads the variables again and again, the first time at once, and calls report
// with every round, whether a value changed or not. A round is one Read, with all that
// is written there.
//
// This is polling by the application, and no subscription in the CPU: a value that
// changes and changes back between two rounds is not seen. Each round asks the CPU for
// the names and types again, as every Read does. The README says how many requests that
// takes.
//
// There is one round at a time. report runs between two rounds, on the goroutine of the
// call, and may use the session. When a round and its report take longer than the
// interval, the rounds that were due meanwhile are left out and counted in
// PollRound.Missed, and not made up for.
//
// Poll ends with the first of these, and returns it: the error of report, as it is; the
// error of Read, which is that of the session, of ctx or of the time limit of a round;
// and between two rounds the error of ctx, or that of Session.Err when the session ends.
// It never returns nil. An error of Read can come with results: report gets them before
// Poll ends, and both errors are returned. After the time limit of a round the session
// is still open, unless the CPU did not even take the request: when that is still being
// written 0.1 s after the limit, the session ends, as is written for Browse. The error
// then matches ErrDisconnected too. Session.Err says whether the session has ended.
//
// Poll does not open a session again and does not browse again. An error in the results
// does not end it. After ErrStale the values of that variable do not come back: return
// the error from report, browse, and poll with new variables. Stop polling a variable
// that is always refused as well: it costs more requests in every round.
//
// The error matches ErrConfig, and nothing was sent, when config has no interval or a
// negative time, when there is no variable, and when report is nil.
func (s *Session) Poll(ctx context.Context, variables []*Variable, config PollConfig, report func(PollRound) error) error {
	switch {
	case config.Interval <= 0:
		return fmt.Errorf("s7commplus: poll: %w: the interval %v", ErrConfig, config.Interval)
	case config.RoundTimeout < 0:
		return fmt.Errorf("s7commplus: poll: %w: the time limit %v", ErrConfig, config.RoundTimeout)
	case len(variables) == 0:
		return fmt.Errorf("s7commplus: poll: %w: no variables", ErrConfig)
	case report == nil:
		return fmt.Errorf("s7commplus: poll: %w: no function to report to", ErrConfig)
	}
	interval, limit := config.Interval, config.RoundTimeout
	if limit == 0 {
		limit = DefaultRoundTimeout
	}
	variables = slices.Clone(variables)
	due, missed := time.Now(), 0
	for {
		began := time.Now()
		round, cancel := context.WithTimeout(ctx, limit)
		results, err := s.Read(round, variables...)
		cancel()
		if err != nil && results == nil {
			return err
		}
		if reported := report(PollRound{Began: began, Missed: missed, Results: results}); err != nil {
			return errors.Join(err, reported)
		} else if reported != nil {
			return reported
		}
		due, missed = due.Add(interval), 0
		if late := time.Since(due); late > 0 {
			n := (late-1)/interval + 1
			missed = int(min(n, math.MaxInt32)) // an int may have 32 bits
			due = due.Add(n * interval)
		}
		select {
		case <-time.After(time.Until(due)):
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Done():
			return s.Err()
		}
	}
}
