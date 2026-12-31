# go-s7comm/plus

Sessions with S7-1200 and S7-1500 CPUs over S7commPlus, in Go. A module of its own beside [go-s7comm](../README.md), which speaks classic S7comm:

```sh
go get github.com/otfabric/go-s7comm/plus
```

**What it does today:** it opens a session over TLS, checks the certificate of the CPU, keeps the session and closes it. In a session it browses: the names, types and settings of data blocks and tags. It does not read or write values. Those are the next slices of [ADR 0002](../docs/adr/0002-s7commplus-profile.md).

**It is experimental.** The API and the behaviour may change in any version, and none is released yet.

**It was never tested with a CPU.** Siemens has published no specification of S7commPlus, and we know of no public recording of a TLS session of a CPU. Read [what this rests on](#what-this-rests-on) before you use it.

## Use

```go
session, err := plus.Dial(ctx, "192.0.2.10", plus.Config{RootCAs: roots})
if err != nil {
	return err
}
defer session.Close()
fmt.Printf("connected to %q\n", session.Info().Device)
```

`roots` is an `x509.CertPool` with the certificate authority of the TIA Portal project. The whole program is `ExampleDial` in [example_test.go](example_test.go).

`ctx` bounds the opening only. The session then lasts until `Close`, or until the connection is lost: `Done` is closed then, and `Err` says why. A `Close` after that does not replace the reason. A session does not reconnect.

### The certificate

Exactly one of these must be set. Without one, `Dial` fails and sends nothing.

| Field of `Config` | Accepts |
|---|---|
| `RootCAs` | A certificate that this authority issued, that is valid now, and that is for `ServerName`, by default the host given to `Dial` |
| `PinnedSHA256` | The certificates with these SHA-256 digests, whatever their names and dates |
| `InsecureAcceptAnyCertificate` | Every certificate. Whoever is between the program and the CPU can then read and change everything |

A `CertificateError` has the certificate that was refused and its digest. Compare the digest with the certificate in the project before you pin it.

### Browsing

```go
program, err := session.Browse(ctx)
if err != nil {
	return err
}
for _, block := range program.Blocks {
	fmt.Printf("%s %d %q\n", block.Class, block.Number, block.Name)
	if block.Err != nil {
		fmt.Println("  not complete:", block.Err)
	}
}
```

`ExampleSession_Browse` in [example_test.go](example_test.go) prints the members too.

`Browse` sends requests that read, and reads no value of the program. It gives:

- **Blocks:** every object of the program with its class, name and number. A data block also has its `Type`, with the members. Other blocks have their name only.
- **Areas:** inputs, outputs, bit memory, counters and timers, with the tags as members.
- **Members:** the name, the number in the type, the data type, the dimensions of an array, the declared length of a text, the type of a structure, and two fields with settings. An array is one member: its elements are not listed.

**Look at `Err`** of blocks, areas and members. It says what the CPU refused, or what this module does not understand, and the fields that are filled in are good. An empty result never stands for something that was left out.

A program takes a request for each data block and each type, one after the other. Give `ctx` a deadline that suits the size. When `ctx` ends, `Browse` returns at once and the session goes on; the next `Browse` first waits for the reply that is still under way. The exception is a CPU that does not even take the request: if that is still being written 0.1 s after `ctx` ended, the session ends, because nothing can follow a request that may be half written. The error then matches that of `ctx` and `ErrDisconnected`. `Close` during a `Browse` waits for that reply as well, within `Config.CloseTimeout`.

### Which CPUs

According to Siemens ([SSB-898115](https://cert-portal.siemens.com/productcert/html/ssb-898115.html)): S7-1500 with firmware V2.9 or later and S7-1200 with V4.5 or later, with a project of TIA Portal V17 or later that has secure PG/PC and HMI communication.

TLS is the only kind of session here. When it cannot be opened, the program gets an error, and nothing else is tried: no other kind of session, no classic S7comm.

| Error | When |
|---|---|
| `ErrTLSNotOffered` | TLS did not start in this attempt: the CPU refused the request for it, or answered the handshake with something that is not TLS. This does not show why, nor what the CPU supports. Firmware, project and settings may all play a part |
| `ErrSessionKey` | The CPU sent a frame of the form that is protected with a session key. This does not show what else it supports |
| `ErrCertificate`, `CertificateError` | The certificate is not accepted |
| `RefusedError` | The CPU refused a request; it has the return value |
| `ErrNoType` | In `Err` of a data block: the CPU names no type for it |
| `ErrDisconnected` | The connection ended, and not by `Close`. In `StageTLS`, a CPU that has TLS switched off is one possible reason |
| `ErrProtocol`, `ErrLimit` | The CPU sent something that cannot be read, or that is too large. In a field `Err`, it concerns that item only |
| `ErrConfig` | The configuration cannot be used. Nothing was sent |
| `context.Canceled`, `context.DeadlineExceeded` | The context or `Config.OpenTimeout` ended the opening |

Every error of `Dial` and `Open` but `ErrConfig` comes in an `OpenError`, which has the stage.

## What this rests on

Four classes of evidence, from strong to weak: recorded traffic of a CPU, an interoperability test with an external implementation, the source of such an implementation, and own tests. **There is no recorded session over TLS, and no test with a CPU.** Of the first class there are only seven replies for browsing, which another project recorded and cut ([provenance](internal/wire/testdata/s7commplus-python/README.md)).

| What | State |
|---|---|
| Implementation and life of a session | tested |
| Interoperability with an external simulator | tested; no independent evidence, because of the common origin |
| Agreement of the decoders | tested with the cases of a related implementation, and with seven recorded replies |
| Interoperability with a Siemens CPU over S7commPlus | **not verified** |

The implementations are not independent of each other. s7commplus-python, s7commplus-go and s7commplus-lean come from one maintainer, and s7commplus-python names S7CommPlusDriver and the Wireshark plugin for S7comm-plus as its references. aleph-us/s7commplus is a port of S7CommPlusDriver. That they agree shows that they read one origin in the same way. It does not show what a CPU does. S7CommPlusDriver and s7commplus-lean say that they reached real CPUs over TLS; this project has only their word for it.

| Part | Rests on |
|---|---|
| COTP selectors, order of the messages | Source of S7CommPlusDriver and the Python family, which agree. The test server accepts it |
| Request to start TLS | The same frame in every source. The test server accepts it |
| Refusal to start TLS | One reply, of a CPU 1214C V4.2.2 without TLS, in the fixtures of s7commplus-lean. The tests here use a reply of the same form |
| TLS inside COTP | Source of both lines; the test server. TLS itself is `crypto/tls`, version 1.3 only, with X25519 and P-256: clients report that CPUs reset a connection that offers other groups |
| Creation of the session | What S7CommPlusDriver sends, without a client name and without a role. The test server accepts it, but does not look at what is in it |
| Reply with the session, values, frames, reassembly | 2,286 of the 3,145 cases used here of the corpus of s7commplus-lean ([provenance](internal/wire/testdata/s7commplus-lean/README.md)); the test server |
| Setup of the session, with the device name left empty | Source of the Python family, which says that CPUs refuse the name and that TIA Portal leaves it out as well. S7CommPlusDriver sends it. The test server accepts it |
| Closing the session | **The sources disagree.** See below |
| System events | Source of both lines. S7CommPlusDriver calls its rule for which of them end a session a guess |

### Evidence for browsing

*Recorded*: in the replies of a CPU 1512C-1 PN with firmware V2.9 that s7commplus-python published. It is one CPU and one firmware, and whether the session was over TLS is not said. *Declared*: the test server makes it from a declaration of its own. *Replayed*: the test server sends back the recorded types. That tests the requests and the way of asking, and adds nothing about the types. *Cases*: 859 made-up cases of s7commplus-lean for lists of members, lists of names and replies with a type. They compare numbers, types, flags, names and the types of structures, but not dimensions or the lengths of texts.

| Element | Recorded | Test server | Else |
|---|---|---|---|
| List of the blocks: name and number of a data block | yes, two blocks | declared | |
| Function blocks, functions | no | declared | sources |
| Organization blocks for the program cycle and for cyclic interrupts, data types, technology objects | no | no | sources, own tests |
| Blocks of another class, such as other organization blocks | no | one made-up class | listed by name, with `Err`: the class is not known |
| An area without tags | no | no | S7CommPlusDriver says that its type has no lists then. This is the one place where missing lists are not an `Err` |
| Type of a data block | no | declared, replayed | sources |
| Scalars: name, type | yes, 25 types in a standard block | declared, 16 types | cases |
| String, WString with their length | yes | declared as [254] only, replayed | cases |
| Arrays of one, two and three dimensions, their bounds | yes | **replayed only** | cases |
| Arrays of String and WString, their length | yes, one dimension. **For more dimensions the length is extrapolated** from that | **replayed only** | |
| Structures, structures in structures | yes | **replayed only** | cases |
| Arrays of structures, one and two dimensions | yes | **replayed only** | cases |
| User-defined types | yes, one | **replayed only** | cases. They look like structures: the CPU sends no name for them |
| System types such as `HW_IO`, `IEC_TIMER` | yes, 7 types and the members of a timer | no | sources |
| `DTL` | as a member; not the type itself | the server refuses the type | sources |
| Members of a structure, which have layouts of their own | scalars and arrays of structures | replayed, the same ones | texts, other arrays and structures: cases, sources |
| Function block instances | no | no | cases, sources |
| Arrays of function block instances | no | no | **Dimensions not supported.** `Err` says so: the sources do not know how the dimensions are given |
| Arrays of more than three dimensions | no | no | sources, own tests |
| Inputs, outputs, bit memory, counters, timers | no | the server refuses them | sources, own tests |
| Settings: accessible, read only, visible | yes: the default state in data blocks; in the IEC timer `ST` and `RU` are neither accessible nor visible, `ET` and `Q` are read only | no | the names of the bits: sources |
| Setting: retentive | never set | no | sources |
| Refusals | no | yes | own tests |

The bounds, types and lengths in the recordings were compared with the TIA Portal sources of the same blocks, as far as those are public. The recordings are the best evidence here, but of replies only: each request rests on the sources and on what the test server accepts. In the recordings all types were asked for at once. This module asks for one at a time, which keeps each reply small. Both lines of sources have that request, and s7commplus-python says that an S7-1500 with V2.9 and an S7-1200 with V4.7 answer it.

**Other implementations that were looked at** on 2026-12-31, for evidence of another origin. None was found:

- s7commplus for Go, C, Rust, Java, .NET and Node.js: from the maintainer of s7commplus-python.
- huishuo-infotech/s7commplus-rs and s7commplus-java: name s7commplus-rust as a source of their browsing, and have the same recording.
- DataLogXE/node-red-contrib-s7-plus, Tomoash/s7plus-open, giceratops/s7-commplus-ts: say that they are derived from S7CommPlusDriver.
- factorybyte64/OpenPEData: takes files from S7CommPlusDriver, and does not say where its knowledge of types is from. Its tests have no recorded S7commPlus traffic that we found.

### Not settled

- **Offsets and bit positions** of members are not in the result. The sources disagree on which octets have them for which firmware, and on the distance between the elements of an array of structures. Nothing here needs them.
- **The settings of a member.** `Flags` and `BitFlags` are what the CPU sent. The names of the four bits come from the sources; the recordings show them in their default state in data blocks, and changed in four members of an IEC timer, in a way that fits what these members are. No recording shows a setting that somebody changed in a project, nor a retentive member.
- **The number of the first request that reads.** S7CommPlusDriver begins at 1 and the Python family at 0, and both say that CPUs answer. This module begins at 1. It does not check the number in a reply.
- **The number after 65535.** Each request has a number of 16 bits. After the last one this module sends 0, as the Python family does; S7CommPlusDriver goes on with 1.
- **A block without a type.** The sources say that the CPU gives 0 for a block that is only in the load memory, and leave such a block out. Here it is in the list, with `ErrNoType`.
- **What fits a type.** A member is refused, with `Err`, when it has a layout that members of its type are not known to have: a number with the fields of a structure, or a structure without the id of a type. Double names or numbers of members within a type are not looked for.
- **Names that are not ASCII.** A CPU sends UTF-8, according to s7commplus-python. Its test server sends UTF-16. This module takes a name with a zero octet for UTF-16. That fits every name of a CPU, but not a name of the test server without one letter below U+0100.
- **The request that deletes the session.** S7CommPlusDriver sends the id of the session, a qualifier and a counter; the Python family sends four zero octets. This module sends the first form, since it names what to delete, as both lines do for a subscription. `Close` waits for the reply, within `Config.CloseTimeout`, logs it, and closes the connection whatever it says. If a CPU does not take the request, the session may keep its place in the CPU until the CPU notices that the connection is gone.
- **Keep-alive.** No source has a message with which a client keeps a session alive. This module uses the keep-alive of TCP (`Config.KeepAlive`), and reads the system events that a CPU sends by itself. Whether a CPU ends a session in which nothing is asked for a long time is not known. If it does, there are two ways: a harmless read at an interval, once there are reads, or what a recording shows TIA Portal or a panel to do.
- **Empty COTP data units.** Several S7 clients skip units without data as a keep-alive. go-cotp refuses them, so one would end the session. No recording with one is known.
- **Values that are refused.** Arrays of numbers of variable length and packed structures are not read. If the reply that opens a session has one, `Dial` fails with `ErrProtocol`.

### Reports and recordings from a CPU

A report is welcome, whatever it says: the order number and firmware, the version of TIA Portal, and the error. Leave out addresses, names and serial numbers.

So is a recorded session, as a fixture for the tests, under these conditions:

- **From a laboratory.** A CPU that controls nothing, with a project made for the recording, and nobody's production data in it. Do not record a plant for this.
- **Authorized.** You may record the device, and whoever owns the recording agrees that it is published under a licence that this repository can use.
- **Sanitized.** What is needed are the S7commPlus messages after TLS was removed, not the network traffic. Take out names, addresses, serial numbers and texts of the project, and say what was changed.
- **Without secrets.** Do not send passwords, password hashes, private keys, certificates with their keys, TLS key logs or session keys, and nothing that is used in production, encrypted or not. Do not record a login. Decrypt on your side, and use a certificate and a project that you throw away afterwards.

Open an issue that describes the recording first, without attaching it. If a secret did get out, replace it: deleting the file does not take it back.

## Limits on what a CPU can send

| What | Limit |
|---|---|
| Message, all fragments together | 64 KiB; 4 MiB for a reply to `Browse`. More ends the session |
| COTP data unit, reassembled | 32 KiB |
| Objects and structures inside each other | 32 |
| Objects, members and names in one reply | 65,536 of each |
| Name of an object | 1,024 octets; of a member 255, by its layout |
| All replies to one `Browse` | 64 MiB |
| Types in one `Browse` | 16,384 |
| Members in one `Browse`, of all types together | 524,288, which take up to 80 MiB, and their names more |
| Types inside each other | 32. A type that has itself as a member is over it |
| Opening | `Config.OpenTimeout`, 10 s by default |
| Closing | `Config.CloseTimeout`, 2 s by default |

Every length is compared with the octets that are there before it is used. Data that arrives in the clear behind the reply that starts TLS ends the opening.

What happens above a limit of `Browse`:

- **The session ends** when a message is over 4 MiB.
- **`Browse` fails** with `ErrLimit`, gives no part of the program, and the session goes on: the limits for one `Browse`, types inside each other, and every limit in the list of the blocks but the length of a name.
- **One item has an `Err`**: a type whose reply has too many members, names or objects, or too many levels in it, and a block with a name that is too long.

`Browse` does not expand arrays or shared types, so the result grows with the replies and not with what is declared. A program that walks it and expands them should have a limit of its own.

`Info.Device`, all names from `Browse` and the text of a system event come from the CPU as they are. Quote them before you show them.

## Tests

| Command, in the root of the repository | What |
|---|---|
| `make plus` | Linters, vulnerabilities, tests with the race detector, coverage. Part of `make check` |
| `make fuzz` | Every fuzz target of both modules |
| `make plus-interop` | Against the test server of s7commplus-python v0.11.0, in a container that is built from pinned parts. Needs Docker |

Results: [INTEROPERABILITY.md](../INTEROPERABILITY.md#s7commplus-module-plus).

## Licence

MIT, as go-s7comm. Nothing here is copied from sources under GPL or LGPL; they were read for facts. The decoder cases are from s7commplus-lean, under its [MIT licence](internal/wire/testdata/s7commplus-lean/LICENSE), and the recorded replies from s7commplus-python, under its [MIT licence](internal/wire/testdata/s7commplus-python/LICENSE).
