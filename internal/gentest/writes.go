// SPDX-License-Identifier: MIT

package gentest

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/internal/gentest/writes"
	"github.com/otfabric/go-s7comm/typed"
)

const markerAt = 82 // the byte of Drive where the marker begins

// driveMarker is written down here, and not worked out: 53374D02, and the first 16
// bytes of printf 's7-marker/2\n440a…3eb5\ne432…08d9' | shasum -a 256. The first digest
// is that of the layout and the second that of the policy. Another program worked out
// the second from its description in ADR 0004.
var driveMarker = [5]uint32{0x53374D02, 0x23DD00D0, 0x80185BE8, 0x0343B162, 0x77C6AB80}

// DriveImage is what a controller has in the data block Drive: every byte 0xA5, so that
// one that changes is seen, and then the marker.
func DriveImage() []byte {
	b := bytes.Repeat([]byte{0xA5}, markerAt)
	for _, w := range driveMarker {
		b = binary.BigEndian.AppendUint32(b, w)
	}
	return b
}

// DriveStart is what a controller has in the data block Drive after a download: the start
// values of gen/testdata/writes/Drive.xml. Hold is five seconds, Name is empty with room for
// six characters, and the rest has none.
func DriveStart() []byte {
	b := DriveImage()
	clear(b[:markerAt])
	copy(b[70:], []byte{0, 0, 0x13, 0x88, 6, 0})
	return b
}

// WriteDrive writes each value that the generated code can write, to a controller with
// DriveImage, and compares every bit of the data block after each one.
func WriteDrive(ctx context.Context, t testing.TB, c *client.Client) {
	t.Helper()
	WriteDriveFrom(ctx, t, c, DriveImage())
}

// WriteDriveFrom is WriteDrive for a controller that begins with other bytes.
func WriteDriveFrom(ctx context.Context, t testing.TB, c *client.Client, image []byte) {
	t.Helper()
	read := func() []byte {
		t.Helper()
		res, err := c.ReadDB(ctx, writes.Drive.Block().Number, 0, len(image))
		return driveReadResult(t, res, err)
	}
	if err := writes.Drive.Block().CheckMarker(ctx, c); err != nil {
		t.Errorf("%v", err)
		return
	}
	if got := read(); !bytes.Equal(got, image) {
		t.Errorf("the controller starts with\n%x, want\n%x", got, image)
		return
	}
	allowed := 0
	wr := typed.NewWriter(c, func(context.Context, typed.Operation) error { allowed++; return nil })
	number := 0
	check := func(name string, outcome typed.Outcome, err error, at int, mask byte, value ...byte) {
		t.Helper()
		number++
		if outcome != typed.OutcomeAcknowledged || err != nil {
			t.Errorf("%s: %s, %v", name, outcome, err)
			return
		}
		for i, b := range value {
			image[at+i] = image[at+i]&^mask | b&mask
		}
		if got := read(); !bytes.Equal(got, image) {
			t.Errorf("%s:\n%x, want\n%x", name, got, image)
		}
	}
	// The places are worked out by hand from the sources, and the bytes from the values.
	o, err := writes.DriveSetpointWritable.Write(ctx, wr, 25.5)
	check("Setpoint", o, err, 0, 0xFF, 0x41, 0xCC, 0, 0)
	o, err = writes.DriveRampWritable.Write(ctx, wr, -1)
	check("Ramp", o, err, 4, 0xFF, 0xBF, 0x80, 0, 0)
	o, err = writes.DriveEnableWritable.Write(ctx, wr, false)
	check("Enable", o, err, 8, 0x01, 0)
	o, err = writes.DriveResetWritable.Write(ctx, wr, true)
	check("Reset", o, err, 8, 0x02, 0x02)
	o, err = writes.DriveResetWritable.Write(ctx, wr, false)
	check("Reset again", o, err, 8, 0x02, 0)
	o, err = writes.DriveAxis_1MaxSpeedWritable.Write(ctx, wr, 3000)
	check("Max. speed", o, err, 34, 0xFF, 0x0B, 0xB8)
	o, err = writes.DriveAxis_1ToolLockedWritable.Write(ctx, wr, false)
	check("Locked", o, err, 37, 0x01, 0)
	o, err = writes.DriveAxis_2TargetWritable.Write(ctx, wr, 1.5)
	check("Target", o, err, 38, 0xFF, 0x3F, 0xF8, 0, 0, 0, 0, 0, 0)
	o, err = writes.DriveAxis_2ToolNumberWritable.Write(ctx, wr, 7)
	check("Number", o, err, 56, 0xFF, 7)
	o, err = writes.DriveGrid_1_Minus1Writable.Write(ctx, wr, -2)
	check("Grid", o, err, 64, 0xFF, 0xFF, 0xFE)
	o, err = writes.DriveHoldWritable.Write(ctx, wr, 5*time.Second)
	check("Hold", o, err, 70, 0xFF, 0, 0, 0x13, 0x88)
	checkDriveAuthorizations(t, number, allowed)

	// What is refused changes nothing.
	for name, test := range map[string]struct {
		wr   *typed.Writer
		v    float32
		want error
	}{
		"NaN":            {wr, float32(math.NaN()), typed.ErrValue},
		"no function":    {typed.NewWriter(c, nil), 1, typed.ErrNotAuthorized},
		"not authorized": {typed.NewWriter(c, func(context.Context, typed.Operation) error { return errors.New("no") }), 1, typed.ErrNotAuthorized},
	} {
		o, err := writes.DriveSetpointWritable.Write(ctx, test.wr, test.v)
		checkDriveRefusal(t, name, o, err, test.want)
	}
	// The program of the PLC, or a project that was loaded, changes the marker. Every
	// other thing stays, also the length.
	if err := c.WriteDB(ctx, writes.Drive.Block().Number, markerAt+19, []byte{0x12}); err != nil {
		t.Errorf("%v", err)
	}
	image[markerAt+19] = 0x12
	if o, err := writes.DriveSetpointWritable.Write(ctx, wr, 2); o != typed.OutcomeNotSent || !errors.Is(err, typed.ErrMarker) {
		t.Errorf("another marker: %s, %v", o, err)
	}
	if got := read(); !bytes.Equal(got, image) {
		t.Errorf("a refused write changed\n%x, want\n%x", got, image)
	}
}

// These checks report failures independently of the connection, so that the
// test harness itself can be tested using synthetic outcomes.
//
// res is nil when the client refuses the read before it sends anything.
func driveReadResult(t testing.TB, res *client.ReadResult, err error) []byte {
	t.Helper()
	if err == nil {
		err = res.Err()
	}
	if err != nil {
		t.Errorf("%v", err)
		return nil
	}
	return res.Data
}

func checkDriveAuthorizations(t testing.TB, number, allowed int) {
	t.Helper()
	if allowed != number {
		t.Errorf("%d writes, and %d were authorized", number, allowed)
	}
}

func checkDriveRefusal(t testing.TB, name string, o typed.Outcome, err, want error) {
	t.Helper()
	if o != typed.OutcomeNotSent || !errors.Is(err, want) {
		t.Errorf("%s: %s, %v", name, o, err)
	}
}
