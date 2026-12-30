// SPDX-License-Identifier: MIT

package plus_test

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"os"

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
		log.Fatal("this CPU cannot be reached with S7commPlus over TLS: ", err)
	case errors.Is(err, plus.ErrCertificate):
		log.Fatal("this may not be the CPU of the project: ", err)
	case err != nil:
		log.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	fmt.Printf("connected to %q\n", session.Info().Device)
}
