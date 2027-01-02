// SPDX-License-Identifier: MIT

package plus_test

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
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

// Every variable has an outcome of its own.
func ExampleSession_Read() {
	var session *plus.Session // from plus.Dial
	var program *plus.Program // from session.Browse

	names := []string{"Motor.speed", "Motor.axis[2].position", `"Data block.1".recipe`}
	var variables []*plus.Variable
	for _, name := range names {
		v, err := program.Variable(name)
		if err != nil {
			log.Fatal(err)
		}
		variables = append(variables, v)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results, err := session.Read(ctx, variables...)
	if err != nil {
		log.Fatal(err)
	}
	for i, r := range results {
		switch {
		case errors.Is(r.Err, plus.ErrStale):
			log.Fatal("the program was changed, so browse again: ", r.Err)
		case r.Err != nil:
			fmt.Printf("%s: %v\n", names[i], r.Err)
		default:
			fmt.Printf("%s = %v\n", names[i], r.Value)
		}
	}
	if speed, err := plus.Value[float32](results[0]); err == nil {
		fmt.Printf("%.1f rpm\n", speed)
	}
}

// What changes, with what the CPU left out and what was lost here because this loop was
// too slow. Read has the values of now, when the last change of a variable may be missing.
func ExampleSession_Subscribe() {
	var session *plus.Session // from plus.Dial
	var program *plus.Program // from session.Browse

	ctx := context.Background()
	watch := func(names ...string) (err error) {
		var all []*plus.Variable
		for _, name := range names {
			v, err := program.Variable(name)
			if err != nil {
				return err
			}
			all = append(all, v)
		}
		start, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		sub, err := session.Subscribe(start, plus.SubscribeConfig{Cycle: 500 * time.Millisecond}, all...)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, sub.Close()) }()
		for {
			update, err := sub.Next(ctx)
			if errors.Is(err, plus.ErrStale) {
				return fmt.Errorf("the program was changed, browse again: %w", err)
			}
			if err != nil {
				return err
			}
			if update.Missed > 0 || update.Dropped > 0 {
				fmt.Printf("%d notifications missing, %d older values dropped\n", update.Missed, update.Dropped)
			}
			for _, c := range update.Changes {
				fmt.Printf("%q: %v, %v\n", c.Variable.Name(), c.Value, c.Err)
			}
		}
	}
	if err := watch("Motor.speed", "Motor.running"); err != nil {
		log.Print(err)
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

// Read some variables again and again, until the program is interrupted, the
// session ends, or the program of the CPU has changed.
func ExampleSession_Poll() {
	var session *plus.Session      // from plus.Dial
	var variables []*plus.Variable // from Program.Variable

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := session.Poll(ctx, variables, plus.PollConfig{Interval: time.Second}, func(round plus.PollRound) error {
		if round.Missed > 0 {
			fmt.Println(round.Missed, "rounds left out: the interval is too short")
		}
		for i, r := range round.Results {
			switch {
			case errors.Is(r.Err, plus.ErrStale):
				return r.Err // browse again, and take new variables
			case r.Err != nil:
				fmt.Printf("%s %s: %v\n", round.Began.Format(time.TimeOnly), variables[i].Name(), r.Err)
			default:
				fmt.Printf("%s %s = %v\n", round.Began.Format(time.TimeOnly), variables[i].Name(), r.Value)
			}
		}
		return nil
	})
	log.Println("the polling ended:", err)
}
