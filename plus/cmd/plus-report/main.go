// SPDX-License-Identifier: MIT

// Command plus-report prints what a report about module plus and a real controller needs.
// It only reads, and prints no names, addresses or values. It is NOT for a controller in
// production: only for one that you are allowed to test, and that controls nothing.
//
//	go run github.com/otfabric/go-s7comm/plus/cmd/plus-report@latest -address 192.0.2.10 -ca authority.pem
//
// With -pin and the SHA-256 of the certificate of the CPU in place of -ca. What to do with
// the output is in the README, under "Reports from a controller".
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/otfabric/go-s7comm/plus/internal/report"
)

var exit = os.Exit // a test calls main

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := report.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	exit(code)
}
