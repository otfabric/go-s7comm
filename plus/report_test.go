// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// These are the tests of the command plus-report against the CPU of the tests.

// reported runs the command, and fails when something of secrets is in what it writes.
func reported(t *testing.T, code int, secrets []string, args ...string) string {
	t.Helper()
	var out, notes bytes.Buffer
	if got := Report(t.Context(), args, &out, &notes); got != code {
		t.Errorf("it ends with %d, want %d", got, code)
	}
	if !strings.Contains(notes.String(), "NOT FOR A CONTROLLER IN PRODUCTION") {
		t.Errorf("no warning: %q", &notes)
	}
	for _, secret := range append(secrets, "127.0.0.1", "localhost", t.Name()) { // the last one is in the path of a file
		if strings.Contains(out.String()+notes.String(), secret) {
			t.Errorf("%q is in the output:\n%s%s", secret, &notes, &out)
		}
	}
	return regexp.MustCompile(`(?m)^browsed in \S+,`).ReplaceAllString(out.String(), "browsed in TIME,")
}

// The report has what is asked for, and nothing of the project: it is meant to be made
// public.
func TestReport(t *testing.T) {
	p := ints(2)
	p.names[1], p.names[7] = "SecretRecipe", "SecretLine"
	p.level = levelReply(1)
	pin := pki().pin
	text := reported(t, 0, []string{"Secret", "m0", "m1"},
		"-address", startCPU(t, 1024, func(c *cpu) { c.open(); p.serve(c) }), "-pin", hex.EncodeToString(pin[:]))
	for _, want := range []string{
		"module plus ",
		"CPU: 6ES7 512-1DK01-0AB0, firmware V2.9\nTLS 1.3, certificate checked: true\n",
		"access level: full access, number 1, error: none\n",
		"browsed in TIME, error: none\n",
		"listed: 2 × data block\n",
		"not complete, 5 ×: the CPU refused Explore",
		"\nclosed, error: none\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	for _, request := range p.requests() {
		if strings.HasPrefix(request, "1.10") { // m0 and m1
			t.Errorf("it reads a value: %s", request)
		}
	}
}

// pemFile writes a certificate to a file.
func pemFile(t *testing.T, der []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "authority.pem")
	must(os.WriteFile(name, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	return name
}

// The errors of crypto/x509 and of package net have names and addresses in their texts.
// Each case looks first that they are there, so that it tests something.
func TestReportHasNoNames(t *testing.T) {
	const project = "Project Dairy North, M. Example"
	authority := func() (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		must(err)
		c := &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: project},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
		}
		der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
		must(err)
		c, err = x509.ParseCertificate(der)
		must(err)
		return c, key
	}
	ca, key := authority()
	older, _ := authority()
	certificate := func(names []string, addresses ...net.IP) tls.Certificate {
		leaf := &x509.Certificate{
			SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Mixer of M. Example"}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: names, IPAddresses: addresses,
		}
		der, err := x509.CreateCertificate(rand.Reader, leaf, ca, key.Public(), key)
		must(err)
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	}
	here := net.IPv4(127, 0, 0, 1)
	secrets := []string{"Dairy", "Example", "plant-north", "10.20.30.40", "line3"}
	for name, tt := range map[string]struct {
		host   string
		ca     *x509.Certificate
		cert   tls.Certificate
		secret string // what the error has in its text
		want   string
	}{
		"an older authority of the same project": {"127.0.0.1", older, certificate(nil, here), project, "it is not from the certificate authority that was given"},
		"another address":                        {"127.0.0.1", ca, certificate(nil, net.IPv4(10, 20, 30, 40)), "10.20.30.40", "it is for another name or address than the one that was given"},
		"another name":                           {"localhost", ca, certificate([]string{"line3.plant-north.example"}), "line3.plant-north.example", "it is for another name or address than the one that was given"},
		"no name":                                {"127.0.0.1", ca, certificate(nil), "127.0.0.1", "there is no name and no address in it"},
	} {
		t.Run(name, func(t *testing.T) {
			script := func(p *cpu) {
				p.reply(p.expect(wire.FuncInitSSL), "00 00000000")
				p.handshake(&tls.Config{Certificates: []tls.Certificate{tt.cert}})
			}
			address := func() string {
				_, port, err := net.SplitHostPort(startCPU(t, 1024, script))
				must(err)
				return net.JoinHostPort(tt.host, port)
			}
			roots := x509.NewCertPool()
			roots.AddCert(tt.ca)
			if _, err := Dial(t.Context(), address(), patient(Config{RootCAs: roots})); err == nil || !strings.Contains(err.Error(), tt.secret) {
				t.Fatalf("%v; want an error with %q in it", err, tt.secret)
			}
			text := reported(t, 1, secrets, "-address", address(), "-ca", pemFile(t, tt.ca.Raw))
			if want := "no session: stopped in the stage TLS handshake; the certificate of the CPU is not accepted: " + tt.want; !strings.Contains(text, want) {
				t.Errorf("no %q in\n%s", want, text)
			}
		})
	}

	pin := strings.Repeat("ab", 32)
	t.Run("not the pinned one", func(t *testing.T) {
		text := reported(t, 1, nil, "-address", startCPU(t, 1024, func(p *cpu) { p.startTLS() }), "-pin", pin)
		if !strings.Contains(text, "the certificate of the CPU is not accepted: it is not the pinned one\n") {
			t.Error(text)
		}
	})
	t.Run("nobody listens", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		must(err)
		address := l.Addr().String()
		must(l.Close())
		_, port, _ := net.SplitHostPort(address)
		text := reported(t, 1, []string{port}, "-address", address, "-pin", pin)
		if !strings.Contains(text, "no session: stopped in the stage "+string(StageConnect)+"; ") {
			t.Error(text)
		}
	})
	t.Run("connection lost", func(t *testing.T) {
		pin := pki().pin
		text := reported(t, 1, nil, "-address", startCPU(t, 1024, func(p *cpu) { p.open() }), "-pin", hex.EncodeToString(pin[:]))
		if !strings.Contains(text, "\nthe session ended early: "+ErrDisconnected.Error()) || strings.Contains(text, "listed") {
			t.Error(text)
		}
	})
}
