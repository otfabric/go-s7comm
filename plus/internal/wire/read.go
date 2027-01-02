// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"fmt"
)

// Address says where a value is: in a data block, or in one of the areas. No offset
// is in it: a CPU finds the value by the numbers that its types give.
type Address struct {
	// Block is the id of the data block or of the area.
	Block uint32
	// Path has the number of the member in the type of the block, that of the
	// member in it, and so on. After an array comes the position of the element,
	// and after an element that is a structure a 1.
	Path []uint32
}

// The areas, from the inputs to the timers, and the sub-area that has their values.
// That of a data block is refused for them: four public clients have this one, and the
// README has the reports of CPUs that answered it.
const (
	firstArea   = 80
	lastArea    = 84
	idAreaValue = 3736
)

// subArea is the part of a block or of an area that has its values.
func (a Address) subArea() uint32 {
	if a.Block >= firstArea && a.Block <= lastArea {
		return idAreaValue
	}
	return idActualValue
}

// numbers is the count of numbers in an address: the checksum, the block, how
// many follow, and the sub-area, in front of the path.
func (a Address) numbers() uint32 { return uint32(4 + len(a.Path)) }

func (a Address) append(b []byte) []byte {
	b = append(b, 0) // no checksum of the symbol, so the CPU compares none
	b = appendVLQ(b, a.Block)
	b = appendVLQ(b, uint32(1+len(a.Path)))
	b = appendVLQ(b, a.subArea())
	for _, n := range a.Path {
		b = appendVLQ(b, n)
	}
	return b
}

// Size is the number of octets that the address takes in a request.
func (a Address) Size() int { return len(a.append(nil)) }

// ReadOverhead is the most that ReadValues has around the addresses.
const ReadOverhead = 64

// ReadValues returns the request for the values at the addresses.
func ReadValues(seq uint16, session, integrity uint32, addresses ...Address) []byte {
	b := appendHeader(nil, FuncGetMultiVariables, seq, session, flagsSession)
	b = append(b, 0, 0, 0, 0) // no link
	b = appendVLQ(b, uint32(len(addresses)))
	numbers := uint32(0)
	for _, a := range addresses {
		numbers += a.numbers()
	}
	b = appendVLQ(b, numbers)
	for _, a := range addresses {
		b = a.append(b)
	}
	return append(appendVLQ(appendQualifier(b), integrity), 0, 0, 0, 0)
}

// Value types that a reader of values has to know.
const (
	TypeBool      = typeBool
	TypeUSInt     = typeUSInt
	TypeUInt      = typeUInt
	TypeUDInt     = typeUDInt
	TypeULInt     = typeULInt
	TypeSInt      = typeSInt
	TypeInt       = typeInt
	TypeDInt      = typeDInt
	TypeLInt      = typeLInt
	TypeByte      = typeByte
	TypeWord      = typeWord
	TypeDWord     = typeDWord
	TypeLWord     = typeLWord
	TypeReal      = typeReal
	TypeLReal     = typeLReal
	TypeTimestamp = typeTimestamp
	TypeTimespan  = typeTimespan
)

// Value is a value in the reply to ReadValues.
type Value struct {
	// Type is one of the types above, or another one.
	Type byte
	// Array is set for an array, which may have one element or none.
	Array bool
	// Count is the number of elements of an array, and 0 otherwise.
	Count int
	// Raw has the octets of a type with a fixed width, of all elements of an
	// array. It is part of the input and not a copy.
	Raw []byte
	// Num has a value of a type of variable length: UDInt, DInt, ULInt, LInt or
	// Timespan. A signed one is in two's complement.
	Num uint64
}

// Item is the answer for one address.
type Item struct {
	// Answered is set when the reply has a value or an error for the address.
	Answered bool
	// Refused is the return value with which the CPU refused this one, or 0.
	Refused ReturnValue
	// Value is good when the address was answered and not refused.
	Value Value
}

// DecodeValues reads the payload of the reply to ReadValues for n addresses,
// after a return value that it does not look at: a CPU sends one that is not 0
// also when it refuses some of the addresses and has the values of the others.
//
// The lists of the values and of the errors give the number of the address with
// each. An address may be in both, as a recording shows: then its value is empty.
func DecodeValues(payload []byte, n int) ([]Item, error) {
	c := cursor{b: payload}
	c.vu64()
	items := c.items(n)
	c.vu32() // the integrity id
	if end := c.u32(); c.err == nil && end != 0 {
		c.fail(ErrMalformed, "%08x in place of the end", end)
	}
	if c.err == nil && c.left() > 0 {
		c.fail(ErrMalformed, "%d octets too many", c.left())
	}
	if c.err != nil {
		return nil, fmt.Errorf("reply to GetMultiVariables: %w", c.err)
	}
	return items, nil
}

// items reads the two lists.
func (c *cursor) items(n int) []Item {
	items := make([]Item, n)
	for i := c.itemNumber(n); i > 0; i = c.itemNumber(n) {
		if items[i-1].Answered {
			c.fail(ErrMalformed, "a second value of item %d", i)
			break
		}
		items[i-1] = Item{Answered: true, Value: c.itemValue()}
	}
	for i := c.itemNumber(n); i > 0; i = c.itemNumber(n) {
		if items[i-1].Refused != 0 || items[i-1].Value.Type != typeNull {
			c.fail(ErrMalformed, "an error of item %d, which has one or a value", i)
			break
		}
		refused := ReturnValue(c.vu64())
		if c.err == nil && refused == 0 {
			c.fail(ErrMalformed, "an error of item %d that is none", i)
		}
		items[i-1] = Item{Answered: true, Refused: refused}
	}
	return items
}

// itemNumber reads the number of the next item of a list, from 1 to n, or 0 at
// its end and after a failure.
func (c *cursor) itemNumber(n int) int {
	i := c.vu32()
	if c.err == nil && uint64(i) > uint64(n) {
		c.fail(ErrMalformed, "item %d, and only %d were asked for", i, n)
	}
	if c.err != nil {
		return 0
	}
	return int(i)
}

// itemValue reads a value or an array of a type with a fixed width, up to four
// octets. Such arrays are recorded with elements of one, two and four octets.
// For longer ones and for those of variable length there are only sources.
func (c *cursor) itemValue() Value {
	flags, typ := c.u8(), c.u8()
	if flags&^0x80 != 0x10 {
		if c.err == nil && flags&^0x80 != 0 {
			c.fail(ErrUnsupported, "value with flags 0x%02X", flags)
		}
		if c.err != nil {
			return Value{}
		}
		s := c.scalarBody(typ)
		return Value{Type: typ, Raw: s.raw, Num: s.num}
	}
	size, _ := width(typ) // 0 for a type that has none
	if c.err == nil && (size == 0 || size > 4) {
		c.fail(ErrUnsupported, "array of type 0x%02X", typ)
	}
	count := c.vu32()
	raw := c.bytes(uint64(count) * uint64(size)) // at most 2^32 * 4
	if c.err != nil {
		return Value{}
	}
	return Value{Type: typ, Array: true, Count: int(count), Raw: raw}
}

// ReadTypeID returns the request for the id of the type of a data block. It
// reads no value of the program.
func ReadTypeID(seq uint16, session, block, integrity uint32) []byte {
	return ReadValues(seq, session, integrity, TypeIDAddress(block))
}

// TypeIDAddress is where the id of the type of a data block is, for a request for more
// than one. s7commplus-python and S7CommPlusDriver ask for those of many blocks at once.
func TypeIDAddress(block uint32) Address {
	return Address{Block: block, Path: []uint32{lidTypeInfo}}
}

// DecodeTypeID reads the payload of the reply to ReadTypeID: the id, or the
// return value with which the CPU refused the one item.
func DecodeTypeID(payload []byte) (id uint32, refused ReturnValue, err error) {
	items, err := DecodeValues(payload, 1)
	if err != nil {
		return 0, 0, err
	}
	return items[0].TypeID()
}

// TypeID reads the answer for a TypeIDAddress, as DecodeTypeID does.
func (item Item) TypeID() (id uint32, refused ReturnValue, err error) {
	switch {
	case !item.Answered:
		return 0, 0, fmt.Errorf("reply to GetMultiVariables: %w: neither a value nor an error", ErrMalformed)
	case item.Refused != 0:
		return 0, item.Refused, nil
	case item.Value.Type != typeRID || item.Value.Array:
		return 0, 0, fmt.Errorf("reply to GetMultiVariables: %w: id of a type as a value of type 0x%02X", ErrUnsupported, item.Value.Type)
	default:
		return binary.BigEndian.Uint32(item.Value.Raw), 0, nil
	}
}
