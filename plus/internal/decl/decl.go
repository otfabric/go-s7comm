// SPDX-License-Identifier: MIT

// Package decl has the types of TIA Portal as a project declares them: their names, the
// text of a declaration, and the Go type that package plus gives for a value. Package gen
// writes code with it and package typed reads with it, so that they cannot differ.
package decl

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Struct is the name of a type with members: a structure or a PLC data type. A CPU does not
// tell them apart.
const Struct = "Struct"

// Kind is a type that has a value of its own.
type Kind struct {
	Go   string // as code has it
	Type reflect.Type
	// Base is the type that has the values, when a type of the system has a name for them,
	// such as UInt for HW_IO.
	Base string
	// Size is the number of octets of an element, when a CPU is asked for an array of one
	// dimension with one address, and 0 when it is asked for each element.
	Size int
	// Text: the type has a declared length.
	Text bool
	// Parts is how many addresses one value takes.
	Parts int
}

func kind[T any](size int) Kind {
	t := reflect.TypeFor[T]()
	return Kind{Go: t.String(), Type: t, Size: size, Parts: 1}
}

func named(name string, k Kind) Kind { k.Go = name; return k }

func text() Kind { k := kind[string](0); k.Text = true; return k }

func dtl() Kind { k := kind[time.Time](0); k.Parts = 8; return k }

// kinds are the types of which package plus reads values, as the table in the README of the
// module has them. A test compares the two.
var kinds = func() map[string]Kind {
	m := map[string]Kind{
		"Bool": kind[bool](0), "Byte": kind[uint8](1), "USInt": kind[uint8](1), "SInt": kind[int8](1),
		"Word": kind[uint16](2), "UInt": kind[uint16](2), "Int": kind[int16](2),
		"DWord": kind[uint32](4), "UDInt": kind[uint32](0), "DInt": kind[int32](0),
		"LWord": kind[uint64](0), "ULInt": kind[uint64](0), "LInt": kind[int64](0),
		"Real": kind[float32](4), "LReal": kind[float64](0),
		"Char": named("byte", kind[uint8](1)), "WChar": named("rune", kind[rune](2)), "String": text(), "WString": text(),
		"S5Time": kind[time.Duration](2), "Time": kind[time.Duration](0), "LTime": kind[time.Duration](0),
		"Time_Of_Day": kind[time.Duration](0), "LTime_Of_Day": kind[time.Duration](0),
		"Date": kind[time.Time](2), "Date_And_Time": kind[time.Time](0), "LDT": kind[time.Time](0), "DTL": dtl(),
	}
	for base, names := range map[string]string{
		"Byte": "OPC_UA_LocalizedTextEncodingMask",
		"UInt": "HW_ANY HW_DEVICE HW_DPMASTER HW_DPSLAVE HW_IO HW_IOSYSTEM HW_SUBMODULE HW_MODULE HW_INTERFACE HW_IEPORT HW_HSC HW_PWM HW_PTO " +
			"PORT RTM PIP DB_ANY DB_WWW DB_DYN",
		"Int":   "OB_ANY OB_DELAY OB_TOD OB_CYCLIC OB_ATT OB_PCYCLE OB_HWINT OB_DIAG OB_TIMEERROR OB_STARTUP",
		"Word":  "CONN_ANY CONN_PRG CONN_OUC",
		"DWord": "AOM_IDENT CONN_R_ID EVENT_ANY EVENT_ATT EVENT_HWINT",
		"UDInt": "OPC_UA_ByteStringActualLength",
	} {
		for name := range strings.FieldsSeq(names) {
			k := m[base]
			k.Base = base
			m[name] = k
		}
	}
	return m
}()

// Lookup returns what is known of a type with a value of its own.
func Lookup(name string) (Kind, bool) {
	k, ok := kinds[name]
	return k, ok
}

// Limits are the first and the last index of a dimension.
type Limits struct{ Low, High int }

// Count returns the number of indices. It is at least 1 in a Type of Parse.
func (l Limits) Count() int { return l.High - l.Low + 1 }

// Type is the type of a member. With Limits it is an array, and the rest is for an element.
type Type struct {
	Name   string // Struct, or one of Lookup when it comes from Parse
	Length int    // of a text
	Limits []Limits
}

// String returns the text for Parse: Real, String[20], Struct or Array[1..3, 0..7] of Struct.
func (t Type) String() string {
	var b strings.Builder
	for i, l := range t.Limits {
		b.WriteString([]string{"Array[", ", "}[min(i, 1)])
		fmt.Fprintf(&b, "%d..%d", l.Low, l.High)
	}
	if len(t.Limits) > 0 {
		b.WriteString("] of ")
	}
	b.WriteString(t.Name)
	if t.Length != 0 {
		fmt.Fprintf(&b, "[%d]", t.Length)
	}
	return b.String()
}

// MaxElements is the most elements of one array, which is more than package plus reads.
const MaxElements = 1 << 27

// The most dimensions of an array, as Siemens documents it, and the longest text.
const (
	maxDimensions = 6
	maxLength     = 1<<16 - 1
)

var errType = errors.New("no type with a known value")

// Parse reads what String writes, and nothing else.
func Parse(s string) (Type, error) {
	bad := fmt.Errorf("%w: %q", errType, s)
	t := Type{Name: s}
	if limits, ok := strings.CutPrefix(s, "Array["); ok {
		if limits, t.Name, ok = strings.Cut(limits, "] of "); !ok {
			return Type{}, bad
		}
		all := 1
		for limit := range strings.SplitSeq(limits, ", ") {
			low, high, _ := strings.Cut(limit, "..")
			l, err1 := strconv.ParseInt(low, 10, 32)
			h, err2 := strconv.ParseInt(high, 10, 32)
			if err1 != nil || err2 != nil || l > h || h-l >= int64(MaxElements/all) || len(t.Limits) == maxDimensions {
				return Type{}, bad
			}
			all *= int(h-l) + 1
			t.Limits = append(t.Limits, Limits{int(l), int(h)})
		}
	}
	if name, length, ok := strings.Cut(strings.TrimSuffix(t.Name, "]"), "["); ok {
		n, err := strconv.ParseUint(length, 10, 32)
		if err != nil || n == 0 || n > maxLength {
			return Type{}, bad
		}
		t.Name, t.Length = name, int(n)
	}
	k, ok := kinds[t.Name]
	if !ok && t.Name != Struct || k.Text != (t.Length > 0) || t.String() != s {
		return Type{}, bad
	}
	return t, nil
}
