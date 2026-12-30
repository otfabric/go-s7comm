// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
)

var (
	// ErrMalformed marks input that does not have the expected layout.
	ErrMalformed = errors.New("malformed S7commPlus data")
	// ErrUnsupported marks a layout that exists and that this package does not read.
	ErrUnsupported = errors.New("unsupported S7commPlus data")
	// ErrLimit marks input that is larger or deeper than a limit of this package.
	ErrLimit = errors.New("S7commPlus limit exceeded")
)

// cursor reads b from off. The first failure stays in err, and every later
// read returns zero values, so that a caller may check err once for a group
// of reads. A loop over input must check it in every round.
type cursor struct {
	b   []byte
	off int
	err error
}

func (c *cursor) fail(kind error, format string, args ...any) {
	if c.err == nil {
		c.err = fmt.Errorf("%w at octet %d: %s", kind, c.off, fmt.Sprintf(format, args...))
	}
}

func (c *cursor) left() int { return len(c.b) - c.off }

// bytes returns the next n octets, without a copy. n comes from the wire and
// is compared as a uint64, so that it cannot wrap where int has 32 bits.
func (c *cursor) bytes(n uint64) []byte {
	if c.err != nil {
		return nil
	}
	if n > uint64(c.left()) {
		c.fail(ErrMalformed, "%d octets needed, %d left", n, c.left())
		return nil
	}
	p := c.b[c.off : c.off+int(n) : c.off+int(n)]
	c.off += int(n)
	return p
}

func (c *cursor) u8() byte {
	if p := c.bytes(1); p != nil {
		return p[0]
	}
	return 0
}

func (c *cursor) u16() uint16 {
	if p := c.bytes(2); p != nil {
		return binary.BigEndian.Uint16(p)
	}
	return 0
}

func (c *cursor) u32() uint32 {
	if p := c.bytes(4); p != nil {
		return binary.BigEndian.Uint32(p)
	}
	return 0
}

// groups reads a quantity of variable length: groups of seven bits, the most
// significant first, with bit 7 set in every octet but the last. It reads at
// most limit groups and says whether the last one it read was marked as the last.
func (c *cursor) groups(limit int) (v uint64, n int, ended bool) {
	for n < limit {
		o := c.u8()
		if c.err != nil {
			return 0, n, false
		}
		v = v<<7 | uint64(o&0x7f)
		n++
		if o&0x80 == 0 {
			return v, n, true
		}
	}
	return v, n, false
}

// vu32 reads an unsigned quantity that must fit 32 bits, in at most 5 groups.
func (c *cursor) vu32() uint32 {
	v, _, ended := c.groups(5)
	if c.err != nil {
		return 0
	}
	if !ended || v > math.MaxUint32 {
		c.fail(ErrMalformed, "variable-length value does not fit 32 bits")
		return 0
	}
	return uint32(v)
}

// vu64 reads an unsigned quantity of 64 bits. When all 8 groups continue, a
// ninth octet follows that carries 8 bits.
func (c *cursor) vu64() uint64 {
	v, _, ended := c.groups(8)
	if !ended {
		v = v<<8 | uint64(c.u8())
	}
	if c.err != nil {
		return 0
	}
	return v
}

// vi32 is vu32 for a signed value: two's complement over the groups read.
func (c *cursor) vi32() int32 {
	v, n, ended := c.groups(5)
	if c.err != nil {
		return 0
	}
	s := signed(v, n)
	if !ended || s < math.MinInt32 || s > math.MaxInt32 {
		c.fail(ErrMalformed, "variable-length value does not fit 32 bits")
		return 0
	}
	return int32(s)
}

// vi64 is vu64 for a signed value.
func (c *cursor) vi64() int64 {
	v, n, ended := c.groups(8)
	if ended {
		return signed(v, n)
	}
	v = v<<8 | uint64(c.u8())
	if c.err != nil {
		return 0
	}
	return int64(v)
}

// signed extends the sign of v, which has n groups of seven bits (1 to 8).
func signed(v uint64, n int) int64 {
	shift := 64 - 7*uint(n)
	return int64(v<<shift) >> shift
}

// appendVLQ appends v in the fewest groups of seven bits. It writes no value
// that needs more than 8 groups: the requests here have 32-bit values only.
func appendVLQ(b []byte, v uint32) []byte {
	for n := (bits.Len32(v|1) + 6) / 7; n > 1; n-- {
		b = append(b, byte(v>>(7*(n-1)))|0x80)
	}
	return append(b, byte(v&0x7f))
}
