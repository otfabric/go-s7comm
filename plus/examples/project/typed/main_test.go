// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/cputest"
	"github.com/otfabric/go-s7comm/project"
)

// simulated is a CPU in this process that runs the project of the kept code.
func simulated(t *testing.T) (cpu *cputest.CPU, args []string) {
	t.Helper()
	var in []project.Input
	for _, name := range []string{"../testdata/flags.db", "../testdata/scalars.db"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		in = append(in, project.Input{Name: name, Data: data})
	}
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	cpu = cputest.New(t, p)
	address, certificate := cpu.Listen(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, certificate, 0o600); err != nil {
		t.Fatal(err)
	}
	return cpu, []string{"-address", address, "-ca", ca}
}

func TestRunSimulated(t *testing.T) {
	cpu, args := simulated(t)
	var out strings.Builder
	if err := run(t.Context(), &out, args); err != nil {
		t.Fatal(err)
	}
	want := ""
	for _, line := range []struct{ name, in, format string }{
		{"DB10.Real", "DB10.Real", "%g"}, {"DB10.String", "DB10.String", "%q"},
		{"GT_Array_Opt.FlagMatrix[1,2].Tag", "GT_Array_Opt.FlagMatrix[1,2].Tag", "%d"}, {"GT_Array_Opt.FlagWordArr[2].Code", "GT_Array_Opt.FlagWordArr[2].Code", "%d"},
	} {
		want += fmt.Sprintf("%s = "+line.format+"\n", line.name, cpu.Want[line.in])
	}
	if out.String() != want {
		t.Errorf("%s\nwant\n%s", out.String(), want)
	}
}

// Nothing is shown when a name does not fit, or when one value is missing.
func TestRunShowsAllOrNothing(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*cputest.CPU)
		want   string
	}{
		"another program": {func(cpu *cputest.CPU) { cpu.Blocks[0].Name = "Other" }, "the CPU lists no data block"},
		"no value":        {func(cpu *cputest.CPU) { delete(cpu.Values, cpu.Address["GT_Array_Opt.FlagWordArr[2].Code"]) }, `"GT_Array_Opt.FlagWordArr[2].Code"`},
		"no blocks":       {func(cpu *cputest.CPU) { cpu.Blocks = nil }, "no block"},
	} {
		cpu, args := simulated(t)
		cpu.Change(func() { tt.change(cpu) })
		var out strings.Builder
		if err := run(t.Context(), &out, args); err == nil || !strings.Contains(err.Error(), tt.want) || out.Len() > 0 {
			t.Errorf("%s: %q, %v", name, out.String(), err)
		}
	}
}

// Nobody answers there, or no longer.
func TestRunWithoutCPU(t *testing.T) {
	_, args := simulated(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	args[1] = l.Addr().String()
	_ = l.Close()
	var open *plus.OpenError
	if err := run(t.Context(), io.Discard, args); !errors.As(err, &open) {
		t.Error(err)
	}
}

// The program refuses before it connects.
func TestRunRefuses(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"-write"}, "flag provided but not defined"},
		{[]string{"-address", "192.0.2.10"}, "no such file"},
		{[]string{"-address", "192.0.2.10", "-ca", empty}, "no certificate in"},
	} {
		if err := run(t.Context(), io.Discard, tt.args); err == nil || !strings.Contains(err.Error(), tt.want) && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q: %v", tt.args, err)
		}
	}
	if code.Name() != "GT_Array_Opt.FlagWordArr[2].Code" {
		t.Error(code.Name())
	}
}
