// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"fmt"
)

// Object classes, attributes and other numbers of the session.
const (
	idRelationNew          = 211  // asks the CPU to choose the id of the new object
	idClassSubscrs         = 255  // the class of the container for subscriptions
	idServerSessions       = 285  // the object that sessions are created in
	idClassSession         = 287  // the class of a session
	idClientRID            = 300  // attribute of a session
	idSessionVersion       = 306  // attribute of a session, sent back to set it up
	idSystemPAOM           = 319  // member of the session version: the text that names the device
	idObjectQualifier      = 1256 // a structure that ends requests
	idParentRID            = 1257 // its members
	idCompositionAID       = 1258 //
	idKeyQualifier         = 1259 //
	sessionCreate          = 288  // the session id in the header of the request that creates one
	clientRID              = 0x80C3C901
	flagsInit         byte = 0x30
	flagsCreate       byte = 0x36
	flagsSession      byte = 0x34
)

// Elements of an object tree.
const (
	elemObject    = 0xA1
	elemObjectEnd = 0xA2
	elemAttribute = 0xA3
	elemRelation  = 0xA4
)

// maxDepth bounds how deep objects and structures may be nested. A reply that
// opens a session has 3 levels.
const maxDepth = 32

func appendHeader(b []byte, f Function, seq uint16, session uint32, flags byte) []byte {
	b = append(b, opRequest, 0, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(f))
	b = append(b, 0, 0)
	b = binary.BigEndian.AppendUint16(b, seq)
	b = binary.BigEndian.AppendUint32(b, session)
	return append(b, flags)
}

// InitSSL returns the request that asks for TLS. It is sent in the clear.
func InitSSL(seq uint16) []byte {
	return binary.BigEndian.AppendUint32(appendHeader(nil, FuncInitSSL, seq, 0, flagsInit), 0)
}

// CreateSession returns the request that creates a session. It has only what
// S7CommPlusDriver sends: no name of the client, and no role.
func CreateSession(seq uint16) []byte {
	b := appendHeader(nil, FuncCreateObject, seq, sessionCreate, flagsCreate)
	b = binary.BigEndian.AppendUint32(b, idServerSessions)
	b = append(b, 0x00, typeUDInt, 0)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = appendObject(b, idClassSession)
	b = appendVLQ(append(b, elemAttribute), idClientRID)
	b = binary.BigEndian.AppendUint32(append(b, 0x00, typeRID), clientRID)
	b = append(appendObject(b, idClassSubscrs), elemObjectEnd)
	b = append(b, elemObjectEnd)
	return binary.BigEndian.AppendUint32(b, 0)
}

func appendObject(b []byte, class uint32) []byte {
	b = binary.BigEndian.AppendUint32(append(b, elemObject), idRelationNew)
	return append(appendVLQ(b, class), 0, 0) // no flags, no attribute
}

// SetupSession returns the request that sends the session version back to the
// CPU, which completes the session. version is a value in its wire form.
func SetupSession(seq uint16, session uint32, version []byte) []byte {
	b := appendHeader(nil, FuncSetMultiVariables, seq, session, flagsSession)
	b = binary.BigEndian.AppendUint32(b, session)
	b = append(b, 1, 1) // one value, one address
	b = appendVLQ(b, idSessionVersion)
	b = append(b, 1) // the number of the value
	b = append(b, version...)
	b = appendQualifier(append(b, 0))
	return binary.BigEndian.AppendUint32(b, 0)
}

// DeleteSession returns the request that deletes the session.
//
// The sources do not agree on its payload. This is the layout of
// S7CommPlusDriver, which names the object to delete, as both lines do when
// they delete a subscription; s7commplus-python and its family send four
// zero octets for a session.
func DeleteSession(seq uint16, session, integrity uint32) []byte {
	b := appendHeader(nil, FuncDeleteObject, seq, session, flagsSession)
	b = binary.BigEndian.AppendUint32(b, session)
	b = appendQualifier(append(b, 0))
	b = appendVLQ(b, integrity)
	return binary.BigEndian.AppendUint32(b, 0)
}

func appendQualifier(b []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, idObjectQualifier)
	b = append(appendVLQ(b, idParentRID), 0x00, typeRID, 0, 0, 0, 0)
	b = append(appendVLQ(b, idCompositionAID), 0x00, typeAID, 0)
	b = append(appendVLQ(b, idKeyQualifier), 0x00, typeUDInt, 0)
	return append(b, 0)
}

// SessionReply is the answer to CreateSession.
type SessionReply struct {
	Return ReturnValue
	// Session is the id of the session.
	Session uint32
	// Container is the id of the object in it for its subscriptions, which the request
	// asks for, or 0 when the CPU gave none.
	Container uint32
	// Version is the session version as SetupSession sends it back: the text
	// that names the device is empty in it.
	Version []byte
	// Device is that text, such as "1;6ES7 512-1DK01-0AB0 ;V2.9". It is not
	// checked in any way.
	Device string
}

// DecodeSessionReply reads the payload of the reply to CreateSession. When
// the CPU refused, it returns a reply with only Return, and no error.
func DecodeSessionReply(payload []byte) (SessionReply, error) {
	c := cursor{b: payload}
	r := SessionReply{Return: ReturnValue(c.vu64())}
	if c.err == nil && r.Return.Failed() {
		return SessionReply{Return: r.Return}, nil
	}
	count := c.u8()
	for i := range count {
		switch id := c.vu32(); i {
		case 0:
			r.Session = id
		case 1:
			r.Container = id
		}
	}
	if c.err == nil && r.Session == 0 {
		c.fail(ErrMalformed, "no id of the new session")
	}
	t := tree{c: &c}
	t.read()
	if c.err == nil && t.end == 0 {
		c.fail(ErrMalformed, "no session version")
	}
	if c.err != nil {
		return SessionReply{}, fmt.Errorf("reply to CreateObject: %w", c.err)
	}
	if t.devEnd == 0 {
		r.Version = append([]byte(nil), payload[t.start:t.end]...)
		return r, nil
	}
	r.Device = t.device
	r.Version = append([]byte(nil), payload[t.start:t.devStart]...)
	r.Version = append(r.Version, 0x00, typeWString, 0)
	r.Version = append(r.Version, payload[t.devEnd:t.end]...)
	return r, nil
}

// tree reads one object with all that is in it, and keeps where the session
// version of the outermost object is. When that attribute occurs more than
// once, the last one counts.
type tree struct {
	c     *cursor
	stack []byte // elemObject or typeStruct for every level that is open

	// Offsets of the session version, and of the value of the device in it.
	// An end of 0 means that there is none.
	start, end       int
	inVersion        bool
	devStart, devEnd int
	device           string
}

func (t *tree) read() {
	c := t.c
	if e := c.u8(); c.err == nil && e != elemObject {
		c.fail(ErrMalformed, "element 0x%02X in place of an object", e)
	}
	t.object()
	for c.err == nil && len(t.stack) > 0 {
		if t.stack[len(t.stack)-1] == typeStruct {
			t.member()
		} else {
			t.element()
		}
	}
}

func (t *tree) push(kind byte) {
	if len(t.stack) == maxDepth {
		t.c.fail(ErrLimit, "more than %d levels", maxDepth)
		return
	}
	t.stack = append(t.stack, kind)
}

func (t *tree) pop() { t.stack = t.stack[:len(t.stack)-1] }

// object reads the start of an object, after the code of the element.
func (t *tree) object() {
	c := t.c
	c.u32()  // relation
	c.vu32() // class
	c.vu32() // flags
	if c.vu32() != 0 {
		c.vu32() // flags of the attribute
	}
	t.push(elemObject)
}

// element reads one element of an object.
func (t *tree) element() {
	c := t.c
	switch e := c.u8(); {
	case c.err != nil:
	case e == elemObject:
		t.object()
	case e == elemObjectEnd:
		t.pop()
	case e == elemRelation:
		c.vu32()
		c.u32()
	case e == elemAttribute:
		if id := c.vu32(); id == idSessionVersion && len(t.stack) == 1 {
			t.start, t.end, t.devStart, t.devEnd, t.device = c.off, 0, 0, 0, ""
			t.inVersion = true
		}
		if _, _, isStruct := t.slot(); !isStruct && t.inVersion {
			t.inVersion, t.end = false, c.off
		}
	default:
		c.fail(ErrUnsupported, "element 0x%02X", e)
	}
}

// member reads one member of a structure, or its end.
func (t *tree) member() {
	c := t.c
	key := c.vu32()
	if c.err != nil {
		return
	}
	if key == 0 {
		t.pop()
		if t.inVersion && len(t.stack) == 1 {
			t.inVersion, t.end = false, c.off
		}
		return
	}
	start, top := c.off, t.inVersion && len(t.stack) == 2
	s, single, _ := t.slot()
	if top && key == idSystemPAOM && single && s.typ == typeWString && c.err == nil {
		t.devStart, t.devEnd, t.device = start, c.off, string(s.raw)
	}
}

// slot reads a value, or the start of a structure and opens it.
func (t *tree) slot() (s scalar, single, isStruct bool) {
	c := t.c
	if c.left() < 2 || c.b[c.off] != 0 || c.b[c.off+1] != typeStruct {
		s, single = c.value()
		return s, single, false
	}
	c.off += 2
	// Structures with these ids are one block of octets, not members.
	if id := c.u32(); id > 0x90000000 && id < 0x9FFFFFFF || id > 0x02000000 && id < 0x02FFFFFF {
		c.fail(ErrUnsupported, "packed structure 0x%08X", id)
	}
	t.push(typeStruct)
	return scalar{}, false, true
}
