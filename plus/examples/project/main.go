// SPDX-License-Identifier: MIT

// Command project reads values of a CPU over S7commPlus by the names of a TIA Portal
// project, and refuses when the CPU does not fit the project. It only reads.
//
//	go run . -address 192.0.2.10 -ca project-ca.pem -source Types.udt -source Motor.db Motor.Speed 'Motor.Axis[2].Speed'
//
// Copy bind.go into a program of your own. The README says what it compares, what it
// does not notice, and that it was not tested with a real controller.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/project"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Stdout, os.Args[1:])
	stop()
	if err != nil {
		explain(os.Stderr, err)
		os.Exit(1)
	}
}

// explain writes each line of an error with the name of the program before it.
func explain(out io.Writer, err error) {
	for line := range strings.SplitSeq(err.Error(), "\n") {
		_, _ = fmt.Fprintf(out, "project: %s\n", printable(line))
	}
}

// printable writes what a terminal would not show as it is, such as a line break or the
// begin of a control sequence, as Go does in quotation marks. Names, texts and some errors
// come from the CPU or from the export.
func printable(s string) string {
	var out strings.Builder
	for i, r := range s {
		if r == utf8.RuneError || !strconv.IsPrint(r) {
			_, size := utf8.DecodeRuneInString(s[i:])
			quoted := strconv.Quote(s[i : i+size])
			_, _ = out.WriteString(quoted[1 : len(quoted)-1])
			continue
		}
		_, _ = out.WriteRune(r)
	}
	return out.String()
}

func run(ctx context.Context, out io.Writer, args []string) error {
	var cfg plus.Config
	var sources []project.Input
	flags := flag.NewFlagSet("project", flag.ContinueOnError)
	address := flags.String("address", "", "the `host` or host:port of the CPU")
	timeout := flags.Duration("timeout", time.Minute, "the limit for all of it")
	flags.Func("ca", "a PEM `file` with the certificate authority of the TIA Portal project", func(name string) error {
		pem, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if cfg.RootCAs = x509.NewCertPool(); !cfg.RootCAs.AppendCertsFromPEM(pem) {
			return errors.New("no certificate in it")
		}
		return nil
	})
	flags.Func("pin", "the `SHA-256` of the certificate of the CPU, in place of -ca", func(s string) error {
		digest, err := hex.DecodeString(s)
		if err != nil || len(digest) != sha256.Size {
			return errors.New("not 64 hexadecimal digits")
		}
		cfg.PinnedSHA256 = append(cfg.PinnedSHA256, [sha256.Size]byte(digest))
		return nil
	})
	flags.Func("source", "a `file` that TIA Portal exported: .db, .udt or .xml; again for each more", func(name string) error {
		data, err := os.ReadFile(name)
		sources = append(sources, project.Input{Name: name, Data: data})
		return err
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *address == "" || len(sources) == 0 || flags.NArg() == 0 {
		return errors.New("give -address, a -source, and the names to read")
	}
	p, err := project.Read(sources...)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	session, err := plus.Dial(ctx, *address, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	return values(ctx, session, p, flags.Args(), out)
}

// reader is the part of plus.Session that values needs.
type reader interface {
	Browse(ctx context.Context) (*plus.Program, error)
	Read(ctx context.Context, variables ...*plus.Variable) ([]plus.Result, error)
}

// values compares the names with the CPU, and reads them when all of them fit.
func values(ctx context.Context, session reader, p *project.Project, names []string, out io.Writer) error {
	program, err := session.Browse(ctx)
	if err != nil {
		return err
	}
	variables, err := bind(p, program, names...)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "The names fit. That does not show that the CPU runs this project.")
	results, err := session.Read(ctx, variables...)
	return errors.Join(err, report(out, variables, results)) // an error can come with results
}

// report writes the values that came. The error has each variable without one, first
// those that the CPU describes otherwise by now: whoever goes on has to browse and bind
// again.
func report(out io.Writer, variables []*plus.Variable, results []plus.Result) error {
	var stale, others []error
	for i, r := range results {
		name := printable(variables[i].Name())
		switch {
		case r.Err == nil:
			_, _ = fmt.Fprintf(out, "%s = %s\n", name, valueText(variables[i], r.Value))
		case errors.Is(r.Err, plus.ErrStale):
			stale = append(stale, fmt.Errorf("%s: browse and bind again: %w", name, r.Err))
		default:
			others = append(others, fmt.Errorf("%s: %w", name, r.Err))
		}
	}
	return errors.Join(append(stale, others...)...)
}

// valueText writes texts in quotation marks, with what is not printable in them written
// out: they are what somebody put in the CPU.
func valueText(v *plus.Variable, value any) string {
	if _, ok := value.(string); ok || v.DataType().String() == "WChar" { // a rune, or a slice of them
		return fmt.Sprintf("%q", value)
	}
	return fmt.Sprint(value)
}
