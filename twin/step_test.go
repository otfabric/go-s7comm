// SPDX-License-Identifier: MIT

package twin_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
)

// everything has one value of each type that a step can set.
var everything = db("D", `
	b0 : Bool; b1 : Bool; b2 : Bool; b3 : Bool; b4 : Bool; b5 : Bool; b6 : Bool; b7 : Bool;
	by : Byte; w : Word; dw : DWord; lw : LWord; si : SInt; i : Int; di : DInt; li : LInt; us : USInt; ui : UInt; ud : UDInt; ul : ULInt;
	r : Real; lr : LReal; c : Char; wc : WChar; s : String[4]; ws : WString[4];
	s5 : S5Time; t : Time; lt : LTime; tod : Time_Of_Day; ltod : LTime_Of_Day; d : Date; dt : Date_And_Time; ldt : LDT; dtl : DTL;
	hw : HW_IO; a : Array[1..2] of Struct x : Int; END_STRUCT; tm : IEC_COUNTER;`)

// events collects what happens in a twin.
type events struct {
	mu  sync.Mutex
	all []twin.Event // Flush, and then nothing adds one
}

func (e *events) add(v twin.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.all = append(e.all, v)
}

func (e *events) String() string {
	var b strings.Builder
	for _, v := range e.all {
		fmt.Fprintf(&b, "%d %s %s %s%s: %s; %v\n", v.Number, v.Time, v.Kind, v.Task, v.Fault, v.Text, v.Err)
	}
	return b.String()
}

// moved is a twin in simulated time, with DB1 to DBn of names.
func moved(t testing.TB, src string, o twin.Options, names ...string) (*twin.Twin, *events) {
	t.Helper()
	got := &events{}
	o.Simulated = true
	if o.Events == nil {
		o.Events = got.add
	}
	return must(t, read(t, src), numbered(project.FamilyS71500, names...), o), got
}

func advance(t testing.TB, tw *twin.Twin, d time.Duration) {
	t.Helper()
	if err := tw.Advance(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}

// once runs a function as the only step of a task, and returns why it failed.
func once(t testing.TB, tw *twin.Twin, fn func(*twin.Step) error) error {
	t.Helper()
	k, err := tw.Every(fmt.Sprintf("once at %s, %d", tw.Now(), time.Now().UnixNano()), 1000*time.Hour, fn)
	if err != nil {
		t.Fatal(err)
	}
	err = tw.Advance(t.Context(), 0)
	if s := k.Stats(); s.Steps != 1 || (s.Err == nil) != (err == nil) || s.Running == (err != nil) {
		t.Errorf("%+v, %v", s, err)
	}
	k.Stop()
	return err
}

// both sets a value in one step and gets it in the next.
func both[T comparable](t *testing.T, tw *twin.Twin, name string, v T) {
	t.Helper()
	if err := once(t, tw, func(s *twin.Step) error {
		twin.Set(s, name, v)
		if twin.Get[T](s, name) == v {
			return errors.New("it is set before the step has ended")
		}
		return nil
	}); err != nil {
		t.Errorf("%s: %v", name, err)
	}
	if err := once(t, tw, func(s *twin.Step) error {
		if got := twin.Get[T](s, name); got != v {
			return fmt.Errorf("%v, want %v", got, v)
		}
		return nil
	}); err != nil {
		t.Errorf("%s: %v", name, err)
	}
}

func TestEveryType(t *testing.T) {
	at := time.Date(2026, 12, 31, 8, 30, 1, 500e6, time.UTC)
	day := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	tw, _ := moved(t, everything, twin.Options{CodePage: latin1, ZeroUnknown: true}, "D")
	both(t, tw, "D.b0", true)
	both(t, tw, "d.B7", true)
	both(t, tw, "D.by", byte(0xA1))
	both(t, tw, "D.w", uint16(0xA1B2))
	both(t, tw, "D.dw", uint32(0xA1B2C3D4))
	both(t, tw, "D.lw", uint64(math.MaxUint64))
	both(t, tw, "D.si", int8(-128))
	both(t, tw, "D.i", int16(-2))
	both(t, tw, "D.di", int32(math.MinInt32))
	both(t, tw, "D.li", int64(math.MinInt64))
	both(t, tw, "D.us", uint8(255))
	both(t, tw, "D.ui", uint16(1))
	both(t, tw, "D.ud", uint32(1))
	both(t, tw, "D.ul", uint64(1))
	both(t, tw, "D.r", float32(-2.5))
	both(t, tw, "D.lr", math.Pi)
	both(t, tw, "D.c", byte(0xE4))
	both(t, tw, "D.wc", '\u20AC')
	both(t, tw, "D.s", "ab\u00E4d")
	both(t, tw, "D.ws", "a\u20ACcd")
	both(t, tw, "D.s5", 1230*time.Millisecond)
	both(t, tw, "D.t", -time.Millisecond)
	both(t, tw, "D.lt", time.Duration(-1))
	both(t, tw, "D.tod", 24*time.Hour-time.Millisecond)
	both(t, tw, "D.ltod", 24*time.Hour-1)
	both(t, tw, "D.d", day)
	both(t, tw, "D.dt", at)
	both(t, tw, "D.ldt", at.Add(1))
	both(t, tw, "D.dtl", at.Add(1))
	both(t, tw, "D.hw", uint16(260))
	both(t, tw, "D.a[2].x", int16(7))
	if got := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(got, []byte{0x81, 0xA1}) {
		t.Errorf("the first bytes are % x", got)
	}

	// Tags, with an address on a bit, a byte, a word and a double word.
	tw = must(t, tags(t, [3]string{"bit", "Bool", "%I1.3"}, [3]string{"in", "Int", "%IW2"}, [3]string{"out", "Real", "%QD4"}, [3]string{"a.b", "Byte", "%MB3"}, [3]string{"on", "Bool", "%M0.7"},
		[3]string{"tm", "Timer", "%T2"}, [3]string{"cn", "Counter", "%C1"}), nil, twin.Options{Simulated: true})
	both(t, tw, "bit", true)
	both(t, tw, "in", int16(0x0102))
	both(t, tw, "OUT", float32(25.5))
	both(t, tw, `"a.b"`, byte(9))
	both(t, tw, `"on"`, true)
	both(t, tw, "tm", 20*time.Second)
	both(t, tw, "cn", uint16(907))
	for area, want := range map[server.Area][]byte{
		server.AreaInputs: {0, 8, 1, 2}, server.AreaOutputs: {0, 0, 0, 0, 0x41, 0xCC, 0, 0}, server.AreaMerkers: {0x80, 0, 0, 9},
		server.AreaTimers: {0, 0, 0, 0, 0x12, 0}, server.AreaCounters: {0, 0, 0x09, 0x07},
	} {
		if got := memory(t, tw, area, 0, len(want)); !bytes.Equal(got, want) {
			t.Errorf("%s has % x, want % x", area, got, want)
		}
	}
}

// What does not fit fails the step, also when its function does not look, and nothing else
// of the step is applied.
func TestValuesThatDoNotFit(t *testing.T) {
	src := everything + "DATA_BLOCK O { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK\n" +
		db("M", "a : Int; LayoutMarker : Array[0..4] of DWord;") + db("N", "LayoutMarker : Array[0..4] of DWord; a : Int;") + db("L", "LayoutMarker : Array[0..4] of DWord;")
	tw, got := moved(t, src, twin.Options{ZeroUnknown: true}, "D", "M", "N", "L")
	before := memory(t, tw, server.AreaDB, 1, 100)
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for name, set := range map[string]func(*twin.Step){
		"another type":           func(s *twin.Step) { twin.Set(s, "D.i", 1) },
		"another type to get":    func(s *twin.Step) { twin.Get[int32](s, "D.i") },
		"any":                    func(s *twin.Step) { twin.Set[any](s, "D.i", nil) },
		"NaN":                    func(s *twin.Step) { twin.Set(s, "D.r", float32(math.NaN())) },
		"infinity":               func(s *twin.Step) { twin.Set(s, "D.lr", math.Inf(1)) },
		"a long text":            func(s *twin.Step) { twin.Set(s, "D.s", "abcde") },
		"a long wide text":       func(s *twin.Step) { twin.Set(s, "D.ws", "abcde") },
		"no code page":           func(s *twin.Step) { twin.Set(s, "D.s", "\u0080") },
		"no wide character":      func(s *twin.Step) { twin.Set(s, "D.wc", '\U0001F600') },
		"half a millisecond":     func(s *twin.Step) { twin.Set(s, "D.t", 500*time.Microsecond) },
		"a long time":            func(s *twin.Step) { twin.Set(s, "D.t", 25*24*time.Hour) },
		"a S5Time to be rounded": func(s *twin.Step) { twin.Set(s, "D.s5", 10010*time.Millisecond) },
		"a day too long":         func(s *twin.Step) { twin.Set(s, "D.tod", 24*time.Hour) },
		"a date with a clock":    func(s *twin.Step) { twin.Set(s, "D.d", noon) },
		"a date before":          func(s *twin.Step) { twin.Set(s, "D.d", noon.AddDate(-100, 0, 0)) },
		"no such block":          func(s *twin.Step) { twin.Set(s, "X.i", int16(1)) },
		"no such member":         func(s *twin.Step) { twin.Set(s, "D.x", int16(1)) },
		"no such member to get":  func(s *twin.Step) { twin.Get[int16](s, "D.x") },
		"no such tag":            func(s *twin.Step) { twin.Set(s, "x", int16(1)) },
		"no such quoted tag":     func(s *twin.Step) { twin.Set(s, `"D.i"`, int16(1)) },
		"a structure":            func(s *twin.Step) { twin.Set(s, "D.a[1]", int16(1)) },
		"an array":               func(s *twin.Step) { twin.Set(s, "D.a", int16(1)) },
		"a type of the system":   func(s *twin.Step) { twin.Set(s, "D.tm", int16(1)) },
		"optimized access":       func(s *twin.Step) { twin.Set(s, "O.a", int16(1)) },
		"the marker":             func(s *twin.Step) { twin.Set(s, "M.LayoutMarker[0]", uint32(1)) },
	} {
		returned := errors.New("of the function")
		for _, ret := range []error{nil, returned} {
			err := once(t, tw, func(s *twin.Step) error {
				twin.Set(s, "D.b0", true)
				set(s)
				twin.Set(s, "D.b1", true)
				return ret
			})
			if !errors.Is(err, twin.ErrValue) || errors.Is(err, returned) != (ret != nil) {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	if after := memory(t, tw, server.AreaDB, 1, 100); !bytes.Equal(after, before) {
		t.Errorf("something was set:\n% x\n% x", before, after)
	}
	// The first mistake is the one that is told.
	if err := once(t, tw, func(s *twin.Step) error { twin.Set(s, "D.first", 1); twin.Set(s, "D.second", 1); return nil }); err == nil || !strings.Contains(err.Error(), "first") || strings.Contains(err.Error(), "second") {
		t.Error(err)
	}
	if err := tw.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	// A member with that name in another place is no marker, and a marker can be read.
	both(t, tw, "N.LayoutMarker[4]", uint32(1))
	both(t, tw, "L.LayoutMarker[4]", uint32(1))
	if err := once(t, tw, func(s *twin.Step) error { twin.Get[uint32](s, "M.LayoutMarker[4]"); return nil }); err != nil {
		t.Error(err)
	}
	if err := tw.Flush(t.Context()); err != nil || len(got.all) != 2*25+1 {
		t.Errorf("%d events, %v", len(got.all), err)
	}

	// Bytes of a client that are no value of the type.
	if err := errors.Join(tw.Server().Write(server.AreaDB, 1, 0, bytes.Repeat([]byte{0xFF}, 100))); err != nil {
		t.Fatal(err)
	}
	for _, get := range []func(*twin.Step){
		func(s *twin.Step) { twin.Get[string](s, "D.s") }, func(s *twin.Step) { twin.Get[time.Duration](s, "D.s5") },
	} {
		if err := once(t, tw, func(s *twin.Step) error { get(s); return nil }); !errors.Is(err, twin.ErrValue) {
			t.Errorf("no value: %v", err)
		}
	}
	if err := tw.Server().Write(server.AreaDB, 1, int(offsetOf(t, everything, "s")), []byte{4, 1, 0x80}); err != nil {
		t.Fatal(err)
	}
	if err := once(t, tw, func(s *twin.Step) error { twin.Get[string](s, "D.s"); return nil }); !errors.Is(err, twin.ErrValue) || !strings.Contains(err.Error(), "16#80") {
		t.Errorf("a byte without a code page: %v", err)
	}

	// A tag that is not one value, or is not there.
	tw = must(t, tags(t, [3]string{"far", "Int", "%IW20"}, [3]string{"none", "Int", ""}, [3]string{"arr", "Array[0..1] of Int", "%M0.0"}, [3]string{"p", "Int", "%IW0:P"}),
		nil, twin.Options{Simulated: true, Areas: twin.AreaSizes{Inputs: 4, Markers: 8}})
	for _, name := range []string{"far", "none", "arr", "p"} {
		if err := once(t, tw, func(s *twin.Step) error { twin.Set(s, name, int16(1)); return nil }); !errors.Is(err, twin.ErrValue) {
			t.Errorf("tag %s: %v", name, err)
		}
	}
}

func offsetOf(t *testing.T, src, path string) project.Offset {
	t.Helper()
	l, err := read(t, src).Layout("D", numbered(project.FamilyS71500, "D"))
	if err != nil {
		t.Fatal(err)
	}
	for v := range l.Variables() {
		if v.Path == path {
			return v.Offset / 8
		}
	}
	t.Fatal(path)
	return 0
}

// The program of the controller can set what clients cannot write.
func TestStepSetsReadOnly(t *testing.T) {
	src := "DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } READ_ONLY STRUCT a : Int; END_STRUCT; END_DATA_BLOCK\n"
	tw, _ := moved(t, src, twin.Options{}, "D")
	both(t, tw, "D.a", int16(5))
	if err := dial(t, tw).WriteDB(t.Context(), 1, 0, []byte{0, 6}); err == nil {
		t.Error("a client wrote")
	}
	both(t, tw, "D.a", int16(7))
}

// What a client writes during a step stays where the step sets nothing, down to the bit, and
// what the step sets goes over it.
func TestClientWritesDuringAStep(t *testing.T) {
	tw, _ := moved(t, db("D", "b0 : Bool; b1 : Bool; b2 : Bool; x : Byte; y : Byte;"), twin.Options{}, "D")
	c := dial(t, tw)
	if err := once(t, tw, func(s *twin.Step) error {
		twin.Set(s, "D.b1", true)
		twin.Set(s, "D.x", byte(1))
		return c.WriteDB(context.Background(), 1, 0, []byte{0b101, 7, 8})
	}); err != nil {
		t.Fatal(err)
	}
	if got := memory(t, tw, server.AreaDB, 1, 3); !bytes.Equal(got, []byte{0b111, 1, 8}) {
		t.Errorf("% x", got)
	}
}

// A step that ends in another way than by returning nil applies nothing and stops its task.
// The others go on, and the program can start it again.
func TestStepsThatFail(t *testing.T) {
	broken := errors.New("broken")
	for name, tc := range map[string]struct {
		end  func()
		err  error
		want error
		text string
	}{
		"an error":       {func() {}, broken, broken, "broken"},
		"a panic":        {func() { panic("at the disco") }, nil, twin.ErrPanic, "at the disco"},
		"a nil panic":    {func() { panic(nil) }, nil, twin.ErrPanic, "nil"},
		"a long panic":   {func() { panic(strings.Repeat("x", 1<<20)) }, nil, twin.ErrPanic, "xxx"},
		"Goexit":         {runtime.Goexit, nil, twin.ErrPanic, "goroutine"},
		"a runtime trap": {func() { _ = []int{}[len(fmt.Sprint(1))] }, nil, twin.ErrPanic, "index out of range"},
	} {
		t.Run(name, func(t *testing.T) {
			tw, got := moved(t, db("D", "a : Int; b : Int;"), twin.Options{}, "D")
			fail := true
			k, err := tw.Every("fails", 10*time.Millisecond, func(s *twin.Step) error {
				twin.Set(s, "D.a", int16(s.Count()+1))
				if fail && s.Count() == 2 {
					tc.end()
					return tc.err
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Every("other", 10*time.Millisecond, func(s *twin.Step) error {
				twin.Set(s, "D.b", twin.Get[int16](s, "D.b")+1)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			err = tw.Advance(t.Context(), 50*time.Millisecond)
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.text) || !strings.Contains(err.Error(), `task "fails" at 20ms`) || len(err.Error()) > 1200 {
				t.Errorf("%.2000v", err)
			}
			if s := k.Stats(); s.Steps != 3 || s.Running || !errors.Is(s.Err, tc.want) || s.Missed != 0 {
				t.Errorf("%+v", s)
			}
			if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, []byte{0, 2, 0, 6}) {
				t.Errorf("% x", b)
			}
			fail = false
			if err := errors.Join(k.Start(), k.Start()); err != nil {
				t.Fatal(err)
			}
			advance(t, tw, 9*time.Millisecond) // its next time is 50 ms, which is now
			if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, []byte{0, 4, 0, 6}) || !k.Stats().Running {
				t.Errorf("% x, %+v", b, k.Stats())
			}
			if err := tw.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(got.all) != 1 || got.all[0].Number != 1 || got.all[0].Time != 20*time.Millisecond || got.all[0].Kind != twin.TaskFailed || got.all[0].Task != "fails" || !errors.Is(got.all[0].Err, tc.want) {
				t.Errorf("%.2000s", got)
			}
			if tw.AbandonedCallbacks() != 0 {
				t.Error("something is left")
			}
		})
	}
}

// What is due at one moment: the signals, then the tasks as they were added, also one that
// was added in this moment, each with what the one before it left. A period begins when
// the task is added.
func TestOrderOfOneMoment(t *testing.T) {
	s, err := twin.ParseScenario([]byte(`{"version": 1, "cycle": "20ms", "signals": [{"symbol": "D.a", "form": "counter", "from": 10, "to": 90, "step": 10, "every": "20ms"}]}`), twin.ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{Scenario: s}, "D")
	var got []string
	task := func(name string, period time.Duration, then func(*twin.Step)) {
		if _, err := tw.Every(name, period, func(s *twin.Step) error {
			got = append(got, fmt.Sprintf("%s %s %d", s.Time(), name, twin.Get[int16](s, "D.a")))
			twin.Set(s, "D.a", twin.Get[int16](s, "D.a")+1)
			if then != nil {
				then(s)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
	task("slow", 20*time.Millisecond, func(s *twin.Step) {
		if s.Count() == 1 {
			task("late", 20*time.Millisecond, nil)
		}
	})
	task("fast", 10*time.Millisecond, nil)
	advance(t, tw, 0)
	advance(t, tw, 0)
	advance(t, tw, 40*time.Millisecond)
	want := []string{"0s slow 10", "0s fast 11", "10ms fast 12", "20ms slow 20", "20ms fast 21", "20ms late 22", "30ms fast 23", "40ms slow 30", "40ms fast 31", "40ms late 32"}
	if !slices.Equal(got, want) {
		t.Errorf("%q\nwant\n%q", got, want)
	}
	if tw.Now() != 40*time.Millisecond {
		t.Error(tw.Now())
	}
}

// Stop ends a step, also from inside, and nothing of it is applied. The next step of all
// waits until the function has returned.
func TestStop(t *testing.T) {
	tw, got := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	inside := false
	var k *twin.Task
	k, err := tw.Every("stops", time.Second, func(s *twin.Step) error {
		inside = true
		defer func() { inside = false }()
		twin.Set(s, "D.a", int16(1))
		k.Stop()
		if s.Context().Err() == nil {
			t.Error("the context has not ended")
		}
		if err := k.Start(); !errors.Is(err, twin.ErrStillRunning) || !strings.Contains(err.Error(), `"stops"`) {
			t.Error(err)
		}
		if tw.AbandonedCallbacks() != 1 {
			t.Error("the step is not counted")
		}
		twin.Set(s, "D.no", int16(1))
		return errors.New("nobody hears it")
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Every("other", time.Second, func(*twin.Step) error {
		if inside {
			t.Error("two steps at once")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	advance(t, tw, 2*time.Second)
	if s := k.Stats(); s.Steps != 1 || s.Running || s.Err != nil {
		t.Errorf("%+v", s)
	}
	if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 0}) {
		t.Errorf("% x", b)
	}
	if err := tw.Flush(t.Context()); err != nil || len(got.all) != 0 {
		t.Errorf("%s, %v", got, err)
	}
	// 1 s and 2 s are over, and were no time of a task that did not run.
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	advance(t, tw, 0)
	if s := k.Stats(); s.Steps != 2 || s.Missed != 0 {
		t.Errorf("%+v", s)
	}
	k.Stop() // it does not run
	advance(t, tw, 500*time.Millisecond)
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	advance(t, tw, 499*time.Millisecond)
	if s := k.Stats(); s.Steps != 2 {
		t.Errorf("%+v", s)
	}
	advance(t, tw, time.Millisecond)
	if s := k.Stats(); s.Steps != 3 {
		t.Errorf("%+v", s)
	}
}

func TestTaskErrors(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{Limits: twin.Limits{Tasks: 2}}, "D")
	nothing := func(*twin.Step) error { return nil }
	for _, tc := range []struct {
		name   string
		period time.Duration
		fn     func(*twin.Step) error
		want   error
	}{
		{"", time.Second, nothing, twin.ErrTask}, {"a", time.Second, nil, twin.ErrTask}, {"a", twin.MinPeriod - 1, nothing, twin.ErrTask}, {"a", math.MaxInt64, nothing, twin.ErrTask},
		{"a", 100*365*24*time.Hour + 1, nothing, twin.ErrTask}, {"a", twin.MinPeriod, nothing, nil}, {"a", time.Second, nothing, twin.ErrTask},
		{"b", 100 * 365 * 24 * time.Hour, nothing, nil}, {"c", time.Second, nothing, twin.ErrLimit},
	} {
		if k, err := tw.Every(tc.name, tc.period, tc.fn); !errors.Is(err, tc.want) || (k == nil) != (err != nil) {
			t.Errorf("%q %s: %v", tc.name, tc.period, err)
		}
	}
	if err := tw.Advance(t.Context(), -1); !errors.Is(err, twin.ErrOptions) {
		t.Error(err)
	}
	clock := must(t, read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{})
	if err := clock.Advance(t.Context(), 0); !errors.Is(err, twin.ErrOptions) {
		t.Error(err)
	}
	shut(t, tw)
	if _, err := tw.Every("d", time.Second, nothing); !errors.Is(err, twin.ErrClosed) {
		t.Error(err)
	}
	if err := tw.Advance(t.Context(), 0); !errors.Is(err, twin.ErrClosed) {
		t.Error(err)
	}
	if _, err := twin.New(read(t, db("D", "a : Int;")), nil, twin.Options{Budget: -1}); !errors.Is(err, twin.ErrOptions) {
		t.Error(err)
	}
}

// One step at the limits of what it sets, and one over.
func TestStepLimits(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int; b : Bool; s : String[10];"), twin.Options{Limits: twin.Limits{Values: 3, Bytes: 14}}, "D")
	set := func(ints, texts int) error {
		return once(t, tw, func(s *twin.Step) error {
			for i := range ints {
				twin.Set(s, "D.a", int16(i))
			}
			for range texts {
				twin.Set(s, "D.s", "x")
			}
			return nil
		})
	}
	for _, tc := range []struct {
		ints, texts int
		want        error
		text        string
	}{{3, 0, nil, ""}, {4, 0, twin.ErrLimit, "Values"}, {1, 1, nil, ""}, {2, 1, twin.ErrLimit, "Bytes"}} {
		if err := set(tc.ints, tc.texts); !errors.Is(err, tc.want) || err != nil && !strings.Contains(err.Error(), tc.text) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

// A step gives up in real time when it is over its budget. The others go on, its task
// cannot start again before the function has returned, and nothing of it is applied then.
func TestBudgetOfAStep(t *testing.T) {
	p, m := read(t, db("D", "a : Int; b : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw, err := twin.New(p, m, twin.Options{Budget: time.Second, Events: got.add})
		if err != nil {
			t.Fatal(err)
		}
		release, ended := make(chan struct{}), time.Duration(0)
		hangs, err := tw.Every("hangs", 100*time.Millisecond, func(s *twin.Step) error {
			twin.Set(s, "D.a", int16(1))
			if s.Count() > 0 {
				return nil
			}
			<-s.Context().Done()
			ended = tw.Now()
			<-release
			twin.Set(s, "D.a", int16(2))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		other, err := tw.Every("other", 100*time.Millisecond, func(s *twin.Step) error {
			twin.Set(s, "D.b", int16(s.Time()/time.Millisecond))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(1550 * time.Millisecond)
		synctest.Wait()
		if s := hangs.Stats(); s.Running || !errors.Is(s.Err, twin.ErrBudget) || ended != time.Second {
			t.Errorf("%+v, its context ended at %s", s, ended)
		}
		// It could not run from 0 to 1 s, and has one step for the ten that are over.
		if s := other.Stats(); s.Steps != 6 || s.Missed != 10 || !s.Running {
			t.Errorf("%+v", s)
		}
		if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, []byte{0, 0, 0x05, 0xDC}) {
			t.Errorf("% x", b)
		}
		if err := hangs.Start(); !errors.Is(err, twin.ErrStillRunning) || tw.AbandonedCallbacks() != 1 {
			t.Errorf("%v, %d", err, tw.AbandonedCallbacks())
		}
		close(release)
		synctest.Wait()
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 0}) || tw.AbandonedCallbacks() != 0 {
			t.Errorf("% x, %d", b, tw.AbandonedCallbacks())
		}
		if err := hangs.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 1}) {
			t.Errorf("% x", b)
		}
		if err := tw.Close(t.Context()); err != nil {
			t.Error(err)
		}
		if len(got.all) != 2 || got.all[0].Kind != twin.TaskFailed || got.all[0].Time != time.Second || got.all[1].Kind != twin.StepsMissed || got.all[1].Task != "other" || got.all[1].Number != 2 {
			t.Errorf("%s", got)
		}
	})
}

// A task that is stopped and does not return is gone on without, too, and is no failure.
func TestBudgetOfAStoppedStep(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw, err := twin.New(p, m, twin.Options{Budget: time.Second, Events: got.add})
		if err != nil {
			t.Fatal(err)
		}
		release := make(chan struct{})
		k, err := tw.Every("hangs", time.Hour, func(*twin.Step) error { <-release; return nil })
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		k.Stop()
		n := 0
		if _, err := tw.Every("other", time.Hour, func(*twin.Step) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second + 1)
		synctest.Wait()
		if n != 1 || k.Stats().Err != nil {
			t.Errorf("%d steps, %+v", n, k.Stats())
		}
		close(release)
		if err := tw.Close(t.Context()); err != nil || len(got.all) != 0 {
			t.Errorf("%v, %s", err, got)
		}
	})
}

// In real time a late task has one step for all periods that passed, with the time of the
// last one, and an event the first time. No step comes early.
func TestLateSteps(t *testing.T) {
	s, err := twin.ParseScenario([]byte(`{"version": 1, "cycle": "10ms", "signals": [{"symbol": "D.a", "form": "counter", "from": 0, "to": 999, "step": 1, "every": "10ms"}]}`), twin.ScenarioLimits{})
	if err != nil {
		t.Fatal(err)
	}
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw, err := twin.New(p, m, twin.Options{Scenario: s, Events: got.add})
		if err != nil {
			t.Fatal(err)
		}
		var steps []string
		k, err := tw.Every("slow", 10*time.Millisecond, func(s *twin.Step) error {
			steps = append(steps, fmt.Sprintf("%s at %s: %d", s.Time(), tw.Now(), twin.Get[int16](s, "D.a")))
			if s.Count() == 1 || s.Count() == 3 {
				time.Sleep(35 * time.Millisecond)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(105 * time.Millisecond)
		synctest.Wait()
		if err := tw.Close(t.Context()); err != nil {
			t.Error(err)
		}
		want := []string{"0s at 0s: 0", "10ms at 10ms: 1", "40ms at 45ms: 4", "50ms at 50ms: 5", "80ms at 85ms: 8", "90ms at 90ms: 9", "100ms at 100ms: 10"}
		if !slices.Equal(steps, want) {
			t.Errorf("%q", steps)
		}
		if s := k.Stats(); s.Steps != 7 || s.Missed != 4 || s.Running {
			t.Errorf("%+v", s)
		}
		if len(got.all) != 2 || got.all[0].Task != "scenario" || got.all[1].Task != "slow" || got.all[0].Time != 45*time.Millisecond || got.all[0].Kind != twin.StepsMissed || got.all[1].Kind != twin.StepsMissed {
			t.Errorf("%s", got)
		}
	})
}

// Options.CodePage goes both ways. What it does not have is refused, a byte that it gives to
// two characters is read as the first one, and ASCII is always ASCII.
func TestCodePage(t *testing.T) {
	page := map[rune]byte{'\u20AC': 0x80, '\u20AD': 0x80, '\u00E9': 'e', '\uFFFF': 0xFF, 'a': 'b'}
	tw, _ := moved(t, db("D", "s : String[4];"), twin.Options{CodePage: func(c rune) (byte, bool) { b, ok := page[c]; return b, ok }}, "D")
	both(t, tw, "D.s", "a\u20AC\uFFFFe")
	for text, want := range map[string]string{"\u20AD": "\u20AC", "\u00E9": "e"} {
		if err := once(t, tw, func(s *twin.Step) error { twin.Set(s, "D.s", text); return nil }); err != nil {
			t.Error(err)
		}
		if err := once(t, tw, func(s *twin.Step) error {
			if got := twin.Get[string](s, "D.s"); got != want {
				t.Errorf("%q, want %q", got, want)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
	if err := once(t, tw, func(s *twin.Step) error { twin.Set(s, "D.s", "\u00E4"); return nil }); !errors.Is(err, twin.ErrValue) {
		t.Error(err)
	}
}

// In real time a task that is added or started while nothing is due begins at once. The
// usual budget is ten seconds.
func TestRealTimeWakes(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	synctest.Test(t, func(t *testing.T) {
		tw, err := twin.New(p, m, twin.Options{})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		k, err := tw.Every("a", time.Minute, func(*twin.Step) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := k.Stats(); s.Steps != 1 || s.Missed != 0 {
			t.Errorf("%+v", s)
		}
		k.Stop()
		time.Sleep(time.Hour)
		if err := k.Start(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := k.Stats(); s.Steps != 2 || s.Missed != 0 {
			t.Errorf("%+v", s)
		}
		k.Stop()
		start, ended := time.Now(), time.Duration(0)
		if _, err := tw.Every("b", time.Hour, func(s *twin.Step) error { <-s.Context().Done(); ended = time.Since(start); return nil }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if ended != 10*time.Second {
			t.Errorf("given up after %s", ended)
		}
		if err := tw.Close(t.Context()); err != nil {
			t.Error(err)
		}
	})
}
