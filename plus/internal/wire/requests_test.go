// SPDX-License-Identifier: MIT

package wire

import (
	"encoding/binary"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

// Every request that this module can send, by the function that builds it. Module
// plus reads only: a new line here needs an ADR when it is not a request that reads.
//
// SetMultiVariables could write a value. SetupSession is its only use: it completes
// the session, and has the session itself and attribute 306 as its address.
// CreateObject and DeleteObject make and delete that session, and nothing else.
var requests = map[string]string{
	"InitSSL":         "FuncInitSSL",
	"CreateSession":   "FuncCreateObject",
	"SetupSession":    "FuncSetMultiVariables",
	"DeleteSession":   "FuncDeleteObject",
	"Explore":         "FuncExplore",
	"ReadValues":      "FuncGetMultiVariables",
	"ReadAccessLevel": "FuncGetVarSubStreamed",
}

// TestRequestsThatCanBeSent holds that list against the source: only appendHeader makes the header
// of a request, and only these functions call it, each with one function code.
func TestRequestsThatCanBeSent(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	got, headers := map[string]string{}, 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			f, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			calls := 0
			ast.Inspect(f.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					if called, ok := n.Fun.(*ast.Ident); ok && called.Name == "appendHeader" {
						calls++
						if code, ok := n.Args[1].(*ast.Ident); ok {
							got[f.Name.Name] = code.Name
						}
					}
				case *ast.Ident:
					if n.Name == "appendHeader" {
						calls-- // a use that is no call leaves less than 0
					}
					if n.Name == "opRequest" {
						headers++
						if f.Name.Name != "appendHeader" {
							t.Errorf("%s makes a request without appendHeader", f.Name.Name)
						}
					}
				}
				return true
			})
			if calls != 0 {
				t.Errorf("%s uses appendHeader other than by a call", f.Name.Name)
			}
		}
	}
	if !maps.Equal(got, requests) || headers != 1 {
		t.Errorf("requests by the function that builds them, with %d headers:\n got %v\nwant %v", headers, got, requests)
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
