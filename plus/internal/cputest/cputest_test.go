// SPDX-License-Identifier: MIT

package cputest_test

import (
	"bytes"
	"crypto/x509"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/cputest"
	"github.com/otfabric/go-s7comm/project"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func plant(t *testing.T) *cputest.CPU {
	t.Helper()
	var in []project.Input
	for _, name := range []string{"Pump.xml", "blocks.db", "tags.xml", "types.udt"} {
		b, err := os.ReadFile("../../gen/testdata/plant/" + name)
		if err != nil {
			t.Fatal(err)
		}
		in = append(in, project.Input{Name: name, Data: b})
	}
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	return cputest.New(t, p)
}

// Package plus reads every value that the CPU has, and no other one.
func TestEveryValue(t *testing.T) {
	p := plant(t)
	s, program := p.Browsed(t)
	read := 0
	for name, want := range p.Want {
		v, err := program.Variable(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		r, err := s.Read(t.Context(), v)
		if err != nil || r[0].Err != nil || !reflect.DeepEqual(r[0].Value, want) {
			t.Errorf("%s: %+v, %v, want %v", name, r, err, want)
		}
		read++
	}
	if read < 100 || len(p.Log) < read {
		t.Errorf("%d values in %d requests", read, len(p.Log))
	}
	v, err := program.Variable("Motor.Speed")
	if err != nil {
		t.Fatal(err)
	}
	p.Change(func() { delete(p.Values, p.Address["Motor.Speed"]) })
	var refused *plus.RefusedError
	if r, err := s.Read(t.Context(), v); err != nil || !errors.As(r[0].Err, &refused) {
		t.Error(r, err)
	}
}

func TestSubscription(t *testing.T) {
	p := plant(t)
	s, program := p.Browsed(t)
	v, err := program.Variable("Motor.Speed")
	if err != nil {
		t.Fatal(err)
	}
	running, err := program.Variable("Motor.Running")
	if err != nil {
		t.Fatal(err)
	}
	p.Change(func() { delete(p.Values, p.Address["Motor.Running"]) })
	u, err := s.Subscribe(t.Context(), plus.SubscribeConfig{}, v, running)
	if err != nil {
		t.Fatal(err)
	}
	if first, err := u.Next(t.Context()); err != nil || len(first.Changes) != 2 || first.Changes[0].Value != p.Want["Motor.Speed"] || first.Changes[1].Err == nil {
		t.Error(first, err)
	}
	p.Notify(2, "92 00000001 000e 41280000")
	if next, err := u.Next(t.Context()); err != nil || next.Changes[0].Value != float32(10.5) {
		t.Error(next, err)
	}
	if err := u.Close(); err != nil || p.Created != 1 || p.Deleted != 1 {
		t.Error(err, p.Created, p.Deleted)
	}
}

func TestListen(t *testing.T) {
	address, certificate := plant(t).Listen(t)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certificate) || !bytes.HasPrefix(certificate, []byte("-----BEGIN CERTIFICATE")) {
		t.Fatalf("%s", certificate)
	}
	for range 2 {
		s, err := plus.Dial(t.Context(), address, plus.Config{RootCAs: roots})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
}
