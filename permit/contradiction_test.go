// SPDX-License-Identifier: MIT

package permit_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/permit"
	"github.com/otfabric/go-s7comm/project"
)

// sameReason asks both packages for a value of Tank. want is "" when both permit it.
func sameReason(t *testing.T, in []project.Input, value, want string) {
	t.Helper()
	byGen, byPermit := both(t, in, value)
	if want == "" {
		if byGen != nil || byPermit != nil {
			t.Errorf("refused: gen: %v\npermit: %v", byGen, byPermit)
		}
		return
	}
	for _, err := range []error{byGen, byPermit} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	if byGen != nil && byPermit != nil && strings.TrimPrefix(byGen.Error(), "gen: ") != strings.TrimPrefix(byPermit.Error(), "permit: ") {
		t.Errorf("two reasons for one thing:\n%v\n%v", byGen, byPermit)
	}
}

// A second document says something else of a data block, in a kind that package project
// leaves out. Which of the two is right is not known, and one can be a safety block.
func TestContradictionRefused(t *testing.T) {
	object := func(kind, attributes string) project.Input {
		return project.Input{Name: "second.xml", Data: []byte("<Document><" + kind + ` ID="0"><AttributeList>` + attributes + "</AttributeList></" + kind + "></Document>")}
	}
	const safety = "<ProgrammingLanguage>F_DB</ProgrammingLanguage>"
	for name, test := range map[string]struct {
		second project.Input
		want   string // "" when it says nothing of Tank
	}{
		"an instance":             {object("SW.Blocks.InstanceDB", "<Name>Tank</Name><Number>42</Number>"+safety), "SW.Blocks.InstanceDB with this name"},
		"an array":                {object("SW.Blocks.ArrayDB", "<Name>TANK</Name><Number>50</Number>"), "SW.Blocks.ArrayDB with this name"},
		"a function block":        {object("SW.Blocks.FB", "<Name>Tank</Name><Number>50</Number>"), "SW.Blocks.FB with this name"},
		"a kind nobody knows":     {object("SW.Blocks.NewDB", "<Name>Tank</Name>"), "SW.Blocks.NewDB with this name"},
		"the number":              {object("SW.Blocks.InstanceDB", "<Name>Other</Name><Number>42</Number>"+safety), `42, and SW.Blocks.InstanceDB "Other"`},
		"no name":                 {object("SW.Blocks.InstanceDB", safety), "without one name"},
		"a named value type":      {object("SW.Types.PlcNamedType", "<Name>UT_Limits</Name>"), "SW.Types.PlcNamedType with this name"},
		"another data block":      {object("SW.Blocks.InstanceDB", "<Name>Other</Name><Number>50</Number>"+safety), ""},
		"a function block, by it": {object("SW.Blocks.FB", "<Name>Other</Name><Number>42</Number>"), ""},
		"a type not in it":        {object("SW.Types.PlcNamedType", "<Name>UT_Valve</Name>"), ""},
	} {
		t.Run(name, func(t *testing.T) { sameReason(t, append(line(t), test.second), "Tank.Level", test.want) })
	}
	// What was found: the same list with the same fingerprint was still permitted.
	in, names := line(t), []string{"Mixer.Valve[1].Open"}
	print := fingerprint(t, names, in)
	if _, err := permit.Read(print, names, in...); err != nil {
		t.Fatal(err)
	}
	in = append(in, object("SW.Blocks.InstanceDB", "<Name>Mixer</Name><Number>41</Number>"+safety))
	if p, err := permit.Read(print, names, in...); p != nil || !errors.Is(err, permit.ErrNotWritable) {
		t.Errorf("%v, %v", p, err)
	}
	if words, err := permit.Marker("Mixer", in...); words != [5]uint32{} || !errors.Is(err, permit.ErrNotWritable) {
		t.Errorf("%x, %v", words, err)
	}
}
