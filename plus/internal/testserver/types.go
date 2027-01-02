// SPDX-License-Identifier: MIT

package testserver

import (
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// Member is a member of a type with its name.
type Member struct {
	Name string
	wire.Member
}

// TypeObject writes a type as a CPU sends it, in the layouts that the recordings have and in
// hexadecimal. It is for the CPUs and servers of the tests.
func TypeObject(id uint32, members []Member) string {
	const wstring = 62
	le16 := binary.LittleEndian.AppendUint16
	le32 := binary.LittleEndian.AppendUint32
	blocks, names := []byte{1, 0, 0, 0}, []byte{}
	for _, m := range members {
		layout, text := uint16(8), [2]uint16{}
		if m.Length > 0 {
			size := m.Length + 2
			if m.Type == wstring && len(m.Dimensions) > 0 {
				size *= 2
			}
			layout, text = 9, [2]uint16{m.Length, size}
		}
		var tail []byte
		switch len(m.Dimensions) {
		case 0:
		case 1:
			layout, tail = 0xA, le32(le32(nil, uint32(m.Dimensions[0].Lower)), m.Dimensions[0].Count)
		default:
			layout = 0xB
			count, lower, counts := uint32(1), []byte{}, []byte{}
			for i := range 6 {
				var d wire.Dimension
				if i < len(m.Dimensions) {
					d = m.Dimensions[len(m.Dimensions)-1-i]
					count *= d.Count
				}
				lower, counts = le32(lower, uint32(d.Lower)), le32(counts, d.Count)
			}
			tail = slices.Concat(le32(le32(nil, 0), count), lower, counts)
		}
		if m.Struct != 0 {
			layout = 0xC + uint16(min(len(m.Dimensions), 2))
			if len(m.Dimensions) > 0 {
				tail = append(tail, make([]byte, 8)...)
			}
			tail = append(le32(tail, m.Struct), make([]byte, 16)...)
		}
		if layout != 8 {
			tail = append(make([]byte, 8), tail...)
		}
		blocks = le32(le32(blocks, m.ID), m.Checksum)
		blocks = append(binary.BigEndian.AppendUint16(append(blocks, m.Type), layout<<12|m.Flags), m.BitFlags)
		blocks = append(le16(le16(blocks, text[0]), text[1]), tail...)
		names = append(append(append(names, byte(len(m.Name))), m.Name...), 0)
	}
	list := func(b []byte) string {
		if len(b) == 0 {
			return "0000"
		}
		return fmt.Sprintf("%04x %x 0000", len(b), b)
	}
	return fmt.Sprintf("a1 %08x 837f 20 00 ab %s ac %s a2", id, list(blocks), list(names))
}
