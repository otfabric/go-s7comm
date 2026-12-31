//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
)

// browse returns the program of a new server, with the server and a session.
func browse(t *testing.T, env ...string) (*plus.Program, *plus.Session, *testserver.Server) {
	t.Helper()
	s := startServer(t, true, env...)
	session, err := plus.Dial(t.Context(), s.Address, plus.Config{PinnedSHA256: [][sha256.Size]byte{s.Pin}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Err(); err != nil {
			t.Errorf("the session ended: %v", err)
		}
		_ = session.Close()
	})
	p, err := session.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p, session, s
}

// recording returns recorded types that the server can replay.
func recording(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../internal/wire/testdata/s7commplus-python/recordings.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]string
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	return recorded[name]
}

func members(t *plus.Type) string {
	if t == nil {
		return "-"
	}
	var all []string
	for _, m := range t.Members {
		s := fmt.Sprintf("%s %s", m.Name, m.DataType)
		if m.Length != 0 {
			s += fmt.Sprintf("[%d]", m.Length)
		}
		for _, d := range m.Dimensions {
			s += fmt.Sprintf(" %d+%d", d.Lower, d.Count)
		}
		if m.Struct != nil {
			s += " {" + members(m.Struct) + "}"
		}
		if m.Err != nil {
			s += " (!)"
		}
		all = append(all, s)
	}
	return strings.Join(all, ", ")
}

func blockOf(t *testing.T, p *plus.Program, id uint32) plus.Block {
	t.Helper()
	for _, b := range p.Blocks {
		if b.ID == id {
			return b
		}
	}
	t.Fatalf("no block 0x%08X in %+v", id, p.Blocks)
	return plus.Block{}
}

// The blocks that the server declares itself.
func TestBrowse(t *testing.T) {
	p, _, _ := browse(t)
	const want = "Bool0 Bool, Bool1 Bool, Byte Byte, Char Char, Word Word, Int Int, DWord DWord, DInt DInt, Real Real, LReal LReal, USInt USInt, UInt UInt, " +
		"UDInt UDInt, SInt SInt, ULInt ULInt, LInt LInt, LWord LWord, String String[254], WString WString[254]"
	b := blockOf(t, p, 0x8A0E000A)
	if got := members(b.Type); got != want || b.Err != nil || b.Class != plus.ClassDataBlock || b.Number != 10 || b.Name != "DB10" {
		t.Errorf("%q %v\n got %s\nwant %s", b.Name, b.Err, got, want)
	}
	if b := blockOf(t, p, 0x8A0E000B); b.Err == nil || b.Type != nil {
		t.Errorf("the block without members: %+v", b)
	} else {
		t.Logf("the block without members: %v", b.Err)
	}
	if b := blockOf(t, p, 0x8A120001); b.Err != nil || b.Class != plus.ClassFunctionBlock || b.Name != "Motor" || b.Number != 1 {
		t.Errorf("%+v", b)
	}
	if b := blockOf(t, p, 0x8A130007); b.Err != nil || b.Class != plus.ClassFunction || b.Name != "Übertrag" || b.Number != 7 {
		t.Errorf("%+v", b)
	}
	if b := blockOf(t, p, 0x8A990001); b.Err == nil || b.Name != "Other" {
		t.Errorf("%+v", b)
	}
	// The server has no areas and refuses them.
	for _, a := range p.Areas {
		if refused := (*plus.RefusedError)(nil); !errors.As(a.Err, &refused) || a.Type != nil {
			t.Errorf("%+v", a)
		}
	}
	// So a part of what it lists is missing, and that is no empty list.
	for of, listed := range map[string]func() (plus.Listing, error){"blocks": p.ListedBlocks, "tags": p.ListedTags} {
		refused := (*plus.RefusedError)(nil)
		if got, err := listed(); got != plus.ListingPartial || !errors.As(err, &refused) {
			t.Errorf("%s: %s, %v", of, got, err)
		}
	}
}

// Arrays, structures and user-defined types, which the server only replays:
// the types are a recording of a CPU.
func TestBrowseReplayed(t *testing.T) {
	tests := []struct {
		recording, blocks string
		want              map[uint32]string
	}{
		{"types_scalars_and_arrays", "41=92000029", map[uint32]string{0x8A0E0029: "vString String[254], vString10 String[10], vWString WString[254], vWString10 WString[10], vStruct Struct (!), " +
			"aBool Bool 0+10, aInt Int -2+5, aInt2d Int 0+2 0+3, aString String[8] 0+2, aBool2d Bool 0+3 0+5, aAfter2d Int"}},
		{"types_structures", "105=92000069,107=9200006B", map[uint32]string{
			0x8A0E0069: "FlagArr Struct 0+3 {Flag Bool}, FlagWordArr Struct 0+3 {Flag Bool, Code Word}, FlagMatrix Struct 0+2 0+3 {Flag Bool, Tag Byte}",
			0x8A0E006B: "LastFlag Bool, Strided Struct {Flags Struct 0+3 {Flag Bool}, Grid Struct 0+2 0+3 {Flag Bool}, After Int}"}},
	}
	for _, tt := range tests {
		t.Run(tt.recording, func(t *testing.T) {
			p, _, _ := browse(t, "S7PLUS_TYPES="+recording(t, tt.recording), "S7PLUS_BLOCKS="+tt.blocks)
			for id, want := range tt.want {
				if b := blockOf(t, p, id); b.Err != nil || !strings.HasSuffix(members(b.Type), want) {
					t.Errorf("%v\n got %s\nwant %s", b.Err, members(b.Type), want)
				}
			}
		})
	}
}
