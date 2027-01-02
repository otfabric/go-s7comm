// SPDX-License-Identifier: MIT

package typed

import (
	"errors"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
)

// Both ways a request can be rejected without being sent must preserve the
// error and must not record an unresolved outcome. No connection is needed.
func TestOutcomeNotSent(t *testing.T) {
	cause := errors.New("test refusal")
	for name, res := range map[string][]client.WriteResult{
		"no result": nil,
		"not sent":  {{Status: client.WriteStatusNotSent, Err: cause}},
	} {
		w := NewWriter(nil, nil)
		outcome, err := w.outcome("test", res, cause)
		if outcome != OutcomeNotSent || !errors.Is(err, cause) || len(w.Unresolved()) != 0 {
			t.Errorf("%s: %s, %v, unresolved %v", name, outcome, err, w.Unresolved())
		}
	}
}

// Synthetic results also cover acknowledgement, rejection and uncertainty.
func TestOutcomeClassification(t *testing.T) {
	cause := errors.New("test outcome")
	for _, tc := range []struct {
		status     client.WriteStatus
		want       Outcome
		err        error
		unresolved bool
	}{
		{client.WriteStatusWritten, OutcomeAcknowledged, nil, false},
		{client.WriteStatusRefused, OutcomeRefused, cause, false},
		{client.WriteStatusUnknown, OutcomeUnknown, cause, true},
	} {
		w := NewWriter(nil, nil)
		got, err := w.outcome("test", []client.WriteResult{{Status: tc.status, Err: tc.err}}, tc.err)
		if got != tc.want || !errors.Is(err, tc.err) || (len(w.Unresolved()) == 1) != tc.unresolved {
			t.Errorf("%s: %s, %v, unresolved %v", tc.status, got, err, w.Unresolved())
		}
	}
}

// The clock that Go measures with stands still while a computer sleeps, and the one on the
// wall can be set. An answer that is too old by one of them is too old.
func TestAuthorizationAge(t *testing.T) {
	const age = 10 * time.Second
	for name, tc := range map[string]struct {
		measured, wall time.Duration
		want           bool
	}{
		"just in time":            {age, age, false},
		"too late":                {age + 1, age + 1, true},
		"the computer slept":      {time.Second, time.Hour, true},
		"the wall clock set back": {age + 1, -time.Hour, true},
		"set back, and in time":   {time.Second, -time.Hour, false},
	} {
		if got := old(tc.measured, tc.wall, age); got != tc.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}
