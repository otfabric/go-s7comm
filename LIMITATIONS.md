# Limitations

What go-s7comm does not do, or does only partly. API behaviour is in [API.md](API.md) and [ERRORS.md](ERRORS.md).

## Scope not implemented

- **Classic S7comm only**, with no TLS and no password handling ([SECURITY.md](SECURITY.md)).
- **The server is for tests**: package `server` answers only Setup Communication, Read Var and Write Var on DBs, inputs, outputs, markers, timers and counters, and DBREAD items (read only), and, once the application has given the values, SZL reads and block counts, lists and info. It derives none of these values from its memory or state, and a block it lists has no content. It has no PLC program (timers and counters do not run), clock, access protection or password; those requests get error `0x8104` (service not implemented). A host that serves other data takes part through `Config.CheckRead` (refuse a read item with a code) and `Config.OnWrite` (accept or refuse a client's write item before it is applied), and decides connections with `Config.Admit`. The hooks run on the connection's goroutine; a hook that panics refuses (an item: `0x01`; a connection: closed), and a hook may call `Close`, which does not wait for it.
- **DBREAD with a refused range**: the recordings hold only successful ranges, so how a CPU marks one refused range is not known; the server refuses the whole item.
- **Timer and counter addresses**: the client sends and the server reads the S7ANY address of a timer or counter as its element number. The recordings address only T0 and C0, which cannot tell a number from another reading; Snap7's server uses another mapping (`Start >> 1`).
- **Block download and PLC start/stop**: `wire` names these function codes, but `client` has no operation for them. Blocks can be listed, inspected and uploaded.
- **`Discover`** is IPv4 only and rejects ranges larger than `/12`.

- **Values** (`model/codec`): STRING and CHAR are bytes in the code page of the PLC project, which nothing on the wire names, so they are not converted. WCHAR and WSTRING hold U+0000 to U+D7FF, the range Siemens documents; other characters are refused in both directions. A S5TIME with a time base above 3 is refused. The date and time types have no time zone.

## S7commPlus

It is in a module of its own, [plus](plus/README.md), which is experimental and has only a part of it:

- **Sessions only.** Module `plus` opens a session, keeps it and closes it. It does not browse, read, write or log in with a password.
- **TLS only.** When a CPU does not start TLS, or uses a session key, the opening fails with an error that says what was observed, not what the CPU supports. The session-key kind will not be added ([ADR 0002](docs/adr/0002-s7commplus-profile.md)).
- **No CPU, no recording.** It was not tested with a CPU, and no recorded TLS session of one is available. There is no specification of Siemens either. It rests on public implementations that go back largely to one origin, so their agreement is weak evidence ([what each part rests on](plus/README.md#what-this-rests-on)).
- **Not settled:** the form of the request that deletes a session, on which the sources disagree; whether a CPU ends a session that is quiet for long, since no source has a keep-alive message; empty COTP data units, which end the session ([details](plus/README.md#not-settled)).

## Project files

Package `project` reads files and knows nothing else:

- **Two formats:** source files (`.db`, `.udt`, `.scl`) and the XML of TIA Portal Openness, in UTF-8. The XML and `.xlsx` that the tag table editor itself exports, exports of a single tag, and SIMATIC SD (`.s7dcl`) are not read ([ADR 0001](docs/adr/0001-project-model.md)). STL sources of STEP 7 V5 are refused, and so is an XML file whose member format is not one of the versions v2 to v5.
- **Block numbers and tag addresses are in the XML only.** For source files a manifest gives the numbers.
- **Offsets in an XML file are kept and not used.** An export with `WithReadOnly` has them. They are in the attribute `Offset` of a member as the file has it, and no layout becomes `verified` by them: no such export that may be redistributed was found, and what the number counts from for a member of a structure is not documented.
- **Offsets are computed** for standard access by Siemens' documented rules, and are not facts about a controller until something confirms them (`Layout.State`).
- **Rules without a measured case:** an array of several dimensions whose rows have an odd number of single bytes, and the length of a block that is declared of a type with an odd length. Both follow the documented text.
- **Types without a known size** make the whole block `declared`: `EVENT_ANY` and its kind, OPC UA types, and system types such as `IEC_TIMER`.
- **Blocks of more than 64 KiB** get no layout.
- **Start values are text.** They are not decoded or checked against their type.
- **Function blocks are left out**, and instance data blocks with them: one in a source file has no members, one in an XML file is among the issues only. The same holds for blocks of a type of the controller, such as `IEC_TIMER`.
- **Constants** as array limits or string lengths have a value only when a tag table of the project gives it as a whole number, such as 40. Otherwise such an array is not taken apart.
- **Comments.** Of a comment in several languages the first that is not empty is kept. Comments and attributes of single array elements are left out.
- **A block with know-how protection** gets no layout: an export shows its public interface only.
- **A project is not a proof.** Nothing says that a controller runs what the files declare.
- **Evidence.** The names, types and start values of 50 data blocks, and the 624 offsets of 29 of them with standard access, agree with [s7-ground-truth](testdata/project/README.md), whose sources its generator wrote. Three source files and 16 XML files of real projects, the latter of TIA Portal V16 and V18, are in the tests. The files of eight more public projects were read once and are not kept ([ADR 0001](docs/adr/0001-project-model.md)). They are of TIA Portal V15 to V21; the member format v2 of V14 SP1 is read by its description only. No export was made for this project.

## Generated code

Packages `gen` and `typed`:

- **Read only.** No generated name has a write.
- **It cannot know the controller.** Classic S7comm has no names and no types. A controller with another project answers with other bytes, and they decode to wrong values without an error. `typed.Block.Check` finds another length of the data block, where the CPU tells it. Its answer is known from S7-300 CPUs only; an odd length and one of 65,536 bytes may stay unverified ([API.md](API.md#gen-and-typed)).
- **Data blocks with optimized access cannot be read**: classic S7comm does not address them.
- **A `computed` offset is a claim of the rules** in package `project`; its limits are under [Project files](#project-files).
- **Whole data blocks and their members have names, single elements and members of structures have none.** An array or a structure is read as a whole.
- **PLC tags of a structure**, and addresses past the process image (`:P`), get no name.
- **No batch.** Each `Read` is a call of its own; `Client.ReadItems` puts several places into one request.
- **Evidence.** The 511 values of the 24 data blocks with a layout that the kept code has are read from Snap7's server, from python-snap7's and from our own. The servers hold bytes and know no types, so this shows places and decoding, and not what a CPU does. No controller took part.

## Decision points: what has none

The decision points are in [SECURITY.md](SECURITY.md#decision-points-and-facts). These classes of operation have none, and why:

- **Server: Setup Communication.** It grants the smaller of the client's request and `MaxPDUSize`, and of the request and 2 parallel jobs: a bound the configuration sets, with nothing to refuse beyond it. It is reported (`OutcomeSetup`). A client may send jobs before Setup and may send Setup again; the server answers both, as the PDU size then in force allows.
- **Server: SZL reads and block counts, lists and info.** The server answers them from the values of `SetSZL`, `SetIdentity`, `SetCPUState` and `SetBlocks` to every admitted client; `CheckRead` is not asked. They read nothing of the areas. `OutcomeNoData` reports a list or block it does not hold.
- **Server: every other job and all other user data** (PLC control and stop, download, upload, delete block, clock, password and protection level, cyclic data, messages): the server carries none of them out and answers each with `0x8104`, whoever asks. No hook is asked; `OutcomeNotServed` reports them. S7comm-plus is not implemented.
- **Server: the host-side `Read` and `Write`** are the application's own calls, not a peer's.
- **Server: identity.** S7 communication has no authentication the server could verify: the remote address and the TSAPs are all it knows, and the TSAPs are what the client claims. There is no password protection level, so nothing is compared.
- **Server: a write job with `OnWrite` set is not one step.** Each item is asked and applied in order; a later refused item does not undo an earlier one.
- **Client: what a PLC sends.** The client executes nothing a PLC starts; it accepts answers to its own requests only, each checked against its request (reference, type, length, PDU size; [SECURITY.md](SECURITY.md#limits-on-what-a-peer-can-send)).
- **Client: the scan helpers** (`Discover`, `ProbeRackSlots`, `CompareRead`) take no `WithAllowedJobs` table. They send Setup Communication, SZL reads and (`CompareRead`) Read Var; restrict their destinations with their dialers.
- **Lower layer.** go-cotp's selector policy (`LocalSelector`) and its `OnConnect` decision are not offered as such: `Config.Admit` takes their place, on the decoded TSAPs. The class check of go-cotp's default policy is kept before `Admit`.

## Behaviour to plan for

- `WithTimeout` bounds `Connect`, not later reads and writes. `WithRequestTimeout` (default 0: none) bounds each request after `Connect`; without it, a context deadline or cancel, open-session I/O to a peer that stops answering without closing the connection blocks until the transport fails or `Close` ends the call.
- A call whose context ends after its request was sent, and a transport failure during a call, end the session: the client closes the connection, and later calls return `ErrNotConnected` until `Connect` succeeds again ([ERRORS.md](ERRORS.md#context-reconnect-and-concurrency)). A `Client` does not reconnect by itself. A `Session` does when it is asked to do something; it sends no keep-alive, so a connection that broke in between is noticed by the next request, and a write that is this request has an unknown outcome.
- `Session.Poll` reads values at an interval. It is not a subscription: changes between two polls are not seen, and items that do not fit one PDU are not of one moment. The cyclic data service of the CPU is not implemented.
- `Close` ends the call in flight on the client, a call waiting for its turn, and a `Connect` in progress with `ErrClosed`; it does not wait for them. A call in a pause of `WithRateLimit` returns at once too, and sends nothing more. With a custom `Dialer`, `Close` waits at most the bound of `WithTimeout` for the connection's `Close`. A `Close` of that connection that does not return keeps the client from installing a new session until it does: `Connect` returns `ErrCloseInProgress` after the bound of `WithTimeout` (`AbandonedCloses` counts it). Go cannot stop it. Likewise a `Read` or `Write` of that connection that ignores its deadline: the call returns after the deadline (without one, the bound of `WithTimeout`) plus 100 ms and ends the session, and the connection is counted by `AbandonedConns`; at two, `Connect` returns `ErrCloseInProgress` until one returns.
- While a `Connect` replaces a session, operations run on the previously established session, which reaches the peer of the old connection. The new connection need not reach the same device (DNS, a `Dialer`, auto rack/slot); `ConnectionInfo` describes the session in place. An operation called when no session is in place returns `ErrNotConnected` at once, also during a first `Connect`.
- A `Dialer` that ignores its context keeps running after its `Connect` returned, and keeps the client's connect slot until it returns: no other `Connect` of that client dials meanwhile (`ErrConnectInProgress` after the bound of `WithTimeout`). Go cannot stop it; use a `Dialer` that honours its context.
- `ErrInDialer` recognises a `Connect` from the client's own `Dialer` only when it is called with the Dialer's context or one derived from it. With another context it returns `ErrConnectInProgress` after the bound of `WithTimeout`.
- The server's `Close` waits at most `CloseTimeout` (5 s by default). A listener or connection of the application whose `Close` does not return within it, and a connection goroutine still reading such a connection, keep running after `Close` returned (`AbandonedCallbacks`). Go cannot stop them.
- `ReadMulti`, `WriteMulti`, `ReadItems` and `WriteItems` put at most 20 items in one request, the limit of Snap7's multi-variable calls, even when the negotiated PDU has room for more. No recording or interop run of this module shows how many items a CPU takes in one job.
- `ReadItems` and `WriteItems`: an item larger than one PDU is not read or written at one moment, and neither are items of different requests. Recorded traffic of real CPUs has BIT, BYTE, WORD, REAL, TIMER and COUNTER items read and written, and DWORD items read. No recording has a CHAR, INT or DINT item, or a DWORD write: those rest on the two reference servers. For the same reason the test server's answer to a DINT read (data transport size `0x05`, length in bits) is the one of Snap7's server, not a recorded one, and is not verified against Siemens hardware ([INTEROPERABILITY.md](INTEROPERABILITY.md#the-form-of-a-read-answer)).
- Snap7's server (as of its repository on 2026-12-30) misreads a Write Var job in which another item follows a REAL or CHAR item: it takes the length of their data, which counts bytes, for bits. It refuses the items after it with `0x07`; `WriteItems` reports them as refused. Snap7's own client sends the same bytes. Against such a server, end the call after a REAL or CHAR item.
- Protocol operations are serialised per client; `RangeProbeRequest.Parallelism` gives no wire-level concurrency.
- The server counts the connections in their handshake per source: an IPv4 address, or an IPv6 /64 (link-local clients of one link share fe80::/64). One source has at most `MaxHandshakesPerSource` of the places, by default an eighth of them (at least 1): with the default 32 places, 4, so it takes 8 distinct sources (8 IPv4 addresses or 8 /64s) to fill the places, for one `HandshakeTimeout` at a time, renewed by reconnecting. Raising `MaxHandshakesPerSource` lowers that number. A client that opens more connections at once than its share (a test harness on loopback, many clients behind one NAT address or one /64) sees the extra ones closed on accept; it retries or sets `MaxHandshakesPerSource`. Bind the server to loopback or an isolated network as [SECURITY.md](SECURITY.md) says. An `Admit` that does not return holds its connection's place for at most `HandshakeTimeout`, or twice that while as many goroutines linger as there are places; its goroutine lingers until `Admit` returns and keeps its source's share; `Close` does not wait for it (`AbandonedCallbacks`). Go cannot stop it: an `Admit` that never returns leaves a goroutine per connection, so it must honour its context.

## Verification

- Independently verified against: the native Snap7 and pure-Python servers of [s7comm-interop](https://github.com/otfabric/s7comm-interop) v0.10.0, pinned by digest in the Makefile. See [README.md](README.md#interop-tests).
- The server's codes are the Siemens ones (STEP 7 V20, *Use of FETCH/WRITE*, and Wireshark's s7comm dissector); they are compared with recorded answers of real CPUs ([testdata/captures](testdata/captures/README.md)): byte for byte the same for every recorded Setup Communication, Read Var and Write Var job: 27 setups, 3,411 reads (DBs, inputs, outputs, markers, timers, counters and the S7-400's DBREAD items) and 2,082 writes, including the refused timer and counter writes and an S7-1200's refused write to a write-protected DB. Besides this module's client, three others run against it: Snap7's and python-snap7's own, in this repository's interop suite ([INTEROPERABILITY.md](INTEROPERABILITY.md#the-server-with-clients-of-the-references)), and s7comm-interop's probe (which does not use go-s7comm), in that harness's Own stack workflow, every canonical fixture next to both reference servers. One step differs on purpose: the server answers a write to a read-only area with `0x03` (object access is not allowed, which the probe reports as `write-protected`), where the `read-only-reject` fixture expects the `0x0A` that both Snap7-based references send. s7comm-interop classifies it as an intentional difference (`tests/known-differences.tsv`, [COMPATIBILITY.md](https://github.com/otfabric/s7comm-interop/blob/main/docs/COMPATIBILITY.md#write-to-a-read-only-area-0x03-and-0x0a)). A recorded CPU 315-2 PN/DP refuses writes to existing timers and counters with `0x03` and answers `0x0A` for a DB that does not exist. A recorded CPU 1214C (S7-1200, V4.2) refuses a write to a write-protected DB with `0x03`, as the server does; for an S7-300, S7-400 or S7-1500 no capture holds that case ([s7comm-interop#19](https://github.com/otfabric/s7comm-interop/issues/19)). No Siemens HMI or engineering tool has been run against it.
- The client's SZL, block and upload requests are byte for byte those of Snap7 and TIA Portal V13, and it decodes the recorded answers of a CPU 315-2 PN/DP and an IM151-8 PN/DP CPU ([INTEROPERABILITY.md](INTEROPERABILITY.md#recorded-traffic-of-real-cpus)). Only the requests and CPUs in the captures are covered.
- Not verified: this repository holds no test against a live PLC. Behaviour on other CPUs, firmware or configurations may differ.
- Certification: none.
