// SPDX-License-Identifier: MIT

package twin_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/internal/gentest/writes300"
	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
	"github.com/otfabric/go-s7comm/typed"
	"github.com/otfabric/go-s7comm/wire"
)

// code returns the item return code of a refusal, or 0.
func code(err error) byte {
	if e, ok := errors.AsType[*client.ReadOutcomeError](err); ok {
		return e.Result.ReturnCode
	}
	if e, ok := errors.AsType[*wire.S7Error](err); ok {
		return e.Code
	}
	return 0
}

func tryRead(t testing.TB, c *client.Client, number, at, size int) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	res, err := c.ReadDB(ctx, number, at, size)
	if err == nil {
		err = res.Err()
	}
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

func set(t testing.TB, tw *twin.Twin, f twin.Fault) {
	t.Helper()
	if err := tw.SetFault(f); err != nil {
		t.Fatal(err)
	}
}

// happened returns the events since the last call as lines, without their numbers and texts.
func happened(t testing.TB, tw *twin.Twin, e *events) (out []string) {
	t.Helper()
	if err := tw.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, v := range e.all {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s", v.Time, v.Kind, v.Fault+v.Task)))
	}
	e.all = nil
	return out
}

func same(t testing.TB, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Each fault of a request, with a client that writes: what it knows, what the controller has,
// and that the write was not sent again.
func TestFaultsOfRequests(t *testing.T) {
	for _, tt := range []struct {
		fault            twin.Fault
		applied, unknown bool
		code             byte
	}{
		{twin.Fault{Kind: twin.FaultRefuse, Code: wire.RetCodeAccessFault}, false, false, wire.RetCodeAccessFault},
		{twin.Fault{Kind: twin.FaultDelay, Delay: 50 * time.Millisecond}, true, false, 0},
		{twin.Fault{Kind: twin.FaultSilence}, false, true, 0},
		{twin.Fault{Kind: twin.FaultLoseAnswer}, true, true, 0},
		{twin.Fault{Kind: twin.FaultDisconnect}, false, true, 0},
		{twin.Fault{Kind: twin.FaultCutAnswer}, true, true, 0},
	} {
		t.Run(tt.fault.Kind.String(), func(t *testing.T) {
			tw, got := moved(t, db("D", "a : Int; b : Int;"), twin.Options{}, "D")
			tt.fault.Name, tt.fault.Operations = "f", []server.Operation{server.OperationWrite}
			port := serve(t, tw)
			c := connect(t, port)
			set(t, tw, tt.fault)
			wait := time.Minute
			if tt.fault.Kind == twin.FaultSilence || tt.fault.Kind == twin.FaultLoseAnswer {
				wait = 300 * time.Millisecond // no answer comes
			}
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			begin := time.Now()
			err := c.WriteDB(ctx, 1, 0, []byte{1, 2})
			if time.Since(begin) < tt.fault.Delay {
				t.Error("the answer is not late")
			}
			if errors.Is(err, client.ErrOutcomeUnknown) != tt.unknown || code(err) != tt.code || (err == nil) != (!tt.unknown && tt.code == 0) {
				t.Errorf("the client has %v", err)
			}
			want := []byte{0, 0, 0, 0}
			if tt.applied {
				want = []byte{1, 2, 0, 0}
			}
			if b := memory(t, tw, server.AreaDB, 1, 4); !bytes.Equal(b, want) {
				t.Errorf("the controller has % x", b)
			}
			if n := tw.FaultCount("f"); n != 1 {
				t.Errorf("it happened %d times", n)
			}
			if n, ok := tw.EndFault("f"); n != 1 || !ok {
				t.Error(n, ok)
			}
			if err := tw.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(got.all) != 3 || got.all[1].Conn != 1 || got.all[1].Text != tt.fault.Kind.String() || got.all[0].Conn != 0 {
				t.Errorf("%s", got)
			}
			same(t, "events", happened(t, tw, got), []string{"0s FaultBegan f", "0s FaultHappened f", "0s FaultEnded f"})
			if n, ok := tw.EndFault("f"); n != 0 || ok || tw.FaultCount("f") != 0 {
				t.Error("it is still there")
			}
			if err := connect(t, port).WriteDB(t.Context(), 1, 0, []byte{3, 4}); err != nil {
				t.Errorf("after the fault: %v", err)
			}
		})
	}
}

// A fault is for the items that have a bit of its values, and for no other.
func TestFaultPlaces(t *testing.T) {
	const tag = `<SW.Tags.PlcTag ID="%d" CompositionName="Tags"><AttributeList><DataTypeName>%s</DataTypeName><LogicalAddress>%s</LogicalAddress><Name>%s</Name></AttributeList></SW.Tags.PlcTag>`
	p, err := project.Read(project.Input{Name: "a.db", Data: []byte("DATA_BLOCK D STRUCT a : Int; x : Bool; y : Bool; b : Int; END_STRUCT; END_DATA_BLOCK\nDATA_BLOCK \"two words\" STRUCT a : Int; END_STRUCT; END_DATA_BLOCK\n")},
		project.Input{Name: "t.xml", Data: fmt.Appendf(nil, plantTags, fmt.Sprintf(tag+tag, 1, "Int", "%MW2", "mark", 2, "Timer", "%T1", "wait"))})
	if err != nil {
		t.Fatal(err)
	}
	tw := must(t, p, numbered(project.FamilyS7300, "D", "two words"), twin.Options{})
	c := dial(t, tw)
	at := func(area model.Area, number, start, size int) model.Item {
		return model.Item{Area: area, DBNumber: number, Start: start, Type: model.TypeByte, Count: size}
	}
	items := map[string]model.Item{
		"a": at(model.AreaDB, 1, 0, 2), "the end of a": at(model.AreaDB, 1, 1, 1), "after a": at(model.AreaDB, 1, 2, 1), "b": at(model.AreaDB, 1, 4, 2),
		"all": at(model.AreaDB, 1, 0, 6), "other": at(model.AreaDB, 2, 0, 2), "mark": at(model.AreaMerkers, 0, 2, 2), "before": at(model.AreaMerkers, 0, 0, 2),
	}
	names := []string{"a", "the end of a", "after a", "b", "all", "other", "mark", "before"}
	for _, tt := range []struct {
		symbols []string
		areas   []server.Area
		want    []string
		x, y    bool // whether these bits are refused
	}{
		{nil, nil, names, true, true},
		{[]string{"D.a"}, nil, []string{"a", "the end of a", "all"}, false, false},
		{[]string{"d.X"}, nil, []string{"after a", "all"}, true, false},
		{[]string{"D.y"}, nil, []string{"after a", "all"}, false, true},
		{[]string{"D"}, nil, []string{"a", "the end of a", "after a", "b", "all"}, true, true},
		{[]string{`"two words"`, "mark"}, nil, []string{"other", "mark"}, false, false},
		{[]string{"D.b"}, []server.Area{server.AreaMerkers}, []string{"b", "all", "mark", "before"}, false, false},
		{nil, []server.Area{server.AreaDB}, []string{"a", "the end of a", "after a", "b", "all", "other"}, true, true},
		{[]string{"wait"}, nil, nil, false, false},
	} {
		set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultRefuse, Code: wire.RetCodeAccessFault, Symbols: tt.symbols, Areas: tt.areas})
		var all []model.Item
		for _, name := range names {
			all = append(all, items[name])
		}
		res, err := c.ReadItems(t.Context(), all)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for i, r := range res {
			switch err := r.Err(); {
			case code(err) == wire.RetCodeAccessFault:
				got = append(got, names[i])
			case err != nil:
				t.Errorf("%s: %v", names[i], err)
			}
		}
		same(t, fmt.Sprintf("%q % x", tt.symbols, tt.areas), got, tt.want)
		for bit, want := range []bool{tt.x, tt.y} {
			if _, err := c.ReadDBBit(t.Context(), 1, 2, bit); (code(err) == wire.RetCodeAccessFault) != want || (err != nil) != want {
				t.Errorf("%v, bit %d: %v", tt.symbols, bit, err)
			}
		}
	}
	// A request without items has nothing to refuse, and the fault does not happen to it.
	set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultRefuse, Code: 1})
	if _, err := c.GetCPUState(t.Context()); err != nil || tw.FaultCount("f") != 0 {
		t.Errorf("%v, %d", err, tw.FaultCount("f"))
	}
}

// From, Until, After and Times, for each connection by itself.
func TestFaultTimesAndCounts(t *testing.T) {
	tw, got := moved(t, db("D", "a : Int;"), twin.Options{}, "D")
	port := serve(t, tw)
	one, two := connect(t, port), connect(t, port)
	refuse := twin.Fault{Name: "f", Kind: twin.FaultRefuse, Code: wire.RetCodeHWFault, Symbols: []string{"D.a"}, Operations: []server.Operation{server.OperationRead}, From: 2 * time.Second, Until: 4 * time.Second}
	set(t, tw, refuse)
	for i, want := range []bool{false, false, true, true, false} {
		if _, err := tryRead(t, one, 1, 0, 2); (err != nil) != want {
			t.Errorf("%d s: %v", i, err)
		}
		advance(t, tw, time.Second)
	}
	same(t, "a time", happened(t, tw, got), []string{"2s FaultBegan f", "2s FaultHappened f", "3s FaultHappened f", "4s FaultEnded f"})
	// The time is over, and the clock does not go back.
	set(t, tw, refuse)
	if _, err := tryRead(t, one, 1, 0, 2); err != nil {
		t.Error(err)
	}
	refuse.From, refuse.Until, refuse.After, refuse.Times = 0, 0, 1, 2
	set(t, tw, refuse)
	other := refuse // set later, so it has what the first one leaves, and counts only that
	other.Name, other.Code, other.After, other.Times = "g", wire.RetCodeAccessFault, 2, 1
	set(t, tw, other)
	for _, c := range []*client.Client{one, two} {
		if err := c.WriteDB(t.Context(), 1, 0, []byte{0, 0}); err != nil {
			t.Error(err) // it is not counted
		}
		for i, want := range []byte{0, wire.RetCodeHWFault, wire.RetCodeHWFault, 0, wire.RetCodeAccessFault, 0} {
			if _, err := tryRead(t, c, 1, 0, 2); code(err) != want {
				t.Errorf("read %d: %v", i, err)
			}
		}
	}
	if f, g := tw.FaultCount("f"), tw.FaultCount("g"); f != 4 || g != 2 {
		t.Error(f, g)
	}
	// Set again with its name, it counts from the start.
	set(t, tw, refuse)
	if n := tw.FaultCount("f"); n != 0 {
		t.Error(n)
	}
	// What was counted for faults that are gone is forgotten, and nothing else.
	small, _ := moved(t, db("D", "a : Int;"), twin.Options{Limits: twin.Limits{Faults: 1}}, "D")
	c := dial(t, small)
	for range 5 {
		set(t, small, twin.Fault{Name: "f", Kind: twin.FaultRefuse, Code: 1, After: 1})
		for i, want := range []byte{0, 1, 1} {
			if _, err := tryRead(t, c, 1, 0, 2); code(err) != want {
				t.Errorf("read %d: %v", i, err)
			}
		}
	}
}

// A controller that cannot be reached, at a time and at a request.
func TestFaultUnreachable(t *testing.T) {
	tw, got := moved(t, db("D", "a : Int := 7;"), twin.Options{}, "D")
	port := serve(t, tw)
	c := connect(t, port)
	set(t, tw, twin.Fault{Name: "cable", Kind: twin.FaultUnreachable, From: time.Second, Until: 2 * time.Second})
	if _, err := tryRead(t, c, 1, 0, 2); err != nil {
		t.Error(err)
	}
	advance(t, tw, time.Second)
	if _, err := tryRead(t, c, 1, 0, 2); err == nil {
		t.Error("the connection is still there")
	}
	if err := newClient(t, port).Connect(t.Context()); err == nil {
		t.Error("a new connection")
	}
	advance(t, tw, time.Second)
	c = connect(t, port)
	if b, err := tryRead(t, c, 1, 0, 2); err != nil || !bytes.Equal(b, []byte{0, 7}) {
		t.Error(b, err)
	}
	same(t, "at a time", happened(t, tw, got), []string{"1s FaultBegan cable", "2s FaultEnded cable"})

	// The second read of a client brings it, once, until somebody ends it.
	set(t, tw, twin.Fault{Name: "cable", Kind: twin.FaultUnreachable, Operations: []server.Operation{server.OperationRead}, After: 1})
	if _, err := tryRead(t, c, 1, 0, 2); err != nil {
		t.Error(err)
	}
	if _, err := tryRead(t, c, 1, 0, 2); err == nil {
		t.Error("the second read has an answer")
	}
	if err := newClient(t, port).Connect(t.Context()); err == nil {
		t.Error("a new connection")
	}
	if n, ok := tw.EndFault("cable"); n != 1 || !ok {
		t.Error(n, ok)
	}
	c = connect(t, port)
	same(t, "at a request", happened(t, tw, got), []string{"2s FaultBegan cable", "2s FaultEnded cable"})

	// One that a request brought ends at its time, and does not come again.
	set(t, tw, twin.Fault{Name: "cable", Kind: twin.FaultUnreachable, Symbols: []string{"D"}, From: 3 * time.Second, Until: 5 * time.Second})
	advance(t, tw, time.Second)
	if _, err := tryRead(t, c, 1, 0, 2); err == nil {
		t.Error("an answer")
	}
	advance(t, tw, 2*time.Second)
	if _, err := tryRead(t, connect(t, port), 1, 0, 2); err != nil {
		t.Error(err)
	}
	if err := tw.SimulateRestart(); err != nil {
		t.Error(err)
	}
	advance(t, tw, 4*time.Second)
	if _, err := tryRead(t, connect(t, port), 1, 0, 2); err != nil {
		t.Error(err)
	}
	same(t, "in a time", happened(t, tw, got), []string{"3s FaultBegan cable", "5s FaultEnded cable", "5s SimulatedRestart"})
}

// Two faults of one kind last until both have ended.
func TestFaultsThatOverlap(t *testing.T) {
	tw, got := moved(t, db("D", "a : Int;"), twin.Options{CPUState: true}, "D")
	c := dial(t, tw)
	happened(t, tw, got)
	for i := range 2 {
		set(t, tw, twin.Fault{Name: fmt.Sprint("stop ", i), Kind: twin.FaultStopState, From: time.Duration(i+1) * time.Second, Until: time.Duration(i+3) * time.Second})
	}
	for i, want := range []model.CPUState{model.CPUStateRun, model.CPUStateStop, model.CPUStateStop, model.CPUStateStop, model.CPUStateRun} {
		if s, err := c.GetCPUState(t.Context()); err != nil || s != want {
			t.Errorf("%d s: %v, %v", i, s, err)
		}
		advance(t, tw, time.Second)
	}
	same(t, "events", happened(t, tw, got), []string{"1s FaultBegan stop 0", "1s CPUStateChanged", "2s FaultBegan stop 1", "3s FaultEnded stop 0", "4s FaultEnded stop 1", "4s CPUStateChanged"})
}

// The CPU state is what a client is told, and nothing else: with STOP the steps and signals go
// on, and so do reads and writes (ADR 0005, point 13).
func TestStopStateStopsNothing(t *testing.T) {
	tw := must(t, read(t, "DATA_BLOCK D STRUCT a : Int; b : Int; c : Int; END_STRUCT; END_DATA_BLOCK\n"), numbered(project.FamilyS7300, "D"),
		twin.Options{Simulated: true, Scenario: signalOf(t, "1s", "D.b", `"counter", "from": 0, "to": 100, "step": 1, "every": "1s"`)})
	if _, err := tw.Every("counts", time.Second, func(s *twin.Step) error {
		twin.Set(s, "D.a", twin.Get[int16](s, "D.a")+1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c := dial(t, tw)
	advance(t, tw, 0)
	if s, err := c.GetCPUState(t.Context()); err != nil || s != model.CPUStateRun {
		t.Errorf("%v, %v", s, err)
	}
	for range 2 { // twice is once
		if err := tw.SetCPUState(model.CPUStateStop); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := c.GetCPUState(t.Context()); err != nil || s != model.CPUStateStop {
		t.Errorf("%v, %v", s, err)
	}
	advance(t, tw, 5*time.Second)
	if tw.Now() != 5*time.Second {
		t.Error("the clock stands")
	}
	if err := c.WriteDB(t.Context(), 1, 4, []byte{0, 9}); err != nil {
		t.Error(err)
	}
	if b, err := tryRead(t, c, 1, 0, 6); err != nil || !bytes.Equal(b, []byte{0, 6, 0, 5, 0, 9}) {
		t.Errorf("% x, %v", b, err)
	}
	if err := tw.SetCPUState(model.CPUStateRun); err != nil {
		t.Error(err)
	}
	if s, err := c.GetCPUState(t.Context()); err != nil || s != model.CPUStateRun {
		t.Errorf("%v, %v", s, err)
	}
	if err := tw.SetCPUState(model.CPUStateHold); !errors.Is(err, twin.ErrOptions) {
		t.Error(err)
	}
	shut(t, tw)
	if err := tw.SetCPUState(model.CPUStateStop); !errors.Is(err, twin.ErrClosed) {
		t.Error(err)
	}
}

// A twin tells its CPU state when that is recorded of its family, and otherwise when a test
// asks for it, with an event.
func TestCPUStateOfFamilies(t *testing.T) {
	for family, tells := range map[project.Family]bool{project.FamilyS7300: true, project.FamilyS7400: true, project.FamilyS71200: false, project.FamilyS71500: false, "": false} {
		for _, assumed := range []bool{false, true} {
			p, m := read(t, db("A", "a : Int;")), numbered(family, "A")
			if tells {
				p = read(t, "DATA_BLOCK A STRUCT a : Int; END_STRUCT; END_DATA_BLOCK\n")
			}
			got := &events{}
			tw := must(t, p, m, twin.Options{CPUState: assumed, Events: got.add})
			on := tells || assumed
			if s, err := dial(t, tw).GetCPUState(t.Context()); on != (err == nil && s == model.CPUStateRun) {
				t.Errorf("%s, %v: %v, %v", family, assumed, s, err)
			}
			err := tw.SetCPUState(model.CPUStateStop)
			if on && err != nil || !on && (!errors.Is(err, twin.ErrOptions) || !strings.Contains(err.Error(), "Options.CPUState")) {
				t.Errorf("%s, %v: %v", family, assumed, err)
			}
			err = tw.SetFault(twin.Fault{Name: "f", Kind: twin.FaultStopState})
			if on != (err == nil) || !on && !errors.Is(err, twin.ErrFault) {
				t.Errorf("%s, %v: %v", family, assumed, err)
			}
			if err := tw.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			said := slices.ContainsFunc(got.all, func(e twin.Event) bool {
				return e.Kind == twin.BehaviourAssumed && strings.Contains(e.Text, "CPU state") && strings.Contains(e.Text, string(family))
			})
			if said != (assumed && !tells) {
				t.Errorf("%s, %v: %s", family, assumed, got)
			}
		}
	}
}

func TestFaultErrors(t *testing.T) {
	p, m := read(t, db("D", "a : Int;")), numbered(project.FamilyS71500, "D")
	tw := must(t, p, m, twin.Options{Simulated: true, Limits: twin.Limits{Faults: 2, FaultNames: 3, Projects: 1}})
	longest := 100 * 365 * 24 * time.Hour
	long := longest + 1
	for name, f := range map[string]twin.Fault{
		"no name":                     {Kind: twin.FaultSilence},
		"no kind":                     {Name: "f"},
		"a kind that is not known":    {Name: "f", Kind: 11},
		"a refusal without a code":    {Name: "f", Kind: twin.FaultRefuse},
		"a refusal that is none":      {Name: "f", Kind: twin.FaultRefuse, Code: wire.RetCodeSuccess},
		"a code":                      {Name: "f", Kind: twin.FaultSilence, Code: 1},
		"a delay without a time":      {Name: "f", Kind: twin.FaultDelay},
		"a delay below zero":          {Name: "f", Kind: twin.FaultDelay, Delay: -1},
		"a delay for ever":            {Name: "f", Kind: twin.FaultDelay, Delay: long},
		"a time":                      {Name: "f", Kind: twin.FaultSilence, Delay: 1},
		"before zero":                 {Name: "f", Kind: twin.FaultSilence, From: -1},
		"late":                        {Name: "f", Kind: twin.FaultSilence, From: long},
		"an end before zero":          {Name: "f", Kind: twin.FaultSilence, Until: -1},
		"a late end":                  {Name: "f", Kind: twin.FaultSilence, Until: long},
		"no length":                   {Name: "f", Kind: twin.FaultSilence, From: 1, Until: 1},
		"after less than none":        {Name: "f", Kind: twin.FaultSilence, After: -1},
		"less than once":              {Name: "f", Kind: twin.FaultSilence, Times: -1},
		"two restarts":                {Name: "f", Kind: twin.FaultRestart, Times: 2},
		"a restart at once":           {Name: "f", Kind: twin.FaultRestart},
		"a restart too soon":          {Name: "f", Kind: twin.FaultRestart, From: twin.MinPeriod - 1},
		"a restart with an end":       {Name: "f", Kind: twin.FaultRestart, From: time.Second, Until: time.Minute},
		"no project":                  {Name: "f", Kind: twin.FaultProject, From: time.Second},
		"a project for another kind":  {Name: "f", Kind: twin.FaultSilence, Project: p},
		"a manifest for another kind": {Name: "f", Kind: twin.FaultSilence, Manifest: m},
		"an operation":                {Name: "f", Kind: twin.FaultSilence, Operations: []server.Operation{0}},
		"another operation":           {Name: "f", Kind: twin.FaultSilence, Operations: []server.Operation{server.OperationOther + 1}},
		"an area":                     {Name: "f", Kind: twin.FaultSilence, Areas: []server.Area{0}},
		"a symbol":                    {Name: "f", Kind: twin.FaultSilence, Symbols: []string{"D.b"}},
		"another data block":          {Name: "f", Kind: twin.FaultSilence, Symbols: []string{"E"}},
		"a project of another family": {Name: "f", Kind: twin.FaultProject, From: time.Second, Project: p, Manifest: numbered(project.FamilyS7300, "D")},
	} {
		err := tw.SetFault(f)
		if !errors.Is(err, twin.ErrFault) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.HasSuffix(err.Error(), ": ") {
			t.Errorf("%s: no reason in %q", name, err)
		}
	}
	// What is just possible.
	for _, f := range []twin.Fault{
		{Name: "f", Kind: twin.FaultDelay, Delay: longest, From: longest - 1, Until: longest},
		{Name: "f", Kind: twin.FaultSilence, From: longest},
		{Name: "f", Kind: twin.FaultRestart, Times: 1},
		{Name: "f", Kind: twin.FaultRestart, After: 1},
		{Name: "f", Kind: twin.FaultRestart, From: twin.MinPeriod},
	} {
		set(t, tw, f)
	}
	// The limits, and one over them. A fault in the place of another one is not one more.
	f := twin.Fault{Name: "f", Kind: twin.FaultProject, From: time.Second, Project: p, Manifest: m}
	set(t, tw, f)
	set(t, tw, f)
	f.Name = "g"
	if err := tw.SetFault(f); !errors.Is(err, twin.ErrLimit) {
		t.Errorf("projects: %v", err)
	}
	g := twin.Fault{Name: "g", Kind: twin.FaultSilence, From: time.Second, Symbols: []string{"D.a"}, Areas: []server.Area{server.AreaDB}, Operations: []server.Operation{server.OperationRead}}
	set(t, tw, g)
	set(t, tw, g)
	g.Symbols = append(g.Symbols, "D")
	if err := tw.SetFault(g); !errors.Is(err, twin.ErrLimit) {
		t.Errorf("names: %v", err)
	}
	if err := tw.SetFault(twin.Fault{Name: "h", Kind: twin.FaultSilence}); !errors.Is(err, twin.ErrLimit) {
		t.Errorf("faults: %v", err)
	}
	advance(t, tw, time.Second) // the project has come, and does not wait any more
	tw.EndFault("g")
	set(t, tw, twin.Fault{Name: "g", Kind: twin.FaultProject, From: 2 * time.Second, Project: p, Manifest: m})
	shut(t, tw)
	if err := tw.SetFault(g); !errors.Is(err, twin.ErrClosed) {
		t.Error(err)
	}
	if _, ok := tw.EndFault("g"); ok {
		t.Error("a fault of a closed twin ended")
	}
	for k, want := range map[twin.FaultKind]string{twin.FaultRefuse: "refuse", twin.FaultProject: "another project", 0: "FaultKind(0)", 11: "FaultKind(11)"} {
		if k.String() != want {
			t.Errorf("%s, want %s", k, want)
		}
	}
}

// The lists of a fault are its own, also when the project changes.
func TestFaultKeepsItsLists(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int; b : Int;"), twin.Options{}, "D")
	f := twin.Fault{Name: "f", Kind: twin.FaultRefuse, Code: 1, Symbols: []string{"D.a"}, Operations: []server.Operation{server.OperationRead}}
	set(t, tw, f)
	f.Symbols[0], f.Operations[0] = "D.b", server.OperationWrite
	c := dial(t, tw)
	for range 2 {
		if _, err := tryRead(t, c, 1, 0, 2); code(err) != 1 {
			t.Error(err)
		}
		if _, err := tryRead(t, c, 1, 2, 2); err != nil {
			t.Error(err)
		}
		if err := tw.ChangeProject(read(t, db("D", "a : Int; b : Int;")), numbered(project.FamilyS71500, "D")); err != nil {
			t.Error(err)
		}
	}
}

// pump is the project of package writes300, with changes in its file and then without the
// offsets of the manifest.
func pump(t *testing.T, change ...string) (*project.Project, *project.Manifest) {
	t.Helper()
	if len(change) == 0 {
		src := load(t, "gen/testdata/writes300/manifest.json", "gen/testdata/writes300/*.xml")
		return src.Project, src.Manifest
	}
	b, err := os.ReadFile("../gen/testdata/writes300/Pump.xml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer(change...).Replace(string(b))
	if text == string(b) {
		t.Fatalf("%q changes nothing", change)
	}
	p, err := project.Read(project.Input{Name: "Pump.xml", Data: []byte(text)})
	if err != nil {
		t.Fatal(err)
	}
	return p, &project.Manifest{Name: "m.json", Source: "a test", Family: project.FamilyS7300}
}

// What ADR 0004 has to refuse, brought about by a twin: each write has the outcome that its
// tables have, and is sent once at most.
func TestGeneratedWritesWithFaults(t *testing.T) {
	const marker = "878909CA"
	write, other := []server.Operation{server.OperationWrite}, []server.Operation{server.OperationOther}
	change := func(when []server.Operation, texts ...string) func(*testing.T) twin.Fault {
		return func(t *testing.T) twin.Fault {
			f := twin.Fault{Kind: twin.FaultProject, Operations: when}
			f.Project, f.Manifest = pump(t, texts...)
			return f
		}
	}
	fault := func(f twin.Fault) func(*testing.T) twin.Fault { return func(*testing.T) twin.Fault { return f } }
	for name, tt := range map[string]struct {
		fault   func(*testing.T) twin.Fault
		outcome typed.Outcome
		err     error
		applied bool
	}{
		"another length":               {change(other, `Name="Low" Datatype="Int"`, `Name="Low" Datatype="DInt"`), typed.OutcomeNotSent, typed.ErrBlock, false},
		"no such data block":           {change(other, "<Number>21<", "<Number>22<"), typed.OutcomeNotSent, typed.ErrUnverified, false},
		"the marker of other code":     {change(other, marker, "878909CB"), typed.OutcomeNotSent, typed.ErrMarker, false},
		"the marker cannot be read":    {fault(twin.Fault{Kind: twin.FaultRefuse, Code: wire.RetCodeAccessFault, Symbols: []string{"Pump.LayoutMarker[4]"}}), typed.OutcomeNotSent, typed.ErrUnverified, false},
		"no answer about the length":   {fault(twin.Fault{Kind: twin.FaultDisconnect, Operations: other}), typed.OutcomeNotSent, typed.ErrUnverified, false},
		"refused":                      {fault(twin.Fault{Kind: twin.FaultRefuse, Code: wire.RetCodeAccessFault, Symbols: []string{"Pump.Setpoint"}}), typed.OutcomeRefused, nil, false},
		"the answer is lost":           {fault(twin.Fault{Kind: twin.FaultLoseAnswer, Operations: write}), typed.OutcomeUnknown, client.ErrOutcomeUnknown, true},
		"nothing is done":              {fault(twin.Fault{Kind: twin.FaultSilence, Operations: write}), typed.OutcomeUnknown, client.ErrOutcomeUnknown, false},
		"the connection is lost":       {fault(twin.Fault{Kind: twin.FaultDisconnect, Operations: write}), typed.OutcomeUnknown, client.ErrOutcomeUnknown, false},
		"the answer is cut":            {fault(twin.Fault{Kind: twin.FaultCutAnswer, Operations: write}), typed.OutcomeUnknown, client.ErrOutcomeUnknown, true},
		"a restart":                    {fault(twin.Fault{Kind: twin.FaultRestart, Operations: write}), typed.OutcomeUnknown, client.ErrOutcomeUnknown, false},
		"nothing at all, for the test": {fault(twin.Fault{Kind: twin.FaultSilence, From: time.Hour}), typed.OutcomeAcknowledged, nil, true},
		// This one shows a limit of ADR 0004, and no refusal: the project changes after the
		// marker was read and before the write is there. S7comm has nothing against it.
		"another project between the check and the write": {change(write, marker, "878909CB"), typed.OutcomeAcknowledged, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			p, m := pump(t)
			tw := must(t, p, m, twin.Options{Simulated: true})
			c := dial(t, tw)
			f := tt.fault(t)
			f.Name = "f"
			set(t, tw, f)
			wait := time.Minute
			if f.Kind == twin.FaultLoseAnswer || f.Kind == twin.FaultSilence && f.From == 0 {
				wait = 500 * time.Millisecond // no answer comes
			}
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			wr := typed.NewWriter(c, yes)
			o, err := writes300.PumpSetpointWritable.Write(ctx, wr, 25.5)
			if o != tt.outcome || (err == nil) != (o == typed.OutcomeAcknowledged) || tt.err != nil && !errors.Is(err, tt.err) {
				t.Errorf("%s, %v", o, err)
			}
			number := 21
			if name == "no such data block" {
				number = 22
			}
			if b := memory(t, tw, server.AreaDB, number, 4); bytes.Equal(b, []byte{0x41, 0xCC, 0, 0}) != tt.applied {
				t.Errorf("the controller has % x", b)
			}
			if o != typed.OutcomeUnknown {
				return
			}
			o, err = writes300.PumpSetpointWritable.Write(t.Context(), wr, 25.5)
			if o != typed.OutcomeNotSent || !errors.Is(err, typed.ErrUnresolved) || tw.FaultCount("f") != 1 {
				t.Errorf("again: %s, %v, and it happened %d times", o, err, tw.FaultCount("f"))
			}
		})
	}
}

// In real time a fault begins and ends also while a step runs.
func TestFaultsInRealTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := &events{}
		tw := must(t, read(t, "DATA_BLOCK D STRUCT a : Int; END_STRUCT; END_DATA_BLOCK\n"), numbered(project.FamilyS7300, "D"), twin.Options{Events: got.add, Budget: time.Hour})
		if _, err := tw.Every("long", time.Hour, func(*twin.Step) error { time.Sleep(time.Minute); return nil }); err != nil {
			t.Fatal(err)
		}
		set(t, tw, twin.Fault{Name: "b", Kind: twin.FaultStopState, From: 2 * time.Second, Until: 3 * time.Second})
		set(t, tw, twin.Fault{Name: "a", Kind: twin.FaultSilence, From: time.Second})
		time.Sleep(time.Second)
		synctest.Wait()
		same(t, "1 s", happened(t, tw, got), []string{"1s FaultBegan a"})
		time.Sleep(3 * time.Second)
		synctest.Wait()
		same(t, "4 s", happened(t, tw, got), []string{"2s FaultBegan b", "2s CPUStateChanged", "3s FaultEnded b", "3s CPUStateChanged"})
		// A restart too: the clock begins again, and so do the times.
		set(t, tw, twin.Fault{Name: "c", Kind: twin.FaultRestart, From: 5 * time.Second})
		time.Sleep(time.Second)
		synctest.Wait()
		same(t, "5 s", happened(t, tw, got), []string{"5s FaultBegan c", "5s SimulatedRestart", "5s FaultEnded a"})
		if now := tw.Now(); now != 0 {
			t.Error(now)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		same(t, "1 s again", happened(t, tw, got), []string{"1s FaultBegan a"})
		shut(t, tw)
		time.Sleep(time.Hour)
		same(t, "after the end", happened(t, tw, got), nil)
	})
}

// Clients, faults, restarts and projects all at once: nothing hangs, and each answer has one
// project.
func TestFaultsUnderLoad(t *testing.T) {
	tw, _ := moved(t, db("D", "a : Int := 1; b : Int := 1;"), twin.Options{}, "D")
	port := serve(t, tw)
	var all sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		all.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				c := newClient(t, port)
				if c.Connect(t.Context()) == nil {
					for range 20 {
						b, err := tryRead(t, c, 1, 0, 4)
						if err != nil {
							break
						}
						if b[1] != b[3] {
							t.Errorf("% x", b)
						}
					}
				}
				_ = c.Close()
			}
		})
	}
	m := numbered(project.FamilyS71500, "D")
	p := []*project.Project{read(t, db("D", "a : Int := 1; b : Int := 1;")), read(t, db("D", "a : Int := 2; b : Int := 2;"))}
	for i := range 200 {
		set(t, tw, twin.Fault{Name: "f", Kind: []twin.FaultKind{twin.FaultDisconnect, twin.FaultUnreachable, twin.FaultCutAnswer}[i%3], After: i % 5})
		if err := tw.ChangeProject(p[i%2], m); err != nil {
			t.Error(err)
		}
		if i%10 == 0 {
			if err := tw.SimulateRestart(); err != nil {
				t.Error(err)
			}
		}
		advance(t, tw, time.Millisecond)
		tw.EndFault("f")
	}
	close(stop)
	all.Wait()
}

// A fault in the place of another one ends that, and one whose end is now does not begin.
func TestFaultInThePlaceOfAnother(t *testing.T) {
	tw, got := moved(t, brief("D", "a : Int;"), twin.Options{}, "D")
	port := serve(t, tw)
	advance(t, tw, 2*time.Second)
	set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultUnreachable})
	set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultUnreachable, From: time.Second, Until: 2 * time.Second})
	if _, err := tryRead(t, connect(t, port), 1, 0, 2); err != nil {
		t.Error(err)
	}
	same(t, "events", happened(t, tw, got), []string{"2s FaultBegan f", "2s FaultEnded f"})
}

// The names of all faults are on one limit, and a data block that the twin does not have is no
// name: its number is not known, and a fault must not be for all data blocks then.
func TestFaultNamesOfTheProject(t *testing.T) {
	src := brief("D", "a : Int;") + "DATA_BLOCK O { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK"
	tw, _ := moved(t, src, twin.Options{Limits: twin.Limits{FaultNames: 3}}, "D", "O")
	if err := tw.SetFault(twin.Fault{Name: "f", Kind: twin.FaultSilence, Symbols: []string{"O"}}); !errors.Is(err, twin.ErrFault) {
		t.Error(err)
	}
	set(t, tw, twin.Fault{Name: "f", Kind: twin.FaultSilence, Symbols: []string{"D", "D.a"}})
	set(t, tw, twin.Fault{Name: "g", Kind: twin.FaultSilence, Symbols: []string{"D"}})
	if err := tw.SetFault(twin.Fault{Name: "h", Kind: twin.FaultSilence, Symbols: []string{"D"}}); !errors.Is(err, twin.ErrLimit) {
		t.Error(err)
	}
}
