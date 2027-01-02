// SPDX-License-Identifier: MIT

// Package permit decides from an export of TIA Portal which values of data blocks a
// program may write (ADR 0006).
//
//	p, err := permit.Read(fingerprint, []string{"Mixer.Speed", "Mixer.Valve[1].Open"}, files...)
//
// It works offline: it takes the content of files, and knows nothing of a connection, of a
// controller or of a protocol. A Permit sends nothing. It is for a package that writes by
// name, which has to compare what the Permit holds with the controller before each write.
// There is no such package yet.
//
// # What may be written
//
// The rules are those of ADR 0004, and package gen has the same ones from the same code.
// One value of a data block, listed by its full name, when all of this holds:
//
//   - it is a Bool, an integer, a bit string, a Real, LReal, Time or LTime, also as an
//     element of an array or a member of a structure;
//   - nothing in the project restricts it, or anything it lies in;
//   - the export has ProgrammingLanguage "DB" for the data block. Every other word, and
//     none, can be one of a safety program;
//   - nothing in the data block or in a type of it was not understood, no other file says
//     something else of it, and each list of the members of a type is that of the type
//     (an empty one counts as none);
//   - each restriction in it, also of another value, is true or false and no other word;
//   - neither the data block nor a type of it has a Namespace: what its names are in the
//     controller is not known then;
//   - the data block has a number, and says whether its access is optimized;
//   - the data block has the member BindingMarker with the right start values.
//
// All of it is read from the files. No argument of Read states any of it, and there is no
// option that turns one off. One name that cannot be written refuses the whole list.
//
// What this does not show: an export is a text, and nothing in it proves that TIA Portal
// wrote it, or that a controller runs that project. That a value may be written does not
// say that a write is authorized or safe.
//
// # The marker
//
// A data block with values to write has a direct member
//
//	BindingMarker : Array[0..4] of DWord;
//
// whose start values Marker computes and a person enters in TIA Portal. They stand for the
// names and types of the data block and for who may write to it. It should be restricted
// with ExternalWritable, and stay readable.
//
// The marker is made against accidents. It is no signature: everybody can compute it, and
// who can write to the data block can write it. A new one in the project stops no program
// that was built before. One in the controller does, and a download can keep the old one
// there. So stop the older programs before the download, and compare the marker in the
// controller before anything writes again: see Commissioning in ADR 0004.
//
// LayoutMarker, the marker of ADR 0004, is another one, for classic S7comm and package
// gen. A data block with standard access can have both. Read permits neither as a value.
//
// # The fingerprint
//
// The program has to say in its source which permission it was made for: Read takes the
// fingerprint of it. So an export with other names, types, restrictions or another
// classification of the listed data blocks stops the program, and does not give it other
// permissions. Other start values, a comment or another data block stop nothing. Read says
// what the right fingerprint is when nothing else is wrong. The fingerprint and the names
// belong in the source of the program, and not in a configuration. Read cannot see where
// they come from.
//
// # The exact text of the digests
//
// So that another program can compute them. Every digest is a SHA-256, written as 64
// hexadecimal digits in lower case. The text is UTF-8, and LF is one line feed. Words
// and numbers in a line have one blank between them. Numbers are decimal without leading
// zeros, with a minus sign when they are negative. NAME is a name or a type in the
// spelling of the export, without quotation marks: the number of its octets, a colon,
// and the octets, such as 5:Speed.
//
// The digest of the names, s7plus-names/1, is over
//
//	s7plus-names/1 LF
//	block NAME NUMBER ACCESS LF
//	MEMBERS
//
// ACCESS is optimized or standard. MEMBERS is a line for each member, in the order of the
// declaration, BindingMarker too:
//
//	member NAME COUNT LIMITS TYPE LF
//
// COUNT is the number of dimensions, 0 for what is no array. LIMITS are LOW..HIGH for each
// dimension, with a blank between them; without dimensions there are none, and one blank
// less. TYPE is what an element is:
//
//	elementary NAME       a type of one value, such as 4:Real, 3:DTL or 5:HW_IO
//	text NAME LENGTH      6:String or 7:WString; 254 when no length is declared
//	named NAME NAME       a type with a name of its own, and the type of its values
//	system NAME           a type of the controller, such as 9:IEC_TIMER
//	struct DIGEST         a structure or a PLC data type: the digest of its MEMBERS alone
//
// The types have the names that TIA Portal shows, such as Time_Of_Day for TOD. The name of
// a PLC data type, offsets, start values and comments are not in it.
//
// The digest of the policy, s7-write-policy/1, is in ADR 0004, point 8. It has the
// restrictions and the ProgrammingLanguage.
//
// What is in neither digest changes no marker and no fingerprint: Remanence, Version,
// SetPoint, UserVisible, UserDeletable and Offset of a member, the title, author, family
// and version of a data block or type, and of a data block also MemoryReserve,
// DBAccessibleFromOPCUA, DBAccessibleFromWebserver and the dates. A Namespace is not in
// them either, and is refused.
//
// The marker is 16#53375001, and then the first 128 bits, as four double words with the
// highest octet first, of SHA-256 over
//
//	s7plus-marker/1 LF
//	digest of the names LF
//	digest of the policy
//
// The fingerprint is the SHA-256 over
//
//	s7plus-permit/1 LF
//	value NAME LF                                       for each value
//	block DIGEST-OF-THE-NAMES DIGEST-OF-THE-POLICY LF   for each data block
//
// The NAME of a value is Value.Name, such as Mixer.Valve[1].Open, with quotation marks
// around a part that has other characters than letters, digits and _, or begins with a
// digit. Values are sorted by the octets of it, and data blocks by those of their names.
package permit
