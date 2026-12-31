// SPDX-License-Identifier: MIT

package twin

import (
	"bytes"
	"runtime"
	"strconv"
)

// goroutine returns the number of the goroutine that calls it, as the first line of its
// stack trace has it: "goroutine 7 [running]:". It is used for one thing: a function of the
// program that calls Close or Flush would otherwise wait for itself.
func goroutine() uint64 {
	var b [64]byte
	fields := bytes.Fields(b[:runtime.Stack(b[:], false)])
	n, _ := strconv.ParseUint(string(fields[1]), 10, 64)
	return n
}
