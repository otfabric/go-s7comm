// SPDX-License-Identifier: MIT

package wire

// Type codes of values.
const (
	typeNull      = 0x00
	typeBool      = 0x01
	typeUSInt     = 0x02
	typeUInt      = 0x03
	typeUDInt     = 0x04
	typeULInt     = 0x05
	typeSInt      = 0x06
	typeInt       = 0x07
	typeDInt      = 0x08
	typeLInt      = 0x09
	typeByte      = 0x0A
	typeWord      = 0x0B
	typeDWord     = 0x0C
	typeLWord     = 0x0D
	typeReal      = 0x0E
	typeLReal     = 0x0F
	typeTimestamp = 0x10
	typeTimespan  = 0x11
	typeRID       = 0x12
	typeAID       = 0x13
	typeBlob      = 0x14
	typeWString   = 0x15
	typeStruct    = 0x17
)

// width is the size of the types whose values have a fixed one.
func width(typ byte) (int, bool) {
	switch typ {
	case typeNull:
		return 0, true
	case typeBool, typeUSInt, typeByte, typeSInt:
		return 1, true
	case typeUInt, typeWord, typeInt:
		return 2, true
	case typeDWord, typeReal, typeRID:
		return 4, true
	case typeLWord, typeLReal, typeTimestamp:
		return 8, true
	}
	return 0, false
}

// scalar is one value. Which field has it depends on typ.
type scalar struct {
	typ byte
	raw []byte // the octets of a fixed width, of a text or of a blob
	num uint64 // the types of variable length; a signed one as two's complement
}

// scalarBody reads a value after its type.
func (c *cursor) scalarBody(typ byte) scalar {
	s := scalar{typ: typ}
	if n, ok := width(typ); ok {
		s.raw = c.bytes(uint64(n))
		return s
	}
	switch typ {
	case typeUDInt, typeAID:
		s.num = uint64(c.vu32())
	case typeULInt:
		s.num = c.vu64()
	case typeDInt:
		s.num = uint64(int64(c.vi32()))
	case typeLInt, typeTimespan:
		s.num = uint64(c.vi64())
	case typeWString:
		s.raw = c.bytes(uint64(c.vu32()))
	case typeBlob:
		// A root id of 2 or more puts a header of 8 octets and flags in front.
		if c.vu32() > 1 {
			c.bytes(8)
			if f := c.vu32(); c.err == nil && f != 0x02 && f != 0x03 && f != 0x83 {
				c.fail(ErrUnsupported, "blob with flags 0x%02X", f)
			}
		}
		s.raw = c.bytes(uint64(c.vu32()))
	default:
		c.fail(ErrUnsupported, "value of type 0x%02X", typ)
	}
	return s
}

// scalar reads a value with its flags and type.
func (c *cursor) scalar() scalar {
	flags, typ := c.u8(), c.u8()
	if c.err == nil && flags&^0x80 != 0 {
		c.fail(ErrUnsupported, "value with flags 0x%02X", flags)
	}
	if c.err != nil {
		return scalar{}
	}
	return c.scalarBody(typ)
}

// value reads a value or an array and returns it when it is a single one.
//
// Arrays whose elements have no fixed width, blobs apart, are refused: the
// sources read them differently or not at all.
func (c *cursor) value() (s scalar, single bool) {
	if c.left() < 2 {
		c.fail(ErrMalformed, "input ends in front of a value")
		return scalar{}, false
	}
	flags, typ := c.b[c.off], c.b[c.off+1]
	switch flags {
	case 0x10, 0x90: // a number of elements
		c.off += 2
		count := uint64(c.vu32())
		if n, ok := width(typ); ok && n > 0 && typ != typeDWord && typ != typeLWord {
			c.bytes(count * uint64(n)) // at most 2^32 * 8
			return scalar{}, false
		}
		if typ != typeBlob {
			c.fail(ErrUnsupported, "array of type 0x%02X", typ)
		}
		// A blob has at least one octet, so the input ends before a hostile count does.
		for ; count > 0 && c.err == nil; count-- {
			c.scalarBody(typ)
		}
		return scalar{}, false
	case 0x40: // elements with a key each, up to key 0
		c.off += 2
		if typ != typeBlob && typ != typeWString {
			c.fail(ErrUnsupported, "sparse array of type 0x%02X", typ)
		}
		for c.err == nil && c.vu32() != 0 {
			c.scalarBody(typ)
		}
		return scalar{}, false
	}
	return c.scalar(), true
}
