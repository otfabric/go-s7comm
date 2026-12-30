// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"fmt"
	"math"
)

// S7AnyItem is an S7ANY address with a type: Count elements of a request
// transport size (TransportSize* constants, or AreaTimer and AreaCounter on
// those areas). S7AnyAddress and S7AnyBitAddress are its BYTE and BIT cases.
type S7AnyItem struct {
	Area          byte
	TransportSize byte
	DBNumber      int
	Start         int // byte offset; the element number for timers and counters
	Bit           int // 0 to 7 for TransportSizeBit, 0 for every other type
	Count         int // elements, at least 1; 1 for TransportSizeBit
}

// TransportElementSize is the number of bytes of one element of a request
// transport size: 1 for BIT (sent as one byte), BYTE and CHAR, 2 for WORD, INT,
// TIMER and COUNTER, 4 for DWORD, DINT and REAL, and 0 for any other.
func TransportElementSize(transportSize byte) int {
	switch transportSize {
	case TransportSizeBit, TransportSizeByte, TransportSizeChar:
		return 1
	case TransportSizeWord, TransportSizeInt, AreaTimer, AreaCounter:
		return 2
	case TransportSizeDWord, TransportSizeDInt, TransportSizeReal:
		return 4
	}
	return 0
}

// Size is the number of data bytes of the item.
func (it S7AnyItem) Size() int { return it.Count * TransportElementSize(it.TransportSize) }

// EncodeS7AnyItem encodes a typed S7ANY address. A field that does not fit, a
// transport size without elements of a known size, a bit on another type than
// BIT, more than one bit, a timer or counter type on another area (or the
// reverse), and an item that ends past the last address return ErrOutOfRange.
// Like EncodeS7Any it does not check the area code: see ValidateArea.
func EncodeS7AnyItem(it S7AnyItem) ([]byte, error) {
	size := TransportElementSize(it.TransportSize)
	element := it.TransportSize == AreaTimer || it.TransportSize == AreaCounter
	switch {
	case size == 0:
		return nil, fmt.Errorf("%w: transport size 0x%02X", ErrOutOfRange, it.TransportSize)
	case it.DBNumber < 0 || it.DBNumber > MaxS7AnyDBNumber:
		return nil, fmt.Errorf("%w: DB number %d not in 0..%d", ErrOutOfRange, it.DBNumber, MaxS7AnyDBNumber)
	case it.Start < 0 || it.Start > MaxS7AnyByteOffset:
		return nil, fmt.Errorf("%w: start %d not in 0..%d", ErrOutOfRange, it.Start, MaxS7AnyByteOffset)
	case it.Count < 1 || it.Count > MaxS7AnyCount:
		return nil, fmt.Errorf("%w: count %d not in 1..%d", ErrOutOfRange, it.Count, MaxS7AnyCount)
	case (element || IsElementArea(it.Area)) && it.TransportSize != it.Area:
		return nil, fmt.Errorf("%w: transport size 0x%02X on area %s", ErrOutOfRange, it.TransportSize, AreaString(it.Area))
	case it.TransportSize == TransportSizeBit && it.Count != 1:
		return nil, fmt.Errorf("%w: %d bits in one item, at most 1", ErrOutOfRange, it.Count)
	case it.Bit < 0 || it.Bit > 7 || it.Bit != 0 && it.TransportSize != TransportSizeBit:
		return nil, fmt.Errorf("%w: bit %d of transport size 0x%02X", ErrOutOfRange, it.Bit, it.TransportSize)
	}
	start := uint32(it.Start)<<3 | uint32(it.Bit)
	last := it.Start + it.Size() - 1
	if element {
		start = uint32(it.Start)
		last = it.Start + it.Count - 1
	}
	if last > MaxS7AnyByteOffset {
		return nil, fmt.Errorf("%w: item ends at %d, past %d", ErrOutOfRange, last, MaxS7AnyByteOffset)
	}
	return putS7Any(it.TransportSize, uint16(it.Count), uint16(it.DBNumber), it.Area, start), nil
}

// EncodeReadVarTypedRequest creates one Read Var request for typed items. No
// items, more than MaxReadVarItems, or an item EncodeS7AnyItem refuses returns
// ErrOutOfRange.
func EncodeReadVarTypedRequest(pduRef uint16, items []S7AnyItem) ([]byte, error) {
	param, err := typedParam(FuncReadVar, len(items), func(i int) S7AnyItem { return items[i] })
	if err != nil {
		return nil, err
	}
	return encodeMessage(ROSCTRJob, pduRef, param, nil)
}

// typedParam is the parameter section of a job with n typed items.
func typedParam(function byte, n int, item func(int) S7AnyItem) ([]byte, error) {
	if n == 0 || n > MaxReadVarItems {
		return nil, fmt.Errorf("%w: %d items, 1 to %d", ErrOutOfRange, n, MaxReadVarItems)
	}
	param := make([]byte, 2, 2+12*n)
	param[0], param[1] = function, byte(n)
	for i := range n {
		spec, err := EncodeS7AnyItem(item(i))
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", i, err)
		}
		param = append(param, spec...)
	}
	return param, nil
}

// WriteVarTypedItem is one typed item of a Write Var request and its data:
// Item.Size() bytes, big-endian; for a BIT one byte, 0 or 1.
type WriteVarTypedItem struct {
	Item  S7AnyItem
	Value []byte
}

// writeDataTransport is the data transport size a value is written with, and
// whether its length counts bits. BIT, BYTE, WORD, REAL, TIMER and COUNTER are
// as recorded clients send them to CPUs. DINT goes as INTEGER with its length
// in bits, as Snap7 answers a DINT read: both reference servers refuse it as
// DINTEGER with the length in bytes, and no recording shows a DINT write.
func writeDataTransport(transportSize byte) (code byte, bits bool) {
	switch transportSize {
	case TransportSizeInt, TransportSizeDInt:
		return DataTransportSizeInt, true
	case TransportSizeReal:
		return DataTransportSizeReal, false
	case TransportSizeChar, AreaTimer, AreaCounter:
		return DataTransportSizeOctet, false
	}
	return DataTransportSizeByte, true
}

// EncodeWriteVarTypedRequest creates one Write Var request for typed items.
// Every value but the last is padded to an even length; no recorded client pads
// the last. A value whose length is not the size of its item, one longer than
// MaxWriteVarBytes, a BIT value other than 0 and 1, and whatever
// EncodeReadVarTypedRequest refuses return ErrOutOfRange.
func EncodeWriteVarTypedRequest(pduRef uint16, items []WriteVarTypedItem) ([]byte, error) {
	param, err := typedParam(FuncWriteVar, len(items), func(i int) S7AnyItem { return items[i].Item })
	if err != nil {
		return nil, err
	}
	var data []byte
	for i, it := range items {
		n := len(it.Value)
		if n != it.Item.Size() || n > MaxWriteVarBytes {
			return nil, fmt.Errorf("%w: item %d: %d bytes for an item of %d, at most %d", ErrOutOfRange, i, n, it.Item.Size(), MaxWriteVarBytes)
		}
		code, inBits := writeDataTransport(it.Item.TransportSize)
		length := n
		if inBits {
			length *= 8
		}
		if it.Item.TransportSize == TransportSizeBit {
			if it.Value[0] > 1 {
				return nil, fmt.Errorf("%w: item %d: bit value %d", ErrOutOfRange, i, it.Value[0])
			}
			code, length = DataTransportSizeBit, 1
		}
		data = append(data, RetCodeSuccess, code)
		data = binary.BigEndian.AppendUint16(data, uint16(min(length, math.MaxUint16)))
		data = append(data, it.Value...)
		if n%2 != 0 && i < len(items)-1 {
			data = append(data, 0x00)
		}
	}
	return encodeMessage(ROSCTRJob, pduRef, param, data)
}
