//go:build interop

// SPDX-License-Identifier: MIT

package testserver

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// Docker runs a command of docker and returns what it wrote.
func Docker(t *testing.T, args ...string) string {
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

func image(t *testing.T, dir string) string {
	t.Helper()
	imageOnce.Do(func() { imageOnce.id = Docker(t, "build", "-q", dir) })
	if imageOnce.id == "" {
		t.Fatal("the image was not built")
	}
	return imageOnce.id
}

// Server is a running server.
type Server struct {
	Container string
	Address   string
	// Certificate is that of the server, as PEM. Roots has it, and Pin is its digest.
	Certificate string
	Roots       *x509.CertPool
	Pin         [sha256.Size]byte
}

// Start runs a server of its own for t, on a free port of loopback. dir is the
// directory plus/interop/testdata/python, and env has more variables for the
// server, as NAME=value.
func Start(t *testing.T, dir string, withTLS bool, env ...string) *Server {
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
	s := &Server{}
	if withTLS {
		var key string
		s.Certificate, key, s.Roots, s.Pin = newCertificate(t)
		args = append(args, "-e", "S7PLUS_CERT="+s.Certificate, "-e", "S7PLUS_KEY="+key)
	}
	s.Container = Docker(t, append(args, image(t, dir))...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of the server:\n%s", s.Log(t))
		}
		Docker(t, "rm", "-f", s.Container)
	})
	s.Address = Docker(t, "port", s.Container, "1102/tcp")
	for start := time.Now(); !strings.Contains(s.Log(t), "ready"); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("the server does not start")
		}
	}
	return s
}

// Log returns what the server wrote.
func (s *Server) Log(t *testing.T) string { return Docker(t, "logs", s.Container) }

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
