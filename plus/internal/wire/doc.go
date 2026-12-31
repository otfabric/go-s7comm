// SPDX-License-Identifier: MIT

// Package wire has the S7commPlus encoding that sessions, browsing and reads need:
// integers of variable length, frames and their reassembly, headers, system
// events, the reply that opens a session, objects and the types in them, and values.
//
// Siemens has published no specification. The layouts are facts read from
// public implementations, which go back largely to one origin (the README of
// module plus names them, and what each result rests on). What no source
// settles is refused, not guessed.
//
// Every decoder reads untrusted input: it checks each length against the
// octets that are there before it uses it, allocates no more than the input
// justifies, and does not recurse.
package wire
