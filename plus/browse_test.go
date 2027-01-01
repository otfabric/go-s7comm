// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// project is what a CPU answers to Browse: payloads by the id that is asked for.
type project struct {
	explore map[uint32]string
	typeOf  map[uint32]string
}

const refused = "d180b3a08086b9ff89 00000000"

// serve answers requests until the client ends the session or the connection.
func (p project) serve(c *cpu) {
	for {
		r, err := c.read()
		if err != nil {
			return
		}
		answer := "00"
		switch r.function {
		case wire.FuncExplore:
			answer = p.explore[binary.BigEndian.Uint32(r.payload)]
		case wire.FuncGetMultiVariables:
			answer = p.typeOf[0x8A0E0000|uint32(r.payload[10]&0x7F)<<7|uint32(r.payload[11])]
		}
		if answer == "" {
			answer = refused
		}
		c.reply(r, answer)
	}
}

func recordings(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("internal/wire/testdata/s7commplus-python/recordings.json")
	must(err)
	var all map[string]string
	must(json.Unmarshal(raw, &all))
	return all
}

func typeID(id uint32) string { return fmt.Sprintf("00 01 0012 %08x 00 00 05 00000000", id) }

// programOf is the list of blocks with the objects in blocks.
func programOf(blocks string) string {
	return "00 00000000 05 a1 00000003 9358 00 00 a3 8169 0015 0a 504c4350726f6772616d" + blocks + "a2 00000000"
}

func dataBlock(number byte) string {
	return fmt.Sprintf("a1 8a0e00%02x 940e 00 00 a3 8169 0015 02 44%02x a3 9359 0003 00%02x a2", number, '0'+number, number)
}

// typeWith is a type with members A, B and so on, then AA. A member with the
// number that intMember has gets one of its own.
func typeWith(id uint32, members ...string) string {
	all, names := "01000000", ""
	for i, m := range members {
		if rest, ok := strings.CutPrefix(m, "09000000 "); ok {
			m = le32(uint32(i+9)<<8|9) + rest
		}
		all += m
		name := string(rune('A' + i%26))
		if i >= 26 {
			name = fmt.Sprintf("%s%d", name, i/26)
		}
		names += fmt.Sprintf("%02x %x 00", len(name), name)
	}
	size := func(s string) int { return len(unhex(s)) }
	s := fmt.Sprintf("00 00000219 05 a1 %08x 837f 20 00 ab %04x %s 0000 ac", id, size(all), all)
	if names != "" {
		s += fmt.Sprintf("%04x %s", size(names), names)
	}
	return s + "0000 a2 00000000"
}

func intMember() string { return "09000000 11223344 05 8ac0 08 0000 0000" }

func structMember(id uint32) string {
	return "09000000 11223344 11 cac0 08 0000 0000 00000000 00000000" +
		fmt.Sprintf("%08x", binary.LittleEndian.Uint32(binary.BigEndian.AppendUint32(nil, id))) + "00000000 00000000 00000000 00000000"
}

// declared writes a member as a declaration in TIA Portal has it.
func declared(m Member) string {
	s := m.DataType.String()
	if m.Length != 0 {
		s = fmt.Sprintf("%s[%d]", s, m.Length)
	}
	if len(m.Dimensions) > 0 {
		var d []string
		for _, x := range m.Dimensions {
			d = append(d, fmt.Sprintf("%d..%d", x.Lower, int64(x.Lower)+int64(x.Count)-1))
		}
		s = fmt.Sprintf("Array[%s] of %s", strings.Join(d, ", "), s)
	}
	return m.Name + " : " + s
}

func declarations(t *Type) string {
	if t == nil {
		return "no type"
	}
	var all []string
	for _, m := range t.Members {
		s := declared(m)
		if m.Struct != nil {
			s += " {" + declarations(m.Struct) + "}"
		}
		if m.Err != nil {
			s += " (!)"
		}
		all = append(all, s)
	}
	return strings.Join(all, "; ")
}

// The recordings of a CPU 1512C-1 PN, against the declarations of the same
// blocks in the TIA Portal sources of s7-ground-truth. What the recordings
// were cut to does not include every type: those are marked with (!).
func TestBrowseRecordings(t *testing.T) {
	rec := recordings(t)
	types := func(name string, ids ...uint32) map[uint32]string {
		m := map[uint32]string{wire.ProgramID: programOf(dataBlock(1))}
		for _, id := range ids {
			m[id] = rec[name]
		}
		return m
	}
	tests := []struct {
		name, want string
		id         uint32
		explore    map[uint32]string
	}{
		{"scalars and arrays", "vBool : Bool; vByte : Byte; vWord : Word; vDWord : DWord; vLWord : LWord; vSInt : SInt; vUSInt : USInt; vInt : Int; vUInt : UInt; " +
			"vDInt : DInt; vUDInt : UDInt; vLInt : LInt; vULInt : ULInt; vReal : Real; vLReal : LReal; vS5Time : S5Time; vTime : Time; vLTime : LTime; " +
			"vDate : Date; vTod : Time_Of_Day; vLTod : LTime_Of_Day; vDt : Date_And_Time; vLdt : LDT; vDtl : DTL (!); vChar : Char; vWChar : WChar; " +
			"vString : String[254]; vString10 : String[10]; vWString : WString[254]; vWString10 : WString[10]; vStruct : Struct (!); " +
			"aBool : Array[0..9] of Bool; aInt : Array[-2..2] of Int; aInt2d : Array[0..1, 0..2] of Int; aString : Array[0..1] of String[8]; " +
			"aBool2d : Array[0..2, 0..4] of Bool; aAfter2d : Int",
			0x92000029, types("types_scalars_and_arrays", 0x92000029)},
		{"arrays", "IntArr : Array[0..4] of Int; WordArr : Array[5..7] of Word; RealArr : Array[-2..2] of Real; DIntMatrix : Array[1..2, 1..3] of DInt; " +
			"USInt3D : Array[0..1, 0..1, 0..1] of USInt; ByteArr : Array[0..3] of Byte; CharArr : Array[0..3] of Char; StrArr : Array[1..3] of String[8]; " +
			"WStrArr : Array[0..1] of WString[4]; TimeArr : Array[0..1] of Time; StructArr : Array[0..1] of Struct (!); UdtArr : Array[1..2] of Struct (!); " +
			"BoolArr : Array[0..9] of Bool; BoolMatrix : Array[0..1, 0..2] of Bool; FlagArr : Array[0..2] of Struct {Flag : Bool}; " +
			"FlagWordArr : Array[0..2] of Struct {Flag : Bool; Code : Word}; FlagMatrix : Array[0..1, 0..2] of Struct {Flag : Bool; Tag : Byte}",
			0x92000069, types("types_structures", 0x92000069, 0x92020069, 0x92030069, 0x92040069)},
		{"structures", "Outer : Struct (!); Point : Struct (!); Sample : Struct (!); Mixed : Struct (!); LastFlag : Bool; " +
			"Strided : Struct {Flags : Array[0..2] of Struct {Flag : Bool}; Grid : Array[0..1, 0..2] of Struct {Flag : Bool}; After : Int}",
			0x9200006B, types("types_structures", 0x9200006B, 0x9100000F, 0x9101000F, 0x9102000F)},
		{"types of the system", "aHwIo : Array[0..2] of HW_IO; aDbAny : Array[0..1] of DB_ANY; aObAny : Array[0..1] of OB_ANY; aConnRId : Array[0..1] of CONN_R_ID; " +
			"aEventAny : Array[1..2] of EVENT_ANY; aUaMask : Array[0..2] of OPC_UA_LocalizedTextEncodingMask; aUaLen : Array[0..1] of OPC_UA_ByteStringActualLength",
			0x92000053, types("types_system", 0x92000053)},
		{"IEC timer", "ST : Time; PT : Time; ET : Time; RU : Bool; IN : Bool; Q : Bool", 0x0200401F, types("types_iec_timer", 0x0200401F)},
		{"structure of Bool", "F0 : Bool; F1 : Bool; F2 : Bool; F3 : Bool; F4 : Bool; F5 : Bool; F6 : Bool; F7 : Bool; F8 : Bool; F9 : Bool",
			0x9205006C, types("types_structure_of_bool", 0x9205006C)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := opened(t, pinned(), project{tt.explore, map[uint32]string{0x8A0E0001: typeID(tt.id)}}.serve)
			p, err := s.Browse(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			b := p.Blocks[0]
			if b.Err != nil || b.Type == nil || b.Type.ID != tt.id {
				t.Fatalf("%+v", b)
			}
			if got := declarations(b.Type); got != tt.want {
				t.Errorf("\n got %s\nwant %s", got, tt.want)
			}
			for _, m := range b.Type.Members {
				want := FlagAccessible | FlagVisible
				if tt.id == 0x0200401F { // the timer has what a program may not change, or see
					switch m.Name {
					case "ST", "RU":
						want = 0
					case "ET", "Q":
						want |= FlagReadOnly
					}
				}
				if m.Flags&(FlagAccessible|FlagVisible|FlagReadOnly) != want || m.BitFlags&BitFlagRetain != 0 {
					t.Errorf("%s has flags 0x%04X and 0x%02X, want 0x%04X and not retentive", m.Name, m.Flags, m.BitFlags, want)
				}
				var refused *RefusedError
				if m.Err != nil && !errors.As(m.Err, &refused) {
					t.Errorf("%s: %v", m.Name, m.Err)
				}
			}
		})
	}
	t.Run("list of blocks", func(t *testing.T) {
		s := opened(t, pinned(), project{explore: map[uint32]string{wire.ProgramID: rec["program"]}}.serve)
		p, err := s.Browse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Blocks) != 2 || p.Blocks[0].Name != "Read_only" || p.Blocks[0].Number != 1 || p.Blocks[1].Name != "Data_block_2" || p.Blocks[1].Number != 2 {
			t.Errorf("%+v", p.Blocks)
		}
	})
}

// Everything that is not understood or refused is in the result with a reason.
func TestBrowseReports(t *testing.T) {
	const fb = 0x9200000F
	unknownType := "0b000000 11223344 fe 8ac0 08 0000 0000"
	fbArray := "0c000000 11223344 15 0ac0 08" + strings.Repeat("00", 104)
	bare := "0d000000 11223344 11 8ac0 08 0000 0000" // a structure in the layout of a number
	explore := map[uint32]string{
		wire.ProgramID: programOf(dataBlock(1) + dataBlock(2) + dataBlock(3) + dataBlock(4) + dataBlock(5) + dataBlock(6) + dataBlock(7) +
			"a1 8a120001 9412 00 00 a3 8169 0015 02 4642 a3 9359 0003 0001 a2" + // a function block
			"a1 8a990001 01 00 00 a3 8169 0015 01 58 a2" + // of an unknown class
			"a1 00000007 940e 00 00 a3 8169 0015 01 58 a2" + // a data block with another id
			"a1 8a0e0008 940e 00 00 a3 8169 0015 01 58 a3 9359 0003 0009 a2" + // and with another number
			"a1 8a0e0009 a378 00 00 a3 8169 0014 00 01 41 a2" + // a technology object whose name is a blob
			"a1 00000008 a378 00 00 a3 8169 0015 01 58 a2" + // and one that is no data block
			"a1 8a120002 9412 00 00 a2" + // a function block without a name
			"a1 8a120003 9412 00 00 a3 8169 0015 00 a2" + // and with an empty one
			"a1 8a120004 9412 00 00 a3 8169 0015 01 58 a1 8a130009 9413 00 00 a3 8169 0015 01 59 a1 8a13000a 9413 00 00 a2 a2 a2" + // with others in it
			"a1 8a120004 9412 00 00 a3 8169 0015 01 5a a2" + // with the id of another one
			"a1 8a0e000a 9412 00 00 a3 8169 0015 01 58 a2" + // and with that of a data block
			"a1 8a120005 9412 00 00 a3 8169 0015 01 58 a3 8169 0015 01 59 a2"), // and with two names
		fb + 1:     typeWith(fb+1, intMember(), structMember(fb+2), structMember(fb+3), structMember(fb+2), unknownType, fbArray, bare),
		fb + 2:     typeWith(fb+2, intMember()),
		fb + 4:     strings.Replace(typeWith(fb+4, intMember()), "01 41 00", "01 41 00 01 42 00", 1),
		fb + 5:     typeWith(fb+6, intMember()),
		0x90030000: typeWith(0x90030000, intMember()),
	}
	explore[fb+4] = strings.Replace(explore[fb+4], "ac0003", "ac0006", 1)
	s := opened(t, pinned(), project{explore, map[uint32]string{
		0x8A0E0001: typeID(fb + 1),
		0x8A0E0002: typeID(fb + 3), // the type is refused
		0x8A0E0003: typeID(0),
		0x8A0E0004: "00 00 01 d180b3a08086b9ff89 00 05 00000000", // the item is refused
		0x8A0E0005: "00 01 0004 05 00 00 05 00000000",            // a number in place of an id
		0x8A0E0006: typeID(fb + 4),
		0x8A0E0007: typeID(fb + 5),
		0x8A0E0008: typeID(fb + 2),
		0x8A0E0009: typeID(fb + 2),
	}}.serve)
	p, err := s.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	line := func(name string, typ *Type, err error) {
		s := name + ": " + declarations(typ)
		if err != nil {
			s += ": " + strings.ReplaceAll(err.Error(), "\n", " + ")
		}
		got = append(got, s)
	}
	for _, b := range p.Blocks {
		line(fmt.Sprintf("%s %q %d", b.Class, b.Name, b.Number), b.Type, b.Err)
	}
	for _, a := range p.Areas {
		line(a.Name, a.Type, a.Err)
	}
	const no = "the CPU refused Explore with return value 0xA2019A00019CFF89 (code -119)"
	want := []string{
		`data block "D1" 1: A : Int; B : Struct {A : Int}; C : Struct (!); D : Struct {A : Int}; E : type 254 (!); F : function block (!); G : Struct (!)`,
		`data block "D2" 2: no type: ` + no,
		`data block "D3" 3: no type: the CPU names no type for the block`,
		`data block "D4" 4: no type: the CPU refused GetMultiVariables with return value 0xA2019A00019CFF89 (code -119)`,
		`data block "D5" 5: no type: unexpected S7commPlus data: reply to GetMultiVariables: unsupported S7commPlus data: id of a type as a value of type 0x04`,
		`data block "D6" 6: no type: unexpected S7commPlus data: type 0x92000013 has 1 members and 2 names`,
		`data block "D7" 7: no type: unexpected S7commPlus data: no type 0x92000014 in the reply for it`,
		`function block "FB" 1: no type`,
		`class 1 "X" 0: no type: unexpected S7commPlus data: a block of the unknown class 1`,
		`data block "X" 0: no type: unexpected S7commPlus data: a data block with id 0x00000007`,
		`data block "X" 9: A : Int: unexpected S7commPlus data: number 9 for the data block with id 0x8A0E0008`,
		`technology object "" 0: A : Int: unexpected S7commPlus data: unsupported S7commPlus data: attribute 233 in an unknown form`,
		`technology object "X" 0: no type`,
		`function block "" 0: no type: unexpected S7commPlus data: a block without a name`,
		`function block "" 0: no type: unexpected S7commPlus data: a block without a name`,
		`function block "X" 0: no type: unexpected S7commPlus data: 2 objects inside the block`,
		`function block "Z" 0: no type: unexpected S7commPlus data: a block with the id 0x8A120004 of another one`,
		`function block "X" 0: no type: unexpected S7commPlus data: a function block with id 0x8A0E000A, which is for data blocks`,
		`function block "Y" 0: no type: unexpected S7commPlus data: unsupported S7commPlus data: a second name or number`,
		"inputs: no type: " + no, "outputs: no type: " + no, "bit memory: A : Int", "counters: no type: " + no, "timers: no type: " + no,
	}
	for i := range max(len(got), len(want)) {
		if i >= len(got) || i >= len(want) || got[i] != want[i] {
			t.Errorf("line %d:\n got %q\nwant %q", i, got[min(i, len(got)-1)], want[min(i, len(want)-1)])
		}
	}
	members := p.Blocks[0].Type.Members
	if members[1].Struct != members[3].Struct {
		t.Error("two members of one type do not share it")
	}
	for i, want := range map[int]string{2: "refused Explore", 4: "unknown type", 5: "function block instances", 6: "without the type"} {
		if err := members[i].Err; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("member %d: %v; want %q", i, err, want)
		}
	}
	if !errors.Is(members[4].Err, ErrProtocol) || !errors.Is(p.Blocks[2].Err, ErrNoType) {
		t.Error("the classes of the errors")
	}
}

// Requests are numbered as the sources say, and ask for each type once.
func TestBrowseRequests(t *testing.T) {
	var got []string
	done := make(chan struct{})
	address := startCPU(t, 1024, func(c *cpu) {
		defer close(done)
		c.open()
		for {
			r, err := c.read()
			if err != nil {
				return
			}
			got = append(got, fmt.Sprintf("%d %d %s %x %02x %x", r.version, r.sequence, r.function, r.session, r.flags, r.payload))
			answer := map[string]string{
				"00000003": programOf(dataBlock(1) + dataBlock(2)),
				"92000001": typeWith(0x92000001, structMember(0x92000001+1)),
				"92000002": typeWith(0x92000002, intMember()),
				"00000000": typeID(0x92000001),
			}[fmt.Sprintf("%x", r.payload[:4])]
			if r.function == wire.FuncDeleteObject {
				answer = "00"
			}
			if answer == "" {
				answer = refused
			}
			c.reply(r, answer)
		}
	})
	s, err := Dial(t.Context(), address, pinned())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Browse(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	<-done
	line := func(seq int, f wire.Function, message []byte) string {
		return fmt.Sprintf("2 %d %s 3b3 34 %x", seq, f, message[14:])
	}
	want := []string{line(3, wire.FuncExplore, wire.Explore(3, testSession, 3, 1, 233, 2521))}
	for i := range uint32(2) {
		want = append(want, line(4+int(i), wire.FuncGetMultiVariables, wire.ReadTypeID(0, testSession, 0x8A0E0001+i, 2+i)))
	}
	// The type of both blocks and the one in it, and then the areas.
	for i, id := range []uint32{0x92000001, 0x92000002, 0x90050000, 0x90060000, 0x90030000, 0x90020000, 0x90010000} {
		want = append(want, line(6+i, wire.FuncExplore, wire.Explore(0, testSession, id, uint32(4+i))))
	}
	want = append(want, line(13, wire.FuncDeleteObject, wire.DeleteSession(0, testSession, 1)))
	if !slices.Equal(got, want) {
		t.Errorf("\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func TestBrowseFails(t *testing.T) {
	deep := map[uint32]string{wire.ProgramID: programOf(dataBlock(1))}
	for i := range uint32(maxTypeDepth + 1) {
		deep[1000+i] = typeWith(1000+i, structMember(1001+i))
	}
	inItself := map[uint32]string{wire.ProgramID: programOf(dataBlock(1)), 1000: typeWith(1000, structMember(1001)), 1001: typeWith(1001, structMember(1000), structMember(1000))}
	first := map[uint32]string{0x8A0E0001: typeID(1000)}
	tests := map[string]struct {
		script func(*cpu)
		want   error
		ended  bool // the session, with it
	}{
		"list refused":                    {project{}.serve, nil, false},
		"list unreadable":                 {project{explore: map[uint32]string{3: "00 00000000 05 a2"}}.serve, ErrProtocol, false},
		"list of nothing":                 {project{explore: map[uint32]string{3: "00 00000000 05 00000000"}}.serve, ErrProtocol, false},
		"list of another":                 {project{explore: map[uint32]string{3: "00 00000000 05" + dataBlock(1) + "00000000"}}.serve, ErrProtocol, false},
		"list with another object beside": {project{explore: map[uint32]string{3: strings.Replace(programOf(""), "a2 00000000", "a2"+dataBlock(1)+"00000000", 1)}}.serve, ErrProtocol, false},
		"list with a warning":             {project{explore: map[uint32]string{3: "05" + programOf(dataBlock(1))[2:]}}.serve, nil, false},
		"list without a block":            {project{explore: map[uint32]string{3: programOf("")}}.serve, ErrEmptyProgram, false},
		"types nested deeply":             {project{deep, first}.serve, ErrLimit, false},
		"type that has itself":            {project{inItself, first}.serve, ErrLimit, false},
		"connection lost":                 {func(p *cpu) { p.expect(wire.FuncExplore) }, ErrDisconnected, true},
		"lost at the first block": {func(p *cpu) {
			p.reply(p.expect(wire.FuncExplore), programOf(dataBlock(1)))
			p.expect(wire.FuncGetMultiVariables)
		}, ErrDisconnected, true},
		"lost at a type": {func(p *cpu) {
			p.reply(p.expect(wire.FuncExplore), programOf(dataBlock(1)))
			p.reply(p.expect(wire.FuncGetMultiVariables), typeID(1000))
			p.expect(wire.FuncExplore)
		}, ErrDisconnected, true},
		"another reply": {func(p *cpu) {
			r := p.expect(wire.FuncExplore)
			r.sequence++
			p.reply(r, "00")
			p.drain()
		}, ErrProtocol, true},
		"message over the limit": {func(p *cpu) {
			p.expect(wire.FuncExplore)
			for range maxBrowseMessage/0xFFFF + 1 {
				p.send(append(unhex("7202ffff"), make([]byte, 0xFFFF)...))
			}
			p.drain()
		}, ErrLimit, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := opened(t, pinned(), tt.script)
			p, err := s.Browse(t.Context())
			if (p != nil) != errors.Is(tt.want, ErrEmptyProgram) || err == nil || !strings.HasPrefix(err.Error(), "s7commplus: browse: ") {
				t.Fatalf("%+v, %v", p, err)
			}
			if refused := (*RefusedError)(nil); tt.want == nil && !errors.As(err, &refused) || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("%v; want %v", err, tt.want)
			}
			if tt.ended {
				waitDone(t, s)
			} else if s.Err() != nil {
				t.Errorf("the session ended: %v", s.Err())
			}
		})
	}
	t.Run("the deepest", func(t *testing.T) {
		deep[1000+maxTypeDepth-1] = typeWith(1000+maxTypeDepth-1, intMember())
		p, err := opened(t, pinned(), project{deep, first}.serve).Browse(t.Context())
		if err != nil || p.Blocks[0].Type == nil {
			t.Error(err)
		}
	})
}

// The limits of the whole, without the traffic that it takes to reach them.
func TestBrowseTotals(t *testing.T) {
	s := opened(t, pinned(), project{}.serve)
	b := browser{s: s, types: map[uint32]*browsed{}}
	for id := range uint32(maxBrowseTypes + 1) {
		b.types[id] = &browsed{}
	}
	if err := b.fetch(t.Context(), 1); !errors.Is(err, ErrLimit) {
		t.Errorf("too many types: %v", err)
	}
	b = browser{s: opened(t, pinned(), project{explore: map[uint32]string{1: typeWith(1, intMember())}}.serve), types: map[uint32]*browsed{1: {}}, members: maxBrowseMembers - 1}
	if err := b.fetch(t.Context(), 1); err != nil || b.types[1].err != nil {
		t.Errorf("as many members as there may be: %v, %v", err, b.types[1].err)
	}
	if err := b.fetch(t.Context(), 1); !errors.Is(err, ErrLimit) {
		t.Errorf("too many members: %v", err)
	}
	b = browser{s: s, types: map[uint32]*browsed{1: {}}, octets: maxBrowseOctets}
	if err := b.fetch(t.Context(), 1); !errors.Is(err, ErrLimit) {
		t.Errorf("too many octets: %v", err)
	}
	if _, _, err := b.block(t.Context(), wire.Object{ID: 0x8A0E0001, Class: 2574}); !errors.Is(err, ErrLimit) {
		t.Errorf("too many octets at a block: %v", err)
	}
	if s.Err() != nil {
		t.Errorf("the session ended: %v", s.Err())
	}
}

// A reply may be larger than any message outside of Browse.
func TestBrowseLargeReply(t *testing.T) {
	var blocks strings.Builder
	for range 3000 {
		blocks.WriteString("a1 8a120001 9412 00 00 a3 8169 0015 14 4142434445464748494a4142434445464748494a a2")
	}
	s := opened(t, pinned(), project{explore: map[uint32]string{wire.ProgramID: programOf(blocks.String())}}.serve)
	p, err := s.Browse(t.Context())
	if err != nil || len(p.Blocks) != 3000 {
		t.Fatal(err)
	}
}

// Members that share a name or a number cannot be told apart. A reason that was
// there before stays.
func TestBrowseTwice(t *testing.T) {
	const unknown = 254
	p := oneBlock(
		decl{name: "a", id: 1, typ: 5}, decl{name: "b", id: 2, typ: 5}, decl{name: "c", id: 3, typ: 5}, decl{name: "a", id: 4, typ: 5},
		decl{name: "d", id: 3, typ: 5}, decl{name: "a", id: 5, typ: 5}, decl{name: "e", id: 6, typ: 5}, decl{name: "e", id: 7, typ: unknown},
		decl{name: "f", id: 8, typ: unknown}, decl{name: "g", id: 8, typ: 5})
	program := p.program(t)
	const twice, other = "the name or the number", "unknown type"
	for i, want := range []string{twice, "", twice, twice, twice, twice, twice, other, other, twice} {
		m := program.Blocks[0].Type.Members[i]
		if (m.Err == nil) != (want == "") || m.Err != nil && (!errors.Is(m.Err, ErrProtocol) || !strings.Contains(m.Err.Error(), want)) {
			t.Errorf("%s, number %d: %v; want %q", m.Name, m.ID, m.Err, want)
		}
	}
	for _, name := range []string{"D1.a", "D1.c", "D1.g"} {
		if v, err := program.Variable(name); v != nil || !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: %v, %v", name, v, err)
		}
	}
}

// The limit of the nesting holds in whatever order the types are measured.
func TestMeasure(t *testing.T) {
	b := newBrowser(nil)
	for i := range uint32(maxTypeDepth + 1) {
		b.types[i] = &browsed{inner: []innerType{{0, i + 1}}}
	}
	b.types[maxTypeDepth].inner = nil
	if n, err := b.measure(b.types[1], 1); n != maxTypeDepth || err != nil {
		t.Errorf("%d, %v", n, err)
	}
	if n, err := b.measure(b.types[0], 1); !errors.Is(err, errTooMuch) { // the types in it have their heights
		t.Errorf("%d, %v", n, err)
	}
}

func TestBrowseCancelled(t *testing.T) {
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	s := opened(t, pinned(), func(c *cpu) {
		r := c.expect(wire.FuncExplore)
		asked <- struct{}{}
		<-answer
		c.reply(r, programOf(dataBlock(1))) // too late
		project{explore: map[uint32]string{wire.ProgramID: programOf(dataBlock(2))}}.serve(c)
	})
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-asked; cancel() }()
	if _, err := s.Browse(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := s.Browse(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("with a context that has ended: %v", err)
	}
	// The reply is still under way, and the next one waits for it.
	short, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if _, err := s.Browse(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("behind a reply that does not come: %v", err)
	}
	close(answer)
	p, err := s.Browse(t.Context())
	if err != nil || len(p.Blocks) != 1 || p.Blocks[0].Number != 2 {
		t.Errorf("%+v, %v", p, err)
	}
}

// Close waits for the reply that is under way, and then the session is over
// for Browse.
func TestBrowseAndClose(t *testing.T) {
	asked, answer := make(chan struct{}), make(chan struct{})
	deleted := make(chan bool, 1)
	cfg := pinned()
	cfg.CloseTimeout = time.Minute // not to be reached, on a slow machine either
	s := opened(t, cfg, func(c *cpu) {
		r := c.expect(wire.FuncExplore)
		close(asked)
		<-answer
		c.reply(r, programOf(dataBlock(1)))
		r, err := c.read()
		deleted <- err == nil && r.function == wire.FuncDeleteObject
		c.reply(r, "00")
		c.drain()
	})
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := s.Browse(context.Background()); !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	})
	<-asked
	wg.Go(func() { _ = s.Close() })
	for closed := false; !closed; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		closed = s.closed
		s.mu.Unlock()
	}
	close(answer)
	wg.Wait()
	if !<-deleted {
		t.Error("the request after the reply was not the one that deletes the session")
	}
	if _, err := s.Browse(t.Context()); !errors.Is(err, ErrClosed) {
		t.Errorf("after Close: %v", err)
	}
}

// Close keeps its limit when the reply to Browse does not come.
func TestBrowseAndCloseWithoutReply(t *testing.T) {
	cfg := pinned()
	cfg.CloseTimeout = 200 * time.Millisecond
	asked := make(chan struct{})
	s := opened(t, cfg, func(c *cpu) { c.expect(wire.FuncExplore); close(asked); c.drain() })
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := s.Browse(context.Background()); !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	})
	<-asked
	start := time.Now()
	_ = s.Close()
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("Close took %s", d)
	}
	wg.Wait()
}

func TestBrowseAtOnce(t *testing.T) {
	s := opened(t, pinned(), project{explore: map[uint32]string{wire.ProgramID: programOf(dataBlock(1)), 1000: typeWith(1000, intMember())},
		typeOf: map[uint32]string{0x8A0E0001: typeID(1000)}}.serve)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			p, err := s.Browse(t.Context())
			if err != nil {
				t.Error(err)
			} else if got := declarations(p.Blocks[0].Type); got != "A : Int" {
				t.Error(got)
			}
		})
	}
	wg.Wait()
}

// The reply is taken from the reader, but not handed over yet, when the
// context ends: it still counts, or the session ends.
func TestWaitWithEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := &Session{done: make(chan struct{}), err: ErrProtocol}
	x := &exchange{reply: make(chan wire.Response, 1)}
	x.reply <- wire.Response{Sequence: 7}
	if reply, err := s.wait(ctx, x); err != nil || reply.Sequence != 7 {
		t.Errorf("%+v, %v", reply, err)
	}
	time.AfterFunc(10*time.Millisecond, func() { close(s.done) })
	if _, err := s.wait(ctx, x); err != ErrProtocol {
		t.Errorf("a reply that never comes: %v", err)
	}
	s, x = &Session{done: make(chan struct{})}, &exchange{}
	if s.pending = x; !errors.Is(func() error { _, err := s.wait(ctx, x); return err }(), context.Canceled) || !x.abandoned {
		t.Error("a request is not given up")
	}
}

func TestNames(t *testing.T) {
	for c, want := range map[fmt.Stringer]string{
		ClassFunction: "function", ClassProgramCycleOB: "program cycle organization block",
		ClassCyclicInterruptOB: "cyclic interrupt organization block", ClassDataType: "data type", Class(7): "class 7",
		DataType(1): "Bool", DataType(40): "Bool", DataType(18): "type 18", DataType(255): "type 255",
	} {
		if c.String() != want {
			t.Errorf("%s, want %s", c, want)
		}
	}
}

// blockWith browses a program with one data block, whose type the CPU answers
// with reply, and returns the block.
func blockWith(t *testing.T, reply string) Block {
	t.Helper()
	s := opened(t, pinned(), project{map[uint32]string{wire.ProgramID: programOf(dataBlock(1)), 1000: reply}, map[uint32]string{0x8A0E0001: typeID(1000)}}.serve)
	p, err := s.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p.Blocks[0]
}

// A reply that is not a type with both of its lists, once, is no type. The
// object is there in each of these, and can be read.
func TestBrowseNotAType(t *testing.T) {
	const members, names = "ab 0014 01000000 09000000 11223344 05 8ac0 08 0000 0000 0000", "ac 0003 01 41 00 0000"
	object := func(id, class, content string) string { return "a1 " + id + class + " 00 00 " + content + " a2 " }
	whole := object("000003e8", "837f", members+names)
	for name, tt := range map[string]struct{ objects, want string }{
		"no lists":                 {object("000003e8", "837f", ""), "no list"},
		"no list of names":         {object("000003e8", "837f", "ab0000"), "no list"},
		"no list of members":       {object("000003e8", "837f", "ac0000"), "no list"},
		"a data block":             {object("000003e8", "940e", "a3 8169 0015 01 41"), "class 2574"},
		"with lists and a class":   {object("000003e8", "940e", members+names), "class 2574"},
		"twice":                    {whole + whole, "twice"},
		"twice, one in the other":  {object("000003e8", "837f", members+names+whole), "twice"},
		"two lists of members":     {object("000003e8", "837f", members+"ab0000"+names), "second list of members"},
		"two lists of names":       {object("000003e8", "837f", members+names+"ac0000"), "second list of names"},
		"more members than names":  {object("000003e8", "837f", members+"ac0000"), "1 members and 0 names"},
		"a type with another id":   {object("000003e9", "837f", members+names), "no type"},
		"nothing, and no error":    {object("000003e8", "837f", "ab0000 ac0000"), ""},
		"in a container, no error": {object("00000219", "8416", whole), ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := blockWith(t, "00 00000219 05 "+tt.objects+"00000000")
			if tt.want == "" {
				if b.Err != nil || b.Type == nil {
					t.Errorf("%+v", b)
				}
			} else if b.Type != nil || !errors.Is(b.Err, ErrProtocol) || !strings.Contains(b.Err.Error(), tt.want) {
				t.Errorf("%+v; want %q", b, tt.want)
			}
		})
	}
}

// S7CommPlusDriver says that an area without tags has no lists. One without
// the other is not understood there either.
func TestBrowseEmptyArea(t *testing.T) {
	area := func(lists string) string { return "00 00000219 05 a1 90010000 837f 20 00 " + lists + " a2 00000000" }
	for lists, good := range map[string]bool{"": true, "ab0000 ac0000": true, "ab0000": false, "ac0000": false} {
		s := opened(t, pinned(), project{explore: map[uint32]string{wire.ProgramID: programOf(dataBlock(1)), 0x90010000: area(lists)}}.serve)
		p, err := s.Browse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if a := p.Areas[0]; (a.Err == nil) != good || (a.Type != nil) != good {
			t.Errorf("%q: %+v", lists, a)
		}
	}
}

// Every type of member in every layout: what is shown without Err is only what
// a member of the type has.
func TestBrowseLayouts(t *testing.T) {
	const (
		offsets = "0a000000 14000000 "
		sizes   = "01000000 02000000 03000000 04000000 "
		other   = "e9030000 " // type 1001
		one     = "00000000 02000000 "
		zero    = "00000000 00000000 00000000 00000000 "
		many    = "00000000 02000000 " + zero + "00000000 00000000 02000000 00000000 " + zero
	)
	rest := [16]string{0: offsets + other + sizes + zero + zero + zero + zero + "00000000 00000000", 1: "", 2: offsets, 3: offsets + one, 4: offsets + many, 5: offsets + other + sizes,
		6: offsets + one + "08000000 08000000 " + other + sizes, 7: offsets + many + "08000000 08000000 " + other + sizes, 15: offsets + other + sizes + "05000000 06000000"}
	copy(rest[8:15], rest[1:8])
	// The layouts in which a type is understood.
	number, text, struc := []int{1, 3, 4, 8, 10, 11}, []int{2, 3, 4, 9, 10, 11}, []int{5, 6, 7, 12, 13, 14, 15}
	allowed := func(typ DataType) []int {
		switch name := typ.String(); {
		case !typ.known():
			return nil
		case name == "String" || name == "WString":
			return text
		case name == "Struct" || name == "function block" || name == "DTL" || strings.HasPrefix(name, "IEC_"):
			return struc
		}
		return number
	}
	var members []string
	for typ := range 256 {
		for layout := range rest {
			lengths := "0400 0600"
			if DataType(typ).String() == "WString" && layout != 2 && layout != 9 {
				lengths = "0400 0c00"
			}
			members = append(members, fmt.Sprintf("09000000 11223344 %02x %x ac0 08 %s %s", typ, layout, lengths, rest[layout]))
		}
	}
	check := func(first int, list []Member) {
		for i, m := range list {
			typ, layout := DataType((first+i)/16), (first+i)%16
			good := slices.Contains(allowed(typ), layout)
			if m.DataType != typ || (m.Err == nil) != good {
				t.Errorf("%s in layout %d: %+v", typ, layout, m)
			}
			isStruct, isText := layout == 0 || layout >= 5 && layout <= 7 || layout >= 12, slices.Contains(text, layout) && (typ == 19 || typ == 62)
			if good && ((m.Struct != nil) != isStruct || (m.Length != 0) != isText || (len(m.Dimensions) > 0) != slices.Contains([]int{3, 4, 6, 7, 10, 11, 13, 14}, layout)) {
				t.Errorf("%s in layout %d: %+v", typ, layout, m)
			}
			if !good && layout != 0 && (m.Struct != nil) && typ.known() {
				t.Errorf("%s in layout %d has a type: %+v", typ, layout, m)
			}
		}
	}
	for first := 0; first < len(members); first += 512 {
		explore := map[uint32]string{wire.ProgramID: programOf(dataBlock(1)), 1000: typeWith(1000, members[first:first+512]...), 1001: typeWith(1001, intMember())}
		s := opened(t, pinned(), project{explore, map[uint32]string{0x8A0E0001: typeID(1000)}}.serve)
		p, err := s.Browse(t.Context())
		if err != nil || p.Blocks[0].Err != nil {
			t.Fatal(err, p.Blocks[0].Err)
		}
		check(first, p.Blocks[0].Type.Members)
	}
}

// The lengths in arrays of texts as the recordings have them, and as the Java server of
// monindo sends them. The second form is refused, in both ways to ask for a type, and no
// length is guessed. The members beside it are good.
func TestBrowseTextArrays(t *testing.T) {
	array := func(typ byte, lengths string) string {
		return fmt.Sprintf("09000000 11223344 %02x aac0 08 %s 0a000000 14000000 00000000 02000000", typ, lengths)
	}
	reply := typeWith(typeOfBlock, array(19, "0800 0a00"), array(62, "0400 0c00"), array(19, "0a00 0000"), array(19, "0200 0000"), array(62, "0400 0000"), intMember(),
		"09000000 11223344 13 9ac0 08 0200 0000"+strings.Repeat("00", 8)) // a String that is no array, with a length of 0
	for _, as := range []uint32{typeOfBlock, wire.TypesID} {
		explore := map[uint32]string{wire.ProgramID: programOf(dataBlock(1)), as: reply}
		if as == wire.TypesID {
			object := strings.TrimSuffix(strings.TrimPrefix(reply, "00 00000219 05 "), "00000000")
			explore[as] = allTypes(object)
		}
		program, err := opened(t, pinned(), project{explore, map[uint32]string{0x8A0E0001: typeID(typeOfBlock)}}.serve).Browse(t.Context())
		if err != nil || program.Blocks[0].Type == nil {
			t.Fatalf("%+v, %v", program, err)
		}
		for i, want := range []uint16{8, 4, 0, 0, 0, 0, 0} {
			m, name := program.Blocks[0].Type.Members[i], fmt.Sprintf("D1.%c", 'A'+i)
			known := want != 0 || i >= 5
			if m.Length != want || (m.Err == nil) != known || !known && !strings.Contains(m.Err.Error(), "do not give a declared length") {
				t.Errorf("%s: length %d, %v; want %d", name, m.Length, m.Err, want)
			}
			if i < 5 {
				name += "[1]"
			}
			if v, err := program.Variable(name); (err == nil) != known || (v == nil) != (err != nil) || err != nil && !errors.Is(err, ErrProtocol) {
				t.Errorf("%s: %v, %v", name, v, err)
			}
		}
	}
}

// Members are most of what Browse keeps. A CPU that sends as many as it may, in
// the forms that take the most, does not make it keep more than this.
func TestBrowseMemory(t *testing.T) {
	const budget = 160 // octets for a member, with its name, dimensions and errors
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	for name, raw := range map[string]wire.Member{
		"of an unknown type":            {Type: 254},
		"an array with six dimensions":  {Type: 5, Dimensions: make([]wire.Dimension, 6)},
		"something that does not fit":   {Type: 5, Struct: 1000, Err: wire.ErrLayout},
		"an array of what is not known": {Type: 21, Dimensions: make([]wire.Dimension, 6), Err: wire.ErrUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			o := wire.Object{ID: 1000, Members: make([]wire.Member, 1<<16), Names: make([]string, 1<<16)}
			for i := range o.Members {
				o.Members[i], o.Names[i] = raw, "Name"
			}
			b := browser{errs: map[error]error{}}
			before := heap()
			var types []*browsed
			for range maxBrowseMembers / len(o.Members) {
				types = append(types, &browsed{})
				b.keep(types[len(types)-1], o)
			}
			if used := heap() - before; used > maxBrowseMembers*budget {
				t.Errorf("%d members take %d octets, %d for each", maxBrowseMembers, used, used/maxBrowseMembers)
			} else {
				t.Logf("%d MiB, %d octets for each member", used>>20, used/maxBrowseMembers)
			}
			if len(b.errs) > 1 {
				t.Errorf("%d errors", len(b.errs))
			}
			runtime.KeepAlive(types)
			runtime.KeepAlive(o)
		})
	}
}

// A CPU that refuses and is gone: what counts is that the session has ended. The
// refusal may be beside it, and is never the error by itself.
func TestBrowseRefusedAndGone(t *testing.T) {
	for range 40 {
		s := opened(t, pinned(), func(c *cpu) {
			c.reply(c.expect(wire.FuncExplore), programOf(dataBlock(1)))
			c.reply(c.expect(wire.FuncGetMultiVariables), refused)
		})
		_, err := s.Browse(t.Context())
		if !errors.Is(err, ErrDisconnected) || !strings.HasPrefix(err.Error(), "s7commplus: browse: "+s.Err().Error()) || errors.Is(err, ErrAuthenticationRequired) {
			t.Fatal(err)
		}
	}
}

func TestEndOr(t *testing.T) {
	refusal := &RefusedError{}
	p := ints(1)
	s := opened(t, slow(), p.serve)
	if got := s.endOr(t.Context(), refusal); got != error(refusal) {
		t.Errorf("open: %v", got)
	}
	_ = s.Close()
	if got := s.endOr(t.Context(), refusal); got != s.Err() || got == nil {
		t.Errorf("ended: %v", got)
	}
	both := errors.Join(s.Err(), refusal)
	if got := s.endOr(t.Context(), both); got != both {
		t.Errorf("ended, and err says so: %v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := s.endOr(ctx, ctx.Err()); got != context.Canceled {
		t.Errorf("the context ended first: %v", got)
	}
	if got := s.endOr(ctx, refusal); got != s.Err() {
		t.Errorf("the context ended, and err is another: %v", got)
	}
}

// The session can end after the last answer and before the call returns. The error has
// both then, whatever the answer was, and says nothing twice.
func TestFailedKeepsTheAnswer(t *testing.T) {
	p := ints(1)
	s := opened(t, slow(), p.serve)
	refusal := &RefusedError{Request: "first"}
	answers := map[string]error{"refusal": refusal, "login": loginNeeded(refusal), "nothing": ErrEmptyProgram, "limit": ErrLimit, "protocol": ErrProtocol}
	for name, answer := range answers {
		if got := s.failed(t.Context(), "read", answer); got.Error() != "s7commplus: read: "+answer.Error() || !errors.Is(got, answer) {
			t.Errorf("open, %s: %v", name, got)
		}
	}
	_ = s.Close()
	for name, answer := range answers {
		got := s.failed(t.Context(), "read", answer)
		if want := "s7commplus: read: " + s.Err().Error() + "; before that: " + answer.Error(); got.Error() != want || !errors.Is(got, answer) || !errors.Is(got, s.Err()) {
			t.Errorf("ended, %s: %v; want %s", name, got, want)
		}
	}
	for name, end := range map[string]error{"the end itself": s.Err(), "with the answer": fmt.Errorf("%w; before that: %w", s.Err(), refusal)} {
		if got := s.failed(t.Context(), "read", end); got.Error() != "s7commplus: read: "+end.Error() {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A member can have more than one thing that is missing, or no name.
func TestBrowseMembersNotComplete(t *testing.T) {
	refusedType := "0c000000 11223344 15 0ac0 08 0000 0000 00000000 00000000 e9030000" + strings.Repeat("00", 88) // an array of instances
	reply := strings.Replace(typeWith(1000, refusedType, intMember()), "0006 01 41 0001 42 00", "0005 01 41 00 00 00", 1)
	b := blockWith(t, reply)
	if b.Err != nil || len(b.Type.Members) != 2 {
		t.Fatalf("%+v", b)
	}
	array, noName := b.Type.Members[0].Err, b.Type.Members[1].Err
	if refused := (*RefusedError)(nil); !errors.As(array, &refused) || !errors.Is(array, ErrProtocol) || !strings.Contains(array.Error(), "function block instances") {
		t.Errorf("the array: %v", array)
	}
	if noName == nil || !strings.Contains(noName.Error(), "without a name") {
		t.Errorf("the member without a name: %v", noName)
	}
}
