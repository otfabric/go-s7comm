// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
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
		"changed":              {fake{program: program, results: []plus.Result{{Err: plus.ErrStale}}}, []string{"Motor.Speed"}, 1, plus.ErrStale, ""},
		"no Read, and changed": {fake{program: program, err: broken, results: []plus.Result{{Err: plus.ErrStale}}}, []string{"Motor.Speed"}, 1, broken, ""},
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

// What the CPU sends cannot make a line that looks like another variable, nor reach the
// terminal as a control sequence.
func TestReport(t *testing.T) {
	const text = `DATA_BLOCK "D" { S7_Optimized_Access := 'TRUE' } VERSION : 0.1
VAR
   Speed : Real;
   Text : String[80];
   Wide : WString[80];
   Sign : WChar;
   Signs : Array[1..2] of WChar;
   Octet : Char;
END_VAR
BEGIN
END_DATA_BLOCK`
	p := read(t, text)
	variables, err := bind(p, cpu(t, p), "D.Speed", "D.Text", "D.Wide", "D.Sign", "D.Signs", "D.Octet")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err = report(&out, variables, []plus.Result{{Value: float32(1.5)}, {Value: "ok\nD.Speed = 99\x1b[2K\xff"}, {Value: "ü\r\u202e\""}, {Value: '\x1b'}, {Value: []rune{'a', '\n'}}, {Value: uint8('a')}})
	const want = "D.Speed = 1.5\n" + `D.Text = "ok\nD.Speed = 99\x1b[2K\xff"` + "\n" + `D.Wide = "ü\r\u202e\""` + "\n" + `D.Sign = '\x1b'` + "\n" + `D.Signs = ['a' '\n']` + "\nD.Octet = 97\n"
	if err != nil || out.String() != want {
		t.Errorf("%v\n got %q\nwant %q", err, out.String(), want)
	}

	// Each variable without a value is in the error, the changed ones first, and the
	// values that came are written.
	out.Reset()
	refused := &plus.RefusedError{Request: "first"}
	err = report(&out, variables[:4], []plus.Result{{Err: refused}, {Value: "x"}, {Err: plus.ErrStale}, {Err: plus.ErrValue}})
	if want := "D.Text = \"x\"\n"; out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
	if want := fmt.Sprintf("D.Wide: browse and bind again: %v\nD.Speed: %v\nD.Sign: %v", plus.ErrStale, refused, plus.ErrValue); err == nil || err.Error() != want || !errors.Is(err, plus.ErrStale) || !errors.Is(err, plus.ErrValue) || !errors.Is(err, refused) {
		t.Errorf("%v; want %s", err, want)
	}
	for _, one := range []error{refused, plus.ErrStale, plus.ErrValue} {
		if err := report(&out, variables[:1], []plus.Result{{Err: one}}); !errors.Is(err, one) {
			t.Errorf("%v, want %v", err, one)
		}
	}
}

// A name with a line break is one line, and so is each line of an error.
func TestReportNames(t *testing.T) {
	p := read(t, motor)
	const name = "Sp\nMotor.Text = 5\x1b[2K"
	p.Blocks[0].Members[0].Name = name
	variables, err := bind(p, cpu(t, p), `Motor."`+name+`"`)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	const shown = `Motor."Sp\nMotor.Text = 5\x1b[2K"`
	if err := report(&out, variables, []plus.Result{{Value: float32(2)}}); err != nil || out.String() != shown+" = 2\n" {
		t.Errorf("%q, %v", out.String(), err)
	}
	if err := report(&out, variables, []plus.Result{{Err: plus.ErrValue}}); err == nil || !strings.HasPrefix(err.Error(), shown+": ") {
		t.Error(err)
	}
	_, err = bind(p, &plus.Program{}, `Motor."`+name+`"`)
	if err == nil || strings.ContainsAny(err.Error(), "\n\x1b") {
		t.Errorf("%q", err)
	}
}

func TestExplain(t *testing.T) {
	var out strings.Builder
	explain(&out, errors.Join(errors.New("one"), errors.New("valid for x\nMotor.Speed = 2\x1b[2K \xff\ufffd é")))
	if want := "project: one\nproject: valid for x\nproject: Motor.Speed = 2" + `\x1b[2K \xff` + "\ufffd é\n"; out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
}
