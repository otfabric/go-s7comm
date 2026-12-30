// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/wire"
)

// itemPart is a run of elements of one item that one request carries: the
// whole item, or a piece of one that is too large for the PDU.
type itemPart struct {
	item, first, count int
}

// wireItem is the S7ANY item of count elements of it from element first.
func wireItem(it model.Item, first, count int) wire.S7AnyItem {
	step := it.Type.Size()
	if wire.IsElementArea(byte(it.Area)) {
		step = 1
	}
	return wire.S7AnyItem{Area: byte(it.Area), TransportSize: byte(it.Type), DBNumber: it.DBNumber, Start: it.Start + first*step, Bit: it.Bit, Count: count}
}

func validateItem(i int, it model.Item) error {
	err := wire.ValidateArea(byte(it.Area))
	if err == nil {
		_, err = wire.EncodeS7AnyItem(wireItem(it, 0, it.Count))
	}
	if err != nil {
		return &ValidationError{Message: fmt.Sprintf("item %d: %v", i, err)}
	}
	return nil
}

// splitItem cuts an item into parts of at most maxBytes of data, each of whole
// elements, so that no element is read or written in two requests.
func splitItem(i int, it model.Item, maxBytes int) []itemPart {
	var parts []itemPart
	per := max(min(maxBytes, wire.MaxWriteVarBytes)&^1/it.Type.Size(), 1)
	for first := 0; first < it.Count; first += per {
		parts = append(parts, itemPart{i, first, min(per, it.Count-first)})
	}
	return parts
}

// planItemReads puts the items into Read Var requests: each part goes into the
// first request that still has room for its address and for its answer.
func planItemReads(items []model.Item, pduSize int) [][]itemPart {
	maxReq, maxAns := pduSize-wire.S7HeaderSize-2, maxReadAnswer(pduSize)
	type room struct{ req, ans int }
	var groups [][]itemPart
	var used []room
	open := 0 // every request before it is full
	for i, it := range items {
		for _, p := range splitItem(i, it, maxAns-readItemAnswer(0)) {
			need := readItemAnswer(p.count * it.Type.Size())
			g := open
			for g < len(groups) && (len(groups[g]) == maxItemsPerRequest || used[g].req+12 > maxReq || used[g].ans+need > maxAns) {
				g++
			}
			if g == len(groups) {
				groups, used = append(groups, nil), append(used, room{})
			}
			groups[g] = append(groups[g], p)
			used[g].req += 12
			used[g].ans += need
			for open < len(groups) && (len(groups[open]) == maxItemsPerRequest || used[open].req+12 > maxReq || used[open].ans+readItemAnswer(1) > maxAns) {
				open++
			}
		}
	}
	return groups
}

// planItemWrites puts the items into Write Var requests, in order: a later
// item is never in an earlier request.
func planItemWrites(items []ItemWrite, pduSize int) [][]itemPart {
	maxReq := pduSize - wire.S7HeaderSize - 2
	var groups [][]itemPart
	size := 0
	for i, w := range items {
		for _, p := range splitItem(i, w.Item, maxReq-wire.WriteVarItemSize(0)) {
			need := wire.WriteVarItemSize(p.count * w.Item.Type.Size())
			last := len(groups) - 1
			if last < 0 || size+need > maxReq || len(groups[last]) == maxItemsPerRequest {
				groups, size = append(groups, nil), 0
				last++
			}
			groups[last] = append(groups[last], p)
			size += need
		}
	}
	return groups
}

// ReadItems reads typed items in as few Read Var requests as it can pack them
// into: at most 20 items each, within the negotiated PDU. The order of the
// requests is not the order of the items. An item too large for one answer is
// read in several requests, cut between elements; its bytes are then not of one
// moment.
//
// It returns one result per item, in order and never nil. Data holds
// Item.Size() bytes, big-endian, to decode with package model/codec; a bit is
// one byte, 0 or 1. An item that the PLC refuses, or answers in a way that does
// not match, fails alone, and so does a request refused as a whole with the
// items in it. A transport failure or the end of ctx fails every item not read
// completely by then. Nothing is read twice. An invalid item returns a
// *ValidationError and sends nothing.
func (c *Client) ReadItems(ctx context.Context, items []model.Item) ([]*ReadResult, error) {
	for i, it := range items {
		if err := validateItem(i, it); err != nil {
			return nil, err
		}
	}
	if err := c.opts.allowedJob(wire.FuncReadVar); err != nil {
		return nil, err
	}
	out := make([]*ReadResult, len(items))
	fail := func(err error) []*ReadResult {
		for i, it := range items {
			if out[i] == nil {
				out[i] = newFailedReadResult(it.Size(), err)
			}
		}
		return out
	}
	if len(items) == 0 {
		return out, nil
	}
	if err := c.beginCall(ctx); err != nil {
		return fail(err), nil
	}
	defer c.endCall()
	c.mu.RLock()
	pduSize, rateLimit := c.pduSize, c.opts.rateLimit
	c.mu.RUnlock()

	// The parts of an item may be read in any order: each writes its bytes to
	// its place, and the first failure is the item's.
	data := make([][]byte, len(items))
	missing := make([]int, len(items))
	for i, it := range items {
		data[i] = make([]byte, it.Size())
		missing[i] = it.Count
	}
	for n, g := range planItemReads(items, pduSize) {
		if err := ctx.Err(); err != nil {
			return fail(err), nil
		}
		if rateLimit > 0 && n > 0 {
			if err := c.ratePause(ctx, rateLimit); err != nil {
				return fail(err), nil
			}
		}
		specs := make([]wire.S7AnyItem, len(g))
		for k, p := range g {
			specs[k] = wireItem(items[p.item], p.first, p.count)
		}
		answers, err := c.exchangeItemReads(ctx, specs)
		if err != nil && !isRefusal(err) && !errors.Is(err, errItemAnswers) {
			return fail(err), nil
		}
		for k, p := range g {
			it := items[p.item]
			if out[p.item] != nil {
				continue
			}
			if err != nil {
				out[p.item] = newFailedReadResult(it.Size(), err)
				if errors.Is(err, errItemAnswers) {
					out[p.item].Status = ReadStatusProtocolErr
				}
				continue
			}
			size := it.Type.Size()
			res := readItemPart(it, p.count*size, answers[k], data[p.item][p.first*size:])
			if res != nil {
				res.RequestedLength = it.Size()
				out[p.item] = res
				continue
			}
			if missing[p.item] -= p.count; missing[p.item] == 0 {
				out[p.item] = &ReadResult{RequestedLength: it.Size()}
				finishRead(out[p.item], data[p.item])
			}
		}
	}
	return out, nil
}

// errItemAnswers marks an answer that arrived and does not match its request:
// it fails the items of that request, and the session goes on.
var errItemAnswers = fmt.Errorf("item answers: %w", ErrProtocolFailure)

// exchangeItemReads sends one Read Var request and returns its answer items.
func (c *Client) exchangeItemReads(ctx context.Context, specs []wire.S7AnyItem) ([]wire.ReadVarItem, error) {
	ref := c.nextPDURef()
	req, err := wire.EncodeReadVarTypedRequest(ref, specs)
	if err != nil {
		return nil, err
	}
	param, data, err := c.sendReceive(ctx, req, ref)
	if err != nil {
		return nil, err
	}
	answers, err := wire.ParseReadVarResponse(param, data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", err, errItemAnswers)
	}
	if len(answers) != len(specs) {
		return nil, fmt.Errorf("answer holds %d items for %d: %w", len(answers), len(specs), errItemAnswers)
	}
	return answers, nil
}

// readItemPart copies the data of one answer item of want bytes to dst. It
// returns nil, or the result of the item when it has not its data.
func readItemPart(it model.Item, want int, ans wire.ReadVarItem, dst []byte) *ReadResult {
	if err := wire.ReturnCodeError(ans.ReturnCode); err != nil {
		return &ReadResult{
			Status: ReadStatusRejected, ReturnCode: ans.ReturnCode, Message: err.Error(),
			ItemStatus: wire.ItemReturnCodeString(ans.ReturnCode),
		}
	}
	mismatch := func(err error) *ReadResult {
		return &ReadResult{Status: ReadStatusProtocolErr, Message: err.Error(), Cause: protocolFailure(err)}
	}
	if it.Type == model.TypeBit {
		v, err := wire.DecodeAsBit(ans)
		if err != nil {
			return mismatch(err)
		}
		if v {
			dst[0] = 1
		}
		return nil
	}
	if len(ans.Data) != want {
		return mismatch(fmt.Errorf("item returned %d bytes for %d requested", len(ans.Data), want))
	}
	copy(dst, ans.Data)
	return nil
}

// ItemWrite is a typed item and its data, for WriteItems: Item.Size() bytes,
// big-endian, as the Encode functions of package model/codec return them; for a
// bit one byte, 0 or 1.
type ItemWrite struct {
	Item model.Item
	Data []byte
}

// WriteStatus says what is known about a write of one item.
type WriteStatus string

const (
	// WriteStatusWritten: the PLC confirmed every byte.
	WriteStatusWritten WriteStatus = "written"
	// WriteStatusRefused: the PLC refused the item, or the request it was in.
	WriteStatusRefused WriteStatus = "refused"
	// WriteStatusUnknown: the request was sent and no answer that matches it was
	// read. The PLC may have written the item. Err matches ErrOutcomeUnknown.
	WriteStatusUnknown WriteStatus = "unknown"
	// WriteStatusNotSent: the call ended before the item was sent. Err matches
	// ErrNotSent.
	WriteStatusNotSent WriteStatus = "not-sent"
)

// ErrNotSent is matched by the error of an item that WriteItems did not send,
// because the call ended before its request.
// The error of a Session.Do that did not run its operation matches it too.
var ErrNotSent = errors.New("not sent")

// WriteResult is the outcome of one item of WriteItems.
type WriteResult struct {
	Status WriteStatus
	// Confirmed is the number of bytes from the start of the item that the PLC
	// confirmed. It is less than the size of the item when Status is not
	// written, and more than 0 then only for an item written in several requests:
	// that item is partly written.
	Confirmed  int
	ReturnCode byte  // the item return code of a refused item; 0 when its request was refused as a whole
	Err        error // nil only when written
}

// WriteItems writes typed items in order, packed into Write Var requests of at
// most 20 items within the negotiated PDU. An item too large for one request is
// written in several, cut between elements, and ends at its first refused part.
//
// It returns one result per item, in order. An item that the PLC refuses does
// not stop the others; neither does a request refused as a whole. After a
// failure of the transport, the end of ctx or an answer that does not match its
// request nothing more is sent: the call returns that error, the items of the
// request in flight are unknown, and those after it not-sent. Nothing is
// written twice. An invalid item returns a *ValidationError and sends nothing.
func (c *Client) WriteItems(ctx context.Context, items []ItemWrite) ([]WriteResult, error) {
	for i, w := range items {
		if err := validateItem(i, w.Item); err != nil {
			return nil, err
		}
		if len(w.Data) != w.Item.Size() {
			return nil, &ValidationError{Message: fmt.Sprintf("item %d: %d bytes for an item of %d", i, len(w.Data), w.Item.Size())}
		}
		if w.Item.Type == model.TypeBit && w.Data[0] > 1 {
			return nil, &ValidationError{Message: fmt.Sprintf("item %d: bit value %d", i, w.Data[0])}
		}
	}
	if err := c.opts.allowedJob(wire.FuncWriteVar); err != nil {
		return nil, err
	}
	out := make([]WriteResult, len(items))
	if len(items) == 0 {
		return out, nil
	}
	// notSent ends the call: every item without an outcome was not sent.
	notSent := func(cause error) ([]WriteResult, error) {
		err := fmt.Errorf("%w: %w", ErrNotSent, cause)
		if errors.Is(cause, ErrOutcomeUnknown) {
			// The outcome of another request is unknown, not of these items.
			err = fmt.Errorf("%w: %v", ErrNotSent, cause)
		}
		for i := range out {
			if out[i].Status == "" {
				out[i].Status, out[i].Err = WriteStatusNotSent, err
			}
		}
		return out, cause
	}
	if err := c.beginCall(ctx); err != nil {
		return notSent(err)
	}
	defer c.endCall()
	c.mu.RLock()
	pduSize, rateLimit := c.pduSize, c.opts.rateLimit
	c.mu.RUnlock()

	sent := false
	for _, g := range planItemWrites(items, pduSize) {
		var parts []itemPart
		var req []wire.WriteVarTypedItem
		for _, p := range g {
			w := items[p.item]
			if out[p.item].Status != "" { // an earlier part was refused
				continue
			}
			size := w.Item.Type.Size()
			parts = append(parts, p)
			req = append(req, wire.WriteVarTypedItem{Item: wireItem(w.Item, p.first, p.count), Value: w.Data[p.first*size : (p.first+p.count)*size]})
		}
		if len(parts) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return notSent(err)
		}
		if rateLimit > 0 && sent {
			if err := c.ratePause(ctx, rateLimit); err != nil {
				return notSent(err)
			}
		}
		sent = true
		codes, err := c.exchangeItemWrites(ctx, req)
		unknown := errors.Is(err, ErrOutcomeUnknown)
		if err != nil && !unknown && !isRefusal(err) {
			return notSent(err)
		}
		for k, p := range parts {
			r := &out[p.item]
			switch {
			case unknown:
				r.Status, r.Err = WriteStatusUnknown, err
			case err != nil:
				r.Status, r.Err = WriteStatusRefused, err
			case codes[k] != wire.RetCodeSuccess:
				r.Status, r.ReturnCode, r.Err = WriteStatusRefused, codes[k], wire.ReturnCodeError(codes[k])
			default:
				r.Confirmed += len(req[k].Value)
				if p.first+p.count == items[p.item].Item.Count {
					r.Status = WriteStatusWritten
				}
			}
		}
		if unknown {
			return notSent(err)
		}
	}
	return out, nil
}

// exchangeItemWrites sends one Write Var request and returns its item return
// codes. Every error after the request was sent, other than a refusal, matches
// ErrOutcomeUnknown: an answer that does not match says nothing about the write.
func (c *Client) exchangeItemWrites(ctx context.Context, items []wire.WriteVarTypedItem) ([]byte, error) {
	ref := c.nextPDURef()
	req, err := wire.EncodeWriteVarTypedRequest(ref, items)
	if err != nil {
		return nil, err
	}
	param, data, err := c.sendReceive(ctx, req, ref)
	if err != nil {
		if errors.Is(err, ErrProtocolFailure) && !errors.Is(err, ErrOutcomeUnknown) {
			err = fmt.Errorf("%w: %w", err, ErrOutcomeUnknown)
		}
		return nil, err
	}
	codes, err := wire.ParseWriteVarResponseCodes(param, data)
	if err == nil && len(codes) != len(items) {
		err = fmt.Errorf("answer holds %d item codes for %d", len(codes), len(items))
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", protocolFailure(err), ErrOutcomeUnknown)
	}
	return codes, nil
}
