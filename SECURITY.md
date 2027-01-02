# Security Policy

## Reporting a Vulnerability

If you discover a security vulnerability in `go-s7comm`, or in its module [plus](plus/README.md) (`github.com/otfabric/go-s7comm/plus`), please report it responsibly.

**Do not open a public GitHub issue for security vulnerabilities.**

Instead, please email **security@otfabric.io**, or open a private advisory on GitHub (the [Security](https://github.com/otfabric/go-s7comm/security) tab → **Advisories** → **Report a vulnerability**), with:

- A description of the vulnerability
- Steps to reproduce the issue, ideally a minimal program or test
- The affected version(s), and which module: go-s7comm has the tags `vX.Y.Z`, plus the tags `plus/vX.Y.Z`
- Any potential impact you've identified

We will acknowledge your report within 48 hours and aim to provide a fix or mitigation within 7 days for critical issues.

## Supported Versions

| Version | Supported |
|---------|-----------|
| Latest release | Yes |
| Older releases | Best effort |

This holds for each of the two modules. A fix for module `plus` comes with its next version. Before v1.0.0 a new minor version of it may change the API.

Reports of what a real controller did with module `plus` are [no vulnerability reports](plus/README.md#reports-from-a-controller), and are public: do not send passwords, keys, recordings of a login or contents of a project there.

## Security Considerations

### S7comm Has No Built-In Security

Classic S7comm runs over ISO-on-TCP (port 102) with no authentication and no encryption: anyone who can reach a PLC can read and write its memory, and anyone on the path can read or alter the traffic. go-s7comm implements this classic protocol only; it has no TLS and does not send passwords. S7commPlus over TLS is a module of its own, [plus](plus/README.md): it checks the certificate of the CPU unless `InsecureAcceptAnyCertificate` is set, and never falls back to a session without TLS.

- **Keep S7 traffic on isolated, trusted networks**; never expose port 102 to the Internet. Use a VPN or secured gateway across untrusted networks
- **Writes act on a running process**: `WriteArea`, `WriteDB`, `WriteBit` and `WriteDBBit` change PLC memory immediately. Validate addresses and values in your application, and test against a simulator rather than production equipment
- `UploadBlock` and `ReadDiagBuffer` return program code and diagnostic history; treat the results as sensitive

### S7commPlus: the connection, and access to the CPU

In module `plus`, the security of the connection and access to the CPU are two things, and neither stands for the other:

| | Question | Where | It does not say |
|---|---|---|---|
| Connection | Is the traffic protected by TLS, and was the certificate of the other end checked | `plus.Session.Info`, with `CertificateChecked` | What the CPU allows this client |
| Access | Which access level does the CPU advertise for this session | `plus.Session.Access` | Who the CPU is, whether anybody is in between, or what it does allow in fact |

The module only reads. It does not log in, has no field for a password and does not try another way when a CPU wants a login. The certificate of the CPU is checked by default: without `plus.Config.RootCAs` or `plus.Config.PinnedSHA256` there is no session, unless `plus.Config.InsecureAcceptAnyCertificate` says that anybody may be at the other end. [Tests hold these properties](plus/README.md#what-is-held-by-tests). "Full access" in `plus.Session.Access` means that the CPU says it has no protection, and so asks nobody for a password.

### The Test Server

Package `server` lets anyone who reaches its port read and write all of its memory, like the protocol itself, unless the application decides otherwise at its decision points (below). It is for tests: bind it to loopback or an isolated test network. `MaxConnections` (default 32), `HandshakeTimeout` (5 s) and `IdleTimeout` (off by default) bound what one peer can hold: a connection takes one of `MaxConnections` only once `Admit` allowed it, and the connections in their handshake are bounded apart (as many as `MaxConnections`, at least 4, at most `MaxHandshakesPerSource` of them from one source: an IPv4 address, or an IPv6 /64, which holds every address one host can take; by default an eighth of them, at least 1, so it takes 8 sources to fill them), each for at most `HandshakeTimeout`, `Admit` included; `IdleTimeout` also closes a connection that does not take its answers; set `IdleTimeout` on a shared network. Its request decoders and handler are fuzzed.

### Decision points and facts

S7 communication authenticates nobody. What a server knows of a client is the address of its TCP connection (a network address) and the TSAPs of its COTP connection request (claimed by the client: connection type, rack and slot). Nothing the server reports is an authenticated identity, and package `server` has no password protection level (no password is received, compared or logged). An application that enforces its own rules does so at three decision points of `server.Config`; all three are **supplemental**: each runs after the checks the protocol and the server make, and can only refuse what they allow.

| Decision point | Asked | Goroutine, and what it holds | Context | Input | Refusal on the wire | A failure | Grants |
|---|---|---|---|---|---|---|---|
| `Admit(ctx, Peer) error` | once per connection, after the COTP connection request was read and the class 0 check passed, before the connection confirm | the connection's own; it holds a place among the connections in their handshake while it runs, for at most `HandshakeTimeout` (at the deadline the connection is closed and the place given back, and the goroutine lingers until `Admit` returns), and takes one of `MaxConnections` only once it allowed (none free: disconnect reason 1, `ErrConnectionLimit`) | `HandshakeTimeout`, ended by `Close` | `Peer`: connection number, remote address, both TSAPs (copies), connection type, rack, slot | COTP disconnect request, reason 3 (address unknown) for an error matching `ErrAddressUnknown`, otherwise 0 (not specified) | a panic, or an admit after the context ended, refuses: the connection is closed without a disconnect request (`ErrDecisionFailed`) | the connection, until it closes; not asked again. The server ends it only at `Close` |
| `CheckRead(Item) byte`, `CheckReadContext(ctx, Item) byte` | for each read item, and each range of a DBREAD item, that addresses a registered area within its bounds, before its bytes are copied into the answer | the connection's own, no lock held; it may call `Read`, `Write` and `Close` (which does not wait for it); the allowed items' bytes are read once every item of the job was asked, as one step; the client waits for the job's answer | none; `Close` ends it: an allow after `Close` refuses, and after `Close` it is not asked | `Item` (a description: changing it changes nothing) | the item return code it returns (`0x03` access denied, `0x05` invalid address, `0x0A` object does not exist, …); a DBREAD item takes the first refused range's code | a panic, or an allow after `Close`: `0x01` (hardware fault) | that item of that job |
| `OnWrite(ctx, Item, data) byte` | for each write item the server would apply (registered, writable, in bounds, data of the addressed size), in order, each applied before the next is asked | the connection's own, no lock held; the client waits for the job's answer | ends at `Close` | `Item`, and a copy of the data, which the hook may change: what it leaves is applied | the item return code it returns | a panic, or an allow after its context ended: `0x01`, nothing applied; after that it is not asked | that item's write, applied at once |

- **Before the effect, on every path.** Every Read Var item (S7ANY and DBREAD) and every Write Var item passes these hooks before memory is read into an answer or changed; `TestRefuseAllSweep` sends every job function code, every message type, every user data function group and subfunction, and a read and a write of every area with hooks that refuse everything, and no request changes memory. SZL reads and block functions are answered, without a hook, from the values the application set for them. The server carries out no other request (`0x8104`); [LIMITATIONS.md](LIMITATIONS.md#decision-points-what-has-none) lists these exemptions.
- **Mandated checks first.** The server's own refusals (an area or DB not held `0x0A`, an invalid address `0x05`, a transport size not taken `0x06`, a data length unequal to the address `0x07`, a read-only area, timers and counters `0x03`) are made before a hook is asked; a hook never sees an item they refuse.
- **A hook that ends its goroutine** (`runtime.Goexit`) ends that connection only: nothing is applied, the connection is closed and its place (among `MaxConnections`, or in its handshake) is released (`ErrCallbackExited`).
- **The request in flight at `Close`.** `Close` ends the context of `Admit`, `CheckReadContext` and `OnWrite`, closes the listeners and connections concurrently, and waits until no connection goroutine runs library code and those `Close` calls have returned, at most `CloseTimeout` (5 s by default); one inside a decision or another callback, a `Close` that has not returned and a goroutine still reading a connection whose `Close` has not returned are abandoned and counted by `AbandonedCallbacks` until they return. A decision that returns afterwards has refused: a connection is not opened, an item is not read or applied, and no further hook is asked. A hook that ignores its context does not hold `Close`; a hook may call `Close` itself.
- **Unset**, the server behaves as before: any TSAP is admitted, and every item the server's checks allow is served.

The client restricts what it sends with `WithAllowedJobs` and `WithAllowedUserdata` (tables of job function codes and user data function groups). They are checked in `sendReceive`, which every request of a connected client passes, before anything is sent: a request outside them returns a `*NotAllowedError` (`ErrNotAllowed`) and the session stays as it was. Unset, nothing is restricted; set with no codes, nothing is allowed. A read-only client is `WithAllowedJobs(wire.FuncReadVar)`.

The facts of these decisions, of connections refused, opened and closed, and of the server's own refusals are typed values, described in [OBSERVABILITY.md](OBSERVABILITY.md#security-relevant-facts).

An application that must keep a durable record before a client's write changes memory writes it in `OnWrite` and refuses when that fails; the fact `OutcomeItemAllowed` with the same `Item.Conn` and `Item.Seq` says the write was decided, not that the answer reached the client.

### Scanning and Probing

`Discover`, `ProbeRackSlots`, `ProbeReadableRanges` and `CompareRead` open many connections or issue many requests. Only use them on systems you are authorised to scan.

- `Discover` is IPv4 only and rejects ranges larger than `/12`; prefer `/24` or smaller in OT networks. Its defaults are 10 parallel hosts and a 2 s timeout; `WithDiscoverSafetyMode(client.SafetyConservative)` lowers that to 3 in parallel with a 50 ms delay between rack/slot attempts (`WithDiscoverRateLimit` sets that delay directly)
- `WithRateLimit` on a client adds a delay between the chunks of a read that spans several PDUs

### Restricting Destinations

`WithDialer` sets the function that opens the TCP connection of `Connect`. An application that lets users reach only approved hosts should enforce the allowlist there, for example in a `net.Dialer.Control` hook, which sees the resolved IP right before connecting; checking the host name before `Connect` leaves a DNS-rebinding gap. The scan helpers take their own dialer: `WithDiscoverDialer` for `Discover`, and the `Dialer` field of `RackSlotProbeRequest` and `CompareReadRequest`. Set the same allowlist on each one you expose; with a nil dialer they dial any target directly.

### Timeouts

- `WithTimeout` bounds each step of `Connect` (dial, handshake, setup, and the wait to install the session), and the wait of `Close` for the `Close` of a connection a custom `Dialer` returned. A slow endpoint of a new connection does not delay the operations of the client: they run on the session in place meanwhile. Reads, writes and uploads are bounded by the context you pass and, when set, by `WithRequestTimeout`, which bounds each request; use `context.WithTimeout`, `WithDeadline` or `WithRequestTimeout`, or an unresponsive peer can block a call until the connection fails or `Close` ends it. The scan helpers bound every step by their own timeout, including the read of `CompareRead` and each probe of `ProbeReadableRanges` (`RangeProbeRequest.Timeout`, default 5 s)

### Input Handling

- Received PDUs are parsed by the `wire` package, which checks lengths before use. The S7 header, read-var, SZL and upload response parsers, the TPDU inspector and the server-side request decoders are fuzzed, and so are the client's SZL record decoders and its collection of user data answers ([TESTING.md](TESTING.md#fuzzing))
- The decoders of `wire` return slices borrowed from their input, without capacity beyond their length. What the client returns (`ReadResult.Data`, `BlockData.Data`, SZL data, block lists) is a copy that belongs to the caller

### Writes from generated code

Package `typed` writes only values that were listed when the code was generated, to a data block that carries the marker of that layout and its restrictions, and only after the function of the `Writer` permitted that one write ([API.md](API.md#writes-from-generated-code)). These checks are against accidents:

- The marker is no signature. Everybody can compute it, and who can write to the data block can write the marker.
- A new restriction in the project stops an older program only when the new marker is in the controller. A download can keep the old one: stop older programs first, and compare ([how](docs/adr/0004-writes-from-generated-code.md#commissioning)).
- S7comm has no authentication here. Who reaches the controller can write to it without this library. Keep the network closed.
- After an unknown outcome only the `Writer` that sent the write refuses the value. A new one, or a restart, forgets it.
- The function of the `Writer` is the place for your rules: who, when, and between which limits. A function that always returns nil has none.
- Nothing of this is a safety function. Interlocks belong in the PLC program.

Before the first write to a controller, somebody who is responsible for it follows [Commissioning](docs/adr/0004-writes-from-generated-code.md#commissioning) in ADR 0004. A program that must not write uses `WithAllowedJobs`; it refuses these writes before anything is sent.

### Project files

Package `permit` decides from an export which values may be written by name, and writes nothing. It believes the export, so keep that as you keep the source of the program. Put the list and the fingerprint into the source: from a configuration they protect nothing ([API.md](API.md#permit)). An export has names and comments of the plant; a program that reads one when it starts has them with it.

Package `gen` puts names of a project into Go code: into strings and tags with quotation, and into comments with everything that could end a line escaped. A name cannot add code. Its output has a limit too (`gen.Options.Size`, 8 MiB); more is a `gen.ErrLimit`. Look at generated code like at other code before it is used.

Package `project` parses text that may come from anybody. It opens no file, connects to nothing and runs nothing of the program; it does not read `.ap*` projects or protected blocks. A source over a limit is refused with `project.ErrLimit`:

| Limit | Value |
|---|---|
| All sources of one call; the paths in all issues; the paths of start values in XML files | 64 MiB each |
| Blocks, types, members, tags, attributes, dimensions, parts of start values | 500,000 together |
| Structures and types in each other | 32 |
| Elements of one array | 134,217,728; at most 6 dimensions |
| A name; a value | 1,024 bytes; 64 KiB |
| XML: elements in each other; one tag or one text | 256; 1 MiB |
| A manifest | 64 MiB, 500,000 entries |
| A data block with a layout | 64 KiB |

An XML file with a document type is refused, so there are no entities to expand and nothing outside the file is looked up.

A wrong offset is a write to the wrong bytes. `Layout` therefore says how it knows each one, refuses a block when a manifest and the rules differ, and gives no offsets for a block with one member that it cannot place.

The number of values that `Project.Variables` gives is not limited, because types of arrays of types multiply. It makes them one at a time: stop when you have enough. Comments and start values can hold what an engineer wrote there, passwords included; the package logs nothing.

### Simulated controller

Package `twin` serves the memory of a [test server](#the-test-server), so the same rules hold: bind it to loopback or an isolated network. By default every client can connect and write; `Options.Server` has `Admit` and the other decision points. The start values of a project are readable for each client, also those that an engineer did not mean to show. Write protection of a data block is a behaviour of the simulation and no access control, and neither are its faults: one that refuses a write is for a test, and not to keep a client out. What a project can make it allocate is bounded by `twin.Limits` ([API.md](API.md#twin)); the bytes of all data blocks are added up before there is memory for one, and what `twin.New` lists ends at a number of entries and of bytes. The time grows with the bytes of the data blocks: a full 16 MiB of nothing but `Bool` takes some seconds.

A scenario is input like a project. `ParseScenario` checks its size before it reads, counts values, signals and points as they come, and builds nothing deeper than the format. A number that no `float64` comes near to is refused before anything is worked out with its exponent. A short file can ask for much: 45,000 points for one long `WString` are 1 MB of text and 1.5 GB of values. `Limits.ScenarioBytes` ends that in `New`. `Limits.Steps` ends a call of `Advance` with too many steps before the clock moves, `Values` and `Bytes` bound one step, and `Events` the events that wait. The functions of steps are code of your program: nothing here protects from them.

### Limits on what a peer can send

What one call of the client accepts from its peer, where the limit is enforced, and the test that asserts it. An answer or a list past a limit is refused with an error that matches `ErrProtocolFailure`.

| Limit | Value | Enforced in | Test |
|---|---|---|---|
| Transport message (TSDU) | 65,535 octets, the largest S7 PDU | go-cotp `MaxTSDULength`, set in `connectCOTP` | `client` `TestConnectRefusesOversizedMessage` |
| Negotiated PDU size | at most the proposed size (`WithMaxPDU`, default 480; a rack/slot probe proposes 480) | `performS7Setup` | `TestNegotiatedPDUSizeIsAtMostTheProposal`, `TestProbeRackSlotsPDUSizeIsAtMostTheProposal` |
| Length of one answer | the negotiated PDU size; the proposed size when the setup answer grants 0 | `sendReceive`, `runFollowUp` | `TestAnswerLengthIsBoundedByNegotiatedPDUSize`, `TestAnswerLengthIsBoundedByProposalWithoutNegotiatedSize` |
| Packets of one user data answer (SZL list, block list, block counts) | 257: the first and 256 follow-ups | `userdata` | `TestUserdata_FollowUpFailures` (allocation budget), `TestUserdataOversizedPacketsAllocationBudget`, `FuzzUserdataAnswers` |
| Entries of one block list | 65,536, the number of 16-bit block numbers | `ListBlocks` | `TestListBlocksEntryLimit` |
| Block types of one block count answer | the map is sized for at most 256, the number of one-byte type codes | `BlockCounts` | `TestBlockCountMapSizeAndAllocationBudget` |
| Segments of one upload | 4,096 | `UploadBlock` | `TestUploadBlockSegmentLimit` |
| Bytes of one upload | 8 MiB | `UploadBlock` | `TestUploadBlockByteLimitAllocationBudget` |
| Bytes of one read item | the bytes that were asked for | `ReadArea` | `TestReadAreaOverlongItem` |
| Load memory length and security field of a block header | 2,147,483,647, so that both fit an `int` on every platform | `wire.ParseBlockInfoResponse` | `wire` `TestParseBlockInfo32BitFields` |

With the default proposal of 480, one user data answer is at most 257 × 480 octets (123 kB) and one upload at most 4,096 segments of 462 bytes (1.9 MB). `WithMaxPDU` with a larger value raises both, up to the limits of the table, which hold at any PDU size. `ListAllBlocks` calls `ListBlocks` for seven block types and keeps every list.

A caller's own request is bounded too: `ProbeReadableRanges` takes a range inside the S7 byte address space only (2,097,152 addresses) and returns `*ValidationError` for any other, before it builds an offset (`TestProbeReadableRanges_RangeBounds`).
