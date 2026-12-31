// SPDX-License-Identifier: MIT

package project

import "testing"

// A distance that is too far is not multiplied, so it cannot get small again, however many
// bits an int has.
func TestTimes(t *testing.T) {
	for _, c := range []struct {
		step Offset
		low  int
		high int
		want Offset
	}{
		{1, 0, maxBlockBits - 1, maxBlockBits},
		{1, 0, maxBlockBits, tooFar},
		{maxBlockBits / 2, -1, 0, maxBlockBits},
		{maxBlockBits/2 + 1, -1, 0, tooFar},
		{tooFar, 0, 0, tooFar},
		{tooFar, 0, 65535, tooFar},
	} {
		if got := times(c.step, Dimension{Low: c.low, High: c.high}); got != c.want {
			t.Errorf("%d times %d..%d: %d, want %d", c.step, c.low, c.high, got, c.want)
		}
	}
}
