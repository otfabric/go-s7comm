// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/wire"
)

// maxItemsPerRequest is the most items ReadMulti and WriteMulti put in one
// Read Var or Write Var request, even when the PDU has room for more. It is
// the limit of Snap7's multi-variable calls (MaxVars), which are used
// against real CPUs; no recording or interop run of this module shows a CPU
// taking more items in one job.
const maxItemsPerRequest = 20

// readItemAnswer is at most what one item takes in a Read Var answer: its
// 4-byte header and its data with its pad byte.
func readItemAnswer(n int) int { return 4 + n + n%2 }

// ReadMulti reads several areas, packing as many as fit the negotiated PDU into
// one Read Var request, at most 20 items each: the request holds 12 bytes per
// item, the answer 4 bytes and the data of each, padded to an even length. An area whose answer does not
// fit one PDU is read alone, chunked as ReadArea reads it; one of size zero is
// not sent. It returns one result per address, in order, each as ReadArea
// returns it (timers and counters are addressed by element), and never nil. An invalid
// address returns an error and reads nothing. A transport failure or the end
// of ctx fails the result of every address not read yet.
func (c *Client) ReadMulti(ctx context.Context, addrs []model.Address) ([]*ReadResult, error) {
	for i, a := range addrs {
		if err := validateAddress(a); err != nil {
			return nil, &ValidationError{Message: fmt.Sprintf("address %d: %v", i, err)}
		}
		if err := validateRangeEnd(a.Start, a.Size); err != nil {
			return nil, &ValidationError{Message: fmt.Sprintf("address %d: %v", i, err)}
		}
	}
	if err := c.opts.allowedJob(wire.FuncReadVar); err != nil {
		return nil, err
	}
	out := make([]*ReadResult, len(addrs))
	if len(addrs) == 0 {
		return out, nil
	}
	// An address of size zero is not sent: its result is set before any
	// request, so that a call that ends early leaves no result nil.
	for i, a := range addrs {
		if a.Size == 0 {
			out[i] = &ReadResult{Status: ReadStatusSuccess}
		}
	}
	if err := c.beginCall(ctx); err != nil {
		failRest(out, addrs, err)
		return out, nil
	}
	defer c.endCall()

	c.mu.RLock()
	pduSize := c.pduSize
	rateLimit := c.opts.rateLimit
	c.mu.RUnlock()

	first := true
	for _, g := range planReadGroups(addrs, pduSize) {
		if len(g) == 1 && readItemAnswer(addrs[g[0]].Size*unitBytes(addrs[g[0]].Area)) > maxReadAnswer(pduSize) {
			res, sent := c.readArea(ctx, addrs[g[0]], pduSize, rateLimit, first)
			first = first && !sent
			out[g[0]] = res
			if res.Cause != nil && res.Status != ReadStatusProtocolErr {
				failRest(out, addrs, res.Cause)
				return out, nil
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			failRest(out, addrs, err)
			return out, nil
		}
		if rateLimit > 0 && !first {
			if err := c.ratePause(ctx, rateLimit); err != nil {
				failRest(out, addrs, err)
				return out, nil
			}
		}
		first = false
		if err := c.readGroup(ctx, addrs, g, out); err != nil {
			failRest(out, addrs, err)
			return out, nil
		}
	}
	return out, nil
}

// maxReadAnswer is the room for items in a Read Var answer of one PDU.
func maxReadAnswer(pduSize int) int { return pduSize - wire.AckDataHeaderSize - 2 }

// planReadGroups packs the addresses (by index, in order) into Read Var
// requests that fit the PDU; an address too large for one answer is a group of
// its own, and one of size zero is in none.
func planReadGroups(addrs []model.Address, pduSize int) [][]int {
	maxReq := pduSize - wire.S7HeaderSize - 2
	maxAns := maxReadAnswer(pduSize)
	var groups [][]int
	var cur []int
	req, ans := 0, 0
	for i, a := range addrs {
		if a.Size == 0 {
			continue
		}
		need := readItemAnswer(a.Size * unitBytes(a.Area))
		if need > maxAns {
			if len(cur) > 0 { // the requests have the order of the addresses
				groups = append(groups, cur)
				cur, req, ans = nil, 0, 0
			}
			groups = append(groups, []int{i})
			continue
		}
		if len(cur) > 0 && (req+12 > maxReq || ans+need > maxAns || len(cur) == maxItemsPerRequest) {
			groups = append(groups, cur)
			cur, req, ans = nil, 0, 0
		}
		cur = append(cur, i)
		req += 12
		ans += need
	}
	if len(cur) > 0 {
		groups = append(groups, cur)
	}
	return groups
}

// readGroup sends one Read Var request for the addresses g and sets their
// results. A non-nil error is a transport failure: the session has ended.
func (c *Client) readGroup(ctx context.Context, addrs []model.Address, g []int, out []*ReadResult) error {
	specs := make([]wire.S7AnyAddress, len(g))
	for k, i := range g {
		specs[k] = wire.S7AnyAddress{Area: byte(addrs[i].Area), DBNumber: addrs[i].DBNumber, Start: addrs[i].Start, Size: addrs[i].Size}
	}
	ref := c.nextPDURef()
	req, err := wire.EncodeReadVarRequest(ref, specs)
	if err != nil {
		return err
	}
	param, data, err := c.sendReceive(ctx, req, ref)
	if err != nil {
		return err
	}
	items, err := wire.ParseReadVarResponse(param, data)
	if err != nil {
		err = protocolFailure(err)
	} else if len(items) != len(g) {
		err = fmt.Errorf("answer holds %d items for %d: %w", len(items), len(g), ErrProtocolFailure)
	}
	for k, i := range g {
		want := addrs[i].Size * unitBytes(addrs[i].Area)
		res := &ReadResult{RequestedLength: want}
		out[i] = res
		if err != nil {
			res.Status, res.Message, res.Cause = ReadStatusProtocolErr, err.Error(), err
			continue
		}
		item := items[k]
		if rerr := wire.ReturnCodeError(item.ReturnCode); rerr != nil {
			res.Status, res.ReturnCode, res.Message = ReadStatusRejected, item.ReturnCode, rerr.Error()
			res.ItemStatus = wire.ItemReturnCodeString(item.ReturnCode)
			continue
		}
		if len(item.Data) > want {
			res.Status = ReadStatusProtocolErr
			res.Message = fmt.Sprintf("item returned %d bytes for %d requested", len(item.Data), want)
			res.Cause = fmt.Errorf("%s: %w", res.Message, ErrProtocolFailure)
			continue
		}
		finishRead(res, append([]byte(nil), item.Data...))
	}
	return nil
}

// failRest fails the result of every address that has none.
func failRest(out []*ReadResult, addrs []model.Address, err error) {
	for i := range addrs {
		if out[i] == nil {
			out[i] = newFailedReadResult(max(addrs[i].Size, 0)*unitBytes(addrs[i].Area), err)
		}
	}
}

// WriteItem is one area and the bytes to write there, for WriteMulti (two bytes
// per element on the timer and counter areas).
type WriteItem struct {
	Addr model.Address
	Data []byte
}

// WriteMulti writes several areas in their order, packing as many items as fit the
// negotiated PDU into one Write Var request, at most 20 items each. An item too large for one request is written
// alone, chunked as WriteArea writes it; one with no data is not sent. It
// returns one error per item, in order: nil when written, the item's return
// code as an error (ReturnCodeError) when the PLC refused it. An invalid item
// returns an error and writes nothing. A transport failure, the end of ctx or an
// answer that cannot be used returns that error, and every item without an outcome
// of its own carries it too, one with no data included: then nil says that the PLC
// confirmed the item. When it matches ErrOutcomeUnknown, the items of the request in
// flight that carry it may have been written, and those after it were not sent. An
// item for which that answer has a clear code keeps it: nil or the refusal.
func (c *Client) WriteMulti(ctx context.Context, items []WriteItem) ([]error, error) {
	for i, it := range items {
		if err := validateAddress(it.Addr); err != nil {
			return nil, &ValidationError{Message: fmt.Sprintf("item %d: %v", i, err)}
		}
		unit := unitBytes(it.Addr.Area)
		if len(it.Data)%unit != 0 {
			return nil, &ValidationError{Message: fmt.Sprintf("item %d: %d bytes for %s: two per timer or counter", i, len(it.Data), it.Addr.Area)}
		}
		if err := validateRangeEnd(it.Addr.Start, len(it.Data)/unit); err != nil {
			return nil, &ValidationError{Message: fmt.Sprintf("item %d: %v", i, err)}
		}
	}
	out := make([]error, len(items))
	if len(items) == 0 {
		return out, nil
	}
	// fail ends the call. Every item without an outcome of its own gets err: none may
	// look like one that was written, wherever the plan has put it.
	settled := make([]bool, len(items))
	fail := func(err error) ([]error, error) {
		for i := range out {
			if !settled[i] {
				out[i] = err
			}
		}
		return out, err
	}
	if err := c.beginCall(ctx); err != nil {
		return fail(err)
	}
	defer c.endCall()

	c.mu.RLock()
	pduSize := c.pduSize
	rateLimit := c.opts.rateLimit
	c.mu.RUnlock()

	maxReq := pduSize - wire.S7HeaderSize - 2
	first := true
	for _, g := range planWriteGroups(items, pduSize) {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if len(g) == 1 && wire.WriteVarItemSize(len(items[g[0]].Data)) > maxReq {
			err := c.writeArea(ctx, items[g[0]].Addr, items[g[0]].Data, pduSize, rateLimit, first)
			first = false
			if err != nil && !isRefusal(err) {
				return fail(err)
			}
			out[g[0]], settled[g[0]] = err, true
			continue
		}
		if rateLimit > 0 && !first {
			if err := c.ratePause(ctx, rateLimit); err != nil {
				return fail(err)
			}
		}
		first = false
		codes, err := c.writeGroup(ctx, items, g)
		if err != nil {
			return fail(err)
		}
		var unknown error
		for k, i := range g {
			out[i], settled[i] = writeCodeError(codes[k]), true
			if unknown == nil && errors.Is(out[i], ErrOutcomeUnknown) {
				unknown = out[i]
			}
		}
		if unknown != nil { // the other items of the request keep what the PLC said of them
			return fail(unknown)
		}
	}
	return out, nil
}

// planWriteGroups packs the items (by index, in order) into Write Var requests
// that fit the PDU; an item too large for one request is a group of its own,
// and one with no data is in none.
func planWriteGroups(items []WriteItem, pduSize int) [][]int {
	maxReq := pduSize - wire.S7HeaderSize - 2
	var groups [][]int
	var cur []int
	size := 0
	for i, it := range items {
		if len(it.Data) == 0 {
			continue
		}
		need := wire.WriteVarItemSize(len(it.Data))
		if need > maxReq {
			if len(cur) > 0 { // the items are written in their order
				groups = append(groups, cur)
				cur, size = nil, 0
			}
			groups = append(groups, []int{i})
			continue
		}
		if len(cur) > 0 && (size+need > maxReq || len(cur) == maxItemsPerRequest) {
			groups = append(groups, cur)
			cur, size = nil, 0
		}
		cur = append(cur, i)
		size += need
	}
	if len(cur) > 0 {
		groups = append(groups, cur)
	}
	return groups
}

// writeGroup sends one Write Var request for the items g and returns their item
// return codes. An error is about the whole request.
func (c *Client) writeGroup(ctx context.Context, items []WriteItem, g []int) ([]byte, error) {
	wi := make([]wire.WriteVarItem, len(g))
	for k, i := range g {
		a := items[i].Addr
		wi[k] = wire.WriteVarItem{
			Addr:  wire.S7AnyAddress{Area: byte(a.Area), DBNumber: a.DBNumber, Start: a.Start, Size: len(items[i].Data) / unitBytes(a.Area)},
			Value: items[i].Data,
		}
	}
	ref := c.nextPDURef()
	req, err := wire.EncodeWriteVarItemsRequest(ref, wi)
	if err != nil {
		return nil, err
	}
	param, data, err := c.sendReceive(ctx, req, ref)
	if err != nil {
		return nil, err
	}
	return writeItemCodes(param, data, len(g))
}

// writeItemCodes returns the item return codes of the answer to a Write Var
// request with n items, for writeCodeError. An answer that does not parse or has
// another number of codes is an error that matches ErrProtocolFailure and
// ErrOutcomeUnknown: no code in it can be given to an item.
func writeItemCodes(param, data []byte, n int) ([]byte, error) {
	codes, err := wire.ParseWriteVarResponseCodes(param, data)
	if err == nil && len(codes) != n {
		err = fmt.Errorf("answer holds %d item codes for %d", len(codes), n)
	}
	if err != nil {
		return nil, outcomeUnknown(protocolFailure(err))
	}
	return codes, nil
}

// writeCodeError is what the item return code of a write says of its item: nil when
// it was written, and the refusal by the PLC. The code 0x00 is neither, because it is
// not in the protocol's list of results (wire.RetCodeSuccess and the faults): the
// outcome of that item is unknown, whatever the other codes of the answer say.
func writeCodeError(code byte) error {
	err := wire.ReturnCodeError(code)
	if err != nil && code == 0 {
		return outcomeUnknown(protocolFailure(err))
	}
	return err
}

// protocolFailure wraps an answer that does not parse with ErrProtocolFailure.
// (A refusal in the answer's header is an error of the exchange itself and
// never reaches the parser.)
func protocolFailure(err error) error { return fmt.Errorf("%w: %w", err, ErrProtocolFailure) }

// isRefusal reports whether a write failed because the PLC refused it: an item
// return code or an error class in its answer. The session goes on. An
// *wire.S7Error with neither is an answer that does not parse, not a refusal.
func isRefusal(err error) bool {
	s7, ok := errors.AsType[*wire.S7Error](err)
	return ok && (s7.Class != 0 || s7.Code != 0)
}
