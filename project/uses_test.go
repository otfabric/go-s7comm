// SPDX-License-Identifier: MIT

package project_test

import (
	"encoding/xml"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

// Where a type is used, an XML file can list its members again. A list that is not that of
// the type is an issue of the data block or type with the use, and changes nothing else.
func TestUses(t *testing.T) {
	member := func(name, typ, in string) string {
		return `<Member Name="` + name + `" Datatype="` + typ + `">` + in + "</Member>"
	}
	listed := func(ms ...string) string {
		return `<Sections><Section Name="None">` + strings.Join(ms, "") + "</Section></Sections>"
	}
	const u, v = "&quot;U&quot;", "&quot;V&quot;"
	a, b, c := member("a", "Array[0..MAX] of Int", ""), member("b", "Struct", member("s", "String[LEN]", "")+member("t", "TOD", "")), member("c", "Array[0..1] of "+v, "")
	differs := func(at, of, from string) []string {
		return []string{"B " + at + ": other-type: " + of + ` has other members where it is used, from "` + from + `" on`}
	}
	for name, test := range map[string]struct {
		in   string
		want []string
	}{
		"no list":                   {member("m", u, ""), nil},
		"an empty list":             {member("m", u, listed()), nil},
		"the same":                  {member("m", u, listed(a, b, c)), nil},
		"the same, of an array":     {member("m", "Array[1..2] of "+u, listed(a, b, c)), nil},
		"numbers for constants":     {member("m", u, listed(member("a", "Array[0..3] of Int", ""), member("b", "Struct", member("s", "String[9]", "")+member("t", "Time_Of_Day", "")), c)), nil},
		"a type in it, the same":    {member("m", u, listed(a, b, member("c", "Array[0..1] of &quot;v&quot;", listed(member("x", "Int", ""))))), nil},
		"another name":              {member("m", u, listed(member("a1", "Array[0..3] of Int", ""), b, c)), differs("m", "U", "a1")},
		"a name in lower case":      {member("m", u, listed(a, member("B", "Struct", member("s", "String[9]", "")+member("t", "TOD", "")), c)), differs("m", "U", "B")},
		"another type":              {member("m", u, listed(member("a", "Array[0..3] of Word", ""), b, c)), differs("m", "U", "a")},
		"another PLC data type":     {member("m", u, listed(a, b, member("c", "Array[0..1] of &quot;W&quot;", ""))), differs("m", "U", "c")},
		"no array":                  {member("m", u, listed(member("a", "Int", ""), b, c)), differs("m", "U", "a")},
		"another limit":             {member("m", u, listed(member("a", "Array[0..2] of Int", ""), b, c)), differs("m", "U", "a")},
		"another constant":          {member("m", u, listed(member("a", "Array[0..LEN] of Int", ""), b, c)), differs("m", "U", "a")},
		"another length":            {member("m", u, listed(a, member("b", "Struct", member("s", "String[8]", "")+member("t", "TOD", "")), c)), differs("m", "U", "b")},
		"in a structure":            {member("m", u, listed(a, member("b", "Struct", member("s", "String[9]", "")), c)), differs("m", "U", "b")},
		"no structure":              {member("m", u, listed(a, member("b", "Int", ""), c)), differs("m", "U", "b")},
		"another order":             {member("m", u, listed(b, a, c)), differs("m", "U", "b")},
		"one more":                  {member("m", u, listed(a, b, c, member("d", "Int", ""))), differs("m", "U", "d")},
		"one less":                  {member("m", u, listed(a, b)), differs("m", "U", "c")},
		"a type in it":              {member("m", u, listed(a, b, member("c", "Array[0..1] of "+v, listed(member("x", "DInt", ""))))), differs("m.c", "V", "x")},
		"in a structure of a block": {member("g", "Struct", member("m", v, listed(member("y", "Int", "")))), differs("g.m", "V", "y")},
		"two lists of two types":    {member("m", v, listed(member("y", "Int", ""))) + member("n", v, listed(member("z", "Int", ""))), append(differs("m", "V", "y"), differs("n", "V", "z")...)},
		"of a value":                {member("m", "Int", listed(member("x", "Int", ""))), []string{"B m: left-out: Sections, which only a PLC data type has"}},
		"of a type with a text":     {member("m", "DTL", listed(member("YEAR", "UInt", ""))), []string{"B m: left-out: Sections, which only a PLC data type has"}},
		"of a structure":            {member("m", "Struct", listed(member("x", "Int", ""))+member("x", "Int", "")), []string{"B m: left-out: Sections, which only a PLC data type has"}},
		"of a structure in a list":  {member("m", u, listed(a, member("b", "Struct", member("s", "String[9]", listed(member("x", "Int", "")))+member("t", "TOD", "")), c)), []string{"B m.b.s: left-out: Sections, which only a PLC data type has"}},
		"of the controller":         {member("m", "IEC_TIMER", listed(member("x", "Int", ""))), []string{"B m: system-type: IEC_TIMER"}},
		"of no type at all":         {member("m", "&quot;X&quot;", listed(member("x", "Int", ""))), []string{"B m: missing-type: X"}},
	} {
		in := []project.Input{xmlInput("b.xml", xmlBlockWith("B", test.in, "")), xmlInput("u.xml", xmlType("U", a+b+c)), xmlInput("v.xml", xmlType("V", member("x", "Int", ""))), xmlInput("w.xml", xmlType("W", member("x", "Int", ""))),
			xmlInput("c.xml", xmlTags("T", xmlConstant("MAX", "Int", "3")+xmlConstant("LEN", "Int", "9")))}
		if got := issues(read(t, in...)); !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
	// A type uses another one, which comes later.
	p := read(t, xmlInput("a.xml", xmlType("A", member("m", v, listed(member("y", "Int", "")))+member("n", v, listed(member("x", "Int", ""))))), xmlInput("v.xml", xmlType("V", member("x", "Int", ""))))
	if got := issues(p); !slices.Equal(got, []string{`A m: other-type: V has other members where it is used, from "y" on`}) {
		t.Errorf("%q", got)
	}
	// Limits and lengths whose constants nobody has are compared as they are written.
	d := member("d", "Array[0..NO] of Int", "") + member("e", "String[NO]", "")
	for _, test := range []struct {
		listed string
		want   int
	}{{d, 0}, {strings.Replace(d, "0..NO", "0..7", 1), 1}, {strings.Replace(d, "[NO]", "[7]", 1), 1}, {strings.Replace(d, "[NO]", "", 1), 1}, {strings.Replace(d, "[NO]", "[OTHER]", 1), 1}, {strings.Replace(d, "0..NO", "0..OTHER", 1), 1}} {
		p := read(t, xmlInput("d.xml", xmlType("D", d)+xmlBlock(member("m", "&quot;D&quot;", listed(test.listed)))))
		n := 0
		for _, i := range p.Issues {
			if i.Reason == project.ReasonOtherType {
				n++
			}
		}
		if n != test.want {
			t.Errorf("%s: %v", test.listed, p.Issues)
		}
	}
	// A constant with a value that no string can have.
	p = read(t, xmlInput("d.xml", xmlTags("T", xmlConstant("HUGE", "Int", "300"))+xmlType("D", member("e", "String[HUGE]", ""))+xmlBlock(member("m", "&quot;D&quot;", listed(member("e", "String[HUGE]", ""))))))
	if got := issues(p); !slices.Equal(got, []string{"D e: constant: String[HUGE]"}) {
		t.Errorf("%q", got)
	}
	// A list for a named value type, which has no members, also in the list of another type.
	p = read(t, text("TYPE N : Int ( A := 1 ); END_TYPE"), xmlInput("b.xml", xmlType("D", member("n", "&quot;N&quot;", ""))+xmlBlock(member("m", "&quot;D&quot;", listed(member("n", "&quot;N&quot;", listed(member("x", "Int", ""))))))))
	if got := issues(p); !slices.Equal(got, []string{"B m.n: left-out: Sections, which only a PLC data type has"}) {
		t.Errorf("%q", got)
	}
	p = read(t, text("TYPE N : Int ( A := 1 ); END_TYPE"), xmlInput("b.xml", xmlBlock(member("m", "&quot;N&quot;", listed(member("x", "Int", ""))))))
	if got := issues(p); !slices.Equal(got, []string{"B m: left-out: Sections, which only a PLC data type has"}) {
		t.Errorf("%q", got)
	}
}

// The lists in the exports of real projects are those of the types.
func TestUsesOfExports(t *testing.T) {
	names, err := filepath.Glob(exportsDir + "/*/*.xml")
	if err != nil || len(names) == 0 {
		t.Fatal(names, err)
	}
	folders := map[string][]project.Input{}
	lists := 0
	for _, name := range names {
		f := input(t, "", name)
		folders[filepath.Dir(name)] = append(folders[filepath.Dir(name)], f)
		lists += listsIn(t, string(f.Data))
	}
	for folder, in := range folders {
		for _, i := range read(t, in...).Issues {
			if i.Reason == project.ReasonOtherType || strings.HasPrefix(i.Text, "Sections") {
				t.Errorf("%s: %s", folder, i)
			}
		}
	}
	// One is of a timer, one of a type that is in no file, and 24 are compared.
	if lists != 26 {
		t.Errorf("%d lists, want 26", lists)
	}
}

// listsIn counts the Sections in a Member.
func listsIn(t *testing.T, text string) (n int) {
	t.Helper()
	var in []string
	for d := xml.NewDecoder(strings.NewReader(text)); ; {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return n
		}
		if err != nil {
			t.Fatal(err)
		}
		switch e := token.(type) {
		case xml.StartElement:
			if e.Name.Local == "Sections" && in[len(in)-1] == "Member" {
				n++
			}
			in = append(in, e.Name.Local)
		case xml.EndElement:
			in = in[:len(in)-1]
		}
	}
}

// The paths of members in the issues have a limit, also those of what a use lists: a long
// name that many members lie in is in each of them.
func TestUsesWithin(t *testing.T) {
	member := func(name, typ, in string) string {
		return `<Member Name="` + name + `" Datatype="` + typ + `">` + in + "</Member>"
	}
	listed := func(in string) string {
		return `<Sections><Section Name="None">` + in + "</Section></Sections>"
	}
	const v, u, many = "&quot;V&quot;", "&quot;U&quot;", 40
	var wrong, right strings.Builder
	for i := range many {
		name := "m" + strconv.Itoa(i)
		wrong.WriteString(member(name, v, listed(member("y", "Int", ""))))
		right.WriteString(member(name, v, ""))
	}
	long := strings.Repeat("x", 1000)
	types := xmlType("V", member("x", "Int", ""))
	for name, in := range map[string]project.Input{
		"a data block":              xmlInput("x.xml", types+xmlBlockWith("B", member(long, "Struct", wrong.String()), "")),
		"a type":                    xmlInput("x.xml", types+xmlType("U", member(long, "Struct", wrong.String()))),
		"types in what a use lists": xmlInput("x.xml", types+xmlType("U", right.String())+xmlBlockWith("B", member(long, u, listed(wrong.String())), "")),
	} {
		if got := len(read(t, in).Issues); got != many {
			t.Errorf("%s: %d issues, want %d", name, got, many)
		}
		if p, err := project.ReadWithin(len(in.Data), 1<<20, in); p != nil || !errors.Is(err, project.ErrLimit) || !strings.Contains(err.Error(), "bytes of issues") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Whatever is left out counts as a part, so there is a number of parts from which on a
// source is read, and below it is refused.
func TestLeftOutWithin(t *testing.T) {
	for name, in := range map[string]project.Input{
		"named values that are not understood": text("TYPE Other : Int ( A := ); u : Int; w : Int; END_TYPE"),
		"a restriction that is no Boolean":     xmlInput("x.xml", xmlBlockWith("B", `<Member Name="a" Datatype="Int" ExternalWritable="maybe" />`, "")),
	} {
		if len(read(t, in).Issues) == 0 {
			t.Errorf("%s: no issue", name)
		}
		for most := 0; ; most++ {
			p, err := project.ReadWithin(1<<20, most, in)
			if err == nil {
				if most < 2 {
					t.Errorf("%s: read with %d parts", name, most)
				}
				break
			}
			if p != nil || !errors.Is(err, project.ErrLimit) || most > 50 {
				t.Fatalf("%s: %d parts: %v", name, most, err)
			}
		}
	}
}
