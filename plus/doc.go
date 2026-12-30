// SPDX-License-Identifier: MIT

// Package plus opens sessions with S7-1200 and S7-1500 CPUs over S7commPlus.
//
// It is experimental: its API and its behaviour may change in any version.
//
// It has the session only: it connects, starts TLS, checks the certificate of
// the CPU, creates the session, keeps it and closes it. It does not browse,
// read or write.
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
// projects. It was not tested with a CPU, and no recorded TLS session of a CPU
// was available. The README says what each part rests on.
package plus
