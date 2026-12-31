// SPDX-License-Identifier: MIT

package twin_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/twin"
)

const tankSource = `DATA_BLOCK "Tank"
{ S7_Optimized_Access := 'FALSE' }
VAR
  Level : Real := 20.0;
END_VAR
VAR RETAIN
  Batches : Int := 0;
END_VAR
END_DATA_BLOCK`

const tankSignals = `{
  "version": 1,
  "signals": [
    {"symbol": "Tank.Level", "form": "ramp", "from": 20, "to": 80, "over": "60s", "repeat": true}
  ]
}`

const tankScenario = `{
  "version": 1,
  "signals": [
    {"symbol": "Tank.Level", "form": "ramp", "from": 20, "to": 80, "over": "60s", "repeat": true}
  ],
  "faults": [
    {"name": "not now", "kind": "refuse", "code": "0x03", "symbols": ["Tank.Batches"], "operations": ["write"], "from": "20s", "until": "30s"},
    {"name": "slow", "kind": "delay", "delay": "2s", "operations": ["read"], "from": "40s", "until": "50s"},
    {"name": "power", "kind": "restart", "from": "5m"}
  ]
}`

// A simulated controller for a program in any language, on the clock of the wall. It serves
// until the program is ended.
func Example_forAnyClient() {
	source, err := os.ReadFile("Tank.db")
	if err != nil {
		log.Fatal(err)
	}
	file, err := os.ReadFile("scenario.json")
	if err != nil {
		log.Fatal(err)
	}
	p, err := project.Read(project.Input{Name: "Tank.db", Data: source})
	if err != nil {
		log.Fatal(err)
	}
	s, err := twin.ParseScenario(file, twin.ScenarioLimits{})
	if err != nil {
		log.Fatal(err)
	}
	m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "Tank", Number: 1}}}
	plc, err := twin.New(p, m, twin.Options{Scenario: s, Events: func(e twin.Event) { log.Print(e) }})
	if err != nil {
		log.Fatal(err)
	}
	for _, o := range plc.Report().Omitted {
		log.Printf("not there: %s: %s", o.Name, o.Why)
	}
	log.Fatal(plc.Server().ListenAndServe(context.Background(), "127.0.0.1:1102"))
}

// A test in one process, on a clock that it moves itself: what a program does when its write
// has no answer, and when the controller restarts.
func Example_withoutAPLC() {
	ctx := context.Background()
	p, err := project.Read(project.Input{Name: "Tank.db", Data: []byte(tankSource)})
	if err != nil {
		log.Fatal(err)
	}
	s, err := twin.ParseScenario([]byte(tankScenario), twin.ScenarioLimits{})
	if err != nil {
		log.Fatal(err)
	}
	m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "Tank", Number: 1}}}
	plc, err := twin.New(p, m, twin.Options{Scenario: s, Simulated: true})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = plc.Close(ctx) }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	go func() { _ = plc.Server().Serve(ctx, ln) }()
	connect := func() *client.Client {
		c := client.New("127.0.0.1", client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 1))
		if err := c.Connect(ctx); err != nil {
			log.Fatal(err)
		}
		return c
	}
	c := connect()
	// show prints the values as the controller has them now.
	show := func(what string) {
		if err := plc.Do(ctx, func(s *twin.Step) error {
			fmt.Println(what, twin.Get[float32](s, "Tank.Level"), twin.Get[int16](s, "Tank.Batches"))
			return nil
		}); err != nil {
			log.Fatal(err)
		}
	}

	// 30 seconds pass in a few milliseconds, with the same values in every run.
	if err := plc.Advance(ctx, 30*time.Second); err != nil {
		log.Fatal(err)
	}
	show("30s:")

	// The next write is done, and its answer never comes.
	if err := plc.SetFault(twin.Fault{Name: "lost", Kind: twin.FaultLoseAnswer, Operations: []server.Operation{server.OperationWrite}, Times: 1}); err != nil {
		log.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	err = c.WriteDB(short, 1, 4, []byte{0, 7})
	cancel()
	fmt.Println("unknown:", errors.Is(err, client.ErrOutcomeUnknown), "- it came", plc.FaultCount("lost"), "times")
	show("after the write:")

	// Tank.Batches is retentive in the project. The level is not, and the clock is at zero.
	if err := plc.SimulateRestart(); err != nil {
		log.Fatal(err)
	}
	c = connect()
	defer func() { _ = c.Close() }()
	show("after the restart:")
	// Output:
	// 30s: 50 0
	// unknown: true - it came 1 times
	// after the write: 50 7
	// after the restart: 20 7
}
