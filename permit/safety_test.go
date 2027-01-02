// SPDX-License-Identifier: MIT

package permit_test

import (
	"bytes"
	"encoding"
	"encoding/gob"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/otfabric/go-s7comm/permit"
	"github.com/otfabric/go-s7comm/project"
)

// permitsNothing checks a Permit that was not made by Read.
func permitsNothing(t *testing.T, name string, p *permit.Permit) {
	t.Helper()
	if v, ok := p.Find("Mixer.Speed"); ok || v.Name() != "" || v.Way() != nil || len(p.Values()) != 0 || len(p.Blocks()) != 0 {
		t.Errorf("%s permits something", name)
	}
	if _, ok := p.Find(""); ok {
		t.Errorf("%s permits what has no name", name)
	}
}

// There is no way to fill in a Permit, or a description of one.
func TestNothingToFillIn(t *testing.T) {
	permitsNothing(t, "nil", nil)
	permitsNothing(t, "the zero value", &permit.Permit{})
	permitsNothing(t, "new", new(permit.Permit))

	for _, v := range []any{&permit.Permit{}, &permit.Value{}, &permit.Block{}, &permit.Member{}} {
		typ := reflect.TypeOf(v)
		for i := range typ.Elem().NumField() {
			if f := typ.Elem().Field(i); f.IsExported() || f.Anonymous {
				t.Errorf("%s has the field %s", typ, f.Name)
			}
		}
		for _, can := range []reflect.Type{
			reflect.TypeFor[json.Unmarshaler](), reflect.TypeFor[encoding.TextUnmarshaler](), reflect.TypeFor[encoding.BinaryUnmarshaler](),
			reflect.TypeFor[gob.GobDecoder](), reflect.TypeFor[xml.Unmarshaler](), reflect.TypeFor[xml.UnmarshalerAttr](), reflect.TypeFor[fmt.Scanner](),
		} {
			if typ.Implements(can) {
				t.Errorf("%s is a %s", typ, can)
			}
		}
		for i := range typ.NumMethod() { // all of them read, and take a name at most
			if m := typ.Method(i); m.Type.NumIn() > 1 && m.Name != "Find" {
				t.Errorf("%s.%s takes something", typ, m.Name)
			}
		}
	}

	// A real one, written out and read again, is an empty one.
	var real any = read(t, []string{"Mixer.Speed"}, line(t))
	b, err := json.Marshal([]any{real})
	if err != nil || string(b) != "[{}]" {
		t.Errorf("JSON: %s, %v", b, err)
	}
	for _, text := range []string{`{}`, `{"values": [{"name": "Mixer.Speed"}], "Values": [{}], "index": {"5:mixer5:speed": 0}, "blocks": [{}]}`} {
		var in struct{ Permit *permit.Permit }
		if err := json.Unmarshal([]byte(`{"Permit": `+text+`}`), &in); err != nil || in.Permit == nil {
			t.Error(err)
		}
		permitsNothing(t, "JSON", in.Permit)
	}
	if err := gob.NewEncoder(new(bytes.Buffer)).Encode(real); err == nil {
		t.Error("gob writes it")
	}
}

// The only exported function that gives a Permit is Read, and none gives a fingerprint.
func TestExported(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.IsExported() {
				got = append(got, fn.Name.Name)
			}
		}
	}
	slices.Sort(got)
	if want := []string{"Marker", "Read"}; !slices.Equal(got, want) {
		t.Errorf("exported functions: %v, want %v", got, want)
	}
}

// It reaches no network and no process, and nothing of this module that talks to a
// controller.
func TestOffline(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/otfabric/go-s7comm/"
	allowed := []string{module + "permit", module + "project", module + "internal/marker", module + "internal/plctype", module + "model/codec"}
	for _, p := range strings.Fields(string(out)) {
		if p == "net" || strings.HasPrefix(p, "net/") || p == "os/exec" || strings.HasPrefix(p, "github.com/") && !slices.Contains(allowed, p) {
			t.Errorf("depends on %s", p)
		}
	}
}

// snapshot is all that a Permit says.
func snapshot(p *permit.Permit) string {
	var b strings.Builder
	for _, v := range p.Values() {
		fmt.Fprintln(&b, v.Name(), v.Block(), v.Place(), v.Type(), v.Way())
	}
	var members func(ms func(func(permit.Member) bool), depth int)
	members = func(ms func(func(permit.Member) bool), depth int) {
		for m := range ms {
			fmt.Fprintln(&b, depth, m.Name(), m.Kind(), m.Type(), m.Length(), m.Dimensions())
			members(m.Members(), depth+1)
		}
	}
	for _, d := range p.Blocks() {
		fmt.Fprintln(&b, d.Name(), d.Number(), d.Optimized(), d.Marker())
		members(d.Members(), 1)
	}
	return b.String()
}

// What somebody does with an answer, or with the files and the list that Read got, changes
// no Permit.
func TestCopies(t *testing.T) {
	in := line(t)
	names := []string{"Mixer.Speed", "Mixer.Valve[1].Steps[-1].Low", "Mixer.Grid[0,1]"}
	right := fingerprint(t, names, in)
	p, err := permit.Read(right, names, in...)
	if err != nil {
		t.Fatal(err)
	}
	before := snapshot(p)
	for i := range in {
		clear(in[i].Data)
		in[i].Name = "x"
	}
	clear(names)
	values, blocks := p.Values(), p.Blocks()
	for _, v := range values {
		way := v.Way()
		for i := range way {
			way[i].Member = "x"
			for k := range way[i].Index {
				way[i].Index[k] = 99
			}
		}
	}
	v, _ := p.Find("Mixer.Grid[0,1]")
	v.Way()[0].Index[0] = 99
	for _, b := range blocks {
		words := b.Marker()
		words[0] = 0
		for m := range b.Members() {
			for i := range m.Dimensions() {
				m.Dimensions()[i].High = 99
			}
		}
	}
	values[0], blocks[0] = permit.Value{}, permit.Block{}
	if after := snapshot(p); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

func TestConcurrent(t *testing.T) {
	p := read(t, worked(t).Values, line(t))
	want := snapshot(p)
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			for range 20 {
				if snapshot(p) != want {
					t.Error("another answer")
				}
				if _, ok := p.Find("mixer.speed"); !ok {
					t.Error("not found")
				}
			}
		})
	}
	wait.Wait()
}

// The descriptions that no Permit has are empty and can be asked.
func TestEmptyDescriptions(t *testing.T) {
	b, m := permit.Block{}, permit.Member{}
	if b.Name() != "" || b.Number() != 0 || b.Optimized() || b.Marker() != [5]uint32{} || m.Name() != "" || m.Kind() != "" || m.Type() != "" || m.Length() != 0 || m.Dimensions() != nil {
		t.Error("something in nothing")
	}
	for range b.Members() {
		t.Error("a member of no data block")
	}
	for range m.Members() {
		t.Error("a member of no member")
	}
}

const sections = `<Interface><Sections xmlns="http://www.siemens.com/automation/Openness/SW/Interface/v5"><Section Name="%s">%s</Section></Sections></Interface>`

func typeFile(name, members string) project.Input {
	return project.Input{Name: name + ".xml", Data: fmt.Appendf(nil, `<Document><Engineering version="V18" /><SW.Types.PlcStruct ID="0"><AttributeList>`+sections+`<Name>%s</Name></AttributeList></SW.Types.PlcStruct></Document>`, "None", members, name)}
}

const emptyMarker = `<Member Name="BindingMarker" Datatype="Array[0..4] of DWord"><Subelement Path="0"><StartValue></StartValue></Subelement><Subelement Path="1"><StartValue></StartValue></Subelement><Subelement Path="2"><StartValue></StartValue></Subelement><Subelement Path="3"><StartValue></StartValue></Subelement><Subelement Path="4"><StartValue></StartValue></Subelement></Member>`

func blockFile(name, members string) project.Input {
	return project.Input{Name: name + ".xml", Data: fmt.Appendf(nil, `<Document><Engineering version="V18" /><SW.Blocks.GlobalDB ID="0"><AttributeList>`+sections+`<MemoryLayout>Optimized</MemoryLayout><Name>%s</Name><Number>7</Number><ProgrammingLanguage>DB</ProgrammingLanguage></AttributeList></SW.Blocks.GlobalDB></Document>`, "Static", members+emptyMarker, name)}
}

// Exports that say very much with few words take no more time or memory than others. What
// went into all of it would not end, and the time limit of the tests would say so.
func TestHostile(t *testing.T) {
	member := func(name, typ string) string {
		return `<Member Name="` + name + `" Datatype="` + typ + `" />`
	}
	// Thirty types, each with ten of the next one: 10^30 values.
	files := []project.Input{typeFile("T30", member("v", "Int"))}
	for i := range 30 {
		ms := ""
		for k := range 10 {
			ms += member(fmt.Sprintf("m%d", k), fmt.Sprintf("&quot;T%d&quot;", i+1))
		}
		files = append(files, typeFile(fmt.Sprintf("T%d", i), ms))
	}
	files = append(files, blockFile("Wide", member("a", "&quot;T0&quot;")))
	deepest := "Wide.a" + strings.Repeat(".m9", 30) + ".v"
	p := read(t, []string{deepest}, renew(t, files, "Wide"))
	if v, ok := p.Find(deepest); !ok || len(v.Way()) != 32 {
		t.Errorf("%v", v)
	}
	// Each member once is a short walk.
	seen := map[permit.Member]bool{}
	var walk func(ms func(func(permit.Member) bool))
	walk = func(ms func(func(permit.Member) bool)) {
		for m := range ms {
			if !seen[m] {
				seen[m] = true
				walk(m.Members())
			}
		}
	}
	walk(p.Blocks()[0].Members())
	if len(seen) != 1+300+1+1 {
		t.Errorf("%d members", len(seen))
	}

	// The largest arrays there can be, before the marker.
	huge := renew(t, []project.Input{blockFile("Long", member("a", "Array[0..134217727] of Int")+member("b", "Array[0..134217727] of &quot;T&quot;")), typeFile("T", member("c", "Array[0..134217727] of Int"))}, "Long")
	read(t, []string{"Long.a[134217727]", "Long.b[134217727].c[134217727]"}, huge)
	refuses(t, []string{"Long.a[134217728]"}, huge, "134217728 is not in 0..134217727")
	refuses(t, []string{"Long.a[2147483648]", "Long.a[-2147483649]", "Long.a[99999999999999999999]"}, huge, "not the name of a value")

	// Names that are long, or have very many parts.
	refuses(t, []string{strings.Repeat("a", 1<<20), strings.Repeat("a.", 1<<20), "Long.a" + strings.Repeat("[0]", 1<<20), "Long.a[" + strings.Repeat("0,", 1<<20) + "0]", strings.Repeat(`"`, 1<<20), strings.Repeat("[", 1<<20)}, huge)
	p = read(t, []string{"Long.a[0]"}, huge)
	for _, name := range []string{strings.Repeat("a.", 1<<20), "Long.a" + strings.Repeat("[0]", 1<<20)} {
		if _, ok := p.Find(name); ok {
			t.Error("found")
		}
	}
	if _, err := permit.Read("", []string{strings.Repeat("a", 1<<20)}, huge...); len(err.Error()) > 1000 {
		t.Errorf("an error of %d bytes", len(err.Error()))
	}
	if _, err := permit.Read(strings.Repeat("a", 1<<20), []string{"Long.a[0]"}, huge...); len(err.Error()) > 1000 || !errors.Is(err, permit.ErrFingerprint) {
		t.Errorf("an error of %d bytes", len(err.Error()))
	}

	// What package project refuses: types that contain themselves, and too many levels.
	deep := "Int"
	nested := []project.Input{}
	for i := range project.MaxDepth + 2 {
		name := fmt.Sprintf("D%d", i)
		nested = append(nested, typeFile(name, member("m", deep)))
		deep = "&quot;" + name + "&quot;"
	}
	structs := strings.Repeat(`<Member Name="s" Datatype="Struct">`, project.MaxDepth+1) + strings.Repeat("</Member>", project.MaxDepth+1)
	for name, test := range map[string]struct {
		in   []project.Input
		want error
	}{
		"a type of itself":    {[]project.Input{typeFile("T", member("m", "&quot;T&quot;")), blockFile("B", member("a", "&quot;T&quot;"))}, project.ErrSyntax},
		"two of each other":   {[]project.Input{typeFile("T", member("m", "&quot;U&quot;")), typeFile("U", member("m", "Array[0..1] of &quot;T&quot;")), blockFile("B", member("a", "Int"))}, project.ErrSyntax},
		"types too deep":      {append(nested, blockFile("B", member("a", deep))), project.ErrLimit},
		"structures too deep": {[]project.Input{blockFile("B", structs)}, project.ErrLimit},
		"a larger array":      {[]project.Input{blockFile("B", member("a", "Array[0..134217728] of Bool"))}, project.ErrLimit},
		"a long name":         {[]project.Input{blockFile("B", member(strings.Repeat("a", project.MaxName+1), "Bool"))}, project.ErrLimit},
		"no UTF-8":            {[]project.Input{blockFile("B", member("a\xff", "Bool"))}, project.ErrSyntax},
		"two of one name":     {[]project.Input{blockFile("B", member("a", "Bool")+member("A", "Bool"))}, project.ErrSyntax},
		"two data blocks":     {[]project.Input{blockFile("B", member("a", "Bool")), {Name: "b.xml", Data: blockFile("B", member("b", "Bool")).Data}}, project.ErrConflict},
	} {
		if p, err := permit.Read("", []string{"B.a"}, test.in...); p != nil || !errors.Is(err, test.want) {
			t.Errorf("%s: %v, %v", name, p, err)
		}
	}
	// Two data blocks with one number: nothing says which one the CPU has.
	refuses(t, []string{"B.a"}, []project.Input{blockFile("B", member("a", "Bool")), blockFile("C", member("a", "Bool"))}, "not understood")
	// An empty structure has nothing to write, and breaks nothing.
	empty := renew(t, []project.Input{blockFile("B", `<Member Name="s" Datatype="Struct"></Member>`+member("a", "Bool"))}, "B")
	read(t, []string{"B.a"}, empty)
}

// Whatever a name is: it is refused, or it is one value of the sample that nothing
// restricts, under its one normal form.
func FuzzName(f *testing.F) {
	for _, name := range append(worked(f).Values, "Mixer.Torque", "mixer.SPEED", `"Mixer"."Grid"[1][-1]`, "Mixer.Grid[ 1 , -1 ]", "Mixer.Grid[+1,01]", "Mixer.Status.Running", "Tank.LayoutMarker[0]", "Mixer.BindingMarker[4]",
		"Mixer.Valve[1].Steps[0].Checked", "Mixer.Name", `Mixer."`, "Mixer.Valve[1", "", "[", "Mixer.Grid[1,2,3]") {
		f.Add(name)
	}
	in := line(f)
	restricted := []string{"Status", "Checked", "Marker", "Name", "Label", "Changed", "Drive"}
	f.Fuzz(func(t *testing.T, name string) {
		p, err := permit.Read("", []string{name}, in...)
		if p != nil || err == nil {
			t.Fatalf("%q: without a fingerprint", name)
		}
		if errors.Is(err, permit.ErrNotWritable) {
			if shown.MatchString(err.Error()) {
				t.Fatalf("%q: a fingerprint for what is refused", name)
			}
			return
		}
		p = read(t, []string{name}, in)
		v, ok := p.Find(name)
		if !ok || len(p.Values()) != 1 || len(p.Blocks()) != 1 || p.Values()[0].Name() != v.Name() {
			t.Fatalf("%q: %v", name, p.Values())
		}
		if w, ok := p.Find(v.Name()); !ok || w.Name() != v.Name() {
			t.Fatalf("%q: its normal form %q is not found", name, v.Name())
		}
		for _, s := range v.Way() {
			if slices.ContainsFunc(restricted, func(r string) bool { return strings.Contains(s.Member, r) }) {
				t.Fatalf("%q can be written", name)
			}
		}
	})
}

// Whatever a file is: nothing panics, and there is a marker only for a data block that
// says DB, has a number and a member for it.
func FuzzExport(f *testing.F) {
	for _, in := range line(f) {
		f.Add(in.Data)
	}
	f.Add(blockFile("Mixer", `<Member Name="Speed" Datatype="Int" />`).Data)
	f.Add([]byte(`DATA_BLOCK Mixer { ProgrammingLanguage := 'DB' } STRUCT Speed : Int; BindingMarker : Array[0..4] of DWord; END_STRUCT; END_DATA_BLOCK`))
	types := slices.DeleteFunc(line(f), func(in project.Input) bool { return !strings.HasPrefix(in.Name, "UT_") })
	f.Fuzz(func(t *testing.T, data []byte) {
		in := append(slices.Clone(types), project.Input{Name: "fuzz.xml", Data: data})
		for _, name := range []string{"Mixer", "Tank"} {
			words, err := permit.Marker(name, in...)
			if (words == [5]uint32{}) != (err != nil) {
				t.Fatalf("%x, %v", words, err)
			}
			if err != nil {
				if p, err := permit.Read("", []string{name + ".Speed", name + ".Level"}, in...); p != nil || err == nil || errors.Is(err, permit.ErrFingerprint) {
					t.Fatalf("no marker, and %v, %v", p, err)
				}
				continue
			}
			for _, has := range []string{"ProgrammingLanguage", "BindingMarker", "Number", "MemoryLayout"} {
				if !bytes.Contains(data, []byte(has)) {
					t.Fatalf("a marker without %s", has)
				}
			}
		}
	})
}
