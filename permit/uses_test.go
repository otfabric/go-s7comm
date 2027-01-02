// SPDX-License-Identifier: MIT

package permit_test

import (
	"strings"
	"testing"
)

// A data block lists the members of a type in another way than the file of the type: that
// one is older, and may lack a restriction.
func TestOtherTypeRefused(t *testing.T) {
	member := func(name, typ, in string) string {
		return `<Member Name="` + name + `" Datatype="` + typ + `">` + in + "</Member>"
	}
	listed := func(ms ...string) string {
		return `<Sections><Section Name="None">` + strings.Join(ms, "") + "</Section></Sections>"
	}
	h, l, c := member("High", "Real", ""), member("Low", "Real", ""), member("Checked", "Bool", "")
	for name, test := range map[string]struct{ in, want string }{
		"the same":       {listed(h, l, c), ""},
		"no list":        {"", ""},
		"another name":   {listed(h, member("Lower", "Real", ""), c), `from "Lower" on`},
		"another type":   {listed(h, member("Low", "Int", ""), c), `from "Low" on`},
		"an array":       {listed(h, member("Low", "Array[0..1] of Real", ""), c), `from "Low" on`},
		"another order":  {listed(l, h, c), `from "Low" on`},
		"one more":       {listed(h, l, c, member("Locked", "Bool", "")), `from "Locked" on`},
		"one less":       {listed(h, l), `from "Checked" on`},
		"what is no use": {listed(h, member("Low", "Real", listed(h)), c), "Sections, which only a PLC data type has"},
	} {
		t.Run(name, func(t *testing.T) {
			sameReason(t, change(t, line(t), limits, with(limits, test.in)), "Tank.Level", test.want)
		})
	}
	// In the use of another type. The type that has it is read from its own file, or the data
	// block lists all of it.
	const position = `<Member Name="Position" Datatype="&quot;UT_Limits&quot;" />`
	refuses(t, []string{"Mixer.Speed"}, change(t, line(t), position, with(position, listed(h, l))), `"UT_Valve" Position UT_Limits has other members`)
	const valve = `<Member Name="Valve" Datatype="Array[1..2] of &quot;UT_Valve&quot;" />`
	all := func(in string) string {
		return with(valve, listed(member("Open", "Bool", ""), with(position, in), member("Steps", "Array[-1..1] of &quot;UT_Limits&quot;", ""), member("Label", "WString[12]", "")))
	}
	in := change(t, line(t), valve, all(listed(h, l)))
	refuses(t, []string{"Mixer.Speed"}, in, `"Mixer" Valve.Position UT_Limits has other members`)
	read(t, []string{"Mixer.Speed"}, change(t, line(t), valve, all(listed(h, l, c))))
}
