// SPDX-License-Identifier: MIT

package plus_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

const (
	// Nothing says how often a CPU can be asked. Begin with a long interval,
	// look at how long a round takes, and see "Polling" in the README for the
	// number of requests in it.
	interval = time.Second
	// Without a limit, a CPU that does not answer holds a round for as long as
	// the connection lasts.
	roundLimit = 10 * time.Second
)

// poll reads the variables every interval, the first time at once, and gives
// report each round: when it began, how many were left out before it, and the
// outcome for each variable. It ends with the error of report, of ctx, of Read or
// of the session. An error of Read can come with outcomes, such as plus.ErrStale for
// one variable: report gets them before poll ends, and both errors are returned.
//
// report runs between two rounds, so there is never more than one round. When a
// round and its report take longer than the interval, the rounds that were due
// meanwhile are left out, and not made up for.
func poll(ctx context.Context, session *plus.Session, variables []*plus.Variable, report func(began time.Time, missed int, results []plus.Result) error) error {
	due, missed := time.Now(), 0
	for {
		began := time.Now()
		round, cancel := context.WithTimeout(ctx, roundLimit)
		results, err := session.Read(round, variables...)
		cancel()
		if err != nil && results == nil {
			return err
		}
		if err := errors.Join(err, report(began, missed, results)); err != nil {
			return err
		}
		due, missed = due.Add(interval), 0
		if late := time.Since(due); late > 0 {
			missed = int((late + interval - 1) / interval)
			due = due.Add(time.Duration(missed) * interval)
		}
		select {
		case <-time.After(time.Until(due)):
		case <-ctx.Done():
			return ctx.Err()
		case <-session.Done():
			return session.Err()
		}
	}
}

// Read some variables again and again, until the program is interrupted, the
// session ends, or the program of the CPU has changed.
func ExampleSession_Read_poll() {
	var session *plus.Session      // from plus.Dial
	var variables []*plus.Variable // from Program.Variable

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := poll(ctx, session, variables, func(began time.Time, missed int, results []plus.Result) error {
		if missed > 0 {
			fmt.Println(missed, "rounds left out: the interval is too short")
		}
		for i, r := range results {
			switch {
			case errors.Is(r.Err, plus.ErrStale):
				return r.Err // browse again, and take new variables
			case r.Err != nil:
				fmt.Printf("%s %s: %v\n", began.Format(time.TimeOnly), variables[i].Name(), r.Err)
			default:
				fmt.Printf("%s %s = %v\n", began.Format(time.TimeOnly), variables[i].Name(), r.Value)
			}
		}
		return nil
	})
	log.Println("the polling ended:", err)
}
