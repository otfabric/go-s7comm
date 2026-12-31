// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// The tests in this file hold what the documents say that this module does not do:
// no value is written, there is no password, and nothing else is tried when a session
// cannot be opened. A list that has to change here is a decision (ADR 0002), and no
// routine.

// inScope says what is wrong with a request that arrives after one with function last.
// The CPU of the tests asks it about each request that it receives, in every test.
func inScope(last wire.Function, r request) error {
	switch r.function {
	case wire.FuncExplore, wire.FuncGetMultiVariables, wire.FuncGetVarSubStreamed: // these read
		return nil
	case wire.FuncInitSSL:
		if last == 0 {
			return nil
		}
	case wire.FuncCreateObject: // the session
		if last == 0 || last == wire.FuncInitSSL {
			return nil
		}
	case wire.FuncSetMultiVariables: // completes the session: attribute 306 of the session itself
		if last == wire.FuncCreateObject && bytes.HasPrefix(r.payload, unhex("000003b3 01 01 8232 01")) {
			return nil
		}
	case wire.FuncDeleteObject: // the session itself
		if last != wire.FuncDeleteObject && bytes.HasPrefix(r.payload, unhex("000003b3")) {
			return nil
		}
	}
	return fmt.Errorf("%s with %x, after %s, is no request of this module", r.function, r.payload, last)
}

// The check above is no use when it lets everything through.
func TestInScope(t *testing.T) {
	setup := unhex("000003b3 01 01 8232 01 0017")
	for name, tt := range map[string]struct {
		last wire.Function
		r    request
		ok   bool
	}{
		"read":                   {wire.FuncExplore, request{function: wire.FuncGetMultiVariables}, true},
		"setup":                  {wire.FuncCreateObject, request{function: wire.FuncSetMultiVariables, payload: setup}, true},
		"setup in a session":     {wire.FuncExplore, request{function: wire.FuncSetMultiVariables, payload: setup}, false},
		"a write":                {wire.FuncCreateObject, request{function: wire.FuncSetMultiVariables, payload: unhex("8a0e0001 01 01 8232 01")}, false},
		"a second object":        {wire.FuncSetMultiVariables, request{function: wire.FuncCreateObject}, false},
		"delete another object":  {wire.FuncExplore, request{function: wire.FuncDeleteObject, payload: unhex("8a0e0001")}, false},
		"start of TLS once more": {wire.FuncExplore, request{function: wire.FuncInitSSL}, false},
		"another function":       {wire.FuncExplore, request{function: 0x0556}, false},
	} {
		if err := inScope(tt.last, tt.r); (err == nil) != tt.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// source has the files of this package without the tests.
func source(t *testing.T) (files []*ast.File) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	must(err)
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		must(err)
		files = append(files, f)
	}
	return files
}

// exported writes what a program can use of this package, without its comments: every
// exported constant, variable and type, and every function and method with its signature
// and the names of its parameters. Embedded types are in it, and the exported methods of
// types that are not exported, because an embedded type gives its methods away.
func exported(files []*ast.File) (all []string) {
	show := func(n any) string {
		var out strings.Builder
		must(printer.Fprint(&out, token.NewFileSet(), n))
		return strings.Join(strings.Fields(out.String()), " ")
	}
	for _, f := range files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				if fn.Name.IsExported() {
					fn.Body = nil
					all = append(all, show(fn))
				}
				continue
			}
			for _, spec := range d.(*ast.GenDecl).Specs {
				switch spec := spec.(type) {
				case *ast.ValueSpec: // with the value: it can have a type of its own
					if slices.ContainsFunc(spec.Names, (*ast.Ident).IsExported) {
						all = append(all, d.(*ast.GenDecl).Tok.String()+" "+show(spec))
					}
				case *ast.TypeSpec:
					if !spec.Name.IsExported() {
						continue
					}
					fields, ok := spec.Type.(*ast.StructType)
					if !ok {
						all = append(all, "type "+show(spec))
						continue
					}
					name := "type " + show(spec.Name)
					all = append(all, name+" struct")
					for _, field := range fields.Fields.List {
						if len(field.Names) == 0 {
							all = append(all, name+" embeds "+show(field.Type))
						}
						for _, n := range field.Names {
							if n.IsExported() {
								all = append(all, name+"."+n.Name+" "+show(field.Type))
							}
						}
					}
				}
			}
		}
	}
	slices.Sort(all)
	return all
}

// Everything that a program can use, compared with testdata/api.txt. Nothing in that list
// writes a value or takes a password: read a line before you add it. A function that is
// exported by a name of an innocent kind, a parameter, a field and a variable that holds a
// function are lines in it like any other.
func TestExportedAPI(t *testing.T) {
	file, err := os.ReadFile("testdata/api.txt")
	must(err)
	want := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(file), "\r\n", "\n")), "\n")
	got := exported(source(t))
	for _, line := range got {
		if !slices.Contains(want, line) {
			t.Errorf("not in testdata/api.txt: %s", line)
		}
	}
	for _, line := range want {
		if !slices.Contains(got, line) {
			t.Errorf("only in testdata/api.txt: %s", line)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d lines, want %d", len(got), len(want))
	}
}

// What leaves this module leaves at the places in this list, by the function that they are
// in. A request is built by package wire, at each place in one step and returned as it is:
// TestRequestsThatCanBeSent there has the ones that exist. And there is one place that
// connects, outside of any loop, and nothing that calls Dial or Open again.
func TestPlacesThatSend(t *testing.T) {
	builders := []string{"InitSSL", "CreateSession", "SetupSession", "DeleteSession", "Explore", "ReadTypeID", "ReadValues", "ReadAccessLevel"}
	watched := []string{"Write", "WriteTSDU", "Frames", "request", "send", "Dial", "DialContext", "Open", "open", "Connect", "Client"}
	var got []string
	for _, f := range source(t) {
		for _, d := range f.Decls {
			name := "outside of functions"
			if fn, ok := d.(*ast.FuncDecl); ok {
				if name = fn.Name.Name; returnsOctets(fn.Type) {
					t.Errorf("%s returns octets, which could be a request", name)
				}
			}
			var above []ast.Node
			inLoop := func() bool {
				return slices.ContainsFunc(above, func(n ast.Node) bool {
					switch n.(type) {
					case *ast.ForStmt, *ast.RangeStmt:
						return true
					}
					return false
				})
			}
			ast.Inspect(d, func(n ast.Node) bool {
				if n == nil {
					above = above[:len(above)-1]
					return true
				}
				switch n := n.(type) {
				case *ast.CallExpr:
					if called := calledBy(n); slices.Contains(watched, called) {
						line := name + " calls " + called
						if inLoop() {
							line += " in a loop"
						}
						got = append(got, line)
					}
				case *ast.SelectorExpr:
					pkg, ok := n.X.(*ast.Ident)
					if !ok || pkg.Name != "wire" || !slices.Contains(builders, n.Sel.Name) {
						break
					}
					// Returned, or handed on as a function or to wire.Frames, as it is.
					parent := above[len(above)-1]
					if call, ok := parent.(*ast.CallExpr); ok && call.Fun == n {
						parent = above[len(above)-2]
					}
					_, unchanged := parent.(*ast.ReturnStmt)
					if call, ok := parent.(*ast.CallExpr); ok {
						unchanged = slices.Contains([]string{"Frames", "request", "read"}, calledBy(call))
					}
					if !unchanged {
						t.Errorf("%s does something with the request %s", name, n.Sel.Name)
					}
					got = append(got, name+" builds "+n.Sel.Name)
				case *ast.FuncLit: // one that builds a request returns it from a builder, and nothing else
					if !returnsOctets(n.Type) {
						break
					}
					ast.Inspect(n.Body, func(n ast.Node) bool {
						r, ok := n.(*ast.ReturnStmt)
						if !ok {
							return true
						}
						from := ""
						if call, ok := r.Results[0].(*ast.CallExpr); ok {
							from = calledBy(call)
						}
						if !slices.Contains(builders, from) && (name != "send" || from != "build") { // send has it from its caller
							t.Errorf("%s has a request that no function of package wire built", name)
						}
						return true
					})
				}
				above = append(above, n)
				return true
			})
		}
	}
	slices.Sort(got)
	want := []string{
		"Close builds DeleteSession", "Close calls request",
		"Dial calls DialContext", "Dial calls open",
		"Open calls open",
		"Write calls WriteTSDU in a loop", // of tsduConn, for a write of crypto/tls that is longer than a TSDU
		"access builds ReadAccessLevel",
		"create builds CreateSession", "create calls request",
		"explore builds Explore",
		"items builds ReadValues", "items calls send",
		"open calls Client", "open calls Connect", "open calls open", // crypto/tls and cotp, once each
		"read calls send",
		"request calls Frames",
		"send calls request",
		"setup builds SetupSession", "setup calls request",
		"startTLS builds InitSSL", "startTLS calls Frames in a loop", "startTLS calls Write in a loop", // for each frame
		"typeOf builds ReadTypeID",
		"write calls Write in a loop", // the same
	}
	if !slices.Equal(got, want) {
		t.Errorf("places:\n got %q\nwant %q", got, want)
	}
}

// calledBy is the name of the function or method that is called.
func calledBy(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

func returnsOctets(f *ast.FuncType) bool {
	if f.Results == nil || len(f.Results.List) != 1 {
		return false
	}
	a, ok := f.Results.List[0].Type.(*ast.ArrayType)
	if !ok || a.Len != nil {
		return false
	}
	e, ok := a.Elt.(*ast.Ident)
	return ok && (e.Name == "byte" || e.Name == "uint8")
}

// No exported type, field, constant or variable speaks of a login or a write. The whole
// list of what is exported is that of TestExportedAPI.
func TestNoPasswordAndNoWrite(t *testing.T) {
	unwanted := regexp.MustCompile(`(?i)passw|passphrase|login|logon|legitimat|credential|secret|user|write|download`)
	seen := map[string]bool{}
	for _, f := range source(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			var names []*ast.Ident
			switch n := n.(type) {
			case *ast.TypeSpec:
				names = []*ast.Ident{n.Name}
			case *ast.ValueSpec:
				names = n.Names
			case *ast.Field:
				names = n.Names
			}
			for _, name := range names {
				seen[name.Name] = true
				if name.IsExported() && unwanted.MatchString(name.Name) {
					t.Errorf("the name %s", name.Name)
				}
			}
			return true
		})
	}
	for _, name := range []string{"Session", "ErrAuthenticationRequired", "AccessNone", "RootCAs"} {
		if !seen[name] {
			t.Errorf("%s was not looked at", name)
		}
	}
}

// Without a word about the certificate there is no session: Dial does not even connect,
// and says what to set. The option that switches the check off is not among that.
func TestCertificateCheckIsTheDefault(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	defer func() { _ = l.Close() }()
	for name, cfg := range map[string]Config{"zero": {}, "other fields only": {OpenTimeout: time.Second, Logger: slog.Default()}} {
		_, err := Dial(t.Context(), l.Addr().String(), cfg)
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "set RootCAs or PinnedSHA256") || strings.Contains(err.Error(), "Insecure") {
			t.Errorf("%s: %v", name, err)
		}
	}
	noOtherConnection(t, l)
}

// noOtherConnection fails when a connection waits at l: it would be in front of the one
// that this makes.
func noOtherConnection(t *testing.T, l net.Listener) {
	t.Helper()
	own, err := net.Dial("tcp", l.Addr().String())
	must(err)
	next, err := l.Accept()
	must(err)
	if next.RemoteAddr().String() != own.LocalAddr().String() {
		t.Error("there was another connection")
	}
	_, _ = own.Close(), next.Close()
}

// Nothing but go-cotp and the standard library is under this module: no classic S7comm
// to fall back to, and go get needs neither a replace nor the root module.
func TestDependencies(t *testing.T) {
	// No package that connects by itself is in this list, other than net and crypto/tls.
	want := []string{
		"context", "crypto/sha256", "crypto/tls", "crypto/x509", "encoding/binary", "errors", "fmt",
		"github.com/otfabric/go-cotp", "github.com/otfabric/go-s7comm/plus/internal/wire",
		"io", "log/slog", "math", "net", "reflect", "slices", "strconv", "strings", "sync", "time",
	}
	var got []string
	for _, f := range source(t) {
		for _, i := range f.Imports {
			path, err := strconv.Unquote(i.Path.Value)
			must(err)
			if i.Name != nil {
				t.Errorf("another name for %s", path) // the tests of the source go by the names
			}
			got = append(got, path)
		}
	}
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, want) {
		t.Errorf("imports:\n got %q\nwant %q", got, want)
	}

	// What is used of the packages that connect, whether it is called or not.
	used := []string{
		"cotp.ClientConfig", "cotp.Conn", "cotp.Connect", "cotp.ErrClosed", "cotp.ErrDisconnected", "cotp.ErrTSDUTooLarge",
		"net.Addr", "net.Conn", "net.Dialer", "net.JoinHostPort", "net.KeepAliveConfig", "net.SplitHostPort", "net.TCPConn",
		"tls.CertificateVerificationError", "tls.Client", "tls.Config", "tls.Conn", "tls.ConnectionState", "tls.CurveID",
		"tls.CurveP256", "tls.RecordHeaderError", "tls.VersionTLS13", "tls.X25519",
	}
	got = nil
	for _, f := range source(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok {
				if pkg, ok := s.X.(*ast.Ident); ok && slices.Contains([]string{"net", "tls", "cotp"}, pkg.Name) {
					got = append(got, pkg.Name+"."+s.Sel.Name)
				}
			}
			return true
		})
	}
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, used) {
		t.Errorf("used of net, crypto/tls and cotp:\n got %q\nwant %q", got, used)
	}
	mod, err := os.ReadFile("go.mod")
	must(err)
	if text := string(mod); strings.Contains(text, "replace") || strings.Count(text, "github.com/otfabric/go-s7comm") != 1 {
		t.Errorf("go.mod:\n%s", text)
	}
}

// When a session cannot be opened, the one connection ends, nothing more is sent in it,
// and there is no second one: no other kind of session, no classic S7comm, no session
// without a check of the certificate.
func TestNothingElseIsTried(t *testing.T) {
	const failed = "d180b3a08086b9ff89 00000000"
	wrongPin := pinned()
	wrongPin.PinnedSHA256[0][0]++
	for name, tt := range map[string]struct {
		cfg    Config
		script func(*cpu) // nil for a CPU that refuses the connection of COTP
		want   error
	}{
		"no COTP": {pinned(), nil, cotp.ErrConnectionRefused},
		"no TLS":  {pinned(), func(p *cpu) { p.reply(p.expect(wire.FuncInitSSL), failed) }, ErrTLSNotOffered},
		"session key in the clear": {pinned(), func(p *cpu) {
			p.expect(wire.FuncInitSSL)
			p.sendHex("72030024")
		}, ErrSessionKey},
		"session key under TLS": {pinned(), func(p *cpu) {
			p.startTLS()
			p.expect(wire.FuncCreateObject)
			p.sendHex("72030024")
		}, ErrSessionKey},
		"another certificate": {wrongPin, func(p *cpu) { p.startTLS() }, ErrCertificate},
		"session refused":     {pinned(), func(p *cpu) { p.startTLS(); p.reply(p.expect(wire.FuncCreateObject), failed) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			must(err)
			ended := make(chan struct{})
			if tt.script == nil {
				refuseCPU(t, l, ended)
			} else {
				acceptCPU(t, l, 1024, func(p *cpu) {
					defer close(ended)
					tt.script(p)
					if r, err := p.read(); err == nil {
						t.Errorf("%s follows", r.function)
					}
				})
			}
			_, err = Dial(t.Context(), l.Addr().String(), tt.cfg)
			if refused := (*RefusedError)(nil); err == nil || tt.want != nil && !errors.Is(err, tt.want) || tt.want == nil && !errors.As(err, &refused) {
				t.Errorf("%v; want %v", err, tt.want)
			}
			<-ended
			noOtherConnection(t, l)
		})
	}
}

// refuseCPU refuses the next connection to l with a disconnect request, and fails when the
// client sends anything after it.
func refuseCPU(t *testing.T, l net.Listener, ended chan<- struct{}) {
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(ended)
		conn, err := l.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		request := make([]byte, 4)
		_, err = io.ReadFull(conn, request)
		must(err)
		rest := make([]byte, int(binary.BigEndian.Uint16(request[2:]))-len(request))
		_, err = io.ReadFull(conn, rest)
		must(err)
		// TPKT, then DR with the reference of the client, its own, and reason 3.
		_, err = conn.Write(append(append(unhex("0300000b 06 80"), rest[4:6]...), unhex("0000 03")...))
		must(err)
		if n, err := io.Copy(io.Discard, conn); n > 0 {
			t.Errorf("%d octets follow, %v", n, err)
		}
	})
	t.Cleanup(func() { _ = l.Close(); wg.Wait() })
}
