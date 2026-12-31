// SPDX-License-Identifier: MIT

package plus_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

// describe writes what a report from a controller needs: how the CPU names itself, its
// access level, how many blocks of each class and tags it listed, and each reason why
// something is missing. It writes no names and no values of the project. The error of a
// connection that was lost can have an address in it: take that out before you send it.
//
// It browses once, with a request for each data block and each type, and reads no value.
func describe(ctx context.Context, out io.Writer, session *plus.Session) {
	info := session.Info()
	_, _ = fmt.Fprintf(out, "CPU: %q\n%s, certificate checked: %t\n", info.Device, tls.VersionName(info.TLSVersion), info.CertificateChecked)
	access, err := session.Access(ctx)
	_, _ = fmt.Fprintf(out, "access level: %s, number %d, error: %v\n", access, access.Number, err)

	began := time.Now()
	program, err := session.Browse(ctx)
	_, _ = fmt.Fprintf(out, "browsed in %s, error: %v\n", time.Since(began).Round(time.Millisecond), err)
	if program == nil {
		return
	}
	count, reasons, seen := map[string]int{}, map[string]int{}, map[*plus.Type]bool{}
	reason := func(err error) {
		if err != nil {
			reasons[err.Error()]++
		}
	}
	var walk func(*plus.Type)
	walk = func(t *plus.Type) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		for _, m := range t.Members {
			reason(m.Err)
			walk(m.Struct)
		}
	}
	for _, block := range program.Blocks {
		count[block.Class.String()]++
		reason(block.Err)
		walk(block.Type)
	}
	for _, area := range program.Areas {
		if area.Type != nil {
			count["tag of "+area.Name] += len(area.Type.Members)
		}
		reason(area.Err)
		walk(area.Type)
	}
	for _, what := range slices.Sorted(maps.Keys(count)) {
		_, _ = fmt.Fprintf(out, "listed: %d × %s\n", count[what], what)
	}
	for _, text := range slices.Sorted(maps.Keys(reasons)) {
		_, _ = fmt.Fprintf(out, "not complete, %d ×: %s\n", reasons[text], text)
	}
}

// What to run for a report from a controller, and what to send. Not on a CPU in
// production: see "Reports from a controller" in the README.
func Example_report() {
	var cfg plus.Config // with RootCAs or PinnedSHA256

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	session, err := plus.Dial(ctx, "192.0.2.10", cfg)
	if err != nil {
		var opened *plus.OpenError
		if errors.As(err, &opened) {
			fmt.Println("stopped in stage:", opened.Stage)
		}
		log.Fatal(err) // it can have the address in it
	}
	describe(ctx, os.Stdout, session)
	fmt.Println("closed with:", session.Close(), session.Err())
}
