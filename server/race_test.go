// SPDX-License-Identifier: MIT

//go:build race

package server

// raceAllocs is what the race detector adds to a Read Var job (measured with
// go1.27.4 at 753a4c7 and now: 7 instead of 6).
const raceAllocs = 1
