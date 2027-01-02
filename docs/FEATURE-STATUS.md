# Feature status

What go-s7comm implements and how far each part has been verified. Status: v0.34.0 ([RELEASE.md](../RELEASE.md)).

None of this is a conformance claim: nothing is certified, no Siemens test has been run, and this repository holds no test against a physical PLC ([LIMITATIONS.md](../LIMITATIONS.md)). A [plan for such tests](CONTROLLER-VALIDATION.md) is proposed; it is not approved, and nothing of it was executed.

## Versions

| go-s7comm | Go | s7comm-interop (snap7-interop before v0.10.0) | Supported |
|---|---|---|---|
| v0.34.x | 1.26 or later (CI: 1.26 and 1.27) | v0.12.0 (contract 1.3) | latest release ([SECURITY.md](../SECURITY.md)) |
| v0.33.x | 1.26 or later (CI: 1.26 and 1.27) | v0.11.0 (contract 1.2); `main` with v0.12.0 (contract 1.3) | no |
| v0.31.x and v0.32.x | 1.26 or later (CI: 1.26 and 1.27) | v0.11.0 (contract 1.2) | no |
| v0.30.x | 1.26 or later (CI: 1.26 and 1.27) | v0.10.0 (contract 1.2) | no |
| v0.29.x | 1.26 or later (CI: 1.26 and 1.27) | v0.10.0 (contract 1.2) | no |
| v0.28.x | 1.26 or later (CI: 1.26 and 1.27) | v0.10.0 (contract 1.2) | no |
| v0.20.x to v0.27.x | 1.26 or later (CI: 1.26 and 1.27) | the version in the notes of each release ([RELEASE.md](../RELEASE.md)) | no |
| v0.19.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.18.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.17.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.16.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.15.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.14.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.13.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.12.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.11.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1) | no |
| v0.10.x | 1.26 or later (CI: 1.26 and 1.27) | v0.6.1 (contract 1.1); v0.10.0 and v0.10.1 tested against v0.3.0 (contract 1.0) | no |
| v0.9.x | 1.26 or later (CI: 1.26 and 1.27) | v0.3.0 (contract 1.0) | no |

## Platforms

| Platform | Tests | Notes |
|---|---|---|
| Linux amd64 | unit, fuzz and interop in CI | |
| Linux arm64 | interop in CI | with the s7comm-interop images for this platform |
| Linux 386 | unit tests nightly (`extended.yml`), without the race detector | the 32-bit run of the decoders ([TESTING.md](../TESTING.md#tiers)) |
| Linux arm, macOS arm64, Windows amd64 | `make cross` builds without cgo; not in CI | |

The module is pure Go; go-cotp and go-tpkt are its only dependencies, apart from goleak in the tests.

## Feature support

✅ supported · ◐ partly (see the notes) · — not implemented. **Fake server**: unit tests in `client/` exercise it against the in-package fake server. **Independent**: exercised against both Snap7 servers in the interop matrix, or against the recorded answers of real CPUs in [testdata/captures](../testdata/captures/README.md) (*recorded*) ([INTEROPERABILITY.md](../INTEROPERABILITY.md)). **Real controller**: tested with a physical one by this project. There is none, so each row says "no"; the [plan](CONTROLLER-VALIDATION.md) for it is proposed and not approved.

✅ and ◐ say how much of a feature is there, and not that it works with your CPU. **For the engineering services** (identification, CPU state, protection level, diagnostic buffer, block lists, upload, profile) the client was compared with recordings of two CPUs only, both of the S7-300 class: a CPU 315-2 PN/DP V3.2.7 and an IM151-8 PN/DP CPU V3.2.6. For the S7-400, S7-1200 and S7-1500 nothing shows that they answer these requests as the client expects.

| Feature | API | Status | Fake server | Independent | Real controller |
|---|---|---|---|---|---|
| Session setup (TCP, COTP TP0, S7 setup) | `Connect`, `Close`, `WithRackSlot`, `WithTSAP`, `WithMaxPDU`, `PDUSize` | ✅ | yes | yes (rack/slot options; PDU size asked 480 to 2000, granted 480: `pdu-negotiation`) | no |
| Custom dialer (allowlist, proxy, in-memory transport) | `WithDialer`, `WithDiscoverDialer`, `RackSlotProbeRequest.Dialer`, `CompareReadRequest.Dialer` | ✓ `Connect`, `Discover`, `ProbeRackSlots`, `CompareRead` | yes; e2e faults the connect exchange and each scan helper through it | no | no |
| Reconnect | repeated `Connect` (operations use the session in place while it runs), new client | ✅ | failed attempt; held dial and setup (`client/connect_turn_test.go`) | new client after `Close` (`reconnect-state`) | no |
| Session that connects again when asked, with growing waits; repeats nothing | `NewSession`, `Session.Do`, `Reconnect` | ✅ | yes (`server`, on virtual time: a write whose answer is lost, waits, deadlines, `Close`, eight goroutines with a breaking network) | no | no |
| Polling with change detection | `Session.Poll` | ✅ in the application; no subscription | yes (values, a bit, a refused item, a network that goes and comes back, a silent PLC) | no | no |
| Byte read, DB | `ReadDB`, `ReadArea` | ✅ | yes | yes | no |
| Byte read, markers, inputs, outputs | `ReadMerkers`, `ReadInputs`, `ReadOutputs`, `ReadArea` | ✅ | yes | yes | no |
| Byte write, DB, markers | `WriteDB`, `WriteArea` | ✅ | yes | yes | no |
| Bit read and write | `ReadBit`, `WriteBit`, `ReadDBBit`, `WriteDBBit` | ✅ | yes | yes, on DBs (`ReadBit`, `WriteBit`) | no |
| Rejected read and write | `ReadResult.Status`, `S7Error`, `ParseWriteVarResponse` | ✅ | yes | yes, item codes `0x05` and `0x0A`; recorded: `0x03` and `0x0A` of a CPU 315-2 PN/DP, `0x03` of a CPU 1214C for a write-protected DB ([ERRORS.md](../ERRORS.md#refused-access-item-codes-and-header-errors)) | no |
| Reads and writes of more than one PDU | `ReadArea`, `WriteArea` | ✅ | yes, and with this module's server: reads (`internal/gentest`), writes at eight PDU sizes (`server/server_test.go`) | reads, of up to 1,168 bytes with a PDU of 480 (`TestSnapInteropGenerated`); writes: no | no |
| Multi-item read and write (several items per Read Var / Write Var) | `ReadMulti`, `WriteMulti` | ✅ at most 20 items per request | yes (`server`; e2e round trip and corrupted answers; answers that do not match their request) | yes, byte items (`multi-item-read`, `multi-item-write`, `multi-item-read-only`) | no |
| Typed items and batches (BIT to REAL, arrays), planned over PDUs, with an outcome per item | `ReadItems`, `WriteItems`, `model.Item` | ✅ at most 20 items per request; structures as bytes | yes (`server`; every split element by element; answers that do not match; unknown outcomes) | yes (`word-lengths`, the `multi-item` fixtures, `TestSnapInteropTypedItems`); recorded: every S7ANY read and write job rebuilt byte for byte, no CHAR, INT or DINT among them | no |
| Timer and counter areas | `model.AreaTimer`, `model.AreaCounter` with `ReadArea`, `WriteArea`, `ReadMulti`, `WriteMulti` | ✅ by element, transport TIMER/COUNTER | yes (`server`: reads, refused writes) | no | no |
| Values of 28 data types, integers to DTL and WSTRING, with errors | the `Parse` and `Encode` functions of `model/codec` ([API.md](../API.md#value-encodersdecoders)) | ✅ no code pages | yes, with `FuzzParse`; 186 values of s7-ground-truth ([testdata/project](../testdata/project/README.md)) | 16 values in fixtures of the harness; no peer's own typed access yet | no |
| Data blocks and user-defined types from TIA Portal source files, offline | `project.Read`, `Project.Variables` | ◐ names, types, start values as text; no function blocks | yes, with `FuzzRead`: 50 data blocks of s7-ground-truth, three exports of real projects ([testdata/project](../testdata/project/README.md)) | n/a | no |
| Data blocks with their numbers, user-defined types, tag tables and constants from the XML of TIA Portal Openness, offline | `project.Read`, `Project.Tag`, `Project.Constant` | ◐ offsets in the file are not used; no instance data blocks | yes, with `FuzzRead`: 16 exports of two real projects, V16 and V18 ([testdata/project](../testdata/project/README.md)) | n/a | no |
| Offsets of a data block with standard access, with how they are known; manifest with numbers and offsets | `Project.Layout`, `ReadManifest` | ◐ system types such as `IEC_TIMER` by their length only ([DATA-TYPES.md](DATA-TYPES.md)) | yes, with `FuzzLayout`: 663 offsets in 31 blocks that the author of s7-ground-truth read from controllers | n/a | no |
| Go types and typed names from a project, offline | `gen.Generate` | ◐ names to read: whole data blocks and their members, no single elements | yes, with `FuzzGenerate`: kept code of five projects, code of five real exports compiles | n/a | no |
| Reads with generated code; the length of a data block compared | `typed.ReadOnly.Read`, `typed.Block.Check` | ◐ no batch | yes: 533 values of s7-ground-truth over TCP | yes, reads (`TestSnapInteropGenerated`); no CPU. `Check`: own tests; it tells a match, a mismatch and what is not known apart; lengths are recorded for seven data blocks of S7-300 CPUs only | no |
| Writes with generated code: listed values, a layout marker, a permission for each write | `gen.Options.Writable`, `gen.Marker`, `typed.Writable.Write`, `typed.Block.CheckMarker` | ◐ experimental; single values of elementary types; not for production | yes, with `FuzzWritable`: every refusal sends no Write Var job | yes, writes (`TestSnapInteropGeneratedWrites`); no CPU | no |
| Simulated controller from a project: data blocks with start values, areas, write protection, what is recorded of the CPU family | `twin.New`, `Twin.Server`, `Twin.Report`, `Twin.Close` | ◐ experimental | yes: the bytes of 25 data blocks of s7-ground-truth, 533 values read and values written with generated code | clients of Snap7 and python-snap7 (`TestTwinReferenceClients`); not compared with a CPU | no |
| Behaviour of the simulated controller: Go functions in a cycle, scenarios in JSON, a clock that a test moves, or that a program starts | `Twin.Every`, `Twin.Do`, `Get`, `Set`, `ParseScenario`, `Twin.Advance`, `Twin.Start` | ◐ experimental; single values, no structures or whole arrays | yes, with `FuzzParseScenario`: 100 runs with one digest, also on arm64, 386 and on a quarter of a processor; a start of its own on the clock of `testing/synctest` (`TestStart*`) | n/a | no |
| Faults of the simulated controller: refused, late, silent, done and the answer lost, disconnected, not reachable, a restart, another project, the CPU state | `Twin.SetFault`, `Twin.SimulateRestart`, `Twin.ChangeProject`, `Twin.SetCPUState`, `"faults"` of a scenario | ◐ experimental; a restart is a model that was not compared with a CPU; STOP changes nothing but the answer | yes: what our client sees of each, and whether a write took effect; generated writes with the refusals of ADR 0004 that a controller can bring about | clients of Snap7 and python-snap7, eight faults that come with a write (`TestTwinReferenceClientsFaults`); no CPU | no |
| Profile of a controller in one read-only call | `ReadProfile` | ◐ S7-300 class; others not known | yes (the connection breaking at each request) | recorded: CPU 315-2 PN/DP, every part | no |
| CPU identification | `Identify` | ◐ S7-300 class; others not known | yes | recorded: CPU 315-2 PN/DP, IM151-8 PN/DP CPU | no |
| CPU state, protection level | `GetCPUState`, `GetProtectionLevel` | ◐ S7-300 class; others not known | yes | recorded: CPU 315-2 PN/DP (both; the protection level of a CPU without protection only), IM151-8 PN/DP CPU (state) | no |
| Diagnostic buffer | `ReadDiagBuffer`, `ReadDiagBufferRaw` | ◐ S7-300 class; others not known | yes | recorded: CPU 315-2 PN/DP, IM151-8 PN/DP CPU | no |
| Block counts, list and info | `BlockCounts`, `ListBlocks`, `ListAllBlocks`, `GetBlockInfo` | ◐ S7-300 class; others not known | yes | `BlockCounts` (`block-list`); recorded: CPU 315-2 PN/DP (all), IM151-8 PN/DP CPU (counts, lists) | no |
| Block upload | `UploadBlock` | ◐ one system data block of one S7-300 | yes | recorded: CPU 315-2 PN/DP (SDB 0) | no |
| Readable range scan | `ProbeReadableRanges` | ✅ | yes | no | no |
| Compare read | `CompareRead` | ✅ | yes | no | no |
| Rack/slot probe | `ProbeRackSlots` | ✅ | yes | no | no |
| Discovery | `Discover` | ◐ IPv4 only, up to `/12` | validation, CIDR handling and cancellation only | no | no |
| Block download, PLC start and stop | — | — | n/a | n/a | no |
| Test server: setup, Read Var, Write Var on DB, I, Q, M, T, C; DBREAD | `server.New`, `RegisterDB`, `RegisterArea`, `Serve` | ◐ for tests; timers and counters do not run | this module's client (`server/`); every recorded job of real CPUs, byte for byte | the clients of Snap7 (22 fixtures) and python-snap7 (18; it has no job of several items with an outcome for each) in `interop/clients_test.go`; the harness's probe, all 22 fixtures against both references, the read-only code `0x03` (as a recorded S7-1200 sends it) an intentional difference from the Snap7 references' `0x0A` ([LIMITATIONS.md](../LIMITATIONS.md#verification)) | no |
| Server engineering services, read only: SZL lists (identity, CPU state, diagnostic buffer, any other), block counts, lists and info | `SetIdentity`, `SetCPUState`, `SetSZL`, `SetBlocks` | ✅ the application gives the values; no block content | this module's client on loopback (`server/engineering_test.go`) | recorded: 530 answers of S7-300 and S7-400 CPUs, byte for byte, 33 follow-ups and 29 refusals among them; the clients of Snap7 and python-snap7 decode the values given to it, lists of several packets among them (`interop/clients_test.go`) | no |
| Server read check and write hook (an item refused with the host's code; a write applied only when the host accepts it) | `server.Config.CheckRead`, `server.Config.OnWrite`, `server.Item` | ✅ | this module's client (`server/hooks_test.go`: bytes, bits, multi-item jobs, DBREAD ranges, refusals, `Close` ending a hook); lifecycle rows L9 to L11; concurrent clients and host access; chaos with hooks | no | no |
| Server decision points (admission by TSAP, read and write items: a panic, a Goexit and an allow after `Close` refuse) and typed facts (connections refused, opened, closed; requests refused, negotiated and decided) | `server.Config.Admit`, `CheckRead`, `OnWrite`, `OnConnection`, `OnRequest`, `server.Peer`, `ConnectionEvent`, `RequestEvent` | ✅ | this module's client on loopback (`server/security_test.go`, `e2e/security_test.go`); the refuse-all sweep over every function code, message type, user data group and subfunction and area; allocation budget unset | no | no |
| Client request tables (job function codes, user data function groups), checked before anything is sent | `client.WithAllowedJobs`, `WithAllowedUserdata`, `ErrNotAllowed`, `NotAllowedError` | ✅ | every operation of a client that allows nothing (`client/allowed_test.go`); e2e read-only client | no | no |
| TLS, password handling | — | — | n/a | n/a | no |

Wire decoders in `wire/` have fuzz targets; see [TESTING.md](../TESTING.md#fuzzing).

## Module plus (S7commPlus)

S7commPlus is a read-only Go client for modern Siemens PLCs, tested against reference implementations and recorded protocol traffic. We welcome community contributions to extend our hardware and firmware compatibility coverage.

[Module plus](../plus/README.md) has its own version ([notes](../plus/RELEASE.md)). Its [compatibility matrix](../plus/README.md#compatibility) has one level for each CPU and each function: hardware verified, recorded traffic verified, simulator verified, not yet verified or unsupported. None is hardware verified yet. The table here has the details. ✅ and ◐ say how much of a feature is there, and not that it works with a CPU. The last three columns are different kinds of evidence. **Simulator**: interoperability with the test server of s7commplus-python v0.11.0 ([INTEROPERABILITY.md](../INTEROPERABILITY.md#s7commplus-module-plus)). It and the other public implementations go back largely to one origin. A second simulator, the Java server of monindo v0.2.2, was tried by hand on 2027-01-01 and is named where it counts; it shares sources with the first one, no CPU was tried with it, and it shows nothing about a CPU ([results](../plus/README.md#the-java-server)). **Recorded replies**: single replies of CPUs, by the word of the projects that published them; there is no recording of a whole session over TLS. **Real controller**: validation with one by this project; there is none. What users report is [listed apart](../plus/README.md#what-becomes-of-a-report), and does not change this column.

| Feature | API | Status | Own tests | Simulator | Recorded replies | Real controller |
|---|---|---|---|---|---|---|
| Session over TLS 1.3: COTP connect, start of TLS, creation and setup | `plus.Dial`, `plus.Open`, `plus.Session.Info` | ✅ | yes, with fuzz targets, and 2,286 decoder cases of s7commplus-lean | yes | no | no |
| Browsing: names, types and settings of data blocks and tags; names of the other blocks | `plus.Session.Browse`, `plus.Program` | ◐ no dimensions for arrays of function block instances, no offsets, no names of user-defined types ([per element](../plus/README.md#evidence-for-browsing)) | yes, with fuzz targets, and 859 decoder cases of s7commplus-lean | yes: scalars as it declares them; arrays, structures and user-defined types only as recorded types that it replays; no tags. Java server: all of these as it declares them, and tags, but arrays of texts are not understood | seven of a CPU 1512C-1 PN; not known whether over TLS | no |
| The types asked for together when the CPU refuses one by its id | `plus.Session.Browse`, `plus.Session.Read` | ✅ once in a call, and by its id for what is not in it; not after a refusal at `AccessNone`, and not after anything but a refusal ([why this order](../plus/README.md#one-type-or-all-of-them)) | yes, with a fuzz target | Java server, which gives them in no other way | six of the seven above answer this request; for one type by its id there is none | no |
| Reading values of data blocks by name, several in one call, with an outcome for each | `plus.Program.Variable`, `plus.Session.Read`, `plus.Result`, `plus.Value` | ◐ no data block as a whole; no pointers ([per element](../plus/README.md#evidence-for-reading)) | yes, with fuzz targets, 196 decoder cases and the addresses of s7commplus-lean, and 216 values of s7-ground-truth | yes: 18 types, elements and members; Char in a type that is refused; no dates, times, system types and whole arrays. Java server: scalars, elements and members; it refuses whole arrays | nine of four CPUs, four of them said to be over TLS; most data types are in none | no |
| A value of another type than `Browse` found is an error | `plus.ErrValue` | ✅ | yes | yes | no | no |
| A best-effort check after the values that the CPU still describes the variables as it did for `Browse` | `plus.ErrStale` | ◐ no atomic guarantee: missed when the program is changed back before the CPU has answered the last request of the check on the way to the variable, also while the check is under way; no checksum of the symbol ([details](../plus/README.md#when-the-program-of-the-cpu-changes)) | yes, that gap included | two members that change places | no | no |
| Reading tags of the inputs, the outputs and the bit memory | the same, with the name of the area: `bit memory.Alarm` | ◐ no counters and timers: no source says how their values travel; none of an area whose name a data block has ([evidence](../plus/README.md#tags-of-the-areas)) | yes | Java server: four tags of the three areas. The other server has none | none; four CPUs are reported to answer, two of them over TLS | no |
| Reading structures, user-defined types, `DTL` and arrays of any kind as one variable | the same, and `plus.Structure`, `plus.Variable.Parts`, `plus.Variable.Dimensions`, `plus.Result.Parts` | ◐ read by their members and elements, 4,096 at most, which are not of one moment; no packed structures; one missing part leaves no value ([evidence](../plus/README.md#structures-and-arrays-by-their-parts)) | yes, with fuzz targets; three values of `DTL` of s7-ground-truth | structures, arrays of structures and of two dimensions with the Java server, a structure with the other one; more by hand. No `DTL` | only the array of DWord with one address | no |
| The elements of an array that the CPU refuses as a whole | `plus.Result.Parts` | ✅ once in a `Read`; when nothing else is good, not at `AccessNone` | yes | Java server | no | no |
| Polling | `plus.Session.Poll`, `plus.PollConfig`, `plus.PollRound` | ✅ in the application; every round is reported, changed or not ([cost and limits](../plus/README.md#polling)) | yes, on virtual time: slow rounds and reports, every way to end, changes that it does not see | by hand, both servers: four rounds each | no | no |
| Subscriptions: the CPU sends values when they change | `plus.Session.Subscribe`, `plus.Subscription`, `plus.Update`, `plus.LostError`, `plus.ErrSubscriptionClosed` | ◐ of values only, in data blocks and the three areas with tags; no structures and no other variables with parts; up to about 40 variables each; not every change is seen; each value waits for a check of names and types, as in `Read` ([what it promises](../plus/README.md#subscribing)) | yes, with fuzz targets and 235 decoder cases of s7commplus-lean: gaps, floods, a slow program, a program that is loaded at each moment around a value, each way to end | yes: first values, changes, an error, two members that change places, deletion. Java server: first values, also of tags, and deletion in the suite; changes, also of tags, and four changed programs by hand, on 2027-01-02 | two requests, a deletion and three notifications, of a PLC that is not named and of PLCSIM ([which](../plus/README.md#evidence-for-subscriptions)); no reply to the creation | no |
| Reading by the names of a TIA Portal project | — an example, `bind` in [plus/examples/project](../plus/examples/project/README.md) | ◐ code to copy, and no function; compares names, data types, limits and lengths; a match means that the names fit, not that the CPU runs the project; no user type by its name; no generated code | yes, each difference and each limit by name | yes: a recorded data block that it replays, against its public source; structures against a source of our own; no user types | one data block of a CPU 1512C-1 PN; not known whether over TLS | no |
| Check of the certificate, with an authority or pinned | `plus.Config.RootCAs`, `plus.Config.PinnedSHA256`, `plus.CertificateError` | ✅ | yes | yes | no | no |
| An error when TLS does not start or a session key is used, and nothing else tried | `plus.ErrTLSNotOffered`, `plus.ErrSessionKey` | ✅ | yes | a server without TLS: it ends the connection, `plus.ErrDisconnected` | no | no |
| End of a session, with its reason | `plus.Session.Close`, `Done`, `Err` | ◐ the sources disagree on the request that deletes it | yes | yes; it accepts any form | no | no |
| Keep-alive | `plus.Config.KeepAlive` | ◐ of TCP only: no source has one in the protocol | no | no | no | no |
| The access level that the CPU advertises. An unknown number, 0 included, is a case of its own, and so is a CPU that reports none | `plus.Session.Access`, `plus.Access`, `plus.ErrNoAccessLevel` | ◐ not verified: what the CPU says, at that moment; the meaning of the numbers rests on public implementations ([evidence](../plus/ACCESS.md)) | yes, with a fuzz target | yes: the number only; the server refuses nothing at any level. Java server: levels 0 and 4, and it refuses at level 4 | two, of a CPU 1214C and a CPU 1211C, both in sessions with a session key; none over TLS | no |
| An error beside each refusal when nothing good came and the advertised level needs a login | `plus.ErrAuthenticationRequired` | ◐ only at level 4, "no access"; not concluded from the code of a refusal | yes | no: the server enforces no level. Java server: yes | no | no |
| Whether all that was asked for is known: none listed, a part refused or not understood, or all that the CPU listed | `plus.Program.ListedBlocks`, `plus.Program.ListedTags`, `plus.Listing`, `plus.ErrEmptyProgram` | ◐ about what the CPU listed only: whether it hides blocks or tags is not known | yes | a part refused only | no | no |
| A report about a CPU for this project, without names, addresses and values | — the command [plus-report](../plus/README.md#reports-from-a-controller) | ✅ reads the access level, names and types, and no value | yes, with the errors that have names in them | yes | no | no |
| Login with a password | — | — deferred pending sufficient evidence ([what is known](../plus/ACCESS.md)) | n/a | n/a | n/a | n/a |
| Reading counters and timers; a data block or an area as a whole | — | — `plus.ErrUnsupported`; browsing lists them | n/a | n/a | n/a | n/a |
| Writing values | — | — not in this version; planned, and an ADR of its own comes first. [Tests hold that it only reads](../plus/README.md#what-is-held-by-tests) | n/a | n/a | n/a | n/a |
| Alarms, diagnostic data | — | — | n/a | n/a | n/a | n/a |
| Interfaces and code of blocks; upload, download, start, stop | — | — not planned; browsing gives the names of code blocks | n/a | n/a | n/a | n/a |
| Reconnecting by itself | — | — a session that ended stays ended | n/a | n/a | n/a | n/a |
| Server side | — | — | n/a | n/a | n/a | n/a |
| Session-key and plain sessions | — | — not planned | n/a | n/a | n/a | n/a |
