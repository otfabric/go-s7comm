// SPDX-License-Identifier: MIT

package typed_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/cputest"
	"github.com/otfabric/go-s7comm/plus/internal/gentest/plant"
	"github.com/otfabric/go-s7comm/plus/typed"
)

// values are all names in the kept code that have a value.
var values = []typed.Readable{
	plant.AllTypesMBool, plant.AllTypesMByte, plant.AllTypesMWord, plant.AllTypesMDWord, plant.AllTypesMLWord, plant.AllTypesMSInt,
	plant.AllTypesMInt, plant.AllTypesMDInt, plant.AllTypesMLInt, plant.AllTypesMUSInt, plant.AllTypesMUInt, plant.AllTypesMUDInt,
	plant.AllTypesMULInt, plant.AllTypesMReal, plant.AllTypesMLReal, plant.AllTypesMS5Time, plant.AllTypesMTime, plant.AllTypesMLTime,
	plant.AllTypesMDate, plant.AllTypesMTOD, plant.AllTypesMLTOD, plant.AllTypesMDT, plant.AllTypesMLDT, plant.AllTypesMDTL,
	plant.AllTypesMChar, plant.AllTypesMWChar, plant.AllTypesMString, plant.AllTypesMWString, plant.AllTypesMHW, plant.AllTypesMOB,
	plant.AllTypesMConn, plant.AllTypesMEvent,
	plant.DataBlock1Ready, plant.DataBlock1Speed, plant.DataBlock1LastError, plant.DataBlock1Label,
	plant.LegacyCount,
	plant.MotorSpeed, plant.MotorRunning, plant.MotorSpeedSet, plant.MotorCounts, plant.MotorGrid, plant.MotorAxis, plant.MotorLimits,
	plant.MotorStarted, plant.MotorName, plant.MotorNames,
	plant.PumpOn, plant.PumpJoint,
	plant.Level, plant.PumpLamp, plant.Setpoint, plant.StartButton,
}

func bind(t *testing.T, program *plus.Program, names ...typed.Readable) *typed.Bound {
	t.Helper()
	b, err := typed.Bind(program, names...)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// from calls From of a name whose type the test does not know.
func from(v typed.Values, name typed.Readable) (any, error) {
	out := reflect.ValueOf(name).MethodByName("From").Call([]reflect.Value{reflect.ValueOf(v)})
	err, _ := out[1].Interface().(error)
	return out[0].Interface(), err
}

// check compares a value in Go with what the CPU has for each part of it, and returns the
// number of parts.
func (p *cpu) check(t *testing.T, name string, v reflect.Value) (parts int) {
	t.Helper()
	if want, ok := p.Want[name]; ok {
		if !reflect.DeepEqual(v.Interface(), want) {
			t.Errorf("%s is %v (%s), want %v (%T)", name, v, v.Type(), want, want)
		}
		return 1
	}
	if v.Kind() != reflect.Struct {
		t.Errorf("%s: the CPU has nothing to compare with %v", name, v)
		return 0
	}
	for i := range v.NumField() {
		f := v.Type().Field(i)
		of, limits := strings.TrimPrefix(f.Tag.Get("s7type"), "Array"), ""
		if of != f.Tag.Get("s7type") {
			limits, _, _ = strings.Cut(of[1:], "]")
		}
		parts += p.elements(t, name+"."+quoted(f.Tag.Get("s7name")), limits, v.Field(i))
	}
	return parts
}

// elements is check for an array with limits, or for what is none.
func (p *cpu) elements(t *testing.T, name, limits string, v reflect.Value) (parts int) {
	t.Helper()
	if limits == "" {
		return p.check(t, name, v)
	}
	var low []int
	for d := range strings.SplitSeq(limits, ", ") {
		var l, h int
		if _, err := fmt.Sscanf(d, "%d..%d", &l, &h); err != nil {
			t.Fatal(err)
		}
		low = append(low, l)
	}
	var each func(v reflect.Value, index []string)
	each = func(v reflect.Value, index []string) {
		if len(index) == len(low) {
			parts += p.check(t, name+"["+strings.Join(index, ",")+"]", v)
			return
		}
		for i := range v.Len() {
			each(v.Index(i), append(slices.Clip(index), fmt.Sprint(low[len(index)]+i)))
		}
	}
	each(v, nil)
	return parts
}

// Every value of the plant comes as its Go type, in one call, and as the CPU has it.
func TestRead(t *testing.T) {
	p := newCPU(t, source(t))
	s, program := p.Browsed(t)
	b := bind(t, program, append(slices.Clone(values), values[0], plant.MotorSpeed)...)
	if got := len(b.Variables()); got != len(values) {
		t.Errorf("%d variables for %d names", got, len(values))
	}
	for i, v := range b.Variables() {
		if v.Name() != values[i].Name() {
			t.Errorf("%s has the variable %s", values[i].Name(), v.Name())
		}
	}
	v, err := b.Read(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	limits := map[string]string{"Motor.Counts": "1..4", "Motor.Grid": "0..1, -1..1", "Motor.Axis": "1..2", "Motor.Names": "1..2"}
	parts := 0
	for _, name := range values {
		got, err := from(v, name)
		if err != nil {
			t.Errorf("%s: %v", name.Name(), err)
			continue
		}
		if r, ok := v.Result(name); !ok || r.Err != nil || r.Value == nil {
			t.Errorf("%s: %+v, %t", name.Name(), r, ok)
		}
		parts += p.elements(t, name.Name(), limits[name.Name()], reflect.ValueOf(got))
	}
	if parts != 74 {
		t.Errorf("%d parts were compared", parts)
	}
	for _, names := range p.Log {
		if n := len(strings.Fields(names)); n > 20 {
			t.Errorf("a request for %d values", n)
		}
	}

	// A value is a copy: nothing that is done to it is in the next one.
	axis, err := plant.MotorAxis.From(v)
	counts, err2 := plant.MotorCounts.From(v)
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	axis[1].Speed, counts[0] = -1, -99
	if again, _ := plant.MotorAxis.From(v); again == axis {
		t.Error("the value changed")
	}
	if again, _ := plant.MotorCounts.From(v); again == counts {
		t.Error("the value changed")
	}
}

// A part has the name that the PLC has for it, and its own address.
func TestReadParts(t *testing.T) {
	p := newCPU(t, source(t))
	s, program := p.Browsed(t)
	names := []typed.Readable{
		typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *float32 { return &a[1].Speed }),
		typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *plant.UTAxis { return &a[0] }),
		typed.Part(plant.MotorGrid, func(a *[2][3]bool) *bool { return &a[1][2] }),
		typed.Part(plant.MotorCounts, func(a *[4]int16) *int16 { return &a[3] }),
		typed.Part(plant.MotorLog, func(a *[5000]plant.MotorDBLog) *uint16 { return &a[7].Code }),
		typed.Part(plant.MotorDrive, func(a *plant.UTDrive) *float32 { return &a.Current }),
		typed.Part(plant.MotorDrives, func(a *[2]plant.UTDrive) *uint16 { return &a[1].Module }),
		typed.Part(plant.Motor, func(a *plant.MotorDB) *int32 { return &a.Limits.AB }),
		typed.Part(plant.DataBlock1, func(a *plant.UTAxis) *string { return &a.Label }),
		typed.Member[uint16](plant.MotorDrive, "Module"),
	}
	want := []string{
		"Motor.Axis[2].Speed", "Motor.Axis[1]", "Motor.Grid[1,1]", "Motor.Counts[4]", "Motor.Log[7].Code", "Motor.Drive.Current",
		"Motor.Drives[1].Module", `Motor.Limits."a.b"`, `"Data block.1".Label`, "Motor.Drive.Module",
	}
	v, err := bind(t, program, names...).Read(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range names {
		if n.Name() != want[i] {
			t.Errorf("%s, want %s", n.Name(), want[i])
		}
		got, err := from(v, n)
		if err != nil || p.check(t, want[i], reflect.ValueOf(got)) == 0 {
			t.Errorf("%s: %v, %v", n.Name(), got, err)
		}
	}
}

// What the CPU refuses, and what it sends in another form, is the error of that name.
func TestReadErrors(t *testing.T) {
	p := newCPU(t, source(t))
	s, program := p.Browsed(t)
	b := bind(t, program, plant.MotorSpeed, plant.MotorAxis, plant.MotorRunning, plant.PumpOn)
	p.Change(func() {
		delete(p.Values, p.Address["Motor.Axis[2].Last error"])
		p.Values[p.Address["Motor.Running"]] = "0007 0001"
	})
	v, err := b.Read(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := plant.MotorSpeed.From(v); err != nil || got != p.Want["Motor.Speed"] {
		t.Error(got, err)
	}
	// One part is missing, and then there is no value with the others.
	var refusal *plus.RefusedError
	if got, err := plant.MotorAxis.From(v); !errors.As(err, &refusal) || got != [2]plant.UTAxis{} || !strings.Contains(err.Error(), `"Motor.Axis"`) {
		t.Error(got, err)
	}
	if got, err := plant.MotorRunning.From(v); err == nil || got {
		t.Error(got, err)
	}
	if got, err := plant.MotorCounts.From(v); !errors.Is(err, typed.ErrAbsent) || got != [4]int16{} {
		t.Error(got, err)
	}
	if r, ok := v.Result(plant.MotorCounts); ok || r.Value != nil {
		t.Errorf("%+v", r)
	}

	// Values without anything, and names without anything.
	var none typed.ReadOnly[bool]
	for _, v := range []typed.Values{{}, v} {
		if _, err := none.From(v); !errors.Is(err, typed.ErrAbsent) {
			t.Error(err)
		}
		if _, ok := v.Result(none); ok {
			t.Error("a result for no name")
		}
		if _, ok := v.Result(nil); ok {
			t.Error("a result for nil")
		}
	}
	if _, err := plant.PumpOn.From(typed.Values{}); !errors.Is(err, typed.ErrAbsent) {
		t.Error(err)
	}
	if none.Name() != "" || (typed.Group[bool]{}).Name() != "" || plant.Motor.Name() != "Motor" {
		t.Error("another name")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if v, err = b.Read(ctx, s); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if _, err := plant.MotorSpeed.From(v); err == nil {
		t.Error("a value of a call that was ended")
	}
}

// A program that was loaded after Bind makes the values errors, with everything that package
// plus checks: nothing here goes around it.
func TestStale(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(p *cpu)
		stale  []typed.Readable
	}{
		"another name": {func(p *cpu) { p.Types[p.Blocks[index(p, "Pump")].Kind][0].Name = "Off" }, []typed.Readable{plant.PumpOn}},
		"another type of the data block": {func(p *cpu) {
			b := p.Blocks[index(p, "Pump")]
			p.Types[0x92FF0000] = nil
			b.Kind = 0x92FF0000
		}, []typed.Readable{plant.PumpOn, plant.PumpJoint}},
		"no data block": {func(p *cpu) { p.Blocks = slices.Delete(p.Blocks, index(p, "Pump"), index(p, "Pump")+1) }, []typed.Readable{plant.PumpOn, plant.PumpJoint}},
	} {
		p := newCPU(t, source(t))
		s, program := p.Browsed(t)
		b := bind(t, program, plant.PumpOn, plant.PumpJoint, plant.MotorSpeed)
		p.Change(func() { tt.change(p) })
		v, err := b.Read(t.Context(), s)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, n := range []typed.Readable{plant.PumpOn, plant.PumpJoint, plant.MotorSpeed} {
			if _, err := from(v, n); errors.Is(err, plus.ErrStale) != slices.Contains(tt.stale, n) {
				t.Errorf("%s: %s: %v", name, n.Name(), err)
			}
		}
	}
}

func index(p *cpu, name string) int {
	return slices.IndexFunc(p.Blocks, func(b *cputest.Block) bool { return b.Name == name })
}

func TestPoll(t *testing.T) {
	p := newCPU(t, source(t))
	s, program := p.Browsed(t)
	b := bind(t, program, plant.PumpJoint, plant.MotorSpeed)
	stop := errors.New("enough")
	rounds := 0
	err := b.Poll(t.Context(), s, plus.PollConfig{Interval: time.Millisecond}, func(r typed.Round) error {
		joint, err := plant.PumpJoint.From(r.Values)
		if err != nil || r.Began.IsZero() || r.Missed < 0 || joint.LastError != p.Want["Pump.Joint.Last error"] && rounds == 0 {
			t.Errorf("%+v, %+v, %v", r, joint, err)
		}
		if rounds == 1 && joint.LastError != 77 {
			t.Errorf("the next value is %d", joint.LastError)
		}
		p.Change(func() { p.Values[p.Address["Pump.Joint.Last error"]] = "0007 004d" })
		if rounds++; rounds == 2 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || rounds != 2 {
		t.Error(rounds, err)
	}
	if err := b.Poll(t.Context(), s, plus.PollConfig{Interval: time.Second}, nil); err == nil {
		t.Error("polled for nobody")
	}
	if err := b.Poll(t.Context(), s, plus.PollConfig{}, func(typed.Round) error { return stop }); err == nil || errors.Is(err, stop) {
		t.Error(err)
	}
}

func TestSubscribe(t *testing.T) {
	p := newCPU(t, source(t))
	s, program := p.Browsed(t)
	speed := typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *float32 { return &a[1].Speed })
	b := bind(t, program, plant.MotorSpeed, speed, plant.MotorName)
	u, err := b.Subscribe(t.Context(), s, plus.SubscribeConfig{Cycle: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	all, err := u.Next(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []typed.Readable{plant.MotorSpeed, speed, plant.MotorName} {
		if got, err := from(all.Values, n); err != nil || got != p.Want[n.Name()] {
			t.Errorf("%s: %v, %v", n.Name(), got, err)
		}
	}
	if all.Received.IsZero() || u.LastReceived().Before(all.Received) || all.Missed != 0 || all.Dropped != 0 || !all.CPUTime.IsZero() {
		t.Errorf("%+v, %s", all, u.LastReceived())
	}

	// The next one has what changed, and the others are absent.
	p.Notify(2, "92 00000002 000e 41280000")
	next, err := u.Next(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := speed.From(next.Values); err != nil || got != 10.5 {
		t.Error(got, err)
	}
	if got, err := plant.MotorSpeed.From(next.Values); !errors.Is(err, typed.ErrAbsent) {
		t.Error(got, err)
	}
	if r, ok := next.Values.Result(plant.MotorName); ok {
		t.Errorf("%+v", r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := u.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if err := u.Close(); err != nil {
		t.Error(err)
	}
	if p.Created != 1 || p.Deleted != 1 {
		t.Errorf("%d subscriptions, and %d deleted", p.Created, p.Deleted)
	}

	// What has more than one address has no subscription.
	for _, n := range []typed.Readable{plant.PumpJoint, plant.MotorStarted, plant.MotorGrid} {
		if u, err := bind(t, program, n).Subscribe(t.Context(), s, plus.SubscribeConfig{Cycle: time.Second}); u != nil || !errors.Is(err, plus.ErrUnsupported) {
			t.Errorf("%s: %v", n.Name(), err)
		}
	}
}

// Several goroutines may use one Bound. The race detector watches.
func TestTogether(t *testing.T) {
	p := newCPU(t, source(t))
	s, program := p.Browsed(t)
	b := bind(t, program, plant.MotorAxis, plant.MotorSpeed)
	done := make(chan error)
	for range 4 {
		go func() {
			v, err := b.Read(t.Context(), s)
			if err == nil {
				_, err = plant.MotorAxis.From(v)
			}
			done <- err
		}()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}
