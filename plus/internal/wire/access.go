// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// idProtectionLevel is the attribute of a session with its effective protection level.
const idProtectionLevel = 1842

// ReadAccessLevel returns the request for the protection level of the session.
func ReadAccessLevel(seq uint16, session, integrity uint32) []byte {
	b := appendHeader(nil, FuncGetVarSubStreamed, seq, session, flagsSession)
	b = binary.BigEndian.AppendUint32(b, session)
	b = appendVLQ(append(b, 0x20, typeUDInt, 1), idProtectionLevel) // an array of one address
	b = append(appendQualifier(b), 0, 1)                            // two octets of unknown meaning
	return append(appendVLQ(b, integrity), 0, 0, 0, 0)
}

// DecodeAccessLevel reads the payload of the reply to ReadAccessLevel: the
// number of the level, which can be any. A return value other than 0 is an error.
//
// An octet of unknown meaning is in front of the value. It is 0 in the
// recordings, and another one is refused. So is a value that is no UDInt: a
// server was seen to answer with something else than the level.
//
// Four zero octets end the recorded replies, which are of sessions with a session
// key. The test server of s7commplus-python leaves them out over TLS, and what a CPU
// does there is not known. So both are accepted, and nothing else is.
func DecodeAccessLevel(payload []byte) (uint32, error) {
	c := cursor{b: payload}
	if value := ReturnValue(c.vu64()); c.err == nil && value != 0 {
		c.fail(ErrUnsupported, "return value %s", value)
	}
	unknown, flags, typ := c.u8(), c.u8(), c.u8()
	if c.err == nil && (unknown != 0 || flags != 0 || typ != typeUDInt) {
		c.fail(ErrUnsupported, "%02X %02X %02X in front of the level", unknown, flags, typ)
	}
	level := c.vu32()
	c.vu32() // the integrity id
	if end := payload[c.off:]; c.err == nil && len(end) > 0 && !bytes.Equal(end, make([]byte, 4)) {
		c.fail(ErrMalformed, "%d octets in place of the end", len(end))
	}
	if c.err != nil {
		return 0, fmt.Errorf("reply to GetVarSubStreamed: %w", c.err)
	}
	return level, nil
}
