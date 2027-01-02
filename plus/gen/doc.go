// SPDX-License-Identifier: MIT

// Package gen writes Go code from a TIA Portal project: a struct for each data block and PLC
// data type, and a typed name for each member of a data block and each PLC tag, to read them
// over S7commPlus with packages plus and plus/typed.
//
//	p, err := project.Read(inputs...)
//	code, err := gen.Generate(p, gen.Options{Package: "plc"})
//	err = os.WriteFile("plc/plc.go", code.Source, 0o644)
//
// It works offline, and the same sources and options give the same code, byte for byte. The
// code has what the project says: names, types, limits of arrays, lengths of texts, and the
// numbers of data blocks. typed.Bind compares that with a CPU. The code cannot say what a CPU
// runs.
//
// The sources can be of data blocks with optimized access: no offset is needed, and none is in
// the code. What cannot be compared with a CPU, or what package plus does not read, gets no
// name: Code.Omitted and a comment at the end of the file say what that is and why. A
// structure with such a member has a name for its other members, a typed.Group, and cannot be
// read as a whole.
//
// The Go names are those of package gen of the root module, which writes code for classic
// S7comm: the same project gives the same names and the same fields.
package gen
