// SPDX-License-Identifier: MIT

// Package typed reads and writes values of a PLC project by name and as Go types. The code
// that package gen writes uses it:
//
//	speed, err := plc.MotorSpeed.Read(ctx, c) // float32
//	motor, err := plc.Motor.Read(ctx, c)      // plc.MotorDB, all of the data block
//
// Where a value lies was found out from the project when the code was generated.
// Classic S7comm has no names and no types, so nothing here can tell whether the
// controller runs that project. Block.Check compares the one thing that some CPUs
// tell, the length of a data block.
//
// A ReadOnly has no way to write. A Writable is there only for the values that somebody
// listed when the code was generated, and only in a data block that ends with a marker
// of its layout:
//
//	w := typed.NewWriter(c, authorize) // your function, called for each write
//	outcome, err := plc.DriveSetpointWritable.Write(ctx, w, 25.5)
//
// Every write compares the length of the data block and the marker first, and what is
// not known refuses. That shows that the data block carries the marker of the project
// that the code was made from. It does not show that this is still the project of the
// controller: a download can keep the actual values of a data block, and the marker is
// one of them. Then a program from before a change goes on writing, also a value that
// the project has restricted since. So stop the older programs before a download, and
// call Block.CheckMarker of the new code before anything writes again.
//
// It is your
// function that says whether a write may be made, and the program of the PLC with its
// interlocks that keeps the process safe. Nothing here is a safety function.
//
// This package is experimental: its API may change in a minor release. Its writes were
// tried with simulators and not with a controller.
package typed
