// SPDX-License-Identifier: MIT

// Package twin makes a simulated controller from a Siemens project, for tests of programs
// that talk to one. It is a simulator made from a project and no PLC runtime: it runs no
// PLC program, has no timing of a CPU, and does not do what PLCSIM does. A program that
// works with it fits the export that it was made from. That says nothing about a plant.
//
//	p, err := project.Read(inputs...)
//	t, err := twin.New(p, manifest, twin.Options{})
//	defer t.Close(ctx)
//	err = t.Server().ListenAndServe(ctx, "127.0.0.1:1102")
//
// Any S7 client can then connect to it.
//
// # What it has
//
// Each data block with a layout and a number, with the start values of the project as
// bytes, and the areas I, Q, M, T and C as far as the PLC tags reach. A data block with
// optimized access has no layout, so it is not there. [Report].Omitted lists what was left
// out, with the reason, as generated code does, and [Report].Limited what is there with less
// than the project says. What package project itself could not read is in
// [project.Project].Issues.
//
// A start value that is not understood makes no twin: [New] returns [ErrIncomplete] with
// the whole list. With [Options].ZeroUnknown the bytes are zero, and [Report].Unused has
// the list. A member that the export gives no start value has the default of its type. Two
// pages of Siemens together say which that is: see API.md.
//
// # Families
//
// The simulated controller does what is recorded of the CPU family in the manifest, and
// nothing by likeness with another one. Only S7-300 CPUs are recorded telling the length of
// a data block, listing them and counting them. The writes of generated code need that length, so they work with a twin of
// that family, and with another one only when [Options].BlockLengths says so. A write that
// works with a twin is no evidence that a real controller accepts it.
//
// What the package cannot do, and what is not known, is in LIMITATIONS.md.
//
// This package is experimental: its API may change in a minor release.
package twin
