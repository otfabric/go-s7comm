// SPDX-License-Identifier: MIT

package gentest

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"testing"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/gen"
	"github.com/otfabric/go-s7comm/internal/gentest/writes"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/typed"
	"github.com/otfabric/go-s7comm/wire"
)

// serveDrive is serve with the data block that can be written, and its length.
func serveDrive(t *testing.T, config server.Config, image []byte) (*server.Server, *client.Client) {
	t.Helper()
	srv, c := serve(t, config, nil)
	if err := srv.RegisterDB(20, image, server.AreaOptions{}); err != nil {
		t.Fatal(err)
	}
	info, err := wire.EncodeBlockInfoRecord(wire.BlockInfoData{Language: 5, SubBlockType: 0x0A, Number: 20, MC7Size: len(image)})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.SetBlocks([]server.Block{{Type: wire.BlockTypeDB, Number: 20, Info: info}}); err != nil {
		t.Fatal(err)
	}
	return srv, c
}

func TestWriteDrive(t *testing.T) {
	for _, pdu := range []int{240, 960} {
		_, c := serveDrive(t, server.Config{MaxPDUSize: pdu}, DriveImage())
		WriteDrive(t.Context(), t, c)
	}
}

// The comparison sees a controller that does something else than it was told.
func TestWriteDriveFails(t *testing.T) {
	image := DriveImage()
	image[40] ^= 1
	stale := DriveImage()
	stale[markerAt+4] ^= 1
	var srv *server.Server
	for name, test := range map[string]struct {
		image   []byte
		onWrite func(it server.Item, data []byte) byte
	}{
		"another start":  {image, nil},
		"another marker": {stale, nil},
		"another value": {DriveImage(), func(_ server.Item, data []byte) byte {
			data[0] ^= 1
			return wire.RetCodeSuccess
		}},
		"a bit of a neighbour": {DriveImage(), func(server.Item, []byte) byte {
			if err := srv.Write(server.AreaDB, 20, 80, []byte{0xA4}); err != nil {
				t.Error(err)
			}
			return wire.RetCodeSuccess
		}},
		"no write at all": {DriveImage(), func(server.Item, []byte) byte { return wire.RetCodeAccessFault }},
	} {
		var config server.Config
		if test.onWrite != nil {
			config.OnWrite = func(_ context.Context, it server.Item, data []byte) byte { return test.onWrite(it, data) }
		}
		var c *client.Client
		srv, c = serveDrive(t, config, test.image)
		f := &failures{TB: t}
		if WriteDrive(t.Context(), f, c); f.n == 0 {
			t.Errorf("%s is not seen", name)
		}
	}
	_, c := serveDrive(t, server.Config{}, DriveImage())
	_ = c.Close()
	f := &failures{TB: t}
	if WriteDrive(t.Context(), f, c); f.n == 0 {
		t.Error("a closed client is not seen")
	}
}

// revision returns the project in which Setpoint and Ramp changed places: the data
// block has the same length, and the same types in the same order.
func revision(t *testing.T) (*project.Project, *project.Manifest) {
	t.Helper()
	const dir = "../../gen/testdata/writes/"
	file := func(name string, pairs ...string) project.Input {
		b, err := os.ReadFile(dir + name)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(pairs); i += 2 {
			if bytes.Count(b, []byte(pairs[i])) != 1 {
				t.Fatalf("%s has not one %q", name, pairs[i])
			}
			b = bytes.Replace(b, []byte(pairs[i]), []byte(pairs[i+1]), 1)
		}
		return project.Input{Name: name, Data: b}
	}
	p, err := project.Read(file("types.udt"), file("Drive.xml", `Name="Setpoint"`, `Name="X"`, `Name="Ramp"`, `Name="Setpoint"`, `Name="X"`, `Name="Ramp"`))
	if err != nil {
		t.Fatal(err)
	}
	m, err := project.ReadManifest(file("manifest.json", `"Setpoint": "0.0"`, `"X": "0.0"`, `"Ramp": "4.0"`, `"Setpoint": "4.0"`, `"X": "0.0"`, `"Ramp": "0.0"`))
	if err != nil {
		t.Fatal(err)
	}
	return p, m
}

// A controller runs another revision of the project than the code was made from, with
// a data block of the same length. It is the marker that tells them apart.
func TestSameLengthRevision(t *testing.T) {
	p, m := revision(t)
	l, err := p.Layout("Drive", m)
	if err != nil || l.State != project.StateVerified || l.Size != writes.Drive.Block().Size || l.Digest == writes.Drive.Block().Digest {
		t.Fatalf("not another revision of the same length: %+v, %v", l, err)
	}
	words, err := gen.Marker(p, m, "Drive")
	if err != nil {
		t.Fatal(err)
	}
	renewed := DriveImage()[:markerAt]
	for _, w := range words {
		renewed = binary.BigEndian.AppendUint32(renewed, w)
	}
	yes := func(context.Context, typed.Operation) error { return nil }
	for name, image := range map[string][]byte{"renewed": renewed, "missing": append(DriveImage()[:markerAt], make([]byte, 20)...)} {
		srv, c := serveDrive(t, server.Config{}, bytes.Clone(image))
		if err := writes.Drive.Block().Check(t.Context(), c); err != nil {
			t.Fatalf("%s: the length is not the same: %v", name, err)
		}
		if o, err := writes.DriveSetpointWritable.Write(t.Context(), typed.NewWriter(c, yes), 1); o != typed.OutcomeNotSent || !errors.Is(err, typed.ErrMarker) {
			t.Errorf("%s: %s, %v", name, o, err)
		}
		if got, err := srv.Read(server.AreaDB, 20, 0, len(image)); err != nil || !bytes.Equal(got, image) {
			t.Errorf("%s: %x, %v", name, got, err)
		}
	}
	// Nobody renewed the marker of the new revision. Code cannot be made from it,
	if code, err := gen.Generate(p, m, gen.Options{Writable: []string{"Drive.Setpoint"}}); code != nil || !errors.Is(err, gen.ErrNotWritable) {
		t.Errorf("code from a project with a stale marker: %v", err)
	}
	// and code that was there before cannot see it: LIMITATIONS.md and ADR 0004 say so.
	// This is here so that nobody takes it for something that is prevented.
	_, c := serveDrive(t, server.Config{}, DriveImage())
	if o, err := writes.DriveSetpointWritable.Write(t.Context(), typed.NewWriter(c, yes), 1); o != typed.OutcomeAcknowledged || err != nil {
		t.Errorf("a stale marker is seen now: change what the documents say. %s, %v", o, err)
	}
}

// Exercise the comparison's error paths with synthetic results, without a
// network connection or any mutation of a controller.
func TestDriveAssertionFailures(t *testing.T) {
	cause := errors.New("test refusal")
	f := &failures{TB: t}
	if got := driveReadResult(f, []byte{1}, nil); !bytes.Equal(got, []byte{1}) || f.n != 0 {
		t.Errorf("successful read: %v, %d errors", got, f.n)
	}
	checkDriveAuthorizations(f, 2, 2)
	if f.n != 0 {
		t.Errorf("matching authorization count: %d errors", f.n)
	}
	if got := driveReadResult(f, []byte{1}, cause); got != nil || f.n != 1 {
		t.Errorf("failed read: %v, %d errors", got, f.n)
	}
	checkDriveAuthorizations(f, 2, 1)
	if f.n != 2 {
		t.Errorf("authorization count: %d errors", f.n)
	}
	checkDriveRefusal(f, "test", typed.OutcomeNotSent, errors.New("wrong reason"), cause)
	if f.n != 3 {
		t.Errorf("refusal reason: %d errors", f.n)
	}
	checkDriveRefusal(f, "test", typed.OutcomeUnknown, cause, cause)
	if f.n != 4 {
		t.Errorf("refusal outcome: %d errors", f.n)
	}
	checkDriveRefusal(f, "test", typed.OutcomeNotSent, cause, cause)
	if f.n != 4 {
		t.Errorf("expected refusal: %d errors", f.n)
	}
}
