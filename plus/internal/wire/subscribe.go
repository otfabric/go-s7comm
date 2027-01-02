// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"fmt"
	"strconv"
)

// Numbers of a subscription: its class and its attributes. The names are those of
// S7CommPlusDriver. The recorded requests have all of them, in this order.
const (
	idObjectName        = 233 // ObjectVariableTypeName
	idClassSubscription = 1001
	idMissedSendings    = 1002
	idSubsystemError    = 1003
	idRouteMode         = 1040
	idActive            = 1041
	idReferenceList     = 1048
	idCycleTime         = 1049 // in milliseconds
	idDisabled          = 1051
	idCount             = 1052
	idCreditLimit       = 1053
	idTicks             = 1054
	idUnnamed           = 1055 // no source has a name for it
	idFunctionClass     = 1082

	// functionClassData makes a subscription of values. Another number is for alarms,
	// and this package has none of them.
	functionClassData = 0
	// routeMode is what a recorded subscription of values has. S7CommPlusDriver says of
	// it: all values first, then those that changed, and a notification in each cycle,
	// empty when nothing changed.
	routeMode = 0x14
	// firstRelation is the number of the first new object in the request for it.
	firstRelation = 0x7FFFC001
	// newList and oneItem begin the list and each item in it. The lower half of the
	// second is the count of the numbers from the sub-area on.
	newList = 0x80000000
	oneItem = 0x80040000
	// flagsAddresses marks an array of UDInt with addresses in it.
	flagsAddresses byte = 0x20
)

// maxRelations is how many numbers there are from firstRelation on, up to the largest
// one with 31 bits.
const maxRelations = 0x7FFFFFFF - firstRelation + 1

// Subscription says what CreateSubscription asks for.
type Subscription struct {
	// Container is the object that the subscriptions of a session are created in. The
	// CPU gives its id when it creates the session.
	Container uint32
	// Number counts the subscriptions of a session, from 0. The name of the object and
	// its number in the request come from it.
	Number uint32
	// Counter is the change counter, 1 to 255. Each notification has it.
	Counter byte
	// Cycle is the time between two looks at the values, in milliseconds.
	Cycle uint32
}

// CreateSubscription returns the request for a subscription of the values at the
// addresses. Each notification gives them by their position here, counted from 1.
//
// The limit for what the CPU sends without being asked again is set to none. So no
// other request belongs to a subscription, but the one that deletes it.
func CreateSubscription(seq uint16, session, integrity uint32, s Subscription, addresses ...Address) []byte {
	relation := firstRelation + s.Number%maxRelations
	name := "Subscription_" + strconv.FormatUint(uint64(relation), 10)

	b := appendHeader(nil, FuncCreateObject, seq, session, flagsSession)
	b = binary.BigEndian.AppendUint32(b, s.Container)
	b = append(b, 0x00, typeUDInt, 0)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = appendVLQ(b, integrity)

	b = binary.BigEndian.AppendUint32(append(b, elemObject), relation)
	b = append(appendVLQ(b, idClassSubscription), 0, 0) // no flags, no attribute
	b = appendVLQ(appendAttribute(b, idObjectName, 0, typeWString), uint32(len(name)))
	b = append(b, name...)
	b = append(appendAttribute(b, idFunctionClass, 0, typeUSInt), functionClassData)
	b = append(appendAttribute(b, idMissedSendings, 0, typeUInt), 0, 0)
	b = append(appendAttribute(b, idSubsystemError, 0, typeLInt), 0)
	b = append(appendAttribute(b, idRouteMode, 0, typeUSInt), routeMode)
	b = append(appendAttribute(b, idActive, 0, typeBool), 1)

	b = appendAttribute(b, idReferenceList, flagsAddresses, typeUDInt)
	numbers := uint32(3)
	for _, a := range addresses {
		numbers += 2 + a.numbers()
	}
	b = appendVLQ(b, numbers)
	b = appendVLQ(b, newList|uint32(s.Counter)<<16)
	b = appendVLQ(b, 0) // nothing to remove
	b = appendVLQ(b, uint32(len(addresses)))
	for i, a := range addresses {
		b = appendReference(b, uint32(i+1), a)
	}

	b = appendVLQ(appendAttribute(b, idCycleTime, 0, typeUDInt), s.Cycle)
	b = append(appendAttribute(b, idDisabled, 0, typeUSInt), 0)
	b = append(appendAttribute(b, idCount, 0, typeUSInt), 0)
	b = append(appendAttribute(b, idCreditLimit, 0, typeInt), 0xFF, 0xFF) // -1, none
	b = append(appendAttribute(b, idTicks, 0, typeUInt), 0xFF, 0xFF)
	b = append(appendAttribute(b, idUnnamed, 0, typeUSInt), 0)
	return append(b, elemObjectEnd, 0, 0, 0, 0)
}

func appendAttribute(b []byte, id uint32, flags, typ byte) []byte {
	return append(appendVLQ(append(b, elemAttribute), id), flags, typ)
}

// appendReference appends an address as the list of a subscription has it.
func appendReference(b []byte, number uint32, a Address) []byte {
	b = appendVLQ(b, oneItem|uint32(1+len(a.Path)))
	b = appendVLQ(b, number)
	b = append(b, 0)
	b = appendVLQ(b, a.Block)
	b = append(b, 0) // no checksum of the symbol, so the CPU compares none
	b = appendVLQ(b, a.subArea())
	for _, n := range a.Path {
		b = appendVLQ(b, n)
	}
	return b
}

// SubscribedSize is the number of octets that an address takes in a request for a
// subscription, at the position number.
func SubscribedSize(a Address, number uint32) int { return len(appendReference(nil, number, a)) }

// SubscriptionOverhead is the most that CreateSubscription has around the addresses.
const SubscriptionOverhead = 164

// DeleteSubscription returns the request that deletes the subscription.
func DeleteSubscription(seq uint16, session, subscription, integrity uint32) []byte {
	b := appendHeader(nil, FuncDeleteObject, seq, session, flagsSession)
	b = binary.BigEndian.AppendUint32(b, subscription)
	b = appendQualifier(append(b, 0))
	b = appendVLQ(b, integrity)
	return binary.BigEndian.AppendUint32(b, 0)
}

// DecodeCreated reads the payload of the reply to CreateSubscription. It gives the
// return value, and the id of the new object. What follows that is not read.
//
// A CPU may create the object and refuse the request all the same, says
// S7CommPlusDriver. So there can be an id beside a value that refuses. It is 0 when that
// has not exactly one: what is behind a refusal may be something else.
func DecodeCreated(payload []byte) (value ReturnValue, id uint32, err error) {
	c := cursor{b: payload}
	value = ReturnValue(c.vu64())
	if c.err == nil {
		n := c.u8()
		if n > 0 {
			id = c.vu32()
		}
		if value.Failed() && (c.err != nil || n != 1) {
			return value, 0, nil
		}
	}
	if c.err == nil && id == 0 && !value.Failed() {
		c.fail(ErrMalformed, "no id of the new subscription")
	}
	if c.err != nil {
		return 0, 0, fmt.Errorf("reply to CreateObject: %w", c.err)
	}
	return value, id, nil
}

// Codes of the records in a notification.
const (
	recordsEnd   = 0x00
	recordError1 = 0x03
	recordError2 = 0x13
	recordValue  = 0x92 // with the number in four octets
	recordValue2 = 0x9B // with the number in variable length
)

// Notification is what a CPU sends for a subscription.
type Notification struct {
	// Tick counts up to the limit that the client gave, and stays 0 without one.
	Tick byte
	// Sequence is the number of the notification.
	Sequence uint32
	// Time is the time of the CPU in microseconds since 1970, in UTC, or 0 when the
	// notification has none.
	Time uint64
	// Counter is the change counter of the subscription.
	Counter byte
	// Items are the records, in the order of the CPU. There is none when no value
	// changed.
	Items []Notified
}

// Notified is a record in a Notification.
type Notified struct {
	// Number is that of the address, from 1.
	Number int
	// Refused is the code with which the CPU says that there is no value, or 0.
	Refused byte
	// Value is good when Refused is 0.
	Value Value
}

// DecodeNotification reads a notification of a subscription for n addresses, behind
// the id of the subscription. See Response.
//
// What follows the records is not read: four zero octets in the recordings. For a
// subscription of alarms it would be an object.
func DecodeNotification(payload []byte, n int) (Notification, error) {
	c := cursor{b: payload}
	c.bytes(6) // 04 00 00 00 00 00 in every recording
	m := Notification{Tick: c.u8(), Sequence: c.vu32(), Counter: c.u8()}
	if c.err == nil && m.Counter == 0 {
		// The counter is never 0. This is the first octet of a time.
		if t := c.bytes(7); c.err == nil {
			m.Time = binary.BigEndian.Uint64(append([]byte{0}, t...))
		}
		m.Counter = c.u8()
	}
	for c.err == nil {
		code := c.u8()
		if c.err != nil || code == recordsEnd {
			break
		}
		var number uint32
		switch code {
		case recordValue, recordError1, recordError2:
			number = c.u32()
		case recordValue2:
			number = c.vu32()
		default:
			c.fail(ErrUnsupported, "record 0x%02X", code)
		}
		if c.err != nil {
			break
		}
		if number == 0 || uint64(number) > uint64(n) {
			c.fail(ErrMalformed, "item %d, and only %d were asked for", number, n)
			break
		}
		for _, other := range m.Items { // there are few
			if other.Number == int(number) {
				c.fail(ErrMalformed, "item %d twice", number)
			}
		}
		item := Notified{Number: int(number)}
		if code == recordError1 || code == recordError2 {
			item.Refused = code
		} else {
			item.Value = c.itemValue()
		}
		if c.err == nil {
			m.Items = append(m.Items, item)
		}
	}
	if c.err != nil {
		return Notification{}, fmt.Errorf("notification: %w", c.err)
	}
	return m, nil
}
