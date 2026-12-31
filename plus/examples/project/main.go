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
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/project"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Stdout, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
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

// report writes the values. A value that was dropped because the CPU describes it
// otherwise by now is an error: whoever goes on has to browse and bind again.
func report(out io.Writer, variables []*plus.Variable, results []plus.Result) error {
	var stale error
	for i, r := range results {
		if r.Err != nil {
			_, _ = fmt.Fprintf(out, "%s: %v\n", variables[i].Name(), r.Err)
			if errors.Is(r.Err, plus.ErrStale) {
				stale = fmt.Errorf("browse and bind again: %w", plus.ErrStale)
			}
			continue
		}
		_, _ = fmt.Fprintf(out, "%s = %v\n", variables[i].Name(), r.Value)
	}
	return stale
}
