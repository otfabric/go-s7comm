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
	local := ""
	for _, i := range file.Imports {
		if path, err := strconv.Unquote(i.Path.Value); err != nil || path != wirePath {
			continue
		}
		if local = "wire"; i.Name != nil {
			local = i.Name.Name
		}
		if local == "." {
			return []string{"everything of package wire"}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok && !inWire && local != "" && pkg.Name == local && names[n.Sel.Name] {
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
