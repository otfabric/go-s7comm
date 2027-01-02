// SPDX-License-Identifier: MIT

package typed_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// What a program with generated code needs is this package, package plus and what that needs,
// and nothing of the root module: no classic S7comm, and no package that reads projects.
func TestDependencies(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	must(err)
	var got []string
	for p := range strings.FieldsSeq(string(out)) {
		if strings.HasPrefix(p, "github.com/otfabric/go-s7comm") {
			got = append(got, strings.TrimPrefix(p, "github.com/otfabric/go-s7comm"))
		}
	}
	if slices.Sort(got); !slices.Equal(got, []string{"/plus", "/plus/internal/decl", "/plus/internal/wire", "/plus/typed"}) {
		t.Errorf("the packages %q", got)
	}
}

// This package talks to a CPU in three places, each with one call of a method of plus.Session,
// so what that checks is always checked. No exported name speaks of a write or a login.
func TestPlacesThatTalk(t *testing.T) {
	unwanted := regexp.MustCompile(`(?i)passw|login|logon|credential|secret|writ|permit|allow|force|safety`)
	names, err := filepath.Glob("*.go")
	must(err)
	var calls []string
	exported := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		must(err)
		for _, d := range f.Decls {
			fn, _ := d.(*ast.FuncDecl)
			sessions := map[string]bool{}
			if fn != nil {
				for _, p := range fn.Type.Params.List {
					if star, ok := p.Type.(*ast.StarExpr); ok {
						if s, ok := star.X.(*ast.SelectorExpr); ok && s.Sel.Name == "Session" {
							sessions[p.Names[0].Name] = true
						}
					}
				}
			}
			ast.Inspect(d, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.Ident:
					if n.IsExported() {
						exported++
						if unwanted.MatchString(n.Name) {
							t.Errorf("the name %s", n.Name)
						}
					}
				case *ast.SelectorExpr:
					if x, ok := n.X.(*ast.Ident); ok && sessions[x.Name] {
						calls = append(calls, fn.Name.Name+" calls "+n.Sel.Name)
					}
				}
				return true
			})
		}
	}
	slices.Sort(calls)
	if want := []string{"Poll calls Poll", "Poll calls Poll", "Read calls Read", "Subscribe calls Subscribe"}; !slices.Equal(calls, want) || exported < 100 {
		t.Errorf("%q, %d exported names", calls, exported)
	}
}
