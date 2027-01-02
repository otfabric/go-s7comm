//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
)

// next returns the next update, and nothing when none comes in a time in which the server
// looks at the values many times.
func next(t *testing.T, sub *plus.Subscription, wait time.Duration) (plus.Update, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	return sub.Next(ctx)
}

func tell(t *testing.T, server *testserver.Server, signal, until string) {
	t.Helper()
	testserver.Docker(t, "kill", "--signal="+signal, server.Container)
	for start := time.Now(); !strings.Contains(server.Log(t), until); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("the server does not change")
		}
	}
}

// The first values of every type, what the server changes, and the end: that of one
// subscription, and after that the change of the program for the other one.
func TestSubscribe(t *testing.T) {
	p, s, server := browse(t)
	config := plus.SubscribeConfig{Cycle: 100 * time.Millisecond, CheckInterval: time.Second}
	sub, err := s.Subscribe(t.Context(), config, variables(t, p, "DB10", names...)...)
	if err != nil {
		t.Fatal(err)
	}
	first, err := next(t, sub, 10*time.Second)
	if err != nil || len(first.Changes) != len(names) || first.Missed != 0 || first.Dropped != 0 {
		t.Fatalf("%+v, %v", first, err)
	}
	for i, c := range first.Changes {
		if target, ok := known[i].(error); ok && errors.Is(c.Err, target) && c.Value == nil {
			continue
		}
		if c.Index != i || c.Variable.Name() != "DB10."+names[i] || c.Value != known[i] || c.Err != nil {
			t.Errorf("%d %s: %v, %v; want %v", c.Index, c.Variable.Name(), c.Value, c.Err, known[i])
		}
	}
	if update, err := next(t, sub, 2500*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) { // with two checks
		t.Errorf("%+v, %v", update, err)
	}

	config.CheckInterval = time.Hour // what comes is checked without it
	other, err := s.Subscribe(t.Context(), config, variables(t, p, "DB10", "Int", "Bool0", "Bool1")...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next(t, other, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	tell(t, server, "USR2", "values changed")
	changes := func(sub *plus.Subscription, want ...string) {
		t.Helper()
		var got []string // the server changes one after the other, so it can be more than one update
		for len(got) < len(want) {
			update, err := next(t, sub, 10*time.Second)
			if err != nil || update.Missed != 0 {
				t.Fatalf("%q, %+v, %v", got, update, err)
			}
			for _, c := range update.Changes {
				got = append(got, fmt.Sprintf("%d %s %v %v", c.Index, c.Variable.Name(), c.Value, c.Err))
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	changes(sub, "16 DB10.String bye <nil>", "4 DB10.Int 4321 <nil>")
	changes(other, "0 DB10.Int 4321 <nil>")

	if err := sub.Close(); err != nil {
		t.Error(err)
	}
	if _, err := sub.Next(t.Context()); !errors.Is(err, plus.ErrSubscriptionClosed) {
		t.Error(err)
	}

	// Two members get each other's number, and the server sends their values, which come under
	// the wrong names. None of them is given.
	tell(t, server, "USR1", "members changed")
	update, err := next(t, other, 10*time.Second)
	lost := (*plus.LostError)(nil)
	if !errors.Is(err, plus.ErrStale) || !errors.As(err, &lost) || lost.Changes == 0 {
		t.Errorf("%+v, %v", update, err)
	}
	t.Log(err)
	if err := other.Close(); err != nil {
		t.Error(err)
	}
}

// What the server refuses: a value of one variable, and then of all.
func TestSubscribeRefused(t *testing.T) {
	p, s, _ := browse(t, "S7PLUS_TYPES="+recording(t, "types_scalars_and_arrays"), "S7PLUS_BLOCKS=41=92000029")
	good, bad := variables(t, p, "DB41", "aInt[-2]"), variables(t, p, "DB41", "aBool[8]")
	sub, err := s.Subscribe(t.Context(), plus.SubscribeConfig{}, bad[0], good[0])
	if err != nil {
		t.Fatal(err)
	}
	update, err := next(t, sub, 10*time.Second)
	refused := (*plus.RefusedError)(nil)
	if err != nil || len(update.Changes) != 2 || !errors.As(update.Changes[0].Err, &refused) || update.Changes[1].Value != int16(-2) {
		t.Errorf("%+v, %v", update, err)
	}
	if err := sub.Close(); err != nil {
		t.Error(err)
	}
	if sub, err := s.Subscribe(t.Context(), plus.SubscribeConfig{}, bad...); sub != nil || !errors.As(err, &refused) {
		t.Errorf("%v", err)
	}
	if sub, err = s.Subscribe(t.Context(), plus.SubscribeConfig{}, good...); err != nil { // the session goes on
		t.Fatal(err)
	}
	if err := sub.Close(); err != nil {
		t.Error(err)
	}
}
