// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write the kept code again")

// The code of the example beside this one is what this program writes, and so is that of the
// one public source of a data block whose types a CPU sent in a recording.
func TestKept(t *testing.T) {
	const sources = "../../../../testdata/project/s7-ground-truth/sources/"
	for kept, args := range map[string][]string{
		"../typed/plc/plc.go":     {"../testdata/flags.db", "../testdata/scalars.db"},
		"../typed/truth/truth.go": {"-package", "truth", "-name", "GT_Array_Opt", sources + "00_udts.udt", sources + "40_arrays.db"},
	} {
		out := filepath.Join(t.TempDir(), "kept.go")
		if *update {
			out = kept
		}
		var log strings.Builder
		if err := run(&log, append([]string{"-out", out}, args...)); err != nil || log.Len() > 0 {
			t.Fatal(err, log.String())
		}
		got, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(kept)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
			t.Errorf("%s is not what the generator writes: look at the difference, and run go test ./generate -run TestKept -update", kept)
		}
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	out, source := filepath.Join(dir, "a.go"), filepath.Join(dir, "a.db")
	if err := os.WriteFile(source, []byte("DATA_BLOCK A STRUCT x : Int; t : IEC_TIMER; END_STRUCT; BEGIN END_DATA_BLOCK DATA_BLOCK B STRUCT x : Int; END_STRUCT; BEGIN END_DATA_BLOCK"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	if err := run(&log, []string{"-package", "a", "-out", out, "-name", "a", "-rename", "A.x=Count", source}); err != nil {
		t.Fatal(err)
	}
	code, err := os.ReadFile(out)
	if err != nil || !bytes.Contains(code, []byte("package a\n")) || !bytes.Contains(code, []byte("ACount ")) || bytes.Contains(code, []byte("BDB")) {
		t.Errorf("%v\n%s", err, code)
	}
	if got := log.String(); got != "left out: \"A.t\": the project does not have the members of the type IEC_TIMER\n" {
		t.Error(got)
	}
	for name, args := range map[string][]string{
		"give -out":            {source},
		"give -out, and":       {"-out", out},
		"no =":                 {"-out", out, "-rename", "A", source},
		"nothing to rename":    {"-out", out, "-rename", "C=D", source},
		"no such file":         {"-out", out, source + "x"},
		"not a TIA Portal":     {"-out", out, "main.go"},
		"is a directory":       {"-out", dir, source},
		"flag provided but no": {"-write"},
	} {
		err := run(&log, args)
		said := err != nil && strings.Contains(err.Error(), name)
		switch name { // the text is that of the system
		case "no such file":
			said = errors.Is(err, os.ErrNotExist)
		case "is a directory":
			said = err != nil
		}
		if !said {
			t.Errorf("%s: %v", name, err)
		}
	}
}
