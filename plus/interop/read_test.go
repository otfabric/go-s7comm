//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
)

// variables returns the variables with these names, in a data block.
func variables(t *testing.T, p *plus.Program, block string, names ...string) (all []*plus.Variable) {
	t.Helper()
	for _, name := range names {
		v, err := p.Variable(block + "." + name)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, v)
	}
	return all
}

// errRefused stands for a RefusedError.
var errRefused = errors.New("a refusal")

// check reads variables, and compares the values with want. An error there is
// one that the result has to match.
func check(t *testing.T, s *plus.Session, p *plus.Program, block string, names []string, want []any) {
	t.Helper()
	results, err := s.Read(t.Context(), variables(t, p, block, names...)...)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if target, ok := want[i].(error); ok {
			refused := (*plus.RefusedError)(nil)
			if r.Value != nil || !errors.Is(r.Err, target) && (target != errRefused || !errors.As(r.Err, &refused)) {
				t.Errorf("%s: %v, %v; want the error %v", names[i], r.Value, r.Err, target)
			}
		} else if r.Err != nil || r.Value != want[i] {
			t.Errorf("%s: %T %v, %v; want %T %v", names[i], r.Value, r.Value, r.Err, want[i], want[i])
		}
	}
}

var (
	names = strings.Fields("Bool0 Bool1 Byte Word Int DWord DInt Real LReal USInt UInt UDInt SInt ULInt LInt LWord String WString Char")
	known = []any{true, false, uint8(0xA5), uint16(0xBEEF), int16(-1234), uint32(0xDEADBEEF), int32(-123456789), float32(3.5), -2.25,
		uint8(200), uint16(60000), uint32(4000000000), int8(-5), uint64(math.MaxUint64), int64(math.MinInt64), uint64(0x123456789ABCDEF0),
		"hello", "w\u00e4h",
		// The server sends a Char as a Byte. The source of S7CommPlusDriver
		// has a USInt there, and so it is refused, and not converted. There is
		// no recorded Char.
		plus.ErrValue}
)

// Every type that the server can declare, in one request.
func TestRead(t *testing.T) {
	p, s, _ := browse(t)
	check(t, s, p, "DB10", names, known)
}

// More variables than one request has.
func TestReadManyRequests(t *testing.T) {
	p, s, _ := browse(t)
	var many []string
	var want []any
	for range 6 {
		many, want = append(many, names...), append(want, known...)
	}
	check(t, s, p, "DB10", many, want)
}

// Elements of arrays and members of structures, whose types the server
// replays from the recordings of a CPU. That it finds the value shows that both
// sides count the elements in the same way. The items that it was given no value
// for are refused, between others that are good.
func TestReadReplayed(t *testing.T) {
	t.Run("standard block", func(t *testing.T) {
		p, s, _ := browse(t, "S7PLUS_TYPES="+recording(t, "types_scalars_and_arrays"), "S7PLUS_BLOCKS=41=92000029")
		check(t, s, p, "DB41", []string{"vDInt", "aBool[9]", "aBool[8]", "aInt[-2]", "aInt2d[1,2]", "aBool2d[1,0]", "aBool2d[2,4]", "aAfter2d"},
			[]any{int32(-70000), true, errRefused, int16(-2), int16(12), false, true, int16(32766)})
	})
	t.Run("optimized block", func(t *testing.T) {
		p, s, _ := browse(t, "S7PLUS_TYPES="+recording(t, "types_structures"), "S7PLUS_BLOCKS=105=92000069")
		check(t, s, p, "DB105", []string{"IntArr[3]", "IntArr[2]", "DIntMatrix[2,3]", "RealArr[-1]", "BoolMatrix[1,2]", "FlagArr[1].Flag", "FlagWordArr[2].Code",
			"FlagWordArr[1].Code", "FlagMatrix[1,2].Tag"},
			[]any{int16(-2), errRefused, int32(-70000), float32(-2.5), true, true, uint16(12), errRefused, uint8(0x7F)})
	})
}

// Two members of the server get each other's number between Browse and Read. So
// each number has a value of the same type, and it is that of the other one.
func TestReadAfterChange(t *testing.T) {
	p, s, server := browse(t)
	testserver.Docker(t, "kill", "--signal=USR1", server.Container)
	for start := time.Now(); !strings.Contains(server.Log(t), "changed"); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("the server does not change")
		}
	}
	changed := append([]any{plus.ErrStale, plus.ErrStale}, known[2:]...)
	check(t, s, p, "DB10", names, changed)
	p, err := s.Browse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check(t, s, p, "DB10", names, known)
}
