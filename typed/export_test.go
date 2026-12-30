// SPDX-License-Identifier: MIT

package typed

// HoldTurn takes the turn of a Writer, and returns what gives it back.
func HoldTurn(w *Writer) (release func()) {
	w.turn <- struct{}{}
	return func() { <-w.turn }
}
