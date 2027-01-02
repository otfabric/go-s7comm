// SPDX-License-Identifier: MIT

// Command typed reads values of a CPU over S7commPlus with the code in package plc, which was
// generated from files of TIA Portal. Each name there has its Go type, so the compiler finds a
// wrong one. The program compares the names with the CPU before it reads, and only reads.
//
//	go run ./typed -address 192.0.2.10 -ca project-ca.pem
//
// For a project of your own, change the line below, run go generate, and change the names in
// read. The README says what is compared and what is not noticed, and that this was not tested
// with a real controller.
package main

//go:generate go run ../generate -package plc -out plc/plc.go ../testdata/flags.db ../testdata/scalars.db

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/examples/project/typed/plc"
	"github.com/otfabric/go-s7comm/plus/typed"
)

func main() {
	if err := run(context.Background(), os.Stdout, os.Args[1:]); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "typed: %+q\n", err.Error()) // in quotation marks: names and texts can come from the CPU
		os.Exit(1)
	}
}

func run(ctx context.Context, out io.Writer, args []string) error {
	flags := flag.NewFlagSet("typed", flag.ContinueOnError)
	flags.SetOutput(out)
	address := flags.String("address", "", "the `host` or host:port of the CPU")
	ca := flags.String("ca", "", "a PEM `file` with the certificate authority of the TIA Portal project")
	if err := flags.Parse(args); err != nil {
		return err
	}
	pem, err := os.ReadFile(*ca)
	if err != nil {
		return err
	}
	cfg := plus.Config{RootCAs: x509.NewCertPool()}
	if !cfg.RootCAs.AppendCertsFromPEM(pem) {
		return errors.New("no certificate in " + *ca)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	session, err := plus.Dial(ctx, *address, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	return read(ctx, session, out)
}

// code is a part of an array of structures: GT_Array_Opt.FlagWordArr[2].Code.
var code = typed.Part(plc.GTArrayOptFlagWordArr, func(a *[3]plc.UTFlag) *uint16 { return &a[2].Code })

// read compares the names with the CPU, and reads them when all of them fit.
func read(ctx context.Context, session *plus.Session, out io.Writer) error {
	program, err := session.Browse(ctx)
	if err != nil {
		return err
	}
	names, err := typed.Bind(program, plc.DB10Real, plc.DB10String, plc.GTArrayOptFlagMatrix, code)
	if err != nil {
		return err // with every name that does not fit, and why
	}
	// The names fit. That does not show that the CPU runs this project.
	values, err := names.Read(ctx, session)
	if err != nil {
		return err
	}
	// Each name has a value or an error of its own. With plus.ErrStale the program of the CPU
	// has changed: browse and bind again.
	real, err1 := plc.DB10Real.From(values)               // a float32
	text, err2 := plc.DB10String.From(values)             // a string
	matrix, err3 := plc.GTArrayOptFlagMatrix.From(values) // a [2][3]plc.GTArrayOptDBFlagMatrix
	word, err4 := code.From(values)                       // a uint16
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s = %g\n%s = %q\n%s[1,2].Tag = %d\n%s = %d\n", plc.DB10Real.Name(), real, plc.DB10String.Name(), text,
		plc.GTArrayOptFlagMatrix.Name(), matrix[1][2].Tag, code.Name(), word)
	return err
}
