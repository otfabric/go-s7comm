// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"testing"
)

// The command itself is tested in the packages plus and internal/report. This is that main
// calls it with its arguments, and ends with what it returns.
func TestCommand(t *testing.T) {
	args, null := os.Args, func() *os.File {
		f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}()
	stderr := os.Stderr
	defer func() { os.Args, exit, os.Stderr = args, os.Exit, stderr; _ = null.Close() }()
	os.Stderr = null
	code := -1
	exit = func(c int) { code = c }
	for want, arg := range map[int]string{0: "-h", 2: "-address"} {
		os.Args = []string{"plus-report", arg}
		if main(); code != want {
			t.Errorf("%s ends with %d, want %d", arg, code, want)
		}
	}
}
