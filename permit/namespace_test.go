// SPDX-License-Identifier: MIT

package permit_test

import (
	"errors"
	"testing"

	"github.com/otfabric/go-s7comm/permit"
)

// What a controller makes of the names of a data block with a namespace is not known. For
// package gen they do not matter: classic S7comm has the number.
func TestNamespaceRefused(t *testing.T) {
	const names = "<Namespace>Plant.Hall</Namespace>"
	for of, want := range map[string]string{
		"Mixer":     "the data block Mixer: it has a Namespace",
		"UT_Valve":  "the data block Mixer: its type UT_Valve has a Namespace",
		"UT_Limits": "the data block Mixer: its type UT_Limits has a Namespace", // of a type in a type
	} {
		name := "<Name>" + of + "</Name>"
		in := change(t, line(t), name, name+names)
		refuses(t, []string{"Mixer.Speed"}, in, want)
		if words, err := permit.Marker("Mixer", in...); words != [5]uint32{} || !errors.Is(err, permit.ErrNotWritable) {
			t.Errorf("%s: %x, %v", of, words, err)
		}
		read(t, []string{"Mixer.Speed"}, change(t, line(t), name, name+"<Namespace></Namespace>"))
	}
	in := line(t)
	read(t, []string{"Tank.Level"}, change(t, in, "<Name>UT_Valve</Name>", "<Name>UT_Valve</Name>"+names)) // it does not use that type
	byGen, byPermit := both(t, change(t, in, tank, tank+names), "Tank.Level")
	if byGen != nil || byPermit == nil {
		t.Errorf("gen: %v, permit: %v", byGen, byPermit)
	}
}
