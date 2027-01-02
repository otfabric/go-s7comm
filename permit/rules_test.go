// SPDX-License-Identifier: MIT

package permit_test

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/permit"
	"github.com/otfabric/go-s7comm/project"
)

const (
	level    = `<Member Name="Level" Datatype="Int" />`
	limits   = `<Member Name="Limits" Datatype="&quot;UT_Limits&quot;" />`
	inner    = `<Member Name="Inner" Datatype="Struct">`
	deep     = `<Member Name="Deep" Datatype="Struct">`
	value    = `<Member Name="Value" Datatype="Int" />`
	row      = `<Member Name="Row" Datatype="Array[0..1] of Int" />`
	high     = `<Member Name="High" Datatype="Real" />`
	standard = "<MemoryLayout>Standard</MemoryLayout>"
	tank     = "<Name>Tank</Name>"
	theType  = "<Name>UT_Limits</Name>"
	// language with what comes before it: both data blocks have it.
	language = "<Number>42</Number>\n      <ProgrammingLanguage>DB</ProgrammingLanguage>"
)

func no(name, value string) string {
	return `<AttributeList><BooleanAttribute Name="` + name + `">` + value + `</BooleanAttribute></AttributeList>`
}

// with puts something into a member that has nothing in it, or at the start of one.
func with(member, in string) string {
	if m, empty := strings.CutSuffix(member, " />"); empty {
		return m + ">" + in + "</Member>"
	}
	return member + in
}

func manifest(t testing.TB) *project.Manifest {
	t.Helper()
	m, err := project.ReadManifest(project.Input{Name: "manifest.json", Data: file(t, "testdata/line/manifest.json")})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// both asks packages gen and permit for the same values of Tank, each with the right
// marker when the data block can have one.
func both(t testing.TB, in []project.Input, names ...string) (byGen, byPermit error) {
	t.Helper()
	m := manifest(t)
	in = renew(t, in, "Tank")
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	if words, err := gen.Marker(p, m, "Tank"); err == nil {
		in = enter(t, in, "Tank.xml", gen.MarkerName, words)
	}
	if p, err = project.Read(in...); err != nil {
		t.Fatal(err)
	}
	code, byGen := gen.Generate(p, m, gen.Options{Names: []string{"Tank"}, Writable: names})
	if (code == nil) != (byGen != nil) {
		t.Fatal("code and an error")
	}
	_, byPermit = permit.Read("", names, in...)
	if !errors.Is(byPermit, permit.ErrNotWritable) {
		byPermit = nil // it shows the fingerprint, so nothing else is wrong
		read(t, names, in)
	}
	return byGen, byPermit
}

// Each refusal of ADR 0004 that does not depend on offsets is one of both packages, in the
// same words.
func TestBothRefuse(t *testing.T) {
	const db = "<Number>42</Number>\n      "
	type test struct {
		from, to string
		name     string // of the value, Tank.Level when it is empty
		want     string
	}
	tests := map[string]test{
		"nothing":                      {},
		"allowed in words":             {from: level, to: with(level, no("ExternalWritable", "true"))},
		"of a neighbour":               {from: row, to: with(row, no("ExternalWritable", "false"))},
		"the value":                    {from: level, to: with(level, no("ExternalWritable", "false")), want: "ExternalWritable := false"},
		"the value, as a number":       {from: level, to: with(level, no("ExternalWritable", "0")), want: "ExternalWritable := false"},
		"the value, not accessible":    {from: level, to: with(level, no("ExternalAccessible", "false")), want: "ExternalAccessible"},
		"the value, not visible":       {from: level, to: strings.Replace(level, " />", ` ExternalVisible="false" />`, 1), want: "ExternalVisible"},
		"the value, for users":         {from: level, to: with(level, no("UserReadOnly", "true")), want: "UserReadOnly"},
		"the value, for HMI":           {from: level, to: with(level, no("HmiReadOnly", "true")), want: "HmiReadOnly"},
		"the value, for code":          {from: level, to: with(level, no("CodeReadOnly", "true")), want: "CodeReadOnly"},
		"the structure":                {from: deep, to: with(deep, no("ExternalWritable", "false")), name: "Tank.Inner.Deep.Value", want: "Tank.Inner.Deep: it has ExternalWritable"},
		"the structure around that":    {from: inner, to: with(inner, no("ExternalWritable", "false")), name: "Tank.Inner.Deep.Value", want: "Tank.Inner: it has ExternalWritable"},
		"the array":                    {from: row, to: with(row, no("UserReadOnly", "true")), name: "Tank.Row[1]", want: "Tank.Row: it has UserReadOnly"},
		"an element":                   {from: row, to: with(row, `<Subelement Path="0">`+no("ExternalWritable", "false")+`</Subelement>`), want: "not understood"},
		"the use of a type":            {from: limits, to: with(limits, no("ExternalWritable", "false")), name: "Tank.Limits.High", want: "Tank.Limits: it has"},
		"a member of a type":           {from: high, to: with(high, no("ExternalWritable", "false")), name: "Tank.Limits.High", want: "Tank.Limits.High: it has"},
		"a member where it is used":    {from: limits, to: with(limits, `<Sections><Section Name="None"><Member Name="High" Datatype="Real" ExternalWritable="false" /><Member Name="Low" Datatype="Real" /><Member Name="Checked" Datatype="Bool" /></Section></Sections>`), want: "only here: ExternalWritable := 'false'"},
		"a type":                       {from: theType, to: theType + "<IsWriteProtectedInAS>true</IsWriteProtectedInAS>", name: "Tank.Limits.High", want: "its type UT_Limits: it has IsWriteProtectedInAS"},
		"the data block":               {from: tank, to: tank + "<IsWriteProtectedInAS>true</IsWriteProtectedInAS>", want: "the data block Tank: it has IsWriteProtectedInAS := true"},
		"the data block, only loaded":  {from: tank, to: tank + "<IsOnlyStoredInLoadMemory>true</IsOnlyStoredInLoadMemory>", want: "the data block Tank: it has IsOnlyStoredInLoadMemory"},
		"a safety block":               {from: language, to: db + "<ProgrammingLanguage>F_DB</ProgrammingLanguage>", want: "the data block Tank: it has ProgrammingLanguage := F_DB"},
		"another language":             {from: language, to: db + "<ProgrammingLanguage>Motion_DB</ProgrammingLanguage>", want: "ProgrammingLanguage := Motion_DB"},
		"a language in lower case":     {from: language, to: db + "<ProgrammingLanguage>db</ProgrammingLanguage>", want: "only DB is known"},
		"a language with a blank":      {from: language, to: db + "<ProgrammingLanguage>DB </ProgrammingLanguage>", want: "only DB is known"},
		"an empty language":            {from: language, to: db + "<ProgrammingLanguage></ProgrammingLanguage>", want: "nothing says that it is no part of a safety program"},
		"no language":                  {from: language, to: db, want: "nothing says that it is no part of a safety program"},
		"two languages":                {from: language, to: language + "<ProgrammingLanguage>F_DB</ProgrammingLanguage>", want: "F_DB"},
		"two languages, DB last":       {from: language, to: db + "<ProgrammingLanguage>F_DB</ProgrammingLanguage><ProgrammingLanguage>DB</ProgrammingLanguage>", want: "F_DB"},
		"DB twice":                     {from: language, to: language + "<ProgrammingLanguage>DB</ProgrammingLanguage>", want: "a second ProgrammingLanguage"},
		"something not known":          {from: tank, to: tank + "<IsLockedForOthers>true</IsLockedForOthers>", want: "not understood"},
		"not known, in a value":        {from: row, to: with(row, no("LockedForOthers", "true")), want: "not understood"},
		"not known, in a type":         {from: high, to: with(high, no("LockedForOthers", "true")), want: "not understood"},
		"not known, in the whole file": {from: "<Document>\n  <Engineering version=\"V18\" />\n  <SW.Blocks.GlobalDB ID=\"0\">\n    <AttributeList>\n      <Interface><Sections xmlns=\"http://www.siemens.com/automation/Openness/SW/Interface/v5\">\n  <Section Name=\"Static\">\n    " + level, to: "<Document Locked=\"true\">\n  <Engineering version=\"V18\" />\n  <SW.Blocks.GlobalDB ID=\"0\">\n    <AttributeList>\n      <Interface><Sections xmlns=\"http://www.siemens.com/automation/Openness/SW/Interface/v5\">\n  <Section Name=\"Static\">\n    " + level, want: "not understood"},
		"the name of another block":    {from: tank, to: "<Name>Tank1</Name>", want: "the project has no such data block"},
	}
	in := line(t)
	for name, want := range map[string]string{
		"Tank": "a whole data block", "Tank.Row": "an array: only one value", "Tank.Inner": "a structure: only one value", "Tank.Limits": "a structure: only one value",
		"Tank.Name": "values of type String[4] are not written", "Tank.LayoutMarker[1]": "it is the marker", "Tank.LayoutMarker": "it is the marker",
		"Tank.Level[0]": "an index for what is no array", "Tank.Row[2]": "2 is not in 0..1", "Tank.Row.x": "without the index", "Tank.Flow": "there is no member Flow",
		"Tank.Limits.Checked": "ExternalWritable", "Tank.*": "there is no member *", "Tank.Row[*]": "this is not the name of a value", "Pump.Level": "the project has no such data block",
	} {
		tests["the name "+name] = test{name: name, want: want}
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			files := in
			if test.from != "" {
				files = change(t, in, test.from, test.to)
			}
			if test.name == "" {
				test.name = "Tank.Level"
			}
			if name == "the name of another block" { // then gen has nothing to make code for
				p, err := project.Read(files...)
				if err != nil {
					t.Fatal(err)
				}
				_, err = gen.Generate(p, nil, gen.Options{Writable: []string{test.name}})
				if !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), test.want) {
					t.Errorf("gen: %v", err)
				}
				refuses(t, []string{test.name}, files, test.want)
				return
			}
			byGen, byPermit := both(t, files, test.name)
			if test.want == "" {
				if byGen != nil || byPermit != nil {
					t.Errorf("refused: gen: %v\npermit: %v", byGen, byPermit)
				}
				return
			}
			if !errors.Is(byGen, gen.ErrNotWritable) || !strings.Contains(byGen.Error(), test.want) {
				t.Errorf("gen: %v, want %q", byGen, test.want)
			}
			if byPermit == nil || !strings.Contains(byPermit.Error(), test.want) {
				t.Errorf("permit: %v, want %q", byPermit, test.want)
			}
			if byGen != nil && byPermit != nil && strings.TrimPrefix(byGen.Error(), "gen: ") != strings.TrimPrefix(byPermit.Error(), "permit: ") {
				t.Errorf("two reasons for one thing:\n%v\n%v", byGen, byPermit)
			}
		})
	}
	// A value that is there twice, in the same words too.
	byGen, byPermit := both(t, in, "Tank.Level", "tank.level")
	if byGen == nil || byPermit == nil || byGen.Error() != "gen: not writable: tank.level: it is there twice" || byPermit.Error() != "permit: not writable: tank.level: it is there twice" {
		t.Errorf("%v\n%v", byGen, byPermit)
	}
}

// What permit refuses a data block for, and whether Marker has values for it then. It has
// them only when nothing but the values is wrong.
func TestRefusedBlocks(t *testing.T) {
	const (
		member = `<Member Name="BindingMarker" Datatype="Array[0..4] of DWord">`
		hold   = `<Member Name="Hold" Datatype="Time">`
	)
	whole := line(t)
	in := slices.DeleteFunc(slices.Clone(whole), func(f project.Input) bool { return f.Name == "Tank.xml" }) // it has the same texts
	wordOf := func(i int) string { return "16#" + strings.ToUpper(worked(t).Blocks["Mixer"].Marker[i]) }
	for name, test := range map[string]struct {
		from, to, want string
		values         bool
	}{
		"no number":                  {"<Number>41</Number>", "", "it has no number", false},
		"no access":                  {"<MemoryLayout>Optimized</MemoryLayout>", "", "does not say which access", false},
		"another access":             {"<MemoryLayout>Optimized</MemoryLayout>", "<MemoryLayout>Other</MemoryLayout>", "does not say which access", false},
		"protected":                  {"<Number>41</Number>", "<Number>41</Number><IsKnowHowProtected>true</IsKnowHowProtected>", "it has IsKnowHowProtected := true", false},
		"a timer":                    {hold, `<Member Name="Pause" Datatype="IEC_TIMER" />` + hold, "system-type", false},
		"another timer":              {hold, `<Member Name="Pause" Datatype="TON_TIME" />` + hold, "system-type", false},
		"a counter":                  {hold, `<Member Name="Pause" Datatype="IEC_COUNTER" />` + hold, "system-type", false},
		"a Variant":                  {hold, `<Member Name="Any" Datatype="Variant" />` + hold, "not understood", false},
		"a type that is not there":   {hold, `<Member Name="Pump" Datatype="&quot;UT_Pump&quot;" />` + hold, "missing-type", false},
		"limits that are not known":  {hold, `<Member Name="Row" Datatype="Array[0..&quot;MAX&quot;] of Int" />` + hold, "not understood", false},
		"a length that is not known": {hold, `<Member Name="Text" Datatype="String[&quot;MAX&quot;]" />` + hold, "not understood", false},
		"no member":                  {`Name="BindingMarker"`, `Name="Binding"`, "no member BindingMarker : Array[0..4] of DWord", false},
		"another way to write it":    {`Name="BindingMarker"`, `Name="bindingmarker"`, "no member BindingMarker", false},
		"only the classic one":       {`Name="BindingMarker"`, `Name="LayoutMarker"`, "no member BindingMarker", false},
		"too short":                  {member, `<Member Name="BindingMarker" Datatype="Array[0..3] of DWord">`, "not understood", false},
		"too long":                   {member, `<Member Name="BindingMarker" Datatype="Array[0..5] of DWord">`, "no member BindingMarker", false},
		"counts from one":            {member, `<Member Name="BindingMarker" Datatype="Array[1..5] of DWord">`, "not understood", false},
		"another type":               {member, `<Member Name="BindingMarker" Datatype="Array[0..4] of UDInt">`, "no member BindingMarker", false},
		"in a structure":             {member, `<Member Name="M" Datatype="Struct">` + member, "no member BindingMarker", false},
		"stale, the first word":      {wordOf(0), "16#53375002", "Its start values have to be " + wordOf(0) + ", " + wordOf(1), true},
		"stale, the second word":     {wordOf(1), "16#00000000", "Its start values have to be " + wordOf(0) + ", " + wordOf(1), true},
		"stale, the last word":       {wordOf(4), wordOf(4)[:10] + "1", "Its start values have to be " + wordOf(0) + ", " + wordOf(1), true},
		"no value":                   {"<StartValue>" + wordOf(2) + "</StartValue>", "", "Its start values have to be " + wordOf(0), true},
		"no number in a word":        {wordOf(3), "x", "Its start values have to be " + wordOf(0), true},
		"a new member":               {hold, `<Member Name="New" Datatype="Int" />` + hold, "Its start values have to be " + wordOf(0), true},
	} {
		t.Run(name, func(t *testing.T) {
			files := change(t, in, test.from, test.to)
			if name == "in a structure" {
				files = change(t, files, `<Member Name="Valve"`, `</Member><Member Name="Valve"`)
			}
			p, err := permit.Read("", []string{"Mixer.Speed"}, files...)
			if p != nil || !errors.Is(err, permit.ErrNotWritable) || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "the data block Mixer: ") {
				t.Errorf("%v, %v, want %q", p, err, test.want)
			}
			words, err := permit.Marker("Mixer", files...)
			if (err == nil) != test.values || (words != [5]uint32{}) != test.values || err != nil && !errors.Is(err, permit.ErrNotWritable) {
				t.Errorf("Marker: %x, %v", words, err)
			}
		})
	}
	// A safety block, and one that is restricted, get no values either.
	for _, to := range []string{"<Number>42</Number><ProgrammingLanguage>F_DB</ProgrammingLanguage>", "<Number>42</Number>", language + "<IsWriteProtectedInAS>true</IsWriteProtectedInAS>"} {
		if words, err := permit.Marker("Tank", change(t, whole, language, to)...); words != [5]uint32{} || !errors.Is(err, permit.ErrNotWritable) {
			t.Errorf("%s: %x, %v", to, words, err)
		}
	}
	// What is wrong with a data block is there once, and not for each of its values.
	_, err := permit.Read("", []string{"Mixer.Speed", "Mixer.Hold", "Tank.Level"}, change(t, whole, "<Number>41</Number>", "")...)
	if err == nil || err.Error() != "permit: not writable: the data block Mixer: it has no number" {
		t.Errorf("%v", err)
	}
}

// Start values that are written in another way are the same.
func TestEnteredMarker(t *testing.T) {
	in := line(t)
	w := strings.ToUpper(worked(t).Blocks["Mixer"].Marker[1])
	for _, to := range []string{"16#" + w[:4] + "_" + w[4:], "DWORD#16#" + w, "DW#16#" + strings.ToLower(w)} {
		if p := read(t, []string{"Mixer.Speed"}, change(t, in, "16#"+w, to)); p.Blocks()[0].Marker()[0] != 0x53375001 {
			t.Error(to)
		}
	}
}

// A data block of a source file says nothing about safety, and is refused. So is one of an
// export with a type from a source file.
func TestSourceFiles(t *testing.T) {
	in := line(t)
	words, err := permit.Marker("Tank", in...)
	if err != nil {
		t.Fatal(err)
	}
	starts := ""
	for i, w := range words {
		starts += fmt.Sprintf("BindingMarker[%d] := 16#%08X;\n", i, w)
	}
	source := func(attributes string) project.Input {
		return project.Input{Name: "tank.db", Data: []byte(`DATA_BLOCK "Tank" { S7_Optimized_Access := 'TRUE'` + attributes + ` } STRUCT Level : Int; BindingMarker : Array[0..4] of DWord; END_STRUCT; BEGIN ` + starts + ` END_DATA_BLOCK`)}
	}
	refuses(t, []string{"Tank.Level"}, []project.Input{source("")}, "tank.db is a source file", "the data block Tank: it has no number")
	// An attribute in a source file is no classification.
	refuses(t, []string{"Tank.Level"}, []project.Input{source("; ProgrammingLanguage := 'DB'")}, "tank.db is a source file")

	types := project.Input{Name: "types.udt", Data: []byte("TYPE UT_Limits STRUCT High : Real; Low : Real; Checked { ExternalWritable := 'False' } : Bool; END_STRUCT END_TYPE")}
	files := []project.Input{in[1], types}
	if in[1].Name != "Tank.xml" {
		t.Fatal(in[1].Name)
	}
	refuses(t, []string{"Tank.Level"}, files, "types.udt is a source file")
	if words, err := permit.Marker("Tank", files...); words != [5]uint32{} || !errors.Is(err, permit.ErrNotWritable) {
		t.Errorf("%x, %v", words, err)
	}
	// A file that nothing needs is refused as well.
	refuses(t, []string{"Mixer.Speed"}, append(slices.Clone(in), project.Input{Name: "x.udt", Data: []byte("TYPE X STRUCT a : Int; END_STRUCT END_TYPE")}), "x.udt is a source file")
}

// The marker and the fingerprint change with what they stand for, and with nothing else. A
// program from before is stopped by each of these.
func TestMarkerChanges(t *testing.T) {
	const (
		speed  = `<Member Name="Speed" Datatype="Real"><StartValue>1.5</StartValue></Member>`
		torque = `<Member Name="Torque" Datatype="Real" />`
		grid   = `<Member Name="Grid" Datatype="Array[0..1, -1..1] of Int" />`
		valve  = `<Member Name="Valve" Datatype="Array[1..2] of &quot;UT_Valve&quot;" />`
		label  = `<Member Name="Label" Datatype="WString[12]" />`
		low    = `<Member Name="Low" Datatype="Real" />`
		open   = `<Member Name="Open" Datatype="Bool" />`
		number = "<Number>41</Number>\n      "
		db     = number + "<ProgrammingLanguage>DB</ProgrammingLanguage>"
	)
	names := []string{"Mixer.Hold"}
	in := line(t)
	base, err := permit.Marker("Mixer", in...)
	if err != nil {
		t.Fatal(err)
	}
	right := fingerprint(t, names, in)
	seen := map[[5]uint32]string{base: "the project before"}
	prints := map[string]string{right: "the project before"}
	for name, test := range map[string]struct{ from, to string }{
		"a name":                        {torque, `<Member Name="Moment" Datatype="Real" />`},
		"a name in lower case":          {torque, `<Member Name="torque" Datatype="Real" />`},
		"a type":                        {torque, `<Member Name="Torque" Datatype="DInt" />`},
		"a type of one length":          {torque, `<Member Name="Torque" Datatype="DWord" />`},
		"two that change places":        {speed + "\n    " + torque, torque + "\n    " + speed},
		"a new member":                  {torque, torque + `<Member Name="New" Datatype="Bool" />`},
		"one that goes":                 {torque, ""},
		"an array":                      {torque, `<Member Name="Torque" Datatype="Array[0..0] of Real" />`},
		"a lower bound":                 {grid, `<Member Name="Grid" Datatype="Array[0..1, -2..1] of Int" />`},
		"an upper bound":                {grid, `<Member Name="Grid" Datatype="Array[0..1, -1..2] of Int" />`},
		"the order of bounds":           {grid, `<Member Name="Grid" Datatype="Array[-1..1, 0..1] of Int" />`},
		"one dimension":                 {grid, `<Member Name="Grid" Datatype="Array[0..5] of Int" />`},
		"another length":                {`Datatype="String[20]"`, `Datatype="String[21]"`},
		"another text":                  {`Datatype="String[20]"`, `Datatype="WString[20]"`},
		"an identifier":                 {`Datatype="HW_IO"`, `Datatype="HW_DEVICE"`},
		"a member in a structure":       {`<Member Name="Soll" Datatype="LReal" />`, `<Member Name="Soll" Datatype="LTime" />`},
		"a name in a deep structure":    {`<Member Name="Time" Datatype="LTime" />`, `<Member Name="Time2" Datatype="LTime" />`},
		"a name in a type":              {open, `<Member Name="Opened" Datatype="Bool" />`},
		"a length in a type":            {label, `<Member Name="Label" Datatype="WString[13]" />`},
		"a type in a type":              {low, `<Member Name="Low" Datatype="LReal" />`},
		"the order in a type in it":     {high + "\n    " + low, low + "\n    " + high},
		"how often a type is there":     {valve, `<Member Name="Valve" Datatype="Array[1..3] of &quot;UT_Valve&quot;" />`},
		"another type":                  {valve, `<Member Name="Valve" Datatype="Array[1..2] of &quot;UT_Limits&quot;" />`},
		"the access":                    {"<MemoryLayout>Optimized</MemoryLayout>", standard},
		"the number":                    {number, "<Number>40</Number>"},
		"the place of the marker":       {`<Member Name="Start" Datatype="Bool">`, `<Member Name="Start2" Datatype="Bool"/><Member Name="Start" Datatype="Bool">`},
		"a restriction":                 {torque, with(torque, no("ExternalWritable", "false"))},
		"another restriction":           {torque, with(torque, no("UserReadOnly", "true"))},
		"a restriction of an array":     {grid, with(grid, no("ExternalWritable", "false"))},
		"a restriction of a use":        {valve, with(valve, no("ExternalWritable", "false"))},
		"a restriction in a type":       {open, with(open, no("ExternalWritable", "false"))},
		"a restriction in a type in it": {low, with(low, no("ExternalWritable", "false"))},
		"a restriction of a type":       {theType, theType + "<IsWriteProtectedInAS>true</IsWriteProtectedInAS>"},
		"one that goes, in a type":      {`<Member Name="Checked" Datatype="Bool">` + "\n      " + `<AttributeList><BooleanAttribute Name="ExternalWritable" SystemDefined="true">false</BooleanAttribute></AttributeList>`, `<Member Name="Checked" Datatype="Bool">`},
	} {
		changed := change(t, in, test.from, test.to)
		words, err := permit.Marker("Mixer", changed...)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if other, there := seen[words]; there || words[0] != base[0] {
			t.Errorf("%s: the marker of %q", name, other)
		}
		seen[words] = name
		if p, err := permit.Read(right, names, changed...); p != nil || !errors.Is(err, permit.ErrNotWritable) || !strings.Contains(err.Error(), fmt.Sprintf("16#%08X", words[4])) {
			t.Errorf("%s: the marker from before permits something: %v", name, err)
		}
		changed = renew(t, changed, "Mixer")
		if again, err := permit.Marker("Mixer", changed...); err != nil || again != words {
			t.Errorf("%s: the marker depends on itself: %v", name, err)
		}
		if p, err := permit.Read(right, names, changed...); p != nil || !errors.Is(err, permit.ErrFingerprint) {
			t.Errorf("%s: the program from before is not stopped: %v", name, err)
		}
		if f := fingerprint(t, names, changed); prints[f] != "" {
			t.Errorf("%s: the fingerprint of %q", name, prints[f])
		} else {
			prints[f] = name
		}
	}

	// These have another marker as well, and get none shown: the language, and what is
	// not understood.
	digest := func(in []project.Input) [5]uint32 {
		p, err := project.Read(in...)
		if err != nil {
			t.Fatal(err)
		}
		return marker.Binding(marker.NewNames(p).Of(p.Block("Mixer")), marker.NewPolicy(p).Of(p.Block("Mixer")))
	}
	if digest(in) != base {
		t.Fatal("this is not how the marker is made, so the rest shows nothing")
	}
	for name, to := range map[string]string{"a safety block": number + "<ProgrammingLanguage>F_DB</ProgrammingLanguage>", "no language": number, "not understood": db + "<Locked>true</Locked>", "the block": db + "<IsWriteProtectedInAS>true</IsWriteProtectedInAS>"} {
		words := digest(change(t, in, db, to))
		if other, there := seen[words]; there {
			t.Errorf("%s: the marker of %q", name, other)
		}
		seen[words] = name
	}

	for name, test := range map[string]struct{ from, to string }{
		"a start value":           {"<StartValue>1.5</StartValue>", "<StartValue>2.5</StartValue>"},
		"no start value":          {"<StartValue>T#5s</StartValue>", ""},
		"a comment":               {"of the operator", "of somebody else"},
		"the default in words":    {torque, with(torque, no("ExternalWritable", "true"))},
		"retentive":               {torque, `<Member Name="Torque" Datatype="Real" Remanence="Retain" />`},
		"a date":                  {number, number + "<ModifiedDate>2026-01-01T00:00:00Z</ModifiedDate>"},
		"another data block":      {level, `<Member Name="Level2" Datatype="Int" />`},
		"another version of TIA":  {"<Document>\n  <Engineering version=\"V18\" />\n  <SW.Types.PlcStruct ID=\"0\">\n    <AttributeList>\n      <Interface><Sections xmlns=\"http://www.siemens.com/automation/Openness/SW/Interface/v5\">\n  <Section Name=\"None\">\n    " + open, "<Document>\n  <Engineering version=\"V19\" />\n  <SW.Types.PlcStruct ID=\"0\">\n    <AttributeList>\n      <Interface><Sections xmlns=\"http://www.siemens.com/automation/Openness/SW/Interface/v5\">\n  <Section Name=\"None\">\n    " + open},
		"another way to write it": {`Datatype="Time"`, `Datatype="TIME"`},
	} {
		changed := change(t, in, test.from, test.to)
		if words, err := permit.Marker("Mixer", changed...); err != nil || words != base {
			t.Errorf("%s: %x, %v", name, words, err)
		}
		if _, err := permit.Read(right, names, changed...); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The name of a type is not in it, and what is in the type is.
	renamed := change(t, change(t, in, "<Name>UT_Valve</Name>", "<Name>UT_Tap</Name>"), "&quot;UT_Valve&quot;", "&quot;UT_Tap&quot;")
	if words, err := permit.Marker("Mixer", renamed...); err != nil || words != base {
		t.Errorf("a type with another name: %x, %v", words, err)
	}
}

// Neither marker is taken for the other one, in an export or in a controller.
func TestTwoMarkers(t *testing.T) {
	in, m := line(t), manifest(t)
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	classic, err := gen.Marker(p, m, "Tank")
	if err != nil {
		t.Fatal(err)
	}
	binding, err := permit.Marker("Tank", in...)
	if err != nil {
		t.Fatal(err)
	}
	if gen.MarkerName == permit.MarkerName || classic[0] == binding[0] || slices.Equal(classic[1:], binding[1:]) {
		t.Errorf("%x, %x", classic, binding)
	}
	// As the file is, both packages take the data block.
	if byGen, byPermit := both(t, in, "Tank.Level"); byGen != nil || byPermit != nil {
		t.Errorf("gen: %v, permit: %v", byGen, byPermit)
	}
	refuses(t, []string{"Tank.Level"}, enter(t, in, "Tank.xml", permit.MarkerName, classic), "its BindingMarker is not the one")
	// BindingMarker is no value with a start value for the other digest, so that one stays.
	if p, err = project.Read(enter(t, in, "Tank.xml", gen.MarkerName, binding)...); err != nil {
		t.Fatal(err)
	}
	if _, err := gen.Generate(p, m, gen.Options{Names: []string{"Tank"}, Writable: []string{"Tank.Level"}}); !errors.Is(err, gen.ErrNotWritable) || !strings.Contains(err.Error(), "its LayoutMarker is not the one") {
		t.Errorf("%v", err)
	}
	// The bytes of one in a controller, for the code that looks for the other one.
	l, err := p.Layout("Tank", m)
	if err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, w := range binding {
		b = binary.BigEndian.AppendUint32(b, w)
	}
	if err := marker.Compare(b, l.Digest, marker.NewPolicy(p).Of(p.Block("Tank"))); err == nil || err.Error() != "there is no marker" {
		t.Errorf("%v", err)
	}
	// For one pair of digests the two are never the same.
	if a, b := marker.Of("a", "b"), marker.Binding("a", "b"); a == b || slices.Equal(a[1:], b[1:]) {
		t.Errorf("%x, %x", a, b)
	}
}

// Exports of real projects (testdata/project). None has a marker, so none of their data
// blocks can be written. With one, those can that the reader understands.
func TestPublicExports(t *testing.T) {
	const dir = "../testdata/project/exports/"
	var in []project.Input
	for _, name := range []string{
		"Smart_Factory/DB_AI.xml", "Smart_Factory/DB_DI.xml", "Smart_Factory/Data.xml", "Smart_Factory/ExternalData.xml", "Smart_Factory/DB_FB_Coveyor_0.xml",
		"Smart_Factory/udt_Fifo.xml", "Smart_Factory/udt_StoreRow.xml", "Smart_Factory/udt_Waypoint.xml",
		"PS2001-pal-software/DB38151_Dy_SubTimeEventRTC.xml", "PS2001-pal-software/UT01000_St_SysRevision.xml", "PS2001-pal-software/UT21001_Dy_SysData.xml", "PS2001-pal-software/UT38151_Dy_SubTimeEventRTC.xml",
	} {
		in = append(in, project.Input{Name: name, Data: file(t, dir+name)})
	}
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	const end = "</Section>"
	can := map[string]int{} // how many of its values can be written
	for i := range p.Blocks {
		b := &p.Blocks[i]
		var names []string // of all its values
		for v := range p.Variables(b) {
			names = append(names, marker.PathName(b.Name)+"."+v.Path)
		}
		refuses(t, names[:1], in, "the data block "+b.Name+": ")
		if words, err := permit.Marker(b.Name, in...); err == nil {
			t.Errorf("%s: a marker for what has no member for it: %x", b.Name, words)
		}
		// The member comes at the end of the data block, as a person would put it there.
		with := slices.Clone(in)
		k := slices.IndexFunc(with, func(f project.Input) bool { return f.Name == b.Pos.Source })
		at := strings.LastIndex(string(with[k].Data), end)
		with[k].Data = slices.Concat(with[k].Data[:at], []byte(`<Member Name="BindingMarker" Datatype="Array[0..4] of DWord"><Subelement Path="0"><StartValue></StartValue></Subelement><Subelement Path="1"><StartValue></StartValue></Subelement><Subelement Path="2"><StartValue></StartValue></Subelement><Subelement Path="3"><StartValue></StartValue></Subelement><Subelement Path="4"><StartValue></StartValue></Subelement></Member>`), with[k].Data[at:])
		words, err := permit.Marker(b.Name, with...)
		if err != nil {
			if !errors.Is(err, permit.ErrNotWritable) {
				t.Error(err)
			}
			continue
		}
		with = enter(t, with, with[k].Name, permit.MarkerName, words)
		names = append(names, b.Name+".BindingMarker[0]") // so that one at least is refused
		if _, err = permit.Read("", names, with...); !errors.Is(err, permit.ErrNotWritable) {
			t.Fatalf("%s: all of it can be written", b.Name)
		}
		names = slices.DeleteFunc(names, func(name string) bool { return strings.Contains(err.Error(), "not writable: "+name+": ") })
		if can[b.Name] = len(names); len(names) > 0 {
			read(t, names, with)
		}
	}
	// Data has a timer, ExternalData a type that is in no file, and the last one restricts
	// each value that is of a type to write.
	if want := map[string]int{"DB_AI": 12, "DB_DI": 51, "DB38151_Dy_SubTimeEventRTC": 0}; !maps.Equal(can, want) {
		t.Errorf("values that can be written: %v, want %v", can, want)
	}
	refuses(t, []string{"DB_FB_Coveyor_0.x"}, in, "DB_FB_Coveyor_0.x: it is an instance data block")
}

// An instance data block is left out by the reader, which says so: the reason is that one,
// and for every other name it is that there is none.
func TestInstanceDataBlock(t *testing.T) {
	long := strings.Repeat("x", 100) // the reader cuts it, so nobody can tell
	in := append(line(t), project.Input{Name: "i.xml", Data: []byte(`<Document>
<SW.Blocks.InstanceDB ID="1"><AttributeList><Name>` + long + `</Name></AttributeList></SW.Blocks.InstanceDB>
<SW.Blocks.InstanceDB ID="2"><AttributeList><Name>Pump_DB</Name></AttributeList></SW.Blocks.InstanceDB>
<SW.Blocks.FB ID="3"><AttributeList><Name>Pump</Name></AttributeList></SW.Blocks.FB></Document>`)})
	const instance, none = "it is an instance data block. Only values of global data blocks can be written", "the project has no such data block"
	for name, want := range map[string]string{"Pump_DB": instance, "pump_db": instance, "Pump": none, "Pump_D": none, long: none} {
		refuses(t, []string{"Mixer.Speed", name + ".Speed"}, in, name+".Speed: "+want)
		if words, err := permit.Marker(name, in...); words != [5]uint32{} || !errors.Is(err, permit.ErrNotWritable) || strings.HasSuffix(err.Error(), "the data block "+name+": "+instance) != (want == instance) {
			t.Errorf("%s: %x, %v", name, words, err)
		}
	}
}
