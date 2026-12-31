// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/project"
)

const types = `
TYPE "UT_Axis" VERSION : 0.1
STRUCT
   Speed : Real;
   Label : String[10];
END_STRUCT;
END_TYPE
TYPE "UT_Timer" VERSION : 0.1
STRUCT
   T : IEC_TIMER;
END_STRUCT;
END_TYPE
TYPE "UT_Other" VERSION : 0.1
STRUCT
   Speed : Real;
   Label : String[10];
END_STRUCT;
END_TYPE
`

const motor = `DATA_BLOCK "Motor" { S7_Optimized_Access := 'TRUE' } VERSION : 0.1
VAR
   Speed : Real;
   Text : String[20];
   Wide : WString;
   Count : Array[1..4] of Int;
   Grid : Array[0..1, -1..1] of Bool;
   Axis : Array[1..2] of "UT_Axis";
   Limits : Struct
      High : Int;
      "a.b" : Int;
      "c[1]" : Int;
   END_STRUCT;
   "Speed, set" : Real;
   Ton : TON_TIME;
   Times : Array[0..3] of IEC_TIMER;
   Count2 : IEC_COUNTER;
   Timed : Array[1..2] of "UT_Timer";
   Input : HW_PWM;
   Texts : Array[1..2, 1..2] of String[8];
   Deep : Array[1..2, 1..2, 1..2, 1..3] of Int;
END_VAR
BEGIN
END_DATA_BLOCK
`

func read(t *testing.T, texts ...string) *project.Project {
	t.Helper()
	in := []project.Input{{Name: "types.udt", Data: []byte(types)}}
	for i, text := range texts {
		in = append(in, project.Input{Name: fmt.Sprintf("test%d.db", i), Data: []byte(text)})
	}
	p, err := project.Read(in...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// replace returns the text with one part changed.
func replace(t *testing.T, text, old, new string) string {
	t.Helper()
	if strings.Count(text, old) != 1 {
		t.Fatalf("%q is there %d times", old, strings.Count(text, old))
	}
	return strings.Replace(text, old, new, 1)
}

func dataType(t *testing.T, name string) plus.DataType {
	t.Helper()
	for i := range 256 {
		if plus.DataType(i).String() == name {
			return plus.DataType(i)
		}
	}
	t.Fatalf("module plus has no type %q", name)
	return 0
}

// cpu is a program that Browse could have found in a CPU with the data blocks of p.
// A CPU has no names of user types, so they are structures here.
func cpu(t *testing.T, p *project.Project) *plus.Program {
	t.Helper()
	next := uint32(0x92000000)
	var typeOf func(ms []project.Member) *plus.Type
	typeOf = func(ms []project.Member) *plus.Type {
		next++
		in := &plus.Type{ID: next}
		for i, m := range ms {
			c := plus.Member{Name: m.Name, ID: uint32(i + 9), Length: uint16(m.Type.Length)}
			for _, d := range m.Type.Dimensions {
				c.Dimensions = append(c.Dimensions, plus.Dimension{Lower: int32(d.Low), Count: uint32(d.High - d.Low + 1)})
			}
			switch m.Type.Kind {
			case project.KindUser:
				c.DataType, c.Struct = dataType(t, "Struct"), typeOf(p.Type(m.Type.Name).Members)
			case project.KindStruct:
				c.DataType, c.Struct = dataType(t, "Struct"), typeOf(m.Type.Members)
			case project.KindSystem: // one of the two ways in which a CPU could describe it
				c.DataType, c.Struct = dataType(t, "Struct"), typeOf([]project.Member{{Name: "ET", Type: project.Type{Kind: project.KindElementary, Name: "Time"}}})
			case project.KindElementary:
				c.DataType = dataType(t, m.Type.Name)
			}
			in.Members = append(in.Members, c)
		}
		return in
	}
	program := &plus.Program{}
	for i, b := range p.Blocks {
		members := b.Members
		if b.Of != nil && b.Of.Kind == project.KindUser {
			members = p.Type(b.Of.Name).Members
		}
		n := uint32(b.Number)
		if n == 0 {
			n = uint32(i + 1)
		}
		program.Blocks = append(program.Blocks, plus.Block{ID: 0x8A0E0000 | n, Class: plus.ClassDataBlock, Name: b.Name, Number: n, Type: typeOf(members)})
	}
	return program
}

// All single values of the block, by the paths that package project writes, and
// arrays that can be read as a whole.
func TestBind(t *testing.T) {
	p := read(t, motor, `DATA_BLOCK "Data block.1" "UT_Axis" BEGIN END_DATA_BLOCK`)
	names := []string{"Motor.Count", `"Motor"."Speed"`, "Motor.Speed, set"}
	for _, block := range []string{"Motor", "Data block.1"} {
		for v := range p.Variables(p.Block(block)) {
			if v.Type.Kind != project.KindSystem { // those are not compared
				names = append(names, `"`+block+`".`+v.Path)
			}
		}
	}
	if !slices.Contains(names, `"Motor".Limits."a.b"`) || !slices.Contains(names, `"Motor".Grid[1,-1]`) || !slices.Contains(names, `"Data block.1".Label`) || len(names) != 55 {
		t.Fatalf("%d names: %q", len(names), names)
	}
	variables, err := bind(p, cpu(t, p), names...)
	if err != nil || len(variables) != len(names) {
		t.Fatalf("%d variables, %v", len(variables), err)
	}
	for i, v := range variables {
		if v.Name() != names[i] {
			t.Errorf("%s is variable %d, want %s", v.Name(), i, names[i])
		}
	}
}

// Each difference between a project and a CPU. The CPU has the block of the second
// text, and the project that of the first.
func TestBindRefuses(t *testing.T) {
	other := func(old, new string) string { return replace(t, motor, old, new) }
	tests := []struct {
		name            string
		project, inside string // the blocks in the project and in the CPU
		read            string
		kind            error
		want            string // in the text of the error
	}{
		{"no block", motor, other(`"Motor"`, `"Pump"`), "Motor.Speed", plus.ErrName, `the CPU lists no data block for "Motor.Speed"`},
		{"block with other capitals", motor, other(`"Motor"`, `"MOTOR"`), "Motor.Speed", plus.ErrName, `the CPU lists the data block "MOTOR" with these capitals`},
		{"no member", motor, other("Speed : Real", "Velocity : Real"), "Motor.Speed", plus.ErrName, `the CPU lists no member for "Speed"`},
		{"member with other capitals", motor, other("Speed : Real", "speed : Real"), "Motor.Speed", plus.ErrName, `the CPU lists the member "speed" with these capitals`},
		{"no member in a structure", motor, other("High : Int", "Top : Int"), "Motor.Limits.High", plus.ErrName, `the CPU lists no member for "High"`},
		{"type", motor, other("Speed : Real", "Speed : DInt"), "Motor.Speed", errDiffers, `member "Speed" is Real in the project and DInt in the CPU`},
		{"type of the same size", motor, other("High : Int", "High : Word"), "Motor.Limits.High", errDiffers, `"High" is Int in the project and Word in the CPU`},
		{"length in a user type, behind an index", motor, "deeper: String[11]", "Motor.Axis[2].Label", errDiffers, `member "Label" is String[10] in the project and String[11] in the CPU`},
		{"type in a user type, behind an index", motor, "deeper: DInt", "Motor.Axis[2].Label", errDiffers, `member "Label" is String[10] in the project and DInt in the CPU`},
		{"structure in place of a value", motor, other("Speed : Real", "Speed : Struct x : Int; END_STRUCT"), "Motor.Speed", errDiffers, "is Real in the project and Struct in the CPU"},
		{"value in place of a structure", motor, other(`Axis : Array[1..2] of "UT_Axis"`, "Axis : Array[1..2] of Int"), "Motor.Axis[1].Speed", errDiffers,
			"is Array[1..2] of Struct in the project and Array[1..2] of Int in the CPU"},
		{"lower limit", motor, other("Count : Array[1..4]", "Count : Array[0..4]"), "Motor.Count[2]", errDiffers, "is Array[1..4] of Int in the project and Array[0..4] of Int in the CPU"},
		{"upper limit", motor, other("Count : Array[1..4]", "Count : Array[1..5]"), "Motor.Count[2]", errDiffers, "is Array[1..4] of Int in the project and Array[1..5] of Int in the CPU"},
		{"upper limit, all of it", motor, other("Count : Array[1..4]", "Count : Array[1..5]"), "Motor.Count", errDiffers, "Array[1..5] of Int in the CPU"},
		{"moved limits", motor, other("Count : Array[1..4]", "Count : Array[2..5]"), "Motor.Count[2]", errDiffers, "Array[2..5] of Int in the CPU"},
		{"limits of an array on the way", motor, other("Axis : Array[1..2]", "Axis : Array[1..3]"), "Motor.Axis[2].Speed", errDiffers, `member "Axis" is Array[1..2] of Struct in the project and Array[1..3]`},
		{"second dimension", motor, other("Array[0..1, -1..1]", "Array[0..1, -1..2]"), "Motor.Grid[0,0]", errDiffers, "Array[0..1, -1..1] of Bool in the project and Array[0..1, -1..2] of Bool"},
		{"dimensions the other way round", motor, other("Array[0..1, -1..1]", "Array[-1..1, 0..1]"), "Motor.Grid[0,0]", errDiffers, "Array[-1..1, 0..1] of Bool in the CPU"},
		{"number of dimensions", motor, other("Array[0..1, -1..1]", "Array[0..1]"), "Motor.Grid[0,0]", errDiffers, "Array[0..1] of Bool in the CPU"},
		{"no array", motor, other("Count : Array[1..4] of Int", "Count : Int"), "Motor.Count[2]", errDiffers, "Array[1..4] of Int in the project and Int in the CPU"},
		{"length of a String", motor, other("String[20]", "String[21]"), "Motor.Text", errDiffers, "is String[20] in the project and String[21] in the CPU"},
		{"length of a WString", motor, other("Wide : WString", "Wide : WString[253]"), "Motor.Wide", errDiffers, "is WString[254] in the project and WString[253] in the CPU"},

		{"member of a type of the system", motor, motor, "Motor.Ton.ET", errNotCompared, `member "Ton": not enough is known to compare the project and the CPU: it has the type of the system "TON_TIME"`},
		{"member of a counter", motor, motor, "Motor.Count2.ET", errNotCompared, `the type of the system "IEC_COUNTER"`},
		{"member of an element of a type of the system", motor, motor, "Motor.Times[2].ET", errNotCompared, `the type of the system "IEC_TIMER"`},
		{"type of the system behind a user type", motor, motor, "Motor.Timed[1].T.ET", errNotCompared, `member "T": not enough`},
		{"type of the system as a whole", motor, motor, "Motor.Ton", errNotCompared, `the type of the system "TON_TIME"`},
		{"type of the system in place of a value", motor, other("Speed : Real", "Speed : IEC_TIMER"), "Motor.Speed", errDiffers, "is Real in the project and Struct in the CPU"},
		{"base of a hardware type", motor, other("Input : HW_PWM", "Input : UInt"), "Motor.Input", errNotCompared, "is HW_PWM in the project and UInt in the CPU, and a CPU may describe one by the other"},
		{"hardware type in place of its base", other("Input : HW_PWM", "Input : UInt"), motor, "Motor.Input", errDiffers, "is UInt in the project and HW_PWM in the CPU"},
		{"another type than the base of a hardware type", motor, other("Input : HW_PWM", "Input : Word"), "Motor.Input", errDiffers, "is HW_PWM in the project and Word in the CPU"},
		{"length of a text in an array of two dimensions", motor, other("of String[8]", "of String[9]"), "Motor.Texts[1,1]", errNotCompared, "Array[1..2, 1..2] of String[9] in the CPU, and the length"},
		{"type of a text in an array of two dimensions", motor, other("of String[8]", "of WString[8]"), "Motor.Texts[1,1]", errDiffers, "Array[1..2, 1..2] of WString[8] in the CPU"},
		{"length of a text in an array of one dimension", other("Count : Array[1..4] of Int", "Count : Array[1..4] of String[8]"), other("Count : Array[1..4] of Int", "Count : Array[1..4] of String[9]"), "Motor.Count[1]", errDiffers, "String[9] in the CPU"},
		{"limits of four dimensions", motor, other("1..2, 1..3] of Int", "1..2, 1..4] of Int"), "Motor.Deep[1,1,1,1]", errNotCompared, "and the limits of so many dimensions are not known for sure"},
		{"three dimensions in place of four", motor, other("Array[1..2, 1..2, 1..2, 1..3]", "Array[1..2, 1..2, 1..3]"), "Motor.Deep[1,1,1,1]", errDiffers, "Array[1..2, 1..2, 1..3] of Int in the CPU"},

		{"not in the project", motor, motor, "Pump.Speed", errNotCompared, `the project has no data block for "Pump.Speed"`},
		{"project with other capitals", motor, motor, "motor.Speed", errNotCompared, `the project has the data block "Motor" with these capitals, and not as in "motor.Speed"`},
		{"member not in the project", other("Speed : Real;", ""), motor, "Motor.Speed", errNotCompared, `the project has no member for "Speed"`},
		{"member with other capitals in the project", motor, motor, "Motor.limits.High", errNotCompared, `the project has the member "Limits" with these capitals`},
		{"member of a value", motor, motor, "Motor.Speed.x", errNotCompared, `the project has no member for "x"`},
		{"name with a point, without quotation marks", motor, motor, "Motor.Limits.a.b", errNotCompared, `no member for "a.b"`},
		{"name with a bracket, without quotation marks", motor, motor, "Motor.Limits.c[1]", errNotCompared, `no member for "c[1]"`},
		{"behind an index", motor, motor, "Motor.Axis[1]Speed", plus.ErrName, "in place of a point"},
		{"no name", motor, motor, "", errNotCompared, "no data block"},
		{"a point at the end", motor, motor, "Motor.", errNotCompared, "no member"},
		{"element that no side has", motor, motor, "Motor.Count[5]", plus.ErrName, "has the elements 1 to 4"},
		{"no index on the way", motor, motor, "Motor.Axis.Speed", plus.ErrName, "say which element"},
		{"bracket that is not closed", motor, motor, "Motor.Count[1", plus.ErrName, "not closed"},
		{"a structure as a whole", motor, motor, "Motor.Limits", plus.ErrUnsupported, "name its members"},
		{"a data block as a whole", motor, motor, "Motor", plus.ErrUnsupported, "name its members"},

		{"know-how protection", other("VERSION : 0.1", "VERSION : 0.1\nKNOW_HOW_PROTECT"), motor, "Motor.Speed", errNotCompared, "know-how protection"},
		{"know-how protection in an attribute", other("'TRUE' }", "'TRUE'; IsKnowHowProtected := 'true' }"), motor, "Motor.Speed", errNotCompared, "know-how protection"},
		{"know-how protection, not understood", other("'TRUE' }", "'TRUE'; ISKNOWHOWPROTECTED := '' }"), motor, "Motor.Speed", errNotCompared, "know-how protection"},
		{"a type that the export lacks", other(`Array[1..2] of "UT_Axis"`, `Array[1..2] of "UT_Lost"`), motor, "Motor.Axis[1].Speed", errNotCompared, `the export lacks the type "UT_Lost"`},
		{"a limit that is not known", other("Count : Array[1..4]", `Count : Array[1.."Last"]`), motor, "Motor.Count[2]", errNotCompared, `the limits [1.."Last"] are not known`},
		{"a length that is not known", other("String[20]", `String["Long"]`), motor, "Motor.Text", errNotCompared, `the length`},
		{"block of an array", `DATA_BLOCK "Motor" Array[0..3] of Real BEGIN END_DATA_BLOCK`, motor, "Motor.Speed", errNotCompared, "or of an array"},
		{"block of an array of a user type", `DATA_BLOCK "Motor" Array[0..3] of "UT_Axis" BEGIN END_DATA_BLOCK`, motor, "Motor.Speed", errNotCompared, "or of an array"},
		{"block of a function block", `DATA_BLOCK "Motor" "FB_Motor" BEGIN END_DATA_BLOCK`, motor, "Motor.Speed", errNotCompared, "one of a function block"},
		{"block of a type of the system", `DATA_BLOCK "Motor" IEC_TIMER BEGIN END_DATA_BLOCK`, motor, "Motor.PT", errNotCompared, "of a type of the system"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if label, ok := strings.CutPrefix(tt.inside, "deeper: "); ok {
				tt.inside = other(`Array[1..2] of "UT_Axis"`, "Array[1..2] of Struct Speed : Real; Label : "+label+"; END_STRUCT")
			}
			p, inside := read(t, tt.project), cpu(t, read(t, tt.inside))
			variables, err := bind(p, inside, tt.read)
			if variables != nil || !errors.Is(err, tt.kind) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%v, %v\nwant %v with %q", variables, err, tt.kind, tt.want)
			}
		})
	}
}

// What cannot be written as a text of TIA Portal, or not without a CPU.
func TestBindRefusesByHand(t *testing.T) {
	broken := errors.New("not understood")
	tests := []struct {
		name   string
		change func(p *project.Project, b *plus.Block)
		kind   error
		want   string
	}{
		{"number of the block", func(p *project.Project, _ *plus.Block) { p.Blocks[0].Number = 12 }, errDiffers, "DB12 in the project and DB1 in the CPU"},
		{"block without a number in the CPU", func(p *project.Project, b *plus.Block) { p.Blocks[0].Number, b.Number = 1, 0 }, errNotCompared, "DB1 in the project, and the CPU sent no number"},
		{"block that Browse did not understand", func(_ *project.Project, b *plus.Block) { b.Err = broken }, broken, "not understood"},
		{"block without a type", func(_ *project.Project, b *plus.Block) { b.Type = nil }, plus.ErrName, "the CPU lists no member"},
		{"member that Browse did not understand", func(_ *project.Project, b *plus.Block) { b.Type.Members[0].Err = broken }, broken, `member "Speed"`},
		{"another class with the name", func(_ *project.Project, b *plus.Block) { b.Class = plus.ClassFunctionBlock }, plus.ErrName, "no data block"},
		{"named value type", func(p *project.Project, _ *plus.Block) { p.Blocks[0].Members[0].Type.Of = "Real" }, errNotCompared, `named value type "Real"`},
		{"block that was refused", func(_ *project.Project, b *plus.Block) { b.Type, b.Err = nil, broken }, broken, "not understood"},
		{"structure that was refused", func(p *project.Project, b *plus.Block) {
			p.Blocks[0].Members[0].Type = project.Type{Kind: project.KindStruct, Members: []project.Member{{Name: "Speed"}}}
			b.Type.Members[0].Err = broken
		}, broken, `member "Speed"`},
		{"quotation mark in a name", func(p *project.Project, b *plus.Block) {
			p.Blocks[0].Members[0].Name, b.Type.Members[0].Name = `Speed"`, `Speed"`
		}, errNotCompared, "the project has no member"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := read(t, motor)
			inside := cpu(t, p)
			tt.change(p, &inside.Blocks[0])
			variables, err := bind(p, inside, "Motor.Speed")
			if variables != nil || !errors.Is(err, tt.kind) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%v, %v\nwant %v with %q", variables, err, tt.kind, tt.want)
			}
		})
	}
	// Program.Variable ends a name at the first quotation mark, so it would take
	// another member.
	t.Run("quotation mark in a name that is asked for", func(t *testing.T) {
		p := read(t, motor)
		p.Blocks[0].Members[0].Name = `Speed"`
		inside := cpu(t, p)
		if v, err := bind(p, inside, `Motor."Speed""`); v != nil || !errors.Is(err, errNotCompared) {
			t.Errorf("%v, %v", v, err)
		}
	})
	t.Run("two blocks with the name", func(t *testing.T) {
		p := read(t, motor)
		inside := cpu(t, p)
		inside.Blocks = append(inside.Blocks, inside.Blocks[0])
		if v, err := bind(p, inside, "Motor.Speed"); v != nil || !errors.Is(err, plus.ErrName) {
			t.Errorf("%v, %v", v, err)
		}
	})
}

// Exports that TIA Portal wrote, of public projects. The CPU is made from the same
// files, so this shows that bind takes what is in real projects, and nothing of a CPU.
func TestBindRealExports(t *testing.T) {
	const dir = "../../../testdata/project/"
	for _, tt := range []struct {
		block, files string
		names        int
	}{
		{"DB38151_Dy_SubTimeEventRTC", "exports/PS2001-pal-software/*.xml", 187},
		{"DB_DI", "exports/Smart_Factory/DB_DI.xml", 51},
		{"GT_Array_Opt", "s7-ground-truth/sources/[045]*", 88},
		{"GT_Array_Std", "s7-ground-truth/sources/[045]*", 88},
		{"GT_UdtDb_Opt", "s7-ground-truth/sources/[045]*", 10},
	} {
		t.Run(tt.block, func(t *testing.T) {
			files, err := filepath.Glob(dir + tt.files)
			if err != nil || len(files) == 0 {
				t.Fatal(files, err)
			}
			var in []project.Input
			for _, f := range files {
				b, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				in = append(in, project.Input{Name: f, Data: b})
			}
			p, err := project.Read(in...)
			if err != nil {
				t.Fatal(err)
			}
			p.Blocks = slices.DeleteFunc(slices.Clone(p.Blocks), func(b project.DataBlock) bool { return b.Name != tt.block })
			var names []string
			for v := range p.Variables(&p.Blocks[0]) {
				if v.Type.Name != "DTL" { // a structure for module plus
					names = append(names, tt.block+"."+v.Path)
				}
			}
			if _, err := bind(p, cpu(t, p), names...); err != nil || len(names) != tt.names {
				t.Errorf("%d names, %v", len(names), err)
			}
		})
	}
}

// The number of a block is compared when the export has it, and is the same here.
func TestBindNumber(t *testing.T) {
	p := read(t, motor)
	p.Blocks[0].Number = 12
	if _, err := bind(p, cpu(t, p), "Motor.Speed"); err != nil {
		t.Error(err)
	}
}

// An attribute that says that there is no protection is none.
func TestBindNotProtected(t *testing.T) {
	p := read(t, replace(t, motor, "'TRUE' }", "'TRUE'; IsKnowHowProtected := 'False' }"))
	if _, err := bind(p, cpu(t, p), "Motor.Speed"); err != nil {
		t.Error(err)
	}
}

// One name that does not fit refuses all, and each of them is in the error.
func TestBindAllOrNothing(t *testing.T) {
	inside := cpu(t, read(t, replace(t, replace(t, motor, "Speed : Real", "Speed : DInt"), "High : Int", "Top : Int")))
	variables, err := bind(read(t, motor), inside, "Motor.Count[1]", "Motor.Speed", "Motor.Text", "Motor.Limits.High")
	if variables != nil || !errors.Is(err, errDiffers) || !errors.Is(err, plus.ErrName) {
		t.Fatal(variables, err)
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], `"Motor.Speed": the CPU does not fit the project: `) || !strings.HasPrefix(lines[1], `"Motor.Limits.High": no such variable: `) {
		t.Errorf("%q", lines)
	}
}

// Where a member is does not matter, and neither does what else the CPU has: the
// numbers are those of this CPU.
func TestBindOtherOrderAndMoreMembers(t *testing.T) {
	p := read(t, motor)
	inside := cpu(t, read(t, replace(t, motor, "   Speed : Real;\n   Text : String[20];\n", "   New : DInt;\n   Text : String[20];\n   Speed : Real;\n")))
	if _, err := bind(p, inside, "Motor.Speed", "Motor.Text", "Motor.Axis[1].Label"); err != nil {
		t.Error(err)
	}
}

// A CPU does not send the name of a user type. So one that was exchanged for another
// with the same members fits, although it can mean something else.
func TestBindLimitationAnotherUserType(t *testing.T) {
	p := read(t, motor)
	inside := cpu(t, read(t, replace(t, motor, `"UT_Axis"`, `"UT_Other"`)))
	if _, err := bind(p, inside, "Motor.Axis[1].Speed", "Motor.Axis[2].Label"); err != nil {
		t.Errorf("the limitation is gone, so change the documents: %v", err)
	}
	inside = cpu(t, read(t, replace(t, motor, `Array[1..2] of "UT_Axis"`, "Array[1..2] of Struct Speed : Real; Label : String[10]; END_STRUCT")))
	if _, err := bind(p, inside, "Motor.Axis[1].Speed"); err != nil {
		t.Errorf("the same for a structure without a name: %v", err)
	}
}

// What of a project is not in what Browse finds, or not compared: start values,
// comments, the kind of access, and names that were not asked for.
func TestBindLimitationNotCompared(t *testing.T) {
	p := read(t, motor)
	for name, text := range map[string]string{
		"start value":  replace(t, motor, "Speed : Real", "Speed : Real := 5.0"),
		"comment":      replace(t, motor, "Speed : Real;", "Speed : Real; // in km/h"),
		"access":       replace(t, motor, "'TRUE'", "'FALSE'"),
		"another name": replace(t, motor, "Text : String[20]", "Text : Int"),
	} {
		if _, err := bind(p, cpu(t, read(t, text)), "Motor.Speed"); err != nil {
			t.Errorf("%s: the limitation is gone, so change the documents: %v", name, err)
		}
	}
}

// bind has only what Browse found. A change of the CPU after that is not in it.
// Session.Read notices one that lasts (TestReadAfterChange with the test server).
func TestBindLimitationOnlyWhatBrowseFound(t *testing.T) {
	p := read(t, motor)
	before := cpu(t, p)
	after := cpu(t, read(t, replace(t, motor, "Speed : Real", "Speed : DInt")))
	if _, err := bind(p, before, "Motor.Speed"); err != nil {
		t.Error(err)
	}
	if _, err := bind(p, after, "Motor.Speed"); !errors.Is(err, errDiffers) {
		t.Error(err)
	}
}

// Both modules have the same name for each type that plus gives a value for.
func TestTypeNames(t *testing.T) {
	names := strings.Fields(`Bool Byte Word DWord LWord SInt Int DInt LInt USInt UInt UDInt ULInt Real LReal S5Time Time LTime Date
		Time_Of_Day LTime_Of_Day Date_And_Time LDT Char WChar String WString HW_ANY HW_DEVICE HW_DPMASTER HW_DPSLAVE HW_IO HW_IOSYSTEM
		HW_SUBMODULE HW_MODULE HW_INTERFACE HW_IEPORT HW_HSC HW_PWM HW_PTO PORT RTM PIP OB_ANY OB_DELAY OB_TOD OB_CYCLIC OB_ATT OB_PCYCLE
		OB_HWINT OB_DIAG OB_TIMEERROR OB_STARTUP CONN_ANY CONN_PRG CONN_OUC CONN_R_ID DB_ANY DB_WWW DB_DYN EVENT_ANY EVENT_ATT EVENT_HWINT
		OPC_UA_LocalizedTextEncodingMask OPC_UA_ByteStringActualLength`)
	text := "DATA_BLOCK D { S7_Optimized_Access := 'TRUE' } STRUCT\n"
	var want []string
	for _, name := range names {
		text += "   m" + name + " : " + name + ";\n"
		want = append(want, "D.m"+name)
	}
	p := read(t, text+"END_STRUCT; BEGIN END_DATA_BLOCK")
	for i, m := range p.Blocks[0].Members {
		if m.Type.Name != names[i] || m.Type.Kind != project.KindElementary {
			t.Errorf("%s is %s %s", names[i], m.Type.Kind, m.Type.Name)
		}
	}
	if _, err := bind(p, cpu(t, p), want...); err != nil { // cpu fails for a name that plus does not have
		t.Error(err)
	}
}
