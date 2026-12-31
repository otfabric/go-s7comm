// SPDX-License-Identifier: MIT

package twin_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
	"github.com/otfabric/go-s7comm/wire"
)

// A step is applied as a whole, but a client that needs two requests for one read can have a
// part from before a step and a part from after it. Here the twin takes its step between
// them, so a program can be tested for that case. This one compares a counter at the start
// with one at the end, and reads again when they differ.
func Example_stepBetweenTwoRequests() {
	ctx := context.Background()
	p, err := project.Read(project.Input{Name: "recorder.db", Data: []byte(`DATA_BLOCK "Recorder"
{ S7_Optimized_Access := 'FALSE' }
STRUCT
  Begin : DInt;
  Samples : Array[1..150] of Int;
  End : DInt;
END_STRUCT;
END_DATA_BLOCK`)})
	if err != nil {
		log.Fatal(err)
	}
	m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "Recorder", Number: 1}}}

	var t *twin.Twin
	requests := 0
	t, err = twin.New(p, m, twin.Options{Simulated: true, Server: server.Config{
		MaxPDUSize: 240, // the block has 308 bytes, so it takes two requests
		CheckRead: func(server.Item) byte { // the server asks before each part
			if requests++; requests == 2 {
				if err := t.Advance(ctx, time.Second); err != nil {
					log.Print(err)
				}
			}
			return wire.RetCodeSuccess
		},
	}})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = t.Close(ctx) }()
	if _, err := t.Every("recorder", time.Second, func(s *twin.Step) error {
		n := twin.Get[int32](s, "Recorder.Begin") + 1
		twin.Set(s, "Recorder.Begin", n)
		for i := range 150 {
			twin.Set(s, fmt.Sprintf("Recorder.Samples[%d]", i+1), int16(n))
		}
		twin.Set(s, "Recorder.End", n)
		return nil
	}); err != nil {
		log.Fatal(err)
	}
	if err := t.Advance(ctx, 0); err != nil { // the first step
		log.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	go func() { _ = t.Server().Serve(ctx, ln) }()
	c := client.New("127.0.0.1", client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 1))
	defer func() { _ = c.Close() }()
	if err := c.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	for {
		r, err := c.ReadDB(ctx, 1, 0, 308)
		if err != nil {
			log.Fatal(err)
		}
		begin, end := binary.BigEndian.Uint32(r.Data), binary.BigEndian.Uint32(r.Data[304:])
		fmt.Println("begin", begin, "end", end)
		if begin == end {
			break
		}
	}
	// Output:
	// begin 1 end 2
	// begin 2 end 2
}

// A scenario needs no Go code. In simulated time a test moves the clock.
func ExampleParseScenario() {
	ctx := context.Background()
	p, err := project.Read(project.Input{Name: "tank.db", Data: []byte(
		"DATA_BLOCK Tank { S7_Optimized_Access := 'FALSE' } STRUCT Level : Real; Name : String[8]; Open : Bool; END_STRUCT; END_DATA_BLOCK")})
	if err != nil {
		log.Fatal(err)
	}
	m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "Tank", Number: 1}}}
	s, err := twin.ParseScenario([]byte(`{
		"version": 1,
		"cycle": "100ms",
		"values": {"Tank.Name": "T-100"},
		"signals": [
			{"symbol": "Tank.Level", "form": "ramp", "from": 20, "to": 80, "over": "1m"},
			{"symbol": "Tank.Open", "form": "steps", "points": [{"at": "0s", "value": false}, {"at": "45s", "value": true}]}
		]
	}`), twin.ScenarioLimits{})
	if err != nil {
		log.Fatal(err)
	}
	t, err := twin.New(p, m, twin.Options{Scenario: s, Simulated: true})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = t.Close(ctx) }()
	if _, err := t.Every("print", 30*time.Second, func(s *twin.Step) error {
		fmt.Println(s.Time(), twin.Get[string](s, "Tank.Name"), twin.Get[float32](s, "Tank.Level"), twin.Get[bool](s, "Tank.Open"))
		return nil
	}); err != nil {
		log.Fatal(err)
	}
	if err := t.Advance(ctx, 90*time.Second); err != nil {
		log.Fatal(err)
	}
	// Output:
	// 0s T-100 20 false
	// 30s T-100 50 false
	// 1m0s T-100 80 true
	// 1m30s T-100 80 true
}
