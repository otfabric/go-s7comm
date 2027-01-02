// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"fmt"
)

const (
	opRequest      = 0x31
	opResponse     = 0x32
	opNotification = 0x33
	// opResponse2 was seen from old firmware in place of opResponse.
	opResponse2 = 0x02

	requestHeaderSize  = 14
	responseHeaderSize = 10
	// notificationHeaderSize is what is in front of the payload of a notification.
	notificationHeaderSize = 5
)

// Function is the code of an operation.
type Function uint16

const (
	FuncExplore           Function = 0x04BB
	FuncCreateObject      Function = 0x04CA
	FuncDeleteObject      Function = 0x04D4
	FuncSetMultiVariables Function = 0x0542
	FuncGetMultiVariables Function = 0x054C
	FuncGetVarSubStreamed Function = 0x0586
	FuncInitSSL           Function = 0x05B3
	// funcError and funcError2 answer a request that the CPU refuses as a whole.
	funcError  Function = 0x04B1
	funcError2 Function = 0x05A9
)

func (f Function) String() string {
	switch f {
	case FuncExplore:
		return "Explore"
	case FuncCreateObject:
		return "CreateObject"
	case FuncDeleteObject:
		return "DeleteObject"
	case FuncSetMultiVariables:
		return "SetMultiVariables"
	case FuncGetMultiVariables:
		return "GetMultiVariables"
	case FuncGetVarSubStreamed:
		return "GetVarSubStreamed"
	case FuncInitSSL:
		return "InitSSL"
	case funcError, funcError2:
		return "Error"
	}
	return fmt.Sprintf("function 0x%04X", uint16(f))
}

// IsError reports whether f is the function of a reply that refuses a request.
func (f Function) IsError() bool { return f == funcError || f == funcError2 }

// Response is a reply or a notification.
type Response struct {
	// Notification is set for a message that answers no request. It has no
	// Function and no Sequence here, and Payload is for DecodeNotification.
	Notification bool
	// Subscription is the id of the subscription that a notification is for.
	Subscription uint32
	Function     Function
	Sequence     uint16
	Payload      []byte
	// Cut is that of the Message: it was too large, and Payload is not all of it.
	Cut bool
}

// DecodeResponse reads the header of a message from the CPU. Payload is a
// part of data, not a copy.
func DecodeResponse(data []byte) (Response, error) {
	c := cursor{b: data}
	h := c.bytes(responseHeaderSize)
	if c.err != nil {
		return Response{}, fmt.Errorf("response header: %w", c.err)
	}
	switch h[0] {
	case opNotification:
		return Response{Notification: true, Subscription: binary.BigEndian.Uint32(h[1:]), Payload: data[notificationHeaderSize:]}, nil
	case opResponse, opResponse2:
	default:
		return Response{}, fmt.Errorf("%w: operation 0x%02X is not a response", ErrMalformed, h[0])
	}
	return Response{
		Function: Function(binary.BigEndian.Uint16(h[3:])),
		Sequence: binary.BigEndian.Uint16(h[7:]),
		Payload:  data[c.off:],
	}, nil
}

// ReturnValue is the 64-bit result at the start of a reply.
type ReturnValue uint64

// Failed reports whether the value marks a refusal: bit 63, or a negative
// code in the low 16 bits. A value that is neither may still be other than 0:
// a CPU was seen to create a usable session with 0x4000800000000011.
func (v ReturnValue) Failed() bool { return v>>63 != 0 || v.Code() < 0 }

// Code is the signed number in the low 16 bits.
func (v ReturnValue) Code() int16 { return int16(v & 0xFFFF) }

func (v ReturnValue) String() string { return fmt.Sprintf("0x%016X (code %d)", uint64(v), v.Code()) }

// DecodeReturnValue reads the return value at the start of a payload. What
// follows it is not read.
func DecodeReturnValue(payload []byte) (ReturnValue, error) {
	c := cursor{b: payload}
	v := c.vu64()
	if c.err != nil {
		return 0, fmt.Errorf("return value: %w", c.err)
	}
	return ReturnValue(v), nil
}

const (
	eventFixedSize   = 16
	eventReturnValue = 40305
)

// Event is a system event: a message that a CPU sends by itself.
type Event struct {
	// Text is set when the event has one, such as LOGOUT. It is not checked
	// in any way: quote it before showing it.
	Text string
	// Fatal is set when the event ends the session: it has a return value
	// below 0, or a structure without one. Public implementations agree on
	// this and call it a guess.
	Fatal bool
	// Return is the return value, when there is one.
	Return int64
}

// DecodeEvent reads the data of a system event: four words of unknown
// meaning, then nothing, a text, or a structure whose values all have a fixed
// width, unlike anywhere else in the protocol.
func DecodeEvent(data []byte) (Event, error) {
	c := cursor{b: data}
	c.bytes(eventFixedSize)
	if c.err != nil {
		return Event{}, fmt.Errorf("system event: %w", c.err)
	}
	rest := data[eventFixedSize:]
	if len(rest) < 4 || binary.BigEndian.Uint32(rest) != uint32(typeStruct) {
		return Event{Text: string(rest)}, nil
	}
	c.u32() // the type
	c.u32() // the id of the structure
	for c.err == nil && c.left() > 0 {
		member := c.u32()
		if member == 0 {
			break
		}
		flags, typ := c.u16(), c.u16()
		width, ok := fixedWidth(typ)
		if c.err == nil && (flags != 0 || !ok) {
			c.fail(ErrUnsupported, "member %d with flags 0x%04X and type 0x%04X", member, flags, typ)
		}
		v := c.bytes(uint64(width))
		if c.err == nil && member == eventReturnValue {
			if typ != uint16(typeLInt) {
				c.fail(ErrMalformed, "return value of type 0x%04X", typ)
				break
			}
			r := int64(binary.BigEndian.Uint64(v))
			return Event{Fatal: r < 0, Return: r}, nil
		}
	}
	if c.err != nil {
		return Event{}, fmt.Errorf("system event: %w", c.err)
	}
	return Event{Fatal: true}, nil
}

// fixedWidth is the size of a value of type typ in a system event.
func fixedWidth(typ uint16) (int, bool) {
	if typ > 0xFF {
		return 0, false
	}
	switch t := byte(typ); t {
	case typeUDInt, typeDInt, typeAID:
		return 4, true
	case typeULInt, typeLInt, typeTimespan:
		return 8, true
	case typeNull:
		return 0, false
	default:
		return width(t)
	}
}
