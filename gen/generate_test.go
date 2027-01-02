// SPDX-License-Identifier: MIT

package gen_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/typed"
)

var update = flag.Bool("update", false, "write the kept code again")

const (
	truthDir   = "../testdata/project/s7-ground-truth/sources"
	exportsDir = "../testdata/project/exports"
	std        = " { S7_Optimized_Access := 'FALSE' } "
)

// files reads the files that the patterns name, with their names from dir on.
func files(t testing.TB, dir string, patterns ...string) []project.Input {
	t.Helper()
	var in []project.Input
	for _, pattern := range patterns {
		names, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil || len(names) == 0 {
			t.Fatalf("%s: %d files, %v", pattern, len(names), err)
		}
		for _, name := range names {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(dir, name)
			in = append(in, project.Input{Name: filepath.ToSlash(rel), Data: b})
		}
	}
	return in
}

func text(s string) []project.Input { return []project.Input{{Name: "a.db", Data: []byte(s)}} }

func read(t testing.TB, in []project.Input) *project.Project {
	t.Helper()
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func manifest(t testing.TB, name string, data []byte) *project.Manifest {
	t.Helper()
	m, err := project.ReadManifest(project.Input{Name: name, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// numbers is a manifest that gives a number to each data block of a project.
func numbers(t testing.TB, p *project.Project) *project.Manifest {
	t.Helper()
	blocks := map[string]map[string]int{}
	for i, b := range p.Blocks {
		blocks[b.Name] = map[string]int{"number": cmp.Or(b.Number, i+1)}
	}
	data, err := json.Marshal(map[string]any{"format": project.ManifestFormat, "source": "a test", "family": "S7-1500", "blocks": blocks})
	if err != nil {
		t.Fatal(err)
	}
	return manifest(t, "numbers.json", data)
}

func generate(t testing.TB, p *project.Project, m *project.Manifest, o gen.Options) *gen.Code {
	t.Helper()
	code, err := gen.Generate(p, m, o)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

type kept struct {
	name     string
	sources  []project.Input
	manifest *project.Manifest
	writable []string
}

// keptProjects are those whose code is in internal/gentest, where the compiler, the
// linters and the tests with a server see it.
func keptProjects(t testing.TB) []kept {
	m := func(name string) *project.Manifest {
		return manifest(t, filepath.Base(name), files(t, "testdata", name)[0].Data)
	}
	return []kept{
		{"plant", files(t, "testdata/plant", "*.db", "*.udt", "*.xml"), m("plant/manifest.json"), nil},
		{"truth", files(t, truthDir, "*.db", "*.udt", "*.scl"), m("truth.json"), nil},
		{"truth300", files(t, filepath.Join(truthDir, "s7-300"), "*.db", "*.udt"), m("truth300.json"), nil},
		{"writes", files(t, "testdata/writes", "*.xml", "*.udt"), m("writes/manifest.json"), driveWritable},
		{"writes300", files(t, "testdata/writes300", "*.xml"), m("writes300/manifest.json"), []string{"Pump.Setpoint", "Pump.Enable", "Pump.Limits.High"}},
	}
}

// The code of the kept projects is the kept code, in whatever order the sources come.
func TestKept(t *testing.T) {
	for _, k := range keptProjects(t) {
		name := "../internal/gentest/" + k.name + "/" + k.name + ".go"
		code := generate(t, read(t, k.sources), k.manifest, gen.Options{Package: k.name, Writable: k.writable})
		if *update {
			if err := os.WriteFile(name, code.Source, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
		slices.Reverse(k.sources)
		again := generate(t, read(t, k.sources), k.manifest, gen.Options{Package: k.name, Writable: k.writable})
		if !bytes.Equal(code.Source, want) || !bytes.Equal(again.Source, want) {
			t.Errorf("%s is not what the generator writes: look at the difference, and run go test ./gen -run TestKept -update", name)
		}
	}
}

// What each thing in the plant became, and what has no name to read it with.
func TestPlant(t *testing.T) {
	k := keptProjects(t)[0]
	code := generate(t, read(t, k.sources), k.manifest, gen.Options{})
	var got []string
	for _, v := range code.Values {
		got = append(got, v.Name+" "+v.Go+" "+string(v.State))
	}
	want := []string{
		"Curve Curve computed",
		"Motor Motor verified", "Motor.Speed MotorSpeed verified", "Motor.Running MotorRunning verified", "Motor.Speed, set MotorSpeedSet verified",
		"Motor.Axis MotorAxis verified", "Motor.Limits MotorLimits verified", "Motor.Started MotorStarted verified", "Motor.Name MotorName verified",
		"Motor.Drive MotorDrive verified", "Motor.Open MotorOpen verified", "Motor.Closed MotorClosed verified",
		"Delay Delay given", "Level Level given", "Parts Parts given", "Pump Pump given", "Setpoint Setpoint given", "Start button StartButton given",
	}
	if !slices.Equal(got, want) {
		t.Errorf("values:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	got = nil
	for _, o := range code.Omitted {
		got = append(got, o.Name+": "+o.Why)
		if !bytes.Contains(code.Source, []byte("//   - "+o.Name+": "+o.Why+"\n")) {
			t.Errorf("the code does not say that %s is left out", o.Name)
		}
	}
	want = []string{
		"Legacy.Valve: the type UT_Valve is not known",
		"Legacy: no offsets (missing-type): Legacy Valve: UT_Valve",
		"Recipe: no offsets (optimized): optimized access: the controller arranges the members",
		"Spare: no number: the sources do not have it, or give it to several data blocks; a manifest can give it",
		"Level now: %IW64:P is past the process image, and classic S7comm reads that",
		"Lost: no address, or one that is not understood or does not fit its type: \"\"",
	}
	if !slices.Equal(got, want) {
		t.Errorf("omitted:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Types of what cannot be read are there, without a place.
	for _, line := range []string{"type RecipeDB struct {", "type LegacyDB struct {", "type SpareDB struct {", "Amount float64 `s7type:\"LReal\" s7name:\"Amount\"`"} {
		if !strings.Contains(strings.Join(strings.Fields(string(code.Source)), " "), line) {
			t.Errorf("the code has no %s", line)
		}
	}
}

// What has no size, no limit or no plain type is named, and not guessed.
func TestExcluded(t *testing.T) {
	blocks := `TYPE U STRUCT a : Int; END_STRUCT END_TYPE
DATA_BLOCK A` + std + `STRUCT a : Array[0..N] of Int; b : Struct END_STRUCT; c : Struct d : V; END_STRUCT; e : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK B { S7_Optimized_Access := 'FALSE' } KNOW_HOW_PROTECT STRUCT a : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK C STRUCT a : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK D` + std + `STRUCT a : TON_TIME; b : U; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK E` + std + `FB_Motor END_DATA_BLOCK
DATA_BLOCK F` + std + `IEC_TIMER END_DATA_BLOCK
DATA_BLOCK G` + std + `STRUCT a : Array[1..2] of IEC_COUNTER; END_STRUCT; END_DATA_BLOCK`
	tag := strings.Replace(tagXML, "<DataTypeName>Int</DataTypeName><LogicalAddress>%MW0", "<DataTypeName>\"U\"</DataTypeName><LogicalAddress>%M0.0", 1)
	p := read(t, append(text(blocks), project.Input{Name: "t.xml", Data: []byte(tag)}))
	code := generate(t, p, numbers(t, p), gen.Options{})
	var got []string
	for _, o := range code.Omitted {
		got = append(got, o.Name+": "+o.Why)
	}
	want := []string{
		"A.a: the limits [0..N] are not known",
		"A.b: a structure without members",
		"A.c.d: the type V is not known",
		"A.c: none of its members has a type for Go",
		"A: no offsets (constant): A a: Array[0..N]",
		"A: no offsets (no-size): A b: a structure without members",
		"A: no offsets (system-type): A c.d: V",
		"B: no offsets (protected): know-how protection: the source can lack members",
		"C: no offsets (access): the source does not say whether the access is standard",
		"D.a: the type TON_TIME is not known",
		"D: no offsets (system-type): D a: TON_TIME",
		"E: no offsets (system-type): FB_Motor",
		"F: Siemens does not document what is where in the 16 bytes of the type IEC_TIMER",
		"G.a: Siemens does not document what is where in the 6 bytes of the type IEC_COUNTER",
		"G: none of its members has a type for Go",
		"t: a tag of type Struct is not one value",
	}
	if len(code.Values) != 0 || !slices.Equal(got, want) {
		t.Errorf("%d values, omitted:\n%s\nwant\n%s", len(code.Values), strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	typeCheck(t, code.Source)
}

// A member whose inside Siemens does not document is left out, and those after it have
// their place. A named value type is read as the type that it is made of.
func TestOpaqueAndNamed(t *testing.T) {
	p := read(t, text(`TYPE nvtMode : USInt ( OFF := 0, "on" := 1 ); END_TYPE
DATA_BLOCK A`+std+`STRUCT a : Bool; t : IEC_TIMER; u : Array[0..1] of IEC_SCOUNTER; m : Array[0..2] of nvtMode; s : Struct t : IEC_TIMER; r : Real; END_STRUCT; END_STRUCT; END_DATA_BLOCK`))
	code := generate(t, p, numbers(t, p), gen.Options{})
	source := strings.Join(strings.Fields(string(code.Source)), " ")
	for _, want := range []string{
		"with 50 bytes",
		"A bool `s7:\"0.0\" s7type:\"Bool\" s7name:\"a\"`",
		"M [3]uint8 `s7:\"26.0\" s7type:\"Array[0..2] of USInt\" s7step:\"1.0\" s7name:\"m\"`",
		"R float32 `s7:\"16.0\" s7type:\"Real\" s7name:\"r\"`",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("the code has no %s", want)
		}
	}
	if len(code.Omitted) != 3 {
		t.Errorf("omitted: %v", code.Omitted)
	}
	typeCheck(t, code.Source)
	if _, err := gen.Generate(p, numbers(t, p), gen.Options{Package: "p", Writable: []string{"A.m[0]"}}); !errors.Is(err, gen.ErrNotWritable) {
		t.Errorf("a named value type to write: %v", err)
	}
}

// Code that nobody asked to write has nothing that writes, whatever the project has.
// In package typed one file writes, in one place, and a value for reading has no method
// for it.
func TestReadOnly(t *testing.T) {
	for _, k := range keptProjects(t) {
		code := generate(t, read(t, k.sources), k.manifest, gen.Options{})
		if bytes.Contains(code.Source, []byte("Writable")) || bytes.Contains(code.Source, []byte("Write(")) ||
			slices.ContainsFunc(code.Values, func(v gen.Value) bool { return v.Writable }) {
			t.Errorf("%s has a write", k.name)
		}
	}
	writes := regexp.MustCompile(`\bWrite(Area|DB|DBBit|Bit|Multi|Items|Inputs|Outputs|Merkers)?\b\(`)
	if !writes.MatchString("c.WriteDB(ctx") || !writes.MatchString("Write(") {
		t.Error("the test would not see a write")
	}
	names, err := filepath.Glob("../typed/*.go")
	if err != nil || len(names) < 3 {
		t.Fatalf("%v, %v", names, err)
	}
	var got []string
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for line := range strings.Lines(string(b)) {
			if line = strings.TrimSpace(line); !strings.HasPrefix(line, "//") && writes.MatchString(line) {
				got = append(got, filepath.Base(name)+": "+line)
			}
		}
	}
	want := []string{
		"write.go: func (w Writable[T]) Write(ctx context.Context, wr *Writer, v T) (Outcome, error) {",
		"write.go: if _, err := wr.c.WriteItems(ctx, nil); err != nil {", // sends nothing
		"write.go: res, err := wr.c.WriteItems(ctx, []client.ItemWrite{{Item: item, Data: data}})",
	}
	if !slices.Equal(got, want) {
		t.Errorf("package typed writes at:\n%s", strings.Join(got, "\n"))
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[typed.ReadOnly[int16]](), reflect.TypeFor[*typed.ReadOnly[int16]](), reflect.TypeFor[*typed.Block]()} {
		for i := range typ.NumMethod() {
			if name := typ.Method(i).Name; strings.Contains(name, "Writ") || strings.Contains(name, "Set") {
				t.Errorf("%v has a method %s", typ, name)
			}
		}
	}
}

// Real exports, and names that Go would take for something else, give code that
// compiles.
func TestCompiles(t *testing.T) {
	hostile := `TYPE "UT ` + "`" + `x" STRUCT a : Int; END_STRUCT END_TYPE
DATA_BLOCK "type"` + std + `STRUCT "a` + "`" + `b" : Int; "func" : "UT ` + "`" + `x"; "1st" : Bool; "a\b, c" : Real; "日本" : Int; "*/ x" : Int; "s7:0.0" : Struct "%s%d" : LDT; END_STRUCT; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK "time"` + std + `STRUCT typed : Date; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK Big { S7_Optimized_Access := 'TRUE' } STRUCT a : Array[0..1000000] of Struct b : Array[0..1000000] of Struct c : Array[0..1000000] of LReal; END_STRUCT; END_STRUCT; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK Rows` + std + `Array[1..2,1..3] of "UT ` + "`" + `x" END_DATA_BLOCK`
	projects := map[string][]project.Input{
		"hostile":  text(hostile),
		"empty":    text(`DATA_BLOCK A { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK`),
		"factory":  files(t, exportsDir, "Smart_Factory/*.xml"),
		"pal":      files(t, exportsDir, "PS2001-pal-software/*.xml"),
		"knx":      files(t, exportsDir, "s7-knx/*.db"),
		"pac":      files(t, exportsDir, "PACFramework/*.db"),
		"openlib":  files(t, exportsDir, "siemens-open-library-wincc-oa/*.db"),
		"truth120": files(t, truthDir, "s7-1200-v4.0/*.db", "00_udts.udt"),
	}
	dir, err := filepath.Abs("../internal/gentest")
	if err != nil {
		t.Fatal(err)
	}
	tmp, replace, args := t.TempDir(), map[string]string{}, []string{"build", "-overlay", ""}
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		p := read(t, projects[name])
		var m *project.Manifest
		if name != "factory" && name != "pal" { // their numbers are in the sources
			m = numbers(t, p)
		}
		code := generate(t, p, m, gen.Options{Package: name})
		if readable := len(code.Values) > 0; readable != slices.Contains([]string{"hostile", "factory", "pal", "truth120"}, name) {
			t.Errorf("%s: %d values, omitted %+v", name, len(code.Values), code.Omitted)
		}
		file := filepath.Join(tmp, name+".go")
		if err := os.WriteFile(file, code.Source, 0o600); err != nil {
			t.Fatal(err)
		}
		replace[filepath.Join(dir, name, name+".go")] = file
		args = append(args, "github.com/otfabric/go-s7comm/internal/gentest/"+name)
	}
	overlay, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		t.Fatal(err)
	}
	args[2] = filepath.Join(tmp, "overlay.json")
	if err := os.WriteFile(args[2], overlay, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestNames(t *testing.T) {
	const src = `TYPE UT_Axis STRUCT x : Int; END_STRUCT END_TYPE
DATA_BLOCK "my motor"` + std + `STRUCT b_on : Bool; _on : Bool; a1_2 : Int; "a.b" : UT_Axis; s : Struct y : Int; END_STRUCT; "---" : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK B` + std + `STRUCT x : Int; END_STRUCT; END_DATA_BLOCK`
	p := read(t, text(src))
	names := func(o gen.Options) string {
		code := generate(t, p, numbers(t, p), o)
		var s []string
		for _, v := range code.Values {
			s = append(s, v.Go)
		}
		return strings.Join(s, " ")
	}
	if got := names(gen.Options{Names: []string{"MY MOTOR"}}); got != "MyMotor MyMotorBOn MyMotorXOn MyMotorA1_2 MyMotorAB MyMotorS MyMotorX" {
		t.Error(got)
	}
	o := gen.Options{Names: []string{"my motor"}, Rename: map[string]string{
		"my motor": "Drive", "My Motor.B_on": "On", `my motor."a.b"`: "Axis", "my motor.s": "State", "my motor.s.y": "Why", "ut_axis": "Position",
	}}
	if got := names(o); got != "Drive DriveOn DriveXOn DriveA1_2 DriveAxis DriveState DriveX" {
		t.Error(got)
	}
	source := string(generate(t, p, numbers(t, p), o).Source)
	for _, s := range []string{"type DriveDBState struct", "type Position struct", "Why int16", `s7name:"b_on"`} {
		if !strings.Contains(source, s) {
			t.Errorf("no %s in\n%s", s, source)
		}
	}
	if strings.Contains(source, "BDB") {
		t.Error("a block that was not chosen is there")
	}
}

const tagXML = `<Document><Engineering version="V18" /><SW.Tags.PlcTagTable ID="0"><AttributeList><Name>T</Name></AttributeList><ObjectList>
<SW.Tags.PlcTag ID="1" CompositionName="Tags"><AttributeList><DataTypeName>Int</DataTypeName><LogicalAddress>%MW0</LogicalAddress><Name>t</Name></AttributeList></SW.Tags.PlcTag>
</ObjectList></SW.Tags.PlcTagTable></Document>`

func TestErrors(t *testing.T) {
	block := func(name, members string) string {
		return `DATA_BLOCK "` + name + `"` + std + "STRUCT " + members + " END_STRUCT; END_DATA_BLOCK\n"
	}
	motor := block("Motor", "a : Int; b : Struct c : Int; END_STRUCT;")
	for name, tc := range map[string]struct {
		source string
		o      gen.Options
		kind   error
		text   string
	}{
		"package":               {motor, gen.Options{Package: "a b"}, gen.ErrName, "a b is no name for a package"},
		"package _":             {motor, gen.Options{Package: "_"}, gen.ErrName, "_ is no name"},
		"no such name":          {motor, gen.Options{Names: []string{"Moter\n"}}, gen.ErrName, `no data block and no tag "Moter\n"`},
		"rename to no name":     {motor, gen.Options{Rename: map[string]string{"Motor": "motor"}}, gen.ErrName, "motor for Motor is not an exported name"},
		"rename twice":          {motor, gen.Options{Rename: map[string]string{"Motor": "A", "motor": "B"}}, gen.ErrName, "renamed twice"},
		"rename nothing":        {motor, gen.Options{Rename: map[string]string{"Motor.x": "A"}}, gen.ErrName, "nothing to rename is called motor.x"},
		"two blocks":            {block("a_b", "x : Int;") + block("a b", "x : Int;"), gen.Options{}, gen.ErrName, "are both AB"},
		"two members":           {block("M", "a_b : Int; aB : Int;"), gen.Options{}, gen.ErrName, "M.a_b and M.aB are both AB in M"},
		"a member and a type":   {block("M", "a : Int;") + block("MA", "a : Int;"), gen.Options{}, gen.ErrName, "are both MA in the package"},
		"in a structure":        {block("M", "s : Struct a_b : Int; aB : Int; END_STRUCT;"), gen.Options{}, gen.ErrName, "both AB in M.s"},
		"a type and a block":    {`TYPE MDB STRUCT a : Int; END_STRUCT END_TYPE ` + block("M", "a : MDB;"), gen.Options{}, gen.ErrName, "both MDB"},
		"size, members":         {motor, gen.Options{Size: 100}, gen.ErrLimit, "choose fewer names"},
		"size, values":          {motor, gen.Options{Size: 250}, gen.ErrLimit, "choose fewer names"},
		"size, a member":        {motor, gen.Options{Size: 480}, gen.ErrLimit, "choose fewer names"},
		"size, all of the file": {motor, gen.Options{Size: 700}, gen.ErrLimit, "choose fewer names"},
		"size, left out":        {"DATA_BLOCK M { S7_Optimized_Access := 'TRUE' } STRUCT a : X; END_STRUCT; END_DATA_BLOCK", gen.Options{Size: 10}, gen.ErrLimit, "choose fewer names"},
		"size, a declared one":  {"DATA_BLOCK M { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK", gen.Options{Size: 60}, gen.ErrLimit, "choose fewer names"},
		"size, a tag":           {motor, gen.Options{Size: 100, Names: []string{"t"}}, gen.ErrLimit, "choose fewer names"},
		"size, a missing type":  {"DATA_BLOCK M { S7_Optimized_Access := 'TRUE' } STRUCT a : X; END_STRUCT; END_DATA_BLOCK", gen.Options{Size: 3}, gen.ErrLimit, "choose fewer names"},
		"size, no member":       {"DATA_BLOCK M { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK", gen.Options{Size: 1}, gen.ErrLimit, "choose fewer names"},
	} {
		tag := project.Input{Name: "t.xml", Data: []byte(tagXML)}
		p := read(t, append(text(tc.source), tag))
		if tc.o.Names == nil {
			tc.o.Names = []string{p.Blocks[0].Name}
			if len(p.Blocks) > 1 {
				tc.o.Names = append(tc.o.Names, p.Blocks[1].Name)
			}
		}
		code, err := gen.Generate(p, numbers(t, p), tc.o)
		if code != nil || !errors.Is(err, tc.kind) || !strings.Contains(err.Error(), tc.text) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A limit is an error wherever it is reached, and never code that ends early.
func TestSize(t *testing.T) {
	k := keptProjects(t)[0]
	p := read(t, k.sources)
	full := generate(t, p, k.manifest, gen.Options{}).Source
	for size := 1; size < len(full); size += 5 {
		if code, err := gen.Generate(p, k.manifest, gen.Options{Size: size}); code != nil || !errors.Is(err, gen.ErrLimit) {
			t.Fatalf("with %d bytes: %v", size, err)
		}
	}
}

// The generator is for offline use: it reaches no network and no process, and imports
// nothing of this module that talks to a controller.
func TestOffline(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/otfabric/go-s7comm/"
	allowed := []string{module + "gen", module + "project", module + "internal/marker", module + "internal/plctype", module + "model/codec"}
	for _, p := range strings.Fields(string(out)) {
		if p == "net" || strings.HasPrefix(p, "net/") || p == "os/exec" || strings.HasPrefix(p, "github.com/") && !slices.Contains(allowed, p) {
			t.Errorf("depends on %s", p)
		}
	}
}

// An offset that the manifest gives and that is not the computed one stops everything.
func TestConflict(t *testing.T) {
	k := keptProjects(t)[0]
	data := bytes.Replace(files(t, "testdata/plant", "manifest.json")[0].Data, []byte(`"Speed": "0.0"`), []byte(`"Speed": "2.0"`), 1)
	if code, err := gen.Generate(read(t, k.sources), manifest(t, "m.json", data), gen.Options{}); code != nil || !errors.Is(err, project.ErrConflict) {
		t.Errorf("%v, %v", code, err)
	}
	// Without all offsets the layout is not verified, and the code says so.
	data = bytes.Replace(files(t, "testdata/plant", "manifest.json")[0].Data, []byte(`"Speed": "0.0",`), nil, 1)
	code := generate(t, read(t, k.sources), manifest(t, "m.json", data), gen.Options{Names: []string{"Motor"}})
	if code.Values[0].State != project.StateComputed || !bytes.Contains(code.Source, []byte("nothing has confirmed them")) {
		t.Errorf("%+v\n%s", code.Values, code.Source)
	}
}

// Without a manifest nothing says which data block of the controller it is, and two
// with one number say it no better.
func TestNumbers(t *testing.T) {
	code := generate(t, read(t, files(t, truthDir, "*.db", "*.udt")), nil, gen.Options{})
	if len(code.Values) != 0 || !bytes.Contains(code.Source, []byte("\ntype GTArrayStdDB struct {")) {
		t.Errorf("%d values", len(code.Values))
	}
	blocks := files(t, exportsDir, "Smart_Factory/DB_AI.xml")
	other := bytes.Replace(blocks[0].Data, []byte("<Name>AI</Name>"), []byte("<Name>AI2</Name>"), 1)
	if bytes.Equal(other, blocks[0].Data) {
		other = bytes.Replace(other, []byte("<Name>DB_AI</Name>"), []byte("<Name>AI2</Name>"), 1)
	}
	code = generate(t, read(t, append(blocks, project.Input{Name: "b.xml", Data: other})), nil, gen.Options{})
	if len(code.Values) != 0 || len(code.Omitted) != 2 {
		t.Errorf("two blocks with one number: %+v, %+v", code.Values, code.Omitted)
	}
}

// Generated code depends on the declarations, and a line added to a source changes
// only the digest of that file.
func TestOnlySourcesChange(t *testing.T) {
	k := keptProjects(t)[0]
	before := strings.Split(string(generate(t, read(t, k.sources), k.manifest, gen.Options{}).Source), "\n")
	k.sources[0].Data = append([]byte("// a comment\n"), k.sources[0].Data...)
	after := strings.Split(string(generate(t, read(t, k.sources), k.manifest, gen.Options{}).Source), "\n")
	changed := 0
	for i := range before {
		if before[i] != after[i] {
			changed++
			if !strings.Contains(before[i], "blocks.db, SHA-256") {
				t.Errorf("%s became %s", before[i], after[i])
			}
		}
	}
	if changed != 1 || len(before) != len(after) {
		t.Errorf("%d lines changed", changed)
	}
}

// typeCheck fails for code that the compiler would not take.
func typeCheck(t *testing.T, source []byte) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "a.go", source, parser.SkipObjectResolution)
	if err == nil {
		_, err = (&types.Config{Importer: imports()}).Check("a", fset, []*ast.File{file}, nil)
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, source)
	}
}

// imports loads each package once, from its source, and without cgo: that needs a C
// compiler for the architecture of the test, which a 32-bit run on a 64-bit machine
// does not have.
var imports = sync.OnceValue(func() types.Importer {
	build.Default.CgoEnabled = false
	return importer.ForCompiler(token.NewFileSet(), "source", nil)
})

// Whatever is read as a project gives code, or an error of this package.
func FuzzGenerate(f *testing.F) {
	for _, k := range keptProjects(f) {
		for _, in := range k.sources {
			f.Add(in.Data)
		}
	}
	f.Add([]byte(`DATA_BLOCK "a.b"` + std + "Array[0..1,5..5] of Bool END_DATA_BLOCK"))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := project.Read(project.Input{Name: "a", Data: data})
		if err != nil {
			return
		}
		blocks := map[string]map[string]int{}
		for i, b := range p.Blocks {
			blocks[b.Name] = map[string]int{"number": cmp.Or(b.Number, i+1)}
		}
		var m *project.Manifest
		if b, err := json.Marshal(map[string]any{"format": project.ManifestFormat, "source": "a", "family": "S7-1500", "blocks": blocks}); err == nil {
			m, _ = project.ReadManifest(project.Input{Name: "m", Data: b})
		}
		code, err := gen.Generate(p, m, gen.Options{Size: 1 << 20})
		if err != nil {
			if !errors.Is(err, gen.ErrName) && !errors.Is(err, gen.ErrLimit) {
				t.Fatal(err)
			}
			return
		}
		typeCheck(t, code.Source)
		if again, err := gen.Generate(p, m, gen.Options{Size: 1 << 20}); err != nil || !bytes.Equal(again.Source, code.Source) {
			t.Fatalf("another output for the same project: %v", err)
		}
	})
}

// The name of a file says nothing to Go: a line of a comment that begins with +build would
// leave the code out of a build, without an error.
func TestSourceNameIsNoConstraint(t *testing.T) {
	const block = "DATA_BLOCK B STRUCT a : Int; END_STRUCT; END_DATA_BLOCK"
	for name, want := range map[string]string{
		"+build ignore.db":   `//	"+build ignore.db", SHA-256 `,
		" +build ignore.db":  `//	" +build ignore.db", SHA-256 `,
		"+plant.db":          `//	"+plant.db", SHA-256 `,
		"go:build ignore.db": "//	go:build ignore.db, SHA-256 ",
		"a +build ignore.db": "//	a +build ignore.db, SHA-256 ",
		"generate echo x.db": "//	generate echo x.db, SHA-256 ",
	} {
		p := read(t, []project.Input{{Name: name, Data: []byte(block)}})
		source := string(generate(t, p, nil, gen.Options{}).Source)
		if !strings.Contains(source, "\n"+want) {
			t.Errorf("%q: no line %q in\n%s", name, want, source)
		}
		m := &project.Manifest{Name: name, Source: name}
		with := string(generate(t, p, m, gen.Options{}).Source)
		if !strings.Contains(with, strings.TrimSuffix(want, "SHA-256 ")+"a manifest: ") {
			t.Errorf("%q: another line for the manifest in\n%s", name, with)
		}
		for _, text := range []string{source, with} {
			for line := range strings.Lines(text) {
				if line = strings.TrimSpace(line); constraint.IsGoBuild(line) || constraint.IsPlusBuild(line) {
					t.Errorf("%q: %s", name, line)
				}
			}
		}
	}
}
