// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"unicode/utf16"
)

// Relation ids, attributes and other numbers of browsing.
const (
	// ProgramID is the object whose children are the blocks of the program.
	ProgramID = 3
	// AttrName is the attribute with the name of an object.
	AttrName = 233
	// AttrNumber is the attribute with the number of a block.
	AttrNumber = 2521

	idActualValue = 2550 // the sub-area with the values of a data block
	lidTypeInfo   = 1    // in it, the id of the type of the block
)

// The lists of a type object, next to the elements in session.go.
const (
	elemMembers = 0xAB
	elemNames   = 0xAC
)

const (
	// maxItems bounds the objects, the members and the names in one reply,
	// each by itself.
	maxItems = 1 << 16
	// maxName bounds the name of an object, in octets.
	maxName = 1024
	// arrayRanks is the number of dimensions that a member has room for.
	arrayRanks = 6
)

// Codes of the two types of members that have a declared length.
const (
	memberString  = 19
	memberWString = 62
)

// Explore returns the request for the object id with everything in it, and
// for the attributes attrs of each object, or all of them when there are none.
func Explore(seq uint16, session, id, integrity uint32, attrs ...uint32) []byte {
	b := appendHeader(nil, FuncExplore, seq, session, flagsSession)
	b = binary.BigEndian.AppendUint32(b, id)
	b = append(b,
		0, // the id of the request
		1, // with the children
		1, // unknown; the public clients send 1
		0, // without the parents
		0) // no objects follow
	b = appendVLQ(b, uint32(len(attrs)))
	for _, a := range attrs {
		b = appendVLQ(b, a)
	}
	return append(appendVLQ(b, integrity), 0, 0, 0, 0, 0)
}

// ReadTypeID returns the request for the id of the type of a data block. It
// reads no value of the program.
func ReadTypeID(seq uint16, session, block, integrity uint32) []byte {
	b := appendHeader(nil, FuncGetMultiVariables, seq, session, flagsSession)
	b = append(b, 0, 0, 0, 0, // no link
		1, // one item
		5, // of so many numbers
		0) // no checksum of the symbol
	b = appendVLQ(b, block)
	b = append(b, 2) // the numbers below
	b = append(appendVLQ(b, idActualValue), lidTypeInfo)
	return append(appendVLQ(appendQualifier(b), integrity), 0, 0, 0, 0)
}

// DecodeTypeID reads the payload of the reply to ReadTypeID: the id, or the
// return value with which the CPU refused the one item.
func DecodeTypeID(payload []byte) (id uint32, refused ReturnValue, err error) {
	c := cursor{b: payload}
	c.vu64()
	values, errs := 0, 0
	for n := c.vu32(); n != 0 && c.err == nil; n = c.vu32() {
		if values++; n != 1 || values > 1 {
			c.fail(ErrMalformed, "value of item %d, and only one was asked for", n)
			break
		}
		if s := c.scalar(); c.err == nil && s.typ != typeRID {
			c.fail(ErrUnsupported, "id of a type as a value of type 0x%02X", s.typ)
		} else if c.err == nil {
			id = binary.BigEndian.Uint32(s.raw)
		}
	}
	for n := c.vu32(); n != 0 && c.err == nil; n = c.vu32() {
		if errs++; n != 1 || errs > 1 {
			c.fail(ErrMalformed, "error of item %d, and only one was asked for", n)
			break
		}
		refused = ReturnValue(c.vu64())
	}
	if c.err == nil && values+errs != 1 {
		c.fail(ErrMalformed, "%d values and %d errors for one item", values, errs)
	}
	if c.err != nil {
		return 0, 0, fmt.Errorf("reply to GetMultiVariables: %w", c.err)
	}
	return id, refused, nil
}

// Object is an object in the reply to Explore. Only what has a field here is
// kept of it.
type Object struct {
	ID    uint32
	Class uint32
	// Name is not checked in any way: quote it before showing it.
	Name string
	// Number is that of a block, when HasNumber is set.
	Number    uint32
	HasNumber bool

	// Members and Names are the two lists of a type object. A member and its
	// name have the same position in them.
	Members []Member
	Names   []string
	// Err says what of the object is not understood. The other fields are good.
	Err error
}

// Member is a member of a type object, without its name.
type Member struct {
	ID       uint32
	Type     byte
	Flags    uint16
	BitFlags byte
	// Dimensions are in the order in which they are written, the last one
	// being the one that varies fastest.
	Dimensions []Dimension
	// Length is the declared length of a text, or of each one in an array.
	Length uint16
	// Struct is the id of the type that the member has, or 0.
	Struct uint32
	// Err says what of the member is not understood. The other fields are good.
	Err error
}

// Dimension is one dimension of an array.
type Dimension struct {
	Lower int32
	Count uint32
}

// DecodeExplore reads the payload of the reply to Explore, which the CPU did
// not refuse. The objects come in the order of the reply, a parent in front
// of its children.
//
// Between the return value and the first object a CPU has two numbers, which
// the recordings show. The test server of s7commplus-python leaves them out.
// No object id that a source names begins with the octet that begins an
// object, which tells the two apart.
func DecodeExplore(payload []byte) ([]Object, error) {
	e := explored{tree: tree{c: &cursor{b: payload}}}
	c := e.c
	c.vu64()
	if c.left() > 0 && c.b[c.off] != elemObject {
		c.u32()  // an id
		c.vu32() // the integrity id
	}
	for c.err == nil && c.left() > 0 && c.b[c.off] == elemObject {
		c.off++
		e.object()
		for c.err == nil && len(e.stack) > 0 {
			if e.stack[len(e.stack)-1] == typeStruct {
				e.member()
			} else {
				e.element()
			}
		}
	}
	if end := c.bytes(4); c.err == nil && binary.BigEndian.Uint32(end) != 0 {
		c.fail(ErrMalformed, "%x in place of the end of the objects", end)
	}
	if c.left() > 0 {
		c.vu32() // the test server has the integrity id here
	}
	if c.err == nil && c.left() > 0 {
		c.fail(ErrMalformed, "%d octets too many", c.left())
	}
	if c.err != nil {
		return nil, fmt.Errorf("reply to Explore: %w", c.err)
	}
	return e.objects, nil
}

// explored collects the objects of a tree.
type explored struct {
	tree
	objects        []Object
	open           []int // the objects that are open, as indices of objects
	members, names int
}

func (e *explored) object() {
	c := e.c
	o := Object{ID: c.u32(), Class: c.vu32()}
	c.vu32() // flags
	if c.vu32() != 0 {
		c.vu32() // flags of the attribute
	}
	if len(e.objects) == maxItems {
		c.fail(ErrLimit, "more than %d objects", maxItems)
	}
	e.push(elemObject)
	if c.err == nil {
		e.open = append(e.open, len(e.objects))
		e.objects = append(e.objects, o)
	}
}

func (e *explored) element() {
	c := e.c
	o := &e.objects[e.open[len(e.open)-1]]
	switch code := c.u8(); {
	case c.err != nil:
	case code == elemObject:
		e.object()
	case code == elemObjectEnd:
		e.pop()
		e.open = e.open[:len(e.open)-1]
	case code == elemRelation:
		c.vu32()
		c.u32()
	case code == elemAttribute:
		id := c.vu32()
		s, single, isStruct := e.slot()
		if c.err == nil && (id == AttrName || id == AttrNumber) {
			o.set(id, s, single && !isStruct)
		}
	case code == elemMembers:
		o.Members = append(o.Members, e.memberList()...)
	case code == elemNames:
		o.Names = append(o.Names, e.nameList()...)
	default:
		c.fail(ErrUnsupported, "element 0x%02X", code)
	}
}

// set keeps an attribute, or says why it cannot.
func (o *Object) set(id uint32, s scalar, single bool) {
	switch {
	case single && id == AttrName && s.typ == typeWString && len(s.raw) <= maxName:
		o.Name = text(s.raw)
	case single && id == AttrName && s.typ == typeWString:
		o.Err = fmt.Errorf("%w: name of %d octets", ErrLimit, len(s.raw))
	case single && id == AttrNumber && s.typ == typeUInt:
		o.Number, o.HasNumber = uint32(binary.BigEndian.Uint16(s.raw)), true
	case single && id == AttrNumber && s.typ == typeUDInt:
		o.Number, o.HasNumber = uint32(s.num), true
	default:
		o.Err = fmt.Errorf("%w: attribute %d in an unknown form", ErrUnsupported, id)
	}
}

// text returns a name as UTF-8, which a CPU sends as such. The test server of
// s7commplus-python sends UTF-16, which has octets of 0 for the letters that
// names mostly have; names of a program have no such octet otherwise.
func text(raw []byte) string {
	if len(raw)%2 != 0 || bytes.IndexByte(raw, 0) < 0 {
		return string(raw)
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.BigEndian.Uint16(raw[2*i:])
	}
	return string(utf16.Decode(units))
}

// blocks calls read for each element of a list: blocks with their size in
// front, up to one of size 0. An element does not cross the end of a block.
func (e *explored) blocks(prefix uint64, n *int, read func(*cursor)) {
	c := e.c
	for first := true; c.err == nil; first = false {
		size := c.u16()
		if size == 0 {
			return
		}
		end := cursor{b: c.b, off: c.off}
		end.bytes(uint64(size))
		if end.err != nil {
			c.err = end.err
			return
		}
		in := cursor{b: c.b[:end.off], off: c.off}
		if first {
			in.bytes(prefix)
		}
		for in.err == nil && in.left() > 0 {
			if *n == maxItems {
				in.fail(ErrLimit, "more than %d elements in the lists", maxItems)
				break
			}
			*n++
			read(&in)
		}
		c.off, c.err = in.off, in.err
	}
}

func (e *explored) memberList() (list []Member) {
	e.blocks(4, &e.members, func(c *cursor) { // a number of unknown use comes first
		if m := decodeMember(c); c.err == nil {
			list = append(list, m)
		}
	})
	return list
}

func (e *explored) nameList() (list []string) {
	e.blocks(0, &e.names, func(c *cursor) {
		name := c.bytes(uint64(c.u8()))
		if end := c.u8(); c.err == nil && end != 0 {
			c.fail(ErrMalformed, "octet 0x%02X in place of the end of a name", end)
		}
		if c.err == nil {
			list = append(list, string(name))
		}
	})
	return list
}

func (c *cursor) le16() uint16 {
	if p := c.bytes(2); p != nil {
		return binary.LittleEndian.Uint16(p)
	}
	return 0
}

func (c *cursor) le32() uint32 {
	if p := c.bytes(4); p != nil {
		return binary.LittleEndian.Uint32(p)
	}
	return 0
}

// The layouts of what follows the flags of a member. Those of 1 to 7 are the
// same as those of 8 to 14.
const (
	layoutFBArray     = 0
	layoutPlain       = 1
	layoutText        = 2
	layoutArray       = 3
	layoutMatrix      = 4
	layoutStruct      = 5
	layoutStructArray = 6
	layoutStructs     = 7 // of more than one dimension
	layoutFB          = 15
)

// decodeMember reads one member. The offsets in it, and the order of the two
// numbers of each pair of offsets, are not settled, and are skipped.
func decodeMember(c *cursor) Member {
	m := Member{ID: c.le32()}
	c.le32() // checksum of the symbol
	m.Type, m.Flags, m.BitFlags = c.u8(), c.u16(), c.u8()
	layout := m.Flags >> 12
	if layout > layoutStructs && layout != layoutFB {
		layout -= 7
	}

	lengths := [2]uint16{c.le16(), c.le16()}
	if layout == layoutPlain {
		m.setLength(c, layout, lengths)
		return m
	}
	c.bytes(8) // offsets
	var count uint32
	switch layout {
	case layoutArray, layoutStructArray:
		m.Dimensions = []Dimension{{int32(c.le32()), c.le32()}}
	case layoutMatrix, layoutStructs:
		c.le32() // a lower bound; each dimension has its own below
		count = c.le32()
		m.setDimensions(c, count)
	}
	switch layout {
	case layoutStructArray, layoutStructs:
		c.bytes(8) // sizes of the structure
		fallthrough
	case layoutStruct, layoutFB, layoutFBArray:
		m.Struct = c.le32()
		c.bytes(16)
	}
	switch layout {
	case layoutFB:
		c.bytes(8)
	case layoutFBArray:
		c.bytes(6*4 + 2*4*arrayRanks)
		m.refuse(c, "an array of function block instances: how it gives its dimensions is not known")
	}
	m.setLength(c, layout, lengths)
	return m
}

// refuse says what is not understood of m, unless something else was before.
func (m *Member) refuse(c *cursor, format string, args ...any) {
	if c.err == nil && m.Err == nil {
		m.Err = fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
	}
}

// setDimensions reads the bounds and the counts of all dimensions, which come
// with the last one of the declaration first. count is the number of elements.
func (m *Member) setDimensions(c *cursor, count uint32) {
	var dims [arrayRanks]Dimension
	for i := range dims {
		dims[i].Lower = int32(c.le32())
	}
	rank, product, gap := 0, uint64(1), false
	for i := range dims {
		n := c.le32()
		dims[i].Count = n
		if n == 0 {
			continue
		}
		gap = gap || rank != i
		rank++
		if product <= uint64(count) { // so that it cannot wrap
			product *= uint64(n)
		}
	}
	if c.err != nil {
		return
	}
	if rank == 0 || gap || product != uint64(count) {
		m.refuse(c, "an array of %d elements whose dimensions do not make that number", count)
		return
	}
	m.Dimensions = make([]Dimension, rank)
	for i := range rank {
		m.Dimensions[rank-1-i] = dims[i]
	}
}

// setLength sets the declared length of a text. The two numbers are that
// length and the size with the two that stand in front of a text, and which
// comes first differs between the layouts. So the smaller one is the length,
// and only when the other one is that size: in characters, or in octets for
// the elements of an array.
func (m *Member) setLength(c *cursor, layout uint16, lengths [2]uint16) {
	if m.Type != memberString && m.Type != memberWString {
		return
	}
	low, high := min(lengths[0], lengths[1]), max(lengths[0], lengths[1])
	switch layout {
	case layoutText, layoutArray, layoutMatrix:
		size := uint32(low) + 2
		if m.Type == memberWString && layout != layoutText {
			size *= 2
		}
		if uint32(high) == size {
			m.Length = low
			return
		}
	}
	m.refuse(c, "a text with the numbers %d and %d for its length", lengths[0], lengths[1])
}
