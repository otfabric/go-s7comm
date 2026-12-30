// SPDX-License-Identifier: MIT

package project_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

const (
	truthDir   = "../testdata/project/s7-ground-truth"
	exportsDir = "../testdata/project/exports"
)

func input(t testing.TB, dir, name string) project.Input {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return project.Input{Name: name, Data: b}
}

func read(t testing.TB, inputs ...project.Input) *project.Project {
	t.Helper()
	p, err := project.Read(inputs...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type truthLeaf struct {
	Path, Datatype, Literal string
	From                    string `json:"start_value_from"`
	Byte                    int    `json:"byte_offset"`
	Bit                     int    `json:"bit"`
	Size                    int    `json:"size"`
}

type truthBlock struct {
	Name, Kind, Source string
	Optimized          bool
	Size               int
	TypeName           string `json:"type_name"`
	Leaves             []truthLeaf
}

// truth returns the blocks that s7-ground-truth describes. Its values come from
// the file that also made the sources, not from this package.
func truth(t testing.TB) []truthBlock {
	t.Helper()
	var g struct{ Blocks []truthBlock }
	if err := json.Unmarshal(input(t, truthDir, "expected_values.json").Data, &g); err != nil {
		t.Fatal(err)
	}
	return g.Blocks
}

// truthTypes are the types that go with a source: those for the S7-300 have their
// own file.
func truthTypes(source string) string {
	if strings.HasPrefix(source, "sources/s7-300/") {
		return "sources/s7-300/00_udts.udt"
	}
	return "sources/00_udts.udt"
}

// Every variable of every global data block of the ground truth, in order, with
// its type, its start value as text and where that comes from.
func TestGroundTruth(t *testing.T) {
	from := map[project.StartFrom]string{
		project.StartFromBlock: "DB", project.StartFromDeclaration: "DB",
		project.StartFromType: "UDT default", project.StartFromNone: "type default",
	}
	short := strings.NewReplacer("LTIME_OF_DAY", "LTOD", "TIME_OF_DAY", "TOD", "DATE_AND_TIME", "DT")
	blocks, variables := 0, 0
	for _, want := range truth(t) {
		if want.Kind != "global DB" && want.Kind != "UDT DB" {
			continue
		}
		p := read(t, input(t, truthDir, truthTypes(want.Source)), input(t, truthDir, want.Source))
		b := p.Block(want.Name)
		if b == nil {
			t.Errorf("%s: no block %s", want.Source, want.Name)
			continue
		}
		blocks++
		optimized := b.Access == project.AccessOptimized
		if optimized != want.Optimized {
			t.Errorf("%s: access %s, optimized is %t", want.Name, b.Access, want.Optimized)
		}
		got := slices.Collect(p.Variables(b))
		if len(got) != len(want.Leaves) {
			t.Errorf("%s: %d variables, want %d", want.Name, len(got), len(want.Leaves))
			continue
		}
		for i, w := range want.Leaves {
			v := got[i]
			variables++
			if v.Path != strings.TrimPrefix(w.Path, want.Name+".") {
				t.Errorf("%s: variable %d is %s", w.Path, i, v.Path)
			}
			datatype, _, _ := strings.Cut(w.Datatype, "[")
			if short.Replace(strings.ToUpper(v.Type.Name)) != short.Replace(datatype) {
				t.Errorf("%s: type %s, want %s", w.Path, v.Type.Name, w.Datatype)
			}
			if from[v.From] != w.From {
				t.Errorf("%s: start value from %s, want %s", w.Path, v.From, w.From)
			}
			if v.From != project.StartFromNone && v.Start != w.Literal {
				t.Errorf("%s: start value %s, want %s", w.Path, v.Start, w.Literal)
			}
		}
	}
	if blocks != 50 || variables < 1000 {
		t.Errorf("%d blocks with %d variables compared", blocks, variables)
	}
}

// What the ground truth has and the sources do not say: the members of a function
// block and of a system type.
func TestGroundTruthInstances(t *testing.T) {
	for _, want := range truth(t) {
		if want.Kind == "global DB" || want.Kind == "UDT DB" {
			continue
		}
		p := read(t, input(t, truthDir, truthTypes(want.Source)), input(t, truthDir, want.Source))
		b := p.Block(want.Name)
		if b == nil || b.Of == nil || b.Of.Name != want.TypeName {
			t.Errorf("%s: %+v", want.Name, b)
			continue
		}
		got := slices.Collect(p.Variables(b))
		if len(got) != 1 || got[0].Type.Kind != b.Of.Kind || got[0].Path != "" {
			t.Errorf("%s: %+v", want.Name, got)
		}
		reason, kind := project.ReasonMissingType, project.KindMissing
		if want.Kind == "system type DB" {
			reason, kind = project.ReasonSystemType, project.KindSystem
		}
		if b.Of.Kind != kind || !slices.ContainsFunc(p.Issues, func(i project.Issue) bool {
			return i.In == want.Name && i.Reason == reason && i.Text == want.TypeName
		}) {
			t.Errorf("%s: kind %s, issues %v", want.Name, b.Of.Kind, p.Issues)
		}
	}
}

// Every source of the ground truth is read, alone and with those of its folder.
func TestAllSources(t *testing.T) {
	folders := map[string][]project.Input{}
	files := 0
	err := fs.WalkDir(os.DirFS(truthDir), "sources", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !slices.Contains([]string{".db", ".udt", ".scl"}, path.Ext(name)) {
			return err
		}
		in := input(t, truthDir, name)
		files++
		if p := read(t, in); len(p.Blocks)+len(p.Types)+len(p.Issues) == 0 {
			t.Errorf("%s: nothing read", name)
		}
		folders[path.Dir(name)] = append(folders[path.Dir(name)], in)
		return nil
	})
	if err != nil || files < 25 || len(folders) != 4 {
		t.Fatalf("%d files in %d folders, error %v", files, len(folders), err)
	}
	for _, folder := range folders {
		p := read(t, folder...)
		slices.Reverse(folder)
		if q := read(t, folder...); len(q.Blocks) != len(p.Blocks) || len(q.Types) != len(p.Types) || len(q.Issues) != len(p.Issues) {
			t.Errorf("%s: another order of the sources gives another project", folder[0].Name)
		}
	}
}

// Exports of real projects, written by TIA Portal and not made for a test.
func TestRealExports(t *testing.T) {
	p := read(t, input(t, exportsDir, "siemens-open-library-wincc-oa/dbAirSystem.db"))
	b := p.Block("DBAIRSYSTEM") // upper and lower case are the same
	if b == nil || b.Name != "dbAirSystem" || b.Access != project.AccessOptimized || !slices.Equal(b.Keywords, []string{"NON_RETAIN"}) || b.Version != "0.1" {
		t.Fatalf("%+v", b)
	}
	if len(p.Issues) != 0 || len(p.Types) != 2 {
		t.Errorf("%d types, issues %v", len(p.Types), p.Issues)
	}
	vs := slices.Collect(p.Variables(b))
	if len(vs) != 28 || vs[6].Path != "VFD_RecirculationFan.iMode" || vs[7].Member.Comment != "Error code" {
		t.Errorf("%d variables: %+v", len(vs), vs)
	}
	if v, ok := vs[7].Member.Attribute("externalwritable"); !ok || v != "False" {
		t.Errorf("ExternalWritable = %q, %t", v, ok)
	}
	if v, ok := vs[6].Member.Attribute("ExternalWritable"); ok {
		t.Errorf("an attribute that is not there: %q", v)
	}

	// Types that are not in the file, elements of arrays of them, assignments to
	// their members: each is listed, none is guessed.
	p = read(t, input(t, exportsDir, "s7-knx/KNX.db"))
	if len(p.Blocks) != 1 || len(p.Issues) == 0 {
		t.Fatalf("%d blocks, %d issues", len(p.Blocks), len(p.Issues))
	}
	for _, i := range p.Issues {
		if i.In != "KNX" || i.Member == "" || i.Pos.Line < 2 || (i.Reason != project.ReasonMissingType && i.Reason != project.ReasonStart) {
			t.Errorf("%s", i)
		}
	}

	p = read(t, input(t, exportsDir, "PACFramework/AIH.db"))
	if len(p.Blocks) != 1 || len(p.Blocks[0].Members) != 4 || len(p.Issues) != 4 {
		t.Errorf("%+v", p)
	}
}
