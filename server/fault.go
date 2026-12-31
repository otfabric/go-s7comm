// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/otfabric/go-s7comm/internal/panicval"
	"github.com/otfabric/go-s7comm/wire"
)

// FaultKind is something that goes wrong with a request, and that a client has to survive.
type FaultKind int

// The kinds of faults. The zero value is none.
const (
	// FaultRefuse answers items with Fault.Code, and does nothing with them. The other
	// items are served, and so is a request that is no Read Var and no Write Var.
	FaultRefuse FaultKind = iota + 1
	// FaultDelay serves the request, and sends the answer after Fault.Delay. The requests
	// after it on the same connection wait, since the server answers in order, and the
	// connection has its place among Config.MaxConnections until then.
	FaultDelay
	// FaultSilence does nothing, and never answers. The connection stays.
	FaultSilence
	// FaultLoseAnswer serves the request, and never answers: the client cannot know that
	// a write took effect. The connection stays.
	FaultLoseAnswer
	// FaultDisconnect ends the connection in place of serving the request.
	FaultDisconnect
	// FaultCutAnswer serves the request, and ends the connection in the middle of the
	// answer.
	FaultCutAnswer
)

var faultNames = [...]string{"none", "refuse", "delay", "silence", "lose answer", "disconnect", "cut answer"}

// String returns the name of the kind.
func (k FaultKind) String() string {
	if k < 0 || int(k) >= len(faultNames) {
		return fmt.Sprintf("FaultKind(%d)", int(k))
	}
	return faultNames[k]
}

// Fault is what happens to a request. The zero value is nothing.
type Fault struct {
	Kind FaultKind
	// Code is the item return code of FaultRefuse. wire.RetCodeSuccess, which refuses
	// nothing, is taken for wire.RetCodeHWFault.
	Code byte
	// Items are the positions in the job that FaultRefuse refuses. None is all of them.
	Items []int
	Delay time.Duration // of FaultDelay
}

// Operation is what a request asks for.
type Operation int

const (
	OperationRead  Operation = iota + 1 // Read Var
	OperationWrite                      // Write Var
	OperationOther                      // everything else: Setup Communication, SZL, block functions, and what is not served
)

// String returns the name of the operation.
func (o Operation) String() string {
	switch o {
	case OperationRead:
		return "read"
	case OperationWrite:
		return "write"
	case OperationOther:
		return "other"
	}
	return fmt.Sprintf("Operation(%d)", int(o))
}

// FaultRequest is a request that a fault can happen to.
type FaultRequest struct {
	Conn      uint64   // the connection (Peer.Conn)
	Client    net.Addr // its address: read-only, as Item.Client
	Seq       uint64   // counts the PDUs of the connection, from 1; the first is most often Setup Communication
	Operation Operation
	// Items are those of a Read Var or Write Var job as the client sent them, whether the
	// server has such an area or not. There are none when the job cannot be read.
	Items []FaultItem
	// State is room for the function, to remember something about the connection, such as
	// how many requests it had. It points to nil with the first request, and is gone with the
	// connection. The server only keeps it.
	State *any
}

// FaultItem is an item of a job, or one range of a DBREAD item: the ranges of one item have
// the same Index.
type FaultItem struct {
	Index int // the position in the job, from 0
	// Item is the address. Size is 0 when the server does not take an item of this form.
	Item
}

// SetFaults sets a function that is asked about each request before anything is done with
// it, to test what a client does when something goes wrong, or takes it away with nil. It
// returns what happens to the request. Package twin has faults with a name, a time and an end.
//
// It runs on the goroutine of the connection with no lock held, as the hooks of [Config]
// do, and may call every method of the server. One that takes long holds back its own
// connection only, and Close does not wait for it ([Server.AbandonedCallbacks]). When it
// panics, its connection is ended. After [Server.Close] it is not asked, and what it returns
// then changes nothing.
//
// The hooks of Config are asked about each item that is served, and not about one that a
// fault refuses.
func (s *Server) SetFaults(decide func(FaultRequest) Fault) {
	if decide == nil {
		s.faults.Store(nil)
		return
	}
	s.faults.Store(&decide)
}

// disturb asks for the fault of a PDU whose header could be read.
func (s *session) disturb(rosctr wire.ROSCTR, param, data []byte) {
	s.fault = Fault{}
	decide := s.srv.faults.Load()
	if decide == nil || s.ctx.Err() != nil {
		return
	}
	r := FaultRequest{Conn: s.id, Client: s.client, Seq: s.seq, Operation: OperationOther, State: &s.faultState}
	if rosctr.IsJob() && len(param) > 0 {
		switch param[0] {
		case wire.FuncReadVar:
			r.Operation = OperationRead
			specs, err := wire.ParseReadVarRequest(param)
			if ranges, rangesErr := wire.ParseReadVarDBRead(param); err == nil && rangesErr == nil {
				r.Items = s.asked(specs, ranges)
			}
		case wire.FuncWriteVar:
			r.Operation = OperationWrite
			if specs, _, err := wire.ParseWriteVarRequest(param, data); err == nil {
				r.Items = s.asked(specs, nil)
			}
		}
	}
	s.fault = s.decideFault(*decide, r)
	if s.fault.Code == wire.RetCodeSuccess {
		s.fault.Code = wire.RetCodeHWFault
	}
}

func (s *session) decideFault(decide func(FaultRequest) Fault, r FaultRequest) (f Fault) {
	s.srv.enterApp()
	defer s.srv.leaveApp()
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("s7 server: the function of SetFaults panicked; connection ended", "panic", panicval.String(p))
			f = Fault{Kind: FaultDisconnect}
		}
	}()
	return decide(r)
}

// asked returns the items as the client sent them. ranges is nil for a write.
func (s *session) asked(specs []wire.VarSpec, ranges [][]wire.DBReadArea) []FaultItem {
	items := make([]FaultItem, 0, len(specs))
	for i, spec := range specs {
		if ranges != nil && spec.Syntax == wire.SyntaxIDDBRead {
			for _, r := range ranges[i] {
				items = append(items, FaultItem{i, s.rangeItem(r)})
			}
			continue
		}
		it := s.specItem(spec)
		if spec.Syntax == wire.SyntaxIDS7Any {
			it.Size = elementSize(spec.TransportSize) * int(spec.Count)
			switch {
			case it.Area.timerOrCounter():
				it.Start = 2 * int(spec.StartBit)
			case spec.TransportSize == wire.TransportSizeBit:
				it.Bit = int(spec.StartBit & 7)
			}
		}
		items = append(items, FaultItem{i, it})
	}
	return items
}

// refuses returns the code with which a fault refuses an item of the job, if it does.
func (s *session) refuses(index int) (byte, bool) {
	f := &s.fault
	return f.Code, f.Kind == FaultRefuse && (len(f.Items) == 0 || slices.Contains(f.Items, index))
}

// wait lets the time of FaultDelay pass. It returns early when the connection ended.
func wait(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}
