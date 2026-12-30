// SPDX-License-Identifier: MIT

package model

import "fmt"

// ItemType is the type of a typed item: its transport size on the wire.
type ItemType uint8

// The item types of classic S7comm. A longer type (LREAL, DTL, a string, a
// structure) has none: read it as TypeByte with its size as the count.
const (
	TypeBit     ItemType = 0x01
	TypeByte    ItemType = 0x02
	TypeChar    ItemType = 0x03
	TypeWord    ItemType = 0x04
	TypeInt     ItemType = 0x05
	TypeDWord   ItemType = 0x06
	TypeDInt    ItemType = 0x07
	TypeReal    ItemType = 0x08
	TypeCounter ItemType = 0x1C // only in AreaCounter
	TypeTimer   ItemType = 0x1D // only in AreaTimer
)

var itemTypes = map[ItemType]struct {
	name string
	size int
}{
	TypeBit: {"BIT", 1}, TypeByte: {"BYTE", 1}, TypeChar: {"CHAR", 1},
	TypeWord: {"WORD", 2}, TypeInt: {"INT", 2}, TypeCounter: {"COUNTER", 2}, TypeTimer: {"TIMER", 2},
	TypeDWord: {"DWORD", 4}, TypeDInt: {"DINT", 4}, TypeReal: {"REAL", 4},
}

// String returns the name of the type, or its code in hex.
func (t ItemType) String() string {
	if d, ok := itemTypes[t]; ok {
		return d.name
	}
	return fmt.Sprintf("0x%02X", uint8(t))
}

// Size is the number of data bytes of one element, 0 for an unknown type. A
// bit is one byte, 0 or 1.
func (t ItemType) Size() int { return itemTypes[t].size }

// Item is one typed item, or an array of Count elements that follow each other.
type Item struct {
	Area     Area
	DBNumber int // only for AreaDB
	Start    int // byte offset; the number of the first element for timers and counters
	Bit      int // 0 to 7 for TypeBit, 0 for every other type
	Type     ItemType
	Count    int // elements, at least 1; 1 for TypeBit
}

// Size is the number of data bytes of the item.
func (it Item) Size() int { return it.Count * it.Type.Size() }
