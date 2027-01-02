# ADR 0002: S7commPlus, a first profile over TLS, in a module of its own

- Status: Accepted (maintainer, 2026-12-30), as proposed. Question 5, a server under AGPL-3.0 in the harness, had no proposal; the maintainer answered it on 2027-01-01: yes, as a container. Slice 4 amended on 2026-12-31 by the maintainer (decision 4)
- Date: 2026-12-30

## Context

An S7-1200 or S7-1500 speaks classic S7comm only for PUT/GET on data blocks with standard access, and only when the project allows it. Everything else, and every data block with optimized access, goes over S7commPlus. This module does not speak it ([LIMITATIONS.md](../../LIMITATIONS.md)).

### There is no specification

Siemens has published none. What is known was worked out from traffic, and nearly all of it goes back to one person's work: the Wireshark plugin for S7comm-plus (GPL-2.0-or-later; it is not part of Wireshark itself) and S7CommPlusDriver (LGPL-3.0). Later implementations are separate code, and most name those two as their references. So two implementations that agree show that they read the same source the same way. They do not show what a CPU does.

### Three kinds of session

| Kind | Where | What it needs | State in the public implementations that were checked |
|---|---|---|---|
| Plain | Very old S7-1200 firmware | Nothing | In emulators. One project's own notes say that every CPU it tested wanted one of the other two |
| Session key | S7-1200 from V4, S7-1500 before V2.9, and newer CPUs with a project older than TIA Portal V17 or with "legacy" communication allowed | A key derivation that is not standard cryptography, and key material that was taken out of Siemens software | HarpoS7 rebuilt it and ships the keys; the others that have it ported HarpoS7. S7CommPlusDriver does not have it. It is the mechanism of Siemens advisory [SSA-568427](https://cert-portal.siemens.com/productcert/html/ssa-568427.html) (CVE-2022-38465) |
| TLS | S7-1500 from V2.9, S7-1200 from V4.5, project from TIA Portal V17 with secure PG/PC and HMI communication (Siemens [SSB-898115](https://cert-portal.siemens.com/productcert/html/ssb-898115.html)) | TLS 1.3, a certificate to trust, and the password of the project where one is set | S7CommPlusDriver (only this kind), s7commplus-python, s7commplus-go, and others |

Only the third can be built from standard cryptography and credentials that the user owns. Go's `crypto/tls` is enough for it: s7commplus-go has no dependency outside the standard library.

### What exists, checked on 2026-12-30

Repository, licence, age and latest release were read from GitHub for each. What a project says about itself is marked as such. Many of these are weeks old and at version 0.

| Project | Licence | Latest | What it is | Lineage |
|---|---|---|---|---|
| [thomas-v2/S7CommPlusDriver](https://github.com/thomas-v2/S7CommPlusDriver), C# | LGPL-3.0 | no release; last commit 2026-03-24 | Client, TLS only. Its README: tested on an S7-1211 V4.5 and PLCSIM, and not meant for production | the origin |
| [gijzelaerr/s7commplus-python](https://github.com/gijzelaerr/s7commplus-python) | MIT, with notices for parts under LGPL-3.0 (zlib dictionaries from S7CommPlusDriver) and for HarpoS7 | v0.11.0, 2026-12-25 | Client and **a server for tests**, all three kinds of session. Its documents: read from five CPUs, S7-1200 V4.7 and S7-1500 V2.6 to V4.1 | own code; names S7CommPlusDriver and the Wireshark plugin as references |
| [gijzelaerr/s7commplus-go](https://github.com/gijzelaerr/s7commplus-go) | MIT | v0.3.0, 2026-12-25; repository created 2026-12-14 | **Client in pure Go**, all three kinds. Its README: tested with the Python server and, for reads only, with real CPUs | the Python client's |
| [gijzelaerr/s7commplus-lean](https://github.com/gijzelaerr/s7commplus-lean) | MIT | v0.3.0, 2026-12-23 | A corpus of decoder cases with a manifest, and frames recorded from CPUs as fixtures | the same family |
| [monindo/s7comm-java-server](https://github.com/monindo/s7comm-java-server), [-client](https://github.com/monindo/s7comm-java-client) | AGPL-3.0 | v0.2.1, 2026-12-28; created 2026-12-25 | Server and client, classic and S7commPlus. Their documents: not tried on a CPU | shared sources, corrected below |
| [aleph-us/s7commplus](https://github.com/aleph-us/s7commplus), C++ | LGPL-3.0 | no release | Client and a simulation engine, TLS only | port of S7CommPlusDriver |
| [bonk-dev/HarpoS7](https://github.com/bonk-dev/HarpoS7), C# | MIT | v1.2.0, 2026-10-12 | The session-key authentication only | own |
| Apache PLC4X, python-snap7, Snap7, Sharp7, S7netplus, nodeS7, gos7, libnodave, conpot | | | **No S7commPlus** in any of them | |
| S7-PLCSIM Advanced | proprietary, Windows, licensed | | Not usable in CI | |

**Corrected 2027-01-01: the lineage of monindo.** This table had "own code" for it. The code is its own, as far as v0.2.2 was read, and the knowledge in it is not all of its own: its NOTICE names HarpoS7 and s7commplus-python for "some understanding of the S7comm-plus protocol, and some data". Its 25 public keys of CPUs are those of HarpoS7, which s7commplus-python has too. Whether S7CommPlusDriver or the Wireshark plugin was used, it does not say. It does behave in its own way where the others agree with each other: it refuses a type by its id, and enforces the access level. That shows that the answers were written anew, and not that they are those of a CPU. So it is a second simulator with shared sources, and no independent evidence ([results](../../plus/README.md#the-java-server)).

Recorded traffic that anybody may use: a handful of captures of S7-1200 and S7-1511 from the time before TLS, which travel with the Wireshark plugin and were copied into other collections, with no statement of terms for the files themselves; and the frames in s7commplus-lean (MIT), where each file names its CPU and firmware. **No public recording of a TLS session with its keys was found.**

## Decision

1. **The first profile is TLS, and nothing else.** A client of this project connects to a CPU that offers S7commPlus over TLS, or it does not connect. A CPU that asks for a session key is refused with an error that says so, and the plain kind is not implemented. Nothing is tried in turn, and nothing falls back: not to another kind of session, and not to classic S7comm.
2. **The session-key kind is not implemented, and not left for later.** It cannot be built without key material from Siemens software. That is not a gap in evidence that a recording could close.
3. **The certificate of the CPU is checked.** The caller gives the certificate authority of the project, or pins a certificate. Accepting any certificate is a separate option with a name that says what it does, as for every protocol here (engineering ADR-0010).
4. **A password is the user's own, and is given, never found.** Logging in to a protected CPU is part of the profile, after reading without one works. It is not read from a project file, not stored, not logged and not tried from a list. Its two forms are known only from the implementations above; it gets its own slice, and its own evidence.

   **2026-12-31, decided by the maintainer: access-level reporting implemented; password authentication deferred pending sufficient evidence.** Module `plus` reports the access level that the CPU advertises for the session, and says when a refusal comes at a level that needs a login. It has no password in any parameter, field or option, and nothing takes the place of the login: not classic S7comm, not a session key, not an older form. Password authentication is neither supported nor excluded for good. [What is known, and what would reopen it](../../plus/ACCESS.md#what-would-reopen-the-login): a login over TLS recorded from a CPU; what decides which of the two forms a CPU takes; what repeated failures lead to; a server that enforces the levels, or one of another origin.

   The access level is about authorization in the CPU, and the certificate about who is at the other end of the connection (decision 3). Neither says anything about the other, and the API and the documents keep them apart.
5. **Own code, in a module of its own:** `github.com/otfabric/go-s7comm/plus`, on go-cotp like the classic client, with no other dependency (changed by [ADR 0006](0006-s7commplus-writes.md#dependency-on-the-root-module) on 2027-01-02: its package `plus/write` also needs the root module, and never the other way round). The classic packages do not import it and do not change. A module of its own has its own version: the classic API can be frozen while this one is still at v0.
6. **s7commplus-go is a peer, not a dependency.** It is two weeks old, it has the session-key kind with its keys inside, and this module takes no dependency without need ([AGENTS.md](../../AGENTS.md), rule 6). In the harness it is a client that was not written here.
7. **Nothing is copied from sources under GPL or LGPL.** They are read for facts. The zlib dictionaries, which are for the contents of program blocks, are not taken: reading program blocks is outside the profile.
8. **Read first.** In this order, each slice a pull request, each with a decoder that has limits and a fuzz target:

   | Slice | Has | Verified with |
   |---|---|---|
   | 1 | Session: COTP connect to the S7commPlus TSAP, the start of TLS, the handshake, opening and closing the session, keep-alive, limits on every length | s7commplus-python's server; the corpus of s7commplus-lean for the decoders |
   | 2 | Browsing: the names, types and attributes that the CPU offers. Read only | the same; monindo's server as a second one (question 5, answered on 2027-01-01) |
   | 3 | Typed reads by name, several in one request, with an outcome for each | the same, and the values of [s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth) as fixtures |
   | 4 | The access level that the CPU advertises, and an error when a login is needed. Login with a password: deferred on 2026-12-31 (decision 4) | two recorded replies of sessions with a session key; s7commplus-python's server, which reports a level and enforces none |
   | 5 | Polling of chosen names in the application; subscriptions of the protocol only if a server and a second client show the same thing (they do, 2027-01-02, below) | the same servers, and recorded parts |
   | 6 | The names of a project ([ADR 0001](0001-project-model.md)) bound to what the CPU offers: generated code for optimized data blocks | twin of M3, and the servers above |

   **Slice 6, 2026-12-31.** Its first part is an [example](../../plus/examples/project/README.md) that compares chosen names of a project with what `Browse` found and reads them. It is a module of its own, never released, because neither `plus` nor package `project` should need the other. The generator of the row above is open: not dropped, and not decided. It would add names and types that the compiler checks, and whole structures. It needs a public runtime in `plus`, a place outside package `gen`, which is released and should not write imports of a module that is not, and kept samples of its own. Three conditions for taking it up: a user asks for it, a server declares structures and user types, and a read from a real CPU is reported.

   **The generator of slice 6, 2027-01-02.** No user has asked. The maintainer gave the instruction on 2027-01-02 to proceed with generated bindings. This record takes that instruction in place of the first and the third condition; it does not mention them. So the first condition is not met, and neither is the third: **no read from a real CPU has been reported.** The second is met for structures, which the server of monindo declares. No server declares a user type: one was only replayed from a recording, by the server of s7commplus-python. The two servers have a common ancestry: the Java libraries name HarpoS7 and s7commplus-python as sources, and s7commplus-python has parts of HarpoS7 and data of S7CommPlusDriver. So where they agree, that is no independent proof. The instruction is no evidence: nothing here was tried with a CPU, and the documents say so. What was built:

   - Package [plus/gen](../../plus/gen) writes the code from a `project.Project`. So module `plus` needs the root module, in this direction only and with versions of their own, as [ADR 0006](0006-s7commplus-writes.md) decided for writes. Package `plus` itself and the runtime `plus/typed` import nothing of the root module, and package `gen` there knows nothing of `plus`. The reason for a module of its own for the example is gone with that; it stays one that is never released.
   - The code has what the project says: names, Go types, declared types, and the number of a data block when the export has it. It has no address and no identifier of a CPU. `typed.Bind` compares it with what `Browse` found, by the rules of the example, and for a structure every member in both directions, because its parts are put together by it.
   - What cannot be read or compared has no name, and the reason is in the output. Nothing is guessed from the name of a type of the system.
   - Values come through `Session.Read`, `Session.Poll` and `Session.Subscribe`, with the check after the values.
   - The names are those of package `gen` of the root module, so that a program can have one name for a value in both protocols. The functions for them are there twice, since an internal package cannot be shared, and a test compares the results for every public export.
   - It reads only. Names to write with are a second part, for package `plus/write` of ADR 0006, and have to stay within a `permit.Permit`.

   **Subscriptions of slice 5, 2027-01-02.** The condition in the row is met. The server of monindo, a second one beside that of s7commplus-python, sends this module the values that changed; S7CommPlusDriver, s7commplus-python and node-red-contrib-s7-plus send the same request; and there are octets recorded between TIA Portal and PLCSIM, a simulator of Siemens ([each part with its evidence](../../plus/README.md#evidence-for-subscriptions)). They share sources, so this is interoperability and no independent proof, and no CPU was tried here. What the API promises follows from what is known:

   - *Told, never hidden:* a gap in the numbers of the notifications (`Update.Missed`), what a slow program lost from its bounded queue (`Update.Dropped`), an error of a single variable, and why a subscription ended.
   - *Not promised:* every change, since a CPU looks once in a cycle; that silence means no change; that the cycle is the one that was asked for.
   - *It does not begin again.* The end of the session ends it, and nothing reconnects. `Close` has the CPU delete it and says when the CPU did not confirm that.
   - *A change of the program* is looked for as in `Read`: an update is held back until the CPU, asked after it had come, has described its variables as it did for `Browse`. There is one check at a time, for all that came before it began, and another one of all variables at an interval. A difference ends the subscription with `ErrStale`. What was held back is not given, and its number is told (`LostError`). There is no least time between two checks, since a CPU sends at most once in a cycle; [the requests and the delay](../../plus/README.md#what-an-update-costs) are counted. The limits are those of `Read`, and one more: a subscription names its variables once, so what a CPU sends after a change with the same names and types is not known. The checksum of the symbol could have the CPU compare by itself, but no recording has one of a whole name, and none shows that it is compared again while a subscription runs.
   - *One address for each variable.* Tags are in it. A structure, a `DTL` and every other variable that `Read` puts together from parts is refused, with the advice to subscribe to the parts: they change one by one, and nothing would show that a whole is half old.
   - *Only values.* It creates one object in the CPU, in the object that the CPU gave the session for that, and deletes that one only. An id outside the range that subscriptions are known to have is refused, and nothing is deleted for it. No setting of an attribute, no alarms.

   **First release, 2026-12-31, by the maintainer.** An experimental `plus/v0.1.0` comes before a test with a real CPU, because its purpose is to get such tests and their evidence. Validation with real controllers has to come before anybody calls the module ready for production; it does not hold back an experimental version. That version only reads, checks certificates by default, has no password authentication and no fallback, and asks its users for [reports](../../plus/README.md#reports-from-a-controller). A report of a user is marked as one, and is no validation by this project.

   **The label, 2027-01-02, by the maintainer.** From `plus/v0.1.2` on the module is not called experimental. That word is for an API that is not stable or an implementation that is not mature, and not for features that wait for a test with hardware. A [compatibility matrix](../../plus/README.md#compatibility) says for each CPU and function what was verified and how. Nothing is hardware verified yet, and no document says otherwise.

   **Login and writes, 2027-01-02, by the maintainer.** That the module only reads was the boundary of its first versions, and is no lasting one. The roadmap gets two more slices: login with credentials that the user supplies, and writes of process values by name, with an outcome for each value, no repetition of a write whose outcome is unknown, and the safeguards and meaning of errors of classic go-s7comm. Neither starts before an ADR of its own is accepted. Downloads, firmware, protection settings, forcing, start and stop stay outside.

   Writes of values come after all of these, with an ADR of their own. Program blocks, firmware, protection settings, start and stop: never under this roadmap.
9. **A server side only for what clients were seen to do.** The twin of M3 gets an S7commPlus face for slices 1 to 3, tested with s7commplus-python's and s7commplus-go's clients. It is our own code, so what it shows is that our client and our server agree with those clients, and no more.
10. **The harness gets a second suite.** `s7commplus`, with its own capabilities and fixtures, beside `classic`. Adapters: s7commplus-python (server, and client against our twin) first. An adapter of the classic suite is `skip-unsupported` here.
11. **Every claim names its class.** With this plan, S7commPlus will have own tests and interoperability tests with external implementations, which share their ancestry and so are no independent evidence, and **no recorded device traffic over TLS and no test with a CPU**. The feature matrix says exactly that, by slice. The documents ask users for reports and recordings, as go-ads does. (Wording corrected on 2026-12-31: this said "independent implementations". The decision is unchanged.)

### What the maintainer decides

| # | Question | Proposed |
|---|---|---|
| 1 | TLS only, and the session-key kind refused for good | yes |
| 2 | Own implementation, with s7commplus-go as a peer | yes |
| 3 | A nested module `plus`, with its own version | yes. The other way is a package in this module, which then cannot reach v1 before S7commPlus is stable |
| 4 | Login with a password in the profile (slice 4), although its form is known only from other implementations | yes, after slice 3. Deferred on 2026-12-31, see decision 4 |
| 5 | An AGPL-3.0 server (monindo) as a container in the harness, run but not linked | had no proposal: the harness already runs Snap7 under LGPL the same way. Without it, the server side has one lineage. With it, it has a second implementation, and no second origin (corrected 2027-01-01, above). **Yes, on 2027-01-01**, see below |
| 6 | Whether this work starts beside M1 and M2, or after M2 | beside them: slice 1 touches no classic code |

**Question 5, answered by the maintainer on 2027-01-01.** The `s7commplus` suite of the harness runs monindo's server beside s7commplus-python. It runs as a container and is not linked, and the image is built where the tests run. The question named the licence, and the key material that the server carries (above) was known when the answer was confirmed. Nothing of it comes into this repository, and decision 2 stays as it is. **Still open: whether an image of it is published.** That would be a distribution of AGPL-3.0 software, with the duties that come with it.

## Consequences

- A CPU with a project from before TIA Portal V17, or with legacy communication allowed, is not reached over S7commPlus by this project. For data blocks with standard access the classic client still does. The documents say which settings in TIA Portal the profile needs.
- Agreement with the peers has a limit that the matrix must name: they share an origin. A mistake in that origin would be in all of them, and in this module.
- The Python server cannot declare arrays, structures or UDTs, as its documents say. Until a server can, structured values in optimized data blocks have own tests only.
- A second module means a second version, a second coverage gate and a second row in every release table. go-ads does this for its nested modules.

## Alternatives

- **Depend on s7commplus-go.** The least work. Refused as proposed above: its age, the key material inside it, and a rule of this repository. It can be looked at again when it is older and if its session-key part can be left out of a build.
- **Wait for a specification, or for PLC4X.** PLC4X has an open issue and no driver; its maintainers name legal reasons from the past. Nothing says that either will come.
- **All three kinds of session.** Refused: decision 2.
- **OPC UA instead.** A CPU with its OPC UA server switched on offers the same names through a documented, standard protocol, and go-opcua speaks it. That is a guide for users (M6), and no reason to leave S7commPlus out: many CPUs have no OPC UA licence or have the server switched off.

## Evidence that is missing

1. A recording of a TLS session with its key log, from a CPU, with terms that allow its use.
2. A test with a CPU or with PLCSIM Advanced. The project has neither.
3. A second lineage on the server side. Monindo's server, which the harness runs since question 5 was answered, is none: it shares its sources (corrected 2027-01-01, above).
4. Whether S7CommPlusDriver builds and runs on Linux, amd64 and arm64: it ships OpenSSL as DLLs. Not checked.
5. For a login with a password: [what would reopen it](../../plus/ACCESS.md#what-would-reopen-the-login).
6. How the symbol checksum that a CPU sends is computed: the Python server sends 0 and says that it does not know.
