//go:build interop

// SPDX-License-Identifier: MIT

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
	"github.com/otfabric/go-s7comm/project"
)

// The tests below go the whole way, from files of TIA Portal to values: against the
// test server of s7commplus-python, in a container. It is a simulator. What it says of
// the block GT_Array_Opt is a recording of a CPU 1512C-1 PN, by the word of the project
// that published it, and the values are ours.

// recorded makes the server replay the recorded types as the data block GT_Array_Opt.
func recorded(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../internal/wire/testdata/s7commplus-python/recordings.json")
	if err != nil {
		t.Fatal(err)
	}
	var recordings map[string]string
	if err := json.Unmarshal(raw, &recordings); err != nil {
		t.Fatal(err)
	}
	return []string{"S7PLUS_TYPES=" + recordings["types_structures"], "S7PLUS_BLOCKS=105=92000069=GT_Array_Opt"}
}

func start(t *testing.T, env ...string) *testserver.Server {
	t.Helper()
	return testserver.Start(t, "../../interop/testdata/python", true, env...)
}

func browse(t *testing.T, s *testserver.Server) (*plus.Session, *plus.Program) {
	t.Helper()
	session, err := plus.Dial(t.Context(), s.Address, plus.Config{PinnedSHA256: [][sha256.Size]byte{s.Pin}, OpenTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	program, err := session.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return session, program
}

func files(t *testing.T, names ...string) *project.Project {
	t.Helper()
	var in []project.Input
	for _, name := range names {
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
	return p
}

const sources = "../../../testdata/project/s7-ground-truth/sources/"

// The program itself, with the public source of the recorded block.
func TestRunRecordedBlock(t *testing.T) {
	s := start(t, recorded(t)...)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte(s.Certificate), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, trust := range [][]string{{"-ca", ca}, {"-pin", hex.EncodeToString(s.Pin[:])}} {
		var out strings.Builder
		err := run(t.Context(), &out, append(trust, "-address", s.Address, "-source", sources+"00_udts.udt", "-source", sources+"40_arrays.db",
			"GT_Array_Opt.IntArr[3]", "GT_Array_Opt.DIntMatrix[2,3]", "GT_Array_Opt.RealArr[-1]", `"GT_Array_Opt"."BoolMatrix"[1,2]`))
		const want = "The names fit. That does not show that the CPU runs this project.\n" +
			"GT_Array_Opt.IntArr[3] = -2\nGT_Array_Opt.DIntMatrix[2,3] = -70000\nGT_Array_Opt.RealArr[-1] = -2.5\n\"GT_Array_Opt\".\"BoolMatrix\"[1,2] = true\n"
		if err != nil || out.String() != want {
			t.Errorf("%s: %v\n%s", trust[0], err, out.String())
		}
	}
}

// Every name of the public source against the recording of the CPU. The twelve arrays
// of values fit. The recording lacks UdtMatrix, and the types of StructArr and UdtArr
// are cut out of it.
func TestBindRecordedBlock(t *testing.T) {
	_, program := browse(t, start(t, recorded(t)...))
	p := files(t, sources+"00_udts.udt", sources+"40_arrays.db")
	fits, lacks, cut := 0, 0, 0
	for v := range p.Variables(p.Block("GT_Array_Opt")) {
		_, err := bind(p, program, "GT_Array_Opt."+v.Path)
		refused := (*plus.RefusedError)(nil) // the server does not have the type
		array, _, _ := strings.Cut(v.Path, "[")
		switch {
		case array == "UdtMatrix" && errors.Is(err, plus.ErrName):
			lacks++
		case (array == "StructArr" || array == "UdtArr") && errors.As(err, &refused):
			cut++
		case err == nil:
			fits++
		default:
			t.Error(err)
		}
	}
	if fits != 58 || lacks != 18 || cut != 12 {
		t.Errorf("%d names fit, %d are not there, %d are cut", fits, lacks, cut)
	}
	// The same with one change in the source for each thing that is compared.
	text, err := os.ReadFile(sources + "40_arrays.db")
	if err != nil {
		t.Fatal(err)
	}
	types, err := os.ReadFile(sources + "00_udts.udt")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		old, new, read, want string
		kind                 error
	}{
		{"IntArr : Array[0..4] of Int;", "IntArr : Array[0..4] of UInt;", "IntArr[3]", "Array[0..4] of UInt in the project and Array[0..4] of Int in the CPU", errDiffers},
		{"RealArr : Array[-2..2]", "RealArr : Array[-2..3]", "RealArr[-1]", "Array[-2..3] of Real in the project and Array[-2..2] of Real in the CPU", errDiffers},
		{"DIntMatrix : Array[1..2, 1..3]", "DIntMatrix : Array[1..3, 1..2]", "DIntMatrix[2,2]", "Array[1..2, 1..3] of DInt in the CPU", errDiffers},
		{"StrArr : Array[1..3] of String[8]", "StrArr : Array[1..3] of String[9]", "StrArr[1]", "Array[1..3] of String[8] in the CPU", errDiffers},
		{"WStrArr : Array[0..1] of WString[4]", "WStrArr : Array[0..1] of WString[5]", "WStrArr[1]", "Array[0..1] of WString[4] in the CPU", errDiffers},
		{"      BoolArr :", "      boolArr :", "boolArr[9]", `the CPU lists the member "BoolArr" with these capitals`, plus.ErrName},
		{`DATA_BLOCK "GT_Array_Opt"`, `DATA_BLOCK "GT_array_opt"`, "", `the CPU lists the data block "GT_Array_Opt" with these capitals`, plus.ErrName},
	} {
		changed := strings.Replace(string(text), tt.old, tt.new, 1) // GT_Array_Opt is the first block
		p, err := project.Read(project.Input{Name: "types", Data: types}, project.Input{Name: "block", Data: []byte(changed)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bind(p, program, p.Blocks[0].Name+"."+tt.read); !errors.Is(err, tt.kind) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v", tt.new, err)
		}
	}
}

// Members of structures, against a source that we wrote: no public one has them.
func TestReadStructures(t *testing.T) {
	session, program := browse(t, start(t, recorded(t)...))
	variables, err := bind(files(t, "testdata/flags.db"), program,
		"GT_Array_Opt.FlagArr[1].Flag", "GT_Array_Opt.FlagWordArr[2].Code", "GT_Array_Opt.FlagMatrix[1,2].Tag")
	if err != nil {
		t.Fatal(err)
	}
	check(t, session, variables, true, uint16(12), uint8(0x7F))
}

func check(t *testing.T, session *plus.Session, variables []*plus.Variable, want ...any) {
	t.Helper()
	results, err := session.Read(t.Context(), variables...)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if target, ok := want[i].(error); ok {
			if r.Value != nil || !errors.Is(r.Err, target) {
				t.Errorf("%s: %v, %v; want the error %v", variables[i].Name(), r.Value, r.Err, target)
			}
		} else if r.Err != nil || !reflect.DeepEqual(r.Value, want[i]) {
			t.Errorf("%s: %v, %v; want %v", variables[i].Name(), r.Value, r.Err, want[i])
		}
	}
}

// Two members of the CPU change places after bind. Read notices that. After Browse
// and bind they fit again, in the other order, and each value is that of its name.
func TestReadAfterChange(t *testing.T) {
	s := start(t)
	session, program := browse(t, s)
	p := files(t, "testdata/scalars.db")
	names := []string{"DB10.Bool0", "DB10.Bool1", "DB10.Int", "DB10.String", "DB10.Char"}
	variables, err := bind(p, program, names...)
	if err != nil {
		t.Fatal(err)
	}
	// The server sends a Char as a Byte, which is no value of the type for plus.
	check(t, session, variables, true, false, int16(-1234), "hello", plus.ErrValue)

	testserver.Docker(t, "kill", "--signal=USR1", s.Container)
	for start := time.Now(); !strings.Contains(s.Log(t), "changed"); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("the server does not change")
		}
	}
	if _, err := bind(p, program, names...); err != nil {
		t.Errorf("bind has only what Browse found before the change: %v", err)
	}
	check(t, session, variables, plus.ErrStale, plus.ErrStale, int16(-1234), "hello", plus.ErrValue)

	if program, err = session.Browse(t.Context()); err != nil {
		t.Fatal(err)
	}
	if variables, err = bind(p, program, names...); err != nil {
		t.Fatal(err)
	}
	check(t, session, variables, true, false, int16(-1234), "hello", plus.ErrValue)
}
