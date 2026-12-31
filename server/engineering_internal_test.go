// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"

	"github.com/otfabric/go-s7comm/wire"
)

func newQuietSession(srv *Server, pdu int) *session {
	return &session{srv: srv, ctx: srv.hooks, pduSize: pdu, log: slog.New(slog.DiscardHandler)}
}

func engineeringSession(t *testing.T) *session {
	t.Helper()
	srv, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	for id := range uint16(6) {
		if err := srv.SetSZL(id, 0, SZLList{ID: id, RecordSize: 100, Records: bytes.Repeat([]byte{byte(id)}, 600)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.SetBlocks([]Block{{wire.BlockTypeDB, 1, make([]byte, wire.BlockInfoSize)}}); err != nil {
		t.Fatal(err)
	}
	return newQuietSession(srv, MinPDUSize)
}

func (s *session) ask(t *testing.T, req []byte) (*wire.UserdataParam, []byte) {
	t.Helper()
	out, keep := s.handle(req)
	if !keep || len(out) > s.pduSize {
		t.Fatalf("answer of %d bytes, keep %v", len(out), keep)
	}
	p, d := sections(out)
	up, err := wire.ParseUserdataParam(p)
	if err != nil {
		t.Fatalf("% x: %v", out, err)
	}
	return up, d
}

// Answers begun in parallel do not mix, and the fifth gives up the first.
func TestOpenAnswers(t *testing.T) {
	s := engineeringSession(t)
	next := func(seq byte) (*wire.UserdataParam, []byte) {
		return s.ask(t, wire.EncodeUserdataFollowUp(9, wire.UserdataGroupCPU, wire.UserdataSZL, seq))
	}
	var seqs []byte
	for id := range uint16(5) {
		up, _ := s.ask(t, wire.EncodeSZLRequest(1, id, 0))
		if !up.More || up.UnitRef == 0 {
			t.Fatalf("list %d: %+v", id, up)
		}
		seqs = append(seqs, up.Sequence)
	}
	if seqs[4] != seqs[0] {
		t.Fatalf("sequence numbers %v", seqs)
	}
	for _, id := range []byte{4, 2, 1, 3} {
		_, d := next(seqs[id])
		if len(d) != 4+214 || bytes.Count(d[4:], []byte{id}) != 214 {
			t.Errorf("list %d continues with % x", id, d[:8])
		}
	}
	up, d := next(seqs[1])
	if up.More || len(d) != 4+608-2*214 {
		t.Errorf("last packet %+v of %d bytes", up, len(d))
	}
	for name, req := range map[string][]byte{
		"after the last packet": wire.EncodeUserdataFollowUp(9, wire.UserdataGroupCPU, wire.UserdataSZL, seqs[1]),
		"sequence 0":            wire.EncodeUserdataFollowUp(9, wire.UserdataGroupCPU, wire.UserdataSZL, 0),
		"sequence 200":          wire.EncodeUserdataFollowUp(9, wire.UserdataGroupCPU, wire.UserdataSZL, 200),
		"of another service":    wire.EncodeUserdataFollowUp(9, wire.UserdataGroupBlock, wire.UserdataBlockList, seqs[2]),
	} {
		if up, d := s.ask(t, req); up.ErrorCode != 0x8104 || d[0] != wire.RetCodeNotAvailable {
			t.Errorf("follow-up %s: %+v", name, up)
		}
	}
	s.units = 0xFF // the reference of an answer in packets is never 0
	if up, _ := s.ask(t, wire.EncodeSZLRequest(1, 0, 0)); up.UnitRef != 1 {
		t.Errorf("unit reference %d after 255", up.UnitRef)
	}
}

func TestEngineeringRequestsMalformed(t *testing.T) {
	s := engineeringSession(t)
	req := func(group, sub byte, data ...byte) []byte {
		b, err := wire.EncodeUserdataRequest(1, group, sub, data)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	badType, _ := wire.EncodeBlockInfoRequest(1, wire.BlockTypeDB, 1)
	badType[len(badType)-3] = 'x'
	for name, q := range map[string][]byte{
		"SZL without data":      req(4, 1),
		"SZL of three bytes":    req(4, 1, 0xFF, 9, 0, 3, 0, 0x11, 0),
		"list with a bad code":  req(3, 2, 0x0A, 9, 0, 2, 0x30, 0x41),
		"info with a letter":    badType,
		"unknown block service": req(3, 9, 0x0A, 0, 0, 0),
	} {
		if up, d := s.ask(t, q); up.ErrorCode != 0x8104 || d[0] != wire.RetCodeNotAvailable {
			t.Errorf("%s: %+v", name, up)
		}
	}
	s.pduSize = 100
	out, keep := s.handle(wire.EncodeSZLRequest(1, 1, 0))
	if p, _ := sections(out); !keep || len(out) > 100 || p[10] != 0x81 {
		t.Errorf("PDU size 100: % x", out)
	}
}

// Whatever a client sends to a server with every service: one answer, within
// the PDU, also after an answer in several packets was begun.
func FuzzEngineering(f *testing.F) {
	f.Add(wire.EncodeSZLRequest(1, 1, 0))
	f.Add(wire.EncodeUserdataFollowUp(1, wire.UserdataGroupCPU, wire.UserdataSZL, 1))
	f.Add(wire.EncodeBlockCountRequest(1))
	f.Add(wire.EncodeBlockListRequest(1, wire.BlockTypeDB))
	info, _ := wire.EncodeBlockInfoRequest(1, wire.BlockTypeDB, 1)
	f.Add(info)
	srv, err := New(Config{})
	if err != nil {
		f.Fatal(err)
	}
	if err := errors.Join(
		srv.SetSZL(1, 0, SZLList{ID: 1, RecordSize: 100, Records: make([]byte, 600)}),
		srv.SetBlocks([]Block{{wire.BlockTypeDB, 1, make([]byte, wire.BlockInfoSize)}})); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, req []byte) {
		s := newQuietSession(srv, MinPDUSize)
		s.handle(wire.EncodeSZLRequest(1, 1, 0))
		for range 3 {
			out, keep := s.handle(req)
			if !keep {
				return
			}
			if _, _, err := wire.ParseS7Header(out); err != nil || len(out) > MinPDUSize {
				t.Fatalf("answer of %d bytes, %v", len(out), err)
			}
		}
	})
}
