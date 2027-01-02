// SPDX-License-Identifier: MIT

package typed_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/cputest"
	"github.com/otfabric/go-s7comm/plus/internal/gentest/plant"
	"github.com/otfabric/go-s7comm/plus/typed"
	"github.com/otfabric/go-s7comm/project"
)

// Each difference between the project of the kept code and the CPU, which runs a project that
// was changed.
func TestBindRefuses(t *testing.T) {
	for _, tt := range []struct {
		name     string
		old, new string // in the project that the CPU runs
		names    []typed.Readable
		kind     error
		want     string // in the text of the error
	}{
		{"no data block", `"Motor"`, `"Engine"`, []typed.Readable{plant.MotorSpeed}, plus.ErrName, `"Motor.Speed": no such variable: the CPU lists no data block "Motor"`},
		{"data block with other capitals", `"Motor"`, `"MOTOR"`, []typed.Readable{plant.MotorSpeed}, plus.ErrName, `the CPU lists the data block "MOTOR" with these capitals, and the project has "Motor"`},
		{"number of the data block", "<Number>7<", "<Number>8<", []typed.Readable{plant.PumpOn}, typed.ErrDiffers, "the data block is DB7 in the project and DB8 in the CPU"},
		{"no member", "Speed : Real;\n      Running", "Velocity : Real;\n      Running", []typed.Readable{plant.MotorSpeed}, plus.ErrName, `the CPU lists no member "Speed"`},
		{"member with other capitals", "Running : Bool", "running : Bool", []typed.Readable{plant.MotorRunning}, plus.ErrName, `the CPU lists the member "running" with these capitals`},
		{"type", "Running : Bool", "Running : Byte", []typed.Readable{plant.MotorRunning}, typed.ErrDiffers, `member "Running" is Bool in the project and Byte in the CPU`},
		{"type of the same size", "Low : Int", "Low : Word", []typed.Readable{plant.MotorLimits}, typed.ErrDiffers, `member "Low" is Int in the project and Word in the CPU`},
		{"length of a text", "String[20]", "String[21]", []typed.Readable{plant.MotorName}, typed.ErrDiffers, "is String[20] in the project and String[21] in the CPU"},
		{"length of a text in an array", "WString[4]", "WString[5]", []typed.Readable{plant.MotorNames}, typed.ErrDiffers, "Array[1..2] of WString[5] in the CPU"},
		{"length in a PLC data type, as a whole", "String[10]", "String[11]", []typed.Readable{plant.MotorAxis}, typed.ErrDiffers, `member "Label" is String[10] in the project and String[11] in the CPU`},
		{"length in a PLC data type, two steps in", "String[10]", "String[11]", []typed.Readable{plant.PumpJoint}, typed.ErrDiffers, `member "Label" is String[10]`},
		{"length in a PLC data type, a part", "String[10]", "String[11]", []typed.Readable{typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *string { return &a[1].Label })}, typed.ErrDiffers, `"Motor.Axis[2].Label": typed`},
		{"type of the system in place of a value", "Running : Bool", "Running : IEC_TIMER", []typed.Readable{plant.MotorRunning}, typed.ErrDiffers, "is Bool in the project and Struct in the CPU"},
		{"value in place of a structure", `Axis : Array[1..2] of "UT_Axis"`, "Axis : Array[1..2] of Int", []typed.Readable{plant.MotorAxis}, typed.ErrDiffers, "Array[1..2] of Struct in the project and Array[1..2] of Int in the CPU"},
		{"lower limit", "Array[1..4]", "Array[0..4]", []typed.Readable{plant.MotorCounts}, typed.ErrDiffers, "Array[1..4] of Int in the project and Array[0..4] of Int in the CPU"},
		{"upper limit", "Array[1..4]", "Array[1..5]", []typed.Readable{plant.MotorCounts}, typed.ErrDiffers, "Array[1..5] of Int in the CPU"},
		{"moved limits", "Array[1..4]", "Array[2..5]", []typed.Readable{plant.MotorCounts}, typed.ErrDiffers, "Array[2..5] of Int in the CPU"},
		{"limits on the way", "Axis : Array[1..2]", "Axis : Array[1..3]", []typed.Readable{typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *float32 { return &a[0].Speed })}, typed.ErrDiffers, `member "Axis" is Array[1..2] of Struct in the project and Array[1..3]`},
		{"second dimension", "Array[0..1, -1..1]", "Array[0..1, -1..2]", []typed.Readable{plant.MotorGrid}, typed.ErrDiffers, "Array[0..1, -1..1] of Bool in the project and Array[0..1, -1..2] of Bool"},
		{"dimensions the other way round", "Array[0..1, -1..1]", "Array[-1..1, 0..1]", []typed.Readable{plant.MotorGrid}, typed.ErrDiffers, "Array[-1..1, 0..1] of Bool in the CPU"},
		{"number of dimensions", "Array[0..1, -1..1]", "Array[0..1]", []typed.Readable{plant.MotorGrid}, typed.ErrDiffers, "Array[0..1] of Bool in the CPU"},
		{"no array", "Counts : Array[1..4] of Int", "Counts : Int", []typed.Readable{plant.MotorCounts}, typed.ErrDiffers, "and Int in the CPU"},
		{"another member in a structure", "High : Int := 10;", "High : Int := 10;\n         Top : Int;", []typed.Readable{plant.MotorLimits}, typed.ErrDiffers, `the structure has the member "Top" in the CPU, and not in the project`},
		{"a member less in a structure", "Low : Int := -10;", "", []typed.Readable{plant.MotorLimits}, plus.ErrName, `the CPU lists no member "Low"`},
		{"another member in a PLC data type", "Ready : Bool;", "Ready : Bool; Steady : Bool;", []typed.Readable{plant.MotorAxis}, typed.ErrDiffers, `has the member "Steady" in the CPU`},
		{"base of a hardware type", "mHW : HW_PWM", "mHW : UInt", []typed.Readable{plant.AllTypesMHW}, typed.ErrNotCompared, "is HW_PWM in the project and UInt in the CPU, and a CPU may describe one by the other"},
		{"no base of the type", "mHW : HW_PWM", "mHW : Word", []typed.Readable{plant.AllTypesMHW}, typed.ErrDiffers, "is HW_PWM in the project and Word in the CPU"},
		{"no tag", "<Name>Setpoint<", "<Name>Aim<", []typed.Readable{plant.Setpoint}, plus.ErrName, `"bit memory.Setpoint": no such variable: the CPU lists no member "Setpoint"`},
		{"type of a tag", "<DataTypeName>Real<", "<DataTypeName>DWord<", []typed.Readable{plant.Setpoint}, typed.ErrDiffers, `member "Setpoint" is Real in the project and DWord in the CPU`},
		{"data block with the name of an area", `"Curve"`, `"inputs" "UT_Axis" BEGIN END_DATA_BLOCK DATA_BLOCK "Curve"`, []typed.Readable{plant.Level}, plus.ErrName, `a data block has the name of the area "inputs"`},
	} {
		p := newCPU(t, source(t, tt.old, tt.new))
		_, program := p.Browsed(t)
		b, err := typed.Bind(program, tt.names...)
		if b != nil || !errors.Is(err, tt.kind) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v", tt.name, err)
		}
		if len(p.Log) > 0 {
			t.Errorf("%s: requests %q", tt.name, p.Log)
		}
		for _, other := range []error{plus.ErrName, typed.ErrDiffers, typed.ErrNotCompared, typed.ErrMapping} {
			if !errors.Is(tt.kind, other) && errors.Is(err, other) {
				t.Errorf("%s: %v is %v too", tt.name, err, other)
			}
		}
	}
}

// Every name that does not fit is in the error. One that is not asked for is no matter.
func TestBindAll(t *testing.T) {
	_, program := newCPU(t, source(t, "Running : Bool", "Running : Byte", "Array[1..4]", "Array[1..5]", `"Speed, set" : Real := 25.5`, `"Speed, set" : DInt`)).Browsed(t)
	_, err := typed.Bind(program, plant.MotorSpeed, plant.MotorRunning, nil, plant.MotorCounts, typed.ReadOnly[bool]{})
	if err == nil {
		t.Fatal("they fit")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], `"Motor.Running"`) || !strings.Contains(lines[1], "name 2 is none") ||
		!strings.HasPrefix(lines[2], `"Motor.Counts"`) || !strings.Contains(lines[3], "name 4 is none") || !errors.Is(err, typed.ErrMapping) {
		t.Error(err)
	}
	bind(t, program, plant.MotorSpeed, plant.MotorAxis)
	if b := bind(t, program); len(b.Variables()) != 0 {
		t.Error("variables for no name")
	}
	if _, err := typed.Bind(&plus.Program{}, plant.MotorSpeed); !errors.Is(err, plus.ErrName) {
		t.Error(err)
	}
	if _, err := typed.Bind(&plus.Program{}, plant.Level); !errors.Is(err, plus.ErrName) || !strings.Contains(err.Error(), `no area "inputs"`) {
		t.Error(err)
	}
}

// Members that Browse found and did not understand, or that come without what is in them, and
// blocks without a number: no CPU of the tests sends these.
func TestBindUnknown(t *testing.T) {
	strange := errors.New("strange")
	_, program := newCPU(t, source(t)).Browsed(t)
	block := func(name string) *plus.Block {
		for i := range program.Blocks {
			if program.Blocks[i].Name == name {
				return &program.Blocks[i]
			}
		}
		return nil
	}
	refuse := func(name typed.Readable, kind error, want string) {
		t.Helper()
		if b, err := typed.Bind(program, name); b != nil || !errors.Is(err, kind) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name.Name(), err)
		}
	}
	block("Pump").Number = 0
	refuse(plant.PumpOn, typed.ErrNotCompared, "the data block is DB7 in the project, and the CPU sent no number")
	block("Pump").Err = strange
	refuse(plant.PumpOn, strange, "strange")
	block("Legacy").Class = 0x1234
	refuse(plant.LegacyCount, plus.ErrName, `no data block "Legacy"`)
	motor := block("Motor").Type
	member := func(name string) *plus.Member {
		for i := range motor.Members {
			if motor.Members[i].Name == name {
				return &motor.Members[i]
			}
		}
		return nil
	}
	member("Speed").Err = strange
	refuse(plant.MotorSpeed, strange, `member "Speed": strange`)
	member("Speed").DataType = plus.DataType(0) // what browsing did not understand is said before a difference
	refuse(plant.MotorSpeed, strange, `member "Speed": strange`)
	member("Limits").Struct = nil
	refuse(plant.MotorLimits, plus.ErrName, `no member "Low"`)
	block("All types").Type = nil
	refuse(plant.AllTypesMBool, plus.ErrName, `no member "mBool"`)
	program.Areas[0].Type, program.Areas[0].Err = nil, strange
	refuse(plant.Level, strange, "strange")
}

// inner and deep are what somebody could write, with what the kept code does not have.
type inner struct {
	Texts [2][2]string `s7type:"Array[1..2, 1..2] of String[8]" s7name:"Texts"`
}

type deep struct {
	Deep  [2][2][2][3]int16 `s7type:"Array[1..2, 1..2, 1..2, 1..3] of Int" s7name:"Deep"`
	Inner inner             `s7type:"Struct" s7name:"Inner"`
	Times [2]timer          `s7type:"Array[1..2] of Struct" s7name:"Times"`
	Outer outer             `s7type:"Struct" s7name:"Outer"`
}

type outer struct {
	In inner `s7type:"Struct" s7name:"In"`
}

type timer struct {
	_  struct{} `s7name:"Left" s7omitted:"a reason"`
	ET int32    `s7type:"DInt" s7name:"ET"`
}

const deepBlock = `DATA_BLOCK "Deep" { S7_Optimized_Access := 'TRUE' } VERSION : 0.1
STRUCT
Deep : Array[1..2, 1..2, 1..2, 1..3] of Int;
Inner : Struct Texts : Array[1..2, 1..2] of String[8]; END_STRUCT;
Times : Array[1..2] of Struct Left : Int; ET : DInt; END_STRUCT;
Outer : Struct In : Struct Texts : Array[1..2, 1..2] of String[8]; END_STRUCT; END_STRUCT;
END_STRUCT; BEGIN END_DATA_BLOCK`

// What a CPU describes in a way that no recording shows is no difference, and no match.
func TestNotCompared(t *testing.T) {
	block := typed.DataBlock[deep]("Deep", 0)
	all, in, times := typed.Member[[2][2][2][3]int16](block, "Deep"), typed.Member[inner](block, "Inner"), typed.Member[[2]timer](block, "Times")
	texts, out := typed.Member[[2][2]string](in, "Texts"), typed.Member[outer](block, "Outer")
	for _, tt := range []struct {
		old, new string
		of       typed.Readable
		kind     error
		want     string
	}{
		{"", "", all, nil, ""},
		{"", "", in, nil, ""},
		{"", "", texts, nil, ""},
		{"", "", times, typed.ErrNotCompared, `a structure as a whole with the member "Left": a reason; take its other members with Part`},
		{"", "", typed.Part(times, func(a *[2]timer) *int32 { return &a[1].ET }), nil, ""},
		{"1..3] of Int", "1..4] of Int", all, typed.ErrNotCompared, "and the limits of so many dimensions are not known for sure"},
		{"1..2, 1..3] of Int", "1..3] of Int", all, typed.ErrDiffers, "Array[1..2, 1..2, 1..3] of Int in the CPU"},
		{"String[8]", "String[9]", texts, typed.ErrNotCompared, "and the length of a text in such an array is not known for sure"},
		{"String[8]", "String[9]", in, typed.ErrNotCompared, `member "Texts" is Array[1..2, 1..2] of String[8] in the project and`},
		{"", "", out, nil, ""},
		{"String[8]; END_STRUCT; END_STRUCT;", "String[9]; END_STRUCT; END_STRUCT;", out, typed.ErrNotCompared, `"Deep.Outer": member "In": typed: not enough`},
		{"String[8]", "WString[8]", texts, typed.ErrDiffers, "of WString[8] in the CPU"},
	} {
		src, err := project.Read(project.Input{Name: "a.db", Data: []byte(strings.Replace(deepBlock, tt.old, tt.new, 1))})
		must(err)
		p := newCPU(t, src)
		s, program := p.Browsed(t)
		b, err := typed.Bind(program, tt.of)
		if tt.kind != nil {
			if b != nil || !errors.Is(err, tt.kind) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s: %v", tt.of.Name(), err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tt.of.Name(), err)
			continue
		}
		v, err := b.Read(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := from(v, tt.of); err != nil {
			t.Errorf("%s: %v", tt.of.Name(), err)
		}
	}
}

type (
	empty    struct{}
	untagged struct{ A int16 }
	wrong    struct {
		A int32 `s7type:"Int" s7name:"A"`
	}
	hidden struct {
		a int16 `s7type:"Int" s7name:"a"`
	}
	twice struct {
		A int16 `s7type:"Int" s7name:"A"`
		B int16 `s7type:"Int" s7name:"A"`
	}
	short struct {
		A [3]int16 `s7type:"Array[1..4] of Int" s7name:"A"`
	}
	strange struct {
		A int16 `s7type:"Integer" s7name:"A"`
	}
	quote struct {
		A int16 `s7type:"Int" s7name:"a\"b"`
	}
	cycle struct {
		A []cycle `s7type:"Array[1..4] of Struct" s7name:"A"`
	}
	slice struct {
		A []inner `s7type:"Array[0..1] of Struct" s7name:"A"`
	}
	inners []inner
	truth  bool
)

// Go code that the generator does not write is an error of Bind with the reason, and never a
// value under a name that it does not have.
func TestMapping(t *testing.T) {
	_ = hidden{}.a
	outside := new(float32)
	axis := func(choose func(a *[2]plant.UTAxis) *float32) typed.Readable {
		return typed.Part(plant.MotorAxis, choose)
	}
	for _, tt := range []struct {
		name typed.Readable
		want string
	}{
		{typed.Member[int16](typed.DataBlock[empty]("D", 0), "A"), "the Go type typed_test.empty for a structure"},
		{typed.Member[int16](typed.DataBlock[int]("D", 0), "A"), "the Go type int for a structure"},
		{typed.Member[int16](typed.DataBlock[untagged]("D", 0), "A"), `typed_test.untagged.A has the name ""`},
		{typed.Member[int32](typed.DataBlock[wrong]("D", 0), "A"), "typed_test.wrong.A: the Go type int32 for Int"},
		{typed.Member[int16](typed.DataBlock[hidden]("D", 0), "a"), "typed_test.hidden.a: it is not exported"},
		{typed.Member[int16](typed.DataBlock[twice]("D", 0), "A"), `twice.B has the name "A"`},
		{typed.Member[[3]int16](typed.DataBlock[short]("D", 0), "A"), "the Go type [3]int16 for Array[1..4] of Int"},
		{typed.Member[int16](typed.DataBlock[strange]("D", 0), "A"), `no type with a known value: "Integer"`},
		{typed.Member[int16](typed.DataBlock[quote]("D", 0), "A"), `quote.A has the name "a\"b"`},
		{typed.Member[[]cycle](typed.DataBlock[cycle]("D", 0), "A"), "typed_test.cycle is in itself"},
		{typed.Member[bool](typed.DataBlock[plant.UTAxis](`a"b`, 0), "Ready"), `a data block with the name "a\"b" and the number 0`},
		{typed.Member[bool](typed.DataBlock[plant.UTAxis]("", 0), "Ready"), "a data block with the name"},
		{typed.Member[bool](typed.DataBlock[plant.UTAxis]("D", -1), "Ready"), "the number -1"},
		{typed.Member[bool](plant.DataBlock1, "ready"), `"\"Data block.1\".ready": typed: the mapping does not fit the Go type: no member "ready"`},
		{typed.Member[int16](plant.DataBlock1, "Ready"), "it is a bool, and not a int16"},
		{typed.Member[bool](typed.Group[plant.UTAxis]{}, "Ready"), "name 0 is none"},
		{typed.Tag[int16]("T", "inputs", "Word"), "the Go type int16 for Word"},
		{typed.Tag[int16]("T", "outputz", "Int"), `a tag "T" in the area "outputz"`},
		{typed.Tag[int16]("T", "timers", "Int"), `a tag "T" in the area "timers"`},
		{typed.Tag[int16](`"`, "inputs", "Int"), "a tag"},
		{axis(func(*[2]plant.UTAxis) *float32 { return nil }), "a part that is nil"},
		{axis(func(*[2]plant.UTAxis) *float32 { return outside }), "the pointer to a float32 is to no member and no element"},
		{typed.Part(plant.MotorGrid, func(a *[2][3]bool) *[3]bool { return &a[1] }), "the pointer to a [3]bool is to no member"},
		{typed.Part(typed.Part(plant.MotorAxis, func(*[2]plant.UTAxis) *plant.UTAxis { return nil }), func(a *plant.UTAxis) *bool { return &a.Ready }), "a part that is nil"},
		{typed.Part(typed.Member[[]inner](typed.DataBlock[slice]("D", 0), "A"), func(a *[]inner) *inner { *a = make([]inner, 2); return &(*a)[1] }), "no member and no element"},
		{typed.Part(typed.DataBlock[slice]("D", 0), func(a *slice) *inners { return (*inners)(&a.A) }), "a part of a slice"},
		{typed.Part(plant.PumpOn, func(a *bool) *truth { return (*truth)(a) }), "the pointer to a typed_test.truth is to no member"},
		{typed.Part(typed.Group[[]inner]{}, func(a *[]inner) *inner { return nil }), "name 0 is none"},
	} {
		b, err := typed.Bind(&plus.Program{}, tt.name)
		if b != nil || !errors.Is(err, typed.ErrMapping) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %s", tt.name.Name(), err, tt.want)
		}
	}
}

// A part at the address of the whole is told from it by its type.
func TestPartsAtOneAddress(t *testing.T) {
	same := typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *[2]plant.UTAxis { return a })
	one := typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *plant.UTAxis { return &a[0] })
	first := typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *bool { return &a[0].Ready })
	if same != plant.MotorAxis || one.Name() != "Motor.Axis[1]" || first.Name() != "Motor.Axis[1].Ready" {
		t.Error(same.Name(), one.Name(), first.Name())
	}
}

// What names say is the same for each Go type of an array, and a long one is a slice.
func TestLongArray(t *testing.T) {
	type long struct {
		A []uint8 `s7type:"Array[0..600000] of Byte" s7name:"A"`
	}
	src, err := project.Read(project.Input{Name: "a.db", Data: []byte(`DATA_BLOCK "D" { S7_Optimized_Access := 'TRUE' } STRUCT A : Array[0..600000] of Byte; END_STRUCT; BEGIN END_DATA_BLOCK`)})
	must(err)
	p := newCPU(t, src)
	all := "100a" + "a4cf41" + strings.Repeat("2a", 600001)
	p.Values[p.Address["D.A[0]"][:len("8a0e0064.9")]] = all
	s, program := p.Browsed(t)
	name := typed.Member[[]uint8](typed.DataBlock[long]("D", 0), "A")
	v, err := bind(t, program, name).Read(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := name.From(v)
	if err != nil || len(got) != 600001 || got[600000] != 42 {
		t.Fatal(len(got), err)
	}
	got[0] = 1
	if again, _ := name.From(v); again[0] != 42 {
		t.Error("the value changed")
	}
	if reflect.TypeOf(got).Kind() != reflect.Slice {
		t.Error("no slice")
	}
}

// Only a data block takes the name of an area: a function with that name has no values.
func TestOtherBlockWithTheNameOfAnArea(t *testing.T) {
	p := newCPU(t, source(t))
	p.Blocks = append(p.Blocks, &cputest.Block{ID: 0x8A120001, Number: 1, Name: "inputs", Class: 2578})
	s, program := p.Browsed(t)
	v, err := bind(t, program, plant.Level).Read(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := plant.Level.From(v); err != nil || got != p.Want["inputs.Level"] {
		t.Error(got, err)
	}
}

// two is a structure with the same type twice, and so in each of its levels.
type (
	two[T any] struct {
		A T `s7type:"Struct" s7name:"A"`
		B T `s7type:"Struct" s7name:"B"`
	}
	last struct {
		A int8 `s7type:"SInt" s7name:"A"`
	}
	four[T any] = two[two[two[two[T]]]]
)

// Structures of the same type are compared once, so that the work does not double with
// each level: 16 of them have 65,536 values at the end.
func TestSameStructuresAreComparedOnce(t *testing.T) {
	in := &plus.Type{Members: []plus.Member{{Name: "A", DataType: 55}}}
	for range 16 {
		in = &plus.Type{Members: []plus.Member{{Name: "A", DataType: 17, Struct: in}, {Name: "B", DataType: 17, Struct: in}}}
	}
	program := &plus.Program{Blocks: []plus.Block{{ID: 0x8A0E0001, Class: plus.ClassDataBlock, Name: "D", Number: 1,
		Type: &plus.Type{Members: []plus.Member{{Name: "S", DataType: 17, Struct: in}}}}}}
	type block struct {
		S four[four[four[four[last]]]] `s7type:"Struct" s7name:"S"`
	}
	name := typed.Member[four[four[four[four[last]]]]](typed.DataBlock[block]("D", 1), "S")
	var err error
	allocations := testing.AllocsPerRun(1, func() { _, err = typed.Bind(program, name) })
	if !errors.Is(err, plus.ErrLimit) || allocations > 100_000 {
		t.Error(allocations, err)
	}
}

// What is in the elements of an array is compared too when the array is in a structure.
func TestArrayInAStructure(t *testing.T) {
	type outer struct {
		Arr [2]last `s7type:"Array[1..2] of Struct" s7name:"Arr"`
	}
	type block struct {
		S outer `s7type:"Struct" s7name:"S"`
	}
	name := typed.Member[outer](typed.DataBlock[block]("D", 1), "S")
	for _, tt := range []struct {
		typ  plus.DataType
		want error
	}{{55, nil}, {7, typed.ErrDiffers}} {
		in := &plus.Type{Members: []plus.Member{{Name: "A", DataType: tt.typ}}}
		s := &plus.Type{Members: []plus.Member{{Name: "Arr", DataType: 17, Struct: in, Dimensions: []plus.Dimension{{Lower: 1, Count: 2}}}}}
		program := &plus.Program{Blocks: []plus.Block{{ID: 0x8A0E0001, Class: plus.ClassDataBlock, Name: "D", Number: 1,
			Type: &plus.Type{Members: []plus.Member{{Name: "S", DataType: 17, Struct: s}}}}}}
		if _, err := typed.Bind(program, name); !errors.Is(err, tt.want) {
			t.Error(tt.typ, err)
		}
	}
}

// What was compared for one structure is not taken for another one, of the project or of the CPU.
func TestEachPairIsCompared(t *testing.T) {
	type other struct {
		A int32 `s7type:"DInt" s7name:"A"`
	}
	type block struct {
		One   last  `s7type:"Struct" s7name:"One"`
		Two   last  `s7type:"Struct" s7name:"Two"`
		Three other `s7type:"Struct" s7name:"Three"`
	}
	type both struct {
		S block `s7type:"Struct" s7name:"S"`
	}
	whole := typed.Member[block](typed.DataBlock[both]("D", 1), "S")
	sint := &plus.Type{Members: []plus.Member{{Name: "A", DataType: 55}}}
	dint := &plus.Type{Members: []plus.Member{{Name: "A", DataType: 7}}}
	for _, tt := range []struct {
		two, three *plus.Type
		want       string
	}{
		{sint, dint, ""},
		{dint, dint, `member "Two": typed: the CPU does not fit the project: member "A" is SInt`},
		{sint, sint, `member "Three": typed: the CPU does not fit the project: member "A" is DInt`},
	} {
		s := &plus.Type{Members: []plus.Member{{Name: "One", DataType: 17, Struct: sint}, {Name: "Two", DataType: 17, Struct: tt.two}, {Name: "Three", DataType: 17, Struct: tt.three}}}
		program := &plus.Program{Blocks: []plus.Block{{ID: 0x8A0E0001, Class: plus.ClassDataBlock, Name: "D", Number: 1,
			Type: &plus.Type{Members: []plus.Member{{Name: "S", DataType: 17, Struct: s}}}}}}
		if _, err := typed.Bind(program, whole); (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: %v", tt.want, err)
		}
	}
}

// Names that come from one structure share nothing that a later one could change, and a name
// with a bracket is quoted.
func TestNamesFromOneStructure(t *testing.T) {
	type values struct {
		X int8  `s7type:"SInt" s7name:"X[1]"`
		Y int32 `s7type:"DInt" s7name:"Y"`
	}
	type three struct {
		C values `s7type:"Struct" s7name:"C"`
	}
	type two struct {
		B three `s7type:"Struct" s7name:"B"`
	}
	type block struct {
		A two `s7type:"Struct" s7name:"A"`
	}
	c := typed.Member[values](typed.Member[three](typed.Member[two](typed.DataBlock[block]("D", 1), "A"), "B"), "C")
	x, y := typed.Member[int8](c, "X[1]"), typed.Member[int32](c, "Y")
	if x.Name() != `D.A.B.C."X[1]"` {
		t.Error(x.Name())
	}
	in := &plus.Type{Members: []plus.Member{{Name: "X[1]", DataType: 7}, {Name: "Y", DataType: 7}}}
	for _, name := range []string{"C", "B", "A"} {
		in = &plus.Type{Members: []plus.Member{{Name: name, DataType: 17, Struct: in}}}
	}
	program := &plus.Program{Blocks: []plus.Block{{ID: 0x8A0E0001, Class: plus.ClassDataBlock, Name: "D", Number: 1, Type: in}}}
	if _, err := typed.Bind(program, x); !errors.Is(err, typed.ErrDiffers) {
		t.Error(err)
	}
	if _, err := typed.Bind(program, y); err != nil {
		t.Error(err)
	}
}
