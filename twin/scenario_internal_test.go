// SPDX-License-Identifier: MIT

package twin

import (
	"math"
	"testing"
)

func TestSine(t *testing.T) {
	// The product is rounded before math.Sin, to 4e-16 for the second half of the circle.
	for i := range 1 << 16 {
		part := float64(i) / (1 << 16)
		if got, want := sine(part), math.Sin(2*math.Pi*part); math.Abs(got-want) > 1e-15 {
			t.Errorf("sine(%v) = %v, want %v", part, got, want)
		}
	}
	if sine(0) != 0 || sine(0.5) != 0 || math.Abs(sine(0.25)-1) > 2e-16 || sine(0.75) != -sine(0.25) {
		t.Error("not zero at a half, or not one at a quarter")
	}
}
