// SPDX-License-Identifier: MIT

package decl

import (
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for text, want := range map[string]Type{
		"Real":                            {Name: "Real"},
		"Struct":                          {Name: "Struct"},
		"HW_IO":                           {Name: "HW_IO"},
		"String[20]":                      {Name: "String", Length: 20},
		"WString[65535]":                  {Name: "WString", Length: 65535},
		"Array[1..3] of Int":              {Name: "Int", Limits: []Limits{{1, 3}}},
		"Array[-2..-2] of DTL":            {Name: "DTL", Limits: []Limits{{-2, -2}}},
		"Array[0..1] of Char":             {Name: "Char", Limits: []Limits{{0, 1}}},
		"Array[0..1] of String":           {},
		"Array[0..1] of Struct":           {Name: "Struct", Limits: []Limits{{0, 1}}},
		"Array[0..1] of Int[20]":          {},
		"Array[1..2, 0..0] of WString[4]": {Name: "WString", Length: 4, Limits: []Limits{{1, 2}, {0, 0}}},
		"Array[0..1, 0..1, 0..1, 0..1, 0..1, 0..1] of Bool":       {Name: "Bool", Limits: slices.Repeat([]Limits{{0, 1}}, 6)},
		"Array[-2147483648..-2147483647] of Bool":                 {Name: "Bool", Limits: []Limits{{-1 << 31, -1<<31 + 1}}},
		"Array[0..134217727] of Bool":                             {Name: "Bool", Limits: []Limits{{0, MaxElements - 1}}},
		"Array[0..134217728] of Bool":                             {},
		"Array[0..11584, 0..11584] of Bool":                       {Name: "Bool", Limits: []Limits{{0, 11584}, {0, 11584}}},
		"Array[0..11585, 0..11585] of Bool":                       {},
		"Array[-2147483648..2147483647] of Bool":                  {},
		"Array[0..2147483648] of Bool":                            {},
		"Array[0..1, 0..1, 0..1, 0..1, 0..1, 0..1, 0..1] of Bool": {},
		"":                                {},
		"real":                            {},
		" Real":                           {},
		"Real ":                           {},
		"String":                          {},
		"String[0]":                       {},
		"String[020]":                     {},
		"String[65536]":                   {},
		"String[2":                        {},
		"Real[2]":                         {},
		"Struct[2]":                       {},
		"Timer":                           {},
		"Array[2..1] of Int":              {},
		"Array[1] of Int":                 {},
		"Array[1..2,1..2] of Int":         {},
		"Array[] of Int":                  {},
		"Array[1..2]of Int":               {},
		"Array[1..2] of ":                 {},
		"Array[+1..2] of Int":             {},
		"Array[1..2] of Array[1..2] of B": {},
	} {
		got, err := Parse(text)
		if (err != nil) != (want.Name == "") || got.Name != want.Name || got.Length != want.Length || !slices.Equal(got.Limits, want.Limits) {
			t.Errorf("%q: %+v, %v", text, got, err)
		}
		if err == nil && got.String() != text {
			t.Errorf("%q is written %q", text, got)
		}
	}
	if k, ok := Lookup("HW_PWM"); !ok || k.Base != "UInt" {
		t.Errorf("%+v", k)
	}
	if k, ok := Lookup("Timer"); ok {
		t.Errorf("%+v", k)
	}
	if (Limits{-1, 3}).Count() != 5 {
		t.Error("another count")
	}
}

// Whatever Parse takes, it writes again, and it has as many elements as it may.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"Real", "String[20]", "Array[1..3, -1..7] of WString[9]", "Array[0..134217727] of Struct"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := Parse(s)
		if err != nil {
			return
		}
		all := 1
		for _, l := range got.Limits {
			all *= l.Count()
			if l.Count() < 1 || all > MaxElements {
				t.Fatalf("%q has %d elements", s, all)
			}
		}
		if got.String() != s || strings.TrimSpace(s) != s {
			t.Fatalf("%q is written %q", s, got)
		}
	})
}
