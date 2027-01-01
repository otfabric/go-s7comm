// SPDX-License-Identifier: MIT

package gentest

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"regexp"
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
		_, c = serveDrive(t, server.Config{MaxPDUSize: pdu}, DriveStart())
		WriteDriveFrom(t.Context(), t, c, DriveStart())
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

// The project forbids writes to a value, and nothing else changes: the length and every
// place stay. Code from before still has a name to write that value with, and the
// renewed marker is what stops it.
func TestRestrictionRevision(t *testing.T) {
	const dir, setpoint = "../../gen/testdata/writes/", `<Member Name="Setpoint" Datatype="Real" `
	file := func(name string) project.Input {
		b, err := os.ReadFile(dir + name)
		if err != nil {
			t.Fatal(err)
		}
		return project.Input{Name: name, Data: b}
	}
	drive := file("Drive.xml")
	if bytes.Count(drive.Data, []byte(setpoint)) != 1 {
		t.Fatal("no Setpoint")
	}
	drive.Data = bytes.Replace(drive.Data, []byte(setpoint), []byte(setpoint+`ExternalWritable="false" `), 1)
	p, err := project.Read(file("types.udt"), drive)
	if err != nil {
		t.Fatal(err)
	}
	m, err := project.ReadManifest(file("manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	old := writes.Drive.Block()
	if l, err := p.Layout("Drive", m); err != nil || l.Digest != old.Digest || l.Size != old.Size {
		t.Fatalf("another layout: %+v, %v", l, err)
	}
	words, err := gen.Marker(p, m, "Drive")
	if err != nil {
		t.Fatal(err)
	}
	image := DriveImage()[:markerAt]
	for _, w := range words {
		image = binary.BigEndian.AppendUint32(image, w)
	}
	srv, c := serveDrive(t, server.Config{}, bytes.Clone(image))
	if err := old.Check(t.Context(), c); err != nil {
		t.Fatalf("the length is not the same: %v", err)
	}
	wr := typed.NewWriter(c, func(context.Context, typed.Operation) error { return nil })
	for name, write := range map[string]func() (typed.Outcome, error){
		"the value":                func() (typed.Outcome, error) { return writes.DriveSetpointWritable.Write(t.Context(), wr, 1) },
		"one without restrictions": func() (typed.Outcome, error) { return writes.DriveRampWritable.Write(t.Context(), wr, 1) },
	} {
		if o, err := write(); o != typed.OutcomeNotSent || !errors.Is(err, typed.ErrMarker) {
			t.Errorf("%s: %s, %v", name, o, err)
		}
	}
	if got, err := srv.Read(server.AreaDB, 20, 0, len(image)); err != nil || !bytes.Equal(got, image) {
		t.Errorf("%x, %v", got, err)
	}
	// Reads do not need the marker.
	if _, err := writes.DriveRamp.Read(t.Context(), c); err != nil {
		t.Error(err)
	}
}

// A LIMIT, and nothing that is prevented: LIMITATIONS.md and ADR 0004 say so.
//
// Here everybody did what the documents ask for. The project was changed, somebody
// entered the new marker in it, and new code can be made from it. But the download kept
// the actual values of the data block, so the controller still has the marker from
// before. Siemens documents that a download in RUN does so for every value when the
// structure is the same, and one in STOP for retentive values. The bytes of the
// server stand for such a controller: no CPU took part, and nothing here shows what one
// does.
//
// New code is refused then. A program from before finds its marker and the right length,
// and writes: the value that the project has restricted since, or to the place where
// another value is now.
func TestWriteLimitationControllerKeptItsMarker(t *testing.T) {
	const dir, setpoint = "../../gen/testdata/writes/", `<Member Name="Setpoint" Datatype="Real" `
	replace := func(b []byte, pairs ...string) []byte {
		t.Helper()
		for i := 0; i < len(pairs); i += 2 {
			if bytes.Count(b, []byte(pairs[i])) != 1 {
				t.Fatalf("there is not one %q", pairs[i])
			}
			b = bytes.Replace(b, []byte(pairs[i]), []byte(pairs[i+1]), 1)
		}
		return b
	}
	for name, change := range map[string]struct {
		drive, manifest []string
	}{
		"a new restriction": {drive: []string{setpoint, setpoint + `ExternalWritable="false" `}},
		// Whether a CPU can keep its values when two members change places is not known.
		"two values changed places": {
			drive:    []string{`Name="Setpoint"`, `Name="X"`, `Name="Ramp"`, `Name="Setpoint"`, `Name="X"`, `Name="Ramp"`},
			manifest: []string{`"Setpoint": "0.0"`, `"X": "0.0"`, `"Ramp": "4.0"`, `"Setpoint": "4.0"`, `"X": "0.0"`, `"Ramp": "0.0"`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			file := func(name string, pairs ...string) project.Input {
				b, err := os.ReadFile(dir + name)
				if err != nil {
					t.Fatal(err)
				}
				return project.Input{Name: name, Data: replace(b, pairs...)}
			}
			types, drive := file("types.udt"), file("Drive.xml", change.drive...)
			m, err := project.ReadManifest(file("manifest.json", change.manifest...))
			if err != nil {
				t.Fatal(err)
			}
			p, err := project.Read(types, drive)
			if err != nil {
				t.Fatal(err)
			}
			words, err := gen.Marker(p, m, "Drive")
			if err != nil || words == driveMarker {
				t.Fatalf("the marker of the project did not change: %x, %v", words, err)
			}
			// A person enters the new marker in the project.
			for i, w := range words {
				if w != driveMarker[i] {
					drive.Data = replace(drive.Data, fmt.Sprintf("16#%08X", driveMarker[i]), fmt.Sprintf("16#%08X", w))
				}
			}
			if p, err = project.Read(types, drive); err != nil {
				t.Fatal(err)
			}
			code, err := gen.Generate(p, m, gen.Options{Writable: []string{"Drive.Enable"}})
			if err != nil {
				t.Fatalf("no new code, so the project is not in order: %v", err)
			}

			// The download kept the actual values, the marker among them.
			image := DriveImage()
			srv, c := serveDrive(t, server.Config{}, bytes.Clone(image))

			// New code refuses, and CheckMarker of new code is how a person sees it.
			l, err := p.Layout("Drive", m)
			policy := regexp.MustCompile(`Policy: +"([0-9a-f]{64})"`).FindSubmatch(code.Source)
			if err != nil || policy == nil {
				t.Fatalf("no digests: %v", err)
			}
			next := writes.Drive.Block()
			next.Digest, next.Policy = l.Digest, string(policy[1])
			if err := next.CheckMarker(t.Context(), c); !errors.Is(err, typed.ErrMarker) {
				t.Errorf("new code takes the marker from before: %v", err)
			}

			// The program from before writes.
			wr := typed.NewWriter(c, func(context.Context, typed.Operation) error { return nil })
			if o, err := writes.DriveSetpointWritable.Write(t.Context(), wr, 1); o != typed.OutcomeAcknowledged || err != nil {
				t.Errorf("this limit is gone: change what the documents say. %s, %v", o, err)
			}
			copy(image, []byte{0x3F, 0x80, 0, 0})
			if got, err := srv.Read(server.AreaDB, 20, 0, len(image)); err != nil || !bytes.Equal(got, image) {
				t.Errorf("%x, %v", got, err)
			}
		})
	}
}

// A client that may not read refuses a read without a result. The harness reported a
// failure for it by a panic.
func TestDriveReadWithoutResult(t *testing.T) {
	c := client.New("127.0.0.1", client.WithAllowedJobs(wire.FuncWriteVar))
	res, err := c.ReadDB(t.Context(), 20, 0, 4)
	if res != nil || err == nil {
		t.Fatalf("a result, so this shows nothing: %+v, %v", res, err)
	}
	f := &failures{TB: t}
	if got := driveReadResult(f, res, err); got != nil || f.n != 1 {
		t.Errorf("refused: %v, %d errors", got, f.n)
	}
	if got := driveReadResult(f, nil, nil); got != nil || f.n != 2 {
		t.Errorf("neither a result nor an error: %v, %d errors", got, f.n)
	}
}

// Exercise the comparison's error paths with synthetic results, without a
// network connection or any mutation of a controller.
func TestDriveAssertionFailures(t *testing.T) {
	cause := errors.New("test refusal")
	f := &failures{TB: t}
	good := &client.ReadResult{Status: client.ReadStatusSuccess, Data: []byte{1}}
	if got := driveReadResult(f, good, nil); !bytes.Equal(got, []byte{1}) || f.n != 0 {
		t.Errorf("successful read: %v, %d errors", got, f.n)
	}
	checkDriveAuthorizations(f, 2, 2)
	if f.n != 0 {
		t.Errorf("matching authorization count: %d errors", f.n)
	}
	if got := driveReadResult(f, good, cause); got != nil || f.n != 1 {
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
