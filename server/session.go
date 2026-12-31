// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"encoding/binary"
	"log/slog"
	"math"
	"net"

	"github.com/otfabric/go-s7comm/wire"
)

// Header error answers (class, code), with their meaning in the Siemens
// parameter error list as Wireshark's s7comm dissector names it.
const (
	errClassApp      = 0x81 // with 0x04: "This service is not implemented on the module or a frame error was reported"
	errCodeNotImpl   = 0x04
	errClassSupplies = 0x85 // with 0x00: "S7 protocol error: Wrong frames"; the answer would not fit the PDU
	errCodeFrames    = 0x00
)

// maxAmQ is the number of jobs the server grants in parallel per
// connection (AmQ calling and called). It answers them in the order they
// arrive; recorded S7-300 and S7-400 CPUs grant two (testdata/captures).
const maxAmQ = 2

// session is the per-connection state: the negotiated PDU size, and the
// keys of the facts it reports (the connection, the PDU in hand).
type session struct {
	srv     *Server
	pduSize int
	log     *slog.Logger
	client  net.Addr
	id      uint64
	seq     uint64
	ref     uint16
	// ctx ends with Close and when the application ends the connection: nothing
	// is applied then, and no hook is asked.
	ctx context.Context
	// fault is that of the PDU in hand (SetFaults).
	fault      Fault
	faultState any // of the function of SetFaults

	// Answers of the engineering services in several packets.
	open     [maxOpenAnswers]openAnswer
	nextOpen int
	units    byte
}

// handle answers one S7 PDU. keep is false when the header itself cannot
// be read (protocol ID, lengths), so no answer can be addressed and the
// connection is dropped. A readable header always gets an answer: an
// unsupported or malformed job gets header error 0x8104.
func (s *session) handle(req []byte) (out []byte, keep bool) {
	if len(req) < wire.S7HeaderSize || req[0] != 0x32 {
		return nil, false
	}
	rosctr := wire.ROSCTR(req[1])
	ref := binary.BigEndian.Uint16(req[4:6])
	s.seq++
	s.ref = ref
	paramLen := int(binary.BigEndian.Uint16(req[6:8]))
	dataLen := int(binary.BigEndian.Uint16(req[8:10]))
	if wire.S7HeaderSize+paramLen+dataLen != len(req) {
		return nil, false
	}
	param := req[wire.S7HeaderSize : wire.S7HeaderSize+paramLen]
	data := req[wire.S7HeaderSize+paramLen:]
	if s.disturb(rosctr, param, data); s.fault.Kind == FaultSilence || s.fault.Kind == FaultDisconnect {
		return nil, true
	}
	if rosctr.IsUserdata() {
		return s.userdata(ref, param, data), true
	}
	if !rosctr.IsJob() || paramLen == 0 {
		s.log.Debug("s7 PDU is not a job", "pduRef", ref, "rosctr", byte(rosctr))
		s.observeJob(OutcomeNotServed, param, false, 0)
		return s.notImplemented(ref, param), true
	}
	var err error
	switch param[0] {
	case wire.FuncSetupComm:
		out, err = s.setup(ref, param)
	case wire.FuncReadVar:
		out, err = s.read(ref, param)
	case wire.FuncWriteVar:
		out, err = s.write(ref, param, data)
	default:
		s.log.Debug("s7 job not implemented", "pduRef", ref, "function", wire.FunctionCodeString(param[0]))
		s.observeJob(OutcomeNotServed, param, false, 0)
		return s.notImplemented(ref, param), true
	}
	if err != nil {
		s.log.Debug("s7 job malformed", "pduRef", ref, "error", err)
		s.observeJob(OutcomeMalformed, param, false, 0)
		return s.notImplemented(ref, param), true
	}
	return out, true
}

// notImplemented answers with header error 0x8104 and the job's function
// code as parameter, when there is one.
func (s *session) notImplemented(ref uint16, param []byte) []byte {
	var fn []byte
	if len(param) > 0 {
		fn = param[:1]
	}
	out, _ := wire.EncodeAckData(ref, errClassApp, errCodeNotImpl, fn, nil)
	return out
}

// userdataNotImplemented answers a user data request with a user data
// response carrying parameter error 0x8104 and item code 0x0A (object does
// not exist), keeping the request's function group, subfunction and
// sequence number. A parameter too short to be a user data request gets
// header error 0x8104 instead.
func (s *session) userdataNotImplemented(ref uint16, param []byte) []byte {
	if len(param) < 8 || param[0] != 0x00 || param[1] != 0x01 || param[2] != 0x12 {
		return s.notImplemented(ref, param)
	}
	group, subfunc, seq := param[5]&0x3F, param[6], param[7]
	resp := []byte{0x00, 0x01, 0x12, 0x08, 0x12, 0x80 | group, subfunc, seq, 0x00, 0x00, errClassApp, errCodeNotImpl}
	data := []byte{wire.RetCodeNotAvailable, 0x00, 0x00, 0x00}
	hdr, _ := wire.EncodeS7Header(wire.ROSCTRUserdata, ref, len(resp), len(data))
	return append(append(hdr, resp...), data...)
}

// setup grants the smaller of the requested and the configured PDU size
// and of the requested and maxAmQ parallel jobs: negotiation can only
// lower what the client asked for.
func (s *session) setup(ref uint16, param []byte) ([]byte, error) {
	req, err := wire.ParseSetupCommRequest(param)
	if err != nil {
		return nil, err
	}
	size := min(req.PDUSize, s.srv.cfg.MaxPDUSize)
	s.pduSize = size
	s.log.Debug("s7 setup communication", "requested", req.PDUSize, "granted", size)
	s.observeJob(OutcomeSetup, param, false, size)
	return wire.EncodeSetupCommResponse(ref, max(1, min(req.MaxAmqCalling, maxAmQ)), max(1, min(req.MaxAmqCalled, maxAmQ)), size)
}

// Request transport sizes of timer and counter items.
const (
	transportCounter = 0x1C
	transportTimer   = 0x1D
)

// elementSize is the bytes per element of a request transport size, 0 for
// one the server does not take.
func elementSize(transport byte) int {
	switch transport {
	case wire.TransportSizeBit, wire.TransportSizeByte, wire.TransportSizeChar:
		return 1
	case wire.TransportSizeWord, wire.TransportSizeInt, transportCounter, transportTimer:
		return 2
	case wire.TransportSizeDWord, wire.TransportSizeDInt, wire.TransportSizeReal:
		return 4
	}
	return 0
}

// target is a decoded item address.
type target struct {
	reg    *region
	start  int // byte offset
	bit    int // bit index for a BIT item
	size   int // bytes
	isBit  bool
	transp byte
	area   Area
	db     int
}

// resolve checks one item against memory and returns the item return code
// that refuses it, or RetCodeSuccess and its target. Codes as the Siemens
// item return values name them: 0x0A "object does not exist" for an area or
// DB the server does not hold; 0x06 "data type not supported" for a
// transport size it does not take; 0x05 "invalid address" for an item that
// is not S7ANY, a zero count, more than one bit, a byte item that does not
// start on a byte, or a span past the end of the area.
//
// The caller holds the memory lock.
func (s *session) resolve(spec wire.VarSpec) (target, byte) {
	if spec.Syntax != wire.SyntaxIDS7Any {
		return target{}, wire.RetCodeAddressFault
	}
	area := Area(spec.Area)
	key, err := keyOf(area, int(spec.DBNumber))
	if err != nil {
		return target{}, wire.RetCodeNotAvailable
	}
	reg, ok := s.srv.mem.regions[key]
	if !ok {
		return target{}, wire.RetCodeNotAvailable
	}
	per := elementSize(spec.TransportSize)
	if per == 0 {
		return target{}, wire.RetCodeDataTypeFault
	}
	// Timers and counters only with their own transport size, and that
	// transport size only for them (as Snap7 checks it).
	tc := spec.TransportSize == transportTimer || spec.TransportSize == transportCounter
	if area.timerOrCounter() != tc || (tc && spec.TransportSize != byte(area)) {
		return target{}, wire.RetCodeAddressFault
	}
	t := target{reg: reg, size: per * int(spec.Count), transp: spec.TransportSize, area: area, db: int(key.db)}
	t.isBit = spec.TransportSize == wire.TransportSizeBit
	if t.size == 0 || (t.isBit && t.size > 1) {
		return target{}, wire.RetCodeAddressFault
	}
	switch {
	case tc: // the address is the element number
		t.start = 2 * int(spec.StartBit)
	case !t.isBit && spec.StartBit%8 != 0:
		return target{}, wire.RetCodeAddressFault
	default:
		t.start = int(spec.StartBit >> 3)
		t.bit = int(spec.StartBit & 0x07)
	}
	if t.start+t.size > len(reg.data) {
		return target{}, wire.RetCodeAddressFault
	}
	return t, wire.RetCodeSuccess
}

// lengthField converts an item length for its 16-bit wire field. Callers
// pass lengths already bounded by the PDU size (at most MaxPDUSize bytes,
// so at most 32768 bits).
func lengthField(n int) uint16 {
	if n < 0 || n > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(n)
}

// readResult builds the answer item for a resolved target. Data transport
// sizes as Wireshark's s7comm dissector names them: BIT 0x03 (length in
// bits), BYTE/WORD/DWORD 0x04 (bits), INTEGER 0x05 (bits) for INT and DINT, REAL
// 0x07 (bytes), OCTET STRING 0x09 (bytes) for CHAR, TIMER and COUNTER.
//
// The form of a DINT is that of Snap7's server, not of a recorded CPU: no
// recording has a DINT item. DINTEGER 0x06 has two readings: its length counts
// bytes for Wireshark and bits for Snap7's client, which then takes too little
// data and reports success. 0x05 has one. CHAR and INT have no recording either.
func readResult(t target) wire.ReadVarResult {
	src := t.reg.data[t.start : t.start+t.size]
	r := wire.ReadVarResult{ReturnCode: wire.RetCodeSuccess, Data: append([]byte(nil), src...)}
	switch t.transp {
	case wire.TransportSizeBit:
		r.TransportSize, r.RawLength, r.Data = wire.DataTransportSizeBit, 1, []byte{(src[0] >> t.bit) & 0x01}
	case wire.TransportSizeInt, wire.TransportSizeDInt:
		r.TransportSize, r.RawLength = wire.DataTransportSizeInt, lengthField(t.size*8)
	case wire.TransportSizeReal:
		r.TransportSize, r.RawLength = wire.DataTransportSizeReal, lengthField(t.size)
	case wire.TransportSizeChar, transportTimer, transportCounter:
		r.TransportSize, r.RawLength = wire.DataTransportSizeOctet, lengthField(t.size)
	default:
		r.TransportSize, r.RawLength = wire.DataTransportSizeByte, lengthField(t.size*8)
	}
	return r
}

// read answers Read Var, one result per item. When the answer would exceed
// the negotiated PDU size the whole job is refused with header error
// 0x8500, so the client can split it.
//
// It runs in three steps, so that no application code runs under the memory
// lock: the items are resolved under the read lock (planRead); the facts of
// refused items are reported and CheckRead is asked with no lock held
// (decideReads); the bytes of the allowed items are copied under the read
// lock again, as one step (copyReads). The areas are those of the first step also
// when Server.Replace has given the server others meanwhile, so the answer has the
// content of one moment.
func (s *session) read(ref uint16, param []byte) ([]byte, error) {
	specs, err := wire.ParseReadVarRequest(param)
	if err != nil {
		return nil, err
	}
	ranges, err := wire.ParseReadVarDBRead(param)
	if err != nil {
		return nil, err
	}
	var buf [readPlanBuf]readPlan
	var plan []readPlan
	if len(specs) <= len(buf) {
		plan = buf[:len(specs)]
	} else {
		plan = make([]readPlan, len(specs))
	}
	regions := s.planRead(specs, ranges, plan)
	if !s.decideReads(specs, ranges, plan) {
		return s.tooLarge(ref, param)
	}
	results := make([]wire.ReadVarResult, len(specs))
	s.copyReads(regions, specs, ranges, plan, results)
	return wire.EncodeReadVarResponse(ref, results)
}

// readPlanBuf is how many items of a Read Var job are planned without an
// allocation; the client of this module sends at most 20 per request.
const readPlanBuf = 20

// readPlan is one item of a Read Var job from its resolution to the copy of
// its bytes.
type readPlan struct {
	t     target // an S7ANY item's target
	code  byte   // the item's code: a refusal, or wire.RetCodeSuccess
	valid int    // a DBREAD item: its ranges before the first refused one (all when none is)
	fault bool   // a fault refuses it, with code
}

// planRead resolves each item of a Read Var job under the memory read lock, and
// returns the areas of that moment.
func (s *session) planRead(specs []wire.VarSpec, ranges [][]wire.DBReadArea, plan []readPlan) map[areaKey]*region {
	s.srv.mem.mu.RLock()
	defer s.srv.mem.mu.RUnlock()
	for i, spec := range specs {
		if plan[i].code, plan[i].fault = s.refuses(i); plan[i].fault {
			continue
		}
		if spec.Syntax == wire.SyntaxIDDBRead {
			plan[i].valid, plan[i].code = s.resolveRanges(ranges[i])
			continue
		}
		plan[i].t, plan[i].code = s.resolve(spec)
	}
	return s.srv.mem.regions
}

// resolveRanges checks the ranges of a DBREAD item against memory: how many
// come before the first that is refused, and its code. A range of a DB the
// server does not hold (0x0A) or past its end (0x05), or of no bytes (0x05),
// refuses the whole item with that code: the recorded CPU refused no range,
// so how a CPU marks one refused range is not known. The caller holds the
// memory lock.
func (s *session) resolveRanges(ranges []wire.DBReadArea) (int, byte) {
	for j, r := range ranges {
		reg, ok := s.srv.mem.regions[areaKey{area: AreaDB, db: r.DBNumber}]
		if !ok || r.DBNumber == 0 {
			return j, wire.RetCodeNotAvailable
		}
		if r.Length == 0 || int(r.Start)+int(r.Length) > len(reg.data) {
			return j, wire.RetCodeAddressFault
		}
	}
	return len(ranges), wire.RetCodeSuccess
}

// decideReads reports the items the server refused, asks CheckRead about the
// others, in the job's order, and counts the answer's size. It holds no
// lock. It returns false, having asked no further item, as soon as the
// answer would exceed the PDU size.
func (s *session) decideReads(specs []wire.VarSpec, ranges [][]wire.DBReadArea, plan []readPlan) bool {
	used := wire.AckDataHeaderSize + 2
	for i, spec := range specs {
		p := &plan[i]
		if p.fault {
			s.observeItem(OutcomeItemFault, wire.FuncReadVar, i, s.specItem(spec), p.code)
			used += 4
			continue
		}
		if spec.Syntax == wire.SyntaxIDDBRead {
			n := s.decideRanges(i, ranges[i], p)
			used += 4 + n
			if i < len(specs)-1 && n%2 != 0 {
				used++
			}
			if used > s.pduSize {
				return false
			}
			continue
		}
		if p.code != wire.RetCodeSuccess {
			s.observeItem(OutcomeItemRefused, wire.FuncReadVar, i, s.specItem(spec), p.code)
		} else {
			p.code = s.decideRead(i, s.item(p.t))
		}
		if p.code != wire.RetCodeSuccess {
			used += 4
			continue
		}
		need := 4 + p.t.size
		if p.t.isBit {
			need = 5
		}
		if i < len(specs)-1 && need%2 != 0 {
			need++
		}
		used += need
		if used > s.pduSize {
			return false
		}
	}
	return used <= s.pduSize
}

// decideRanges asks CheckRead about each range of a DBREAD item until one is
// refused, and reports a range the server refused. It returns the item's
// data length: per range, the code 0xFF and the bytes read (0 when the item
// is refused, its code then in p).
func (s *session) decideRanges(index int, ranges []wire.DBReadArea, p *readPlan) int {
	n := 0
	for j, r := range ranges {
		if j == p.valid {
			s.observeItem(OutcomeItemRefused, wire.FuncReadVar, index, s.rangeItem(r), p.code)
			return 0
		}
		if code := s.decideRead(index, s.rangeItem(r)); code != wire.RetCodeSuccess {
			p.code = code
			return 0
		}
		n += 1 + int(r.Length)
	}
	return n
}

// copyReads builds the answer of each item under the memory read lock: the
// bytes of the allowed items, read as one step, and the codes of the others.
func (s *session) copyReads(regions map[areaKey]*region, specs []wire.VarSpec, ranges [][]wire.DBReadArea, plan []readPlan, results []wire.ReadVarResult) {
	s.srv.mem.mu.RLock()
	defer s.srv.mem.mu.RUnlock()
	for i, spec := range specs {
		switch {
		case plan[i].code != wire.RetCodeSuccess:
			results[i] = wire.ReadVarResult{ReturnCode: plan[i].code}
		case spec.Syntax == wire.SyntaxIDDBRead:
			results[i] = dbRead(regions, ranges[i])
		default:
			results[i] = readResult(plan[i].t)
		}
	}
}

// dbRead answers a DBREAD item whose ranges were resolved and allowed: an
// OCTET STRING holding, per range, the return code 0xFF and the bytes read,
// as a recorded S7-400 answers it (testdata/captures, 84 answers). The
// caller holds the memory lock.
func dbRead(regions map[areaKey]*region, ranges []wire.DBReadArea) wire.ReadVarResult {
	var data []byte
	for _, r := range ranges {
		reg := regions[areaKey{area: AreaDB, db: r.DBNumber}]
		start := int(r.Start)
		data = append(append(data, wire.RetCodeSuccess), reg.data[start:start+int(r.Length)]...)
	}
	return wire.ReadVarResult{ReturnCode: wire.RetCodeSuccess, TransportSize: wire.DataTransportSizeOctet, RawLength: lengthField(len(data)), Data: data}
}

// write answers Write Var with one return code per item: refusals as in
// resolve (a DBREAD item, which only reads, gets 0x05), 0x07 "data type
// inconsistent" for data whose length is not the addressed size, 0x03
// "accessing the object not allowed" for a read-only area and for timers
// and counters.
func (s *session) write(ref uint16, param, data []byte) ([]byte, error) {
	specs, items, err := wire.ParseWriteVarRequest(param, data)
	if err != nil {
		return nil, err
	}
	codes := make([]byte, len(specs))
	if s.srv.cfg.OnWrite == nil {
		s.applyAll(specs, items, codes)
		// The refused items are reported once the job is applied, with no
		// lock held.
		for i, code := range codes {
			o := OutcomeItemRefused
			if _, fault := s.refuses(i); fault {
				o = OutcomeItemFault
			}
			if code != wire.RetCodeSuccess {
				s.observeItem(o, wire.FuncWriteVar, i, s.specItem(specs[i]), code)
			}
		}
		return wire.EncodeWriteVarResponse(ref, codes)
	}
	for i, spec := range specs {
		if code, fault := s.refuses(i); fault {
			s.observeItem(OutcomeItemFault, wire.FuncWriteVar, i, s.specItem(spec), code)
			codes[i] = code
			continue
		}
		s.srv.mem.mu.RLock()
		t, code := s.writable(spec, items[i])
		s.srv.mem.mu.RUnlock()
		if code != wire.RetCodeSuccess {
			s.observeItem(OutcomeItemRefused, wire.FuncWriteVar, i, s.specItem(spec), code)
			codes[i] = code
			continue
		}
		data := append([]byte(nil), items[i].Data...)
		code = s.decideWrite(i, s.item(t), data)
		if code == wire.RetCodeSuccess {
			code = s.applyOne(t, data)
		}
		codes[i] = code
	}
	return wire.EncodeWriteVarResponse(ref, codes)
}

// applyOne applies an item that OnWrite allowed, unless its area is not there any
// more or the connection was ended meanwhile.
func (s *session) applyOne(t target, data []byte) byte {
	s.srv.mem.mu.Lock()
	defer s.srv.mem.mu.Unlock()
	if s.srv.mem.regions[areaKey{t.area, uint16(t.db)}] != t.reg || s.ctx.Err() != nil {
		return wire.RetCodeHWFault
	}
	apply(t, data)
	return wire.RetCodeSuccess
}

// applyAll applies the writable items of a job under the memory lock, as
// one step, and sets each item's code. When the connection has ended before
// that, none is applied. It looks once: an end that comes later finds the
// whole job applied, and Disconnect waits for that (memory.settle).
func (s *session) applyAll(specs []wire.VarSpec, items []wire.WriteVarData, codes []byte) {
	s.srv.mem.mu.Lock()
	defer s.srv.mem.mu.Unlock()
	ended := s.ctx.Err() != nil
	for i, spec := range specs {
		if code, fault := s.refuses(i); fault {
			codes[i] = code
			continue
		}
		t, code := s.writable(spec, items[i])
		if code == wire.RetCodeSuccess && ended {
			code = wire.RetCodeHWFault // the answer reaches nobody
		}
		if code == wire.RetCodeSuccess {
			apply(t, items[i].Data)
		}
		codes[i] = code
	}
}

// writable resolves a write item: the code that refuses it, or
// RetCodeSuccess and its target. The caller holds the memory lock.
func (s *session) writable(spec wire.VarSpec, item wire.WriteVarData) (target, byte) {
	t, code := s.resolve(spec)
	if code != wire.RetCodeSuccess {
		return t, code
	}
	if len(item.Data) != t.size {
		return t, wire.RetCodeDataSizeFault
	}
	if t.reg.readOnly || t.area.timerOrCounter() {
		return t, wire.RetCodeAccessFault
	}
	return t, wire.RetCodeSuccess
}

// apply writes an item's data to its target. The caller holds the memory
// lock for writing.
func apply(t target, data []byte) {
	if t.isBit {
		mask := byte(1) << t.bit
		if data[0]&0x01 != 0 {
			t.reg.data[t.start] |= mask
		} else {
			t.reg.data[t.start] &^= mask
		}
		return
	}
	copy(t.reg.data[t.start:], data)
}

// item is a resolved target as the hooks see it.
func (s *session) item(t target) Item {
	it := Item{Client: s.client, Conn: s.id, Seq: s.seq, Area: t.area, DB: t.db, Start: t.start, Size: t.size, Bit: -1}
	if t.isBit {
		it.Bit = t.bit
	}
	return it
}

// specItem describes an item the server refused before resolving it, for
// a fact: the address as the client sent it (Start in bytes, Size 0).
func (s *session) specItem(spec wire.VarSpec) Item {
	return Item{Client: s.client, Conn: s.id, Seq: s.seq, Area: Area(spec.Area), DB: int(spec.DBNumber), Start: int(spec.StartBit >> 3), Bit: -1}
}

// rangeItem is one range of a DBREAD item as the hooks see it.
func (s *session) rangeItem(r wire.DBReadArea) Item {
	return Item{Client: s.client, Conn: s.id, Seq: s.seq, Area: AreaDB, DB: int(r.DBNumber), Start: int(r.Start), Size: int(r.Length), Bit: -1}
}

// tooLarge refuses a Read Var job whose answer would exceed the PDU size
// with header error 0x8500.
func (s *session) tooLarge(ref uint16, param []byte) ([]byte, error) {
	s.observeJob(OutcomeTooLarge, param, false, 0)
	return wire.EncodeAckData(ref, errClassSupplies, errCodeFrames, param[:1], nil)
}
