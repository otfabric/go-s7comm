// SPDX-License-Identifier: MIT

package twin_test

import (
	"context"
	"fmt"
	"log"
	"net"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/twin"
)

// The program connects first, however long that takes, and then the scenario begins. Here the
// first two reads of the scenario are refused, and no read before Start is one of them.
func ExampleTwin_Start() {
	ctx := context.Background()
	p, err := project.Read(project.Input{Name: "Tank.db", Data: []byte(tankSource)})
	if err != nil {
		log.Fatal(err)
	}
	m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "Tank", Number: 1}}}
	s, err := twin.ParseScenario([]byte(`{"version": 1, "faults": [{"name": "busy", "kind": "refuse", "code": "0x03", "operations": ["read"], "times": 2}]}`), twin.ScenarioLimits{})
	if err != nil {
		log.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	c := client.New("127.0.0.1", client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 1))

	// The guide has these lines.
	plc, err := twin.New(p, m, twin.Options{Scenario: s, WaitForStart: true})
	if err != nil {
		log.Fatal(err)
	}
	go func() { _ = plc.Server().Serve(ctx, ln) }()
	if err := c.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	if err := plc.Start(); err != nil { // now is 0s of the scenario
		log.Fatal(err)
	}
	// To here.

	defer func() { _ = c.Close(); _ = plc.Close(ctx) }()
	for range 3 {
		r, err := c.ReadDB(ctx, 1, 0, 4)
		if err == nil {
			err = r.Err()
		}
		fmt.Println(err == nil)
	}
	// Output:
	// false
	// false
	// true
}
