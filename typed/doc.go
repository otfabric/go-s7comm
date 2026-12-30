// SPDX-License-Identifier: MIT

// Package typed reads values of a PLC project by name and as Go types. The code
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
// This package only reads. It is experimental: its API may change in a minor
// release.
package typed
