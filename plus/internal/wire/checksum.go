// SPDX-License-Identifier: MIT

package wire

import "fmt"

// memberBool is a Bool in a data block with optimized access. memberStruct is a structure
// and a user-defined type.
const (
	memberBool   = 40
	memberStruct = 17
)

// arrayOf stands in front of the type of an array in the checksum of a member, and
// nextLevel between the members on the way in that of a path.
const (
	arrayOf   = 0x10
	nextLevel = 0x89
)

// checksumTypes has the number with which a type goes into the checksum of a member. For most
// it is the number of the type itself. The last eight have that of the type that holds their
// value, and 18 of the 123 recorded members need it: the Bool of a block with optimized
// access (40), EVENT_ANY (129), HW_IO (149), OB_ANY (160), CONN_R_ID (171), DB_ANY (208), and
// two of OPC UA (200, 201). The first six are in lib/s7plus/crc/symbol-crc.js of
// node-red-contrib-s7-plus (commit 0d231f9, LGPL: read for the numbers). The two of OPC UA are
// in no source that we know. They follow from the recordings: for a member that is no array,
// one number of the 256 fits the checksum.
//
// Only types that TestMemberChecksumRecorded finds in replies of a CPU are here: for others
// the rule is not known to hold.
var checksumTypes = map[byte]byte{
	1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 7, 8: 8, 9: 9, 10: 10, 11: 11, 12: 12, 14: 14,
	memberStruct: memberStruct, memberString: memberString,
	48: 48, 49: 49, 50: 50, 51: 51, 52: 52, 53: 53, 54: 54, 55: 55, 61: 61, memberWString: memberWString,
	64: 64, 65: 65, 66: 66, 67: 67,
	memberBool: 1, 129: 6, 149: 4, 160: 5, 171: 6, 200: 2, 201: 54, 208: 53,
}

// checksum adds octets to a CRC-32 with the polynomial 0xF4ACFB13 that starts at 0, highest
// bit first. The names are short, so there is no table.
func checksum(crc uint32, octets ...byte) uint32 {
	for _, o := range octets {
		crc ^= uint32(o) << 24
		for range 8 {
			carry := crc >> 31
			crc = crc<<1 ^ carry*0xF4ACFB13
		}
	}
	return crc
}

func checksum32(crc, v uint32) uint32 {
	return checksum(crc, byte(v), byte(v>>8), byte(v>>16), byte(v>>24)) // little-endian
}

// MemberChecksum returns the checksum of a member, as a CPU sends it with the type that the
// member is in: over the name in UTF-8, the type, and the bounds of an array. An upper bound
// is in it for every dimension but the first. What is not in it: that first upper bound, the
// length of a text, and what is in a structure.
//
// That is what the recorded replies of one CPU 1512C-1 PN V2.9 show, with names in ASCII.
func MemberChecksum(name string, typ byte, dimensions []Dimension) (uint32, error) {
	t, ok := checksumTypes[typ]
	if !ok {
		return 0, fmt.Errorf("%w: the checksum of a member of type %d", ErrUnsupported, typ)
	}
	crc := checksum(0, []byte(name)...)
	if len(dimensions) > 0 {
		crc = checksum(crc, arrayOf)
	}
	crc = checksum(crc, t)
	for i := len(dimensions) - 1; i >= 0; i-- { // the last one of the declaration first
		d := dimensions[i]
		crc = checksum32(crc, uint32(d.Lower))
		if i > 0 {
			crc = checksum32(crc, uint32(d.Lower)+d.Count-1)
		}
	}
	return crc, nil
}

// PathChecksum returns the checksum for an address, from those of the members on the way
// to the value as the CPU sent them: the member of the data block, the member in it, and so
// on. The index of an array is no step of the way.
//
// This step is not recorded. Two public implementations agree on it, and both have it from
// one source.
//
// It is an error when it is 0, or one of the members has none: a CPU that gets a 0 compares
// nothing.
func PathChecksum(members ...uint32) (uint32, error) {
	crc := uint32(0)
	for i, m := range members {
		if m == 0 {
			return 0, fmt.Errorf("%w: member %d on the way has no checksum", ErrUnsupported, i+1)
		}
		if i > 0 {
			crc = checksum(crc, nextLevel)
		}
		crc = checksum32(crc, m)
	}
	if crc == 0 {
		return 0, fmt.Errorf("%w: the checksum of the way is 0, which a CPU does not compare", ErrUnsupported)
	}
	return crc, nil
}
