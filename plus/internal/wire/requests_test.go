// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every request that this package can build, by the function that does it. Module plus
// reads only: a new line here needs an ADR when it is not a request that reads.
//
// WriteValue is one, and ADR 0006 for it is not accepted. Nothing sends it:
// TestNothingUsesTheWriteCodec in module plus holds that no function but those of the tests
// calls it. SetupSession is the only other use of SetMultiVariables: it completes the
// session, and has the session itself and attribute 306 as its address.
// CreateObject and DeleteObject make and delete that session, and nothing else.
var requests = map[string]string{
	"InitSSL":         "FuncInitSSL",
	"CreateSession":   "FuncCreateObject",
	"SetupSession":    "FuncSetMultiVariables",
	"WriteValue":      "FuncSetMultiVariables",
	"DeleteSession":   "FuncDeleteObject",
	"Explore":         "FuncExplore",
	"ReadValues":      "FuncGetMultiVariables",
	"ReadAccessLevel": "FuncGetVarSubStreamed",
}

// codes are the numbers of the functions. The last two are of replies.
var codes = map[string]string{
	"FuncExplore": "0x04BB", "FuncCreateObject": "0x04CA", "FuncDeleteObject": "0x04D4", "FuncSetMultiVariables": "0x0542",
	"FuncGetMultiVariables": "0x054C", "FuncGetVarSubStreamed": "0x0586", "FuncInitSSL": "0x05B3",
	"funcError": "0x04B1", "funcError2": "0x05A9",
}

// TestRequestsThatCanBeSent holds these lists against the source. Only appendHeader makes
// the header of a request. It is called by the functions in the list and from nowhere else,
// a variable outside of functions included, once in each and with its function code by name.
// No other function gives octets away, and none changes an octet of a request afterwards.
func TestRequestsThatCanBeSent(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	got, numbers := map[string]string{}, map[string]string{}
	var octets, headers, imports []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range file.Imports {
			if i.Name != nil {
				t.Errorf("%s has another name for %s", name, i.Path.Value)
			}
			imports = append(imports, i.Path.Value)
		}
		for _, d := range file.Decls {
			where := "outside of functions"
			f, isFunc := d.(*ast.FuncDecl)
			if isFunc {
				where = f.Name.Name
				if r := f.Type.Results; r != nil && len(r.List) == 1 {
					if a, ok := r.List[0].Type.(*ast.ArrayType); ok {
						if e, ok := a.Elt.(*ast.Ident); ok && e.Name == "byte" {
							octets = append(octets, where)
						}
					}
				}
			}
			calls := 0
			ast.Inspect(d, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.FuncLit:
					if !isFunc {
						t.Errorf("%s: a function in a variable", name)
					}
				case *ast.ValueSpec:
					if typ, ok := n.Type.(*ast.Ident); ok && typ.Name == "Function" && !isFunc {
						for i, v := range n.Values {
							numbers[n.Names[i].Name] = v.(*ast.BasicLit).Value
						}
					}
				case *ast.CallExpr:
					called, ok := n.Fun.(*ast.Ident)
					if !ok || called.Name != "appendHeader" {
						break
					}
					calls++
					code, ok := n.Args[1].(*ast.Ident)
					if _, twice := got[where]; !ok || twice {
						t.Errorf("%s has a second request, or one with a function that is not from the list", where)
						break
					}
					got[where] = code.Name
				case *ast.AssignStmt:
					for _, to := range n.Lhs {
						if _, ok := to.(*ast.IndexExpr); ok && requests[where] != "" {
							t.Errorf("%s changes an octet of the request", where)
						}
					}
				case *ast.Ident:
					if n.Name == "appendHeader" && where != "appendHeader" {
						calls-- // a use that is no call leaves less than 0
					}
					if n.Name == "opRequest" {
						headers = append(headers, where)
					}
				}
				return true
			})
			if calls != 0 {
				t.Errorf("%s uses appendHeader other than by a call", where)
			}
		}
	}
	if !maps.Equal(got, requests) {
		t.Errorf("requests by the function that builds them:\n got %v\nwant %v", got, requests)
	}
	if !maps.Equal(numbers, codes) {
		t.Errorf("function codes:\n got %v\nwant %v", numbers, codes)
	}
	slices.Sort(headers)
	if want := []string{"appendHeader", "outside of functions"}; !slices.Equal(headers, want) { // it uses the constant
		t.Errorf("the operation of a request is in %q, want %q", headers, want)
	}
	// ReadTypeID is ReadValues for one address. The others are parts of a request, and
	// bytes is for reading.
	want := append(slices.Collect(maps.Keys(requests)), "ReadTypeID", "append", "appendHeader", "appendObject", "appendQualifier", "appendVLQ", "bytes",
		"appendValue", "appendSigned", "appendGroups")
	slices.Sort(want)
	if slices.Sort(octets); !slices.Equal(octets, want) {
		t.Errorf("functions that return octets:\n got %q\nwant %q", octets, want)
	}
	slices.Sort(imports)
	pure := []string{`"bytes"`, `"encoding/binary"`, `"errors"`, `"fmt"`, `"io"`, `"math"`, `"math/bits"`, `"sync/atomic"`, `"unicode/utf16"`}
	if imports = slices.Compact(imports); !slices.Equal(imports, pure) { // nothing that connects
		t.Errorf("imports:\n got %q\nwant %q", imports, pure)
	}
}

// What the list says is also what is in the octets.
func TestFunctionInRequests(t *testing.T) {
	for want, b := range map[Function][]byte{
		0x05B3: InitSSL(1), 0x04CA: CreateSession(1), 0x0542: SetupSession(1, 2, nil), 0x04D4: DeleteSession(1, 2, 3), 0x04BB: Explore(1, 2, 3, 4),
		0x054C: ReadValues(1, 2, 3), 0x0586: ReadAccessLevel(1, 2, 3),
	} {
		if got := Function(binary.BigEndian.Uint16(b[3:])); got != want || b[0] != 0x31 {
			t.Errorf("%s in place of %s", got, want)
		}
	}
	if got := Function(binary.BigEndian.Uint16(ReadTypeID(1, 2, 3, 4)[3:])); got != FuncGetMultiVariables {
		t.Errorf("ReadTypeID: %s", got)
	}
}

// What SetupSession sends back is one value, for attribute 306 of the session.
func TestSetupSessionAddress(t *testing.T) {
	b := SetupSession(7, 0x3B3, unhex(t, "0017 0000013a 00"))
	f, address := Function(binary.BigEndian.Uint16(b[3:])), b[requestHeaderSize:]
	if want := unhex(t, "000003b3 01 01 8232 01"); f != FuncSetMultiVariables || string(address[:len(want)]) != string(want) {
		t.Errorf("%s %x", f, address)
	}
}
