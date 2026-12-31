// SPDX-License-Identifier: MIT

package gentest

import (
	"bytes"
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/server"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// serve starts a simulator with data blocks, and returns a client of it.
func serve(t *testing.T, config server.Config, blocks []Block) (*server.Server, *client.Client) {
	t.Helper()
	srv, err := server.New(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range blocks {
		if err := srv.RegisterDB(b.Block.Number, bytes.Clone(b.Image), server.AreaOptions{ReadOnly: true}); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), ln) }()
	c := client.New("127.0.0.1", client.WithPort(ln.Addr().(*net.TCPAddr).Port), client.WithRackSlot(0, 1), client.WithTimeout(time.Minute))
	t.Cleanup(func() {
		_ = c.Close()
		_ = srv.Close()
		if err := <-done; !errors.Is(err, server.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	})
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	return srv, c
}

// Export of the engineering, model, generated code, simulator with the bytes of the
// project: every value that s7-ground-truth has for a data block with a layout comes
// out, over TCP, with one request for a block and with many.
func TestTruth(t *testing.T) {
	for _, pdu := range []int{240, 960} {
		blocks, values := 0, 0
		current, old := Blocks(t, "../..")
		for _, set := range [][]Block{current, old} {
			_, c := serve(t, server.Config{MaxPDUSize: pdu}, set)
			for _, b := range set {
				b.Compare(t.Context(), t, c)
				blocks, values = blocks+1, values+b.Values
			}
		}
		if blocks != 25 || values != 533 {
			t.Errorf("%d values in %d data blocks compared", values, blocks)
		}
	}
}

// failures counts the errors of a comparison that has to fail.
type failures struct {
	testing.TB
	n int
}

func (*failures) Helper()                 {}
func (f *failures) Errorf(string, ...any) { f.n++ }

// The comparison sees one wrong bit, a wrong block and a missing one.
func TestCompareFails(t *testing.T) {
	current, _ := Blocks(t, "../..")
	b := current[0]
	image := b.Image
	for name, tc := range map[string]struct {
		change func()
		want   int
	}{
		"nothing":     {func() {}, 0},
		"a bit":       {func() { b.Image[36] ^= 0x10 }, 1},
		"an integer":  {func() { b.Image[1]++ }, 1},
		"a real":      {func() { b.Image[7]++ }, 1},
		"a short one": {func() { b.Image = b.Image[:36] }, 1},
		"another path": {func() {
			b.leaves[0].Path, b.leaves[1].Path, b.leaves[2].Path = "Read_only.x", "Read_only.int1[x]", "Read_only.int1[1]"
		}, 3},
	} {
		b = current[0]
		b.Image, b.leaves = bytes.Clone(image), append([]leaf(nil), b.leaves...)
		tc.change()
		_, c := serve(t, server.Config{}, []Block{b})
		f := &failures{TB: t}
		b.Compare(context.Background(), f, c)
		if f.n != tc.want {
			t.Errorf("%s: %d errors, want %d", name, f.n, tc.want)
		}
	}
	if sameFloat(reflect.ValueOf(1), "1") || sameFloat(reflect.ValueOf(1.5), "x") {
		t.Error("sameFloat")
	}
}
