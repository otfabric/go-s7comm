// SPDX-License-Identifier: MIT

// Command generate writes a Go package with the data blocks, types and tags of a TIA Portal
// project, to read them over S7commPlus with package typed of module plus. It connects to
// nothing.
//
//	go run ./generate -package plc -out plc/plc.go Types.udt Motor.db Tags.xml
//
// What it leaves out it says on the error output, and in the file.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/otfabric/go-s7comm/plus/gen"
	"github.com/otfabric/go-s7comm/project"
)

func main() {
	if err := run(os.Stderr, os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "generate:", err)
		os.Exit(1)
	}
}

func run(log io.Writer, args []string) error {
	o := gen.Options{Rename: map[string]string{}}
	flags := flag.NewFlagSet("generate", flag.ContinueOnError)
	flags.SetOutput(log)
	flags.StringVar(&o.Package, "package", "plc", "the `name` of the package")
	out := flags.String("out", "", "the Go `file` to write")
	flags.Func("name", "a data block or a PLC tag to write, again for each more; without it all", func(name string) error {
		o.Names = append(o.Names, name)
		return nil
	})
	flags.Func("rename", "a `PLC=Go` name, such as Motor.bOn=Running, again for each more", func(pair string) error {
		i := strings.LastIndexByte(pair, '=') // a name of the PLC can have one
		if i < 0 {
			return errors.New("no =")
		}
		o.Rename[pair[:i]] = pair[i+1:]
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" || flags.NArg() == 0 {
		return errors.New("give -out, and the files that TIA Portal exported: .db, .udt or .xml")
	}
	var sources []project.Input
	for _, name := range flags.Args() {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		sources = append(sources, project.Input{Name: filepath.Base(name), Data: data}) // the same in each directory
	}
	p, err := project.Read(sources...)
	if err != nil {
		return err
	}
	code, err := gen.Generate(p, o)
	if err != nil {
		return err
	}
	for _, left := range code.Omitted {
		_, _ = fmt.Fprintf(log, "left out: %q: %s\n", left.Name, left.Why)
	}
	return os.WriteFile(*out, code.Source, 0o644)
}
