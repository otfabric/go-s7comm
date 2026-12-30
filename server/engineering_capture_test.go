// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"testing"

	"github.com/otfabric/go-s7comm/internal/capture"
	"github.com/otfabric/go-s7comm/wire"
)

// userdataExchanges are the answered user data requests of a conversation, in
// the order of the answers.
func userdataExchanges(c capture.Conversation) []exchange {
	open := map[uint16][]byte{}
	var out []exchange
	for _, p := range c.PDUs {
		h, _, err := wire.ParseS7Header(p.Data)
		if err != nil || !h.ROSCTR.IsUserdata() {
			continue
		}
		if p.FromClient {
			open[h.PDURef] = p.Data
		} else if q, ok := open[h.PDURef]; ok {
			out = append(out, exchange{q, p.Data})
			delete(open, h.PDURef)
		}
	}
	return out
}

// Every recorded SZL read, block count, block list and block info, with every
// follow-up and every refusal: given the CPU's values, the server's answer is the
// CPU's, byte for byte. Two bytes of the parameter are the CPU's own choice and
// are compared by their use: the sequence number, by which a client asks for the
// next packet, and the data unit reference, 0 unless there is one.
func TestCaptureReplayEngineeringServices(t *testing.T) {
	files, err := filepath.Glob("../testdata/captures/*/*.pcap*")
	if err != nil || len(files) != 26 {
		t.Fatalf("captures: %d, %v", len(files), err)
	}
	type kind struct{ group, sub byte }
	same, followUps, refusals := map[kind]int{}, 0, 0
	for _, f := range files {
		convs, err := capture.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range convs {
			srv, err := New(Config{})
			if err != nil {
				t.Fatal(err)
			}
			sess := newQuietSession(srv, MinPDUSize) // every CPU granted 240 to these clients
			xs := userdataExchanges(c)
			ourSeq := map[byte]byte{}
			for i, x := range xs {
				qp, qd := sections(x.q)
				req, err := wire.ParseUserdataRequest(qp)
				if err != nil || req.Group != wire.UserdataGroupBlock && (req.Group != wire.UserdataGroupCPU || req.Subfunction != wire.UserdataSZL) {
					continue
				}
				rp, rd := sections(x.r)
				up, err := wire.ParseUserdataParam(rp)
				if err != nil {
					t.Fatal(err)
				}
				q := bytes.Clone(x.q)
				if req.FollowUp {
					q[wire.S7HeaderSize+7] = ourSeq[req.Sequence]
					followUps++
				} else {
					give(t, srv, req, qd, wholeAnswer(xs[i:], up, rd), up)
				}
				got, keep := sess.handle(q)
				if !keep {
					t.Fatalf("%s: dropped % x", f, q)
				}
				gp, _ := sections(got)
				if len(gp) != 12 || (gp[8] != 0) != (up.UnitRef != 0) {
					t.Fatalf("%s: request % x\n cpu  % x\n ours % x", filepath.Base(f), x.q, x.r, got)
				}
				ourSeq[up.Sequence] = gp[7]
				gp[7], gp[8] = rp[7], rp[8]
				if !bytes.Equal(got, x.r) {
					t.Fatalf("%s: request % x\n cpu  % x\n ours % x", filepath.Base(f), x.q, x.r, got)
				}
				same[kind{req.Group, req.Subfunction}]++
				if up.ErrorCode != 0 {
					refusals++
				}
			}
		}
	}
	t.Logf("identical answers %v, of them %d follow-ups and %d refusals", same, followUps, refusals)
	if same[kind{4, 1}] == 0 || same[kind{3, 1}] == 0 || same[kind{3, 2}] == 0 || same[kind{3, 3}] == 0 || followUps == 0 || refusals == 0 {
		t.Fatal("a service, the follow-ups or the refusals have no recording")
	}
}

// wholeAnswer is the payload of the answer that the first exchange begins, with
// the packets that its follow-ups fetched.
func wholeAnswer(xs []exchange, first *wire.UserdataParam, data []byte) []byte {
	payload, err := wire.ParseUserdataData(data)
	if err != nil {
		return nil
	}
	payload = bytes.Clone(payload)
	for more, i := first.More, 1; more && i < len(xs); i++ {
		p, d := sections(xs[i].r)
		up, err := wire.ParseUserdataParam(p)
		qp, _ := sections(xs[i].q)
		if err != nil || qp[3] != 8 || up.Group != first.Group || up.Sequence != first.Sequence {
			continue
		}
		part, _ := wire.ParseUserdataData(d)
		payload, more = append(payload, part...), up.More
	}
	return payload
}

// give gives the server the values that the CPU answered with.
func give(t *testing.T, srv *Server, req wire.UserdataRequest, qd, payload []byte, up *wire.UserdataParam) {
	t.Helper()
	info := func(b4, lang byte) []byte {
		b := make([]byte, wire.BlockInfoSize)
		b[4], b[10] = b4, lang
		return b
	}
	var blocks []Block
	switch {
	case req.Group == wire.UserdataGroupCPU:
		id, index, err := wire.ParseSZLRequest(qd)
		if err != nil {
			t.Fatal(err)
		}
		l := SZLList{ID: 0xFFFF, RecordSize: 1}
		if payload == nil { // refused: the server holds another list
			id = 0xFFFF
		} else {
			l = SZLList{ID: binary.BigEndian.Uint16(payload), Index: binary.BigEndian.Uint16(payload[2:]),
				RecordSize: int(binary.BigEndian.Uint16(payload[4:])), Count: int(binary.BigEndian.Uint16(payload[6:])), Records: payload[8:]}
		}
		if err := srv.SetSZL(id, index, l); err != nil {
			t.Fatalf("SZL 0x%04X: %v", id, err)
		}
		return
	case up.ErrorCode != 0:
	case req.Subfunction == wire.UserdataBlockCount:
		counts, err := wire.ParseBlockCountResponse(payload)
		if err != nil {
			t.Fatal(err)
		}
		for _, bc := range counts {
			for n := range bc.Count {
				blocks = append(blocks, Block{bc.BlockType, n, info(0, 0)})
			}
		}
	case req.Subfunction == wire.UserdataBlockList:
		entries, err := wire.ParseBlockListResponse(payload)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			blocks = append(blocks, Block{qd[5], int(e.BlockNumber), info(e.Flags, e.Language)})
		}
	case req.Subfunction == wire.UserdataBlockInfo:
		typ, num, _, err := wire.ParseBlockInfoRequest(qd)
		if err != nil {
			t.Fatal(err)
		}
		blocks = []Block{{typ, num, payload}}
	}
	if err := srv.SetBlocks(blocks); err != nil {
		t.Fatal(err)
	}
}
