// SPDX-License-Identifier: MIT

// Package gentest has what the tests of generated code need: the compiler, and a comparison
// with package gen of the root module. The code that is kept is in the directories below.
package gentest

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"sync"

	classic "github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/plus/gen"
	"github.com/otfabric/go-s7comm/project"
)

// TypeCheck returns an error for code that the compiler would not take.
func TypeCheck(source []byte) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "a.go", source, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	_, err = (&types.Config{Importer: imports()}).Check("a", fset, []*ast.File{file}, nil)
	return err
}

// imports loads each package once, from its source, and without cgo: that needs a C
// compiler for the architecture of the test, which a 32-bit run on a 64-bit machine
// does not have.
var imports = sync.OnceValue(func() types.Importer {
	build.Default.CgoEnabled = false
	return importer.ForCompiler(token.NewFileSet(), "source", nil)
})

// Names are those of the types, their fields and the variables in the code that two
// generators write for one project.
type Names struct {
	Both          int      // as many as both have, with the same Go type
	Differ        []string // those with another Go type
	Plus, Classic []string // those that only one has
}

// SameNames compares the code of plus/gen with that of package gen of the root module. Each has
// something that the other leaves out. A name that both have has to have the same Go type.
func SameNames(p *project.Project, rename map[string]string) (*Names, error) {
	blocks := map[string]map[string]int{}
	for i, b := range p.Blocks {
		blocks[b.Name] = map[string]int{"number": cmp.Or(b.Number, i+1)}
	}
	data, _ := json.Marshal(map[string]any{"format": project.ManifestFormat, "source": "a test", "family": "S7-1500", "blocks": blocks}) // texts and numbers
	m, err := project.ReadManifest(project.Input{Name: "numbers.json", Data: data})
	if err != nil {
		return nil, err // no manifest can have these names
	}
	one, err1 := gen.Generate(p, gen.Options{Rename: rename})
	two, err2 := classic.Generate(p, m, classic.Options{Rename: rename})
	if err := errors.Join(err1, err2); err != nil {
		return nil, err
	}
	return compare(declared(one.Source), declared(two.Source)), nil
}

func compare(ours, theirs map[string]string) *Names {
	n := &Names{}
	for name, typ := range ours {
		if other, ok := theirs[name]; !ok {
			n.Plus = append(n.Plus, name)
		} else if typ != other {
			n.Differ = append(n.Differ, fmt.Sprintf("%s is %s, and %s in the root module", name, typ, other))
		} else {
			n.Both++
		}
	}
	for name := range theirs {
		if _, ok := ours[name]; !ok {
			n.Classic = append(n.Classic, name)
		}
	}
	slices.Sort(n.Differ)
	slices.Sort(n.Plus)
	slices.Sort(n.Classic)
	return n
}

// declared has what code says: each type with its fields, and each variable, with the Go types.
func declared(source []byte) map[string]string {
	all := map[string]string{}
	f, err := parser.ParseFile(token.NewFileSet(), "a.go", source, parser.SkipObjectResolution)
	if err != nil {
		panic(err) // a generator has looked
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.TypeSpec:
			all["type "+n.Name.Name] = ""
			for _, f := range n.Type.(*ast.StructType).Fields.List {
				if f.Names[0].Name != "_" { // a member that is left out
					all["type "+n.Name.Name+"."+f.Names[0].Name] = types.ExprString(f.Type)
				}
			}
		case *ast.ValueSpec:
			all["var "+n.Names[0].Name] = types.ExprString(n.Values[0].(*ast.CallExpr).Fun.(*ast.IndexExpr).Index)
		}
		return true
	})
	return all
}
