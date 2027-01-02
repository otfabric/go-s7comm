// SPDX-License-Identifier: MIT

// Package plus opens sessions with S7-1200 and S7-1500 CPUs over S7commPlus.
//
// It is tested against reference implementations and recorded protocol traffic, and not
// with a physical CPU yet. The section Compatibility of its README has what was verified
// for each CPU and each function. Before v1.0.0, a new minor version may change the API.
//
// It opens a session: it connects, starts TLS, checks the certificate of the
// CPU, creates the session, keeps it and closes it. In a session it browses:
// Session.Browse gives the names, types and settings of the data blocks and of
// the tags. It reads values of data blocks and of tags by these names: Program.Variable
// finds one, and Session.Read reads several, with an outcome for each. It does not
// write values. No request that it can send changes the program or its values.
//
// A structure, a DTL and most arrays are read by their members and elements, and put
// together: Variable.Parts has them. They are not of one moment.
//
// A value that is not of the type that Browse found is an error, and is not
// converted. After the values, Read asks for the names and types again, and drops
// a value whose description is not the same any more. That is a best-effort
// consistency check, and no guarantee that the program is the same: Session.Read
// says what it misses. The values of one Read are not of one moment.
//
// Session.Access gives the access level that the CPU advertises. That is about
// authorization in the CPU, and apart from the certificate and the connection, which
// are in Session.Info. This package does not log in, and has no option for a
// password. When the CPU refuses, gives nothing good beside it, and advertises a level
// that needs a login, ErrAuthenticationRequired is beside the refusal. Nothing else is
// tried then.
//
// A Program is what the CPU listed. Program.ListedBlocks and Program.ListedTags say
// whether all of that is known. Nothing says what the CPU did not list.
//
// Session.Poll reads variables at an interval: a value that changes and changes back
// between two rounds is not seen. The README says how many requests a round takes.
//
// Session.Subscribe has the CPU send values when they change. A gap in what came, and
// what a slow program lost, is told. Each value waits until the CPU has described its
// variable again, as in Read: see Subscription.Next.
//
// What the CPU refuses, and what Browse does not understand, is in its result
// with the reason, in a field Err.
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
// Siemens has published no specification of S7commPlus, and no recording of a whole
// TLS session was available.
// Its decoders were tested with single recorded replies of CPUs, by the word of
// the projects that published them: seven for browsing, whose kind of session is
// not known, and nine for reading, four of them said to be over TLS, and two with an
// access level, both in sessions with a session key. It interoperates with a
// simulator, the test server of one of these projects, which share their ancestry.
// The README says what each part rests on, and how to report what a real CPU did.
package plus
