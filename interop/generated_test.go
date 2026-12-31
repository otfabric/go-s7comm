//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/internal/gentest"
)

// TestSnapInteropGenerated reads the data blocks of s7-ground-truth with generated
// code from servers that others wrote. The servers get the bytes that the ground
// truth has, so neither the bytes nor the server is of this module. What the servers
// do not know is a type: this shows that the reads ask for the right places, and that
// the values come out of the bytes.
func TestSnapInteropGenerated(t *testing.T) {
	h := newHarness(t)
	if !h.managed {
		t.Skip("needs servers started with the fixture that this test writes")
	}
	current, old := gentest.Blocks(t, "..")
	for name, blocks := range map[string][]gentest.Block{"s7-1500": current, "s7-300": old} {
		areas := make([]map[string]any, 0, len(blocks))
		for _, b := range blocks {
			areas = append(areas, map[string]any{
				"type": "db", "number": b.Block.Number, "size": len(b.Image), "access": "read-only", "dataBase64": base64.StdEncoding.EncodeToString(b.Image),
			})
		}
		serveAreas(t, h, name, areas)
		for _, srv := range h.servers {
			t.Run(name+"/"+srv.Name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				c := newClient("127.0.0.1", srv.HostPort, 0, 1)
				if err := c.Connect(ctx); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = c.Close() }()
				values := 0
				for _, b := range blocks {
					b.Compare(ctx, t, c)
					values += b.Values
				}
				t.Logf("%d values of %d data blocks", values, len(blocks))
			})
		}
	}
}

// serveAreas starts the servers with a fixture that has these areas and no other.
func serveAreas(t *testing.T, h *harness, name string, areas []map[string]any) {
	t.Helper()
	h.fixturesDir = t.TempDir()
	h.restartWithFixture(t, writeFixture(t, h.fixturesDir, name, areas, []map[string]any{}))
}

// writeFixture writes a compiled fixture with these areas and expectations into a
// directory, and returns the name of the file.
func writeFixture(t *testing.T, dir, name string, areas, expectations []map[string]any) string {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", "fixtures", "large-read.compiled.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(fixture, &doc); err != nil {
		t.Fatal(err)
	}
	doc["id"], doc["areas"], doc["expectations"] = "generated-"+name, areas, expectations
	if fixture, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	file := name + ".compiled.json"
	if err := os.WriteFile(filepath.Join(dir, file), fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// TestSnapInteropGeneratedWrites writes with generated code to servers that others
// wrote, and compares every bit of the data block after each write. It shows places,
// bytes and refusals. It does not show what a CPU does.
func TestSnapInteropGeneratedWrites(t *testing.T) {
	h := newHarness(t)
	if !h.managed {
		t.Skip("needs servers started with the fixture that this test writes")
	}
	image := gentest.DriveImage()
	serveAreas(t, h, "writes", []map[string]any{{
		"type": "db", "number": 20, "size": len(image), "access": "read-write", "dataBase64": base64.StdEncoding.EncodeToString(image),
	}})
	for _, srv := range h.servers {
		t.Run(srv.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			c := newClient("127.0.0.1", srv.HostPort, 0, 1)
			if err := c.Connect(ctx); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			gentest.WriteDrive(ctx, t, c)
		})
	}
}
