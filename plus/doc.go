// SPDX-License-Identifier: MIT

// Package plus opens sessions with S7-1200 and S7-1500 CPUs over S7commPlus.
//
// It is experimental: its API and its behaviour may change in any version.
//
// It opens a session: it connects, starts TLS, checks the certificate of the
// CPU, creates the session, keeps it and closes it. In a session it browses:
// Session.Browse gives the names, types and settings of the data blocks and of
// the tags. It reads values of data blocks by these names: Program.Variable finds
// one, and Session.Read reads several, with an outcome for each. It does not
// write values, and does not read tags.
//
// A value that is not of the type that Browse found is an error, and never
// converted. So is one whose description in the CPU is not the same any more
// after it was read. Session.Read says what that does not detect. The values of
// one Read are not of one moment.
//
// What Browse does not understand, or what the CPU refuses, is in its result
// with the reason, in a field Err. It is not guessed and not left out.
//
// TLS is the only kind of session. When the CPU does not start TLS, or sends a
// frame that is protected with a session key, the opening fails with
// ErrTLSNotOffered or ErrSessionKey. Nothing else is tried then: no other kind
// of session, and not classic S7comm.
//
// The certificate of the CPU is checked. Config has a pool of certificate
// authorities, or the digests of the certificates to accept, and Dial fails
// when it has neither. Config.InsecureAcceptAnyCertificate switches the check
// off.
//
// Siemens has published no specification of S7commPlus. This package was
// tested with a test server and with cases for its decoders, both from other
// projects, which share their ancestry, and with recorded replies of CPUs
// that they have published: seven for browsing, whose kind of session is not
// known, and nine for reading, four of them said to be over TLS. It was not
// tested with a CPU, and no recording of a whole TLS session was available. The README says what each part rests on.
package plus
