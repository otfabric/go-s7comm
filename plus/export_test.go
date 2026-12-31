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

// ReportExample is the function describe in example_report_test.go, for the same reason.
var ReportExample func(ctx context.Context, out io.Writer, session *Session)
