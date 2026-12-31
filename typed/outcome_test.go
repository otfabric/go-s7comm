// SPDX-License-Identifier: MIT

package typed

import (
	"errors"
	"testing"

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
