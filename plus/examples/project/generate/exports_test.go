// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/otfabric/go-s7comm/plus/gen"
	"github.com/otfabric/go-s7comm/plus/internal/gentest"
	"github.com/otfabric/go-s7comm/project"
)

// The public exports of TIA Portal in this repository. The code for each compiles, and has the
// names of package gen of the root module. None of them is from a CPU.
func TestPublicExports(t *testing.T) {
	const dir = "../../../../testdata/project/"
	for _, tt := range []struct {
		patterns             []string
		values, groups, left int
		both                 int // names and fields that the other generator has too
	}{
		{[]string{"s7-ground-truth/sources/*.db", "s7-ground-truth/sources/*.udt", "s7-ground-truth/sources/*.scl"}, 375, 27, 3, 644},
		{[]string{"s7-ground-truth/sources/s7-1200-v4.0/*.*", "s7-ground-truth/sources/00_udts.udt"}, 92, 10, 0, 150},
		{[]string{"s7-ground-truth/sources/s7-1500-v1.8/*.*"}, 20, 2, 0, 34},
		{[]string{"s7-ground-truth/sources/s7-300/*.*"}, 142, 11, 0, 176},
		{[]string{"exports/PACFramework/*.db"}, 0, 0, 5, 0},
		{[]string{"exports/PS2001-pal-software/*.xml"}, 44, 1, 0, 60},
		{[]string{"exports/Smart_Factory/*.xml"}, 170, 4, 2, 249},
		{[]string{"exports/s7-knx/*.db"}, 2, 1, 8, 2},
		{[]string{"exports/siemens-open-library-wincc-oa/*.db"}, 3, 1, 0, 33},
	} {
		name := filepath.Dir(tt.patterns[0])
		var in []project.Input
		for _, pattern := range tt.patterns {
			names, err := filepath.Glob(dir + pattern)
			if err != nil || len(names) == 0 {
				t.Fatal(pattern, err)
			}
			for _, name := range names {
				data, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				in = append(in, project.Input{Name: filepath.Base(name), Data: data})
			}
		}
		p, err := project.Read(in...)
		if err != nil {
			t.Fatal(name, err)
		}
		code, err := gen.Generate(p, gen.Options{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := gentest.TypeCheck(code.Source); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		n, err := gentest.SameNames(p, nil)
		if err != nil || n.Differ != nil {
			t.Errorf("%s: %v, %+v", name, err, n)
			continue
		}
		groups := 0
		for _, v := range code.Values {
			if v.Group {
				groups++
			}
		}
		if len(code.Values) != tt.values || groups != tt.groups || len(code.Omitted) != tt.left || n.Both != tt.both {
			t.Errorf("%s: {%d, %d, %d, %d}\n%+v\n%q", name, len(code.Values), groups, len(code.Omitted), n.Both, code.Omitted, n.Classic)
		}
	}
}
