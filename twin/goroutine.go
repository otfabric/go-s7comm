// SPDX-License-Identifier: MIT

package twin

import (
	"bytes"
	"runtime"
	"strconv"
)

// goroutine returns the number of the goroutine that calls it. It is used for one thing: a
// function of the program that calls Close, Flush or Do would otherwise wait for itself.
func goroutine() uint64 {
	var b [64]byte
	return numberOf(b[:runtime.Stack(b[:], false)])
}

// numberOf reads the first line of a stack trace: "goroutine 7 [running]:". It returns 0 when
// that is something else, as another release of Go may have it. No goroutine has that number.
func numberOf(stack []byte) uint64 {
	rest, ok := bytes.CutPrefix(stack, []byte("goroutine "))
	digits, _, _ := bytes.Cut(rest, []byte(" "))
	n, err := strconv.ParseUint(string(digits), 10, 64)
	if !ok || err != nil {
		return 0
	}
	return n
}

// same reports whether two numbers are of one goroutine. One that could not be read is that
// of none: a function that waits for itself then does so until its context ends, and nobody
// is told that something has ended that has not.
func same(a, b uint64) bool { return a == b && a != 0 }
