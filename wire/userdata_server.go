// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// UserdataRequest is the parameter section of a user data request.
type UserdataRequest struct {
	Group       byte
	Subfunction byte
	Sequence    byte
	FollowUp    bool // asks for the next packet of the answer with that sequence number
}

// ParseUserdataRequest decodes the parameter section of a user data request in
// the two forms that EncodeUserdataRequest and EncodeUserdataFollowUp build.
func ParseUserdataRequest(param []byte) (UserdataRequest, error) {
	if len(param) >= 8 && param[0] == 0x00 && param[1] == 0x01 && param[2] == 0x12 && param[5]&0xf0 == UserdataTypeRequest {
		r := UserdataRequest{Group: param[5] & 0x0f, Subfunction: param[6], Sequence: param[7]}
		switch {
		case param[3] == 4 && len(param) == 8 && param[4] == UserdataReq:
			return r, nil
		case param[3] == 8 && len(param) == 12 && param[4] == UserdataRes:
			r.FollowUp = true
			return r, nil
		}
	}
	return UserdataRequest{}, fmt.Errorf("%w: user data parameter % x", ErrMalformedRequest, param[:min(len(param), 12)])
}

// userdataRequestPayload is the data of a user data request with n bytes of it.
func userdataRequestPayload(data []byte, n int) ([]byte, error) {
	if len(data) != 4+n || data[0] != RetCodeSuccess || int(binary.BigEndian.Uint16(data[2:4])) != n {
		return nil, fmt.Errorf("%w: user data section of %d bytes, want %d", ErrMalformedRequest, len(data), 4+n)
	}
	return data[4:], nil
}

// ParseSZLRequest decodes the data section of an SZL read request.
func ParseSZLRequest(data []byte) (id, index uint16, err error) {
	b, err := userdataRequestPayload(data, 4)
	if err != nil {
		return 0, 0, err
	}
	return binary.BigEndian.Uint16(b), binary.BigEndian.Uint16(b[2:]), nil
}

// ParseBlockListRequest decodes the data section of a block list request.
func ParseBlockListRequest(data []byte) (blockType byte, err error) {
	b, err := userdataRequestPayload(data, 2)
	if err != nil {
		return 0, err
	}
	return b[1], nil
}

// ParseBlockInfoRequest decodes the data section of a block info request. The
// last character names the file system: 'A' and 'B' are recorded.
func ParseBlockInfoRequest(data []byte) (blockType byte, blockNum int, fileSystem byte, err error) {
	b, err := userdataRequestPayload(data, blockAddressLen)
	if err != nil {
		return 0, 0, 0, err
	}
	n := 0
	for _, d := range b[2:7] {
		if d < '0' || d > '9' {
			return 0, 0, 0, fmt.Errorf("%w: block address %q", ErrMalformedRequest, b)
		}
		n = 10*n + int(d-'0')
	}
	return b[1], n, b[7], nil
}

// EncodeUserdataResponse encodes one packet of a user data answer. With p
// carrying an ErrorCode the data section is the refusal 0A 00 00 00, as recorded
// CPUs send it, and payload is not used.
func EncodeUserdataResponse(pduRef uint16, p UserdataParam, payload []byte) ([]byte, error) {
	param := []byte{0x00, 0x01, 0x12, 0x08, UserdataRes, UserdataTypeResponse | p.Group&0x0f, p.Subfunction, p.Sequence, p.UnitRef, 0x00, 0x00, 0x00}
	if p.More {
		param[9] = 0x01
	}
	binary.BigEndian.PutUint16(param[10:], p.ErrorCode)
	if p.ErrorCode != 0 {
		return encodeMessage(ROSCTRUserdata, pduRef, param, []byte{RetCodeNotAvailable, 0x00, 0x00, 0x00})
	}
	if len(payload) > math.MaxUint16-4 {
		return nil, fmt.Errorf("%w: user data payload of %d bytes", ErrOutOfRange, len(payload))
	}
	data := []byte{RetCodeSuccess, DataTransportSizeOctet, 0x00, 0x00}
	binary.BigEndian.PutUint16(data[2:], uint16(len(payload)))
	return encodeMessage(ROSCTRUserdata, pduRef, param, append(data, payload...))
}

// BlockInfoSize is the length of the block info record a CPU answers.
const BlockInfoSize = 78

// blockTimeEpoch is day 0 of the time stamps in a block header.
var blockTimeEpoch = time.Date(1984, time.January, 1, 0, 0, 0, 0, time.UTC)

// parseBlockTime decodes a block time stamp: milliseconds of the day, then days
// since 1984-01-01, in the CPU's own clock (returned as UTC). Zero bytes are the
// zero time.
func parseBlockTime(b []byte) time.Time {
	ms, days := binary.BigEndian.Uint32(b), binary.BigEndian.Uint16(b[4:])
	if ms == 0 && days == 0 {
		return time.Time{}
	}
	return blockTimeEpoch.AddDate(0, 0, int(days)).Add(time.Duration(ms) * time.Millisecond)
}

func encodeBlockTime(t time.Time) ([]byte, error) {
	b := make([]byte, 6)
	if t.IsZero() {
		return b, nil
	}
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	days := int64(day.Sub(blockTimeEpoch) / (24 * time.Hour))
	if days < 0 || days > math.MaxUint16 {
		return nil, fmt.Errorf("%w: block time %s", ErrOutOfRange, t)
	}
	ms := time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond())
	binary.BigEndian.PutUint32(b, uint32(ms/time.Millisecond))
	binary.BigEndian.PutUint16(b[4:], uint16(days))
	return b, nil
}

// EncodeBlockInfoRecord is the payload of a block info answer, which
// ParseBlockInfoResponse decodes. What BlockInfoData does not hold is as
// recorded CPUs answer it for blocks of that kind (SubBlockType): 22 00 or, for
// system blocks, 42 30 before the header, and header version 1, or 3 for an SDB.
// A value that does not fit its field returns ErrOutOfRange.
func EncodeBlockInfoRecord(d BlockInfoData) ([]byte, error) {
	b := make([]byte, BlockInfoSize)
	copy(b, []byte{0x01, 0x00, 0x00, BlockInfoSize - 4, 0x22, 0x00, 'p', 'p', 0x01, d.Flags, d.Language, d.SubBlockType})
	switch d.SubBlockType {
	case subBlockSDB:
		b[8] = 0x03
	case subBlockSFC, subBlockSFB:
		b[4], b[5] = 0x42, 0x30
	}
	for _, f := range []struct {
		name  string
		value int
		off   int
		size  int
	}{
		{"number", d.Number, 12, 2}, {"load memory", d.LoadMemory, 14, 4}, {"security", d.Security, 18, 4},
		{"SSB length", d.SSBLength, 34, 2}, {"add length", d.AddLength, 36, 2}, {"local data", d.LocalData, 38, 2}, {"MC7 size", d.MC7Size, 40, 2},
	} {
		if f.size == 2 {
			if f.value < 0 || f.value > math.MaxUint16 {
				return nil, fmt.Errorf("%w: block %s %d", ErrOutOfRange, f.name, f.value)
			}
			binary.BigEndian.PutUint16(b[f.off:], uint16(f.value))
			continue
		}
		if f.value < 0 || f.value > math.MaxInt32 {
			return nil, fmt.Errorf("%w: block %s %d", ErrOutOfRange, f.name, f.value)
		}
		binary.BigEndian.PutUint32(b[f.off:], uint32(f.value))
	}
	for i, t := range []time.Time{d.CodeTime, d.InterfaceTime} {
		v, err := encodeBlockTime(t)
		if err != nil {
			return nil, err
		}
		copy(b[22+6*i:], v)
	}
	for i, s := range []string{d.Author, d.Family, d.Name} {
		if len(s) > 8 {
			return nil, fmt.Errorf("%w: block text %q, at most 8 bytes", ErrOutOfRange, s)
		}
		copy(b[42+8*i:], s)
	}
	if d.Version != "" {
		major, minor, _ := strings.Cut(d.Version, ".")
		hi, err1 := strconv.ParseUint(major, 10, 4)
		lo, err2 := strconv.ParseUint(minor, 10, 4)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("%w: block version %q, want 0.0 to 15.15", ErrOutOfRange, d.Version)
		}
		b[66] = byte(hi)<<4 | byte(lo)
	}
	binary.BigEndian.PutUint16(b[68:], d.Checksum)
	return b, nil
}

// Sub block types: the kind of a block in its header.
const (
	subBlockSDB = 0x0B
	subBlockSFC = 0x0D
	subBlockSFB = 0x0F
)
