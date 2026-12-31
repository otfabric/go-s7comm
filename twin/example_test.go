// SPDX-License-Identifier: MIT

package twin_test

import (
	"context"
	"fmt"
	"log"
	"net"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model/codec"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/twin"
)

// A program is tested with a controller that is made from the export of its project.
func Example() {
	ctx := context.Background()
	p, err := project.Read(project.Input{Name: "pump.db", Data: []byte(`DATA_BLOCK "Pump"
{ S7_Optimized_Access := 'FALSE' }
STRUCT
  Speed : Real := 12.5;
  Running : Bool;
END_STRUCT;
END_DATA_BLOCK
DATA_BLOCK "Recipe"
{ S7_Optimized_Access := 'TRUE' }
STRUCT
  Amount : Real;
END_STRUCT;
END_DATA_BLOCK`)})
	if err != nil {
		log.Fatal(err)
	}
	// A source file has no block numbers. The manifest has them, and the CPU family.
	m, err := project.ReadManifest(project.Input{Name: "plant.json", Data: []byte(
		`{"format": "s7-manifest/1", "source": "project tree", "family": "S7-1500", "blocks": {"Pump": {"number": 12}}}`)})
	if err != nil {
		log.Fatal(err)
	}

	t, err := twin.New(p, m, twin.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = t.Close(ctx) }()
	for _, o := range t.Report().Omitted {
		fmt.Println("not there:", o.Name, "-", o.Why)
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
	info, err := c.Identify(ctx)
	if err != nil {
		log.Fatal(err)
	}
	r, err := c.ReadDB(ctx, 12, 0, 4)
	if err != nil {
		log.Fatal(err)
	}
	speed, err := codec.ParseReal(r.Data)
	fmt.Println(info.ModuleName, "- Pump.Speed", speed, err)
	// Output:
	// not there: Recipe - no offsets (optimized): optimized access: the controller arranges the members
	// Simulated PLC - Pump.Speed 12.5 <nil>
}
