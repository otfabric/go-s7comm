// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
)

// In real time a goroutine waits for the next fault that begins or ends. It can be late, so
// each call that depends on a fault looks at the clock first. Here the time jumps, and that
// goroutine has not noticed.
func TestEveryCallLooksAtTheClock(t *testing.T) {
	p, err := project.Read(project.Input{Name: "d.db", Data: []byte("DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK")})
	if err != nil {
		t.Fatal(err)
	}
	m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "D", Number: 1}}}
	for name, call := range map[string]func(*Twin) error{
		"SetFault": func(tw *Twin) error { return tw.SetFault(Fault{Name: "c", Kind: FaultSilence}) },
		"EndFault": func(tw *Twin) error {
			if _, ok := tw.EndFault("a"); !ok {
				return errors.New("there is none")
			}
			return nil
		},
		"SetCPUState":     func(tw *Twin) error { return tw.SetCPUState(model.CPUStateStop) },
		"SimulateRestart": func(tw *Twin) error { return tw.SimulateRestart() },
		"ChangeProject":   func(tw *Twin) error { return tw.ChangeProject(p, m) },
		"a request": func(tw *Twin) error {
			var state any
			if f := tw.decide(server.FaultRequest{Operation: server.OperationRead, State: &state}); f.Kind != server.FaultSilence {
				return fmt.Errorf("the request has %v", f.Kind)
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			events := make(chan string, 64)
			tw, err := New(p, m, Options{CPUState: true, Events: func(e Event) { events <- e.Kind.String() + " " + e.Fault }})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := tw.Close(context.Background()); err != nil {
					t.Error(err)
				}
			}()
			for _, f := range []Fault{{Name: "a", Kind: FaultSilence, From: time.Hour}, {Name: "b", Kind: FaultDelay, Delay: 1, From: 2 * time.Hour}} {
				if err := tw.SetFault(f); err != nil {
					t.Fatal(err)
				}
			}
			tw.mu.Lock()
			tw.began = tw.began.Add(-3 * time.Hour)
			tw.mu.Unlock()
			if err := call(tw); err != nil {
				t.Fatal(err)
			}
			if err := tw.Flush(context.Background()); err != nil {
				t.Fatal(err)
			}
			var got []string
			for len(events) > 0 {
				got = append(got, strings.TrimSpace(<-events))
			}
			if want := []string{"BehaviourAssumed", "FaultBegan a", "FaultBegan b"}; name == "EndFault" && !slices.Contains(got, "FaultEnded a") || len(got) < 3 || !slices.Equal(got[:3], want) {
				t.Errorf("%q", got)
			}
		})
	}
}

// What a connection counts for faults that are gone does not grow.
func TestCountsAreBounded(t *testing.T) {
	p, err := project.Read(project.Input{Name: "d.db", Data: []byte("DATA_BLOCK D { S7_Optimized_Access := 'FALSE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK")})
	if err != nil {
		t.Fatal(err)
	}
	tw, err := New(p, &project.Manifest{Blocks: []project.ManifestBlock{{Name: "D", Number: 1}}}, Options{Simulated: true, Limits: Limits{Faults: 2}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tw.Close(context.Background()) }()
	var state any
	for range 20 {
		for _, name := range []string{"a", "b"} {
			if err := tw.SetFault(Fault{Name: name, Kind: FaultSilence, After: 1}); err != nil {
				t.Fatal(err)
			}
		}
		for n, want := range []server.FaultKind{0, server.FaultSilence} {
			if f := tw.decide(server.FaultRequest{Operation: server.OperationRead, State: &state}); f.Kind != want {
				t.Errorf("request %d: %v", n, f.Kind)
			}
		}
		if n := len(state.(map[*fault]int)); n > 4 {
			t.Fatalf("%d counts for 2 faults", n)
		}
	}
}
