// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
)

// Nothing in this module calls what is in this file, and in checksum.go, except its
// tests: a test in module plus holds that. ADR 0006, which has the conditions for a
// write, is proposed and not accepted.

// ErrValue marks a value that is not sent: one of another Go type than the member has,
// NaN or an infinity.
var ErrValue = errors.New("no value for this type")

// dataBlocks is the upper half of the id of every data block.
const dataBlocks = 0x8A0E

// writable has the types of members that NewWrite takes, with the type on the wire. It is
// the one in which a CPU gives the value. That is reported for reading, and recorded for none.
//
// That a CPU takes it is reported by node-red-contrib-s7-plus (README: CPU 1511-1 PN V2.9 and
// 6ES7 512-1DM03 V4.1, and without the types of 64 bits CPU 1211C V4.7), and recorded for
// none. What is recorded is the opposite: a CPU 1512C-1 PN V2.9 refuses a UInt for a Word and
// a USInt for a Byte. So a type that only looks alike is not good enough.
var writable = map[byte]byte{
	1:          typeBool,     // Bool
	memberBool: typeBool,     // Bool in a data block with optimized access
	2:          typeByte,     // Byte
	4:          typeWord,     // Word
	5:          typeInt,      // Int
	6:          typeDWord,    // DWord
	7:          typeDInt,     // DInt
	8:          typeReal,     // Real
	11:         typeDInt,     // Time, in milliseconds
	48:         typeLReal,    // LReal
	49:         typeULInt,    // ULInt
	50:         typeLInt,     // LInt
	51:         typeLWord,    // LWord
	52:         typeUSInt,    // USInt
	53:         typeUInt,     // UInt
	54:         typeUDInt,    // UDInt
	55:         typeSInt,     // SInt
	64:         typeTimespan, // LTime, in nanoseconds
}

// Write is one value for one member of a data block. Only NewWrite makes one that can be
// sent.
type Write struct {
	address []byte // with the checksum
	numbers uint32 // in the address
	value   []byte // with its flags and type
}

// NewWrite checks what a request to write one value needs.
//
// member is the type of the member, as Member.Type has it, and v a value of the Go type
// that goes with it: bool, uint8 (USInt, Byte), uint16 (UInt, Word), uint32 (UDInt, DWord),
// uint64 (ULInt, LWord), int8, int16, int32 (DInt, and Time in milliseconds), int64 (LInt,
// and LTime in nanoseconds), float32 or float64. Nothing is converted. NewWrite cannot see
// whether the member is an array: the path has to go to one element.
//
// checksum is that of PathChecksum. A 0 would ask the CPU to compare nothing, and is an
// error. That a CPU compares another one is reported and not recorded, and one test server
// does not: it is no check that a caller can rely on.
func NewWrite(a Address, checksum uint32, member byte, v any) (Write, error) {
	typ, ok := writable[member]
	switch {
	case !ok:
		return Write{}, fmt.Errorf("%w: a write of a member of type %d", ErrUnsupported, member)
	case a.Block>>16 != dataBlocks || len(a.Path) == 0 || a.Path[0] == lidTypeInfo:
		return Write{}, fmt.Errorf("%w: a write to %08X %d, which is no member of a data block", ErrUnsupported, a.Block, a.Path)
	case checksum == 0:
		return Write{}, fmt.Errorf("%w: a write without a checksum", ErrUnsupported)
	}
	value := appendValue([]byte{0, typ}, typ, v)
	if value == nil {
		return Write{}, fmt.Errorf("%w: %T %v for a member of type %d", ErrValue, v, v, member)
	}
	return Write{
		// The address is the one of a read, which begins with a checksum of 0.
		address: append(appendVLQ(nil, checksum), a.append(nil)[1:]...),
		numbers: a.numbers(),
		value:   value,
	}, nil
}

// appendValue appends v when it is of the Go type for typ, and returns nil otherwise.
func appendValue(b []byte, typ byte, v any) []byte {
	switch v := v.(type) {
	case bool:
		if typ == typeBool && v {
			return append(b, 1)
		} else if typ == typeBool {
			return append(b, 0)
		}
	case uint8:
		if typ == typeUSInt || typ == typeByte {
			return append(b, v)
		}
	case int8:
		if typ == typeSInt {
			return append(b, byte(v))
		}
	case uint16:
		if typ == typeUInt || typ == typeWord {
			return binary.BigEndian.AppendUint16(b, v)
		}
	case int16:
		if typ == typeInt {
			return binary.BigEndian.AppendUint16(b, uint16(v))
		}
	case uint32:
		switch typ {
		case typeDWord:
			return binary.BigEndian.AppendUint32(b, v)
		case typeUDInt:
			return appendVLQ(b, v)
		}
	case int32:
		if typ == typeDInt {
			return appendSigned(b, int64(v))
		}
	case uint64:
		switch typ {
		case typeLWord:
			return binary.BigEndian.AppendUint64(b, v)
		case typeULInt:
			return appendGroups(b, v, (bits.Len64(v|1)+6)/7)
		}
	case int64:
		if typ == typeLInt || typ == typeTimespan {
			return appendSigned(b, v)
		}
	case float32:
		if typ == typeReal && finite(float64(v)) {
			return binary.BigEndian.AppendUint32(b, math.Float32bits(v))
		}
	case float64:
		if typ == typeLReal && finite(v) {
			return binary.BigEndian.AppendUint64(b, math.Float64bits(v))
		}
	}
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// appendSigned appends v in the fewest groups of seven bits that keep its sign.
func appendSigned(b []byte, v int64) []byte {
	significant := bits.Len64(uint64(v^v>>63)) + 1 // with one bit for the sign
	return appendGroups(b, uint64(v), (significant+6)/7)
}

// appendGroups appends the last n groups of seven bits of v, and for more than eight all
// 64 bits: eight groups, and an octet with the last eight bits.
func appendGroups(b []byte, v uint64, n int) []byte {
	if n > 8 {
		for shift := 57; shift >= 8; shift -= 7 {
			b = append(b, byte(v>>shift)|0x80)
		}
		return append(b, byte(v))
	}
	for n--; n > 0; n-- {
		b = append(b, byte(v>>(7*n))|0x80)
	}
	return append(b, byte(v&0x7f))
}

// WriteValue returns the request that writes one value, or nil for a Write that NewWrite
// did not make.
//
// integrity is counted apart from that of the requests that read: S7CommPlusDriver,
// s7commplus-python and s7commplus-lean have one counter for each.
//
// No request of this form over TLS is recorded. The sources agree on it: the addresses as
// in a read, then each value behind its number, and a 0.
func WriteValue(seq uint16, session, integrity uint32, w Write) []byte {
	if w.value == nil {
		return nil
	}
	b := appendHeader(nil, FuncSetMultiVariables, seq, session, flagsSession)
	b = append(b, 0, 0, 0, 0, 1) // no link, one value
	b = appendVLQ(b, w.numbers)
	b = append(b, w.address...)
	b = append(b, 1) // the number of the value
	b = append(b, w.value...)
	b = appendQualifier(append(b, 0))
	return append(appendVLQ(b, integrity), 0, 0, 0, 0)
}

// WriteOutcome is what a reply says about a write.
type WriteOutcome uint8

const (
	// WriteUnclear is the zero value: the reply does not say what was done. The value may
	// have been written.
	WriteUnclear WriteOutcome = iota
	// WriteAcknowledged says that the CPU reported success. It does not say that the value
	// is still there.
	WriteAcknowledged
	// WriteRefused says that the CPU refused the value.
	WriteRefused
)

// WriteReply is the reply to WriteValue.
type WriteReply struct {
	Outcome WriteOutcome
	// Return is the return value of the whole reply, and Refused the one with which the CPU
	// refused the value. Refused is 0 unless Outcome is WriteRefused.
	Return, Refused ReturnValue
}

// someRefused is the return value of a reply with a list of the values that were refused. It
// is this number and no other with the same code: the rest of it names a part of the CPU, and
// has more that no source explains. A CPU 1512C-1 PN V2.9 sent it over TLS, in each of the
// recorded replies with a refusal, and the members that are not in the list were written.
const someRefused ReturnValue = 0x202C800000E50013

// What is known to refuse a write, with the evidence. What is not here may have been written.
var (
	// refusedValue has the errors of a value in the list.
	refusedValue = map[ReturnValue]string{
		0x800989001176FFFE: "a value of another type than the member. Recorded with someRefused; read back, no such value was written",
	}
	// refusedWhole has the return values of a reply without a list that refuses the whole
	// request. No source has one that a CPU sent to a write, so it is empty.
	refusedWhole = map[ReturnValue]string{}
)

// DecodeWriteReply reads the payload of the reply to WriteValue. The outcome is WriteUnclear
// exactly when there is an error.
//
// A reply is recorded for two cases: with the return value 0 and no value listed all were
// written, and with someRefused those that are listed were not. Everything else is an error,
// and so is a reply that is cut, goes on behind its end or contradicts itself. Above all any
// other return value: the sources take it for a refusal of the whole request, and have no
// reply of a CPU that shows it.
func DecodeWriteReply(payload []byte) (WriteReply, error) {
	value, refused, err := decodeWrites(payload, 1)
	switch {
	case err != nil:
		return WriteReply{Return: value}, err
	case value == 0:
		return WriteReply{Outcome: WriteAcknowledged}, nil
	}
	return WriteReply{Outcome: WriteRefused, Return: value, Refused: refused[0]}, nil
}

// decodeWrites is DecodeWriteReply for a request with n values, as the recorded ones have.
// It returns for each of them the return value that refused it, or 0. With an error, value
// is what could be read of the return value.
func decodeWrites(payload []byte, n int) (value ReturnValue, refused []ReturnValue, err error) {
	c := cursor{b: payload}
	value = ReturnValue(c.vu64())
	refused, listed := c.refusals(n)
	c.vu32() // the integrity id
	if end := c.u32(); c.err == nil && end != 0 {
		c.fail(ErrMalformed, "%08x in place of the end", end)
	}
	if c.err == nil && c.left() > 0 {
		c.fail(ErrMalformed, "%d octets too many", c.left())
	}
	_, whole := refusedWhole[value]
	switch {
	case c.err != nil:
	case listed > 0 && value != someRefused, listed == 0 && value == someRefused:
		c.fail(ErrMalformed, "return value %s, and %d values that were refused", value, listed)
	case whole:
		for i := range refused {
			refused[i] = value
		}
	case value != 0 && value != someRefused:
		c.fail(ErrUnsupported, "return value %s, of which nothing shows what it means for a write", value)
	default:
		for i, r := range refused {
			if _, known := refusedValue[r]; r != 0 && !known {
				c.fail(ErrUnsupported, "value %d has the error %s, of which nothing shows that it was not written", i+1, r)
			}
		}
	}
	if c.err != nil {
		return value, nil, fmt.Errorf("reply to SetMultiVariables: %w", c.err)
	}
	return value, refused, nil
}

// refusals reads the list of the values that were refused, and says how many there are.
func (c *cursor) refusals(n int) (refused []ReturnValue, listed int) {
	refused = make([]ReturnValue, n)
	for i := c.itemNumber(n); i > 0; i = c.itemNumber(n) {
		r := ReturnValue(c.vu64())
		switch {
		case c.err != nil:
		case r == 0:
			c.fail(ErrMalformed, "an error of value %d that is none", i)
		case refused[i-1] != 0:
			c.fail(ErrMalformed, "a second error of value %d", i)
		}
		refused[i-1] = r
		listed++
	}
	return refused, listed
}
