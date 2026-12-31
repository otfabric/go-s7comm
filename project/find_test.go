// SPDX-License-Identifier: MIT

package project_test

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

// Every value of a layout is found by the path that Variables gives it, at the same place,
// in any case. The places themselves are compared with the ground truth in
// TestGroundTruthLayout.
func TestNames(t *testing.T) {
	values := 0
	check := func(p *project.Project, m *project.Manifest) {
		t.Helper()
		var layouts []*project.Layout
		for l, err := range p.Layouts(m) {
			if err != nil {
				t.Fatal(err)
			}
			layouts = append(layouts, l)
		}
		names := project.NamesOf(layouts...)
		for _, l := range layouts {
			for v := range l.Variables() {
				between := "."
				if strings.HasPrefix(v.Path, "[") {
					between = ""
				}
				for _, name := range []string{`"` + l.Block + `"` + between + v.Path, strings.ToUpper(`"`+l.Block+`"`) + between + strings.ToUpper(v.Path)} {
					in, got, err := names.Find(name)
					if err != nil || in != l || got.Offset != v.Offset || got.Size != v.Size || got.Member != v.Member || got.Type.Name != v.Type.Name || !strings.EqualFold(got.Path, v.Path) {
						t.Errorf("%s: %+v at %s, %v; want %+v", name, got, got.Offset, err, v)
					}
				}
				values++
			}
		}
	}
	for _, want := range truth(t) {
		p := read(t, input(t, truthDir, truthTypes(want.Source)), input(t, truthDir, want.Source))
		check(p, &project.Manifest{Family: truthFamily(want.Source)})
	}
	check(read(t, text(`TYPE "T" STRUCT
  a : Array[-1..1,0..2] of Bool; "x y" : Array[1..2] of Struct b : Byte; w : Array[0..1] of Word; END_STRUCT;
END_STRUCT; END_TYPE
DATA_BLOCK "D 1"`+std+`Array[3..5] of "T" BEGIN END_DATA_BLOCK
DATA_BLOCK "D 2"`+std+`"T" BEGIN END_DATA_BLOCK
DATA_BLOCK "D 3"`+std+`STRUCT t : Array[0..0,0..1] of "T"; "d.e" : IEC_COUNTER; END_STRUCT; BEGIN END_DATA_BLOCK`)), nil)
	if values != 1243 {
		t.Errorf("%d values compared", values)
	}
}

func TestNamesErrors(t *testing.T) {
	p := read(t, text(`DATA_BLOCK "D"`+std+`STRUCT a : Int; s : Struct b : Int; END_STRUCT; l : Array[1..2] of Int; m : Array[1..2,1..2] of Struct c : Int; END_STRUCT; END_STRUCT; BEGIN END_DATA_BLOCK
DATA_BLOCK "O" { S7_Optimized_Access := 'TRUE' } STRUCT a : Int; END_STRUCT; BEGIN END_DATA_BLOCK`))
	names := project.NamesOf(layout(t, p, "D", nil), layout(t, p, "O", nil))
	for _, name := range []string{
		"", " ", ".", "D.", ".a", "D..a", "D.a.", "[1]", "[1].a", "D.x", "X.a", "O.a", "D.a.b", "D.a[1]", "D.s", "D.s.c", "D.s[1].b",
		"D", "D[1]", "D.l", "D.l[0]", "D.l[3]", "D.l[1,1]", "D.l[]", "D.l[x]", "D.l[1", "D.l[99999999999]", "D.m[1].c", "D.m[1,2]", "D.m[2,3].c", "D.m.c",
		`"D.a`, `"D.a"`, "D.a D.a", "D.a := 1", strings.Repeat("D", project.MaxText+1), "D" + strings.Repeat(".a", 200), strings.Repeat("[1]", 200),
	} {
		if _, v, err := names.Find(name); !errors.Is(err, project.ErrName) || v.Type.Name != "" {
			t.Errorf("%.80q: %+v, %v", name, v, err)
		} else if len(err.Error()) > 300 {
			t.Errorf("an error of %d bytes", len(err.Error()))
		}
	}
	for name, at := range map[string]string{"D.a": "0.0", "d.S.b": "2.0", "D.l[2]": "6.0", "D.m[2,1].c": "12.0", " D . a ": "0.0"} {
		if _, v, err := names.Find(name); err != nil || v.Offset.String() != at {
			t.Errorf("%s: %s, %v", name, v.Offset, err)
		}
	}
}

func TestNamesAreForMany(t *testing.T) {
	names := project.NamesOf(layout(t, read(t, text(motor)), "Motor", nil))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				if _, _, err := names.Find("Motor.Speed"); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}
