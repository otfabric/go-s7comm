// SPDX-License-Identifier: MIT

package permit_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/permit"
	"github.com/otfabric/go-s7comm/project"
)

// The work for one more value does not grow with the data block. Allocations are counted,
// and not time: every comparison of a name with capitals takes one, and a count is the same
// on a slow machine.
func TestManyValues(t *testing.T) {
	const members = 4000
	var ms strings.Builder
	offsets := make([]string, 0, members+2)
	var names []string
	for i := range members {
		fmt.Fprintf(&ms, `<Member Name="Value%d" Datatype="Int" />`, i)
		offsets = append(offsets, fmt.Sprintf(`"Value%d": "%d.0"`, i, 2*i))
		names = append(names, fmt.Sprintf("Big.Value%d", i))
	}
	marker := func(name string) string {
		s := `<Member Name="` + name + `" Datatype="Array[0..4] of DWord">`
		for i := range 5 {
			s += fmt.Sprintf(`<Subelement Path="%d"><StartValue>0</StartValue></Subelement>`, i)
		}
		return s + "</Member>"
	}
	offsets = append(offsets, fmt.Sprintf(`"BindingMarker": "%d.0", "LayoutMarker": "%d.0"`, 2*members, 2*members+20))
	in := []project.Input{{Name: "Big.xml", Data: []byte(`<Document><SW.Blocks.GlobalDB ID="0"><AttributeList><Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static">` +
		ms.String() + marker("BindingMarker") + marker("LayoutMarker") + `</Section></Sections></Interface>` + standard + `<Name>Big</Name>` + language + `</AttributeList></SW.Blocks.GlobalDB></Document>`)}}
	for i := range 500 { // the reasons for a name that is not there do not grow either
		in = append(in, project.Input{Name: fmt.Sprint(i, ".xml"), Data: fmt.Appendf(nil, `<Document><SW.Blocks.InstanceDB ID="0"><AttributeList><Name>Instance%d</Name></AttributeList></SW.Blocks.InstanceDB></Document>`, i)})
	}
	in = renew(t, in, "Big")
	slices.Reverse(names) // the last ones are the longest way from the start
	m, err := project.ReadManifest(project.Input{Name: "m.json", Data: fmt.Appendf(nil, `{"format": "s7-manifest/1", "source": "a test", "family": "S7-1500", "blocks": {"Big": {"number": 42, "size": %d, "offsets": {%s}}}}`, 2*members+40, strings.Join(offsets, ","))})
	if err != nil {
		t.Fatal(err)
	}
	parsed := func() *project.Project {
		p, err := project.Read(in...)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	words, err := gen.Marker(parsed(), m, "Big")
	if err != nil {
		t.Fatal(err)
	}
	in = enter(t, in, "Big.xml", gen.MarkerName, words)
	p := parsed()
	missing := make([]string, len(names))
	for i := range names {
		missing[i] = fmt.Sprintf("Nothing%d.X", i)
	}
	for of, f := range map[string]func(names []string){
		"permit": func(names []string) {
			if _, err := permit.Read("", names, in...); !errors.Is(err, permit.ErrFingerprint) {
				t.Fatal(err)
			}
		},
		"permit, not there": func(names []string) {
			if _, err := permit.Read("", append([]string{"Big.Value0"}, missing[:len(names)]...), in...); !errors.Is(err, permit.ErrNotWritable) {
				t.Fatal(err)
			}
		},
		"gen": func(names []string) {
			if _, err := gen.Generate(p, m, gen.Options{Writable: names}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		const few, many = 10, 410
		each := (testing.AllocsPerRun(1, func() { f(names[:many]) }) - testing.AllocsPerRun(1, func() { f(names[:few]) })) / (many - few)
		if each > members/10 {
			t.Errorf("%s: %.0f allocations for each more value, with %d members", of, each, members)
		}
		t.Logf("%s: %.0f for each", of, each)
	}
	// Each value is found in the same place as one by one.
	got := read(t, slices.Clone(names[members-50:]), in).Values()
	if len(got) != 50 || got[0].Name() != "Big.Value0" || got[0].Type() != "Int" {
		t.Errorf("%v", got)
	}
}
