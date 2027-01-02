// SPDX-License-Identifier: MIT

// Package typed reads values of a TIA Portal project from an S7-1200 or S7-1500 by name
// and as Go types, with package plus. The code that package plus/gen writes uses it:
//
//	program, err := session.Browse(ctx)
//	bound, err := typed.Bind(program, plc.MotorSpeed, plc.MotorLimits)
//	values, err := bound.Read(ctx, session)
//	speed, err := plc.MotorSpeed.From(values)   // float32
//	limits, err := plc.MotorLimits.From(values) // plc.MotorDBLimits, a Go struct
//
// The compiler finds a name that is not in the project and a value that is used as another
// type. Bind compares what the project says about these names with what the CPU lists: the
// number of the data block, and of each member the name, the data type, the limits of an array
// and the length of a text. What does not fit is an error, and so is what cannot be compared.
//
// That the names fit does not show that the CPU runs the project. A CPU does not send the
// names of PLC data types, so another type with the same members fits. Session.Read and the
// other functions of package plus look again after each value, and give plus.ErrStale when
// the CPU describes a variable otherwise than before: then browse and bind again.
//
// A part of an array or a structure has a name from Part:
//
//	speed := typed.Part(plc.MotorAxis, func(a *[2]plc.UTAxis) *float32 { return &a[1].Speed })
//
// Nothing in this package writes, and it sends nothing by itself: every request is one of
// plus.Session. Its evidence is that of package plus, and no CPU was tried here.
package typed
