// SPDX-License-Identifier: MIT

package report

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// The tests against a CPU are in report_test.go of package plus, which has one.

var pin = strings.Repeat("ab", 32)

// fake is a session that gives what a test wants.
type fake struct {
	program       *plus.Program
	browse, ended error
	closed        bool
}

func (*fake) Info() plus.Info {
	return plus.Info{Device: "1;6ES7\n", TLSVersion: tls.VersionTLS13, CertificateChecked: true}
}
func (*fake) Access(context.Context) (plus.Access, error) {
	return plus.Access{Level: plus.AccessRead, Number: 2}, nil
}
func (f *fake) Browse(context.Context) (*plus.Program, error) { return f.program, f.browse }
func (f *fake) Err() error                                    { return f.ended }
func (f *fake) Close() error                                  { f.closed = true; return nil }

func called(t *testing.T, dial dialer, args ...string) (code int, out, notes string) {
	t.Helper()
	var o, n bytes.Buffer
	code = run(t.Context(), args, &o, &n, dial)
	return code, o.String(), n.String()
}

func TestDescribe(t *testing.T) {
	refused := &plus.RefusedError{Request: "Explore", Return: 5}
	inner := &plus.Type{Members: []plus.Member{{Name: "Secret", Err: fmt.Errorf("%w: Layout", plus.ErrUnsupported)}}}
	inner.Members = append(inner.Members, plus.Member{Name: "Secret", Struct: inner}) // once is enough
	f := &fake{program: &plus.Program{
		Blocks: []plus.Block{{Name: "Secret", Type: inner}, {Name: "Secret", Type: inner}, {Name: "Secret", Err: refused}},
		Areas:  []plus.Area{{Name: "Inputs", Type: &plus.Type{Members: make([]plus.Member, 3)}}, {Name: "Outputs", Err: refused}},
	}}
	code, out, notes := called(t, func(_ context.Context, address string, cfg plus.Config) (session, error) {
		if address != "192.0.2.10" || len(cfg.PinnedSHA256) != 1 || cfg.PinnedSHA256[0][31] != 0xab {
			t.Errorf("Dial of %s with %+v", address, cfg)
		}
		return f, nil
	}, "-address", "192.0.2.10", "-pin", pin)
	class := plus.Class(0).String()
	want := `CPU: "1;6ES7\n"
TLS 1.3, certificate checked: true
access level: read access, number 2, error: none
browsed in 0s, error: none
listed: 3 × ` + class + `
listed: 3 × tag of Inputs
not complete, 1 ×: reading this variable is not supported: Layout
not complete, 2 ×: ` + refused.Error() + `
closed, error: none
`
	out = regexp.MustCompile(`browsed in \S+,`).ReplaceAllString(out, "browsed in 0s,")
	if _, report, _ := strings.Cut(out, "\n"); code != ExitOK || report != want || !f.closed || notes != warning {
		t.Errorf("%d, closed %t\n%s%s", code, f.closed, notes, out)
	}
}

func TestReportOfAFailure(t *testing.T) {
	lost := &net.OpError{Op: "read", Net: "tcp", Source: &net.TCPAddr{IP: net.IPv4(10, 1, 2, 3)}, Err: os.NewSyscallError("read", syscall.ECONNRESET)}
	for name, tt := range map[string]struct {
		dial dialer
		want string
	}{
		"no session": {func(context.Context, string, plus.Config) (session, error) {
			return nil, &plus.OpenError{Stage: plus.StageConnect, Err: lost}
		}, "no session: stopped in the stage TCP connect; " + syscall.ECONNRESET.Error() + "\n"},
		"session lost": {func(context.Context, string, plus.Config) (session, error) {
			err := fmt.Errorf("%w: %w", plus.ErrDisconnected, lost)
			return &fake{browse: fmt.Errorf("s7commplus: browse: %w", err), ended: err}, nil
		}, "the session ended early: the connection to the CPU ended; " + syscall.ECONNRESET.Error() + "\n"},
		"nothing shown": {func(context.Context, string, plus.Config) (session, error) {
			return &fake{browse: fmt.Errorf("s7commplus: browse: %w", plus.ErrEmptyProgram)}, nil
		}, "error: s7commplus: browse: the CPU shows no block and no tag\n"},
	} {
		code, out, _ := called(t, tt.dial, "-address", "192.0.2.10", "-pin", pin)
		if code != ExitFailed || !strings.Contains(out, tt.want) || strings.Contains(out, "10.1.2.3") {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
}

// Without a way to check the certificate nothing is sent, and there is no other option.
func TestUsage(t *testing.T) {
	never := func(context.Context, string, plus.Config) (session, error) {
		t.Error("it connects")
		return nil, io.EOF
	}
	noPEM := filepath.Join(t.TempDir(), "secret.pem")
	if err := os.WriteFile(noPEM, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := []string{"-address", "secret"}
	for want, args := range map[string][]string{
		"-address is missing":                {"-pin", pin},
		"no option":                          {"-address", "secret", "-pin", pin, "secret"},
		"give -ca or -pin, and not both: ":   host,
		"give -ca or -pin, and not both: t":  {"-address", "secret", "-pin", pin, "-ca", "secret"},
		"-pin is not 64 hexadecimal digits":  {"-address", "secret", "-pin", "abcd"},
		"the file of -ca cannot be read: ":   {"-address", "secret", "-ca", noPEM + "x"},
		"the file of -ca has no certificate": {"-address", "secret", "-ca", noPEM},
		"not defined: -password":             {"-address", "secret", "-password", "x"},
		"not defined: -insecure":             {"-address", "secret", "-insecure"},
	} {
		code, out, notes := called(t, never, args...)
		if code != ExitUsage || out != "" || !strings.Contains(notes, want) || strings.Contains(notes, "secret") {
			t.Errorf("%q: %d %q %q", args, code, out, notes)
		}
	}
	code, out, notes := called(t, never, "-h")
	if code != ExitOK || out != "" {
		t.Errorf("-h: %d %q", code, out)
	}
	for _, option := range []string{"  -address host\n", "  -ca file\n", "  -pin SHA-256\n", "  -timeout time\n"} {
		if !strings.Contains(notes, option) {
			t.Errorf("no %q in\n%s", option, notes)
		}
	}
	if n := strings.Count(notes, "\n  -"); n != 4 {
		t.Errorf("%d options:\n%s", n, notes)
	}
}

// The errors that a session can end with, and none of the names and addresses in them.
func TestText(t *testing.T) {
	const secret = "plc7.dairy.example"
	at := &net.TCPAddr{IP: net.IPv4(10, 1, 2, 3)}
	read := func(err error) error { return &net.OpError{Op: "read", Net: "tcp", Source: at, Addr: at, Err: err} }
	certificate := func(err error) error { return &plus.CertificateError{Err: err} }
	opened := func(err error) error { return &plus.OpenError{Stage: plus.StageTLS, Err: err} }
	unknown := "whose text is left out because there may be a name in it"
	refused := &plus.RefusedError{Request: "Explore", Return: 5}
	for _, tt := range []struct {
		err  error
		want string
	}{
		{nil, "none"},
		{refused, refused.Error()},
		{fmt.Errorf("a: %w: %w", plus.ErrProtocol, fmt.Errorf("%w at octet 3", wire.ErrMalformed)), "a: unexpected S7commPlus data: malformed S7commPlus data at octet 3"},
		{fmt.Errorf("a: %w", plus.ErrDisconnected), "a: the connection to the CPU ended"},
		{fmt.Errorf("%w: %w", plus.ErrDisconnected, read(io.EOF)), "the connection to the CPU ended; EOF"},
		{fmt.Errorf("%w: %w", plus.ErrDisconnected, &cotp.DisconnectError{Cause: read(io.EOF)}), "the connection to the CPU ended; cotp: peer disconnected; EOF"},
		{fmt.Errorf("%w; before that: %w", read(os.ErrDeadlineExceeded), refused), "i/o timeout; " + refused.Error()},
		{fmt.Errorf("s7commplus: %w: no host in address %q", plus.ErrConfig, secret), "invalid configuration"},
		{fmt.Errorf("%w: %q", plus.ErrName, secret), "an error of type *errors.errorString, " + unknown},
		{&plus.OpenError{Stage: plus.StageConnect, Err: &net.OpError{Op: "dial", Err: &net.DNSError{Name: secret, Server: "10.1.2.3:53", IsNotFound: true}}}, "stopped in the stage TCP connect; the name of the host was not found"},
		{&net.DNSError{Name: secret, IsTimeout: true}, "the name of the host could not be looked up"},
		{opened(&net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}), "stopped in the stage TLS handshake; remote error: tls: handshake failure"},
		{fmt.Errorf("%w: %w", plus.ErrTLSNotOffered, tls.RecordHeaderError{Msg: "no TLS", Conn: nil}), "the CPU did not start TLS; no TLS"},
		{opened(errors.New("tls: server selected unsupported group")), "stopped in the stage TLS handshake; tls: server selected unsupported group"},
		{errors.New("tls: failed to parse certificate from server: x509: cannot parse dnsName \"" + secret + "\""),
			"tls: failed to parse certificate from server; an error of type *errors.errorString, " + unknown},
		{&cotp.RejectionError{Reason: 3, Info: []byte(secret)}, "cotp: connection refused (reason 3)"},
		{&net.AddrError{Err: "mismatch", Addr: secret}, "an error of type *net.AddrError, " + unknown},
		{opened(certificate(x509.HostnameError{Certificate: &x509.Certificate{DNSNames: []string{secret}}, Host: "10.1.2.3"})),
			"stopped in the stage TLS handshake; the certificate of the CPU is not accepted: it is for another name or address than the one that was given"},
		{certificate(x509.HostnameError{Certificate: &x509.Certificate{}, Host: "10.1.2.3"}),
			"the certificate of the CPU is not accepted: there is no name and no address in it to compare with the one that was given"},
		{certificate(x509.CertificateInvalidError{Reason: x509.Expired, Detail: secret}),
			"the certificate of the CPU is not accepted: it has expired, or is not valid yet, by the clock of this computer"},
		{certificate(x509.CertificateInvalidError{Reason: x509.CANotAuthorizedForThisName, Detail: secret}),
			"the certificate of the CPU is not accepted: it is not valid, for reason 2 of crypto/x509"},
		{certificate(x509.UnknownAuthorityError{}), "the certificate of the CPU is not accepted: it is not from the certificate authority that was given"},
		{certificate(errors.New(secret)), "the certificate of the CPU is not accepted: an error of type *errors.errorString, " + unknown},
	} {
		got := text(tt.err)
		if got != tt.want || strings.Contains(got, secret) || strings.Contains(got, "10.1.2.3") {
			t.Errorf("%v:\n got %q\nwant %q", tt.err, got, tt.want)
		}
	}
}
