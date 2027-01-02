// SPDX-License-Identifier: MIT

package gen_test

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/gen"
	"github.com/otfabric/go-s7comm/plus/internal/gentest"
	"github.com/otfabric/go-s7comm/project"
)

var update = flag.Bool("update", false, "write the kept code again")

const optimized = " { S7_Optimized_Access := 'TRUE' } "

func text(s string) []project.Input { return []project.Input{{Name: "a.db", Data: []byte(s)}} }

func read(t testing.TB, in []project.Input) *project.Project {
	t.Helper()
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// plant returns the files of testdata/plant.
func plant(t testing.TB) []project.Input {
	t.Helper()
	return files(t, "plant", "Pump.xml", "blocks.db", "tags.xml", "types.udt")
}

func files(t testing.TB, dir string, names ...string) (in []project.Input) {
	t.Helper()
	for _, name := range names {
		b, err := os.ReadFile("testdata/" + dir + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		in = append(in, project.Input{Name: name, Data: b})
	}
	return in
}

func generate(t testing.TB, p *project.Project, o gen.Options) *gen.Code {
	t.Helper()
	code, err := gen.Generate(p, o)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// The code of these projects is the kept code, in whatever order the sources come. The
// compiler, the linters, the tests of package typed and those with a server see it there.
func TestKept(t *testing.T) {
	for pkg, in := range map[string][]project.Input{"plant": plant(t), "harness": files(t, "harness", "Plant.xml", "blocks.db", "tags.xml")} {
		name := "../internal/gentest/" + pkg + "/" + pkg + ".go"
		code := generate(t, read(t, in), gen.Options{Package: pkg})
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
		slices.Reverse(in)
		again := generate(t, read(t, in), gen.Options{Package: pkg})
		if !bytes.Equal(code.Source, want) || !bytes.Equal(again.Source, want) {
			t.Errorf("%s is not what the generator writes: look at the difference, and run go test ./gen -run TestKept -update", name)
		}
	}
}

// What each thing in the plant became, and what has no name.
func TestPlant(t *testing.T) {
	code := generate(t, read(t, plant(t)), gen.Options{Names: []string{"Motor", "Data block.1", "Curve", "Legacy", "Pump", "Start button", "Level", "Level now", "Setpoint", "Delay", "Parts", "Lost"}})
	var got []string
	for _, v := range code.Values {
		group := ""
		if v.Group {
			group = " (group)"
		}
		got = append(got, v.Name+": "+v.Go+group)
	}
	want := []string{
		"Data block.1: DataBlock1 (group)", `"Data block.1".Ready: DataBlock1Ready`, `"Data block.1".Speed: DataBlock1Speed`, `"Data block.1".Last error: DataBlock1LastError`, `"Data block.1".Label: DataBlock1Label`,
		"Legacy: Legacy (group)", "Legacy.Count: LegacyCount",
		"Motor: Motor (group)", "Motor.Speed: MotorSpeed", "Motor.Running: MotorRunning", "Motor.Speed, set: MotorSpeedSet", "Motor.Counts: MotorCounts", "Motor.Grid: MotorGrid",
		"Motor.Axis: MotorAxis", "Motor.Limits: MotorLimits", "Motor.Started: MotorStarted", "Motor.Name: MotorName", "Motor.Names: MotorNames",
		"Motor.Drive: MotorDrive (group)", "Motor.Drives: MotorDrives (group)", "Motor.Log: MotorLog (group)",
		"Pump: Pump (group)", "Pump.On: PumpOn", "Pump.Joint: PumpJoint",
		"Level: Level", "Setpoint: Setpoint", "Start button: StartButton",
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
	const ramp = "the project does not have the members of the type IEC_TIMER"
	want = []string{
		"Curve: a data block of a function block, of a type of the controller or of an array: nothing shows how a CPU describes it",
		"Legacy.Valve: the type UT_Valve is not known",
		`Legacy.Open: the limits [0..#LAST] are not known`,
		"UT_Drive.Ramp: " + ramp,
		"Motor.Delay: " + ramp,
		"Motor.Drive: as a whole: it has the member UT_Drive.Ramp: " + ramp,
		"Motor.Drives: as a whole: it has the member UT_Drive.Ramp: " + ramp,
		"Motor.Log: as a whole: package plus reads at most 4096 addresses for one value",
		"Delay: package plus reads no timers and counters: nothing says how their values travel",
		"Level now: %IW64:P is past the process image, and nothing shows how a CPU lists that",
		"Lost: no address, or one that is not understood or does not fit its type: \"\"",
		"Parts: package plus reads no timers and counters: nothing says how their values travel",
	}
	if !slices.Equal(got, want) {
		t.Errorf("omitted:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// What nobody can compare or read is named with the reason, and not guessed.
func TestExcluded(t *testing.T) {
	p := read(t, text(`TYPE nvtMode : USInt ( OFF := 0, "on" := 1 ); END_TYPE
DATA_BLOCK A`+optimized+`STRUCT b : Struct END_STRUCT; c : Struct d : V; END_STRUCT; m : nvtMode; s : String[#LONG]; e : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK B`+optimized+`KNOW_HOW_PROTECT STRUCT a : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK C { S7_Optimized_Access := 'TRUE'; IsKnowHowProtected := 'true' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK D`+optimized+`FB_Motor END_DATA_BLOCK
DATA_BLOCK E`+optimized+`IEC_TIMER END_DATA_BLOCK
DATA_BLOCK F`+optimized+`STRUCT a : nvtMode; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK G`+optimized+`STRUCT a : Array[0..1048576] of Byte; b : Array[1..524288] of Word; c : Array[1..524289] of Word; d : Array[1..4096] of LReal; e : Array[1..4097] of LReal; f : Array[0..1,0..3] of Int; g : Array[1..513] of DTL; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK H { IsKnowHowProtected := 'False' } STRUCT a : C_ALARM_S; b : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK I { IsKnowHowProtected := 'perhaps' } STRUCT a : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK J`+optimized+`STRUCT a : Struct b : Struct c : Array[1..1000, 1..600] of Int; END_STRUCT; d : Int; END_STRUCT; END_STRUCT; END_DATA_BLOCK`))
	code := generate(t, p, gen.Options{})
	var got []string
	for _, o := range code.Omitted {
		got = append(got, o.Name+": "+o.Why)
	}
	const slice = "; and the elements of an array with more than 524288 values have no typed name: plus.Program.Variable reads them"
	const special = ": a data block of a function block, of a type of the controller or of an array: nothing shows how a CPU describes it"
	want := []string{
		"A.b: a structure without members",
		"A.c.d: the project does not have the members of the type V",
		"A.c: none of its members has a type for Go",
		"A.m: nothing shows how a CPU describes the named value type nvtMode",
		"A.s: the length [#LONG] is not known",
		"B: know-how protection: the source can lack members",
		"C: know-how protection: the source can lack members",
		"D" + special,
		"E" + special,
		"F.a: nothing shows how a CPU describes the named value type nvtMode",
		"F: none of its members has a type for Go",
		"G.a: as a whole: package plus reads at most 1048576 octets for one value" + slice,
		"G.c: as a whole: package plus reads at most 1048576 octets for one value" + slice,
		"G.e: as a whole: package plus reads at most 4096 addresses for one value",
		"G.g: as a whole: package plus reads at most 4096 addresses for one value",
		"H.a: package plus reads no value of the type C_ALARM_S",
		"I: know-how protection: the source can lack members",
		"J.a: as a whole: package plus reads at most 4096 addresses for one value" + slice,
	}
	if !slices.Equal(got, want) {
		t.Errorf("omitted:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	typeCheck(t, code.Source)
	for _, want := range []string{
		"_ struct{} `s7name:\"b\" s7omitted:\"a structure without members\"`",
		"A []uint8 `s7type:\"Array[0..1048576] of Byte\" s7name:\"a\"`",
		"F [2][4]int16 `s7type:\"Array[0..1, 0..3] of Int\" s7name:\"f\"`",
	} {
		if !strings.Contains(strings.Join(strings.Fields(string(code.Source)), " "), want) {
			t.Errorf("the code has no %s", want)
		}
	}
}

// What a project can have only when somebody made it in Go is left out too, or is an error, and
// never code that is wrong.
func TestByHand(t *testing.T) {
	member := func(name string, typ project.Type) project.Member { return project.Member{Name: name, Type: typ} }
	integer := project.Type{Kind: project.KindElementary, Name: "Int"}
	strange := func(change func(*project.Type)) project.Type { typ := integer; change(&typ); return typ }
	p := &project.Project{Blocks: []project.DataBlock{{Name: "A", Members: []project.Member{
		member(`a"b`, integer), member("", integer), member("ok", integer),
		member("length", strange(func(t *project.Type) { t.Length = 7 })),
		member("limits", strange(func(t *project.Type) { t.Dimensions = []project.Dimension{{Low: 2, High: 1}} })),
		member("user", project.Type{Kind: project.KindUser, Name: "U"}),
		member("kind", project.Type{Kind: "other", Name: "W"}),
	}}, {Name: `B"`, Members: []project.Member{member("x", integer)}}},
		Tables: []project.TagTable{{Tags: []project.Tag{{Name: `T"`, Type: integer, State: project.StateGiven, At: project.Address{Area: project.AreaMemory}}}}}}
	circle := []project.Member{member("x", integer), member("c", integer)}
	circle[1].Type = project.Type{Kind: project.KindStruct, Name: "Struct", Members: circle, Dimensions: []project.Dimension{{Low: 0, High: 1}}}
	p.Blocks[0].Members = append(p.Blocks[0].Members, member("itself", project.Type{Kind: project.KindStruct, Name: "Struct", Members: circle}))
	code := generate(t, p, gen.Options{})
	if len(code.Values) != 3 || code.Values[1].Name != "A.ok" || !code.Values[2].Group || len(code.Omitted) != 10 {
		t.Errorf("%+v\n%+v", code.Values, code.Omitted)
	}
	typeCheck(t, code.Source)
}

// Names that Go would take for something else give code that compiles, and so does nothing.
func TestCompiles(t *testing.T) {
	hostile := `TYPE "UT ` + "`" + `x" STRUCT a : Int; END_STRUCT END_TYPE
DATA_BLOCK "type"` + optimized + `STRUCT "a` + "`" + `b" : Int; "func" : "UT ` + "`" + `x"; "1st" : Bool; "a\b, c" : Real; "日本" : Int; "*/ x" : Int; "s7type:0" : Struct "%s%d" : LDT; END_STRUCT; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK "time"` + optimized + `STRUCT typed : Date; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK "a.b[1]"` + optimized + `STRUCT "x.y" : Int; "z[2]" : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK Big` + optimized + `STRUCT a : Array[0..1000000] of Struct b : Array[0..1000000] of Struct c : Array[0..1000000] of LReal; END_STRUCT; END_STRUCT; END_STRUCT; END_DATA_BLOCK`
	code := generate(t, read(t, text(hostile)), gen.Options{})
	if len(code.Values) != 15 {
		t.Errorf("%d values: %+v", len(code.Values), code.Values)
	}
	typeCheck(t, code.Source)
	typeCheck(t, generate(t, read(t, text("")), gen.Options{}).Source)
}

func TestNames(t *testing.T) {
	const src = `TYPE UT_Axis STRUCT x : Int; END_STRUCT END_TYPE
DATA_BLOCK "my motor"` + optimized + `STRUCT b_on : Bool; _on : Bool; a1_2 : Int; "a.b" : UT_Axis; s : Struct y : Int; END_STRUCT; "---" : Int; END_STRUCT; END_DATA_BLOCK
DATA_BLOCK B` + optimized + `STRUCT x : Int; END_STRUCT; END_DATA_BLOCK`
	p := read(t, text(src))
	names := func(o gen.Options) string {
		var s []string
		for _, v := range generate(t, p, o).Values {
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
	source := string(generate(t, p, o).Source)
	for _, s := range []string{"type DriveDBState struct", "type Position struct", "Why int16", `s7name:"b_on"`} {
		if !strings.Contains(source, s) {
			t.Errorf("no %s in\n%s", s, source)
		}
	}
	if strings.Contains(source, "BDB") {
		t.Error("a block that was not chosen is there")
	}
}

func TestSameNamesAsClassic(t *testing.T) {
	// Package gen of the root module has names for blocks with standard access only.
	standard := func(in []project.Input) []project.Input {
		for i := range in {
			in[i].Data = bytes.ReplaceAll(in[i].Data, []byte("Access := 'TRUE'"), []byte("Access := 'FALSE'"))
		}
		return in
	}
	hostile := `DATA_BLOCK "my motor"` + optimized + `STRUCT b_on : Bool; _on : Bool; a1_2 : Int; a12 : Int; "a.b" : Struct y : Int; "1st" : Real; END_STRUCT; "---" : Int;
"日本" : Int; "éa ß" : Int; "ǆ" : Int; "a\b, c" : Int; END_STRUCT; END_DATA_BLOCK`
	for name, tt := range map[string]struct {
		in     []project.Input
		rename map[string]string
		both   int
		ours   []string
		theirs []string
	}{
		// Package gen of the root module has names only for what has standard access and a place,
		// and reads arrays, timers and counters.
		"plant": {
			plant(t), nil, 117,
			[]string{
				"var DataBlock1", "var DataBlock1Label", "var DataBlock1LastError", "var DataBlock1Ready", "var DataBlock1Speed",
				"var Legacy", "var LegacyCount", "var Pump", "var PumpJoint", "var PumpOn",
			}, []string{"var Curve", "var Delay", "var Parts"},
		},
		"hostile": {text(hostile), nil, 25, nil, nil},
		"renamed": {text(hostile), map[string]string{"my motor": "Drive", `my motor."a.b"`: "Axis"}, 25, nil, nil},
	} {
		n, err := gentest.SameNames(read(t, standard(tt.in)), tt.rename)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if n.Both != tt.both || n.Differ != nil || !slices.Equal(n.Plus, tt.ours) || !slices.Equal(n.Classic, tt.theirs) {
			t.Errorf("%s: %d names are the same, want %d\ndiffer: %q\nonly here: %q\nonly there: %q", name, n.Both, tt.both, n.Differ, n.Plus, n.Classic)
		}
	}
}

func TestErrors(t *testing.T) {
	block := func(name, members string) string {
		return `DATA_BLOCK "` + name + `"` + optimized + "STRUCT " + members + " END_STRUCT; END_DATA_BLOCK\n"
	}
	motor := block("Motor", "a : Int; b : Struct c : Int; END_STRUCT;")
	for name, tc := range map[string]struct {
		source string
		o      gen.Options
		kind   error
		text   string
	}{
		"package":                   {motor, gen.Options{Package: "a b"}, gen.ErrName, "a b is no name for a package"},
		"package _":                 {motor, gen.Options{Package: "_"}, gen.ErrName, "_ is no name"},
		"package, a word of Go":     {motor, gen.Options{Package: "func"}, gen.ErrName, "func is no name"},
		"no such name":              {motor, gen.Options{Names: []string{"Moter\n"}}, gen.ErrName, `no data block and no tag "Moter\n"`},
		"rename to no name":         {motor, gen.Options{Rename: map[string]string{"Motor": "motor"}}, gen.ErrName, "motor for Motor is not an exported name"},
		"rename twice":              {motor, gen.Options{Rename: map[string]string{"Motor": "A", "motor": "B"}}, gen.ErrName, "renamed twice"},
		"rename nothing":            {motor, gen.Options{Rename: map[string]string{"Motor.x": "A"}}, gen.ErrName, "nothing to rename is called motor.x"},
		"two blocks":                {block("a_b", "x : Int;") + block("a b", "x : Int;"), gen.Options{}, gen.ErrName, "are both AB"},
		"two members":               {block("M", "a_b : Int; aB : Int;"), gen.Options{}, gen.ErrName, "M.a_b and M.aB are both AB in M"},
		"two members of one letter": {block("M", "a : Int; \"a \" : Int;"), gen.Options{}, gen.ErrName, "are both A in M"},
		"a member and a type":       {block("M", "a : Int;") + block("MA", "a : Int;"), gen.Options{}, gen.ErrName, "are both MA in the package"},
		"in a structure":            {block("M", "s : Struct a_b : Int; aB : Int; END_STRUCT;"), gen.Options{}, gen.ErrName, "both AB in M.s"},
		"a type and a block":        {`TYPE MDB STRUCT a : Int; END_STRUCT END_TYPE ` + block("M", "a : MDB;"), gen.Options{}, gen.ErrName, "both MDB"},
		"two tags":                  {block("t", "a : Int;"), gen.Options{Names: []string{"t"}}, gen.ErrName, "are both T in the package"},
	} {
		p := read(t, append(text(tc.source), project.Input{Name: "t.xml", Data: []byte(tagXML)}))
		if tc.o.Names == nil {
			for _, b := range p.Blocks {
				tc.o.Names = append(tc.o.Names, b.Name)
			}
		}
		code, err := gen.Generate(p, tc.o)
		if code != nil || !errors.Is(err, tc.kind) || !strings.Contains(err.Error(), tc.text) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

const tagXML = `<Document><Engineering version="V18" /><SW.Tags.PlcTagTable ID="0"><AttributeList><Name>T</Name></AttributeList><ObjectList>
<SW.Tags.PlcTag ID="1" CompositionName="Tags"><AttributeList><DataTypeName>Int</DataTypeName><LogicalAddress>%MW0</LogicalAddress><Name>t</Name></AttributeList></SW.Tags.PlcTag>
</ObjectList></SW.Tags.PlcTagTable></Document>`

// Tags that have no name here.
func TestTags(t *testing.T) {
	types := text("TYPE U STRUCT a : Int; END_STRUCT END_TYPE TYPE nvtMode : USInt ( OFF := 0 ); END_TYPE")
	for _, tt := range []struct{ old, new, why string }{
		{"Int</DataTypeName><LogicalAddress>%MW0", "\"U\"</DataTypeName><LogicalAddress>%M0.0", "a tag that is a structure or an array: nothing shows how a CPU lists it"},
		{"Int</DataTypeName><LogicalAddress>%MW0", "\"nvtMode\"</DataTypeName><LogicalAddress>%MB0", "nothing shows how a CPU describes the named value type nvtMode"},
	} {
		if !strings.Contains(tagXML, tt.old) {
			t.Fatal(tt.old)
		}
		p := read(t, append(slices.Clone(types), project.Input{Name: "t.xml", Data: []byte(strings.Replace(tagXML, tt.old, tt.new, 1))}))
		code := generate(t, p, gen.Options{})
		if len(code.Values) != 0 || len(code.Omitted) != 1 || code.Omitted[0].Why != tt.why {
			t.Errorf("%s: %+v, %+v", tt.new, code.Values, code.Omitted)
		}
	}
}

// What can be read as a whole here is what package plus reads as a whole, at each limit.
func TestLimits(t *testing.T) {
	number := func(name string) plus.DataType {
		for i := range 256 {
			if plus.DataType(i).String() == name {
				return plus.DataType(i)
			}
		}
		t.Fatal(name)
		return 0
	}
	for _, tt := range []struct {
		typ    string
		limits []int
		whole  bool
	}{
		{"Byte", []int{1 << 20}, true}, {"Byte", []int{1<<20 + 1}, false}, {"Word", []int{1 << 19}, true}, {"Word", []int{1<<19 + 1}, false},
		{"Real", []int{1 << 18}, true}, {"Real", []int{1<<18 + 1}, false}, {"S5Time", []int{1 << 19}, true}, {"S5Time", []int{1<<19 + 1}, false},
		{"LReal", []int{4096}, true}, {"LReal", []int{4097}, false}, {"Bool", []int{4096}, true}, {"Bool", []int{4097}, false},
		{"Byte", []int{64, 64}, true}, {"Byte", []int{64, 65}, false}, {"Int", []int{2, 2, 2, 2, 2, 128}, true}, {"Int", []int{2, 2, 2, 2, 2, 129}, false},
	} {
		typ, member := project.Type{Kind: project.KindElementary, Name: tt.typ}, plus.Member{Name: "x", ID: 9, DataType: number(tt.typ)}
		for _, n := range tt.limits {
			typ.Dimensions = append(typ.Dimensions, project.Dimension{Low: 1, High: n})
			member.Dimensions = append(member.Dimensions, plus.Dimension{Lower: 1, Count: uint32(n)})
		}
		code := generate(t, &project.Project{Blocks: []project.DataBlock{{Name: "D", Members: []project.Member{{Name: "x", Type: typ}}}}}, gen.Options{})
		program := &plus.Program{Blocks: []plus.Block{{ID: 0x8A0E0001, Class: plus.ClassDataBlock, Name: "D", Number: 1, Type: &plus.Type{ID: 1, Members: []plus.Member{member}}}}}
		_, err := program.Variable("D.x")
		if code.Values[1].Group == tt.whole || (err == nil) != tt.whole || err != nil && !errors.Is(err, plus.ErrLimit) {
			t.Errorf("%s %v: %+v, %v", tt.typ, tt.limits, code.Values[1], err)
		}
	}
}

// The same limits hold for structures, for all of their members together. And the size of a Go
// type is limited with what is in it: an array of large elements is a slice.
func TestLimitsOfStructures(t *testing.T) {
	arrays := func(typ string, counts ...int) (ms []project.Member) {
		for i, n := range counts {
			ms = append(ms, project.Member{Name: "m" + strconv.Itoa(i), Type: project.Type{Kind: project.KindElementary, Name: typ, Dimensions: []project.Dimension{{Low: 1, High: n}}}})
		}
		return ms
	}
	for _, tt := range []struct {
		members  []project.Member
		count    int
		group    bool
		typeOf   string
		dataType plus.DataType
	}{
		{arrays("Bool", 2048, 2048), 1, false, "[1]DDBX", 1},
		{arrays("Bool", 2048, 2049), 1, true, "[1]DDBX", 1},
		{arrays("Bool", 2048), 2, false, "[2]DDBX", 1},
		{arrays("Bool", 2048), 3, true, "[3]DDBX", 1},
		{arrays("Byte", 1<<20+1, 1), 1, true, "[1]DDBX", 2},
		{arrays("Byte", 1, 1<<20+1), 1, true, "[1]DDBX", 2},
		{arrays("Byte", 300, 300), 800, false, "[800]DDBX", 2},
		{arrays("Byte", 300, 300), 1000, false, "[]DDBX", 2},
	} {
		name := fmt.Sprint(tt.count, tt.typeOf, len(tt.members))
		typ := project.Type{Kind: project.KindStruct, Members: tt.members, Dimensions: []project.Dimension{{Low: 1, High: tt.count}}}
		code := generate(t, &project.Project{Blocks: []project.DataBlock{{Name: "D", Members: []project.Member{{Name: "x", Type: typ}}}}}, gen.Options{})
		got := code.Values[1]
		if got.Group != tt.group || !strings.Contains(string(code.Source), "Member["+tt.typeOf+"](D, ") && !strings.Contains(string(code.Source), "MemberGroup["+tt.typeOf+"](D, ") {
			t.Errorf("%s: %+v\n%s", name, got, code.Source)
		}
		in := &plus.Type{ID: 2}
		for i, m := range tt.members {
			in.Members = append(in.Members, plus.Member{Name: m.Name, ID: uint32(i + 1), DataType: tt.dataType, Dimensions: []plus.Dimension{{Lower: 1, Count: uint32(m.Type.Dimensions[0].High)}}})
		}
		member := plus.Member{Name: "x", ID: 9, DataType: 17, Struct: in, Dimensions: []plus.Dimension{{Lower: 1, Count: uint32(tt.count)}}}
		program := &plus.Program{Blocks: []plus.Block{{ID: 0x8A0E0001, Class: plus.ClassDataBlock, Name: "D", Number: 1, Type: &plus.Type{ID: 1, Members: []plus.Member{member}}}}}
		if _, err := program.Variable("D.x"); (err != nil) != tt.group || err != nil && !errors.Is(err, plus.ErrLimit) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A limit is an error wherever it is reached, and never code that ends early.
func TestSize(t *testing.T) {
	p := read(t, plant(t))
	full := generate(t, p, gen.Options{}).Source
	for size := 1; size < len(full); size += 7 {
		if code, err := gen.Generate(p, gen.Options{Size: size}); code != nil || !errors.Is(err, gen.ErrLimit) {
			t.Fatalf("with %d bytes: %v", size, err)
		}
	}
	generate(t, p, gen.Options{Size: 2 * len(full)})
}

// The generator is for offline use: it reaches no network and no process, and imports nothing
// that talks to a controller. What it needs of the root module is package project.
func TestOffline(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/otfabric/go-s7comm/"
	allowed := []string{module + "plus/gen", module + "plus/internal/decl", module + "project"}
	for p := range strings.FieldsSeq(string(out)) {
		if p == "net" || strings.HasPrefix(p, "net/") || p == "os/exec" || strings.HasPrefix(p, "github.com/") && !slices.Contains(allowed, p) {
			t.Errorf("depends on %s", p)
		}
	}
}

// Nothing in the code writes, or speaks of who may. Numbers of blocks are all that it has of a
// CPU.
func TestReadOnly(t *testing.T) {
	code := generate(t, read(t, plant(t)), gen.Options{})
	for _, word := range []string{"Write", "Writable", "permit", "Marker", "Digest", "Offset"} {
		if bytes.Contains(code.Source, []byte(word)) {
			t.Errorf("the code has the word %s", word)
		}
	}
	used := map[string]bool{}
	f, err := parser.ParseFile(token.NewFileSet(), "a.go", code.Source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok && s.X.(*ast.Ident).Name == "typed" {
			used[s.Sel.Name] = true
		}
		return true
	})
	if got := slices.Sorted(maps.Keys(used)); !slices.Equal(got, []string{"DataBlock", "Member", "MemberGroup", "Tag"}) {
		t.Errorf("the code uses %q of package typed", got)
	}
}

// typeCheck fails for code that the compiler would not take.
func typeCheck(t testing.TB, source []byte) {
	t.Helper()
	if err := gentest.TypeCheck(source); err != nil {
		t.Fatalf("%v\n%s", err, source)
	}
}

// Whatever is read as a project gives code, or an error of this package. The code
// compiles, is the same again, and has the names of the root module.
func FuzzGenerate(f *testing.F) {
	for _, in := range plant(f) {
		f.Add(in.Data)
	}
	f.Add([]byte(`DATA_BLOCK "a.b"` + optimized + "Array[0..1,5..5] of Bool END_DATA_BLOCK"))
	f.Add([]byte(`DATA_BLOCK A` + optimized + "STRUCT \"func\" : Array[0..1,5..5] of Bool; \"a`\" : String[1]; END_STRUCT; END_DATA_BLOCK"))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := project.Read(project.Input{Name: "a", Data: data})
		if err != nil {
			return
		}
		code, err := gen.Generate(p, gen.Options{Size: 1 << 20})
		if err != nil {
			if !errors.Is(err, gen.ErrName) && !errors.Is(err, gen.ErrLimit) {
				t.Fatal(err)
			}
			return
		}
		typeCheck(t, code.Source)
		if again, err := gen.Generate(p, gen.Options{Size: 1 << 20}); err != nil || !bytes.Equal(again.Source, code.Source) {
			t.Fatalf("another output for the same project: %v", err)
		}
		if n, err := gentest.SameNames(p, nil); err == nil && n.Differ != nil {
			t.Fatalf("%q", n.Differ)
		}
	})
}

// Nothing in the files that were read can make the compiler treat the code otherwise: no name
// of a file, a block or a tag becomes a build constraint or another directive, and the line with
// the digest of the file stays.
func TestNoDirectives(t *testing.T) {
	const block = `DATA_BLOCK "%s" { S7_Optimized_Access := 'TRUE' } STRUCT "%[1]s" : Int; END_STRUCT; END_DATA_BLOCK`
	for _, name := range []string{"+build linux", " +build linux", "\t+build linux", "go:build linux", "/go:build linux", "\n//go:build linux", "line a.go:1", "go:embed a", "export A", "#a"} {
		p := read(t, []project.Input{{Name: name, Data: fmt.Appendf(nil, block, strings.Map(func(r rune) rune {
			if r < ' ' {
				return -1
			}
			return r
		}, name))}})
		source := generate(t, p, gen.Options{}).Source
		if !bytes.Contains(source, []byte(p.Sources[0].SHA256)) {
			t.Errorf("%q: the digest is gone:\n%s", name, source)
		}
		for line := range bytes.Lines(source) {
			line := strings.TrimSpace(string(line))
			if constraint.IsGoBuild(line) || constraint.IsPlusBuild(line) || strings.HasPrefix(line, "//") && !strings.HasPrefix(line, "// ") && !strings.HasPrefix(line, "//\t") && line != "//" {
				t.Errorf("%q: the line %q", name, line)
			}
		}
		for _, system := range []string{"linux", "windows"} {
			c := build.Default
			c.GOOS, c.OpenFile = system, func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(source)), nil }
			if ok, err := c.MatchFile("", "plc.go"); !ok || err != nil {
				t.Errorf("%q: %v, %v for %s", name, ok, err, system)
			}
		}
	}
}
