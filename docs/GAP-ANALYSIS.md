# Gap analysis, state of 2026-12-30

What go-s7comm, s7commctl and the harness have today, what the [roadmap](ROADMAP.md) needs from them, and what is missing. First edition. It was written from the code, the tests and the documents of the three repositories at the commits below, from two test runs made for it, and from the sources named in each section.

Nothing here was tested with a Siemens PLC, and nothing is a conformance claim.

## Evidence classes

Every statement about a feature is one of these, and they are not the same thing:

| Class | Means |
|---|---|
| Own tests only | Implemented, and tested with the client and the server of this module. Both sides can share a mistake |
| Independent implementation | Tested with software that was not written here, in the interoperability suite |
| Recorded device traffic | Checked against traffic that somebody recorded from a CPU. A recording shows what a device once did, and is no test with one |
| No evidence | Not implemented, because nobody shows the bytes |

## 1. Baseline

Recorded on 2026-12-30. It does not change; later results are compared with it.

| Repository | Commit | Release | Policy | Notes |
|---|---|---|---|---|
| go-s7comm | `6701904` | v0.27.0, and three commits after it (harness pin v0.9.0 with 22 fixtures, protocol introduction, policy 1.12) | 1.12 | go-cotp v1.4.4, go-tpkt v1.2.2 (through go-cotp), Go 1.26 |
| s7commctl | `7a8248f` | v0.14.2 | 1.11 | on go-s7comm v0.27.0 |
| snap7-interop | `1212079` | v0.9.2 | 1.11 | contract 1.1, fixture schema 1.1.0 |
| engineering | `70e11de` | v1.13.0 | | policy 1.12 is the newest that a repository here pins |

No pull request is open in any of the three.

### References of the harness

| Adapter | Engine | Pin at v0.9.2 | Role | Licence |
|---|---|---|---|---|
| `native` | Snap7, fork of SCADACS, C++ | revision `f6ff90317ca5d54250f4dcd29209689a74e26d82` | server | LGPL-3.0-or-later |
| `python` | python-snap7, its own server in Python, without libsnap7 | 3.9.0 | server | MIT |
| `otfabric` | go-s7comm's `server`; not a reference | go-s7comm v0.27.0 | server | MIT |

go-s7comm pins the images of v0.9.0, which has python-snap7 3.8.0:

| Image | Digest | Platforms |
|---|---|---|
| `ghcr.io/otfabric/snap7-interop-native` | `sha256:bd70eca6c37cd6cf1e79dfd3e41eacc80fcca5cc2d965dbb713a19505538ad94` | linux/amd64, linux/arm64 |
| `ghcr.io/otfabric/snap7-interop-python` | `sha256:568fb64c14a51126b17fd5b63a2dff68b003e517189226c1a6b743508f5740df` | linux/amd64, linux/arm64 |

Both were read from the registry on 2026-12-30 without a login.

### Results

| Run | Where | Result |
|---|---|---|
| `make test` (unit, end to end, recorded traffic; race detector) | go-s7comm `6701904`, Go 1.27.5, darwin/arm64 | all eight packages pass |
| `make interop` | the same commit, the two digests above, containers linux/arm64 | 22 fixtures on 2 peers: 44 of 44 pass |

Not run for this baseline: linux/amd64 (CI runs it on every pull request), the Self-interop workflow, and the harness's own `make interop` at v0.9.2. The rename ([ADR 0003](adr/0003-harness-rename.md), step 1) records those before anything is renamed.

### Recorded traffic

`testdata/captures`: 26 captures, 14,397 S7 PDUs, checked by SHA-256, from three public sources. All of it is classic S7comm.

| Device | Firmware | Clients | What the traffic holds |
|---|---|---|---|
| CPU 315-2 PN/DP (6ES7 315-2EH14-0AB0) | V3.2.7 | Snap7, STEP 7 V5.5, TIA Portal V13, WinCC Advanced | setup, Read Var, Write Var, SZL lists, block counts, lists and info, upload of SDB 0, diagnostic buffer, protection level; also password, download, stop, copy RAM to ROM, flash LED |
| IM151-8 PN/DP CPU (6ES7 151-8AB01-0AB0) | V3.2.6 | not stated | SZL, CPU state, diagnostic buffer, block lists, clock, download of DB 1 |
| S7-300, model not in the traffic | | libnodave | reads and writes of several areas |
| S7-400, model not in the traffic | | WinCC Advanced | DBREAD, DB writes, alarms, CPU state |
| CPU 1214C (S7-1200) | V4.2, as the poster says | python-snap7 | one refused write to a write-protected DB |

**No capture holds S7commPlus**, and none holds a classic session with an S7-1500.

## 2. What is there

### Library

| Area | Has | Evidence |
|---|---|---|
| Session | TCP, COTP class 0 through go-cotp, Setup Communication, rack and slot or TSAP, PDU size, custom dialer, request timeout, rate limit | independent; recorded |
| Bytes and bits | DB, I, Q, M, timers and counters; `ReadArea`/`WriteArea` split over several PDUs; `ReadMulti`/`WriteMulti` with at most 20 items and a result for each | independent, except the split over PDUs, timers and counters (own tests; recorded for the server) |
| Outcomes | `ReadResult.Status`, `S7Error`, `ErrNotConnected`, `ErrClosed`; a call that is given up after its request was sent ends the session; no automatic reconnect and no repetition | own tests (lifecycle rows L1 to L16, callbacks C1 to C12) |
| Inspection | `Identify`, `GetCPUState`, `GetProtectionLevel`, `ReadDiagBuffer`, `BlockCounts`, `ListBlocks`, `GetBlockInfo`, `UploadBlock` | recorded (CPU 315-2 PN/DP, IM151-8); `BlockCounts` independent |
| Scans | `Discover`, `ProbeRackSlots`, `ProbeReadableRanges`, `CompareRead` | own tests |
| Values | `model/codec`: Bool, Byte, Word, Int, DWord, DInt, Real, String | own tests; fuzz |
| Restriction | `WithAllowedJobs`, `WithAllowedUserdata`: a client that may only read | own tests |
| Server | Setup, Read Var and Write Var on DB, I, Q, M, T, C; DBREAD; `Admit`, `CheckRead`, `OnWrite`, events, limits | every recorded job of real CPUs byte for byte; the harness's probe |

### Command line

`discover`, `identify`, `read`, `write`, `blocks`, `list`, `block info`, `block upload`, `diagnostic`, `fingerprint`, `probe rackslot`, `scan read-ranges`, `compare read`, `profile`, `record`, `sniff`, `pcap-decode`, `replay`. Typed values: BOOL, INT, DINT, REAL, STRING. Writes need `--dangerous` and a confirmation.

`replay` answers with raw frames from a script, one client, one answer for each request. It does not use the library's `server`. s7commctl publishes no container image.

### Harness

Two reference servers and our own behind one contract; 22 fixtures compiled to bytes; a probe that is independent of go-s7comm; results as `interop-result-v1`; known differences by step and item; a workflow that looks for new upstream releases every day. The contract is server-only: no adapter is a client.

## 3. Gaps

Each gap has the milestone that closes it and where its result will be verified. "Peer" is an independent implementation in the harness; "capture" is recorded traffic; "twin" is the simulator of M3, which is our own code and counts as own tests.

### Classic client and values (M1)

| ID | Gap | Today | Verified by |
|---|---|---|---|
| C1 (closed by pull request 1.1) | Value types beyond eight. Missing: SInt, USInt, UInt, UDInt, LInt, ULInt, LWord, LReal, Char, WChar, WString, S5Time, Time, LTime, Date, Time_Of_Day, LTOD, Date_And_Time, DTL, LDT | `model/codec` | the documented formats; fixtures compiled by the harness; peers that have typed access (python-snap7's `util`) |
| C2 (closed by pull request 1.1) | Decoders guess on bad input: too few bytes give 0, `false` or `""`, and `DecodeString` cuts a length that does not fit | `model/codec/codec.go` returns no error | own tests, fuzz. The old functions stay; new ones return an error |
| C3 (closed by pull request 1.2) | Typed items on the wire: the client sends bytes only, no WORD, INT, DWORD, DINT or REAL item, and no bit item in a multi-item job | `INTEROPERABILITY.md`, "Differences that the fixtures normalise" | peers (`word-lengths` shows that both servers answer them alike) |
| C4 (closed by pull request 1.2 for the wire: arrays by count, structures as their bytes; the layout itself comes with M2) | Arrays and structures where a layout is given | none | M2's layout rules; peers through compiled fixtures |
| C5 (closed by pull request 1.2) | A batch of typed items planned over PDUs, with an outcome for each item and none repeated | `ReadMulti` stops at 20 items; no planner | peers; the split read is also independent then. How many items a CPU takes is not known: no recording shows it |
| C6 (closed by pull request 1.5) | A session that reconnects, and says what is known about the operation that was in flight | repeated `Connect` by hand | own tests; twin faults (M3) |
| C7 (closed by pull request 1.5) | Polling of chosen variables with change detection, in the application layer, named polling | `s7commctl record` writes periodic reads to a file | own tests; twin |
| C8 (library: closed by pull request 1.5; `s7commctl profile` uses it since v0.15.0) | One read-only profile of a controller: identity, state, protection, blocks, diagnostics, in one call and one document | `s7commctl profile`, `fingerprint`, `identify` each give a part | captures; peer for the parts that peers serve |

### Server (M1, M3)

| ID | Gap | Today | Verified by |
|---|---|---|---|
| S1 (closed by pull request 1.3) | Read-only engineering services: SZL identity and state, block counts, lists and info, diagnostic buffer. All are answered `0x8104` | `LIMITATIONS.md` | captures: the requests and answers of two CPUs exist byte for byte. Snap7 and python-snap7 clients as peers, once the harness has a client role (I1) |
| S2 | A data model with names and types, start values, and values that change | bytes registered by the host | twin; peers read it |
| S3 | Faults on demand: late or lost answers, refusals, a lost connection, a changed project | none; tests build their own | own tests |
| S4 | No third-party client has been run against the server | `LIMITATIONS.md`, "Verification" | I1 |

### Project model and generated code (M2)

| ID | Gap | Verified by |
|---|---|---|
| P1 (closed by pull requests 2.1 and 2.3) | Offsets in the XML of TIA Portal Openness are not used, see P5; instance data blocks are left out | fixtures in `testdata/project`; [ADR 0001](adr/0001-project-model.md) |
| P2 (closed for the length) | What is where inside a system type (`IEC_TIMER` and others) is not known, so its values are not read | [DATA-TYPES.md](DATA-TYPES.md) has every type of STEP 7 V20, compared with the code by a test. Siemens documents the length of 21; one real export agrees for the timer, 16 bytes; a measured case that can be kept is missing |
| P5 | No Openness export with offsets that may be redistributed | somebody who can make one |
| P3 (closed by pull requests 2.5a, reads, and 2.5b, writes) | Open: writes with a real controller | golden files; compile and vet; the peers' servers with the bytes of s7-ground-truth; for what is open a bench with controllers |
| P4 (closed by pull request 2.1 for the list of what was left out) | No comparison of two projects | golden files |

### S7commPlus (M2+)

See [section 5](#5-s7commplus) and [ADR 0002](adr/0002-s7commplus-profile.md).

### Command line (M2 to M4)

| ID | Gap | Today |
|---|---|---|
| L1 (`project` closed with s7commctl v0.15.0, `generate go` with v0.16.0) | `project inspect`, `validate`, `diff`; `generate go` | closed |
| L2 (closed with s7commctl v0.17.0) | A server from a project and a scenario, with a readiness check | `serve`, and `serve --check` |
| L3 (closed with s7commctl v0.18.0) | A public image `ghcr.io/otfabric/s7commctl` | for linux/amd64 and linux/arm64 |
| L4 | Snapshots: capture, compare, validate | `record`, `compare read` |
| L5 (closed with s7commctl v0.15.0) | The typed values of C1 | five types |

### Harness (M0, M1, M2+)

| ID | Gap | Today |
|---|---|---|
| I1 | **No client role.** Our server is tested by one other client, the harness's own probe | closed: contract 1.2 has the role, and `interop/clients_test.go` runs both clients against our server |
| I2 | Agreement of the two references on out-of-range access, read-only access and bit writes is by construction: the python adapter changes stock python-snap7 to match Snap7. Closed by harness v0.10.0 and `python-stock`: python-snap7's own handlers give the same results by themselves, except for the code of a refused write to a read-only area | go-s7comm `INTEROPERABILITY.md` |
| I3 | No fixture for timers, counters, SZL, CPU state, block lists (beyond counts), block info, upload | "deferred" in the harness README |
| I4 | Third and further engines | [section 4](#4-references-for-classic-s7comm) |
| I5 | The name, and the three consumers | [ADR 0003](adr/0003-harness-rename.md) |
| I6 | No ledger of evidence by feature and pairing | `FEATURE-STATUS.md` has one column "Independent" |
| I7 | go-s7comm pins harness v0.9.0, go-otfp v0.4.2; the harness is at v0.9.2 | closed: both pin v0.10.0 |

### Documents that are behind (not changed by this roadmap)

Found while reading. They are listed so that the baseline stays what it was, and are corrected with the first change to each file.

| File | Says | Is |
|---|---|---|
| go-s7comm `docs/FEATURE-STATUS.md` | "Status: v0.19.0"; versions up to v0.19.x on harness v0.6.1; "all 15 fixtures" | v0.27.0, harness v0.9.0, 22 fixtures (`INTEROPERABILITY.md` and `LIMITATIONS.md` are current) |
| go-s7comm `INTEROPERABILITY.md` | last Self-interop run: v0.12.0, 15 fixtures (2026-11-07) | a local run with v0.27.0 is described beside it; the workflow has not run since |
| snap7-interop `README.md`, `docs/go-s7comm-coverage.md` | open: "Wire go-s7comm CI to pinned GHCR digests" | done: `interop.yml` runs on every pull request |
| snap7-interop `README.md` | "two independent implementations" | true of the engines; see I2 for three behaviours |
| s7commctl, snap7-interop | policy 1.11 | go-s7comm is on 1.12 |

## 4. References for classic S7comm

Checked on 2026-12-30 at each project's repository or registry. An engine counts when it has its own code for the wire. A wrapper around Snap7 is Snap7.

| Engine | Licence | Latest | Client | Server | For the harness |
|---|---|---|---|---|---|
| Snap7 (the harness uses the SCADACS fork) | LGPL-3.0-or-later | 1.4.3 upstream; the fork has no releases | yes | yes | Server today. **Client next** (M1, 1.4): the same engine as the `native` server, so it is new evidence only against our server and against python-snap7 |
| python-snap7 | MIT | 3.9.1 (the harness pins 3.9.0, go-s7comm's digests have 3.8.0) | yes | yes | Server today, client next. Since 3.0.0 it does not use the C library |
| Apache PLC4X, S7 driver | Apache-2.0 | plc4j 1.0.0 on Maven Central; the Go driver has no release | yes | no | **A third lineage**, as a client in a JVM container |
| Sharp7 | MIT | NuGet 1.1.84 | yes | no | Candidate; by the author of Snap7, in C# |
| S7netplus | MIT | v0.20.0, 2023-08 | yes | no | Candidate, widely used, slow to change |
| gos7 | BSD-3-Clause | no tags | yes | no | Candidate; pinned by commit if taken |
| nodeS7 | MIT | 0.3.18, last commit 2022 | yes | no | Not now |
| libnodave | LGPL-2.0-or-later | last commit 2012 | yes | no | Not built; its traffic with an S7-300 is in the captures |
| s7-go, s7-c, s7-rust and others of one author | MIT | v0.2.0 and younger, December 2026 | yes | yes | The lineage of python-snap7: a further implementation, and not a further origin |
| monindo s7comm-java-client and -server | AGPL-3.0 | v0.2.1, 2026-12-28 | yes | yes | Code of its own, days old; for S7commPlus it names HarpoS7 and s7commplus-python as sources. The harness may run its server as a container, not linked; whether an image is published is open ([ADR 0002](adr/0002-s7commplus-profile.md), question 5). Its own matrix already lists go-s7comm's test server as a peer |
| conpot | GPL-2.0 | v1.0.0 | no | honeypot | Not a reference: it imitates, on purpose |
| node-snap7, rust-snap7, OpenPLC's S7 server | | | | | Wrappers of Snap7 |

**A newer Snap7 for the `native` server.** The harness pins a fork whose last commit is of April 2017. On 2026-12-30 the adapter was built, unchanged, with the official repository at `30f37da3114024a71ba93f7fd855c680b97a406f` (version 1.4.3, 2025-07-14) and ran this module's whole suite on linux/arm64: every fixture passes, `multi-item-read-only` too, which ends the pinned server with SIGSEGV when it is read a second time. So the exception for that fixture can go when the pin moves. The one for items after REAL and CHAR data stays until Snap7 is corrected ([davenardella/snap7#4](https://github.com/davenardella/snap7/issues/4)). The pin moves with a harness release of its own after the rename, with a build for amd64 as well, and the results of the old pin stay in the baseline above. The official repository has open reports of memory errors with malformed requests, so the image stays what it is now: a peer for tests, on loopback.

So there are two server engines that can be used as references today, and they are in the harness. On the client side there are at least four lineages (Snap7, python-snap7, PLC4X, and the C# and Go clients), and none is in it: gap I1.

None of the candidates was built for linux/arm64 for this analysis.

## 5. S7commPlus

At the baseline nothing of it existed in the three repositories; slice 1 is in module [plus](../plus/README.md) since. [ADR 0002](adr/0002-s7commplus-profile.md) has what was found and what is proposed. In short:

| Question | Answer |
|---|---|
| Is there a specification | No. Everything known was worked out from traffic, and most of it goes back to one origin |
| What can be built with standard cryptography | Sessions over TLS: S7-1500 from V2.9, S7-1200 from V4.5, projects from TIA Portal V17 |
| What cannot | The older session-key kind: it needs key material from Siemens software. Not planned, at any time |
| Is there a server for CI | Yes: the test server of s7commplus-python (MIT). It has no arrays, structures or UDTs |
| Is there a client that was not written here | Several. s7commplus-python and s7commplus-go (MIT) first |
| Is there recorded traffic | From before TLS only. None of a TLS session with its keys |
| Was anything tested with a CPU | Not by this project |

| ID | Gap | Milestone |
|---|---|---|
| X1 | Session over TLS | M2+, slice 1: in module [plus](../plus/README.md), not tested with a CPU |
| X2 | Browsing of names and types | slice 2 |
| X3 | Typed reads by name | slice 3 |
| X4 | The access level of a CPU; login with a password | slice 4: the level is [reported](../plus/README.md#access), from two recorded replies without TLS and a simulator. The login is deferred, and neither supported nor excluded: [what would reopen it](../plus/ACCESS.md#what-would-reopen-the-login) |
| X5 | Polling; subscriptions if two implementations show the same | slice 5: polling is [`Session.Poll`](../plus/README.md#polling). Subscriptions of values are [there](../plus/README.md#subscribing), not tested with a CPU. Two servers of two maintainers have them, which share sources ([evidence](../plus/README.md#evidence-for-subscriptions)) |
| X6 | The names of a project for optimized data blocks; generated code | slice 6: an [example](../plus/examples/project/README.md) compares and reads names. The generator is open, with [three conditions](adr/0002-s7commplus-profile.md) |
| X7 | A second suite in the harness | with slice 1 |
| X8 | An S7commPlus face of the twin | M3 |
| X9 | How a session is deleted: S7CommPlusDriver and the family of s7commplus-python send different requests | needs a recording or a test with a CPU |
| X10 | Whether a quiet session lasts, and what keeps it: no source has a keep-alive message | the same; or a read at an interval after slice 3 |
| X11 | Whether a CPU sends COTP data units without data: go-cotp refuses them, and the session ends | the same |
| X12 | Writes by name, which data blocks with optimized access need | slice 8, [ADR 0006](adr/0006-s7commplus-writes.md). Which values may be written is decided offline, by package [`permit`](../API.md#permit), from an export. Nothing exported writes yet, and nothing was tested with a CPU |

### Further sources of recorded traffic and decoders

Looked at on 2026-12-30, after the baseline. The files were opened and compared with [testdata/captures](../testdata/captures/README.md). None is added yet.

| Source | Terms | What it holds | Use |
|---|---|---|---|
| [cisagov/icsnpp-s7comm](https://github.com/cisagov/icsnpp-s7comm) at `102a35c`, `s7comm_plus.pcap` | Repository BSD-3-Clause; nothing said about the captures themselves | Recorded in July 2020 with a device whose network card is from Siemens. 121 S7commPlus PDUs of protocol version 3, each with a digest of 32 bytes: the session-key kind, no TLS, and it starts in the middle of the session. **And a classic session with the same device**: connect, setup with a PDU of 480 bytes granted, reads and writes of DB 5 and outputs | **Candidate for the classic corpus.** A recorded S7-1200 grants 240, so 480 points to an S7-1500, but nothing in the file names the model: it does not close the S7-1500 row below by itself. Not evidence for S7commPlus over TLS |
| The same, `s7comm_plus_port_change.pcap` | the same | The same recording with another port number | None: a copy |
| The same, `snap7.pcap` | the same | Byte for byte a file that the corpus has. So the repository holds recordings of others, and its licence alone does not settle where a capture is from | Already there |
| The same, `s7ident.pcap` | the same | A server that names itself `SNAP7-SERVER` | Not a CPU |
| [qut-infosec/2017QUT_S7comm](https://github.com/qut-infosec/2017QUT_S7comm) | **No licence** | Traffic of a test plant with Siemens controllers, 2016, normal and under attack; 284 MB | May be read locally. Not added without the authors' permission |
| Zeek analyzers: cisagov/icsnpp-s7comm (both protocols), [amzn/zeek-plugin-s7comm](https://github.com/amzn/zeek-plugin-s7comm) (classic) | BSD-3-Clause | Passive decoders. Whether they are independent of Wireshark's is not checked | Possible second opinion on headers |
| Snort 3, `s7commplus` inspector | GPL-2.0 | Decodes the header of S7commPlus | Facts only |

## 6. What the evidence does not allow

These stay open until somebody shows the bytes or the document. No release waits for them.

| What | Why |
|---|---|
| How many items a CPU takes in one Read Var or Write Var | No recording shows a refusal for too many. The client keeps Snap7's 20 |
| How a CPU marks one refused range of a DBREAD | The recordings hold only successful ranges |
| What a timer or counter address means beyond T0 and C0 | The recordings address only those |
| The code for a write to a write-protected DB on an S7-300 or S7-1500 | Recorded for an S7-1200 only ([snap7-interop#19](https://github.com/otfabric/snap7-interop/issues/19)) |
| Classic S7comm of an S7-1500 | No recording that names one. One candidate: [section 5](#further-sources-of-recorded-traffic-and-decoders) |
| The layout of a data block with optimized access | There is none to find: it is not fixed, by design |
| S7commPlus over TLS on a CPU | No recording with keys |
| The session-key kind of S7commPlus | Not a matter of evidence: see ADR 0002 |
