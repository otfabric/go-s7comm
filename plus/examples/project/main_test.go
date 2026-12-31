// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
)

func TestRunRefuses(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.db")
	if err := os.WriteFile(bad, []byte("DATA_BLOCK"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An address where nothing listens any more.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	_ = l.Close()
	const source = "testdata/scalars.db"
	pin := strings.Repeat("ab", 32)
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"nothing given":          {nil, "give -address"},
		"no source":              {[]string{"-address", address, "DB10.Int"}, "give -address"},
		"no names":               {[]string{"-address", address, "-source", source}, "give -address"},
		"no address":             {[]string{"-source", source, "DB10.Int"}, "give -address"},
		"source that is lacking": {[]string{"-source", "none.db"}, "none.db"},
		"source with an error":   {[]string{"-address", address, "-source", bad, "DB10.Int"}, "bad.db:1"},
		"CA that is lacking":     {[]string{"-ca", "none.pem"}, "none.pem"},
		"CA without certificate": {[]string{"-ca", source}, "no certificate in it"},
		"pin":                    {[]string{"-pin", "abcd"}, "not 64 hexadecimal digits"},
		"no certificate check":   {[]string{"-address", address, "-source", source, "DB10.Int"}, "invalid configuration"},
		"no CPU":                 {[]string{"-address", address, "-pin", pin, "-source", source, "DB10.Int"}, "refused"},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			if err := run(t.Context(), &out, tt.args); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%v, want %q", err, tt.want)
			}
		})
	}
}

// fake answers as a session would.
type fake struct {
	program       *plus.Program
	results       []plus.Result
	noBrowse, err error
	read          []string
}

func (f *fake) Browse(context.Context) (*plus.Program, error) { return f.program, f.noBrowse }

func (f *fake) Read(_ context.Context, variables ...*plus.Variable) ([]plus.Result, error) {
	for _, v := range variables {
		f.read = append(f.read, v.Name())
	}
	return f.results, f.err
}

// Nothing is read when one name does not fit.
func TestValues(t *testing.T) {
	p := read(t, motor)
	program, broken := cpu(t, p), errors.New("broken")
	one := []plus.Result{{Value: float32(2)}}
	for name, tt := range map[string]struct {
		session fake
		names   []string
		read    int
		err     error
		out     string
	}{
		"read":                 {fake{program: program, results: one}, []string{"Motor.Speed"}, 1, nil, "Motor.Speed = 2\n"},
		"does not fit":         {fake{program: program, results: one}, []string{"Motor.Speed", "Motor.Spede"}, 0, errNotCompared, ""},
		"no Browse":            {fake{noBrowse: broken}, []string{"Motor.Speed"}, 0, broken, ""},
		"no Read":              {fake{program: program, err: broken}, []string{"Motor.Speed"}, 1, broken, ""},
		"changed":              {fake{program: program, results: []plus.Result{{Err: plus.ErrStale}}}, []string{"Motor.Speed"}, 1, plus.ErrStale, "Motor.Speed: " + plus.ErrStale.Error() + "\n"},
		"no Read, and changed": {fake{program: program, err: broken, results: []plus.Result{{Err: plus.ErrStale}}}, []string{"Motor.Speed"}, 1, broken, "Motor.Speed: " + plus.ErrStale.Error() + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			err := values(t.Context(), &tt.session, p, tt.names, &out)
			if !errors.Is(err, tt.err) || len(tt.session.read) != tt.read || !strings.HasSuffix(out.String(), tt.out) || (tt.read == 0) != (out.String() == "") {
				t.Errorf("%v, read %q, wrote %q", err, tt.session.read, out.String())
			}
			if stale := len(tt.session.results) > 0 && tt.session.results[0].Err != nil; errors.Is(err, plus.ErrStale) != stale {
				t.Errorf("%v; the variable has changed: %v", err, stale)
			}
		})
	}
}

func TestReport(t *testing.T) {
	p := read(t, motor)
	variables, err := bind(p, cpu(t, p), "Motor.Speed", "Motor.Text")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := report(&out, variables, []plus.Result{{Value: float32(1.5)}, {Err: plus.ErrValue}}); err != nil {
		t.Error(err)
	}
	if want := "Motor.Speed = 1.5\nMotor.Text: " + plus.ErrValue.Error() + "\n"; out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
	if err := report(&out, variables, []plus.Result{{Err: plus.ErrStale}, {Value: "x"}}); !errors.Is(err, plus.ErrStale) {
		t.Error(err)
	}
}
