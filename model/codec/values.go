// SPDX-License-Identifier: MIT

package codec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf8"
)

var (
	// ErrLength is returned by the Parse functions for data that has not
	// exactly the number of bytes of the type.
	ErrLength = errors.New("wrong number of bytes for the data type")
	// ErrOutOfRange is returned for bytes that are no value of the type, and
	// for a value that the type cannot hold exactly.
	ErrOutOfRange = errors.New("not a value of the data type")
)

const (
	// MaxStringLen is the largest length a STRING is declared with, in characters.
	MaxStringLen = 254
	// MaxWStringLen is the largest length a WSTRING is declared with, in characters.
	MaxWStringLen = 16382
	// maxWChar is the last character of WCHAR: $0000 to $D7FF.
	maxWChar = 0xD7FF
)

func wantLen(typ string, data []byte, n int) error {
	if len(data) != n {
		return fmt.Errorf("%s: %w: %d, want %d", typ, ErrLength, len(data), n)
	}
	return nil
}

func outOfRange(typ, format string, args ...any) error {
	return fmt.Errorf("%s: %w: %s", typ, ErrOutOfRange, fmt.Sprintf(format, args...))
}

func parse8(typ string, data []byte) (uint8, error) {
	if err := wantLen(typ, data, 1); err != nil {
		return 0, err
	}
	return data[0], nil
}

func parse16(typ string, data []byte) (uint16, error) {
	if err := wantLen(typ, data, 2); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(data), nil
}

func parse32(typ string, data []byte) (uint32, error) {
	if err := wantLen(typ, data, 4); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(data), nil
}

func parse64(typ string, data []byte) (uint64, error) {
	if err := wantLen(typ, data, 8); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(data), nil
}

// ParseBool returns one bit (0 to 7) of the byte that holds a BOOL.
func ParseBool(data []byte, bit int) (bool, error) {
	b, err := parse8("BOOL", data)
	if err != nil {
		return false, err
	}
	if bit < 0 || bit > 7 {
		return false, outOfRange("BOOL", "bit %d", bit)
	}
	return b>>bit&1 != 0, nil
}

// ParseByte decodes a BYTE.
func ParseByte(data []byte) (uint8, error) { return parse8("BYTE", data) }

// ParseWord decodes a WORD.
func ParseWord(data []byte) (uint16, error) { return parse16("WORD", data) }

// ParseDWord decodes a DWORD.
func ParseDWord(data []byte) (uint32, error) { return parse32("DWORD", data) }

// ParseLWord decodes a LWORD (S7-1500).
func ParseLWord(data []byte) (uint64, error) { return parse64("LWORD", data) }

// ParseSInt decodes a SINT.
func ParseSInt(data []byte) (int8, error) {
	v, err := parse8("SINT", data)
	return int8(v), err
}

// ParseUSInt decodes a USINT.
func ParseUSInt(data []byte) (uint8, error) { return parse8("USINT", data) }

// ParseInt decodes an INT.
func ParseInt(data []byte) (int16, error) {
	v, err := parse16("INT", data)
	return int16(v), err
}

// ParseUInt decodes a UINT.
func ParseUInt(data []byte) (uint16, error) { return parse16("UINT", data) }

// ParseDInt decodes a DINT.
func ParseDInt(data []byte) (int32, error) {
	v, err := parse32("DINT", data)
	return int32(v), err
}

// ParseUDInt decodes a UDINT.
func ParseUDInt(data []byte) (uint32, error) { return parse32("UDINT", data) }

// ParseLInt decodes a LINT (S7-1500).
func ParseLInt(data []byte) (int64, error) {
	v, err := parse64("LINT", data)
	return int64(v), err
}

// ParseULInt decodes a ULINT (S7-1500).
func ParseULInt(data []byte) (uint64, error) { return parse64("ULINT", data) }

// ParseReal decodes a REAL (IEEE 754). Every bit pattern is a value, NaN and
// the infinities included.
func ParseReal(data []byte) (float32, error) {
	v, err := parse32("REAL", data)
	return math.Float32frombits(v), err
}

// ParseLReal decodes a LREAL (IEEE 754). Every bit pattern is a value, NaN and
// the infinities included.
func ParseLReal(data []byte) (float64, error) {
	v, err := parse64("LREAL", data)
	return math.Float64frombits(v), err
}

// ParseChar decodes a CHAR: one byte in the code page of the PLC project.
// Only ASCII is the same in every code page.
func ParseChar(data []byte) (byte, error) { return parse8("CHAR", data) }

// ParseWChar decodes a WCHAR, U+0000 to U+D7FF.
func ParseWChar(data []byte) (rune, error) {
	v, err := parse16("WCHAR", data)
	if err != nil {
		return 0, err
	}
	if v > maxWChar {
		return 0, outOfRange("WCHAR", "16#%04X", v)
	}
	return rune(v), nil
}

// ParseString decodes a STRING[n] from its n+2 bytes. The maximum length in
// the first byte has to be n, and the current length in the second at most n.
// The result holds the bytes of the characters as they are, in the code page
// of the PLC project; only ASCII is the same in every code page.
func ParseString(data []byte, n int) (string, error) {
	if n < 0 || n > MaxStringLen {
		return "", outOfRange("STRING", "declared length %d", n)
	}
	if err := wantLen("STRING", data, n+2); err != nil {
		return "", err
	}
	if int(data[0]) != n {
		return "", outOfRange("STRING", "maximum length %d, declared %d", data[0], n)
	}
	if int(data[1]) > n {
		return "", outOfRange("STRING", "current length %d of at most %d", data[1], n)
	}
	return string(data[2 : 2+int(data[1])]), nil
}

// ParseWString decodes a WSTRING[n] from its 2*n+4 bytes to UTF-8. The maximum
// length in the first word has to be n, and the current length in the second at
// most n. Each character is a WCHAR, U+0000 to U+D7FF.
func ParseWString(data []byte, n int) (string, error) {
	if n < 0 || n > MaxWStringLen {
		return "", outOfRange("WSTRING", "declared length %d", n)
	}
	if err := wantLen("WSTRING", data, 2*n+4); err != nil {
		return "", err
	}
	if m := int(binary.BigEndian.Uint16(data)); m != n {
		return "", outOfRange("WSTRING", "maximum length %d, declared %d", m, n)
	}
	cur := int(binary.BigEndian.Uint16(data[2:]))
	if cur > n {
		return "", outOfRange("WSTRING", "current length %d of at most %d", cur, n)
	}
	out := make([]byte, 0, cur)
	for i := range cur {
		c := binary.BigEndian.Uint16(data[4+2*i:])
		if c > maxWChar {
			return "", outOfRange("WSTRING", "character %d is 16#%04X", i+1, c)
		}
		out = utf8.AppendRune(out, rune(c))
	}
	return string(out), nil
}

// EncodeLWord encodes a LWORD (S7-1500).
func EncodeLWord(val uint64) []byte { return binary.BigEndian.AppendUint64(nil, val) }

// EncodeSInt encodes a SINT.
func EncodeSInt(val int8) []byte { return []byte{byte(val)} }

// EncodeUSInt encodes a USINT.
func EncodeUSInt(val uint8) []byte { return []byte{val} }

// EncodeUInt encodes a UINT.
func EncodeUInt(val uint16) []byte { return EncodeWord(val) }

// EncodeUDInt encodes a UDINT.
func EncodeUDInt(val uint32) []byte { return EncodeDWord(val) }

// EncodeLInt encodes a LINT (S7-1500).
func EncodeLInt(val int64) []byte { return EncodeLWord(uint64(val)) }

// EncodeULInt encodes a ULINT (S7-1500).
func EncodeULInt(val uint64) []byte { return EncodeLWord(val) }

// EncodeLReal encodes a LREAL (IEEE 754).
func EncodeLReal(val float64) []byte { return EncodeLWord(math.Float64bits(val)) }

// EncodeChar encodes a CHAR: one byte in the code page of the PLC project.
func EncodeChar(val byte) []byte { return []byte{val} }

// EncodeWChar encodes a WCHAR. A character after U+D7FF is refused.
func EncodeWChar(val rune) ([]byte, error) {
	if val < 0 || val > maxWChar {
		return nil, outOfRange("WCHAR", "%U", val)
	}
	return EncodeWord(uint16(val)), nil
}

// EncodeStringN encodes val as a STRING[n], n+2 bytes, with zeros after the
// last character. It refuses a val of more than n bytes, where EncodeString
// cuts it. The bytes of val are written as they are: outside ASCII the caller
// converts them to the code page of the PLC project first.
func EncodeStringN(val string, n int) ([]byte, error) {
	if n < 0 || n > MaxStringLen {
		return nil, outOfRange("STRING", "declared length %d", n)
	}
	if len(val) > n {
		return nil, outOfRange("STRING", "%d characters in STRING[%d]", len(val), n)
	}
	buf := make([]byte, n+2)
	buf[0], buf[1] = byte(n), byte(len(val))
	copy(buf[2:], val)
	return buf, nil
}

// EncodeWString encodes the UTF-8 string val as a WSTRING[n], 2*n+4 bytes, with
// zeros after the last character. It refuses a val of more than n characters,
// one with a character after U+D7FF, and one that is not UTF-8.
func EncodeWString(val string, n int) ([]byte, error) {
	if n < 0 || n > MaxWStringLen {
		return nil, outOfRange("WSTRING", "declared length %d", n)
	}
	if !utf8.ValidString(val) {
		return nil, outOfRange("WSTRING", "not UTF-8")
	}
	cur := utf8.RuneCountInString(val)
	if cur > n {
		return nil, outOfRange("WSTRING", "%d characters in WSTRING[%d]", cur, n)
	}
	buf := make([]byte, 0, 2*n+4)
	buf = binary.BigEndian.AppendUint16(buf, uint16(n))
	buf = binary.BigEndian.AppendUint16(buf, uint16(cur))
	for _, r := range val {
		if r > maxWChar {
			return nil, outOfRange("WSTRING", "%U", r)
		}
		buf = binary.BigEndian.AppendUint16(buf, uint16(r))
	}
	return buf[:2*n+4], nil
}
