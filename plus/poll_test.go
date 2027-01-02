// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// These are the tests of Session.Poll, on virtual time.

// everySecond is for a round that takes its time from the test.
var everySecond = PollConfig{Interval: time.Second}

// polled runs f in a bubble with a session with p, over a pipe.
func polled(t *testing.T, p *plant, f func(t *testing.T, s *Session, v []*Variable)) {
	pki() // its dates are for the real time
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		var wg sync.WaitGroup
		defer wg.Wait()
		wg.Go(func() {
			iso, err := cotp.Accept(context.Background(), server, cotp.ServerConfig{LocalSelector: []byte(remoteTSAP), MaxTPDULength: 1024})
			must(err)
			raw := newTSDUConn(iso)
			defer func() { _ = raw.Close() }()
			c := &cpu{t: t, raw: raw, stream: raw, in: wire.NewReader(raw, 1<<20)}
			c.open()
			p.serve(c)
		})
		s, err := Open(t.Context(), client, pinned())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		program, err := s.Browse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p.requests()
		f(t, s, variables(t, program, "D1.m0", "D1.m1"))
	})
}

// slower makes the CPU take a time for the request of a round that has the values.
func (p *plant) slower(round int, d time.Duration) {
	n := 0
	p.answered = func(request, payload string) string {
		if request == "1.100 1.101" {
			if n++; n == round {
				time.Sleep(d)
			}
		}
		return payload
	}
}

var errEnough = errors.New("enough")

// rounds polls until there were n rounds, and returns when each began and how many
// were left out before it. Each report takes the time that is given for it.
func rounds(t *testing.T, s *Session, v []*Variable, n int, reports ...time.Duration) (all []string) {
	t.Helper()
	start := time.Now()
	err := s.Poll(t.Context(), v, everySecond, func(r PollRound) error {
		began, missed, results := r.Began, r.Missed, r.Results
		if got := outcomes(results); got != "int16 0; int16 1" {
			t.Errorf("round %d: %s", len(all)+1, got)
		}
		all = append(all, fmt.Sprint(began.Sub(start), " ", missed))
		if len(all) <= len(reports) {
			time.Sleep(reports[len(all)-1])
		}
		if len(all) == n {
			return errEnough
		}
		return nil
	})
	if !errors.Is(err, errEnough) {
		t.Error(err)
	}
	return all
}

func TestPollRounds(t *testing.T) {
	const ms = time.Millisecond
	tests := map[string]struct {
		read    time.Duration   // what the CPU takes for the second round
		reports []time.Duration // what the reports take
		want    []string
	}{
		"in time":                       {want: []string{"0s 0", "1s 0", "2s 0", "3s 0"}},
		"a slow round":                  {read: 2500 * ms, want: []string{"0s 0", "1s 0", "4s 2", "5s 0"}},
		"a round of just an interval":   {read: 1000 * ms, want: []string{"0s 0", "1s 0", "2s 0", "3s 0"}},
		"a round a little over it":      {read: 1001 * ms, want: []string{"0s 0", "1s 0", "3s 1", "4s 0"}},
		"a round of two intervals":      {read: 2000 * ms, want: []string{"0s 0", "1s 0", "3s 1", "4s 0"}},
		"a slow report":                 {reports: []time.Duration{0, 0, 3200 * ms}, want: []string{"0s 0", "1s 0", "2s 0", "6s 3"}},
		"the round and its report slow": {read: 700 * ms, reports: []time.Duration{0, 700 * ms}, want: []string{"0s 0", "1s 0", "3s 1", "4s 0"}},
		"every report slow":             {reports: slices.Repeat([]time.Duration{1500 * ms}, 4), want: []string{"0s 0", "2s 1", "4s 1", "6s 1"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := ints(2)
			p.slower(2, tt.read)
			polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
				if got := rounds(t, s, v, len(tt.want), tt.reports...); !slices.Equal(got, tt.want) {
					t.Errorf("got %q, want %q", got, tt.want)
				}
				// A round is one Read, and nothing else is asked.
				one := append([]string{"1.100 1.101"}, described...)
				if got := p.requests(); !slices.Equal(got, slices.Repeat(one, len(tt.want))) {
					t.Errorf("requests: %q", got)
				}
			})
		})
	}
}

// What ends the polling ends it at once, and says why.
func TestPollEnds(t *testing.T) {
	never := func(p *plant) { p.slower(2, time.Hour) }
	tests := map[string]struct {
		plant func(p *plant)
		end   func(s *Session, cancel func())
		after time.Duration
		want  error
		open  bool // the session is open after it
	}{
		"ctx between two rounds":     {end: func(_ *Session, cancel func()) { cancel() }, after: 1500 * time.Millisecond, want: context.Canceled, open: true},
		"ctx in a round":             {plant: never, end: func(_ *Session, cancel func()) { cancel() }, after: 1500 * time.Millisecond, want: context.Canceled, open: true},
		"Close between two rounds":   {end: func(s *Session, _ func()) { _ = s.Close() }, after: 1500 * time.Millisecond, want: ErrClosed},
		"Close in a round":           {plant: never, end: func(s *Session, _ func()) { go func() { _ = s.Close() }() }, after: 1500 * time.Millisecond, want: ErrClosed},
		"a lost connection":          {end: func(s *Session, _ func()) { _ = s.transport.Close() }, after: 1500 * time.Millisecond, want: ErrDisconnected},
		"a CPU that does not answer": {plant: never, end: func(*Session, func()) {}, after: 11 * time.Second, want: context.DeadlineExceeded, open: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := ints(2)
			if tt.plant != nil {
				tt.plant(p)
			}
			polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				start, n := time.Now(), 0
				var took time.Duration
				var err error
				done := make(chan struct{})
				go func() {
					defer close(done)
					err = s.Poll(ctx, v, everySecond, func(r PollRound) error {
						results := r.Results
						if n++; len(results) != len(v) {
							t.Errorf("round %d is reported with %d outcomes", n, len(results))
						}
						return nil
					})
					took = time.Since(start)
				}()
				time.Sleep(tt.after)
				tt.end(s, cancel)
				<-done
				// Close waits for CloseTimeout before it gives up on the CPU.
				limit := tt.after
				if tt.plant != nil && !tt.open {
					limit += 2 * time.Second
				}
				if !errors.Is(err, tt.want) || took > limit || n == 0 {
					t.Errorf("ended after %v and %d rounds with %v; want %v", took, n, err, tt.want)
				}
				if open := s.Err() == nil; open != tt.open {
					t.Errorf("the session: %v", s.Err())
				}
			})
		})
	}
}

// A CPU that does not even take the request of a round ends the session, as it does for
// Browse: nothing can follow a request that may be half written.
func TestPollRequestNotTaken(t *testing.T) {
	p := ints(2)
	var deaf atomic.Bool
	p.replied = func() {
		if log := p.requests(); deaf.Load() && slices.Contains(log, described[len(described)-1]) { // the last one of a round
			time.Sleep(time.Hour)
		}
	}
	polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
		deaf.Store(true)
		n, start := 0, time.Now()
		err := s.Poll(t.Context(), v, PollConfig{Interval: time.Second, RoundTimeout: 2 * time.Second}, func(r PollRound) error {
			if n++; n > 1 || outcomes(r.Results) != "int16 0; int16 1" {
				t.Errorf("round %d: %s", n, outcomes(r.Results))
			}
			return nil
		})
		if n != 1 || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrDisconnected) || s.Err() != errHalfWritten {
			t.Errorf("%d rounds, %v; the session: %v", n, err, s.Err())
		}
		if took := time.Since(start); took != time.Second+2*time.Second+writeGrace {
			t.Errorf("took %v", took)
		}
	})
}

// The number of the rounds that were left out does not overflow, also not where an int has
// 32 bits, and the next round is in time.
func TestPollMissedMany(t *testing.T) {
	p := ints(2)
	polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
		var all []PollRound
		start := time.Now()
		err := s.Poll(t.Context(), v, PollConfig{Interval: 7}, func(r PollRound) error {
			if all = append(all, r); len(all) == 3 {
				return errEnough
			}
			time.Sleep([]time.Duration{time.Hour, 20}[len(all)-1])
			return nil
		})
		if !errors.Is(err, errEnough) || len(all) != 3 || all[1].Missed != math.MaxInt32 || all[2].Missed != 2 {
			t.Fatalf("%v, %+v", err, all)
		}
		hour := (time.Hour + 6) / 7 * 7 // the first time that is due after it
		if second, third := all[1].Began.Sub(start), all[2].Began.Sub(start); second != hour || third != hour+21 {
			t.Errorf("%v and %v", second, third)
		}
	})
}

// After ErrStale the caller decides. Nothing is browsed or opened again.
func TestPollStale(t *testing.T) {
	p := ints(2)
	polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
		n := 0
		err := s.Poll(t.Context(), v, everySecond, func(r PollRound) error {
			results := r.Results
			if n++; n == 2 {
				p.change(func() { p.types[typeOfBlock][0].id, p.types[typeOfBlock][1].id = 101, 100 })
			}
			if n == 3 {
				if results[0].Value != nil || results[1].Value != nil {
					t.Error(outcomes(results))
				}
				return results[0].Err
			}
			return nil
		})
		if !errors.Is(err, ErrStale) || n != 3 || s.Err() != nil {
			t.Error(n, err, s.Err())
		}
		if log := p.requests(); slices.Contains(log, fmt.Sprintf("%08x", wire.ProgramID)) {
			t.Errorf("requests: %q", log)
		}
	})
}

// The time of a round, or the session, ends while Read asks for the access level. The
// round has outcomes by then: the application gets them, ErrStale included, and the
// error of Poll has why it ended and what the application said.
func TestPollOutcomesWithAnError(t *testing.T) {
	for name, want := range map[string]error{"time": context.DeadlineExceeded, "connection": ErrDisconnected} {
		for _, says := range []error{nil, errEnough} {
			t.Run(fmt.Sprint(name, " ", says), func(t *testing.T) {
				p := ints(2)
				polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
					p.change(func() {
						p.names[1] = "Other"
						delete(p.values, "1.101")
						p.answered = func(request, payload string) string {
							if request == "level" {
								if name == "connection" {
									_ = s.transport.Close()
								}
								time.Sleep(time.Minute)
							}
							return payload
						}
					})
					var got []Result
					n := 0
					err := s.Poll(t.Context(), v, everySecond, func(r PollRound) error {
						results := r.Results
						n++
						got = results
						return says
					})
					if n != 1 || len(got) != 2 || !errors.Is(got[0].Err, ErrStale) || !isRefusal(got[1].Err) {
						t.Errorf("%d reports, %s", n, outcomes(got))
					}
					if !errors.Is(err, want) || !isRefusal(err) || errors.Is(err, errEnough) != (says != nil) {
						t.Error(err)
					}
				})
			})
		}
	}
}

// Known limit: it is no subscription. A value that changes and changes back
// between two rounds is not seen, and nothing tells of it.
func TestPollLimitationChangeBetweenRounds(t *testing.T) {
	p := ints(2)
	polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
		set := func(value string) { p.change(func() { p.values["1.100"] = value }) }
		time.AfterFunc(1200*time.Millisecond, func() { set("00070063") })
		time.AfterFunc(1800*time.Millisecond, func() { set("00070000") })
		if got := rounds(t, s, v, 4); !slices.Equal(got, []string{"0s 0", "1s 0", "2s 0", "3s 0"}) {
			t.Errorf("%q", got)
		}
	})
}

// Known limit: Read is no less a Read when it is repeated. The program is changed
// before the values of a round and changed back before the end of its check.
func TestPollLimitationChangedBackInARound(t *testing.T) {
	p := ints(2)
	polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
		n := 0
		p.change(func() {
			p.answered = func(request, payload string) string {
				if request == "1.100 1.101" {
					if n++; n == 2 {
						return "00 01 0007 0063 02 0007 0063 00 00 05 00000000"
					}
				}
				return payload
			}
		})
		var got []string
		err := s.Poll(t.Context(), v, everySecond, func(r PollRound) error {
			results := r.Results
			if got = append(got, outcomes(results)); len(got) == 3 {
				return errEnough
			}
			return nil
		})
		if want := []string{"int16 0; int16 1", "int16 99; int16 99", "int16 0; int16 1"}; !errors.Is(err, errEnough) || !slices.Equal(got, want) {
			t.Errorf("%q, %v", got, err)
		}
	})
}

// Other calls use the session while it is polled. Each value depends on its
// address, so the reply to another request would be seen.
func TestPollBesideOthers(t *testing.T) {
	p := ints(2)
	p.answered = func(_, payload string) string {
		time.Sleep(10 * time.Millisecond)
		return payload
	}
	polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
		var wg sync.WaitGroup
		var stop atomic.Bool
		for i := range 4 {
			wg.Go(func() {
				for !stop.Load() {
					ctx, cancel := context.WithTimeout(t.Context(), time.Duration(rand.IntN(400))*time.Millisecond)
					results, err := s.Read(ctx, v[i%2])
					cancel()
					if err != nil {
						if !errors.Is(err, context.DeadlineExceeded) {
							t.Error(err)
						}
					} else if got := outcomes(results); got != fmt.Sprintf("int16 %d", i%2) {
						t.Error(got)
					}
					time.Sleep(time.Millisecond)
				}
			})
		}
		// They delay the rounds, and none is left out.
		if got := rounds(t, s, v, 20); got[19] != "19s 0" {
			t.Errorf("%q", got)
		}
		stop.Store(true)
		wg.Wait()
	})
}

// What cannot be polled is refused, and nothing is sent. A time limit that is given
// holds, and the session is open after it.
func TestPollConfig(t *testing.T) {
	p := ints(2)
	polled(t, p, func(t *testing.T, s *Session, v []*Variable) {
		never := func(PollRound) error { t.Error("a round"); return nil }
		for name, err := range map[string]error{
			"no interval":         s.Poll(t.Context(), v, PollConfig{}, never),
			"a negative interval": s.Poll(t.Context(), v, PollConfig{Interval: -1}, never),
			"a negative limit":    s.Poll(t.Context(), v, PollConfig{Interval: 1, RoundTimeout: -1}, never),
			"no variable":         s.Poll(t.Context(), nil, everySecond, never),
			"no function":         s.Poll(t.Context(), v, everySecond, nil),
		} {
			if !errors.Is(err, ErrConfig) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if log := p.requests(); len(log) != 0 {
			t.Errorf("requests: %q", log)
		}
		p.change(func() { p.slower(1, 4*time.Second) })
		start := time.Now()
		err := s.Poll(t.Context(), v, PollConfig{Interval: time.Second, RoundTimeout: 3 * time.Second}, never)
		if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took != 3*time.Second || s.Err() != nil {
			t.Errorf("%v after %v, session %v", err, took, s.Err())
		}
	})
}

// The error of report is returned as it is, the list of the variables is that of the
// beginning, and report may use the session.
func TestPollReport(t *testing.T) {
	polled(t, ints(2), func(t *testing.T, s *Session, v []*Variable) {
		n := 0
		err := s.Poll(t.Context(), v, everySecond, func(r PollRound) error {
			if got := outcomes(r.Results); got != "int16 0; int16 1" {
				t.Errorf("round %d: %s", n, got)
			}
			if n++; n == 3 {
				return errEnough
			}
			v[0] = nil
			r.Results[0] = Result{}
			if results, err := s.Read(t.Context(), v[1]); err != nil || outcomes(results) != "int16 1" {
				t.Error(results, err)
			}
			return nil
		})
		if err != errEnough || n != 3 {
			t.Errorf("%v after %d rounds", err, n)
		}
	})
}
