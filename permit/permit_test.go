// SPDX-License-Identifier: MIT

package permit_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/internal/marker"
	"github.com/otfabric/go-s7comm/permit"
	"github.com/otfabric/go-s7comm/project"
)

// reference is what testdata/reference.py worked out.
type reference struct {
	Files  map[string]string
	Blocks map[string]struct {
		Names, Policy string
		Marker        [5]string
	}
	Values      []string
	Fingerprint string
	Others      string
}

func worked(t testing.TB) (r reference) {
	t.Helper()
	if err := json.Unmarshal(file(t, "testdata/reference.json"), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func file(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// line returns the files of the sample.
func line(t testing.TB) (in []project.Input) {
	t.Helper()
	names, err := filepath.Glob("testdata/line/*.xml")
	if err != nil || len(names) != 4 {
		t.Fatal(names, err)
	}
	for _, name := range names {
		in = append(in, project.Input{Name: filepath.Base(name), Data: file(t, name)})
	}
	return in
}

// change returns the files with one text replaced, which has to be there once.
func change(t testing.TB, in []project.Input, from, to string) []project.Input {
	t.Helper()
	out, n := slices.Clone(in), 0
	for i := range out {
		n += bytes.Count(out[i].Data, []byte(from))
		out[i].Data = bytes.ReplaceAll(out[i].Data, []byte(from), []byte(to))
	}
	if n != 1 {
		t.Fatalf("%q is there %d times", from, n)
	}
	return out
}

var word = regexp.MustCompile(`(<Subelement Path="(\d)"><StartValue>)[^<]*`)

// enter puts the words of a marker into the member of a file.
func enter(t testing.TB, in []project.Input, name, member string, words [5]uint32) []project.Input {
	t.Helper()
	out, n := slices.Clone(in), 0
	for i := range out {
		if out[i].Name != name {
			continue
		}
		head, tail, _ := strings.Cut(string(out[i].Data), `<Member Name="`+member+`"`)
		inside, rest, _ := strings.Cut(tail, "</Member>")
		inside = word.ReplaceAllStringFunc(inside, func(s string) string {
			part := word.FindStringSubmatch(s)
			n++
			return fmt.Sprintf("%s16#%08X", part[1], words[part[2][0]-'0'])
		})
		out[i].Data = []byte(head + `<Member Name="` + member + `"` + inside + "</Member>" + rest)
	}
	if n != 5 {
		t.Fatalf("%d words of %s in %s", n, member, name)
	}
	return out
}

// renew enters the right marker of permit for a data block that can have one.
func renew(t testing.TB, in []project.Input, blocks ...string) []project.Input {
	t.Helper()
	for _, b := range blocks {
		if words, err := permit.Marker(b, in...); err == nil {
			in = enter(t, in, b+".xml", permit.MarkerName, words)
		}
	}
	return in
}

var shown = regexp.MustCompile(`this export has ([0-9a-f]{64}):`)

// fingerprint returns the one that the error of Read shows, as a person would copy it.
func fingerprint(t testing.TB, names []string, in []project.Input) string {
	t.Helper()
	p, err := permit.Read("", names, in...)
	if p != nil || !errors.Is(err, permit.ErrFingerprint) || errors.Is(err, permit.ErrNotWritable) {
		t.Fatalf("no fingerprint: %v, %v", p, err)
	}
	return shown.FindStringSubmatch(err.Error())[1]
}

func read(t testing.TB, names []string, in []project.Input) *permit.Permit {
	t.Helper()
	p, err := permit.Read(fingerprint(t, names, in), names, in...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// refuses checks that nothing is permitted, with these reasons and without a fingerprint.
func refuses(t testing.TB, names []string, in []project.Input, want ...string) {
	t.Helper()
	p, err := permit.Read("", names, in...)
	if p != nil || !errors.Is(err, permit.ErrNotWritable) || errors.Is(err, permit.ErrFingerprint) || shown.MatchString(err.Error()) {
		t.Errorf("%q: %v, %v", names, p, err)
		return
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%q: %v\nwant %q", names, err, w)
		}
	}
}

// The digests, the markers and the fingerprint are those of the other program.
func TestReference(t *testing.T) {
	r, in := worked(t), line(t)
	for _, f := range in {
		if sum := sha256.Sum256(f.Data); hex.EncodeToString(sum[:]) != r.Files[f.Name] {
			t.Errorf("%s is not the file that reference.py has read: run it again", f.Name)
		}
	}
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Blocks) != 2 {
		t.Fatalf("%d data blocks", len(r.Blocks))
	}
	for name, want := range r.Blocks {
		b := p.Block(name)
		if got := marker.NewNames(p).Of(b); got != want.Names {
			t.Errorf("%s: the names have %s, want %s", name, got, want.Names)
		}
		if got := marker.NewPolicy(p).Of(b); got != want.Policy {
			t.Errorf("%s: the policy has %s, want %s", name, got, want.Policy)
		}
		words, err := permit.Marker(name, in...)
		if err != nil {
			t.Fatal(err)
		}
		for i, w := range words {
			if fmt.Sprintf("%08x", w) != want.Marker[i] {
				t.Errorf("%s: the marker is %x, want %s", name, words, want.Marker)
			}
		}
	}
	if got := fingerprint(t, r.Values, in); got != r.Fingerprint {
		t.Errorf("the fingerprint is %s, want %s", got, r.Fingerprint)
	}
}

func TestRead(t *testing.T) {
	in := line(t)
	names := worked(t).Values
	p := read(t, names, in)
	var got []string
	for _, v := range p.Values() {
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%v", v.Name(), v.Block(), v.Place(), v.Type(), v.Way()))
	}
	want := []string{
		`Mixer."Größe [l]"."a.b".Time|Mixer|"Größe [l]"."a.b".Time|LTime|[{Größe [l] []} {a.b []} {Time []}]`,
		`Mixer."Größe [l]".Soll|Mixer|"Größe [l]".Soll|LReal|[{Größe [l] []} {Soll []}]`,
		`Mixer.Grid[1,-1]|Mixer|Grid[1,-1]|Int|[{Grid [1 -1]}]`,
		`Mixer.Hold|Mixer|Hold|Time|[{Hold []}]`,
		`Mixer.Speed|Mixer|Speed|Real|[{Speed []}]`,
		`Mixer.Start|Mixer|Start|Bool|[{Start []}]`,
		`Mixer.Valve[1].Position.High|Mixer|Valve[1].Position.High|Real|[{Valve [1]} {Position []} {High []}]`,
		`Mixer.Valve[1].Steps[-1].Low|Mixer|Valve[1].Steps[-1].Low|Real|[{Valve [1]} {Steps [-1]} {Low []}]`,
		`Mixer.Valve[2].Open|Mixer|Valve[2].Open|Bool|[{Valve [2]} {Open []}]`,
		`Tank.Level|Tank|Level|Int|[{Level []}]`,
		`Tank.Limits.High|Tank|Limits.High|Real|[{Limits []} {High []}]`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("values:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Another order of the list and of the files, and another way to write a name, are the
	// same permission.
	other := slices.Clone(names)
	slices.Reverse(other)
	for i, name := range other {
		if name == "Mixer.Grid[1,-1]" {
			other[i] = `"mixer"."GRID"[ 1 ][-1]`
		}
	}
	files := slices.Clone(in)
	slices.Reverse(files)
	if fingerprint(t, other, files) != worked(t).Fingerprint {
		t.Error("the order, or how a name is written, changes the fingerprint")
	}

	for name, want := range map[string]string{
		"Mixer.Speed": "Mixer.Speed", "mixer.SPEED": "Mixer.Speed", `"Mixer"."Speed"`: "Mixer.Speed",
		"Mixer.Grid[1, -1]": "Mixer.Grid[1,-1]", "Mixer.Grid[1][-1]": "Mixer.Grid[1,-1]", `mixer."grid"[ 01 , -1 ]`: "Mixer.Grid[1,-1]",
		`mixer."GRÖSSE [l]".soll`: "", `mixer."GRÖßE [L]".soll`: `Mixer."Größe [l]".Soll`,
		"": "", "Mixer": "", "Mixer.Torque": "", "Mixer.Grid[1,0]": "", "Mixer.Grid": "", "Mixer.Grid[1": "", "Mixer.Speed.": "", "Mixer.Speed[1]": "",
		"Speed": "", "[1]": "", "Mixer.Valve[1].Open": "", `Mixer."Speed`: "", "Mixer.BindingMarker[1]": "", "Mixer.Grid1,-1]": "",
	} {
		v, ok := p.Find(name)
		if ok != (want != "") || v.Name() != want {
			t.Errorf("Find(%q) = %q, %v, want %q", name, v.Name(), ok, want)
		}
	}
}

// What a data block is made of, for who compares it with a controller.
func TestBlocks(t *testing.T) {
	p := read(t, []string{"Tank.Level", "Mixer.Speed"}, line(t))
	describe := func(ms func(func(permit.Member) bool)) string {
		var out []string
		for m := range ms {
			n := 0
			for range m.Members() {
				n++
			}
			out = append(out, fmt.Sprintf("%s|%s|%s|%d|%v|%d", m.Name(), m.Kind(), m.Type(), m.Length(), m.Dimensions(), n))
		}
		return strings.Join(out, "\n")
	}
	blocks := p.Blocks()
	if len(blocks) != 2 || blocks[0].Name() != "Mixer" || blocks[0].Number() != 41 || !blocks[0].Optimized() || blocks[1].Name() != "Tank" || blocks[1].Number() != 42 || blocks[1].Optimized() {
		t.Fatalf("%+v", blocks)
	}
	if words, err := permit.Marker("Mixer", line(t)...); err != nil || blocks[0].Marker() != words || words[0] != 0x53375001 {
		t.Errorf("%x, %x, %v", blocks[0].Marker(), words, err)
	}
	if got, want := describe(blocks[0].Members()), `Speed|elementary|Real|0|[]|0
Torque|elementary|Real|0|[]|0
Start|elementary|Bool|0|[]|0
BindingMarker|elementary|DWord|0|[{0 4 }]|0
Valve|struct|UT_Valve|0|[{1 2 }]|4
Grid|elementary|Int|0|[{0 1 } {-1 1 }]|0
Größe [l]|struct|Struct|0|[]|2
Status|struct|Struct|0|[]|1
Changed|elementary|DTL|0|[]|0
Drive|elementary|HW_IO|0|[]|0
Name|elementary|String|20|[]|0
Hold|elementary|Time|0|[]|0`; got != want {
		t.Errorf("members:\n%s\nwant\n%s", got, want)
	}
	// A type is there once: both uses of UT_Limits have the same members.
	var uses [][]permit.Member
	for m := range blocks[0].Members() {
		if m.Name() != "Valve" {
			continue
		}
		if got, want := describe(m.Members()), "Open|elementary|Bool|0|[]|0\nPosition|struct|UT_Limits|0|[]|3\nSteps|struct|UT_Limits|0|[{-1 1 }]|3\nLabel|elementary|WString|12|[]|0"; got != want {
			t.Errorf("members of the type:\n%s", got)
		}
		for of := range m.Members() {
			if of.Kind() == project.KindStruct {
				uses = append(uses, slices.Collect(of.Members()))
			}
		}
	}
	if len(uses) != 2 || len(uses[0]) != 3 || !slices.Equal(uses[0], uses[1]) {
		t.Errorf("the uses of a type: %v", uses)
	}
	for range blocks[0].Members() {
		break // a walk can end early
	}
}

// Each name that cannot be written refuses all of them, and every reason is there.
func TestNotWritable(t *testing.T) {
	in := line(t)
	reasons := map[string]string{
		"":                                "not the name of a value",
		".Speed":                          "not the name of a value",
		"Mixer..Speed":                    "not the name of a value",
		`Mixer."Speed`:                    "not the name of a value",
		"Mixer.Grid[1":                    "not the name of a value",
		"Mixer.Valve[*].Open":             "not the name of a value",
		"[1].Open":                        "not the name of a value",
		"Mixer.*":                         "no member",
		"Mixer.Flow":                      "no member",
		"Pump.Speed":                      "no such data block",
		"UT_Limits.High":                  "no such data block",
		"Mixer":                           "a whole data block",
		"Mixer.Speed[0]":                  "no array",
		"Mixer.Valve":                     "an array",
		"Mixer.Valve[1]":                  "a structure",
		"Mixer.Valve[3].Open":             "3 is not in 1..2",
		"Mixer.Valve[0].Open":             "0 is not in 1..2",
		"Mixer.Valve.Open":                "without the index",
		"Mixer.Grid[1]":                   "an array",
		"Mixer.Changed":                   "values of type DTL",
		"Mixer.Drive":                     "values of type HW_IO",
		"Mixer.Name":                      "values of type String[20]",
		"Mixer.Valve[1].Label":            "values of type WString[12]",
		"Mixer.Status.Running":            "ExternalWritable",
		"Mixer.Valve[1].Steps[0].Checked": "ExternalWritable",
		"Mixer.BindingMarker":             "it is the marker",
		"Mixer.BindingMarker[1]":          "it is the marker",
		`"MIXER"."bindingmarker"[0]`:      "it is the marker",
		"Tank.LayoutMarker[1]":            "it is the marker",
	}
	for name, want := range reasons {
		refuses(t, []string{"Mixer.Speed", name}, in, want)
		refuses(t, []string{name}, in, want)
	}
	refuses(t, []string{"Mixer.Hold", "Mixer.Grid", "mixer.hold", "Mixer.Name", "Mixer.Grid[0,0]", `"Mixer".Grid[0][0]`}, in, "permit: not writable: Mixer.Grid: an array", "not writable: mixer.hold: it is there twice", "Mixer.Name: values of type", `not writable: "Mixer".Grid[0][0]: it is there twice`)
	refuses(t, nil, in, "the list is empty")
	refuses(t, []string{}, in, "the list is empty")
	refuses(t, []string{"Mixer.Speed"}, nil, "no such data block")
	// What is no value is one thing, and a data block with nothing permitted another.
	refuses(t, []string{"Mixer.Flow", "Tank.Level"}, change(t, in, "<Number>42</Number>", ""), "no member Flow", "the data block Tank: it has no number")
	// A tag table has no values to write, and is no data block.
	tags := append(slices.Clone(in), project.Input{Name: "tags.xml", Data: file(t, "../testdata/project/exports/Smart_Factory/tags_DI.xml")})
	p, err := project.Read(tags...)
	if err != nil {
		t.Fatal(err)
	}
	refuses(t, []string{`"` + p.Tables[0].Tags[0].Name + `"`}, tags, "a PLC tag")
}

// What is no export is an error of package project, and not one of these.
func TestNoExport(t *testing.T) {
	for name, in := range map[string][]project.Input{
		"no XML":         {{Name: "a.xml", Data: []byte("<Document>")}},
		"no document":    {{Name: "a.xml", Data: []byte("<a />")}},
		"text":           {{Name: "a.xml", Data: []byte("Mixer")}},
		"the same twice": append(line(t), line(t)[0]),
	} {
		p, err := permit.Read("", []string{"Mixer.Speed"}, in...)
		if e := (*project.Error)(nil); p != nil || !errors.As(err, &e) || errors.Is(err, permit.ErrNotWritable) {
			t.Errorf("%s: %v, %v", name, p, err)
		}
		words, err := permit.Marker("Mixer", in...)
		if e := (*project.Error)(nil); words != [5]uint32{} || !errors.As(err, &e) {
			t.Errorf("%s: %x, %v", name, words, err)
		}
	}
	if words, err := permit.Marker("Pump", line(t)...); words != [5]uint32{} || !errors.Is(err, permit.ErrNotWritable) || !strings.Contains(err.Error(), "no data block Pump") {
		t.Errorf("%x, %v", words, err)
	}
}

// The fingerprint is asked for last, and has to be the right one.
func TestFingerprint(t *testing.T) {
	in, names := line(t), []string{"Mixer.Speed", "Mixer.Hold"}
	right := fingerprint(t, names, in)
	for name, given := range map[string]string{
		"none": "", "of another list": fingerprint(t, names[:1], in), "in upper case": strings.ToUpper(right), "with a blank": right + " ",
		"cut": right[:63], "zeros": strings.Repeat("0", 64), "of a longer list": fingerprint(t, append([]string{"Tank.Level"}, names...), in),
	} {
		p, err := permit.Read(given, names, in...)
		if p != nil || !errors.Is(err, permit.ErrFingerprint) || errors.Is(err, permit.ErrNotWritable) || !strings.Contains(err.Error(), "has "+right) {
			t.Errorf("%s: %v, %v", name, p, err)
		}
	}
	if _, err := permit.Read(right, names, in...); err != nil {
		t.Error(err)
	}
	// It names the values themselves: two lists that only differ in where a name ends.
	if fingerprint(t, []string{"Mixer.Grid[1,1]"}, in) == fingerprint(t, []string{"Mixer.Grid[1,0]"}, in) {
		t.Error("two lists have one fingerprint")
	}
	// The right one does not help when something else is wrong.
	if p, err := permit.Read(right, append(names, "Mixer.Name"), in...); p != nil || !errors.Is(err, permit.ErrNotWritable) {
		t.Errorf("%v, %v", p, err)
	}
	// A data block that is not in the list changes nothing, and one that is in it does.
	if p, err := permit.Read(right, names, change(t, in, "<Number>42</Number>", "<Number>43</Number>")...); err != nil || len(p.Values()) != 2 {
		t.Errorf("another data block: %v", err)
	}
	moved := renew(t, change(t, in, "<Number>41</Number>", "<Number>44</Number>"), "Mixer")
	if p, err := permit.Read(right, names, moved...); p != nil || !errors.Is(err, permit.ErrFingerprint) {
		t.Errorf("another number: %v, %v", p, err)
	}
}
