# Roadmap

**Status: accepted by the maintainer, 2026-12-30.** This is a plan, and no feature below is a promise of a release. How far it is, is in [Progress](#progress). What the three repositories have today is in [GAP-ANALYSIS.md](GAP-ANALYSIS.md), and what is verified in [FEATURE-STATUS.md](FEATURE-STATUS.md).

## Goal

Somebody who has to work with a Siemens controller can, with go-s7comm, s7commctl and no Siemens software:

1. read an export of the engineering project and see its tags and data blocks, with what is known about where each value lies and how that is known;
2. get Go code with types and names from it, instead of offsets written by hand;
3. start a simulated controller from the same file, with values that change and faults on demand, and test a program against it in CI, with this library and with a client that was not written here;
4. compare what a controller holds with a snapshot, and with the project;
5. do the first three for data blocks with optimized access as well, over S7commPlus, where the controller offers it over TLS.

This is not a replacement for TIA Portal and not an emulator of a CPU. No PLC program runs anywhere in it.

**The demonstration that ends the work:** one small project export that anybody may redistribute; `s7commctl project inspect` shows it; `s7commctl generate go` writes a client; `s7commctl serve --project --scenario` is the controller; the generated client and python-snap7 read the same changing values in a CI job; a snapshot is compared; the connection is cut and the client says what it knows. No controller and no Siemens software takes part.

## Rules that hold for all of it

1. **Evidence before code.** A layout or a service that no document, recording or independent implementation shows is not built. It is listed, with what would open it.
2. **Four classes of evidence, never mixed:** own tests, independent implementation, recorded device traffic, none. The simulator is our own code: what it shows is own tests.
3. **Two protocols, two backends.** Classic S7comm addresses bytes. S7commPlus addresses names. One project model serves both, and nothing switches from one to the other by itself.
4. **A project is not a proof.** A classic controller does not say which project it runs. Generated code can show that it fits a layout that was given; it cannot show that the controller has that layout. The documents say "fits", never "is".
5. **No operation is repeated when its outcome is not known**, and no write is all-or-nothing unless the protocol makes it so.
6. **No test touches a controller in use**, and nothing scans a network that the operator did not name.
7. Pure Go, no new dependency without an ADR, the layering on go-cotp unchanged, metrics as hooks and no exporter.

## Milestones

Sizes are rough: S is a pull request of a day or two, M of about a week, L several pull requests.

| | Milestone | Ends with | Size | Needs |
|---|---|---|---|---|
| M0 | Baseline, references, harness rename | This document accepted; the harness is `s7comm-interop` with the results it had | S | the maintainer |
| M1 | Classic client and inspection | Typed values that refuse what they cannot read, batches with an outcome for each item, a server that answers the read-only engineering services, third-party clients run against it | L | M0 |
| M2 | Project model and generated Go | `project inspect`, `validate`, `diff`; `generate go`; code only for layouts that are given or verified | L | [ADR 0001](adr/0001-project-model.md); the value types of M1 |
| M2+ | S7commPlus | A client for the TLS profile: session, browsing, typed reads by name, access level; a second suite in the harness | L | [ADR 0002](adr/0002-s7commplus-profile.md); independent of M1 and M2 until its last slice |
| M3 | The twin, and a public image | `serve --project --scenario`, `ghcr.io/otfabric/s7commctl`, guides for Go and for python-snap7 | L | M1 (server services), M2 (model) |
| M4 | Snapshots and diagnosis | Capture, compare and validate, read only; traces that say what happened to each operation | M | M2, M3 |
| M5 | Hardening, release, freeze | A hardening round over the three repositories; the classic API frozen; S7commPlus frozen on its own, later, for what it then has | L | all of the above for classic |
| M6 | What else | An assessment, each item with its own approval | | demand |

### Order

```text
M0 ──► M1 ──────────┐
  │                 ├──► M3 ──► M4 ──► M5 (classic)
  ├──► M2 ──────────┘                      
  │      └── last slice of M2+ needs it
  └──► M2+ slices 1 to 5 ───────────────► M5 (S7commPlus, when it is ready)
```

Classic releases do not wait for S7commPlus.

## Progress

State of 2027-01-01. M1 is closed with v0.28.0, which also has M2.1 to M2.3.

| Milestone | Merged | Open |
|---|---|---|
| M0 | Baseline, references, ADRs 0001 to 0003 | The repository of the harness is renamed to s7comm-interop, and the change is merged there. Its release v0.10.0 has the images under the new names, and this repository pins them. The image of our own server is published under the new name since v0.28.0, go-otfp uses the new name ([go-otfp PR 59](https://github.com/otfabric/go-otfp/pull/59)), and the engineering inventory has it. Closed |
| M1 | 1.1 to 1.5. The clients of Snap7 and python-snap7 pass against our server with the published images of harness v0.10.0, on amd64 and arm64 | Closed. A client of a third lineage (the last part of 1.4) follows by itself |
| M2 | 2.1, 2.2, 2.3; 2.4 in s7commctl, released with v0.15.0 on 2026-12-30; 2.5a and 2.5b, with v0.29.0; 2.5c with s7commctl v0.16.0 on 2026-12-31. With v0.30.0: start values as bytes, which M3 uses; the grammar of XML exports from Siemens' schemas; every type of STEP 7 V20 in [one list](DATA-TYPES.md) that the code is tested against. Writes are experimental and were tried with simulators only | A test of writes with real controllers ([plan](CONTROLLER-VALIDATION.md), proposed); SIMATIC SD (2.6) |
| M2+ | [ADR 0002](adr/0002-s7commplus-profile.md): profile, references and licences, evidence and its gaps, architecture. Slice 1, the session over TLS, slice 2, browsing names and types, slice 3, reads by name, of slice 4 the access level that a CPU advertises, of slice 5 polling and subscriptions of values, and of slice 6 [generated code](../plus/README.md#by-the-names-of-a-tia-portal-project) that compares the names of a project with the CPU and reads them, in module [plus](../plus/README.md), without a test on a CPU | The rest of slice 6: names to write with in generated code. Login with a password, of slice 4, is deferred pending sufficient evidence ([what is known](../plus/ACCESS.md)). It runs beside the classic work and waits for none of it |
| M3 | [ADR 0005](adr/0005-digital-twin.md), accepted 2026-12-31. Step 3.1: package `twin` makes a simulated controller from a project, with start values, areas and what is recorded of the CPU family. Step 3.2: steps, scenarios and simulated time. Step 3.3: faults, a simulated restart, another project, and the guide [Test without a PLC](guides/test-without-a-plc.md). Released in v0.31.0. Of step 3.4 the command: `s7commctl serve`, in s7commctl v0.17.0 of 2027-01-01. An exact start of a scenario, `Options.WaitForStart` and `Twin.Start`, in v0.32.0. With s7commctl v0.18.0 of 2027-01-01: `serve` with that exact start, and the image `ghcr.io/otfabric/s7commctl`. Experimental, and compared with no physical controller | Nothing of the list [below](#m3-the-twin) |
| Validation with physical controllers | [A plan](CONTROLLER-VALIDATION.md) for classic S7comm and S7commPlus: proposed, not approved, nothing executed | The decisions at its end, the test project, and the tools that it lists |
| M4 to M6 | | not started |

**Planned for [the list of data types](DATA-TYPES.md):** the evidence for each type and CPU family, in one of five classes: documented by Siemens, seen on a controller, seen with an implementation that was written elsewhere, concluded from another type, and only the length known. Today the list says what is done with a type, and the reasons are in the text. A real `.nvt` file is still looked for; without one, named value types rest on the documented syntax.

After 1.4, one project goes the whole way to generated Go (2.4 and 2.5) before the readers learn another construct of Siemens' exports.

### The release v0.28.0

It was planned for M1 alone. M2.1 to M2.3 are on `main` since, so it has them too:

1. **The commit** is the one that merges 1.4, or the first after it on which every check and the interoperability suite pass. The release candidate names it.
2. **Package `project` is experimental in it.** The generator (2.5) is its first user inside this project and may show that names or types have to change. Its documents say so. The other packages keep to the rules for compatibility as before.
3. **Results that it needs:** third-party clients against our server for setup, Read Var, Write Var, SZL and block information, in CI on amd64 and arm64 and with the published images of harness v0.10.0. A run with images built locally does not count. Snap7 and python-snap7 are enough: a client of a third lineage (the last part of 1.4) follows and does not hold the release.
4. **Then s7commctl**, which builds on released versions only: `profile` on `ReadProfile`, the value types of gap L5, and `project inspect`, `validate` and `diff` (2.4) in its next minor release. `generate go` follows with package `gen` in the release after it.

## M0: baseline and rename

| Deliverable | Where |
|---|---|
| The state of the three repositories with commits, digests and results | [GAP-ANALYSIS.md](GAP-ANALYSIS.md), sections 1 and 2 |
| Every gap, with the milestone that closes it and where it is verified | [GAP-ANALYSIS.md](GAP-ANALYSIS.md), section 3 |
| References for classic S7comm and for S7commPlus | [GAP-ANALYSIS.md](GAP-ANALYSIS.md), sections 4 and 5 |
| The project model | [ADR 0001](adr/0001-project-model.md) |
| The S7commPlus profile | [ADR 0002](adr/0002-s7commplus-profile.md) |
| The rename of the harness, step by step | [ADR 0003](adr/0003-harness-rename.md) |

After acceptance, one pull request in the harness and the rename itself (ADR 0003, steps 1 to 7). The consumers follow with their next change.

## M1: classic client and inspection

| # | Pull request | Has | Verified by |
|---|---|---|---|
| 1.1 | Values | The types of gap C1, each with a decoder that returns an error for bytes that do not fit (C2). The eight old functions stay as they are. Strings with their declared length; times and dates with their documented ranges | the documented formats; fixtures compiled by the harness; fuzz |
| 1.2 | Typed items and batches | WORD, INT, DWORD, DINT, REAL and bit items on the wire (C3); a planner that puts typed items into as few requests as the PDU allows, with an outcome for each item (C5); arrays and structures by a given layout (C4) | both reference servers |
| 1.3 | Server: read-only engineering services | SZL identity and state, block counts, lists and info, the diagnostic buffer, with values that the application gives (S1). A service that is not served stays `0x8104`; a served one without data gives the answer a CPU gives for nothing | the recorded requests and answers of the CPU 315-2 PN/DP and the IM151-8, byte for byte |
| 1.4 | Harness: a client role | Contract 1.2: an adapter may be a client that runs a fixture against a server (I1). First clients: Snap7, python-snap7; then one of another lineage (below) | the references against each other first, then against our server |
| 1.5 | Session and profile | A session that reconnects when asked and reports what was in flight (C6); polling with change detection (C7); one read-only profile call and `s7commctl profile` on it (C8) | own tests; captures for the profile |

Fixtures for timers, counters and the engineering services (I3) come with 1.3 and 1.4, as far as two references answer them alike. Where they do not, the difference is recorded and not smoothed over.

## M2: project model and generated Go

[ADR 0001](adr/0001-project-model.md) has the decisions. The pull requests:

| # | Has |
|---|---|
| 2.1 | Package `project`: the model, the reader for TIA Portal source files (`.db`, `.udt`), limits, the list of what was left out. Offline; no network code imports it |
| 2.2 | Layout of data blocks with standard access by the documented rules; the manifest; the states declared, computed and verified; the canonical form. The fourth state, given, comes with the tags of 2.3, whose address is their declaration |
| 2.3 | The reader for the XML of TIA Portal Openness: data blocks with their numbers, user-defined types, tag tables with the state given, user constants. The offsets that an export with `WithReadOnly` has are kept and not used until there is such an export to test with (gap P5) |
| 2.4 | `s7commctl project inspect`, `validate`, `diff` |
| 2.5a | Packages `gen` and `typed`: types, typed names that can be read, the list of what was left out. No write |
| 2.5b | Names that can also be written ([ADR 0004](adr/0004-writes-from-generated-code.md)): listed values only, a layout marker in the data block, a permission for each write. Experimental, tested with simulators; a test with real controllers is [proposed, and not approved](CONTROLLER-VALIDATION.md), and it comes before anybody calls this ready for production |
| 2.5c | `s7commctl generate go`, when a release has 2.5a |
| 2.5d | The rules of 2.5b in one place, and package [`permit`](../API.md#permit), which decides by them from an export which values may be written by name. It is step 2 of [ADR 0006](adr/0006-s7commplus-writes.md), for slice 8 of [M2+](#m2-s7commplus). Offline, and it writes nothing. In v0.35.0, which is not released |
| 2.6 | Official sources of structure. **The XML schemas of TIA Portal Openness: done.** The 138 schemas of V20 are in a private repository, because their terms do not permit to publish them. The grammar of the members of an export (`SW.InterfaceSections` v5 with `SW.Common` v3, the same in all eight profiles from V17 to V20) is generated from them into package `project`, in place of lists kept by hand. Two things that they do not have: the types, which are a plain text there, so [DATA-TYPES.md](DATA-TYPES.md) stays the catalogue; and what is around the members (`SW.Blocks.GlobalDB`, its attributes, tag tables), which stays by hand. **Still an assessment, and it holds up nothing: SIMATIC SD** (`.s7dcl` with `.s7res`), the text format since V20: which declarations it has, whether it says more than `.db` (access, retain, start values), and whether two independent files under a licence that allows it can be kept as fixtures; two public repositories have some under MIT. **simatic-ax/types** has structures with explicit offsets (`AT %B`), a possible second opinion on layouts |

A first check was made for this plan: a calculator written after Siemens' pages gave the measured offset for all 624 values in 29 data blocks of a public set, and refused two blocks with types of unknown size. The ADR has the details and what is still open.

## M2+: S7commPlus

[ADR 0002](adr/0002-s7commplus-profile.md) has the profile and its six slices. It starts when the maintainer has answered its questions, and its first five slices need nothing from M1 or M2.

| Slice | State |
|---|---|
| 1, session | In module [plus](../plus/README.md). Evidence: interoperability with the test server of s7commplus-python, which is a simulator, and the corpus of s7commplus-lean. No validation with a real controller. Open: what [its README](../plus/README.md#not-settled) lists, and the suite in the harness |
| 2, browsing | In the same module: names, types and settings. Evidence: seven recorded replies of one CPU, whose TLS context is not known, by the word of others; the same corpus; interoperability with the same server. No validation with a real controller. Open: what the README lists |
| 3, reads | In the same module: values of data blocks and tags by name, structures and arrays by their parts, several in one call, with an outcome for each, and a best-effort check for a changed program that is [no guarantee](../plus/README.md#when-the-program-of-the-cpu-changes). Evidence: nine recorded replies of four CPUs, by the word of others; the values of s7-ground-truth; the same corpus; interoperability with the same server, which is a simulator. Tags and whole structures are read from simulators in the same way. No validation with a real controller. Open: counters and timers, the checksum of a symbol, and what the README lists |
| 4, access level | In the same module: the level that the CPU advertises, an unknown one as such, and an error when nothing comes at a level that needs a login. Evidence: two recorded replies of two CPUs, in sessions with a session key, by the word of others; interoperability with the same server, which reports a level and enforces none. No validation with a real controller. **Password authentication is deferred** pending sufficient evidence, by the maintainer's decision of 2026-12-31: neither supported nor excluded ([what is known, and what would reopen it](../plus/ACCESS.md)) |
| 5, polling and subscriptions | In the same module: [`Session.Poll`](../plus/README.md#polling), with tests on virtual time. [Subscriptions](../plus/README.md#subscribing) of values, with a bounded queue and a check for a changed program. Evidence: [recorded parts](../plus/README.md#evidence-for-subscriptions), by the word of others, some of them of a simulator of Siemens; interoperability with two simulators. No validation with a real controller |
| 6, names of a project | [Generated code](../plus/README.md#by-the-names-of-a-tia-portal-project), with a comparison with what the CPU lists, and reads. Built on the maintainer's instruction of 2027-01-02 to proceed with generated bindings. No user has asked, and no read from a real CPU has been reported ([ADR 0002](adr/0002-s7commplus-profile.md) has what that means for its conditions). Names to write with are open |
| 7, login | **Planned** by the maintainer on 2027-01-02, and not started: login with a password that the user supplies, over TLS only. An ADR of its own comes first, with [what is known](../plus/ACCESS.md) as its start: [ADR 0007](adr/0007-s7commplus-login.md), not for acceptance now. No recovery, guessing or storing of passwords |
| 8, writes | **Planned** by the maintainer on 2027-01-02, and begun; nothing exported writes yet: process values of data blocks by name, with an outcome for each, never repeated when the outcome is unknown, and with the safeguards of classic go-s7comm. An ADR of its own comes first: [ADR 0006](adr/0006-s7commplus-writes.md), accepted on 2027-01-02. Of its steps the second is done: package [`permit`](../API.md#permit) of the root module has the rules, the marker and the fingerprint, reads files only, and waits for the release v0.35.0. Downloads, firmware, protection settings, forcing, start and stop stay outside |
| First version | `plus/v0.1.0`, 2027-01-01, experimental, released before any test with a real CPU, so that users can make some ([notes](../plus/RELEASE.md), [what we ask for](../plus/README.md#reports-from-a-controller)). It has slices 1 to 3, the access level of slice 4, and the examples of slices 5 and 6. Validation with real controllers is open. From v0.1.2 on the module has a [compatibility matrix](../plus/README.md#compatibility) in place of the label "experimental" |

## M3: the twin

[ADR 0005](adr/0005-digital-twin.md) has the decisions. The text of start values is already turned into bytes, in an internal package, and agrees with 1,050 values of s7-ground-truth; five with `$$` before a hex digit are refused, because S7-1200 and S7-1500 controllers were reported to read them in another way than Siemens documents. Package `twin`, on the public API of `server`, in the way of go-ads ADR 0021. All points below are done:

- one store for all areas, with names and types from the project; start values from the export, and a refusal, with the list, where one is not understood, unless the program accepts zeros;
- behaviour as Go functions that run in steps, where a step applies all it sets or nothing; a scenario in JSON for constants, steps, ramps, counters and noise with a seed; a clock that a test moves, and an order for what is due at one moment;
- faults by name: refused, late, never, done and the answer lost, connection lost, a restart, another project;
- `s7commctl serve --project --scenario`, on loopback unless told otherwise, with the clients that may connect named (s7commctl v0.17.0). Since v0.18.0 the clock of a scenario starts when the port is open;
- an image `ghcr.io/otfabric/s7commctl` for linux/amd64 and linux/arm64: the binary of the release, no root, no shell, read-only files, a tag that is never moved, the digest in the notes (`ghcr.io/otfabric/s7commctl:0.18.0`). It is a product for users, and not the image of the harness.

It is a simulator made from a project, and no PLC runtime: it runs no PLC program, has no firmware, no password that could be mistaken for protection, and does not claim the timing of a CPU.

## M4: snapshots and diagnosis

Read only: capture chosen values with the digest of their mapping, the time, the source and what was left out; compare two snapshots, and a snapshot with a project. A restore is not part of this roadmap; if it is wanted it gets an ADR, and it never touches inputs, outputs, timers, counters or anything whose mapping is not verified.

`record`, `sniff` and `pcap-decode` learn to say what happened to each operation and how long it took, without values and without credentials by default.

## M5: hardening and freeze

A hardening round after engineering ADR-0023 with the skill `otfabric-hardening-round`, over go-s7comm, s7commctl and the harness. Releases in the order of the dependency graph, on the maintainer's word. Then the classic API is frozen, and what is left becomes a backlog that waits for demand, as in go-ads. v1.0.0 is proposed when the conditions of that freeze hold, and not before.

## M6: assessed, not planned

- More of S7commPlus than the first profile: alarms, more firmware.
- A guide for OPC UA on controllers that have it switched on, with go-opcua. A guide, and no fallback.
- Legacy formats of STEP 7 V5: symbol tables and STL sources.

## Not under this roadmap

Download of blocks, forcing, start and stop of a CPU, changes of protection, tools for passwords, the session-key kind of S7commPlus, safety programs, benchmarks against other libraries, an exporter for a metrics system, buying hardware.

## Every release

The maintainer approves a release candidate by its commit. When code changes after that, also for a reason that was asked for, the new commit needs a new approval before it is tagged; only documentation may differ.

1. `make check` and the interoperability suite pass on amd64 and arm64, without a skipped test.
2. Each new wire format has its source named, a decoder with limits and a fuzz target.
3. Each new feature was tested with an independent implementation in every direction that one offers. Where none has it, the documents say so.
4. [FEATURE-STATUS.md](FEATURE-STATUS.md) names the class of evidence for each feature and each side.
5. No refusal turned into a guess, and no repetition that the caller did not ask for.

## What the maintainer decided

All of it was accepted as proposed on 2026-12-30. Two rows had no proposal. The AGPL-3.0 server (5) was answered on 2027-01-01. The export with offsets (3a) stays open; only the reader for offsets in milestone 2.3 waits for it.

| # | Question | Proposed | Where |
|---|---|---|---|
| 1 | The scope and order above | accept | this document |
| 2 | Rename the harness to `s7comm-interop`, as v0.10.0, with new image names and the old ones left alone | yes | [ADR 0003](adr/0003-harness-rename.md) |
| 3 | The project model: source files first and Openness XML second, four states of a layout, writes only on a verified one | yes | [ADR 0001](adr/0001-project-model.md) |
| 3a | Can the maintainer, or somebody they know, make an Openness export with `WithReadOnly` that may be redistributed | it is the one fixture that nothing public replaces | [ADR 0001](adr/0001-project-model.md), "Open" |
| 4 | S7commPlus over TLS only; own code in a nested module; s7commplus-go as a peer | yes | [ADR 0002](adr/0002-s7commplus-profile.md) |
| 5 | An AGPL-3.0 server as a container in the harness | had none; yes on 2027-01-01, built where the tests run. Whether an image is published is open | [ADR 0002](adr/0002-s7commplus-profile.md), question 5 |
| 6 | A client role in the harness contract (1.2) | yes | M1, 1.4 |

## Where this plan differs from the proposal

The proposal of 2026-12-30 was written from the documents of the repositories. Reading the code and the sources changed five things:

| The proposal says | Found |
|---|---|
| A project export has no verified offsets | The XML of TIA Portal Openness has them, in bits, for data blocks with standard access, when it is exported with `WithReadOnly`. The other formats have none. [ADR 0001](adr/0001-project-model.md) |
| Siemens entry 67295801 is about standard and optimized access | That entry is about an OPC server. The FAQ on block access is entry 67655611 |
| Two consumers of the harness | Three users of its images: go-s7comm, go-otfp and the harness's own workflow. s7commctl uses none of it. [ADR 0003](adr/0003-harness-rename.md) |
| S7commPlus, with supported protocol and security modes | One mode can be built with standard cryptography: TLS. The older one needs key material from Siemens software and is left out for good. [ADR 0002](adr/0002-s7commplus-profile.md) |
| Check that the Python adapter is an engine of its own | It is: python-snap7 has not used the C library since 3.0.0, and the image is built without it. But on three behaviours the adapter was made to answer like Snap7, so their agreement is by construction (gap I2) |
