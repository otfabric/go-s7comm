// SPDX-License-Identifier: MIT

package startval_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/internal/startval"
	"github.com/otfabric/go-s7comm/project"
)

func read(t testing.TB, src string) *project.Project {
	t.Helper()
	p, err := project.Read(project.Input{Name: "a.db", Data: []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// typ returns the type of a declaration such as "String[10]".
func typ(t testing.TB, p *project.Project, declared string) project.Type {
	t.Helper()
	b := read(t, "DATA_BLOCK B STRUCT a : "+declared+"; END_STRUCT; END_DATA_BLOCK").Blocks[0]
	at := b.Members[0].Type
	if n := p.NamedType(declared); n != nil {
		at = project.Type{Kind: project.KindElementary, Name: n.Name, Of: n.Base}
	}
	return at
}

const truthDir = "../../testdata/project/s7-ground-truth/"

type truthBlock struct {
	Name, Source string
	Optimized    bool
	Size         int
	Leaves       []struct {
		Path, Datatype, Literal string
		Raw                     string `json:"raw_hex"`
	}
}

func truth(t *testing.T) []truthBlock {
	t.Helper()
	var all struct{ Blocks []truthBlock }
	b, err := os.ReadFile(truthDir + "expected_values.json")
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil {
		t.Fatal(err)
	}
	return all.Blocks
}

// latin1 is the code page that the author of s7-ground-truth assumed.
func latin1(r rune) (byte, bool) { return byte(r), r >= 0xA0 && r <= 0xFF }

// Every start value of s7-ground-truth gives the bytes that its author expected and, by its
// README, read from controllers after the download. One value differed there: StrEscapes,
// where S7-1200 and S7-1500 took the $5 of $$5 for the character 5. It is refused.
func TestGroundTruth(t *testing.T) {
	values, images, refused := 0, 0, 0
	for _, want := range truth(t) {
		types := "sources/00_udts.udt"
		if strings.HasPrefix(want.Source, "sources/s7-300/") {
			types = "sources/s7-300/00_udts.udt"
		}
		var inputs []project.Input
		for _, name := range []string{types, want.Source} {
			data, err := os.ReadFile(truthDir + name)
			if err != nil {
				t.Fatal(err)
			}
			inputs = append(inputs, project.Input{Name: name, Data: data})
		}
		p, err := project.Read(inputs...)
		if err != nil {
			t.Fatal(err)
		}
		b := p.Block(want.Name)
		if b == nil {
			t.Errorf("no block %s", want.Name)
			continue
		}
		raw := map[string]string{}
		for _, l := range want.Leaves {
			raw[strings.TrimPrefix(l.Path, want.Name+".")] = l.Raw
		}
		r := &startval.Reader{Project: p, CodePage: latin1}
		for v := range p.Variables(b) {
			if v.Type.Kind != project.KindElementary {
				continue // of a function block, or an array of a system type
			}
			var got []byte
			var err error
			if v.From == project.StartFromNone {
				got, err = startval.Default(v.Type)
			} else {
				got, err = r.Value(v.Type, v.Start)
			}
			if strings.Contains(v.Start, "$$5") {
				if !strings.HasSuffix(v.Path, "StrEscapes") || !errors.Is(err, startval.ErrForm) {
					t.Errorf("%s.%s: %x, %v", want.Name, v.Path, got, err)
				}
				refused++
				continue
			}
			if err != nil || hex.EncodeToString(got) != raw[v.Path] {
				t.Errorf("%s.%s %s %q: %x, %v; want %s", want.Name, v.Path, v.Type.Name, v.Start, got, err, raw[v.Path])
			}
			values++
		}
		m := &project.Manifest{Family: project.FamilyS71500}
		if b.Access == project.AccessUnspecified {
			m.Family = project.FamilyS7300 // which has no other
		}
		l, err := p.Layout(want.Name, m)
		if err != nil {
			t.Fatal(err)
		}
		if l.State != project.StateComputed {
			continue
		}
		image, unused, err := r.Image(l, all())
		unused = slices.DeleteFunc(unused, func(u startval.Unused) bool { return strings.HasSuffix(u.Path, "StrEscapes") })
		if err != nil || len(unused) != 0 || len(image) != want.Size {
			t.Errorf("%s: %d bytes, %v, %v", want.Name, len(image), unused, err)
		}
		for v := range l.Variables() {
			at := image[v.Offset.Byte():][:v.Size]
			if v.Type.Name == "Bool" {
				at = []byte{at[0] >> v.Offset.Bit() & 1}
			}
			if hex.EncodeToString(at) != raw[v.Path] && !strings.HasSuffix(v.Path, "StrEscapes") {
				t.Errorf("%s.%s: %x in the image, want %s", want.Name, v.Path, at, raw[v.Path])
			}
		}
		images++
	}
	if values != 1050 || images != 31 || refused != 5 {
		t.Errorf("%d values, %d images, %d refused", values, images, refused)
	}
}

func TestValues(t *testing.T) {
	const types = "TYPE Mode : UInt ( OFF := 0, \"half on\" := 16#10, ON := 300 ) := ON; Plain : SInt ( LOW := -5 ); END_TYPE"
	p := read(t, types)
	for declared, values := range map[string]map[string]string{
		"Bool":       {"true": "01", "False": "00", "1": "01", "2#0": "00", "BOOL#16#1": "01", "bool#true": "01"},
		"SInt":       {"-128": "80", "+127": "7f", "SINT#255": "ff", "16#80": "80", "SINT#16#FF": "ff", "1_0": "0a", "8#17": "0f"},
		"USInt":      {"255": "ff", "2#1111_0000": "f0"},
		"Int":        {"-32768": "8000", "16#7FFF": "7fff", "INT#10#12": "000c", "int#-1": "ffff", "-0": "0000"},
		"DInt":       {"L#-1": "ffffffff", "16#7FFF_FFFF": "7fffffff"},
		"LInt":       {"-9223372036854775808": "8000000000000000"},
		"ULInt":      {"18446744073709551615": "ffffffffffffffff"},
		"Byte":       {"-1": "ff", "255": "ff", "b#16#0a": "0a"},
		"Word":       {"C#123": "0123", "w#16#ff": "00ff", "B#(1, 16#FF)": "01ff", "WORD#B#(0,2)": "0002", "-32768": "8000"},
		"DWord":      {"B#(1,2,3,4)": "01020304", "DW#16#1": "00000001"},
		"LWord":      {"LWORD#16#1": "0000000000000001", "-1": "ffffffffffffffff"},
		"Real":       {"1": "3f800000", "0.0e-99": "00000000", "-0": "80000000", "1.1754944e-38": "00800000", "-1.5e+1": "c1700000", "REAL#1_0.0": "41200000", "1.0E-5": "3727c5ac"},
		"LReal":      {"LREAL#0.5": "3fe0000000000000"},
		"S5Time":     {"S5T#10ms": "0001", "s5time#2h46m30s": "3999", "S5T#1M": "1600"},
		"Time":       {"T#5h10s": "0112cf90", "TIME#-1ms": "ffffffff", "T#100h": "15752a00", "T#2147483647MS": "7fffffff"},
		"LTime":      {"LT#1us": "00000000000003e8", "LTIME#1s_1ns": "000000003b9aca01", "LT#-9223372036854775808ns": "8000000000000000"},
		"Date":       {"DATE#1990-1-2": "0001", "d#2169-06-06": "ffff"},
		"TOD":        {"TIME_OF_DAY#1:2:3": "0038cef8", "TOD#00:00:00.5": "000001f4"},
		"LTOD":       {"LTOD#00:00:00.000_000_001": "0000000000000001"},
		"DT":         {"DATE_AND_TIME#1999-12-31-1:2:3.004": "9912310102030046"},
		"LDT":        {"DATE_AND_LTIME#1970-01-01-0:0:0.000_000_1": "0000000000000064"},
		"DTL":        {"DTL#1970-01-01-0:0:0.0": "07b201010500000000000000"},
		"Char":       {"'A'": "41", "CHAR#'$41'": "41", "'$''": "27", "'$n'": "!", "'$E9'": "e9", "'$80'": "80"},
		"WChar":      {"WCHAR#'$20AC'": "20ac", "'a'": "0061"},
		"String[6]":  {"'a$L$P$R$T'": "0605610a0c0d0900", "'$N'": "06020d0a00000000", "STRING#'$$$'$41'": "0603242741000000", "'$$x$$$$'": "0604247824240000", "'$ff$24$35'": "0603ff2435000000", "''": "0600000000000000"},
		"WString[2]": {"WSTRING#'$00e9a'": "0002000200e90061", "''": "0002000000000000"},
		"HW_IO":      {"16#10": "0010"},
		"OB_ANY":     {"INT#-3": "fffd"},
		"Mode":       {"off": "0000", "Mode#ON": "012c", "mode#\"half on\"": "0010", "7": "0007"},
	} {
		at := typ(t, p, declared)
		for text, want := range values {
			got, err := (&startval.Reader{Project: p}).Value(at, " "+text+" ")
			if want == "!" {
				if !errors.Is(err, startval.ErrForm) || got != nil {
					t.Errorf("%s %s: %x, %v", declared, text, got, err)
				}
				continue
			}
			if err != nil || hex.EncodeToString(got) != want {
				t.Errorf("%s := %s: %x, %v; want %s", declared, text, got, err, want)
			}
		}
	}
}

func TestRefused(t *testing.T) {
	p := read(t, "")
	for declared, texts := range map[string]struct{ form, limits []string }{
		"Bool":       {[]string{"", "yes", "3#1", "BOOL#", "1.0", "x#1"}, []string{"2", "-1"}},
		"SInt":       {[]string{"16#-1", "1__0", "_1", "1_", "+", "--1", "+-1", "0x1", "16#"}, []string{"128", "-129", "256", "SINT#256", "16#100", "99999999999999999999"}},
		"Int":        {[]string{"DINT#1", "1.0"}, []string{"32768", "-32769", "16#8000", "INT#32768"}},
		"UInt":       {nil, []string{"-1", "65536"}},
		"LInt":       {nil, []string{"9223372036854775808", "-9223372036854775809"}},
		"Byte":       {[]string{"B#(1)", "C#1"}, []string{"256", "-129"}},
		"Word":       {[]string{"B#(1)", "B#(1,2", "B#(1,x)", "C#", "C#1A", "C#1_0"}, []string{"B#(1,256)", "B#(-1,1)", "C#1000", "65536"}},
		"LWord":      {[]string{"B#(1,2,3,4,5,6,7,8)"}, nil},
		"Real":       {[]string{"Inf", "NaN", "0x1p3", "1,5", "1._5_", "", "e"}, []string{"1.0e39", "1.0e-50", "-1.0e-40", "1.17549e-38"}},
		"LReal":      {[]string{"REAL#1.0"}, []string{"1.0e400", "1.0e-400", "2.2e-308"}},
		"S5Time":     {[]string{"S5T#1d", "S5T#", "10ms", "T#1s"}, []string{"S5T#3h", "S5T#-1s", "S5T#5ms", "S5T#10s_10ms"}},
		"Time":       {[]string{"T#1", "T#1s1h", "T#1s1s", "T#-", "T#1us", "T#1.5s", "T#1x", "T#_1s", "T#1s_", "T#1s__1ms"}, []string{"T#25d", "T#1d24h", "T#1h60m", "T#99999999999999999999s", "T#-25d"}},
		"LTime":      {nil, []string{"LT#9223372036854775808ns", "LT#106752d", "LT#1s1000ms"}},
		"Date":       {[]string{"1990-01-01", "D#1990-01", "D#1990-01-01-00:00:00", "D#x-1-1", "D#01990-01-01"}, []string{"D#1989-12-31", "D#1991-02-29", "D#1990-13-01", "D#1990-00-01", "D#2169-06-07"}},
		"TOD":        {[]string{"12:00:00", "TOD#12:00", "TOD#12:00:00.", "TOD#12:00:00.1234", "TOD#12:00:0x", "TOD#1:1:1.-1"}, []string{"TOD#24:00:00", "TOD#0:60:0"}},
		"DT":         {[]string{"DT#1990-01-01", "DT#1990", "1990-01-01-00:00:00"}, []string{"DT#2090-01-01-00:00:00", "DT#1990-01-01-24:00:00"}},
		"LDT":        {nil, []string{"LDT#1969-12-31-23:59:59", "LDT#2262-04-12-00:00:00"}},
		"Char":       {[]string{"A", "''", "'AB'", "'$'", "'''", "'$x'", "'\u20ac'", "'\u0080'", "'\u00e9'", "WCHAR#'a'", "'"}, nil},
		"WChar":      {[]string{"'ab'"}, []string{"'\U0001F600'", "'$D800'"}},
		"String[3]":  {[]string{"abc", "'a'b'", "'a", "'$$5'", "'$$a'", "'\u20ac'", "'\xff'"}, []string{"'abcd'"}},
		"WString[3]": {[]string{"STRING#'a'", "'$$5'"}, []string{"'abcd'", "'\U0001F600'"}},
	} {
		at := typ(t, p, declared)
		for _, text := range texts.form {
			if b, err := (&startval.Reader{Project: p}).Value(at, text); !errors.Is(err, startval.ErrForm) || b != nil {
				t.Errorf("%s := %s: %x, %v", declared, text, b, err)
			}
		}
		for _, text := range texts.limits {
			if b, err := new(startval.Reader).Value(at, text); !errors.Is(err, startval.ErrRange) || b != nil {
				t.Errorf("%s := %s: %x, %v", declared, text, b, err)
			}
		}
	}
	if b, err := startval.Default(typ(t, p, "WString[1]")); err != nil || hex.EncodeToString(b) != "000100000000" {
		t.Errorf("%x, %v", b, err)
	}
	if _, err := (&startval.Reader{Project: p}).Value(project.Type{Kind: project.KindSystem, Name: "IEC_TIMER"}, "1"); !errors.Is(err, startval.ErrForm) {
		t.Error(err)
	}
}

// all is a limit that no test reaches.
func all() *startval.Most { return &startval.Most{Unused: math.MaxInt, Bytes: math.MaxInt} }

// What has no bytes is listed, and the values around it are there.
func TestImage(t *testing.T) {
	p := read(t, `TYPE Mode : USInt ( OFF := 4, ON := 5 ); Other : USInt ( A := 1, B := 2 ) := B; END_TYPE
DATA_BLOCK B { S7_Optimized_Access := 'FALSE' } STRUCT
 a : Bool; b : Bool := TRUE; c : Char; w : WChar; d : IEC_TIMER; e : Int := 40000; f : Mode; g : Other; h : Array[0..1] of Int; i : String[2]; j : DT; k : Int := 7; l : Array[0..1] of Int := 3;
END_STRUCT;
BEGIN h[1] := 9; END_DATA_BLOCK`)
	l, err := p.Layout("B", nil)
	if err != nil {
		t.Fatal(err)
	}
	image, unused, err := (&startval.Reader{Project: p}).Image(l, all())
	if err != nil {
		t.Fatal(err)
	}
	want := "02200020" + strings.Repeat("00", 16) + "0000" + "0402" + "0000" + "0009" + "02000000" + "9001010000000002" + "0007" + "00000000"
	if hex.EncodeToString(image) != want {
		t.Errorf("%x\nwant\n%s", image, want)
	}
	var got []string
	for _, u := range unused {
		got = append(got, u.Path+" "+u.Text+": "+u.Err.Error())
	}
	if w := []string{
		"d : " + startval.ErrInside.Error(), "e 40000: " + startval.ErrRange.Error(),
		"l[0] : " + startval.ErrWhole.Error(), "l[1] : " + startval.ErrWhole.Error(),
	}; !slices.Equal(got, w) {
		t.Errorf("%q", got)
	}
}

// A start value that fits no value of the data block is not lost in silence, in the data
// block or in a type of it, and no image is made without offsets.
func TestImageLost(t *testing.T) {
	const src = `TYPE U STRUCT x : Array[0..1] of Int; END_STRUCT END_TYPE TYPE V STRUCT q : Int; END_STRUCT END_TYPE
DATA_BLOCK B { S7_Optimized_Access := 'FALSE' } STRUCT s : STRUCT u : Array[0..1] of "U"; END_STRUCT; v : "U"; h : Array[0..1] of Int; END_STRUCT; BEGIN h[5] := 9; kk := 7; h[0] := 1; END_DATA_BLOCK
DATA_BLOCK C { S7_Optimized_Access := 'FALSE' } STRUCT a : Int; END_STRUCT; BEGIN zz := 1; END_DATA_BLOCK
DATA_BLOCK O { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; BEGIN END_DATA_BLOCK`
	p := read(t, src)
	l, err := p.Layout("B", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, unused, err := (&startval.Reader{Project: p}).Image(l, all())
	if err != nil || len(unused) != 2 {
		t.Fatalf("%v, %v", unused, err)
	}
	for i, want := range []string{"h[5]", "kk"} {
		if u := unused[i]; u.Path != "" || !strings.Contains(u.Text, want) || !errors.Is(u.Err, startval.ErrPlace) {
			t.Errorf("%+v, want %s", u, want)
		}
	}
	l, err = p.Layout("O", nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _, err := (&startval.Reader{Project: p}).Image(l, all()); !errors.Is(err, startval.ErrOffsets) || b != nil {
		t.Errorf("%x, %v", b, err)
	}
}

// The same for the types that the data block itself is made of, and for a type with the name
// of the data block. Each value of another data block, or in a type that is not used, is not
// among them.
func TestImageLostInType(t *testing.T) {
	const start = `<Subelement Path="7"><StartValue>9</StartValue></Subelement>`
	xml := func(name, in string) project.Input {
		return project.Input{Name: name + ".xml", Data: []byte(`<Document><Engineering version="V18" /><SW.Types.PlcStruct ID="0"><AttributeList><Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="None">` + in + `</Section></Sections></Interface><Name>` + name + `</Name></AttributeList></SW.Types.PlcStruct></Document>`)}
	}
	for src, want := range map[string]int{
		`B { S7_Optimized_Access := 'FALSE' } "U" BEGIN END_DATA_BLOCK`:                                                1,
		`B { S7_Optimized_Access := 'FALSE' } "V" BEGIN END_DATA_BLOCK`:                                                1,
		`B { S7_Optimized_Access := 'FALSE' } Array[0..1] of "U" BEGIN END_DATA_BLOCK`:                                 1,
		`B { S7_Optimized_Access := 'FALSE' } Array[0..1] of Struct u : "U"; v : "V"; END_STRUCT BEGIN END_DATA_BLOCK`: 1,
		`B { S7_Optimized_Access := 'FALSE' } "V" BEGIN u.a[8] := 1; END_DATA_BLOCK`:                                   2,
		`B { S7_Optimized_Access := 'FALSE' } STRUCT a : "V"; END_STRUCT; BEGIN END_DATA_BLOCK`:                        1,
		`"U" { S7_Optimized_Access := 'FALSE' } STRUCT a : "U"; END_STRUCT; BEGIN END_DATA_BLOCK`:                      1,
		`"V" { S7_Optimized_Access := 'FALSE' } STRUCT a : "V"; END_STRUCT; BEGIN END_DATA_BLOCK`:                      1,
		`B { S7_Optimized_Access := 'FALSE' } STRUCT a : "W"; END_STRUCT; BEGIN END_DATA_BLOCK`:                        0,
		`B { S7_Optimized_Access := 'FALSE' } "W" BEGIN END_DATA_BLOCK`:                                                0,
	} {
		p, err := project.Read(xml("U", `<Member Name="a" Datatype="Array[0..1] of Int">`+start+`</Member>`), xml("V", `<Member Name="u" Datatype="&quot;U&quot;" />`), xml("W", `<Member Name="a" Datatype="Int" />`),
			project.Input{Name: "b.db", Data: []byte("DATA_BLOCK " + src)})
		if err != nil {
			t.Fatal(err)
		}
		l, err := p.Layout(p.Blocks[0].Name, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, unused, err := (&startval.Reader{Project: p}).Image(l, all())
		if err != nil || len(unused) != want {
			t.Errorf("%s: %v, %v", src, unused, err)
		}
		for _, u := range unused {
			// The type is named, unless the data block has its name.
			if !errors.Is(u.Err, startval.ErrPlace) || u.Path != "" || (strings.HasPrefix(u.Text, "a[") && !strings.HasPrefix(src, `"U"`)) != strings.Contains(u.Err.Error(), `(in type "U")`) {
				t.Errorf("%s: %+v", src, u)
			}
		}
	}
}

// A constant that has no value in an export is no start value, and it is not as if there
// were none.
func TestConstantWithoutValue(t *testing.T) {
	p, err := project.Read(project.Input{Name: "b.xml", Data: []byte(`<Document><Engineering version="V18" /><SW.Blocks.GlobalDB ID="0"><AttributeList><Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="Static">` +
		`<Member Name="a" Datatype="Int"><StartValue ConstantName="K"></StartValue></Member><Member Name="b" Datatype="Int"><StartValue ConstantName="K">5</StartValue></Member>` +
		`</Section></Sections></Interface><MemoryLayout>Standard</MemoryLayout><Name>B</Name></AttributeList></SW.Blocks.GlobalDB></Document>`)})
	if err != nil {
		t.Fatal(err)
	}
	l, err := p.Layout("B", nil)
	if err != nil {
		t.Fatal(err)
	}
	image, unused, err := (&startval.Reader{Project: p}).Image(l, all())
	if err != nil || hex.EncodeToString(image) != "00000005" || len(unused) != 1 || unused[0].Text != "a the constant 'K' without its value" {
		t.Errorf("%x, %+v, %v", image, unused, err)
	}
}

// The list ends at the limit, whatever it counts, and the limit holds for all data blocks
// that are read with it. The paths of values are not made first: they have 32 MB here.
func TestImageLimits(t *testing.T) {
	name := strings.Repeat("N", 1000)
	const std, deep, depth = "{ S7_Optimized_Access := 'FALSE' }", 2000, 16
	p := read(t, "DATA_BLOCK A "+std+" STRUCT a : Array[1..3] of IEC_TIMER; END_STRUCT; BEGIN x := 1; END_DATA_BLOCK\n"+
		"DATA_BLOCK B "+std+" STRUCT "+strings.Repeat(name+" : Struct ", depth)+fmt.Sprintf("a : Array[1..%d] of IEC_TIMER; ", deep)+strings.Repeat("END_STRUCT; ", depth)+"END_STRUCT; END_DATA_BLOCK")
	image := func(block string, most *startval.Most) (int, error) {
		l, err := p.Layout(block, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, unused, err := (&startval.Reader{Project: p}).Image(l, most)
		if (b == nil) != (err != nil) {
			t.Errorf("%d bytes, %v", len(b), err)
		}
		return len(unused), err
	}
	const bytes = len("x 1") + 3*len("a[1]")
	path := depth*(len(name)+1) + len("a[1]")
	for _, c := range []struct {
		block string
		most  startval.Most
		n     int
		err   error
		left  startval.Most
	}{
		{"A", startval.Most{Unused: 4, Bytes: bytes}, 4, nil, startval.Most{}},
		{"A", startval.Most{Unused: 3, Bytes: bytes}, 0, startval.ErrMany, startval.Most{Unused: -1}},
		{"A", startval.Most{Unused: 4, Bytes: bytes - 1}, 0, startval.ErrMany, startval.Most{Bytes: -1}},
		{"A", startval.Most{Unused: 0, Bytes: bytes}, 0, startval.ErrMany, startval.Most{Unused: -1, Bytes: bytes - 3}},
		{"B", startval.Most{Unused: 9, Bytes: 1 << 30}, 0, startval.ErrMany, startval.Most{Unused: -1, Bytes: 1<<30 - 10*path - 1}},
		{"B", startval.Most{Unused: deep, Bytes: 5 * path}, 0, startval.ErrMany, startval.Most{Unused: deep - 6, Bytes: -path}},
	} {
		most := c.most
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		n, err := image(c.block, &most)
		runtime.ReadMemStats(&after)
		if n != c.n || !errors.Is(err, c.err) || most != c.left {
			t.Errorf("%s, %+v: %d, %v, left %+v, want %+v", c.block, c.most, n, err, most, c.left)
		}
		if got := after.TotalAlloc - before.TotalAlloc; got > 1<<20 {
			t.Errorf("%s, %+v: %d bytes allocated", c.block, c.most, got)
		}
	}
	most := startval.Most{Unused: 7, Bytes: 1000}
	if _, err := image("A", &most); err != nil {
		t.Error(err)
	}
	if _, err := image("A", &most); !errors.Is(err, startval.ErrMany) {
		t.Errorf("two data blocks: %v", err)
	}
}

// A literal is one, whatever a constant or a named value type is called; and a name stands
// for a value of the type that is read only when it is one of that type.
func TestNames(t *testing.T) {
	p, err := project.Read(project.Input{Name: "a.udt", Data: []byte(`TYPE "16" : Int ( "10" := 5 ); "INT" : Int ( "3" := 44 ); M : USInt ( "10" := 7, X := 16#FF, W := 3 ); END_TYPE`)},
		project.Input{Name: "t.xml", Data: []byte(`<Document><SW.Tags.PlcTagTable ID="0"><AttributeList><Name>T</Name></AttributeList><ObjectList>` +
			constant("10", "Int", "99") + constant("TRUE", "Bool", "FALSE") + constant("T#1s", "Time", "T#9s") + constant("U", "USInt", "16#FF") +
			constant("W", "Word", "16#0080") + constant("S", "String", "'$0041'") + constant("N", "Int", " -1 ") + constant("Bad", "Int", "N") +
			`</ObjectList></SW.Tags.PlcTagTable></Document>`)})
	if err != nil {
		t.Fatal(err)
	}
	r := &startval.Reader{Project: p}
	for _, c := range [][3]string{
		{"Int", "10", "000a"}, {"Int", `"10"`, "0063"}, {"Bool", "TRUE", "01"}, {"Bool", `"TRUE"`, "00"}, {"Time", "T#1s", "000003e8"},
		{"Int", "16#10", "0010"}, {"Int", "INT#3", "0003"}, {"M", "10", "0a"}, {"M", `M#"10"`, "07"}, {"M", "w", "03"}, {"USInt", "M#X", "ff"},
		{"USInt", "U", "ff"}, {"Int", "n", "ffff"}, {"Word", "W", "0080"},
		{"SInt", "U", ""}, {"SInt", "M#X", ""}, {"SInt", "W", ""}, {"WString[9]", "S", ""}, {"DWord", "N", ""}, {"Int", "Bad", ""}, {"M", "Y", ""},
	} {
		b, err := r.Value(typ(t, p, c[0]), c[1])
		if hex.EncodeToString(b) != c[2] || (c[2] == "") != errors.Is(err, startval.ErrForm) {
			t.Errorf("%s := %s: %x, %v; want %q", c[0], c[1], b, err, c[2])
		}
	}
}

func constant(name, typ, value string) string {
	return `<SW.Tags.PlcUserConstant ID="1"><AttributeList><DataTypeName>` + typ + `</DataTypeName><Name>` + name + `</Name><Value>` + value + `</Value></AttributeList></SW.Tags.PlcUserConstant>`
}

func FuzzValue(f *testing.F) {
	names := []string{"Bool", "SInt", "Word", "DWord", "ULInt", "Real", "S5Time", "Time", "LTime", "Date", "TOD", "LTOD", "DT", "LDT", "DTL", "Char", "WChar", "String[5]", "WString[5]"}
	p := read(f, "")
	var types []project.Type
	for _, n := range names {
		types = append(types, typ(f, p, n))
	}
	for i, s := range []string{"TRUE", "SINT#16#FF", "B#(1,2)", "B#(1,2,3,4)", "1_0", "-1.0e-5", "S5T#1S_230MS", "T#-1D_2H", "LT#1us", "D#1990-01-01", "TOD#1:2:3.4", "LTOD#1:2:3.4_5", "DT#1990-01-01-1:2:3", "LDT#1990-01-01-1:2:3", "DTL#1990-01-01-1:2:3", "'$41'", "'$0041'", "'$N$$'", "WSTRING#'a'"} {
		f.Add(uint8(i), s)
	}
	f.Fuzz(func(t *testing.T, i uint8, text string) {
		at := types[int(i)%len(types)]
		b, err := (&startval.Reader{Project: p}).Value(at, text)
		if err == nil && len(b) != at.Size() {
			t.Errorf("%s := %q: %d bytes", at.Name, text, len(b))
		}
		if err != nil && (b != nil || !errors.Is(err, startval.ErrForm) && !errors.Is(err, startval.ErrRange)) {
			t.Errorf("%s := %q: %x, %v", at.Name, text, b, err)
		}
	})
}

// strconv.ParseFloat reads at most five digits of an exponent. Where that matters, Float has
// the right number or none, and for all others it is the same.
func TestFloat(t *testing.T) {
	small, large := "0."+strings.Repeat("0", 9999)+"1", "1"+strings.Repeat("0", 9999)
	if f, err := strconv.ParseFloat(small+"e100000000", 64); f != 1 || err != nil {
		t.Logf("strconv has another answer now: %v, %v", f, err)
	}
	for text, want := range map[string]float64{
		small + "e10000": 1, large + "e-9999": 1, "-" + large + "e-10000": -0.1, "+7": 7, "1.": 1, ".5": 0.5, "0": 0, "-0.0": math.Copysign(0, -1), "000.0e99999999999999999999": 0, "12.50E+3": 12500, "-120.05e-1": -12.005,
		"1e308": 1e308, "4.9406564584124654e-324": 5e-324, "00000000001e000000000000000000000000002": 100, "1" + strings.Repeat("0", 200_000) + "e-200000": 1,
	} {
		if got, err := startval.Float(text, 64); err != nil || got != want || math.Signbit(got) != math.Signbit(want) {
			t.Errorf("%.40s: %v, %v, want %v", text, got, err, want)
		}
	}
	for text, want := range map[string]error{
		small + "e100000000": strconv.ErrRange, small + "e99999999999999999999": strconv.ErrRange, large + "e-100000000": strconv.ErrRange, large + "e9223372036854775807": strconv.ErrRange, "1e309": strconv.ErrRange,
		"": strconv.ErrSyntax, ".": strconv.ErrSyntax, "1e": strconv.ErrSyntax, "1.2.3": strconv.ErrSyntax, "+-1": strconv.ErrSyntax, "e5": strconv.ErrSyntax, "1e5.0": strconv.ErrSyntax,
	} {
		if got, err := startval.Float(text, 64); !errors.Is(err, want) {
			t.Errorf("%.40s: %v, %v", text, got, err)
		}
	}
	for text, want := range map[string]struct {
		sign, digits string
		power        int
		ok           bool
	}{
		"1e399": {"", "1", 400, true}, "1e400": {"", "1", 0, false}, "1e-401": {"", "1", -400, true}, "1e-402": {"", "1", 0, false}, "-012.50e3": {"-", "125", 5, true}, "0.00120": {"", "12", -2, true}, "-0e5": {"-", "", 0, true},
	} {
		if sign, digits, power, ok := startval.Decimal(text); sign != want.sign || digits != want.digits || power != want.power || ok != want.ok {
			t.Errorf("%s: %q %q %d %v", text, sign, digits, power, ok)
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		text := fmt.Sprintf("%d.%de%d", r.Int64N(1000)-500, r.Uint64(), r.IntN(660)-330)
		for _, size := range []int{32, 64} {
			got, err := startval.Float(text, size)
			want, other := strconv.ParseFloat(text, size)
			if got != want || (err == nil) != (other == nil) {
				t.Errorf("%s: %v, %v, want %v, %v", text, got, err, want, other)
			}
		}
	}
}
