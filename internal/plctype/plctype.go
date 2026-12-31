// SPDX-License-Identifier: MIT

// Package plctype says which Go type holds a value of each Siemens type, and
// converts it. Package gen writes code with it, package typed reads and writes with it, and
// package twin has values with it, so that they cannot differ.
package plctype

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/project"
)

// Elementary is a type that has a value of its own.
type Elementary struct {
	Go   string // as code has it
	Type reflect.Type
	Size int // in bytes; 1 for a Bool

	parse    func([]byte) (reflect.Value, error) // nil for a Bool
	encode   func(any) ([]byte, error)
	writable bool
}

// Bool reports whether a value is one bit.
func (e Elementary) Bool() bool { return e.parse == nil }

// Parse decodes the Size bytes of a value that is not a Bool.
func (e Elementary) Parse(b []byte) (reflect.Value, error) { return e.parse(b) }

// Writable reports whether package typed writes values of the type to a controller: Bool,
// the integers, the bit strings, Real, LReal, Time and LTime (ADR 0004).
func (e Elementary) Writable() bool { return e.writable }

// Encode returns the Size bytes of a value of e.Type; a Bool is one byte, 0 or 1. It
// refuses what is no value of the type or would have to be cut or rounded, and NaN and
// infinity. The bytes of a String are written as they are, in the code page of the project.
func (e Elementary) Encode(v any) ([]byte, error) { return e.encode(v) }

func of[T any](size int, parse func([]byte) (T, error), encode func(T) ([]byte, error)) Elementary {
	t := reflect.TypeFor[T]()
	return Elementary{Go: t.String(), Type: t, Size: size, parse: func(b []byte) (reflect.Value, error) {
		v, err := parse(b)
		return reflect.ValueOf(v), err
	}, encode: func(v any) ([]byte, error) { return encode(v.(T)) }}
}

// both is of for a type that package typed writes too.
func both[T any](size int, parse func([]byte) (T, error), encode func(T) ([]byte, error)) Elementary {
	e := of(size, parse, encode)
	e.writable = true
	return e
}

// always makes an encoder of one that takes every value.
func always[T any](encode func(T) []byte) func(T) ([]byte, error) {
	return func(v T) ([]byte, error) { return encode(v), nil }
}

// finite makes an encoder that refuses NaN and infinity.
func finite[T float32 | float64](encode func(T) []byte) func(T) ([]byte, error) {
	return func(v T) ([]byte, error) {
		if f := float64(v); math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%w: %v", codec.ErrOutOfRange, v)
		}
		return encode(v), nil
	}
}

func named(name string, e Elementary) Elementary {
	e.Go = name
	return e
}

var elementary = map[string]Elementary{
	"Bool": {Go: "bool", Type: reflect.TypeFor[bool](), Size: 1, writable: true, encode: func(v any) ([]byte, error) { return codec.EncodeBool(v.(bool)), nil }},
	"Byte": both(1, codec.ParseByte, always(codec.EncodeByte)), "USInt": both(1, codec.ParseUSInt, always(codec.EncodeUSInt)), "SInt": both(1, codec.ParseSInt, always(codec.EncodeSInt)),
	"Word": both(2, codec.ParseWord, always(codec.EncodeWord)), "UInt": both(2, codec.ParseUInt, always(codec.EncodeUInt)), "Int": both(2, codec.ParseInt, always(codec.EncodeInt)),
	"DWord": both(4, codec.ParseDWord, always(codec.EncodeDWord)), "UDInt": both(4, codec.ParseUDInt, always(codec.EncodeUDInt)), "DInt": both(4, codec.ParseDInt, always(codec.EncodeDInt)),
	"LWord": both(8, codec.ParseLWord, always(codec.EncodeLWord)), "ULInt": both(8, codec.ParseULInt, always(codec.EncodeULInt)), "LInt": both(8, codec.ParseLInt, always(codec.EncodeLInt)),
	"Real": both(4, codec.ParseReal, finite(codec.EncodeReal)), "LReal": both(8, codec.ParseLReal, finite(codec.EncodeLReal)),
	"Char": named("byte", of(1, codec.ParseChar, always(codec.EncodeChar))), "WChar": named("rune", of(2, codec.ParseWChar, codec.EncodeWChar)),
	"S5Time": of(2, codec.ParseS5Time, codec.EncodeS5Time), "Time": both(4, codec.ParseTime, codec.EncodeTime), "LTime": both(8, codec.ParseLTime, always(codec.EncodeLTime)),
	"Time_Of_Day": of(4, codec.ParseTimeOfDay, codec.EncodeTimeOfDay), "LTime_Of_Day": of(8, codec.ParseLTimeOfDay, codec.EncodeLTimeOfDay),
	"Date": of(2, codec.ParseDate, encodeDate), "Date_And_Time": of(8, codec.ParseDateAndTime, codec.EncodeDateAndTime),
	"LDT": of(8, codec.ParseLDT, codec.EncodeLDT), "DTL": of(12, codec.ParseDTL, codec.EncodeDTL),
	// The types of tags in the areas T and C.
	"Timer": of(2, codec.ParseS5Time, codec.EncodeS5Time), "Counter": of(2, parseCount, encodeCount),
}

// encodeDate is codec.EncodeDate, which leaves the clock out.
func encodeDate(v time.Time) ([]byte, error) {
	if h, m, s := v.Clock(); h+m+s+v.Nanosecond() != 0 {
		return nil, fmt.Errorf("%w: a DATE has no clock: %s", codec.ErrOutOfRange, v.Format(time.RFC3339Nano))
	}
	return codec.EncodeDate(v)
}

func encodeCount(n uint16) ([]byte, error) {
	if n > 999 {
		return nil, fmt.Errorf("%w: %d is no count of 0 to 999", codec.ErrOutOfRange, n)
	}
	return codec.EncodeWord(n/100<<8 | n/10%10<<4 | n%10), nil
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
		return of(n+2, func(b []byte) (string, error) { return codec.ParseString(b, n) }, func(s string) ([]byte, error) { return codec.EncodeStringN(s, n) }), n > 0
	case "WString":
		return of(2*n+4, func(b []byte) (string, error) { return codec.ParseWString(b, n) }, func(s string) ([]byte, error) { return codec.EncodeWString(s, n) }), n > 0
	default:
		e, ok := elementary[base]
		if t.Of != "" || base != t.Name {
			// The identifier of a piece of hardware is no value to set, and that a named
			// value type has a name for a value says nothing about the others.
			e.writable = false
		}
		return e, ok
	}
}

// Text writes a type for Parse: "Real", "String[20]", "Struct" or
// "Array[1..3,0..7] of Struct". A type of the sources is a structure, and a named value
// type is the type of its values.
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
	case t.Of != "":
		b.WriteString(t.Of)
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
