// SPDX-License-Identifier: MIT

// Package plctype says which Go type holds a value of each Siemens type, and
// decodes it. Package gen writes code with it and package typed reads with it, so
// that the two cannot differ.
package plctype

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/project"
)

// Elementary is a type that has a value of its own.
type Elementary struct {
	Go   string // as code has it
	Type reflect.Type
	Size int // in bytes; 1 for a Bool

	parse func([]byte) (reflect.Value, error) // nil for a Bool
}

// Bool reports whether a value is one bit.
func (e Elementary) Bool() bool { return e.parse == nil }

// Parse decodes the Size bytes of a value that is not a Bool.
func (e Elementary) Parse(b []byte) (reflect.Value, error) { return e.parse(b) }

func of[T any](size int, parse func([]byte) (T, error)) Elementary {
	t := reflect.TypeFor[T]()
	return Elementary{Go: t.String(), Type: t, Size: size, parse: func(b []byte) (reflect.Value, error) {
		v, err := parse(b)
		return reflect.ValueOf(v), err
	}}
}

func named(name string, e Elementary) Elementary {
	e.Go = name
	return e
}

var elementary = map[string]Elementary{
	"Bool": {Go: "bool", Type: reflect.TypeFor[bool](), Size: 1},
	"Byte": of(1, codec.ParseByte), "USInt": of(1, codec.ParseUSInt), "SInt": of(1, codec.ParseSInt),
	"Word": of(2, codec.ParseWord), "UInt": of(2, codec.ParseUInt), "Int": of(2, codec.ParseInt),
	"DWord": of(4, codec.ParseDWord), "UDInt": of(4, codec.ParseUDInt), "DInt": of(4, codec.ParseDInt),
	"LWord": of(8, codec.ParseLWord), "ULInt": of(8, codec.ParseULInt), "LInt": of(8, codec.ParseLInt),
	"Real": of(4, codec.ParseReal), "LReal": of(8, codec.ParseLReal),
	"Char": named("byte", of(1, codec.ParseChar)), "WChar": named("rune", of(2, codec.ParseWChar)),
	"S5Time": of(2, codec.ParseS5Time), "Time": of(4, codec.ParseTime), "LTime": of(8, codec.ParseLTime),
	"Time_Of_Day": of(4, codec.ParseTimeOfDay), "LTime_Of_Day": of(8, codec.ParseLTimeOfDay),
	"Date": of(2, codec.ParseDate), "Date_And_Time": of(8, codec.ParseDateAndTime),
	"LDT": of(8, codec.ParseLDT), "DTL": of(12, codec.ParseDTL),
	// The types of tags in the areas T and C.
	"Timer": of(2, codec.ParseS5Time), "Counter": of(2, parseCount),
}

// parseCount decodes the value of a counter: three BCD digits.
func parseCount(b []byte) (uint16, error) {
	w, err := codec.ParseWord(b)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(strconv.FormatUint(uint64(w), 16), 10, 16)
	if err != nil || n > 999 {
		return 0, fmt.Errorf("%w: % x is no count of 0 to 999", codec.ErrOutOfRange, b)
	}
	return uint16(n), nil
}

// Lookup returns the type of one value, or of one element of an array.
func Lookup(t project.Type) (Elementary, bool) {
	if t.Kind != project.KindElementary {
		return Elementary{}, false
	}
	n := t.Length
	switch base := t.Base(); base {
	case "String":
		return of(n+2, func(b []byte) (string, error) { return codec.ParseString(b, n) }), n > 0
	case "WString":
		return of(2*n+4, func(b []byte) (string, error) { return codec.ParseWString(b, n) }), n > 0
	default:
		e, ok := elementary[base]
		return e, ok
	}
}

// Text writes a type for Parse: "Real", "String[20]", "Struct" or
// "Array[1..3,0..7] of Struct". A type of the sources is a structure.
func Text(t project.Type) string {
	var b strings.Builder
	for i, d := range t.Dimensions {
		b.WriteString([]string{"Array[", ","}[min(i, 1)])
		fmt.Fprintf(&b, "%d..%d", d.Low, d.High)
	}
	if len(t.Dimensions) > 0 {
		b.WriteString("] of ")
	}
	switch {
	case t.Kind == project.KindStruct || t.Kind == project.KindUser:
		b.WriteString("Struct")
	case t.Length > 0:
		fmt.Fprintf(&b, "%s[%d]", t.Name, t.Length)
	default:
		b.WriteString(t.Name)
	}
	return b.String()
}

var errText = errors.New("not a type")

// Parse reads what Text wrote.
func Parse(s string) (project.Type, error) {
	t := project.Type{Kind: project.KindElementary}
	bad := fmt.Errorf("%w: %q", errText, s)
	name := s
	if rest, ok := strings.CutPrefix(s, "Array["); ok {
		limits, of, ok := strings.Cut(rest, "] of ")
		if !ok {
			return t, bad
		}
		name = of
		for limit := range strings.SplitSeq(limits, ",") {
			low, high, _ := strings.Cut(limit, "..")
			l, err1 := strconv.ParseInt(low, 10, 32)
			h, err2 := strconv.ParseInt(high, 10, 32)
			if err1 != nil || err2 != nil || l > h || h-l >= project.MaxElements {
				return t, bad
			}
			t.Dimensions = append(t.Dimensions, project.Dimension{Low: int(l), High: int(h)})
		}
	}
	if name == "Struct" {
		t.Kind = project.KindStruct
		return t, nil
	}
	if before, length, ok := strings.Cut(name, "["); ok {
		n, err := strconv.ParseUint(strings.TrimSuffix(length, "]"), 10, 16)
		if err != nil {
			return t, bad
		}
		name, t.Length = before, int(n)
	}
	t.Name = name
	if _, ok := Lookup(t); !ok || Text(t) != s || t.Length > 0 && !strings.HasSuffix(name, "String") {
		return t, bad
	}
	return t, nil
}
