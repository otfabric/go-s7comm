// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"io"
)

// Report is Run of internal/report, which cannot be imported in this package: it imports it.
var Report func(ctx context.Context, args []string, out, notes io.Writer) int
