// SPDX-License-Identifier: MIT

package model

import "testing"

func TestItemTypes(t *testing.T) {
	for typ, want := range map[ItemType]struct {
		name string
		size int // of three elements
	}{
		TypeBit: {"BIT", 3}, TypeByte: {"BYTE", 3}, TypeChar: {"CHAR", 3},
		TypeWord: {"WORD", 6}, TypeInt: {"INT", 6}, TypeCounter: {"COUNTER", 6}, TypeTimer: {"TIMER", 6},
		TypeDWord: {"DWORD", 12}, TypeDInt: {"DINT", 12}, TypeReal: {"REAL", 12},
		0: {"0x00", 0}, 0x09: {"0x09", 0},
	} {
		if typ.String() != want.name || (Item{Type: typ, Count: 3}).Size() != want.size {
			t.Errorf("%#x: %s, %d bytes, want %+v", uint8(typ), typ, Item{Type: typ, Count: 3}.Size(), want)
		}
	}
}
