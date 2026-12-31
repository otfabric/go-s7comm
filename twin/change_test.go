// SPDX-License-Identifier: MIT

package twin_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
)

func every(t testing.TB, tw *twin.Twin, name string, period time.Duration, fn func(*twin.Step) error) *twin.Task {
	t.Helper()
	k, err := tw.Every(name, period, fn)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func restart(t testing.TB, tw *twin.Twin) {
	t.Helper()
	if err := tw.SimulateRestart(); err != nil {
		t.Fatal(err)
	}
}

const memberXML = `<?xml version="1.0" encoding="utf-8"?><Document><Engineering version="V18" /><SW.Blocks.GlobalDB ID="0"><AttributeList>` +
	`<Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static">%s</Section></Sections></Interface>` +
	`<MemoryLayout>Standard</MemoryLayout><Name>D</Name><Number>1</Number><ProgrammingLanguage>DB</ProgrammingLanguage></AttributeList></SW.Blocks.GlobalDB></Document>`

// A restart keeps the values that the project declares as retentive, bit by bit, and gives all
// others their start values. What the export does not say is not retentive, and in the report.
func TestRestartKeepsRetentiveValues(t *testing.T) {
	const why = "taken as not retentive: "
	block := func(keyword, members string) string {
		return "DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } " + keyword + " " + members + " END_DATA_BLOCK"
	}
	for name, tt := range map[string]struct {
		file, text  string
		start, want []byte // want is after every byte became 0xFF, and a restart
		assumed     []twin.Assumed
	}{
		"RETAIN of a block":     {"a.db", block("RETAIN", "STRUCT a : Int := 5; b : Int; END_STRUCT;"), []byte{0, 5, 0, 0}, []byte{255, 255, 255, 255}, nil},
		"NON_RETAIN of a block": {"a.db", block("NON_RETAIN", "VAR RETAIN a : Int := 5; END_VAR VAR b : Int; END_VAR"), []byte{0, 5, 0, 0}, []byte{0, 5, 0, 0}, nil},
		"nothing says it":       {"a.db", block("", "STRUCT a : Int := 5; b : Int; END_STRUCT;"), []byte{0, 5, 0, 0}, []byte{0, 5, 0, 0}, []twin.Assumed{{Name: "D", Why: why + "the source file has neither RETAIN nor NON_RETAIN"}}},
		"VAR RETAIN": {"a.db", block("", "VAR RETAIN a : Bool; b : Bool; END_VAR VAR c : Array[0..1] of Struct x : Int := 1; END_STRUCT; END_VAR VAR RETAIN d : Array[0..1] of Struct x : Byte; y : Bool; END_STRUCT; END_VAR"),
			[]byte{0, 0, 0, 1, 0, 1, 0, 0, 0, 0}, []byte{3, 0, 0, 1, 0, 1, 255, 1, 255, 1}, nil},
		"XML": {"a.xml", fmt.Sprintf(memberXML, `<Member Name="a" Datatype="Int"><StartValue>5</StartValue></Member><Member Name="s" Datatype="Struct" Remanence="Retain"><Member Name="b" Datatype="Int" /></Member><Member Name="c" Datatype="Bool" Remanence="Retain" /><Member Name="d" Datatype="Bool" />`),
			[]byte{0, 5, 0, 0, 0}, []byte{0, 5, 255, 255, 1}, nil},
		"XML without it": {"a.xml", fmt.Sprintf(memberXML, `<Member Name="a" Datatype="Int" />`), []byte{0, 0}, []byte{0, 0}, nil},
		"XML, somewhere else": {"a.xml", fmt.Sprintf(memberXML, `<Member Name="a" Datatype="Int" Remanence="Retain" /><Member Name="s" Datatype="Struct"><Member Name="b" Datatype="Int" Remanence="SetInIDB" /><Member Name="c" Datatype="Int" Remanence="New" /></Member>`),
			[]byte{0, 0, 0, 0, 0, 0}, []byte{255, 255, 0, 0, 0, 0}, []twin.Assumed{{Name: "D", Why: why + `a member has Remanence := "SetInIDB"`}}},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := project.Read(project.Input{Name: tt.file, Data: []byte(tt.text)})
			if err != nil {
				t.Fatal(err)
			}
			tw := must(t, p, numbered(project.FamilyS71500, "D"), twin.Options{Simulated: true})
			if got := tw.Report().Assumed; !slices.Equal(got, tt.assumed) {
				t.Errorf("%q", got)
			}
			if got := memory(t, tw, server.AreaDB, 1, len(tt.start)); !bytes.Equal(got, tt.start) {
				t.Errorf("start % x, want % x", got, tt.start)
			}
			for range 2 {
				if err := tw.Server().Write(server.AreaDB, 1, 0, bytes.Repeat([]byte{255}, len(tt.start))); err != nil {
					t.Fatal(err)
				}
				restart(t, tw)
				if got := memory(t, tw, server.AreaDB, 1, len(tt.want)); !bytes.Equal(got, tt.want) {
					t.Errorf("% x, want % x", got, tt.want)
				}
			}
		})
	}
	// A type that is used by several members and data blocks is asked once.
	p := read(t, "TYPE T STRUCT a : Int; END_STRUCT; END_TYPE\n"+
		"DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } VAR RETAIN a : \"T\"; END_VAR VAR b : \"T\"; END_VAR END_DATA_BLOCK\n"+
		"DATA_BLOCK E { S7_Optimized_Access := 'FALSE' } \"T\" END_DATA_BLOCK\n")
	tw := must(t, p, numbered(project.FamilyS71500, "D", "E"), twin.Options{Simulated: true})
	if got := tw.Report().Assumed; len(got) != 1 || got[0].Name != "E" {
		t.Errorf("%q", got)
	}
	// What a type says counts for the data block that uses it.
	p, err := project.Read(project.Input{Name: "t.xml", Data: []byte(`<?xml version="1.0" encoding="utf-8"?><Document><Engineering version="V18" /><SW.Types.PlcStruct ID="0"><AttributeList>` +
		`<Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="None"><Member Name="a" Datatype="Int" Remanence="SetInIDB" /></Section></Sections></Interface>` +
		`<Name>U</Name></AttributeList></SW.Types.PlcStruct></Document>`)},
		project.Input{Name: "d.xml", Data: fmt.Appendf(nil, memberXML, `<Member Name="s" Datatype="&quot;U&quot;" />`)})
	if err != nil {
		t.Fatal(err)
	}
	tw = must(t, p, numbered(project.FamilyS71500, "D"), twin.Options{Simulated: true})
	if got := tw.Report().Assumed; len(got) != 1 || got[0].Name != "D" || !strings.Contains(got[0].Why, "SetInIDB") {
		t.Errorf("%q", got)
	}
}

// Which markers, timers and counters are retentive is what the option says, from the first on.
func TestRestartKeepsAreas(t *testing.T) {
	p := tags(t, [3]string{"m", "Int", "%MW2"}, [3]string{"q", "Int", "%QW0"}, [3]string{"t", "Timer", "%T1"}, [3]string{"c", "Counter", "%C1"})
	areas := map[server.Area]int{server.AreaMerkers: 4, server.AreaOutputs: 2, server.AreaTimers: 4, server.AreaCounters: 4}
	for _, tt := range []struct {
		r       twin.Retentive
		m, t, c []byte
	}{
		{twin.Retentive{}, []byte{0, 0, 0, 0}, []byte{0, 0, 0, 0}, []byte{0, 0, 0, 0}},
		{twin.Retentive{Markers: 3, Timers: 1, Counters: 2}, []byte{255, 255, 255, 0}, []byte{255, 255, 0, 0}, []byte{255, 255, 255, 255}},
		{twin.Retentive{Markers: 1 << 30, Timers: int(^uint(0) >> 1), Counters: 3}, []byte{255, 255, 255, 255}, []byte{255, 255, 255, 255}, []byte{255, 255, 255, 255}},
	} {
		tw := must(t, p, nil, twin.Options{Simulated: true, Retentive: tt.r})
		for a, size := range areas {
			if err := tw.Server().Write(a, 0, 0, bytes.Repeat([]byte{255}, size)); err != nil {
				t.Fatal(err)
			}
		}
		restart(t, tw)
		for a, want := range map[server.Area][]byte{server.AreaMerkers: tt.m, server.AreaTimers: tt.t, server.AreaCounters: tt.c, server.AreaOutputs: {0, 0}} {
			if got := memory(t, tw, a, 0, areas[a]); !bytes.Equal(got, want) {
				t.Errorf("%+v, %s: % x, want % x", tt.r, a, got, want)
			}
		}
	}
	for _, r := range []twin.Retentive{{Markers: -1}, {Timers: -1}, {Counters: -1}} {
		if _, err := twin.New(p, nil, twin.Options{Retentive: r}); !errors.Is(err, twin.ErrOptions) {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

// A restart ends the connections, sets the clock to zero, and begins the signals, the tasks
// that run and those that failed again, but none that the program stopped.
func TestRestart(t *testing.T) {
	tw, got := moved(t, brief("D", "a : Int := 5; n : Int; f : Int; s : Int;"), twin.Options{CPUState: true,
		Scenario: scenario(t, `{"version": 1, "cycle": "1s", "values": {"D.a": 6}, "signals": [{"symbol": "D.n", "form": "counter", "from": 0, "to": 100, "step": 1, "every": "1s"}]}`)}, "D")
	port := serve(t, tw)
	c := connect(t, port)
	every(t, tw, "fails", 2*time.Second, func(s *twin.Step) error {
		twin.Set(s, "D.f", twin.Get[int16](s, "D.f")+1)
		if s.Time() == 2*time.Second {
			return errors.New("it does")
		}
		return nil
	})
	stopped := every(t, tw, "stopped", time.Second, func(s *twin.Step) error {
		twin.Set(s, "D.s", twin.Get[int16](s, "D.s")+1)
		return nil
	})
	wrong := every(t, tw, "wrong", time.Second, func(*twin.Step) error { return errors.New("always") })
	if err := tw.Advance(t.Context(), 3500*time.Millisecond); err == nil {
		t.Error("no error")
	}
	stopped.Stop()
	wrong.Stop() // it had failed, and now the program has stopped it
	if err := errors.Join(tw.Server().Write(server.AreaDB, 1, 0, []byte{9, 9}), tw.SetCPUState(model.CPUStateStop)); err != nil {
		t.Error(err)
	}
	if b := memory(t, tw, server.AreaDB, 1, 8); !bytes.Equal(b, []byte{9, 9, 0, 3, 0, 1, 0, 4}) {
		t.Errorf("before: % x", b)
	}
	happened(t, tw, got)
	restart(t, tw)
	if tw.Now() != 0 {
		t.Error(tw.Now())
	}
	if _, err := tryRead(t, c, 1, 0, 2); err == nil {
		t.Error("the connection is still there")
	}
	if b := memory(t, tw, server.AreaDB, 1, 8); !bytes.Equal(b, []byte{0, 6, 0, 0, 0, 0, 0, 0}) {
		t.Errorf("after: % x", b)
	}
	if s, err := connect(t, port).GetCPUState(t.Context()); err != nil || s != model.CPUStateRun {
		t.Errorf("%v, %v", s, err)
	}
	same(t, "the restart", happened(t, tw, got), []string{"3.5s SimulatedRestart", "3.5s CPUStateChanged"})
	advance(t, tw, 1500*time.Millisecond)
	if b := memory(t, tw, server.AreaDB, 1, 8); !bytes.Equal(b, []byte{0, 6, 0, 1, 0, 1, 0, 0}) {
		t.Errorf("1.5 s later: % x", b)
	}
	if err := tw.Advance(t.Context(), time.Second); err == nil {
		t.Error("the task does not fail again")
	}
	same(t, "later", happened(t, tw, got), []string{"2s TaskFailed fails"})
	shut(t, tw)
	if err := tw.SimulateRestart(); !errors.Is(err, twin.ErrClosed) {
		t.Error(err)
	}
}

// A step that is under way at a restart, or when another project comes, applies nothing, and
// that is no failure. The function of Do says so.
func TestStepsUnderWay(t *testing.T) {
	src := db("D", "a : Int; b : Int;")
	for name, change := range map[string]func(*twin.Twin) error{
		"restart": (*twin.Twin).SimulateRestart,
		"project": func(tw *twin.Twin) error {
			return tw.ChangeProject(read(t, db("D", "b : Int := 5; a : Int := 7;")), numbered(project.FamilyS71500, "D"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			tw, got := moved(t, src, twin.Options{}, "D")
			steps := 0
			k := every(t, tw, "changes", time.Hour, func(s *twin.Step) error {
				if steps++; steps > 1 {
					return nil
				}
				twin.Set(s, "D.a", int16(1))
				if err := change(tw); err != nil {
					t.Error(err)
				}
				if s.Context().Err() == nil {
					t.Error("the context has not ended")
				}
				twin.Set(s, "D.b", int16(1))
				if x := twin.Get[int16](s, "D.a"); x != 0 {
					t.Errorf("it gets %d: the place of the old project", x)
				}
				return errors.New("nobody hears it")
			})
			if err := tw.Advance(t.Context(), 0); err != nil {
				t.Error(err)
			}
			if s := k.Stats(); !s.Running || s.Err != nil || steps != 2 && name == "restart" {
				t.Errorf("%+v, %d steps", s, steps)
			}
			k.Stop()
			err := tw.Do(t.Context(), func(s *twin.Step) error {
				twin.Set(s, "D.a", int16(1))
				return change(tw)
			})
			if !errors.Is(err, twin.ErrReplaced) {
				t.Error(err)
			}
			want := []byte{0, 0, 0, 0}
			kind := "0s SimulatedRestart"
			if name == "project" {
				want, kind = []byte{0, 5, 0, 7}, "0s ProjectChanged"
			}
			if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, want) {
				t.Errorf("% x", b)
			}
			same(t, "events", happened(t, tw, got), []string{kind, kind})
			if err := tw.Do(t.Context(), func(s *twin.Step) error { twin.Set(s, "D.a", int16(3)); return nil }); err != nil {
				t.Error(err)
			}
		})
	}
}

// A task whose function has not returned before a restart waits for that, and never runs twice
// at once. In real time a function of Do that waits for its turn has it after the restart.
func TestRestartDuringLongSteps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tw := must(t, read(t, brief("D", "a : Int;")), numbered(project.FamilyS71500, "D"), twin.Options{Budget: time.Second})
		running, steps := false, []time.Duration(nil)
		k := every(t, tw, "long", 10*time.Second, func(s *twin.Step) error {
			if running {
				t.Error("two at once")
			}
			running = true
			defer func() { running = false }()
			if steps = append(steps, s.Time()); len(steps) == 1 {
				time.Sleep(15 * time.Second)
			}
			return nil
		})
		time.Sleep(500 * time.Millisecond)
		done := make(chan error)
		go func() {
			done <- tw.Do(t.Context(), func(s *twin.Step) error { twin.Set(s, "D.a", int16(3)); return nil })
		}()
		synctest.Wait()
		restart(t, tw) // 0.5 s; the step has its budget until 1 s, and returns at 15 s
		if err := <-done; err != nil {
			t.Error(err)
		}
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 3}) {
			t.Errorf("% x", b)
		}
		if n := tw.AbandonedCallbacks(); n != 1 {
			t.Error(n)
		}
		time.Sleep(35 * time.Second)
		synctest.Wait()
		if s := k.Stats(); !s.Running || s.Err != nil || !slices.Equal(steps, []time.Duration{0, 20 * time.Second, 30 * time.Second}) {
			t.Errorf("%+v, %v", s, steps)
		}
	})
}

// A simulated restart in the time that Advance moves over ends that moment, and the rest of the
// time goes on from zero.
func TestRestartWhileTheClockMoves(t *testing.T) {
	tw, got := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	var at []time.Duration
	every(t, tw, "at", time.Second, func(s *twin.Step) error { at = append(at, tw.Now()); return nil })
	set(t, tw, twin.Fault{Name: "power", Kind: twin.FaultRestart, From: 2 * time.Second})
	advance(t, tw, 5*time.Second)
	if want := []time.Duration{0, time.Second, 0, time.Second, 0, time.Second}; !slices.Equal(at, want) || tw.Now() != time.Second {
		t.Errorf("steps at %v, and it is %v", at, tw.Now())
	}
	same(t, "events", happened(t, tw, got), []string{"2s FaultBegan power", "2s SimulatedRestart", "2s FaultBegan power", "2s SimulatedRestart"})
	if n := tw.FaultCount("power"); n != 2 {
		t.Error(n)
	}
	// Set after its time, it comes when the clock is there again.
	set(t, tw, twin.Fault{Name: "power", Kind: twin.FaultRestart, From: time.Second})
	advance(t, tw, time.Second)
	if tw.Now() != 2*time.Second {
		t.Error(tw.Now())
	}
	restart(t, tw)
	advance(t, tw, time.Second)
	if tw.Now() != 0 || tw.FaultCount("power") != 1 {
		t.Error(tw.Now(), tw.FaultCount("power"))
	}
}

// Another project takes the place of the old one as a whole. No value is carried over, the
// connections stay, and what is for a name that is not there any more does nothing.
func TestChangeProject(t *testing.T) {
	const old = "a : Int := 1; gone : Int; b : Int := 2; other : Int;"
	s := `{"version": 1, "cycle": "1s", "values": {"D.b": 9, "D.gone": 9}, "signals": [
		{"symbol": "D.gone", "form": "constant", "value": 4}, {"symbol": "D.other", "form": "constant", "value": 300}, {"symbol": "D.a", "form": "constant", "value": 5}]}`
	tw, got := moved(t, "DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } RETAIN STRUCT "+old+" END_STRUCT; END_DATA_BLOCK\n"+db("E", "a : Int;"), twin.Options{Scenario: scenario(t, "%s", s)}, "D", "E")
	c := dial(t, tw)
	set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultRefuse, Code: 1, Symbols: []string{"D.gone", "E", "D.b"}, Operations: []server.Operation{server.OperationRead}})
	set(t, tw, twin.Fault{Name: "g", Kind: twin.FaultRefuse, Code: 1, Symbols: []string{"D.gone"}, Operations: []server.Operation{server.OperationRead}})
	k := every(t, tw, "uses it", time.Second, func(s *twin.Step) error { twin.Get[int16](s, "D.gone"); return nil })
	advance(t, tw, time.Second)
	if err := tw.Server().Write(server.AreaDB, 1, 0, []byte{8, 8, 8, 8, 8, 8, 8, 8}); err != nil {
		t.Fatal(err)
	}
	happened(t, tw, got)

	next, m := read(t, "DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } RETAIN STRUCT b : Int := 2; other : SInt; x : SInt := 3; a : Int := 1; END_STRUCT; END_DATA_BLOCK\n"), numbered(project.FamilyS71500, "D")
	if err := tw.ChangeProject(next, m); err != nil {
		t.Fatal(err)
	}
	if b := memory(t, tw, server.AreaDB, 1, 6); !bytes.Equal(b, []byte{0, 9, 0, 3, 0, 1}) {
		t.Errorf("% x", b)
	}
	if _, err := tw.Server().Read(server.AreaDB, 1, 0, 7); !errors.Is(err, server.ErrOutOfRange) {
		t.Error(err)
	}
	if _, err := tw.Server().Read(server.AreaDB, 2, 0, 1); !errors.Is(err, server.ErrUnknownArea) {
		t.Error(err)
	}
	var missing []string
	for _, x := range tw.Report().Missing {
		missing = append(missing, x.For+": "+x.Name)
		if x.Why == "" {
			t.Errorf("%+v", x)
		}
	}
	same(t, "missing", missing, []string{"values: D.gone", "signal 1: D.gone", "signal 2: D.other", "fault f: D.gone", "fault f: E", "fault g: D.gone"})
	if err := tw.Flush(t.Context()); err != nil || len(got.all) != 2 || !strings.Contains(got.all[1].Text, "6 names") {
		t.Errorf("%s, %v", got, err)
	}
	same(t, "events", happened(t, tw, got), []string{"1s ProjectChanged", "1s NamesMissing"})
	// The connection is the same one, and the faults are for the new places.
	if b, err := tryRead(t, c, 1, 2, 4); err != nil || !bytes.Equal(b, []byte{0, 3, 0, 1}) {
		t.Errorf("% x, %v", b, err)
	}
	if _, err := tryRead(t, c, 1, 0, 2); code(err) != 1 {
		t.Error(err)
	}
	// The clock, the tasks and the signals that fit go on.
	if err := tw.Advance(t.Context(), time.Second); !errors.Is(err, twin.ErrValue) || tw.Now() != 2*time.Second || k.Stats().Running {
		t.Error(err, tw.Now())
	}
	if b := memory(t, tw, server.AreaDB, 1, 6); !bytes.Equal(b, []byte{0, 9, 0, 3, 0, 5}) {
		t.Errorf("% x", b)
	}
	// A project without any of the names. The scenario is still there, for the next one.
	if err := tw.ChangeProject(read(t, brief("Z", "z : Int;")), numbered(project.FamilyS71500, "Z")); err != nil {
		t.Fatal(err)
	}
	advance(t, tw, time.Second)
	if err := tw.ChangeProject(next, m); err != nil {
		t.Fatal(err)
	}
	advance(t, tw, time.Second)
	if b := memory(t, tw, server.AreaDB, 1, 6); !bytes.Equal(b, []byte{0, 9, 0, 3, 0, 5}) {
		t.Errorf("% x", b)
	}
	if got := tw.Report().Assumed; got != nil {
		t.Errorf("%+v", got)
	}
}

// A project that New refuses leaves the old one there, as it was, with the same error.
func TestChangeProjectIsWholeOrNothing(t *testing.T) {
	tw, got := moved(t, brief("D", "a : Int := 1;"), twin.Options{Limits: twin.Limits{Blocks: 1, ReportBytes: 200},
		Scenario: scenario(t, `{"version": 1, "values": {"D.a": 7}}`)}, "D")
	m := numbered(project.FamilyS71500, "D")
	for name, tt := range map[string]struct {
		p    *project.Project
		m    *project.Manifest
		want error
	}{
		"no project":                   {nil, m, twin.ErrOptions},
		"a start value":                {read(t, brief("D", "a : Int := x;")), m, twin.ErrIncomplete},
		"a limit":                      {read(t, brief("D", "a : Int;")+brief("E", "a : Int;")), m, twin.ErrLimit},
		"a manifest that does not fit": {read(t, brief("D", "a : Int;")), numbered(project.FamilyS71500, "E"), project.ErrManifest},
		"a number":                     {read(t, brief("D", "a : Int;")), &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "D", Number: 65536}}}, server.ErrUnknownArea},
		"another family":               {read(t, brief("D", "a : Int;")), numbered(project.FamilyS7300, "D"), twin.ErrOptions},
		"no family":                    {read(t, brief("D", "a : Int;")), nil, twin.ErrOptions},
		"a long report":                {read(t, brief("D", "b : Int;")), &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "D", Number: 1}}}, nil},
	} {
		err := tw.ChangeProject(tt.p, tt.m)
		if tt.want == nil {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if err := tw.ChangeProject(read(t, brief("D", "a : Int := 1;")), m); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", name, err)
		}
		if b := memory(t, tw, server.AreaDB, 1, 2); !bytes.Equal(b, []byte{0, 7}) {
			t.Errorf("%s: % x", name, b)
		}
		if err := tw.Do(t.Context(), func(s *twin.Step) error { twin.Get[int16](s, "D.a"); return nil }); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	happened(t, tw, got)
	shut(t, tw)
	if err := tw.ChangeProject(read(t, brief("D", "a : Int;")), m); !errors.Is(err, twin.ErrClosed) {
		t.Error(err)
	}
}

// Names that do not fit are in the report, which has its limit.
func TestMissingNamesAreOnTheBudget(t *testing.T) {
	src, m := brief("D", "a : Int; b : Int; long : Int;"), numbered(project.FamilyS71500, "D")
	next := read(t, brief("D", "c : Int;"))
	s := scenario(t, `{"version": 1, "values": {"D.a": 7}, "signals": [{"symbol": "D.b", "form": "constant", "value": 1}]}`)
	tw, _ := moved(t, src, twin.Options{Scenario: s}, "D")
	if err := tw.ChangeProject(next, m); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, x := range tw.Report().Missing {
		n += len(x.Name) + len(x.For) + len(x.Why)
	}
	for over := range 2 {
		tw, _ = moved(t, src, twin.Options{Scenario: s, Limits: twin.Limits{ReportBytes: n - over}}, "D")
		if err := tw.ChangeProject(next, m); errors.Is(err, twin.ErrLimit) != (over == 1) || (err == nil) != (over == 0) {
			t.Errorf("%d over: %v", over, err)
		}
	}
	tw, _ = moved(t, src, twin.Options{Scenario: scenario(t, `{"version": 1, "values": {"D.a": 7}}`), Limits: twin.Limits{ReportBytes: 1}}, "D")
	if err := tw.ChangeProject(next, m); !errors.Is(err, twin.ErrLimit) {
		t.Error(err)
	}
	// The bytes of a scenario are on their limit in each project.
	wide, _ := moved(t, brief("D", "a : String[2];"), twin.Options{Scenario: scenario(t, `{"version": 1, "values": {"D.a": "x"}}`), Limits: twin.Limits{ScenarioBytes: 4}}, "D")
	if err := wide.ChangeProject(read(t, brief("D", "a : String[4];")), m); !errors.Is(err, twin.ErrLimit) {
		t.Error(err)
	}
}

// A Read Var with several items has the old project or the new one, whatever moment the change
// comes at.
func TestNoAnswerHasTwoProjects(t *testing.T) {
	members := func(n int) string {
		var b strings.Builder
		for i := range 20 {
			fmt.Fprintf(&b, "m%d : Int := %d;", i, n)
		}
		return b.String()
	}
	source := func(n int) *project.Project {
		return read(t, brief("D", members(n))+brief("E", members(n)))
	}
	m := numbered(project.FamilyS71500, "D", "E")
	two := []*project.Project{source(1), source(2)}
	tw := must(t, two[0], m, twin.Options{})
	port := serve(t, tw)
	var items []model.Item
	for i := range 10 {
		items = append(items, model.Item{Area: model.AreaDB, DBNumber: 1 + i%2, Start: 2 * i, Type: model.TypeInt, Count: 1})
	}
	stop := make(chan struct{})
	var all sync.WaitGroup
	for range 3 {
		c := connect(t, port)
		all.Go(func() {
			seen := map[byte]bool{}
			for n := 0; ; n++ {
				select {
				case <-stop:
					if n > 10 && len(seen) < 2 {
						t.Errorf("%d reads saw one project only", n)
					}
					return
				default:
				}
				res, err := c.ReadItems(context.Background(), items)
				if err != nil {
					t.Error(err)
					return
				}
				for _, r := range res {
					if r.Err() != nil || r.Data[1] != res[0].Data[1] {
						t.Errorf("a part of both: % x and % x, %v", res[0].Data, r.Data, r.Err())
						return
					}
				}
				seen[res[0].Data[1]] = true
			}
		})
	}
	for i := range 300 {
		if err := tw.ChangeProject(two[(i+1)%2], m); err != nil {
			t.Error(err)
		}
	}
	close(stop)
	all.Wait()
}

// The order of one moment (ADR 0005, point 9), with every kind of event that there is, and the
// same in each of 100 runs.
func TestEverythingAtOneMoment(t *testing.T) {
	p, m := read(t, brief("D", "a : Int; n : Int;")), numbered(project.FamilyS71500, "D")
	next := read(t, brief("D", "n : Int; a : Int := 5;"))
	s := scenario(t, `{"version": 1, "cycle": "1s", "signals": [{"symbol": "D.n", "form": "counter", "from": 0, "to": 9, "step": 1, "every": "1s"}], "faults": [
		{"name": "begins", "kind": "silence", "areas": ["DB"], "from": "2s"},
		{"name": "ends", "kind": "unreachable", "from": "1s", "until": "2s"},
		{"name": "stop", "kind": "stop", "from": "2s"},
		{"name": "stopped", "kind": "stop", "from": "1s", "until": "2s"},
		{"name": "ends too", "kind": "delay", "delay": "1s", "until": "2s"}]}`)
	run := func(withRestart bool) (string, [32]byte) {
		got := &events{}
		tw := must(t, p, m, twin.Options{Simulated: true, CPUState: true, Scenario: s, Events: got.add})
		sum := sha256.New()
		every(t, tw, "sees", time.Second, func(s *twin.Step) error {
			sum.Write(memory(t, tw, server.AreaDB, 1, 4))
			_ = binary.Write(sum, binary.BigEndian, s.Time())
			if s.Time() == 2*time.Second {
				return errors.New("the last")
			}
			return nil
		})
		if withRestart {
			set(t, tw, twin.Fault{Name: "restart", Kind: twin.FaultRestart, From: 2 * time.Second})
		}
		set(t, tw, twin.Fault{Name: "project", Kind: twin.FaultProject, From: 2 * time.Second, Project: next, Manifest: m})
		_ = tw.Advance(t.Context(), 3*time.Second)
		return strings.Join(happened(t, tw, got), "\n"), [32]byte(sum.Sum(nil))
	}
	first := []string{"0s BehaviourAssumed", "0s FaultBegan ends too", "1s FaultBegan stopped", "1s CPUStateChanged", "1s FaultBegan ends", "2s FaultBegan project", "2s ProjectChanged"}
	for withRestart, want := range map[bool][]string{
		false: append(slices.Clone(first), "2s FaultBegan stop", "2s FaultEnded stopped", "2s FaultEnded ends", "2s FaultEnded ends too", "2s FaultBegan begins", "2s TaskFailed sees"),
		true: append(slices.Clone(first), "2s FaultBegan restart", "2s SimulatedRestart", "2s FaultEnded ends", "2s FaultEnded stopped", "2s CPUStateChanged",
			"1s FaultBegan stopped", "1s CPUStateChanged", "1s FaultBegan ends"),
	} {
		var sum [32]byte
		for n := range 100 {
			lines, got := run(withRestart)
			if n == 0 {
				sum = got
			}
			if want := strings.Join(want, "\n"); lines != want || got != sum {
				t.Fatalf("run %d:\n%s\nwant\n%s", n, lines, want)
			}
		}
	}
}

// Faults count as steps in one call of Advance, and a restart as its bytes too: a file of a few
// lines cannot ask for work without end.
func TestFaultsAreOnTheBudgetOfSteps(t *testing.T) {
	p, m := read(t, brief("D", "a : Array[0..1023] of Int;")), numbered(project.FamilyS71500, "D") // 2 KiB
	for name, tt := range map[string]struct {
		faults []twin.Fault
		cost   int
	}{
		"begin and end": {[]twin.Fault{{Name: "f", Kind: twin.FaultSilence, From: 1, Until: 2}}, 2},
		"a restart":     {[]twin.Fault{{Name: "f", Kind: twin.FaultRestart, From: time.Second}}, 1 + 2 + 1},
		"a project":     {[]twin.Fault{{Name: "f", Kind: twin.FaultProject, From: time.Second, Project: p, Manifest: m}, {Name: "g", Kind: twin.FaultSilence}}, 1 + 2 + 2},
	} {
		for over := range 2 {
			tw := must(t, p, m, twin.Options{Simulated: true, Limits: twin.Limits{Steps: tt.cost - over}})
			for _, f := range tt.faults {
				set(t, tw, f)
			}
			if err := tw.Advance(t.Context(), 1500*time.Millisecond); errors.Is(err, twin.ErrLimit) != (over == 1) || (err == nil) != (over == 0) {
				t.Errorf("%s, %d over: %v", name, over, err)
			}
		}
	}
	tw := must(t, p, m, twin.Options{Simulated: true, Limits: twin.Limits{Steps: 40_000}, Scenario: scenario(t, `{"version": 1, "faults": [{"name": "f", "kind": "restart", "from": "1ms"}]}`)})
	if err := tw.Advance(t.Context(), 50*365*24*time.Hour); !errors.Is(err, twin.ErrLimit) || tw.FaultCount("f") != 10_000 {
		t.Error(err, tw.FaultCount("f"))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := tw.Advance(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// Every kind of fault in a scenario, and what the format refuses.
func TestScenarioFaults(t *testing.T) {
	s := scenario(t, `{"version": 1, "faults": [
		{"name": "1", "kind": "refuse", "code": "0x05", "symbols": ["D.a"], "areas": ["DB", "I", "Q", "M", "T", "C"], "operations": ["read", "write", "other"], "after": 1, "times": 2},
		{"name": "2", "kind": "delay", "delay": "1ms"}, {"name": "3", "kind": "silence", "from": "1h", "until": "2h"}, {"name": "4", "kind": "lose answer", "from": "1h"},
		{"name": "5", "kind": "disconnect", "from": "1h"}, {"name": "6", "kind": "cut answer", "from": "1h"}, {"name": "7", "kind": "unreachable", "from": "1h"},
		{"name": "8", "kind": "stop", "from": "1h"}, {"name": "9", "kind": "restart", "from": "1h"}]}`)
	tw, _ := moved(t, db("D", "a : Int;"), twin.Options{Scenario: s, CPUState: true}, "D")
	c := dial(t, tw)
	for i, want := range []byte{0, 5, 5, 0} {
		if _, err := tryRead(t, c, 1, 0, 2); code(err) != want {
			t.Errorf("read %d: %v", i, err)
		}
	}
	for text, want := range map[string]string{
		`{}`:                             "it needs a name",
		`{"name": "f"}`:                  "no kind",
		`{"name": 1}`:                    "a text expected",
		`{"name": "f", "kind": "stops"}`: `the kind "stops" is not known`,
		`{"name": "f", "kind": 1}`:       "a text expected",
		`{"name": "f", "kind": "another project"}`:                           "is not known",
		`{"name": "f", "kind": "refuse", "code": 5}`:                         "a text such as",
		`{"name": "f", "kind": "refuse", "code": "0x100"}`:                   `the code "0x100"`,
		`{"name": "f", "kind": "refuse", "code": "0xFF"}`:                    "0xFF refuses nothing",
		`{"name": "f", "kind": "refuse"}`:                                    "a code is for",
		`{"name": "f", "kind": "delay", "delay": "0s"}`:                      "a time of zero",
		`{"name": "f", "kind": "silence", "symbols": []}`:                    "an empty list",
		`{"name": "f", "kind": "silence", "symbols": [1]}`:                   "a text expected",
		`{"name": "f", "kind": "silence", "areas": ["X"]}`:                   `the area "X"`,
		`{"name": "f", "kind": "silence", "operations": ["control"]}`:        `the operation "control"`,
		`{"name": "f", "kind": "silence", "from": "2s", "until": "1s"}`:      "it ends before it begins",
		`{"name": "f", "kind": "silence", "until": "0s"}`:                    "a time of zero",
		`{"name": "f", "kind": "silence", "after": -1}`:                      `"after" is a whole number`,
		`{"name": "f", "kind": "silence", "times": 1.5}`:                     `"times" is a whole number`,
		`{"name": "f", "kind": "silence", "times": 2147483648}`:              `"times" is a whole number`,
		`{"name": "f", "kind": "silence", "times": "1"}`:                     "a number expected",
		`{"name": "f", "kind": "silence", "clients": 1}`:                     `"clients" is not known`,
		`{"name": "f", "kind": "silence"}, {"name": "f", "kind": "silence"}`: "two faults with the name",
		`{"name": "f", "kind": "restart"}`:                                   "it needs a time",
		`{"name": "f", "kind": "restart", "from": "1h", "times": 2}`:         "once",
		`1`: "an object expected",
	} {
		_, err := twin.ParseScenario(fmt.Appendf(nil, `{"version": 1, "faults": [%s]}`, text), twin.ScenarioLimits{})
		if !errors.Is(err, twin.ErrScenario) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", text, err, want)
		}
	}
	// The limits of the file, and one over them.
	file := []byte(`{"version": 1, "faults": [{"name": "a", "kind": "silence", "symbols": ["D.a", "D"], "operations": ["read"]}, {"name": "b", "kind": "silence", "areas": ["DB"]}]}`)
	for l, wrong := range map[twin.ScenarioLimits]bool{{Faults: 2, Names: 4}: false, {Faults: 1}: true, {Names: 3}: true} {
		if _, err := twin.ParseScenario(file, l); errors.Is(err, twin.ErrLimit) != wrong || (err == nil) == wrong {
			t.Errorf("%+v: %v", l, err)
		}
	}
	// What does not fit the project, or this twin.
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	for text, want := range map[string]error{
		`{"name": "f", "kind": "silence", "symbols": ["D.b"]}`:               twin.ErrScenario,
		`{"name": "f", "kind": "stop"}`:                                      twin.ErrOptions,
		`{"name": "f", "kind": "silence"}, {"name": "g", "kind": "silence"}`: twin.ErrLimit,
	} {
		if _, err := twin.New(p, m, twin.Options{Limits: twin.Limits{Faults: 1}, Scenario: scenario(t, `{"version": 1, "faults": [%s]}`, text)}); !errors.Is(err, want) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

// The client of this repository, which reads again after a lost connection, sees the restart
// and goes on with the new connection.
func TestRestartWithASession(t *testing.T) {
	tw, _ := moved(t, brief("D", "a : Int := 5;"), twin.Options{}, "D")
	port := serve(t, tw)
	c := connect(t, port)
	if err := c.WriteDB(t.Context(), 1, 0, []byte{0, 9}); err != nil {
		t.Fatal(err)
	}
	set(t, tw, twin.Fault{Name: "power", Kind: twin.FaultRestart, Operations: []server.Operation{server.OperationWrite}, After: 0})
	err := c.WriteDB(t.Context(), 1, 0, []byte{0, 1})
	if !errors.Is(err, client.ErrOutcomeUnknown) {
		t.Error(err)
	}
	// The write that brought it did nothing, and it comes once.
	c = connect(t, port)
	if b, err := tryRead(t, c, 1, 0, 2); err != nil || !bytes.Equal(b, []byte{0, 5}) {
		t.Errorf("% x, %v", b, err)
	}
	if err := c.WriteDB(t.Context(), 1, 0, []byte{0, 1}); err != nil {
		t.Error(err)
	}
	if n := tw.FaultCount("power"); n != 1 {
		t.Error(n)
	}
}

// Another project comes once, by its time or by a request, and also after a restart.
func TestAnotherProjectComesOnce(t *testing.T) {
	next, m := read(t, brief("D", "b : Int := 5;")), numbered(project.FamilyS71500, "D")
	for name, f := range map[string]twin.Fault{
		"at a time": {From: time.Second}, "by a request": {Operations: []server.Operation{server.OperationRead}},
	} {
		tw, got := moved(t, brief("D", "a : Int := 1;"), twin.Options{}, "D")
		f.Name, f.Kind, f.Project, f.Manifest = "f", twin.FaultProject, next, m
		set(t, tw, f)
		for range 2 {
			c := dial(t, tw)
			advance(t, tw, 2*time.Second)
			for range 2 {
				if b, err := tryRead(t, c, 1, 0, 2); err != nil || !bytes.Equal(b, []byte{0, 5}) {
					t.Errorf("%s: % x, %v", name, b, err)
				}
			}
			restart(t, tw)
		}
		if n := tw.FaultCount("f"); n != 1 {
			t.Errorf("%s: %d times", name, n)
		}
		at := "1s "
		if len(f.Operations) > 0 {
			at = "2s "
		}
		same(t, name, happened(t, tw, got), []string{at + "FaultBegan f", at + "ProjectChanged", "2s SimulatedRestart", "2s SimulatedRestart"})
	}
}

// In real time a restart begins the steps again at once, and a function of Do that has not begun
// has its turn with the project that is there then.
func TestRealTimeAfterAChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := numbered(project.FamilyS71500, "D")
		tw := must(t, read(t, brief("D", "a : Int;")), m, twin.Options{Budget: time.Hour})
		var steps []time.Duration
		begin := time.Now()
		k := every(t, tw, "k", time.Hour, func(*twin.Step) error {
			steps = append(steps, time.Since(begin))
			return nil
		})
		time.Sleep(time.Minute)
		restart(t, tw)
		synctest.Wait()
		if !slices.Equal(steps, []time.Duration{0, time.Minute}) {
			t.Error(steps)
		}
		k.Stop()
		restart(t, tw) // it ran after the first one, and is stopped now
		synctest.Wait()
		if k.Stats().Running || len(steps) != 2 {
			t.Errorf("%+v", k.Stats())
		}
		release, done := make(chan struct{}), make(chan error)
		go func() { _ = tw.Do(t.Context(), func(*twin.Step) error { <-release; return nil }) }()
		synctest.Wait()
		go func() {
			done <- tw.Do(t.Context(), func(s *twin.Step) error { twin.Set(s, "D.b", int16(3)); return nil })
		}()
		synctest.Wait()
		if err := tw.ChangeProject(read(t, brief("D", "x : Int; b : Int;")), m); err != nil {
			t.Error(err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Error(err)
		}
		if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, []byte{0, 0, 0, 3}) {
			t.Errorf("% x", b)
		}
		// A function of Do that a restart ends does not run again.
		runs := 0
		release = make(chan struct{})
		go func() { done <- tw.Do(t.Context(), func(*twin.Step) error { runs++; <-release; return nil }) }()
		synctest.Wait()
		restart(t, tw)
		if err := <-done; !errors.Is(err, twin.ErrReplaced) {
			t.Error(err)
		}
		if err := tw.Do(t.Context(), func(*twin.Step) error { return nil }); err != nil {
			t.Error(err)
		}
		synctest.Wait()
		close(release)
		synctest.Wait()
		if runs != 1 {
			t.Errorf("%d runs", runs)
		}
	})
}

// The number of a data block has 16 bits, and the error names the data block.
func TestNumbersOfDataBlocks(t *testing.T) {
	p := read(t, brief("D", "a : Int;"))
	for number, ok := range map[int]bool{1: true, 65535: true, 65536: false} {
		m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "D", Number: number}}}
		tw, err := twin.New(p, m, twin.Options{})
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "D: ") {
			t.Errorf("%d: %v", number, err)
		}
		if err == nil {
			shut(t, tw)
		}
	}
}

// Two values of a scenario in one byte are both there.
func TestScenarioValuesInOneByte(t *testing.T) {
	tw, _ := moved(t, brief("D", "a : Bool := TRUE; b : Bool; c : Bool; d : Bool := TRUE;"), twin.Options{Scenario: scenario(t, `{"version": 1, "values": {"D.a": false, "D.b": true, "D.c": true}}`)}, "D")
	if b := memory(t, tw, server.AreaDB, 1, 1); b[0] != 0b1110 {
		t.Errorf("%08b", b)
	}
}

// The order of one moment holds in real time too: another project comes before the step of a
// task that is due at the same time, whichever goroutine wakes first.
func TestOrderOfOneMomentInRealTime(t *testing.T) {
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			m := numbered(project.FamilyS71500, "D")
			tw := must(t, read(t, brief("D", "a : Int := 1;")), m, twin.Options{})
			var got []int16
			every(t, tw, "k", time.Second, func(s *twin.Step) error { got = append(got, twin.Get[int16](s, "D.a")); return nil })
			set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultProject, From: time.Second, Project: read(t, brief("D", "a : Int := 2;")), Manifest: m})
			time.Sleep(time.Second)
			synctest.Wait()
			if !slices.Equal(got, []int16{1, 2}) {
				t.Errorf("%d", got)
			}
			shut(t, tw)
		})
	}
}
