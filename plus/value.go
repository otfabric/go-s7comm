// SPDX-License-Identifier: MIT

package plus

import (
	"encoding/binary"
	"fmt"
	"math"
	"reflect"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// form is how the value of a variable has to come, and how to read it.
type form struct {
	typ   byte
	array bool
	count int // of the elements of an array
	size  int // the most octets that the value takes in a reply, without its head
	kept  int // the most octets that it takes in a Result
	value reflect.Type
	read  func(wire.Value) (value any, ok bool)
}

// decode returns the value, or an error that matches ErrValue.
func (f form) decode(t DataType, v wire.Value) (any, error) {
	if v.Type != f.typ || v.Array != f.array {
		return nil, fmt.Errorf("%w: %s came as %s, and not as %s", ErrValue, t, came(v.Type, v.Array), came(f.typ, f.array))
	}
	if v.Count != f.count {
		return nil, fmt.Errorf("%w: %s came with %d elements, and not with %d", ErrValue, t, v.Count, f.count)
	}
	value, ok := f.read(v)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot be 16#%X%s", ErrValue, t, v.Raw[:min(len(v.Raw), 16)], dots(len(v.Raw) > 16))
	}
	return value, nil
}

func dots(more bool) string {
	if more {
		return "..."
	}
	return ""
}

func came(typ byte, array bool) string {
	if array {
		return fmt.Sprintf("an array of type 0x%02X", typ)
	}
	return fmt.Sprintf("a value of type 0x%02X", typ)
}

// kind is a data type whose values are read.
type kind struct {
	typ   byte // of the values on the wire
	size  int  // the most octets of one in a reply
	kept  int  // the octets of one in Go
	value reflect.Type
	one   func(wire.Value) (any, bool)
	array func(wire.Value) (any, bool) // nil when an array is not read as a whole
}

// fixed is a kind of values with a fixed width.
func fixed[T any](typ byte, size int, get func([]byte) (T, bool)) kind {
	k := kind{typ: typ, size: size, kept: sizeOf[T](), value: reflect.TypeFor[T](), one: func(v wire.Value) (any, bool) { return get(v.Raw) }}
	if size <= 4 && typ != wire.TypeBool {
		k.array = func(v wire.Value) (any, bool) {
			all := make([]T, v.Count)
			for i := range all {
				var ok bool
				if all[i], ok = get(v.Raw[i*size : (i+1)*size]); !ok {
					return nil, false
				}
			}
			return all, true
		}
	}
	return k
}

// variable is a kind of values of variable length.
func variable[T any](typ byte, size int, get func(uint64) (T, bool)) kind {
	return kind{typ: typ, size: size, kept: sizeOf[T](), value: reflect.TypeFor[T](), one: func(v wire.Value) (any, bool) { return get(v.Num) }}
}

func sizeOf[T any]() int { return int(reflect.TypeFor[T]().Size()) }

// as is a reading that cannot fail.
func as[In, T any](get func(In) T) func(In) (T, bool) {
	return func(in In) (T, bool) { return get(in), true }
}

func octet(b []byte) uint8       { return b[0] }
func word(b []byte) uint16       { return binary.BigEndian.Uint16(b) }
func doubleWord(b []byte) uint32 { return binary.BigEndian.Uint32(b) }
func longWord(b []byte) uint64   { return binary.BigEndian.Uint64(b) }

// The most octets of a number of variable length with 32 and with 64 bits.
const (
	variable32 = 5
	variable64 = 9
)

// kinds has the data types whose values are read, but for the texts and
// Date_And_Time, which travel as arrays. On the wire a type is told by the type
// of the value: a Date is a UInt there. S7CommPlusDriver demands these types.
var kinds = withSystemTypes(map[DataType]kind{
	1:  fixed(wire.TypeBool, 1, boolean),
	40: fixed(wire.TypeBool, 1, boolean),
	2:  fixed(wire.TypeByte, 1, as(octet)),
	3:  fixed(wire.TypeUSInt, 1, as(octet)),
	4:  fixed(wire.TypeWord, 2, as(word)),
	5:  fixed(wire.TypeInt, 2, as(func(b []byte) int16 { return int16(word(b)) })),
	6:  fixed(wire.TypeDWord, 4, as(doubleWord)),
	7:  variable(wire.TypeDInt, variable32, as(func(n uint64) int32 { return int32(int64(n)) })),
	8:  fixed(wire.TypeReal, 4, as(func(b []byte) float32 { return math.Float32frombits(doubleWord(b)) })),
	9:  fixed(wire.TypeUInt, 2, as(date)),
	10: variable(wire.TypeUDInt, variable32, timeOfDay(time.Millisecond)),
	11: variable(wire.TypeDInt, variable32, as(func(n uint64) time.Duration { return time.Duration(int64(n)) * time.Millisecond })),
	12: fixed(wire.TypeWord, 2, s5Time),
	48: fixed(wire.TypeLReal, 8, as(func(b []byte) float64 { return math.Float64frombits(longWord(b)) })),
	49: variable(wire.TypeULInt, variable64, as(func(n uint64) uint64 { return n })),
	50: variable(wire.TypeLInt, variable64, as(func(n uint64) int64 { return int64(n) })),
	51: fixed(wire.TypeLWord, 8, as(longWord)),
	52: fixed(wire.TypeUSInt, 1, as(octet)),
	53: fixed(wire.TypeUInt, 2, as(word)),
	54: variable(wire.TypeUDInt, variable32, as(func(n uint64) uint32 { return uint32(n) })),
	55: fixed(wire.TypeSInt, 1, as(func(b []byte) int8 { return int8(b[0]) })),
	61: fixed(wire.TypeUInt, 2, wideCharacter),
	64: variable(wire.TypeTimespan, variable64, as(func(n uint64) time.Duration { return time.Duration(int64(n)) })),
	65: variable(wire.TypeULInt, variable64, timeOfDay(time.Nanosecond)),
	66: fixed(wire.TypeTimestamp, 8, dateAndLongTime),
})

// withSystemTypes adds the types of the system, which are numbers with a name
// of their own.
func withSystemTypes(kinds map[DataType]kind) map[DataType]kind {
	for like, types := range map[DataType][]DataType{
		2:  {200},
		4:  {144, 145, 146, 147, 148, 149, 150, 151, 152, 153, 154, 155, 156, 168, 169, 170},
		5:  {160, 161, 162, 163, 164, 192, 193, 195, 196, 197},
		6:  {128, 129, 130, 134, 171},
		53: {173, 174, 175, 208, 209, 210},
		54: {201},
	} {
		for _, t := range types {
			kinds[t] = kinds[like]
		}
	}
	return kinds
}

// The data types that travel as arrays.
const (
	dataTypeDateAndTime DataType = 14
	dataTypeString      DataType = 19
	dataTypeWString     DataType = 62
)

// formOf returns the form of one value of a data type. length is the declared
// one of a text.
func formOf(t DataType, length uint16) (form, bool) {
	switch t {
	case dataTypeDateAndTime:
		return form{typ: wire.TypeUSInt, array: true, count: 8, size: 8, kept: sizeOf[time.Time](), value: typeTime, read: raw(dateAndTime)}, true
	case dataTypeString:
		n := int(length) + 2
		return form{typ: wire.TypeUSInt, array: true, count: n, size: n, kept: n, value: typeString, read: raw(text(length))}, true
	case dataTypeWString:
		n := int(length) + 2
		return form{typ: wire.TypeUInt, array: true, count: n, size: 2 * n, kept: 3 * n, value: typeString, read: raw(wideText(length))}, true
	}
	k, ok := kinds[t]
	return form{typ: k.typ, size: k.size, kept: k.kept, value: k.value, read: k.one}, ok
}

// arrayFormOf returns the form of an array of count values.
func arrayFormOf(t DataType, count int) (form, bool) {
	k := kinds[t]
	if k.array == nil {
		return form{}, false
	}
	return form{typ: k.typ, array: true, count: count, size: count * k.size, kept: count * k.kept, value: reflect.SliceOf(k.value), read: k.array}, true
}

func raw[T any](get func([]byte) (T, bool)) func(wire.Value) (any, bool) {
	return func(v wire.Value) (any, bool) { return get(v.Raw) }
}

// boolean takes the octets that the sources write, and no other one.
func boolean(b []byte) (bool, bool) { return b[0] == 1, b[0] <= 1 }

const lastWideCharacter = 0xD7FF // of a WChar, says Siemens

func wideCharacter(b []byte) (rune, bool) {
	c := word(b)
	return rune(c), c <= lastWideCharacter
}

// text reads a String: its declared length, its length, and the characters up
// to the declared length.
func text(declared uint16) func([]byte) (string, bool) {
	return func(b []byte) (string, bool) {
		if uint16(b[0]) != declared || b[1] > b[0] {
			return "", false
		}
		return string(b[2 : 2+int(b[1])]), true
	}
}

// wideText reads a WString, which is like a String with two octets for each number.
func wideText(declared uint16) func([]byte) (string, bool) {
	return func(b []byte) (string, bool) {
		length := word(b[2:])
		if word(b) != declared || length > declared {
			return "", false
		}
		s := make([]rune, length)
		for i := range s {
			var ok bool
			if s[i], ok = wideCharacter(b[4+2*i:]); !ok {
				return "", false
			}
		}
		return string(s), true
	}
}

func date(b []byte) time.Time {
	return time.Date(1990, time.January, 1+int(word(b)), 0, 0, 0, 0, time.UTC)
}

func timeOfDay(unit time.Duration) func(uint64) (time.Duration, bool) {
	return func(n uint64) (time.Duration, bool) {
		return time.Duration(n) * unit, n < uint64(24*time.Hour/unit)
	}
}

// decimal reads the two digits of an octet.
func decimal(b byte) (int, bool) { return int(b>>4)*10 + int(b&0xF), b>>4 <= 9 && b&0xF <= 9 }

// s5Time reads three digits, behind a number that says what one of them is: 10
// ms, 100 ms, 1 s or 10 s.
func s5Time(b []byte) (time.Duration, bool) {
	high, ok1 := decimal(b[0] & 0xF)
	low, ok2 := decimal(b[1])
	unit := 10 * time.Millisecond
	for range b[0] >> 4 & 3 {
		unit *= 10
	}
	return time.Duration(100*high+low) * unit, ok1 && ok2 && b[0]>>4 <= 3
}

// dateAndTime reads the digits of year, month, day, hour, minute, second and
// milliseconds. The last one is the day of the week, which follows from the date.
func dateAndTime(b []byte) (time.Time, bool) {
	var n [7]int
	for i := range n {
		var ok bool
		if n[i], ok = decimal(b[i]); !ok {
			return time.Time{}, false
		}
	}
	year, last := 1900+n[0], int(b[7]>>4)
	if n[0] < 90 {
		year += 100
	}
	t := time.Date(year, time.Month(n[1]), n[2], n[3], n[4], n[5], (10*n[6]+last)*int(time.Millisecond), time.UTC)
	// time.Date makes a day in March of the 30th of February.
	return t, t.Month() == time.Month(n[1]) && n[3] < 24 && n[4] < 60 && n[5] < 60 && last <= 9
}

// dateAndLongTime reads a LDT: nanoseconds since 1970.
func dateAndLongTime(b []byte) (time.Time, bool) {
	n := int64(longWord(b))
	return time.Unix(0, n).UTC(), n >= 0
}
