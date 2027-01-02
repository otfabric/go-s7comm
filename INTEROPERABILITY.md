# Interoperability

Evidence that go-s7comm works with S7 implementations it does not contain. Nothing here is a certification or a conformance claim, and both peers are libraries with a server and a client, not Siemens PLCs. Feature-by-feature status: [docs/FEATURE-STATUS.md](docs/FEATURE-STATUS.md).

## Peers

Both peers run from [s7comm-interop](https://github.com/otfabric/s7comm-interop) v0.12.0 (formerly snap7-interop; container contract 1.3, fixture schema 1.1.0), as multi-arch images pinned by digest in the [Makefile](Makefile) and [.github/workflows/interop.yml](.github/workflows/interop.yml).

| Peer | Implementation | Image digest |
|---|---|---|
| native | Snap7 1.4.3 from its official repository, [davenardella/snap7](https://github.com/davenardella/snap7) at `30f37da3114024a71ba93f7fd855c680b97a406f`, unmodified | `ghcr.io/otfabric/s7comm-interop-native@sha256:72baa48ac232f283aaa77ffe84e6c23803f5426dcba1ad4eef42ea72d601ac70` |
| python | python-snap7 3.9.1, its own engine in Python, no libsnap7 | `ghcr.io/otfabric/s7comm-interop-python@sha256:23e86a4ca68ba270008d60750194eaff0caff2909b14c99858d7aef04460c345` |

Upstream versions are from s7comm-interop `versions.yaml` at v0.12.0.

## Results

`interop.yml` runs the suite on every pull request, on linux/amd64 and linux/arm64. The suite runs all 22 fixtures vendored in [interop/testdata/fixtures](interop/testdata/fixtures) against both peers, at rack 0, slot 2, PDU size 480. Each server is restarted for each fixture.

| Fixture | Exercises | native | python |
|---|---|---|---|
| `basic-db` | DB read | pass | pass |
| `bit-access` | `ReadBit`, `WriteBit` | pass | pass |
| `concurrent-reads` | several clients on separate sessions | pass | pass |
| `floating-point` | IEEE-754 values in a DB | pass | pass |
| `integer-boundaries` | signed and unsigned limits in a DB | pass | pass |
| `large-read` | large single read within the PDU | pass | pass |
| `last-valid-byte` | read at the end of a DB | pass | pass |
| `markers-io` | marker read and write, input and output read | pass | pass |
| `multiple-dbs` | two DBs, write and read | pass | pass |
| `out-of-range` | rejected read and write | pass | pass |
| `read-only-reject` | rejected write | pass | pass |
| `reconnect-state` | memory kept across reconnect | pass | pass |
| `typed-values` | DB and markers with typed initial values | pass | pass |
| `unaligned-range` | unaligned multi-byte reads | pass | pass |
| `write-cycle` | write, read back, final state | pass | pass |
| `multi-item-read` | `ReadItems`, bits included, and `ReadMulti` over every area, odd lengths, per-item `0x05` and `0x0A`, 20 items | pass | pass |
| `multi-item-write` | `WriteItems`, bits included, with a refused item among accepted ones, read back with `ReadItems` and `ReadMulti` | pass | pass |
| `multi-item-read-only` | `WriteItems` with items for a read-only DB among read-write items | pass | pass |
| `word-lengths` | CHAR, WORD, INT, DWORD, DINT and REAL items, read and written with their type, alone and in one job | pass | pass |
| `pdu-negotiation` | `WithMaxPDU` 480, 960 and 2000, `PDUSize` 480 | pass | pass |
| `large-write` | a 452-byte write and a 462-byte read, one full PDU each | pass | pass |
| `block-list` | `BlockCounts` of every type | pass | pass |

`TestSnapInteropTypedItems` adds what the fixtures leave out: DINT writes, a REAL array over two requests, eight bits of one byte and random typed items, written with `WriteItems`, compared as bytes with `ReadDB`, and read back with `ReadItems`. It passes on both peers.

Recorded: a local `make interop` against the published v0.12.0 images (linux/arm64) on 2027-01-02: all 22 fixtures and the typed items passed on both peers. CI repeats it on linux/amd64 and linux/arm64 for every pull request.

### Generated code

`TestSnapInteropGenerated` starts Snap7's server, python-snap7's and `python-stock` with the data blocks of [s7-ground-truth](testdata/project/README.md), and reads them with code that `gen` wrote from the sources of that set. On 2026-12-31 (linux/arm64) each of the three gave all 533 values of 25 data blocks: 315 for the S7-1200 and S7-1500, 218 for the S7-300. The servers hold bytes and know no types, so this is evidence for the places and the transport; the values rest on the bytes that the author of that set reports to have read from controllers.

`TestSnapInteropGeneratedWrites` writes to the same three servers with generated code: 11 writes of Real, LReal, Bool, UInt, USInt, Int and Time, in a data block, an array and a structure of a type. After each one the whole data block is read and compared bit by bit. Then a value without a permission, NaN, and a data block whose marker was changed are refused, and nothing changes. On 2026-12-30 (linux/arm64) it passed on all three; CI repeats it on linux/amd64 and linux/arm64. It shows places, bytes and refusals of this library. It does not show how a CPU answers a write.

## The server, with clients of the references

`interop/clients_test.go` runs the clients of the same two images against package `server` of this commit. The server gets its memory from the fixture and its engineering values from the test, and the test compares what the client decoded.

| What | Snap7's client | python-snap7's client |
|---|---|---|
| 22 fixtures | 22 pass | 18 pass; `multi-item-read`, `multi-item-write`, `multi-item-read-only` and `word-lengths` have steps it cannot do, which are skipped and not counted |
| Identity, CPU state, protection level | pass | pass |
| Block counts; lists of 2 blocks, and of 300 in several packets; block info | pass | pass, without the two dates, which it does not decode in full |
| SZL list of 4,000 bytes in several packets | pass | pass |
| Refusals: a list, a block and a block type that the server does not have | refused | refused |

- A write to a read-only area gets `0x03` from this server. Snap7's client has no name for that code and reports "function refused by CPU"; python-snap7 names it.
- This found that Snap7's client read zeros for a DINT, without an error ([RELEASE.md](RELEASE.md), v0.28.0; [The form of a read answer](#the-form-of-a-read-answer)).
- python-snap7 follows Snap7's API and documentation, so the two clients are not fully independent of each other. Both are independent of this module.

### A simulated controller

`TestTwinReferenceClients` makes twins (package `twin`) from the sources of [s7-ground-truth](testdata/project/README.md), and the same two clients read them. On 2026-12-31 (linux/arm64) both read all 3,285 bytes of 25 data blocks as that set has them: 2,188 for the S7-1200 and S7-1500, 1,097 for the S7-300. In two of those blocks the string `StrEscapes` is zero, because its start value is not understood. Both clients identify a "Simulated PLC". They get the length of a data block from the twin of the S7-300 and a refusal from that of the S7-1500.

`TestTwinReferenceClientsWrite` writes to two data blocks: one takes the value, and the one with `READ_ONLY` refuses it with `0x03` and keeps its bytes.

`TestTwinReferenceClientsFaults` has a fault that comes with a write. What the two clients reported on 2026-12-31, and whether the write took effect:

| Fault | Snap7 | python-snap7 | The write |
|---|---|---|---|
| Refused with `0x03` | refused by the CPU, without a name for the code | write-protected | not done |
| The answer after one second | success | success | done |
| No answer | timeout | timeout | not done |
| Done, and no answer | timeout | timeout | **done** |
| Disconnected | timeout, after 5 s, or connection reset | connection closed | not done |
| Done, and disconnected in the middle of the answer | timeout, after 5 s | connection closed | **done** |
| Simulated restart | timeout, after 5 s, or connection reset | connection closed | not done |
| Another project | success | success | done, **in the other project** |

- No client can tell the lines with "done" and "not done" apart when it gets no answer. That is so for each S7 client: it has to look at the value.
- Snap7's client reports a connection that ends as a timeout, or as `Connection reset by peer`. The server closes it in the ordinary way both times: a plain TCP client saw that in all of 180 tries. The difference is a race in the client: `TMsgSocket::WaitForData` takes the end for a reset when it is there already as the client begins to wait, and runs into its timeout else. The test accepts both for these two faults, and for no other client or fault.
- Neither client notices another project, and neither says that it does. Generated code of this module compares the data block before it writes.
- The next client is served after each of them.

This shows that the bytes from the project arrive with clients that others wrote. It does not show what a CPU does.

### The form of a read answer

What the server's choice of data transport size rests on, by the type of the item. `TestReadAnswerForms` pins every row, and that Snap7's and Wireshark's reading of the length give the same bytes.

| Item | Data transport size, length | Rests on |
|---|---|---|
| BIT, BYTE, WORD, DWORD, REAL, TIMER, COUNTER | `0x03` bits; `0x04` bits (BYTE, WORD, DWORD); `0x07` bytes; `0x09` bytes (TIMER, COUNTER) | Recorded CPUs, byte for byte (`TestCaptureReplayMatchesRealCPUs`) |
| CHAR | `0x09` bytes | Snap7's server; no recorded CPU |
| INT | `0x05` bits | Snap7's server; no recorded CPU |
| DINT | `0x05` bits | Snap7's server; no recorded CPU. Not verified against Siemens hardware: a real CPU may send `0x06`, which this client reads with its length in bytes, as Wireshark does |

## Differences that the fixtures normalise

- DINT data is written as INTEGER (`0x05`, length in bits). Both peers refuse it as DINTEGER (`0x06`) with the length in bytes, and native Snap7 answers a DINT read with `0x05`. No recorded client writes a DINT.
- Native Snap7 finds the item after a REAL or CHAR item of a Write Var job in the wrong place, because it takes a length in bytes for one in bits, and refuses it with `0x07` ([LIMITATIONS.md](LIMITATIONS.md)). Snap7's client sends the same bytes as this module. `TestSnapInteropTypedItems` ends its calls to native Snap7 after such an item; python-snap7 takes them all in one call. Snap7's own client gets the same refusal from Snap7's own server, built from its repository on 2026-12-30; a report of it is open there ([davenardella/snap7#4](https://github.com/davenardella/snap7/issues/4)).
- `pdu-negotiation` asks for 480 bytes or more. Below 480, native Snap7 grants 480 whatever is asked and python-snap7 grants the smaller size (s7comm-interop `docs/COMPATIBILITY.md`), so the fixtures do not cover it.

- A rejected write to read-only memory is reported by both adapters as item code `0x0A`, normalised to `address-out-of-range`. Stock Snap7 has no code for refused access (`0x03`), so this suite does not exercise it against the peers; the Self-interop workflow does, against go-s7comm's own server.
- The harness's python adapter answers Read Var and Write Var itself, aligned with Snap7, so a pass of `python` is not evidence for python-snap7 by itself. `python-stock` is the same image with python-snap7's own handlers. It gives the same results, except for a write to a read-only area: `0x03`, as the recorded S7-1200 sends it, where `python` copies Snap7's `0x0A`. For that code the agreement of `native` and `python` is by construction, not two observations.

## Recorded traffic of real CPUs

[testdata/captures](testdata/captures/README.md): 26 captures between a CPU 315-2 PN/DP (6ES7 315-2EH14-0AB0, V3.2.7), an IM151-8 PN/DP CPU (6ES7 151-8AB01-0AB0, V3.2.6), an S7-400, another S7-300 and a CPU 1214C DC/DC/DC (S7-1200, V4.2), and six clients (Snap7, STEP 7 5.5, TIA Portal V13, WinCC Advanced, libnodave, python-snap7). These are real devices, recorded by others, and replayed; no live PLC is involved ([TESTING.md](TESTING.md#recorded-traffic-of-real-cpus)).

| What | Result |
|---|---|
| Every S7 PDU (14,397) | decodes; counts per file equal Wireshark 4.6.9 |
| Read Var answers of the CPUs (9,068 items) | every successful S7ANY item has the requested length (BIT, BYTE, INT in bits; DINT, REAL, OCTET STRING in bytes) |
| DBREAD requests of WinCC to the S7-400 (84: 43 one-range, 1 two-range, 40 three-range) | all parse (`wire.ParseReadVarDBRead`); every answer holds per range the return code and the requested bytes |
| Requests the encoders build | byte for byte the requests of Snap7, TIA Portal and libnodave: setup, Read Var, SZL, SZL follow-up, block count, list and info, start upload, upload, end upload |
| Client against the CPU 315-2 PN/DP's recorded answers | `Identify`, `GetCPUState`, `BlockCounts`, `UploadBlock` (SDB 0) give the values Snap7 logged in the same session; `ListBlocks` (SFC in two packets), `GetBlockInfo`, `GetProtectionLevel`, `ReadDiagBuffer` give the values Wireshark decodes; `ReadProfile` gives all of it in one call, from two recordings of that CPU |
| Client against the IM151-8 PN/DP CPU's recorded answers | `Identify`, `GetCPUState`, `ReadDiagBuffer`, `BlockCounts`, `ListBlocks` |
| Server, every recorded Setup Communication, Read Var and Write Var job | the CPU's answer byte for byte, every one: 27 setups (AmQ as granted), 3,411 reads (including 86 of timers and counters and 84 DBREAD jobs of the S7-400), 2,082 writes (including the refused timer and counter write and the S7-1200's refused write to a write-protected DB) |

A CPU 315-2 PN/DP refuses a write to its timers and counters with item code `0x03` (object access is not allowed) while it reads them; it answers `0x0A` for a DB that does not exist. A CPU 1214C (S7-1200, V4.2) refuses a write to a write-protected DB with `0x03` too, the code package `server` sends for a read-only DB ([ERRORS.md](ERRORS.md#refused-access-item-codes-and-header-errors)).

The server's SZL and block answers: given the CPU's values, all 530 recorded answers byte for byte (376 SZL, 21 block counts, 81 block lists, 52 block infos), except the sequence number and the data unit reference, which each CPU chooses.

## Not covered

DBREAD and the server's timers and counters have no interop peer: neither Snap7 nor python-snap7 implements DBREAD, s7comm-interop's fixtures have no timer or counter areas, and Snap7's server maps timer addresses differently (`Start >> 1`) and accepts the writes a real CPU refuses. Their evidence is the recorded traffic above.

No independent peer and no recorded traffic covers these; they are tested only against the fake server, if at all: timers and counters through the client, `Discover`, `ProbeRackSlots`, `CompareRead`, `ProbeReadableRanges`, writes of more than one PDU. Reads of more than one PDU are in no fixture; `TestSnapInteropGenerated` has some, such as a data block of 1,168 bytes with a PDU of 480. s7comm-interop lists them as deferred or client-side (`docs/go-s7comm-coverage.md`).

## S7commPlus (module plus)

The client of [module plus](plus/README.md) against the test server of [s7commplus-python](https://github.com/gijzelaerr/s7commplus-python) (MIT) v0.11.0. The suite builds its image from a base image pinned by digest and packages pinned by hash ([plus/interop/testdata/python](plus/interop/testdata/python/Dockerfile)). The servers of s7comm-interop are [another suite](#the-two-servers-of-s7comm-interop).

This is interoperability with a simulator. It is no validation with a real controller, of which there is none, and no recorded traffic: those are listed apart in [what module plus rests on](plus/README.md#what-this-rests-on).

| What | Result |
|---|---|
| Session opened and closed, the certificate checked with an authority, with a pinned digest, and not at all; the name of the device; TLS 1.3 | pass |
| Eight sessions at once | pass |
| Unknown authority, another name, another digest | refused, `plus.ErrCertificate` |
| A server without TLS. It says yes to the start of TLS and ends the connection at the first record | refused, `plus.ErrDisconnected` |
| The server killed while a session is open | the session ends, `plus.ErrDisconnected` |
| Browsing a data block that the server declares, with 16 scalar types, String and WString; a function block, a function and an object of an unknown class by name | pass |
| Browsing a data block without a type, and the areas, which the server does not have | refused, and in the result with the return value; `ListingPartial` for the blocks and for the tags |
| Reading a known value of each of the 18 types that the server can declare, in one request and in several | pass, but for Char: the server sends a Byte, where the source of S7CommPlusDriver has a USInt, and `plus` refuses that with `plus.ErrValue` |
| Reading elements of arrays of one and two dimensions, and members of structures in arrays, in the replayed types of the next line, between items that the server refuses | pass. The server was told the numbers of the elements; it does not count them itself |
| The access level that the server is told to report: 1, 3, 4, and two numbers that `plus` does not know, 0 and 70000. A server that is told none answers with something else | the same number, and `plus.AccessUnknown` for the last two; `plus.ErrNoAccessLevel`. The reply of the server ends without the four zero octets that end the recorded ones, and `plus` accepts both |
| Two members get each other's number after `Browse` | their values are dropped, `plus.ErrStale`; the others are read |
| A subscription of every type that the server can declare: the first values, two that the server changes, deletion, and a second subscription beside it. A variable that the server refuses, beside a good one and alone | pass; Char as above; the refused one has an error of its own, and alone it fails `Subscribe` |
| Two members get each other's number while a subscription runs | the server sends their values under the wrong names; none of them is given, and the subscription ends with `plus.ErrStale` |
| Browsing arrays, structures and a user-defined type. The server cannot declare them: it replays types that were recorded from one CPU, a 1512C-1 PN; whether they came over TLS is not known ([provenance](plus/internal/wire/testdata/s7commplus-python/README.md)) | pass |
| The [example with a project](plus/examples/project/README.md): the public source of a recorded data block, `GT_Array_Opt`, against that recording, replayed. 58 of 88 names fit, 18 are not in the recording, and 12 have a type that it lacks | pass; with one change in the source for each thing that is compared, refused |
| The same example reading: elements of arrays; members of structures, against a source that we wrote; and values after two members changed places, once refused and after a new `Browse` right | pass |
| [Generated code](plus/README.md#by-the-names-of-a-tia-portal-project): the program in [plus/examples/project/typed](plus/examples/project/typed), with 19 scalars and texts, and three arrays of structures of the recorded types as Go types. And twelve arrays of `GT_Array_Opt` from its public source, compared with the recording | pass; Char as above. An array of which the server refuses parts has an error and no value. Three arrays that the recording does not have, or has without their type, are refused |

Run on 2026-12-31 on linux/arm64 with `make plus-interop`, and the lines about subscriptions and generated code on 2027-01-02; `interop.yml` repeats it on linux/amd64 and linux/arm64 for every pull request.

**What it does not show.** The server refuses nothing at any access level, so nothing here shows what a level allows. The server is an emulator for the tests of its own client. It does not look at what the request that creates the session has in it, and accepts any form of the request that deletes it. Replayed types show that the client asks for them as the server expects, and nothing more about the types. For long replies the server is set to split them into frames of 900 octets: by itself it sends one COTP data unit that is larger than the 1,024 octets it has agreed to, and go-cotp refuses that. It shares its origin with the other public implementations, so passing against it is interoperability and not independent evidence. No CPU took part, and there is no recording of a whole TLS session of one. The server answers reads with values of its own; dates, times and system types it cannot declare, nor whole arrays.

### The two servers of s7comm-interop

[s7comm-interop](https://github.com/otfabric/s7comm-interop) v0.12.0 has nine fixtures for S7comm-plus over TLS and two servers for them. Their images are not published. `make plus-harness` builds both from that release, pinned by its commit.

| Adapter | Server |
|---|---|
| java | the Java server of monindo, s7comm-java-server 0.2.2 (AGPL-3.0), in a container of its own |
| plus-python | the emulator of s7commplus-python 0.11.0 (MIT) |

| Fixture | java | plus-python |
|---|---|---|
| session: the device, TLS 1.3, the pinned certificate and another one, the blocks, a second session, four at once | pass | pass |
| scalars: 19 members, and a name that is not there | pass | **Char** comes as a Byte: `plus.ErrValue`. The other 18 pass |
| structures: arrays of one and two dimensions, structures in structures, an array of structures | pass, by element and as a whole. The server refuses the array `Plant.Ints` with one address (0x8020AB001992FF01), and `plus` then reads its four elements: `Result.Parts` is 4 | not declared by the server |
| text-arrays | **no length**: the server gives 10 and 0. `Browse` shows the array with an `Err` that is `plus.ErrProtocol`, and its two elements are not read | not declared |
| areas: two tags of the bit memory, one of the inputs and one of the outputs | pass | not declared |
| access-refused: level 4 | pass: the list of blocks is refused, `plus.ErrAuthenticationRequired` | the level is right, and **the server refuses nothing**: the blocks are listed |
| type-by-number | pass, with all types at once: the server refuses a type by its id | pass, by its id |
| recorded-structures: seven elements with a value | not declared | pass. One structure has a value for each of its members, and passes as a whole |
| other-blocks | not declared | pass |

The three in bold are the known differences. The suite holds each one exactly, and [fails](TESTING.md#the-two-servers-of-s7comm-interop) when one changes or goes away. The harness reads the level 0 of its fixtures as full access; `plus` reports the same number, and `plus.AccessUnknown`, because no document says what 0 means. The harness has the bare name of a tag, `Alarm`; `plus` has the area before it, `bit memory.Alarm`, and the suite looks for that name.

The fixtures ask for single values, and for one array as a whole. The suite also reads every array and every structure as a whole, and compares it with its single values, each read by its own name. In `structures` these are three arrays, two structures, an array of structures and its two elements, and all single values are the ones that the server declares. The suite holds how each of them was read: by how many parts, and whether the whole was refused first. It also holds the return value of each such refusal, from the debug log of the session: the result has the elements, and nothing of it. There is one more, by plus-python in `recorded-structures`: 0x8104 for `Recorded.IntArr`, of which that server has no value.

Generated code is asked for the same values, in `TestGenerated`: of `scalars`, `structures` and `areas` from the Java server, and of `scalars` and `recorded-structures` from plus-python. The code is for files that we wrote in the form of an export, with the number of the data block `Plant`. Every name fits, each value is the one that the fixture declares, in its Go type, and the first values of subscriptions are too. Char is the difference above.

Everything that is read is subscribed to as well: what the steps read, the tags included, and every single value of the arrays and structures. Each first value has to be the one that was read, or to have the same kind of error, and both servers confirm each deletion. The array that the server refuses with one address is refused here too, and what has no address of its own is `plus.ErrUnsupported`. No fixture has a value that changes.

Run on 2027-01-02 on linux/arm64; `interop.yml` repeats it on linux/amd64 for every pull request.

**What it does not show.** Both servers are simulators, and they share sources: the Java libraries name HarpoS7 and s7commplus-python, and s7commplus-python has parts of HarpoS7 and data of S7CommPlusDriver. Where they agree, they may repeat one reading of the protocol, so this is no independent validation of it, and none with a CPU. Where they differ, neither says what a CPU does.

## Our own server (not a peer)

s7comm-interop publishes go-s7comm's own `server` package behind the same contract as `ghcr.io/otfabric/s7comm-interop-otfabric` (adapter `otfabric`, `independentEngine: false`), built from the latest go-s7comm release. The manual **Self-interop** workflow runs this repository's client against its `:latest` and logs the digest. A pass there shows that the client and a released server of this library agree on the wire; it is not independent verification and adds nothing to the results above. Some fixture steps differ on purpose, listed in `knownDifferences` in [interop/runner.go](interop/runner.go), by item for a multi-item step. The server answers a write to a read-only area with `0x03` (write-protected, the Siemens code, and what a recorded S7-1200 sends), where both peers send `0x0A`: step 1 of `read-only-reject` and items 1 and 2 of `multi-item-read-only`. s7comm-interop classifies it as an intentional difference ([COMPATIBILITY.md](https://github.com/otfabric/s7comm-interop/blob/main/docs/COMPATIBILITY.md#write-to-a-read-only-area-0x03-and-0x0a)); the codes are compared in [ERRORS.md](ERRORS.md#refused-access-item-codes-and-header-errors).

Last run, 2027-01-02: Self-interop passed ([run 53297877526](https://github.com/otfabric/go-s7comm/actions/runs/53297877526)), the client of v0.34.0 against `s7comm-interop-otfabric:v0.34.0` (`sha256:6a5ec93cdf6994cb1c53f9a952fe1adf4b1de5be99e2d853f468cba5abe87896`), with the differences above and the writes of generated code. The image of v0.30.0 is the only one against which those writes fail: its adapter does not tell a client the length of a data block. An image is not replaced. Images up to v0.27.0 have the name `snap7-interop-otfabric`.

## Reproduce

```sh
make interop                                  # all fixtures, both peers
make plus-interop                             # S7commPlus, module plus
make plus-harness                             # S7commPlus, the two servers of s7comm-interop
SNAP_INTEROP_FIXTURE=basic-db make interop    # one fixture
```

Requires Docker. Options: [TESTING.md](TESTING.md#interoperability-suite). To refresh fixtures, see [interop/testdata/README.md](interop/testdata/README.md).
