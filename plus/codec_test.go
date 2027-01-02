// SPDX-License-Identifier: MIT

package plus

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const wirePath = "github.com/otfabric/go-s7comm/plus/internal/wire"

// TestNothingUsesTheWriteCodec holds that no function but those of the tests uses what is
// declared in write.go and checksum.go of package wire: the request that writes a value, the
// decoder for its reply and the checksum for its address. ADR 0006, which would allow a
// write, is not accepted. It looks at every Go file under this directory, those of the
// examples, the commands and the nested modules included.
func TestNothingUsesTheWriteCodec(t *testing.T) {
	codec := []string{filepath.Join("internal", "wire", "write.go"), filepath.Join("internal", "wire", "checksum.go")}
	declared := map[string]bool{}
	for _, name := range codec {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		must(err)
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				declared[d.Name.Name] = true // a method by its name, too
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						declared[s.Name.Name] = true
					case *ast.ValueSpec:
						for _, n := range s.Names {
							declared[n.Name] = true
						}
					}
				}
			}
		}
	}
	for _, name := range []string{"NewWrite", "WriteValue", "DecodeWriteReply", "Write", "WriteReply", "MemberChecksum", "PathChecksum", "refusals"} {
		if !declared[name] {
			t.Errorf("%s is not in %q: the list is of no use", name, slices.Sorted(maps.Keys(declared)))
		}
	}

	others := map[string]bool{} // what the other files of package wire declare
	files, err := filepath.Glob(filepath.Join("internal", "wire", "*.go"))
	must(err)
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") || slices.Contains(codec, path) {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		must(err)
		for _, d := range file.Decls {
			if d, ok := d.(*ast.GenDecl); ok && d.Tok == token.VAR {
				for _, s := range d.Specs {
					for _, n := range s.(*ast.ValueSpec).Names {
						// An error cannot hold a function of the codec.
						others[n.Name] = !strings.HasPrefix(n.Name, "Err")
					}
				}
			}
		}
	}
	for _, path := range codec {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		must(err)
		for _, out := range handedOut(file, others) {
			t.Errorf("%s: %s", path, out)
		}
	}

	seen := 0
	must(filepath.WalkDir(".", func(path string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || slices.Contains(codec, path) {
			return err
		}
		seen++
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, use := range codecUses(file, filepath.Dir(path) == filepath.Join("internal", "wire"), declared) {
			t.Errorf("%s uses %s", path, use)
		}
		return nil
	}))
	if seen < 20 {
		t.Errorf("%d files were looked at", seen)
	}
}

// codecUses is what file uses of the names. In package wire that is the name itself, and
// elsewhere the name behind that of the package.
func codecUses(file *ast.File, inWire bool, names map[string]bool) (all []string) {
	local := map[string]bool{} // one file may import it twice
	for _, i := range file.Imports {
		if path, err := strconv.Unquote(i.Path.Value); err != nil || path != wirePath {
			continue
		}
		name := "wire"
		if i.Name != nil {
			name = i.Name.Name
		}
		if name == "." {
			return []string{"everything of package wire"}
		}
		local[name] = true
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok && !inWire && local[pkg.Name] && names[n.Sel.Name] {
				all = append(all, n.Sel.Name)
			}
		case *ast.Ident:
			if inWire && names[n.Name] {
				all = append(all, n.Name)
			}
		}
		return true
	})
	return all
}

// handedOut is how a file of the codec could give it to others without their naming it: by
// code that runs when the program starts, or through a variable of another file.
func handedOut(file *ast.File, others map[string]bool) (all []string) {
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.Name == "init" {
				all = append(all, "a function init")
			}
		case *ast.GenDecl:
			ast.Inspect(d, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if f, ok := c.Fun.(*ast.Ident); ok {
						all = append(all, "a declaration calls "+f.Name)
					}
				}
				return true
			})
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && others[id.Name] {
			all = append(all, "the variable "+id.Name+" of another file")
		}
		return true
	})
	return all
}

func TestHandedOut(t *testing.T) {
	for in, want := range map[string]string{
		`func init() { f() }`:                   "a function init",
		`var _ = register(WriteValue)`:          "a declaration calls register",
		`func f() { hook = WriteValue }`:        "the variable hook of another file",
		`func f() { *(&hook) = WriteValue }`:    "the variable hook of another file",
		`var x = errors.New("x"); func f() { }`: "",
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "", "package p; "+in, 0)
		must(err)
		if got := strings.Join(handedOut(file, map[string]bool{"hook": true}), ", "); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

// The check above is no use when it finds nothing.
func TestCodecUses(t *testing.T) {
	names := map[string]bool{"WriteValue": true, "Write": true}
	for name, tt := range map[string]struct {
		in     string
		inWire bool
		want   []string
	}{
		"a call":                {`import "` + wirePath + `"; func f() { wire.WriteValue(1, 2, 3, wire.Write{}) }`, false, []string{"WriteValue", "Write"}},
		"handed on":             {`import "` + wirePath + `"; var f = wire.WriteValue`, false, []string{"WriteValue"}},
		"by another name":       {`import w "` + wirePath + `"; var f = w.WriteValue`, false, []string{"WriteValue"}},
		"by two names":          {`import (w "` + wirePath + `"; "` + wirePath + `"); var f, g = w.WriteValue, wire.ReadValues`, false, []string{"WriteValue"}},
		"without a name":        {`import . "` + wirePath + `"; var f = WriteValue`, false, []string{"everything of package wire"}},
		"in package wire":       {`var f = WriteValue`, true, []string{"WriteValue"}},
		"a method there":        {`func f(w any) { w.WriteValue() }`, true, []string{"WriteValue"}},
		"the same name of else": {`import "io"; func f(w io.Writer) { w.Write(nil); io.WriteValue() }`, false, nil},
		"another of wire":       {`import "` + wirePath + `"; var f = wire.ReadValues`, false, nil},
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "", "package p; "+tt.in, 0)
		must(err)
		if got := codecUses(file, tt.inWire, names); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}
