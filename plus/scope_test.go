// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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

// Every function and method that a program can call. None writes a value, none takes a
// password.
func TestExportedFunctions(t *testing.T) {
	var got []string
	for _, f := range source(t) {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil {
				typ := fn.Recv.List[0].Type
				if star, ok := typ.(*ast.StarExpr); ok {
					typ = star.X
				}
				receiver := typ.(*ast.Ident)
				if !receiver.IsExported() {
					continue
				}
				name = receiver.Name + "." + name
			}
			got = append(got, name)
		}
	}
	slices.Sort(got)
	want := []string{
		"Access.String", "CertificateError.Error", "CertificateError.Unwrap", "Class.String", "DataType.String", "Dial",
		"Open", "OpenError.Error", "OpenError.Unwrap", "Program.ListedBlocks", "Program.ListedTags", "Program.Variable",
		"RefusedError.Error", "Session.Access", "Session.Browse", "Session.Close", "Session.Done", "Session.Err",
		"Session.Info", "Session.Read", "Value", "Variable.Array", "Variable.DataType", "Variable.Name",
	}
	if !slices.Equal(got, want) {
		t.Errorf("exported functions:\n got %q\nwant %q", got, want)
	}
}

// Every option there is, and no exported type, field, constant or variable that speaks of
// a login or a write.
func TestNoPasswordAndNoWrite(t *testing.T) {
	var fields []string
	for f := range reflect.TypeFor[Config]().Fields() {
		fields = append(fields, f.Name)
	}
	want := []string{"RootCAs", "ServerName", "PinnedSHA256", "InsecureAcceptAnyCertificate", "OpenTimeout", "CloseTimeout", "KeepAlive", "Logger"}
	if !slices.Equal(fields, want) {
		t.Errorf("fields of Config:\n got %q\nwant %q", fields, want)
	}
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
	const own = "github.com/otfabric/go-s7comm/plus/internal/wire"
	for _, f := range source(t) {
		for _, i := range f.Imports {
			path, err := strconv.Unquote(i.Path.Value)
			must(err)
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") && path != own && path != "github.com/otfabric/go-cotp" {
				t.Errorf("import of %s", path)
			}
		}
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
		script func(*cpu)
		want   error
	}{
		"no TLS": {pinned(), func(p *cpu) { p.reply(p.expect(wire.FuncInitSSL), failed) }, ErrTLSNotOffered},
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
			acceptCPU(t, l, 1024, func(p *cpu) {
				defer close(ended)
				tt.script(p)
				if r, err := p.read(); err == nil {
					t.Errorf("%s follows", r.function)
				}
			})
			_, err = Dial(t.Context(), l.Addr().String(), tt.cfg)
			if refused := (*RefusedError)(nil); err == nil || tt.want != nil && !errors.Is(err, tt.want) || tt.want == nil && !errors.As(err, &refused) {
				t.Errorf("%v; want %v", err, tt.want)
			}
			<-ended
			noOtherConnection(t, l)
		})
	}
}
