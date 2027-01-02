// SPDX-License-Identifier: MIT

package typed

import "time"

// HoldTurn takes the turn of a Writer, and returns what gives it back.
func HoldTurn(w *Writer) (release func()) {
	w.turn <- struct{}{}
	return func() { <-w.turn }
}

// SetAge changes how long an authorization holds.
func SetAge(w *Writer, d time.Duration) { w.age = d }

// Age returns it.
func Age(w *Writer) time.Duration { return w.age }
