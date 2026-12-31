// SPDX-License-Identifier: MIT

package twin

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"testing"
	"time"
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

// The numbers of each form have one digest on every processor. arm64 has an instruction that
// adds a product without rounding it first, and Go uses it where a product is not converted
// to float64: then a digest is another one there. amd64 does not notice that.
func TestNumbersAreTheSameEverywhere(t *testing.T) {
	number := func(i, n int) float64 { return float64(random(uint64(i), uint64(n))*200) - 100 }
	for form, want := range map[string]string{
		"ramp": "57d33fb4f46a191d", "counter": "3fb211975a7649ee", "sine": "043851757bc3c1bc", "noise": "ab2c32bf295d8510",
	} {
		sum := sha256.New()
		for i := range 200 {
			a, b := number(i, 0), number(i, 1)
			text := map[string]string{
				"ramp":    fmt.Sprintf(`"from": %v, "to": %v, "over": "%dns"`, a, b, 1000+i),
				"counter": fmt.Sprintf(`"from": %v, "to": %v, "step": %v, "every": "13ns"`, a, b, (b-a)/123.4),
				"sine":    fmt.Sprintf(`"min": %v, "max": %v, "period": "%dns"`, min(a, b), max(a, b), 1000+i),
				"noise":   fmt.Sprintf(`"min": %v, "max": %v, "every": "7ns", "seed": %d`, min(a, b), max(a, b), i),
			}[form]
			s, err := ParseScenario(fmt.Appendf(nil, `{"version": 1, "signals": [{"symbol": "a", "form": %q, %s}]}`, form, text), ScenarioLimits{})
			if err != nil {
				t.Fatal(err)
			}
			for at := range time.Duration(1000) {
				_ = binary.Write(sum, binary.BigEndian, s.signals[0].wave(at))
			}
		}
		if got := fmt.Sprintf("%x", sum.Sum(nil)[:8]); got != want {
			t.Errorf("%s: %s, want %s", form, got, want)
		}
	}
}
