// SPDX-License-Identifier: MIT

// Package gen writes Go code from a Siemens PLC project: a structure for each data
// block and PLC data type, and a typed name for each data block, each of its members
// and each PLC tag. So the compiler finds a name or a type that is not there.
//
//	p, err := project.Read(inputs...)
//	code, err := gen.Generate(p, manifest, gen.Options{Package: "plc"})
//	err = os.WriteFile("plc/plc.go", code.Source, 0o644)
//
// A program then says
//
//	speed, err := plc.MotorSpeed.Read(ctx, c) // c is a *client.Client
//
// It works offline, and the same sources and options give the same code, byte for
// byte. Every offset in the code is the one that project.Layout has; none is worked
// out here. What has no known place gets no name that could be read, and Code.Omitted
// and a comment at the end of the file say what that is and why.
//
// Every name can be read and not written. Options.Writable lists the values that get a
// second name, to write with. Each needs offsets that are verified, no restriction in
// the project on it or on anything it lies in, the word of an export in XML that its data
// block is no part of a safety program, and a marker of the layout and its restrictions at the end of
// its data block, whose start values come from Marker. What does not have all of this is
// an error. That a value is there says nothing about whether a write is permitted or
// safe: see package typed.
//
// A new marker in the project stops no program that was built before. One in the
// controller does, and a download can keep the old one there: Siemens describes that for
// a download in RUN when the structure is the same, and for retentive values in STOP. So stop the older programs before the download, and compare the marker in the
// controller with the one of the project before anything writes again: see
// typed.Block.CheckMarker, and Commissioning in ADR 0004.
//
// The code says how the offsets of a data
// block are known, and carries the digest of its mapping. It cannot say what a
// controller runs.
//
// This package is experimental: its API and the code that it writes may change in a
// minor release.
package gen
