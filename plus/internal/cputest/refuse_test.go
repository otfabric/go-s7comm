// SPDX-License-Identifier: MIT

package cputest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
	"github.com/otfabric/go-s7comm/project"
)

// failing keeps what a test would fail with.
type failing struct {
	testing.TB
	said []string
}

func (f *failing) Helper() {}
func (f *failing) Errorf(format string, args ...any) {
	f.said = append(f.said, fmt.Sprintf(format, args...))
}
func (f *failing) Fatalf(format string, args ...any) { f.Errorf(format, args...) }

// The CPU fails the test for what it does not know and for a request that does not read.
func TestFailsTheTest(t *testing.T) {
	f := &failing{TB: t}
	p := New(f, &project.Project{})
	if got, _ := p.value("Variant", 0); got != "" {
		t.Error(got)
	}
	closed(f, nil)
	closed(f, io.EOF)
	message := append([]byte{0x31, 0, 0, byte(wire.FuncSetMultiVariables >> 8), byte(wire.FuncSetMultiVariables & 0xFF)}, make([]byte, 20)...)
	c := &conn{p: p, in: wire.NewReader(bytes.NewReader(bytes.Join(wire.Frames(wire.Version1, message, 0xFFFF), nil)), 1<<20), last: wire.FuncExplore}
	if _, err := c.read(); err != nil {
		t.Fatal(err)
	}
	if len(f.said) != 3 || !strings.Contains(f.said[0], "no value for the type Variant") || !strings.Contains(f.said[1], "the session: EOF") || !strings.Contains(f.said[2], "does not read") {
		t.Errorf("%q", f.said)
	}
	if (&Block{Name: "a"}).object() == (&Block{Name: "a", Number: 1}).object() {
		t.Error("no number, and 1, are the same")
	}
	defer func() {
		if recover() == nil {
			t.Error("no panic")
		}
	}()
	must(io.EOF)
}

// A client that goes away, or that does not take the certificate, ends the session.
func TestClientGoesAway(t *testing.T) {
	p := New(t, &project.Project{})
	(&conn{p: p, in: wire.NewReader(bytes.NewReader(nil), 1<<20)}).serve(nil)
	client, server := net.Pipe()
	var wg sync.WaitGroup
	wg.Go(func() { p.accept(server) })
	if _, err := plus.Open(t.Context(), client, plus.Config{PinnedSHA256: [][sha256.Size]byte{{1}}}); !errors.Is(err, plus.ErrCertificate) {
		t.Error(err)
	}
	wg.Wait()

	client, server = net.Pipe()
	wg.Go(func() {
		iso, err := cotp.Accept(context.Background(), server, cotp.ServerConfig{LocalSelector: []byte("SIMATIC-ROOT-HMI"), MaxTPDULength: 1024})
		must(err)
		s := &stream{Conn: iso}
		if err := errors.Join(s.SetDeadline(time.Time{}), s.SetReadDeadline(time.Time{}), s.SetWriteDeadline(time.Time{})); err != nil {
			t.Error(err)
		}
		_ = s.Close()
		if _, err := s.Read(make([]byte, 1)); err == nil {
			t.Error("read from a closed connection")
		}
		if _, err := s.Write([]byte{1}); err == nil {
			t.Error("written to a closed connection")
		}
	})
	if _, err := plus.Open(t.Context(), client, plus.Config{PinnedSHA256: [][sha256.Size]byte{{1}}}); err == nil {
		t.Error("a session")
	}
	wg.Wait()
}
