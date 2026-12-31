//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

const device = "1;6ES7 512-1DK01-0AB0 ;V2.9" // as in testdata/python/serve.py

func docker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, out)
	}
	return strings.TrimSpace(string(out))
}

// image builds the image of the server, once.
var imageOnce struct {
	sync.Once
	id string
}

func image(t *testing.T) string {
	t.Helper()
	imageOnce.Do(func() { imageOnce.id = docker(t, "build", "-q", "testdata/python") })
	if imageOnce.id == "" {
		t.Fatal("the image was not built")
	}
	return imageOnce.id
}

type server struct {
	container string
	address   string
	roots     *x509.CertPool
	pin       [sha256.Size]byte
}

// startServer runs a server of its own for t, on a free port of loopback.
// env has more variables for it, as NAME=value.
func startServer(t *testing.T, withTLS bool, env ...string) *server {
	t.Helper()
	if err := exec.Command("docker", "version").Run(); err != nil {
		if os.Getenv("S7PLUS_INTEROP_REQUIRE_DOCKER") == "1" {
			t.Fatalf("Docker is required: %v", err)
		}
		t.Skipf("no Docker: %v", err)
	}
	args := []string{"run", "-d", "--cap-drop=ALL", "--security-opt=no-new-privileges", "-p", "127.0.0.1::1102"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	s := &server{}
	if withTLS {
		var cert, key string
		cert, key, s.roots, s.pin = newCertificate(t)
		args = append(args, "-e", "S7PLUS_CERT="+cert, "-e", "S7PLUS_KEY="+key)
	}
	s.container = docker(t, append(args, image(t))...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of the server:\n%s", s.log(t))
		}
		docker(t, "rm", "-f", s.container)
	})
	s.address = docker(t, "port", s.container, "1102/tcp")
	for start := time.Now(); !strings.Contains(s.log(t), "ready"); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("the server does not start")
		}
	}
	return s
}

func (s *server) log(t *testing.T) string { return docker(t, "logs", s.container) }

// newCertificate returns a certificate for 127.0.0.1 with its key, as PEM.
func newCertificate(t *testing.T) (cert, key string, roots *x509.CertPool, pin [sha256.Size]byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CPU"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	if c, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	roots = x509.NewCertPool()
	roots.AddCert(c)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})), roots, sha256.Sum256(der)
}

func TestSession(t *testing.T) {
	s := startServer(t, true)
	pinned := plus.Config{PinnedSHA256: [][sha256.Size]byte{s.pin}}
	for name, cfg := range map[string]plus.Config{
		"CA":  {RootCAs: s.roots},
		"pin": pinned,
		"any": {InsecureAcceptAnyCertificate: true},
	} {
		t.Run(name, func(t *testing.T) {
			session, err := plus.Dial(t.Context(), s.address, cfg)
			if err != nil {
				t.Fatal(err)
			}
			info := session.Info()
			if info.Device != device || info.TLSVersion != tls.VersionTLS13 || sha256.Sum256(info.Certificate.Raw) != s.pin {
				t.Errorf("%+v", info)
			}
			time.Sleep(200 * time.Millisecond)
			if session.Err() != nil {
				t.Errorf("the session did not last: %v", session.Err())
			}
			start := time.Now()
			if err := session.Close(); err != nil || session.Err() != plus.ErrClosed {
				t.Errorf("Close: %v, %v", err, session.Err())
			}
			if d := time.Since(start); d > plus.DefaultCloseTimeout/2 {
				t.Errorf("Close took %s: the server did not answer", d)
			}
		})
	}
	t.Run("several at once", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				session, err := plus.Dial(t.Context(), s.address, pinned)
				if err != nil {
					t.Error(err)
					return
				}
				_ = session.Close()
			})
		}
		wg.Wait()
	})
}

func TestCertificateRefused(t *testing.T) {
	s := startServer(t, true)
	for name, cfg := range map[string]plus.Config{
		"unknown CA":   {RootCAs: x509.NewCertPool()},
		"another name": {RootCAs: s.roots, ServerName: "192.0.2.1"},
		"another pin":  {PinnedSHA256: [][sha256.Size]byte{sha256.Sum256(nil)}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := plus.Dial(t.Context(), s.address, cfg)
			var refused *plus.CertificateError
			if !errors.As(err, &refused) || !errors.Is(err, plus.ErrCertificate) || refused.SHA256 != s.pin {
				t.Error(err)
			}
		})
	}
}

// Without a certificate the server says yes to the request for TLS and does
// not start it.
func TestServerWithoutTLS(t *testing.T) {
	s := startServer(t, false)
	_, err := plus.Dial(t.Context(), s.address, plus.Config{InsecureAcceptAnyCertificate: true, OpenTimeout: 3 * time.Second})
	var opened *plus.OpenError
	if !errors.As(err, &opened) || opened.Stage != plus.StageTLS {
		t.Fatal(err)
	}
	t.Logf("the error is: %v", err)
}

func TestServerStops(t *testing.T) {
	s := startServer(t, true)
	session, err := plus.Dial(t.Context(), s.address, plus.Config{PinnedSHA256: [][sha256.Size]byte{s.pin}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	docker(t, "kill", s.container)
	select {
	case <-session.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("the session does not end")
	}
	if !errors.Is(session.Err(), plus.ErrDisconnected) {
		t.Error(session.Err())
	}
}
