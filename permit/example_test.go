// SPDX-License-Identifier: MIT

package permit_test

import (
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/otfabric/go-s7comm/permit"
	"github.com/otfabric/go-s7comm/project"
)

func ExampleRead() {
	// Both are for a person to write here, after a look at the list and the export.
	const fingerprint = "98340a281a86ffd3cca3d1290c6e5c2ab586498abca2744942c2e2bd94a51044"
	writable := []string{"Mixer.Speed", "Mixer.Valve[1].Open"}

	var export []project.Input
	for _, name := range []string{"Mixer.xml", "UT_Valve.xml", "UT_Limits.xml"} {
		data, err := os.ReadFile("testdata/line/" + name)
		if err != nil {
			log.Fatal(err)
		}
		export = append(export, project.Input{Name: name, Data: data})
	}
	p, err := permit.Read(fingerprint, writable, export...)
	if err != nil {
		log.Fatal(err) // every reason, or the fingerprint of another permission
	}
	for _, v := range p.Values() {
		fmt.Println(v.Name(), v.Type())
	}

	// A restricted value in the list refuses all of it.
	_, err = permit.Read(fingerprint, append(writable, "Mixer.Status.Running"), export...)
	fmt.Println(errors.Is(err, permit.ErrNotWritable))
	fmt.Println(err)

	// Output:
	// Mixer.Speed Real
	// Mixer.Valve[1].Open Bool
	// true
	// permit: not writable: Mixer.Status.Running: Mixer.Status: it has ExternalWritable := false
}

func ExampleMarker() {
	data, err := os.ReadFile("testdata/line/Mixer.xml")
	if err != nil {
		log.Fatal(err)
	}
	// Without the types of the data block nothing is known of it.
	_, err = permit.Marker("Mixer", project.Input{Name: "Mixer.xml", Data: data})
	fmt.Println(err)
	// Output:
	// permit: not writable: the data block Mixer: the project has something in it that is not understood: Mixer.xml:21: missing-type: "Mixer" Valve UT_Valve
}
