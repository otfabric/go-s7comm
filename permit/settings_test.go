// SPDX-License-Identifier: MIT

package permit_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/permit"
	"github.com/otfabric/go-s7comm/project"
)

// settings returns what a member says of itself: accessible, visible, writable.
func settings(m permit.Member) string {
	s := ""
	for i, is := range []bool{m.ExternalAccessible(), m.ExternalVisible(), m.ExternalWritable()} {
		if is {
			s += "AVW"[i : i+1]
		} else {
			s += "-"
		}
	}
	return s
}

// The settings are those of the member itself, also of a neighbour, of one in a structure
// and of one in a type. What the export does not say is free.
func TestSettings(t *testing.T) {
	list := func(a, v, w string) string {
		s := "<AttributeList>"
		for i, value := range []string{a, v, w} {
			if value != "" {
				s += `<BooleanAttribute Name="` + []string{"ExternalAccessible", "ExternalVisible", "ExternalWritable"}[i] + `" SystemDefined="true">` + value + "</BooleanAttribute>"
			}
		}
		return s + "</AttributeList>"
	}
	of := func(in []project.Input) map[string]string {
		got := map[string]string{}
		var add func(at string, ms []permit.Member)
		add = func(at string, ms []permit.Member) {
			for _, m := range ms {
				got[at+m.Name()] = settings(m)
				add(at+m.Name()+".", slices.Collect(m.Members()))
			}
		}
		add("", slices.Collect(read(t, []string{"Tank.Row[0]"}, renew(t, in, "Tank")).Blocks()[0].Members()))
		return got
	}
	sample := of(line(t))
	for name, want := range map[string]string{
		"Level": "AVW", "Limits": "AVW", "Limits.High": "AVW", "Limits.Checked": "AV-", "Inner.Deep.Value": "AVW", "Row": "AVW", "BindingMarker": "AV-", "LayoutMarker": "AV-",
	} {
		if sample[name] != want {
			t.Errorf("%s: %q, want %q", name, sample[name], want)
		}
	}
	for _, test := range []struct{ in, want string }{
		{list("true", "true", "true"), "AVW"}, {list("", "", ""), "AVW"}, {list("1", "1", "1"), "AVW"}, {"", "AVW"},
		{list("false", "", ""), "-VW"}, {list("", "false", ""), "A-W"}, {list("", "", "false"), "AV-"}, {list("false", "false", "false"), "---"}, {list("0", "", "0"), "-V-"},
		// What has no setting of a controller beside it does not change these three.
		{no("UserReadOnly", "true"), "AVW"}, {no("HmiReadOnly", "true"), "AVW"}, {no("SetPoint", "true"), "AVW"},
	} {
		got := of(change(t, line(t), level, with(level, test.in)))
		if got["Level"] != test.want || got["Row"] != "AVW" {
			t.Errorf("%s: %q, want %q", test.in, got["Level"], test.want)
		}
	}
	// As an attribute of XML.
	if got := of(change(t, line(t), level, strings.Replace(level, " />", ` ExternalWritable="false" ExternalVisible="0" />`, 1))); got["Level"] != "A--" {
		t.Errorf("%q", got["Level"])
	}
	// No inheritance: the structure says it, and what lies in it does not.
	if got := of(change(t, line(t), inner, with(inner, list("false", "", "false")))); got["Inner"] != "-V-" || got["Inner.Deep"] != "AVW" || got["Inner.Deep.Value"] != "AVW" {
		t.Errorf("%v", got)
	}
	// Nor from the use of a type to its members.
	if got := of(change(t, line(t), limits, with(limits, list("", "", "false")))); got["Limits"] != "AV-" || got["Limits.High"] != "AVW" {
		t.Errorf("%v", got)
	}
	if got := settings(permit.Member{}); got != "---" {
		t.Errorf("the zero Member: %q", got)
	}
}

// A setting that is neither true nor false refuses the data block, also when a neighbour of
// the value has it: nobody can compare it with a controller.
func TestUnclearSetting(t *testing.T) {
	for _, name := range []string{"ExternalAccessible", "ExternalVisible", "ExternalWritable", "UserReadOnly"} {
		for _, value := range []string{"maybe", "", "TRUE", "2"} {
			for _, in := range []string{
				with(level, no(name, value)),
				with(level, strings.ReplaceAll(no(name, value), "Boolean", "String")),
				strings.Replace(level, " />", fmt.Sprintf(` %s="%s" />`, name, value), 1),
			} {
				for at, text := range map[string]string{level: in, high: strings.NewReplacer(`"Level"`, `"High"`, `"Int"`, `"Real"`).Replace(in)} {
					t.Run(name, func(t *testing.T) { sameReason(t, change(t, line(t), at, text), "Tank.Row[0]", "not understood") })
				}
			}
		}
	}
}
