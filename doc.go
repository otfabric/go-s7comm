// SPDX-License-Identifier: MIT

// Package s7comm is the module root for the Siemens S7 communication library.
//
// Applications import the subpackages, not this package:
//
//   - [github.com/otfabric/go-s7comm/client] — Connect, read/write, discover, probe, SZL, blocks
//   - [github.com/otfabric/go-s7comm/model] — memory areas, addresses, device and connection info
//   - [github.com/otfabric/go-s7comm/wire] — S7 PDU encode/decode and TSAP helpers
//   - [github.com/otfabric/go-s7comm/server] — in-memory S7 server for tests (DB, I, Q, M)
//   - [github.com/otfabric/go-s7comm/project] — offline reader for data blocks, types and tags from TIA Portal exports
//   - [github.com/otfabric/go-s7comm/permit] — offline: which values a program may write by name, from a TIA Portal export
//   - [github.com/otfabric/go-s7comm/twin] — simulated controller made from a project, for tests
//
// Transport uses [github.com/otfabric/go-cotp] (TP0 over TPKT). This module does not
// own TPKT framing.
//
// Docs: README.md, API.md (public API), ERRORS.md (ReadResult / sentinels),
// OBSERVABILITY.md (logging), RELEASE.md (changelog).
package s7comm
