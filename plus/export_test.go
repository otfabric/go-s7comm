// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"io"
	"time"
)

// PollExample is the function poll in example_poll_test.go. That file is in
// package plus_test, so that it shows what a caller writes, and the CPU that
// it is tested with is in this package.
var PollExample func(ctx context.Context, session *Session, variables []*Variable, report func(began time.Time, missed int, results []Result) error) error

// Report is Run of internal/report, which cannot be imported in this package: it imports it.
var Report func(ctx context.Context, args []string, out, notes io.Writer) int
