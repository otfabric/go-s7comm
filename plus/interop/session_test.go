//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
)

const device = "1;6ES7 512-1DK01-0AB0 ;V2.9" // as in testdata/python/serve.py

// startServer runs a server of its own for t. env has more variables for it, as
// NAME=value.
func startServer(t *testing.T, withTLS bool, env ...string) *testserver.Server {
	t.Helper()
	return testserver.Start(t, "testdata/python", withTLS, env...)
}

// pinned accepts the certificate of s, and has a limit for opening that is not reached, on
// a slow machine either.
func pinned(s *testserver.Server) plus.Config {
	return plus.Config{PinnedSHA256: [][sha256.Size]byte{s.Pin}, OpenTimeout: time.Minute}
}

func TestSession(t *testing.T) {
	s := startServer(t, true)
	pinned := pinned(s)
	for name, cfg := range map[string]plus.Config{
		"CA":  {RootCAs: s.Roots, OpenTimeout: time.Minute},
		"pin": pinned,
		"any": {InsecureAcceptAnyCertificate: true, OpenTimeout: time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			session, err := plus.Dial(t.Context(), s.Address, cfg)
			if err != nil {
				t.Fatal(err)
			}
			info := session.Info()
			if info.Device != device || info.TLSVersion != tls.VersionTLS13 || sha256.Sum256(info.Certificate.Raw) != s.Pin {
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
				session, err := plus.Dial(t.Context(), s.Address, pinned)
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
		"another name": {RootCAs: s.Roots, ServerName: "192.0.2.1"},
		"another pin":  {PinnedSHA256: [][sha256.Size]byte{sha256.Sum256(nil)}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg.OpenTimeout = time.Minute
			_, err := plus.Dial(t.Context(), s.Address, cfg)
			var refused *plus.CertificateError
			if !errors.As(err, &refused) || !errors.Is(err, plus.ErrCertificate) || refused.SHA256 != s.Pin {
				t.Error(err)
			}
		})
	}
}

// Without a certificate the server says yes to the request for TLS and does
// not start it.
func TestServerWithoutTLS(t *testing.T) {
	s := startServer(t, false)
	_, err := plus.Dial(t.Context(), s.Address, plus.Config{InsecureAcceptAnyCertificate: true, OpenTimeout: time.Minute})
	var opened *plus.OpenError
	if !errors.As(err, &opened) || opened.Stage != plus.StageTLS {
		t.Fatal(err)
	}
	t.Logf("the error is: %v", err)
}

func TestServerStops(t *testing.T) {
	s := startServer(t, true)
	session, err := plus.Dial(t.Context(), s.Address, pinned(s))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	testserver.Docker(t, "kill", s.Container)
	select {
	case <-session.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("the session does not end")
	}
	if !errors.Is(session.Err(), plus.ErrDisconnected) {
		t.Error(session.Err())
	}
}
