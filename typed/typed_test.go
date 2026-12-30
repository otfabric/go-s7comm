// SPDX-License-Identifier: MIT

package typed_test

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/internal/gentest/plant"
	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/typed"
	"github.com/otfabric/go-s7comm/wire"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// motorBytes is the data block Motor of the plant, written down by hand.
const motorBytes = "42c80000" + "0100" + "41cc0000" + // Speed 100, Running, "Speed, set" 25.5
	"0100" + "3fc00000" + "0007" + // Axis[1]: Ready, 1.5, 7
	"0000" + "c0200000" + "ffff" + // Axis[2]: not ready, -2.5, -1
	"fff6" + "000a" + // Limits -10, 10
	"2611301234567892" + // Started
	"0a024d31" + "0000000000000000" + // Name M1
	"0104" + "02" // Drive 260, not Open, Closed

func unhex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// start gives a simulator with the memory of the plant, and a client of it.
func start(t testing.TB) (*server.Server, *client.Client) {
	t.Helper()
	srv, err := server.New(server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	inputs := make([]byte, 128)
	inputs[0], inputs[64], inputs[65] = 0x08, 0xFF, 0x85
	for _, err := range []error{
		srv.RegisterDB(12, unhex(t, motorBytes), server.AreaOptions{}),
		srv.RegisterDB(14, unhex(t, "3f80000040000000404000007fc00000"), server.AreaOptions{}),
		srv.RegisterArea(server.AreaInputs, inputs, server.AreaOptions{}),
		srv.RegisterArea(server.AreaOutputs, []byte{0xFE, 0x01}, server.AreaOptions{}),
		srv.RegisterArea(server.AreaMerkers, append(make([]byte, 20), 0x41, 0x20, 0, 0), server.AreaOptions{}),
		srv.RegisterArea(server.AreaTimers, append(make([]byte, 10), 0x01, 0x23), server.AreaOptions{}),
		srv.RegisterArea(server.AreaCounters, append(make([]byte, 6), 0x01, 0x23), server.AreaOptions{}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), ln) }()
	c := client.New("127.0.0.1", client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 1), client.WithTimeout(time.Minute))
	t.Cleanup(func() {
		_ = c.Close()
		_ = srv.Close()
		if err := <-done; !errors.Is(err, server.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	})
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	return srv, c
}

func check[T comparable](t *testing.T, c *client.Client, r typed.ReadOnly[T], want T) {
	t.Helper()
	if got, err := r.Read(t.Context(), c); err != nil || got != want {
		t.Errorf("%s: %+v, %v, want %+v", r.Name(), got, err, want)
	}
}

var started = time.Date(2026, 11, 30, 12, 34, 56, 789e6, time.UTC)

func motor() plant.MotorDB {
	return plant.MotorDB{
		Speed: 100, Running: true, SpeedSet: 25.5, Axis: [2]plant.UTAxis{{Ready: true, Position: 1.5, LastError: 7}, {Position: -2.5, LastError: -1}},
		Limits: plant.MotorDBLimits{Low: -10, High: 10}, Started: started, Name: "M1", Drive: 260, Closed: true,
	}
}

func TestRead(t *testing.T) {
	_, c := start(t)
	want := motor()
	check(t, c, plant.Motor, want)
	check(t, c, plant.MotorSpeed, want.Speed)
	check(t, c, plant.MotorRunning, true)
	check(t, c, plant.MotorSpeedSet, want.SpeedSet)
	check(t, c, plant.MotorAxis, want.Axis)
	check(t, c, plant.MotorLimits, want.Limits)
	check(t, c, plant.MotorStarted, started)
	check(t, c, plant.MotorName, "M1")
	check(t, c, plant.MotorDrive, 260)
	check(t, c, plant.MotorOpen, false)
	check(t, c, plant.MotorClosed, true)
	check(t, c, plant.StartButton, true)
	check(t, c, plant.Level, -123)
	check(t, c, plant.Pump, true)
	check(t, c, plant.Setpoint, 10)
	check(t, c, plant.Delay, 1230*time.Millisecond)
	check(t, c, plant.Parts, 123)
	if curve, err := plant.Curve.Read(t.Context(), c); err != nil || curve[2] != 3 || curve[3] == curve[3] {
		t.Errorf("%v, %v", curve, err)
	}
	if n := plant.MotorSpeedSet.Name(); n != "Motor.Speed, set" || plant.MotorAxis.Block() != plant.Motor.Block() || plant.Motor.Block().Layout != "verified" || plant.Pump.Block() != (typed.Block{}) {
		t.Errorf("%s, %+v", n, plant.MotorAxis.Block())
	}
}

// A read changes nothing, and nothing but reads is sent.
func TestReadsOnly(t *testing.T) {
	srv, c := start(t)
	_, _ = plant.Motor.Read(t.Context(), c)
	_ = plant.Motor.Block().Check(t.Context(), c)
	if got, err := srv.Read(server.AreaDB, 12, 0, 53); err != nil || hex.EncodeToString(got) != motorBytes {
		t.Errorf("%x, %v", got, err)
	}
}

// Bytes that are no value leave a zero, an error with the name, and the other values.
func TestValueErrors(t *testing.T) {
	srv, c := start(t)
	if err := srv.Write(server.AreaDB, 12, 30, make([]byte, 9)); err != nil { // Started, and the length of Name
		t.Fatal(err)
	}
	got, err := plant.Motor.Read(t.Context(), c)
	want := motor()
	want.Started, want.Name = time.Time{}, ""
	var all typed.ValueErrors
	if got != want || !errors.Is(err, typed.ErrValue) || !errors.Is(err, codec.ErrOutOfRange) || !errors.As(err, &all) || all[0].Name != "Motor.Started" {
		t.Errorf("%+v, %v", got, err)
	}
	if len(all) != 2 || all[1].Name != "Motor.Name" || !strings.HasSuffix(err.Error(), ", and 1 more") {
		t.Errorf("%v", err)
	}
	if (typed.ValueErrors)(nil).Error() == "" {
		t.Error("no text")
	}
	type rows struct {
		A [2][2]struct {
			D time.Time `s7:"0.0" s7type:"Date_And_Time" s7name:"d"`
		} `s7:"0.0" s7type:"Array[1..2,5..6] of Struct" s7step:"16.0 8.0" s7name:"a"`
	}
	r := typed.Whole[rows](typed.Block{Name: "R", Number: 12, Size: 32})
	if _, err := r.Read(t.Context(), c); !errors.As(err, &all) || len(all) != 4 || all[2].Name != "R.a[2][5].d" {
		t.Errorf("%v", err)
	}
}

func TestReadFails(t *testing.T) {
	_, c := start(t)
	missing := typed.Whole[plant.SpareDB](typed.Block{Name: "Spare", Number: 99, Size: 4})
	if v, err := missing.Read(t.Context(), c); err == nil || v != (plant.SpareDB{}) || !strings.HasPrefix(err.Error(), "read Spare: ") || errors.Is(err, typed.ErrMapping) {
		t.Errorf("%+v, %v", v, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := plant.MotorSpeed.Read(ctx, c); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	// The data block of the controller is shorter than that of the project.
	long := typed.Whole[plant.MotorDB](typed.Block{Name: "Motor", Number: 14, Size: 53})
	if _, err := long.Read(t.Context(), c); err == nil {
		t.Error("read past the end of the block")
	}
}

// A member of a member would be read from the start of the data block, so there is
// none: a wrong value without an error is the worst that this package could give.
func TestMemberOfMember(t *testing.T) {
	_, c := start(t)
	// Limits is at byte 28 and High at 2 in it. Byte 2 of the block is in Speed.
	if v, err := typed.Member[int16](plant.MotorLimits, "High").Read(t.Context(), c); !errors.Is(err, typed.ErrMapping) || v != 0 {
		t.Errorf("Limits.High: %d, %v", v, err)
	}
	type outer struct {
		Speed float32 `s7:"0.0" s7type:"Real" s7name:"Speed"`
		First struct {
			X int16 `s7:"0.0" s7type:"Int" s7name:"x"`
		} `s7:"4.0" s7type:"Struct" s7name:"first"`
	}
	b := typed.Whole[outer](typed.Block{Name: "Motor", Number: 12, Size: 53})
	first := typed.Member[struct {
		X int16 `s7:"0.0" s7type:"Int" s7name:"x"`
	}](b, "first")
	if v, err := first.Read(t.Context(), c); err != nil || v.X != 0x0100 {
		t.Errorf("a member that is a structure: %+v, %v", v, err)
	}
	if v, err := typed.Member[int16](first, "x").Read(t.Context(), c); !errors.Is(err, typed.ErrMapping) || v != 0 {
		t.Errorf("first.x: %d, %v", v, err)
	}
	// The whole structure is the way to it.
	check(t, c, plant.MotorLimits, plant.MotorDBLimits{Low: -10, High: 10})
}

// The length that the controller tells is equal, or another one, or it says nothing.
func TestCheck(t *testing.T) {
	srv, c := start(t)
	tell := func(asked, number, size int) {
		t.Helper()
		info, err := wire.EncodeBlockInfoRecord(wire.BlockInfoData{Language: 5, SubBlockType: 0x0A, Number: number, MC7Size: size})
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.SetBlocks([]server.Block{{Type: wire.BlockTypeDB, Number: asked, Info: info}}); err != nil {
			t.Fatal(err)
		}
	}
	b := typed.Block{Name: "B", Number: 12, Size: 53}
	if err := b.Check(t.Context(), c); !errors.Is(err, typed.ErrUnverified) || errors.Is(err, typed.ErrBlock) {
		t.Errorf("a controller that does not tell: %v", err)
	}
	const equal, other, unknown = "equal", "other", "unknown"
	for _, test := range []struct {
		project, told int
		want          string
	}{
		{53, 53, equal},
		{53, 54, unknown}, // rounded up, or another block
		{53, 52, other},
		{53, 55, other},
		{53, 0, other},
		{54, 54, equal},
		{54, 55, other},
		{54, 53, other},
		{1, 1, equal},
		{1, 2, unknown},
		{65534, 65534, equal},
		{65534, 65535, other},
		{65535, 65535, equal},
		{65535, 0, unknown}, // 65,536 in 16 bits
		{65535, 65534, other},
		{65536, 0, unknown}, // cannot be told in 16 bits
		{65536, 65535, unknown},
		{65536, 53, unknown},
	} {
		tell(12, 12, test.told)
		b.Size = test.project
		err := b.Check(t.Context(), c)
		got := equal
		switch {
		case errors.Is(err, typed.ErrBlock) && !errors.Is(err, typed.ErrUnverified):
			got = other
		case errors.Is(err, typed.ErrUnverified) && !errors.Is(err, typed.ErrBlock):
			got = unknown
		case err != nil:
			got = "neither"
		}
		if got != test.want {
			t.Errorf("%d bytes in the project, %d told: %s (%v), want %s", test.project, test.told, got, err, test.want)
		}
	}

	b.Size = 53
	tell(12, 13, 53)
	if err := b.Check(t.Context(), c); !errors.Is(err, typed.ErrUnverified) {
		t.Errorf("an answer about another block: %v", err)
	}
	b.Number = 13
	if err := b.Check(t.Context(), c); !errors.Is(err, typed.ErrUnverified) || errors.Is(err, typed.ErrBlock) {
		t.Errorf("a block that is not there: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.Check(ctx, c); !errors.Is(err, typed.ErrUnverified) || !errors.Is(err, context.Canceled) {
		t.Errorf("a call that was given up: %v", err)
	}
}

// Check and Whole refuse the same data blocks, and Check before it asks.
func TestInvalidBlock(t *testing.T) {
	type one struct {
		A bool `s7:"0.0" s7type:"Bool" s7name:"a"`
	}
	for _, b := range []typed.Block{
		{}, {Number: 1}, {Number: 1, Size: -1}, {Number: 1, Size: 65537}, {Number: 1, Size: 65536 + 53},
		{Size: 2}, {Number: -1, Size: 2}, {Number: 65536, Size: 2}, {Number: 65536 + 12, Size: 53},
	} {
		if err := failed(typed.Whole[one](b)); !errors.Is(err, typed.ErrMapping) {
			t.Errorf("Whole of %+v: %v", b, err)
		}
		if err := b.Check(t.Context(), nil); !errors.Is(err, typed.ErrMapping) { // no client: nothing is asked
			t.Errorf("Check of %+v: %v", b, err)
		}
	}
	if err := plant.Pump.Block().Check(t.Context(), nil); !errors.Is(err, typed.ErrMapping) {
		t.Errorf("Check for a tag: %v", err)
	}
}

func whole[T any](size int) error {
	return failed(typed.Whole[T](typed.Block{Name: "B", Number: 1, Size: size}))
}

// failed returns the error of a mapping. Nothing is sent: there is no client.
func failed[T any](r typed.ReadOnly[T]) error {
	defer func() { _ = recover() }() // of a mapping that is right
	_, err := r.Read(context.Background(), nil)
	return err
}

// A type that was changed by hand is refused before anything is sent.
func TestMapping(t *testing.T) {
	type inner struct {
		X int16 `s7:"0.0" s7type:"Int" s7name:"x"`
	}
	for name, err := range map[string]error{
		"no structure": whole[int](4),
		"no fields":    whole[struct{}](4),
		"no tag":       whole[struct{ A int16 }](4),
		"not exported": whole[struct {
			_ int16 `s7:"0.0" s7type:"Int" s7name:"a"`
		}](4),
		"no type": whole[struct {
			A int16 `s7:"0.0" s7name:"a"`
		}](4),
		"another Go type": whole[struct {
			A int32 `s7:"0.0" s7type:"Int" s7name:"a"`
		}](4),
		"in a byte": whole[struct {
			A int16 `s7:"0.1" s7type:"Int" s7name:"a"`
		}](4),
		"a structure in a byte": whole[struct {
			A inner `s7:"0.1" s7type:"Struct" s7name:"a"`
		}](4),
		"over each other": whole[struct {
			A int16 `s7:"0.0" s7type:"Int" s7name:"a"`
			B int16 `s7:"1.0" s7type:"Int" s7name:"b"`
		}](4),
		"past the block": whole[struct {
			A int16 `s7:"4.0" s7type:"Int" s7name:"a"`
		}](4),
		"past every block": whole[struct {
			A int16 `s7:"65535.0" s7type:"Int" s7name:"a"`
		}](65536),
		"no step": whole[struct {
			A [2]int16 `s7:"0.0" s7type:"Array[0..1] of Int" s7name:"a"`
		}](4),
		"a bad step": whole[struct {
			A [2]int16 `s7:"0.0" s7type:"Array[0..1] of Int" s7step:"x" s7name:"a"`
		}](4),
		"a small step": whole[struct {
			A [2]int16 `s7:"0.0" s7type:"Array[0..1] of Int" s7step:"1.0" s7name:"a"`
		}](4),
		"a step in a byte": whole[struct {
			A [2]int16 `s7:"0.0" s7type:"Array[0..1] of Int" s7step:"2.1" s7name:"a"`
		}](4),
		"a large step": whole[struct {
			A [2]int16 `s7:"0.0" s7type:"Array[0..1] of Int" s7step:"65535.0" s7name:"a"`
		}](4),
		"another count": whole[struct {
			A [3]int16 `s7:"0.0" s7type:"Array[0..1] of Int" s7step:"2.0" s7name:"a"`
		}](4),
		"a slice": whole[struct {
			A []int16 `s7:"0.0" s7type:"Array[0..1] of Int" s7step:"2.0" s7name:"a"`
		}](4),
		"rows of another type": whole[struct {
			A [2][2]int8 `s7:"0.0" s7type:"Array[0..1,0..1] of Int" s7step:"4.0 2.0" s7name:"a"`
		}](8),
		"no size":        whole[inner](0),
		"a number":       failed(typed.Whole[inner](typed.Block{Name: "B", Size: 2})),
		"the zero value": failed(typed.ReadOnly[int16]{}),
		"no member":      failed(typed.Member[int16](plant.Motor, "speed")),
		"member type":    failed(typed.Member[float64](plant.Motor, "Speed")),
		"member of none": failed(typed.Member[int16](typed.Whole[int](typed.Block{}), "a")),
		"member of zero": failed(typed.Member[int16](typed.ReadOnly[inner]{}, "x")),
		"tag area":       failed(typed.Tag[int16]("T", "D", "0.0", "Int")),
		"tag type":       failed(typed.Tag[int16]("T", "M", "0.0", "DInt")),
		"tag place":      failed(typed.Tag[int16]("T", "M", "0", "Int")),
		"tag bit":        failed(typed.Tag[int16]("T", "M", "0.1", "Int")),
		"tag structure":  failed(typed.Tag[inner]("T", "M", "0.0", "Struct")),
		"timer number":   failed(typed.Tag[time.Duration]("T", "T", "1.0", "Timer")),
		"timer type":     failed(typed.Tag[uint16]("T", "C", "1", "Word")),
		"timer area":     failed(typed.Tag[time.Duration]("T", "M", "1.0", "Timer")),
	} {
		if !errors.Is(err, typed.ErrMapping) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
