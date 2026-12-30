// SPDX-License-Identifier: MIT

package gen_test

import (
	"fmt"
	"log"

	"github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/project"
)

func ExampleGenerate() {
	p, err := project.Read(project.Input{Name: "pump.db", Data: []byte(`DATA_BLOCK "Pump"
{ S7_Optimized_Access := 'FALSE' }
STRUCT
  Speed : Real;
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
	m, err := project.ReadManifest(project.Input{Name: "plant.json", Data: []byte(
		`{"format": "s7-manifest/1", "source": "project tree", "family": "S7-1500", "blocks": {"Pump": {"number": 12}}}`)})
	if err != nil {
		log.Fatal(err)
	}
	code, err := gen.Generate(p, m, gen.Options{Package: "plant"})
	if err != nil {
		log.Fatal(err)
	}
	for _, v := range code.Values {
		fmt.Println(v.Go, v.State)
	}
	for _, o := range code.Omitted {
		fmt.Println(o.Name, "-", o.Why)
	}
	// Output:
	// Pump computed
	// PumpSpeed computed
	// PumpRunning computed
	// Recipe - no offsets (optimized): optimized access: the controller arranges the members
}
