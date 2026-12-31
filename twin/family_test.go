// SPDX-License-Identifier: MIT

package twin

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/internal/capture"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/wire"
)

// recorded is what the captures have of one CPU family.
type recorded struct {
	files     map[string]bool // that have an answer with the length of a data block
	lengths   map[string]bool // the data blocks whose length was told
	asked     int             // requests for the information about a block
	protected map[string]bool // the areas of writes that were refused with 0x03
}

// recordings reads all captures. Their names have the family.
func recordings(t *testing.T) map[string]*recorded {
	t.Helper()
	const dir = "../testdata/captures/"
	files, err := filepath.Glob(dir + "*/*.pcap*")
	if err != nil || len(files) != 26 {
		t.Fatalf("captures: %d, %v", len(files), err)
	}
	all := map[string]*recorded{}
	for _, f := range files {
		name := strings.TrimPrefix(filepath.ToSlash(f), dir)
		family := strings.ToUpper(regexp.MustCompile(`_(s7-\d+)_`).FindStringSubmatch(name)[1])
		if all[family] == nil {
			all[family] = &recorded{map[string]bool{}, map[string]bool{}, 0, map[string]bool{}}
		}
		convs, err := capture.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range convs {
			all[family].add(name, c)
		}
	}
	return all
}

func (r *recorded) add(name string, c capture.Conversation) {
	asked := map[uint16][]byte{}
	for _, p := range c.PDUs {
		h, rest, err := wire.ParseS7Header(p.Data)
		if err != nil || len(rest) < int(h.ParamLength) {
			continue
		}
		param, data := rest[:h.ParamLength], rest[h.ParamLength:]
		if p.FromClient {
			asked[h.PDURef] = p.Data
			if q, err := wire.ParseUserdataRequest(param); err == nil && q.Group == wire.UserdataGroupBlock && q.Subfunction == wire.UserdataBlockInfo {
				r.asked++
			}
			continue
		}
		qh, q, err := wire.ParseS7Header(asked[h.PDURef])
		if err != nil {
			continue
		}
		delete(asked, h.PDURef)
		if codes, err := wire.ParseWriteVarResponseCodes(param, data); err == nil {
			specs, _, err := wire.ParseWriteVarRequest(q[:qh.ParamLength], q[qh.ParamLength:])
			for i, s := range specs {
				if err == nil && i < len(codes) && codes[i] == wire.RetCodeAccessFault {
					r.protected[wire.AreaString(s.Area)] = true
				}
			}
		}
		up, err := wire.ParseUserdataParam(param)
		if err != nil || up.Group != wire.UserdataGroupBlock || up.Subfunction != wire.UserdataBlockInfo || up.ErrorCode != 0 {
			continue
		}
		if payload, err := wire.ParseUserdataData(data); err == nil {
			if info, err := wire.ParseBlockInfoResponse(payload); err == nil && info.SubBlockType == subTypeDB {
				r.files[name] = true
				r.lengths[fmt.Sprintf("DB%d %d bytes %04X flags %d", info.Number, info.MC7Size, info.Checksum, info.Flags&flagDB)] = true
			}
		}
	}
}

var captureName = regexp.MustCompile(`[\w-]+/[\w.-]+\.pcap(ng)?`)

// Each entry of the table says what the captures have, and names the ones that have it. An
// entry that is not known has no recording.
func TestEvidence(t *testing.T) {
	all := recordings(t)
	if got := slices.Sorted(maps.Keys(all)); !slices.Equal(got, []string{"S7-1200", "S7-300", "S7-400"}) {
		t.Errorf("families with recordings: %q", got)
	}
	if len(families) != 4 {
		t.Errorf("%d families in the table", len(families))
	}
	for family, b := range families {
		r := all[string(family)]
		if r == nil {
			r = &recorded{}
		}
		if b.lengths.recorded != (len(r.lengths) > 0) || b.readOnly.recorded != r.protected["DB"] {
			t.Errorf("%s: %+v, and recorded are the lengths of %d data blocks and refused writes to %v", family, b, len(r.lengths), r.protected)
		}
		if !b.lengths.recorded && r.asked != 0 {
			t.Errorf("%s was asked %d times for the information about a block", family, r.asked)
		}
		if named := captureName.FindAllString(b.lengths.evidence, -1); !slices.Equal(slices.Sorted(slices.Values(named)), slices.Sorted(maps.Keys(r.files))) {
			t.Errorf("%s: the table names %q, and the lengths are in %v", family, named, r.files)
		}
	}
	old := all[string(project.FamilyS7300)]
	if len(old.lengths) != 7 || !maps.Equal(old.protected, map[string]bool{"T": true, "C": true}) {
		t.Errorf("S7-300: the lengths of %v, refused writes to %v", old.lengths, old.protected)
	}
	for block := range old.lengths {
		if !strings.HasSuffix(block, "flags 1") {
			t.Errorf("%s: another flag", block)
		}
	}
	if got := all[string(project.FamilyS7400)].protected; len(got) != 0 {
		t.Errorf("S7-400: refused writes to %v", got)
	}
}
