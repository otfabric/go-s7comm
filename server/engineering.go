// SPDX-License-Identifier: MIT

package server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/wire"
)

// Read-only engineering services: system status lists (SZL) and block
// information. The application gives the values; the server derives none from
// its memory or its own state. Neither service is served until it has some.

// Parameter error codes of refused user data requests.
const (
	paramErrNoSZL       = 0xD402 // recorded: a list the CPU does not have
	paramErrNoBlock     = 0xD209 // recorded: info of a block the CPU does not have
	paramErrNoBlockList = 0xD20E // Snap7's server: a block type with no block; not recorded
)

// SZLList is one system status list, or extract of one, as the server answers it.
type SZLList struct {
	// ID and Index are the ones the answer names. Nearly always they are those
	// of the request; a CPU 315-2 PN/DP answers 0x0424 index 4 as index 0.
	ID, Index uint16
	// RecordSize is the length of one record (0 only without records), and Records all of them, one after
	// the other: at most 65,535 bytes. Count is the number of records that the
	// list header names when there are none: a list of its header only (0x0Fxx).
	RecordSize int
	Records    []byte
	Count      int
}

// Block is one block of the program that the server lists. It has no content:
// upload is not served.
type Block struct {
	Type   byte // wire.BlockType*
	Number int  // 0 to 65535
	// Info is the block info record, wire.BlockInfoSize bytes, as
	// wire.EncodeBlockInfoRecord builds it or a CPU answered it. The block list
	// takes its flags and language from it.
	Info []byte
}

// blockOrder is the order of the block types in a count answer, as recorded.
var blockOrder = []byte{wire.BlockTypeOB, wire.BlockTypeFB, wire.BlockTypeFC, wire.BlockTypeDB, wire.BlockTypeSDB, wire.BlockTypeSFC, wire.BlockTypeSFB}

type blockKey struct {
	typ byte
	num int
}

// blockSet is the prepared answers of the block functions. It is not changed
// once the server has it.
type blockSet struct {
	counts []byte
	lists  map[byte][]byte
	infos  map[blockKey][]byte
}

// engineering holds the prepared answers. The byte slices in it are not changed
// once stored: a session keeps the rest of one it answers in several packets.
type engineering struct {
	mu     sync.RWMutex
	szl    map[uint32][]byte // by ID and index of the request
	blocks *blockSet
}

func szlKey(id, index uint16) uint32 { return uint32(id)<<16 | uint32(index) }

// SetSZL sets the answer to a read of the system status list id with that index,
// or replaces it, also while the server serves. From the first call on the server
// serves SZL reads, and answers any list it does not hold as a CPU does, with
// parameter error 0xD402. The values are the application's: the server checks the
// sizes only. A client reading a list in several packets gets the rest of the one
// it began.
func (s *Server) SetSZL(id, index uint16, l SZLList) error {
	count := l.Count
	if l.RecordSize < 0 || l.RecordSize > math.MaxUint16 {
		return fmt.Errorf("SZL 0x%04X: record size %d", id, l.RecordSize)
	}
	if n := len(l.Records); n > 0 {
		if n > math.MaxUint16 || l.RecordSize == 0 || n%l.RecordSize != 0 {
			return fmt.Errorf("SZL 0x%04X: %d bytes of records of %d", id, n, l.RecordSize)
		}
		count = n / l.RecordSize
	}
	if count < 0 || count > math.MaxUint16 || l.Count != 0 && l.Count != count {
		return fmt.Errorf("SZL 0x%04X: count %d, with records %d", id, l.Count, count)
	}
	p := make([]byte, 0, 8+len(l.Records))
	p = binary.BigEndian.AppendUint16(p, l.ID)
	p = binary.BigEndian.AppendUint16(p, l.Index)
	p = binary.BigEndian.AppendUint16(p, uint16(l.RecordSize))
	p = binary.BigEndian.AppendUint16(p, uint16(count))
	p = append(p, l.Records...)
	s.eng.mu.Lock()
	defer s.eng.mu.Unlock()
	if s.eng.szl == nil {
		s.eng.szl = map[uint32][]byte{}
	}
	s.eng.szl[szlKey(id, index)] = p
	return nil
}

// SetIdentity sets the lists 0x0011 and 0x001C (index 0) from the fields of info
// that client.Identify reads: order number and firmware version ("V3.2.7"); the
// names of the system and the module, the plant ID, the copyright, the serial
// numbers of the module and its memory card, and the module type. The fields of
// the lists that have no place in info are zero. For another content use SetSZL.
func (s *Server) SetIdentity(info model.DeviceInfo) error {
	if len(info.OrderNumber) > 20 {
		return fmt.Errorf("order number %q: at most 20 bytes", info.OrderNumber)
	}
	module := make([]byte, 28)
	binary.BigEndian.PutUint16(module, 0x0001)
	copy(module[2:22], fmt.Sprintf("%-20s", info.OrderNumber))
	if info.FWVersion != "" {
		fw := make([]byte, 28)
		binary.BigEndian.PutUint16(fw, 0x0007)
		copy(fw[2:22], strings.Repeat(" ", 20))
		fw[24] = 'V'
		v, ok := strings.CutPrefix(info.FWVersion, "V")
		parts := strings.Split(v, ".")
		if !ok || len(parts) != 3 {
			return fmt.Errorf("firmware version %q, want Vx.y.z", info.FWVersion)
		}
		for i, p := range parts {
			n, err := strconv.ParseUint(p, 10, 8)
			if err != nil {
				return fmt.Errorf("firmware version %q, want Vx.y.z", info.FWVersion)
			}
			fw[25+i] = byte(n)
		}
		module = append(module, fw...)
	}
	var component []byte
	for _, f := range []struct {
		index uint16
		text  string
	}{
		{1, info.SystemName}, {2, info.ModuleName}, {3, info.PlantID}, {4, info.Copyright},
		{5, info.SerialNumber}, {7, info.ModuleType}, {8, info.MemoryCardSerial},
	} {
		if len(f.text) > 32 {
			return fmt.Errorf("component identification %q: at most 32 bytes", f.text)
		}
		rec := make([]byte, 34)
		binary.BigEndian.PutUint16(rec, f.index)
		copy(rec[2:], f.text)
		component = append(component, rec...)
	}
	return errors.Join(
		s.SetSZL(wire.SZLModuleID, 0, SZLList{ID: wire.SZLModuleID, RecordSize: 28, Records: module}),
		s.SetSZL(wire.SZLComponentID, 0, SZLList{ID: wire.SZLComponentID, RecordSize: 34, Records: component}),
	)
}

// SetCPUState sets the list 0x0424 (index 0): the state that the application
// wants the server to show, since at. It changes nothing else: the server goes on
// serving in STOP. The event ID in the list is 0.
func (s *Server) SetCPUState(state model.CPUState, at time.Time) error {
	mode, ok := map[model.CPUState]byte{
		model.CPUStateStop: 0x04, model.CPUStateStartup: 0x06, model.CPUStateRun: 0x08, model.CPUStateHold: 0x0A,
	}[state]
	if !ok {
		return fmt.Errorf("CPU state %s", state)
	}
	stamp, err := codec.EncodeDateAndTime(at.Truncate(time.Millisecond))
	if err != nil {
		return err
	}
	rec := make([]byte, 12, 20)
	rec[2], rec[3] = 0xFF, mode
	return s.SetSZL(wire.SZLCPUState, 0, SZLList{ID: wire.SZLCPUState, RecordSize: 20, Records: append(rec, stamp...)})
}

// SetBlocks sets the blocks that the server counts, lists and describes, and
// replaces the ones it had, also while it serves. From the first call on the
// server serves those three functions, with no blocks too. A list has the blocks in
// the order given: recorded CPUs do not sort theirs. A block twice, of an unknown type, with a number out of
// range or an Info of another length is an error, and nothing changes.
func (s *Server) SetBlocks(blocks []Block) error {
	set, err := newBlockSet(blocks)
	if err != nil {
		return err
	}
	s.eng.mu.Lock()
	defer s.eng.mu.Unlock()
	s.eng.blocks = set
	return nil
}

func newBlockSet(blocks []Block) (*blockSet, error) {
	set := &blockSet{lists: map[byte][]byte{}, infos: make(map[blockKey][]byte, len(blocks))}
	for _, b := range blocks {
		k := blockKey{b.Type, b.Number}
		switch {
		case !slices.Contains(blockOrder, b.Type):
			return nil, fmt.Errorf("block type 0x%02X", b.Type)
		case b.Number < 0 || b.Number > math.MaxUint16:
			return nil, fmt.Errorf("%s %d: number out of range", model.BlockType(b.Type), b.Number)
		case len(b.Info) != wire.BlockInfoSize:
			return nil, fmt.Errorf("%s %d: info of %d bytes, want %d", model.BlockType(b.Type), b.Number, len(b.Info), wire.BlockInfoSize)
		case set.infos[k] != nil:
			return nil, fmt.Errorf("%s %d twice", model.BlockType(b.Type), b.Number)
		}
		set.infos[k] = slices.Clone(b.Info)
		set.lists[b.Type] = append(binary.BigEndian.AppendUint16(set.lists[b.Type], uint16(b.Number)), b.Info[4], b.Info[10])
	}
	for _, t := range blockOrder {
		// 65,536 blocks of one type do not fit the count; the list has them all.
		set.counts = binary.BigEndian.AppendUint16(append(set.counts, 0x30, t), uint16(min(len(set.lists[t])/4, math.MaxUint16)))
	}
	return set, nil
}

// maxOpenAnswers is how many answers of several packets a connection can have
// begun: more than the maxAmQ jobs it may send in parallel. The oldest is given
// up for a new one.
const maxOpenAnswers = 4

// openAnswer is an answer of several packets of which a part was sent.
type openAnswer struct {
	group, sub, unit byte
	rest             []byte // a part of a prepared answer
}

// userdata answers a user data request of the engineering services, and any
// other one as not served.
func (s *session) userdata(ref uint16, param, data []byte) []byte {
	notServed := func(o Outcome) []byte {
		s.log.Debug("s7 user data not served", "pduRef", ref, "outcome", o.String())
		s.observeJob(o, param, true, 0)
		return s.userdataNotImplemented(ref, param)
	}
	req, err := wire.ParseUserdataRequest(param)
	if err != nil {
		// A parameter of another form belongs to services the server does not have.
		return notServed(OutcomeNotServed)
	}
	eng := &s.srv.eng
	eng.mu.RLock()
	blocks, hasSZL := eng.blocks, eng.szl != nil
	eng.mu.RUnlock()

	isSZL := req.Group == wire.UserdataGroupCPU && req.Subfunction == wire.UserdataSZL && hasSZL
	isBlocks := req.Group == wire.UserdataGroupBlock && blocks != nil
	if !isSZL && !isBlocks {
		return notServed(OutcomeNotServed)
	}
	if req.FollowUp {
		i := int(req.Sequence) - 1
		if i < 0 || i >= len(s.open) || s.open[i].rest == nil || s.open[i].group != req.Group || s.open[i].sub != req.Subfunction {
			return notServed(OutcomeMalformed)
		}
		return s.packet(ref, i)
	}

	var payload []byte
	refusal := uint16(0)
	several := true
	switch {
	case isSZL:
		id, index, perr := wire.ParseSZLRequest(data)
		err, refusal = perr, paramErrNoSZL
		eng.mu.RLock()
		payload = eng.szl[szlKey(id, index)]
		eng.mu.RUnlock()
	case req.Subfunction == wire.UserdataBlockCount:
		payload, several = blocks.counts, false
	case req.Subfunction == wire.UserdataBlockList:
		typ, perr := wire.ParseBlockListRequest(data)
		err, refusal = perr, paramErrNoBlockList
		payload = blocks.lists[typ]
	case req.Subfunction == wire.UserdataBlockInfo:
		typ, num, _, perr := wire.ParseBlockInfoRequest(data)
		err, refusal, several = perr, paramErrNoBlock, false
		payload = blocks.infos[blockKey{typ, num}]
	default:
		return notServed(OutcomeNotServed)
	}
	if err != nil {
		return notServed(OutcomeMalformed)
	}
	if s.pduSize < MinPDUSize {
		return notServed(OutcomeTooLarge)
	}
	answer := wire.UserdataParam{Group: req.Group, Subfunction: req.Subfunction}
	if payload == nil {
		if several {
			answer.Sequence = byte(s.nextOpen + 1)
		}
		answer.ErrorCode = refusal
		s.observeJob(OutcomeNoData, param, true, 0)
		out, _ := wire.EncodeUserdataResponse(ref, answer, nil)
		return out
	}
	if !several {
		out, _ := wire.EncodeUserdataResponse(ref, answer, payload)
		return out
	}
	i := s.nextOpen
	s.nextOpen = (i + 1) % len(s.open)
	s.units++
	if s.units == 0 { // 0 is an answer of one packet
		s.units = 1
	}
	s.open[i] = openAnswer{group: req.Group, sub: req.Subfunction, unit: s.units, rest: payload}
	if len(payload) <= s.maxPacket(req.Group) {
		s.open[i].unit = 0
	}
	return s.packet(ref, i)
}

// maxPacket is the payload of one packet. At a PDU size of 240 recorded CPUs send
// 214 bytes of a system status list, which fills the PDU, and 208 of a block
// list: 52 entries, of the 53 that would fit. How a CPU rounds a block list at
// another size is not recorded; the server takes whole eights of bytes.
func (s *session) maxPacket(group byte) int {
	n := s.pduSize - wire.S7HeaderSize - 12 - 4
	if group == wire.UserdataGroupBlock {
		n &^= 7
	}
	return n
}

// packet sends the next part of the open answer i.
func (s *session) packet(ref uint16, i int) []byte {
	a := &s.open[i]
	n := min(len(a.rest), s.maxPacket(a.group))
	part := a.rest[:n]
	a.rest = a.rest[n:]
	more := len(a.rest) > 0
	p := wire.UserdataParam{Group: a.group, Subfunction: a.sub, Sequence: byte(i + 1), UnitRef: a.unit, More: more}
	if !more {
		*a = openAnswer{}
	}
	out, _ := wire.EncodeUserdataResponse(ref, p, part)
	return out
}
