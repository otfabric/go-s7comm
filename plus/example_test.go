// SPDX-License-Identifier: MIT

package plus_test

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

// The certificate authority is the one of the TIA Portal project, exported as
// a PEM file.
func ExampleDial() {
	ca, err := os.ReadFile("project-ca.pem")
	if err != nil {
		log.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		log.Fatal("no certificate in project-ca.pem")
	}

	session, err := plus.Dial(context.Background(), "192.0.2.10", plus.Config{RootCAs: roots})
	switch {
	case errors.Is(err, plus.ErrTLSNotOffered), errors.Is(err, plus.ErrSessionKey):
		log.Fatal("no session over TLS in this attempt: ", err)
	case errors.Is(err, plus.ErrCertificate):
		log.Fatal("this may not be the CPU of the project: ", err)
	case err != nil:
		log.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	fmt.Printf("connected to %q\n", session.Info().Device)
}

// Names come from the CPU as they are, so they are quoted. An Err says what is
// missing, and why.
func ExampleSession_Browse() {
	var session *plus.Session // from plus.Dial

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	program, err := session.Browse(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, block := range program.Blocks {
		fmt.Printf("%s %d %q\n", block.Class, block.Number, block.Name)
		if block.Err != nil {
			fmt.Println("  not complete:", block.Err)
		}
		printMembers(block.Type, "  ")
	}
}

func printMembers(t *plus.Type, indent string) {
	if t == nil {
		return
	}
	for _, m := range t.Members {
		fmt.Printf("%s%q %s %v\n", indent, m.Name, m.DataType, m.Dimensions)
		if m.Err != nil {
			fmt.Printf("%s  not complete: %v\n", indent, m.Err)
		}
		printMembers(m.Struct, indent+"  ")
	}
}
