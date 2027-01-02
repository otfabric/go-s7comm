# ADR 0006: Writes by name in module plus

- Status: Accepted (maintainer, 2027-01-02), with the [dependency on the root module](#dependency-on-the-root-module)
- Date: 2027-01-02. Revised the same day after the maintainer's review: [what was decided](#decisions-of-the-maintainer-2027-01-02)

## Context

Module `plus` opens a session over TLS, browses, and reads values of data blocks by name. [ADR 0002](0002-s7commplus-profile.md) put writes after all of that, "with an ADR of their own". This is it. It is about process values and nothing else. Safety operations, program downloads, firmware, protection settings, forcing, and the operating state of the CPU stay outside. So do sessions with a session key.

**It decides nothing about a login.** That has [a record of its own](0007-s7commplus-login.md). A CPU that wants one before it takes a write goes on refusing, and `plus` offers no way around it.

[ADR 0004](0004-writes-from-generated-code.md) has the rules for writes over classic S7comm. They hold here too. Where this record is weaker, [it says so](#where-this-is-weaker-than-adr-0004). Its codec was made first, and a test keeps every product package from using it until the rest is there.

### Decisions of the maintainer, 2027-01-02

| | Decided | In |
|---|---|---|
| 1 | Writes first, and the login later. Authentication does not hold back development and simulator tests of ordinary, authorized writes | – |
| 2 | Names and a checksum do not replace the marker. It shows the layout **and** who may write, and names help with the first only. One reference server ignores the checksum, so a wrong one cannot be expected to be refused. A binding to the project, checked by this library, stays until there is evidence that the protocol has something as good | points 6 to 10 |
| 3 | A program must not state that a data block is no safety block. The evidence comes from the export of TIA Portal. Unknown or missing prevents the write | points 3 to 5 |
| 4 | The older form of the login: deferred, to a review of the login | [ADR 0007](0007-s7commplus-login.md) |
| 5 | Both reference servers of s7comm-interop may be extended to take writes, with their shared ancestry said in the evidence | [order of work](#order-of-work) |

Also: `Session` keeps reading only, the `Writer` is separate, each write has its own authorization, nothing is repeated after an uncertain outcome, also not after a new connection, and "simulator verified" is kept apart from a report of a real CPU.

### Kinds of evidence

*Recorded*: octets of a CPU that were published, by the word of the project that did so. *Reported*: a project says that it saw this on a CPU, without the octets. *Sources*: what implementations do. Nearly all of them go back to one origin ([ADR 0002](0002-s7commplus-profile.md#there-is-no-specification)), so their agreement shows little about a CPU. Siemens does not document the request. **Nobody in this project has tried a write on a CPU.**

| Short name | Source, as read for this |
|---|---|
| *python* | [s7commplus-python](https://github.com/gijzelaerr/s7commplus-python) `f5431f5`; `#` is an issue or pull request there |
| *lean* | [s7commplus-lean](https://github.com/gijzelaerr/s7commplus-lean) `68dacdb` |
| *driver* | [S7CommPlusDriver](https://github.com/thomas-v2/S7CommPlusDriver) `dbd61e4`, LGPL |
| *node-red* | [node-red-contrib-s7-plus](https://github.com/DataLogXE/node-red-contrib-s7-plus) `0d231f9`, LGPL |
| *OpenPEData* | [OpenPEData](https://github.com/factorybyte64/OpenPEData) `81d958b` |
| *monindo* | [s7comm-java-server](https://github.com/monindo/s7comm-java-server) and [-client](https://github.com/monindo/s7comm-java-client) v0.2.2, AGPL |

They were read for facts. Nothing is copied from them, except data under MIT with its licence, as in the tests of `plus` today, and six published checksums with their names, from *node-red* (LGPL) and *OpenPEData* (MPL), that one test compares with.

### What is known about a write

**The request** is SetMultiVariables (0x0542): the addresses as in a read, then the values, numbered from 1, each with its type. All sources agree. No recorded request over TLS was found. This module sends the same function once for each session, to answer the CPU's version, so the frame is in use and only its use for values is new.

**The reply is recorded over TLS**, from one CPU 1512C-1 PN (6ES7 512-1CK01-0AB0) V2.9 (*python*, `tests/test_s7_unit.py`, `CAPTURED_BATCHES`, #193):

| Sent | Reply |
|---|---|
| good, good | `0000816400000000` |
| good, bad | `908b90808083ca801302c082b19080c5edfffe00814200000000` |
| bad, good | `908b90808083ca801301c082b19080c5edfffe00814a00000000` |
| good, bad, good | `908b90808083ca801302c082b19080c5edfffe00815200000000` |
| bad, bad | `908b90808083ca801301c082b19080c5edfffe02c082b19080c5edfffe00815e00000000` |

A return value (0, or `0x202C800000E50013`, whose last 16 bits are 19, "some items failed"), then the refused items with a number and an error each (`0x800989001176FFFE`, -2, wrong type of value), a 0, a counter, four zero octets. *python* says that reading back showed every good item written and no bad one.

So: a write can be refused for one value while its neighbour is written. **The order of values in a request is no atomicity**, and no source claims any.

**The type of each value.** That a type can be read says what the CPU sends, not what it takes.

| Types | Sent as | Evidence for writing |
|---|---|---|
| Bool, Byte, Word, DWord, LWord, SInt, Int, DInt, LInt, USInt, UInt, UDInt, ULInt, Real, LReal, Time, LTime | the type in which they are read (Time as DInt, LTime as Timespan) | Reported: *node-red* has a flow that writes, reads back and compares them, and names a CPU 1511-1 PN V2.9, a 6ES7 512-1DM03 V4.1 and a CPU 1211C V4.7 (README; no results published). Recorded for the opposite: a UInt for a Word and a USInt for a Byte are refused |
| Char, String, WString, Date_And_Time | arrays of USInt or UInt with their own lengths, and not as they look | Reported: *python*, CPU 1512SP-1 PN V2.9 over TLS and PLCSIM Advanced V8. A String with another maximum length is refused |
| Date, S5Time, Time_Of_Day, LTime_Of_Day, LDT, WChar, hardware identifiers | as they are read | *python* and *node-red* only |
| DTL, structures, whole arrays | – | not looked at |

**A stale address.** An address is a row of numbers (LIDs) from browsing. *python* documents that a write to an old address can reach whatever variable is there now. An address also carries a checksum of the symbol. This module sends 0, which means "do not compare". *node-red*, *OpenPEData* and *monindo* send a real one, and the first two say that the CPU then refuses a variable that was renamed or has another type; *node-red* says that it saw this after downloads on an S7-1200 V4.7 and on S7-1500 V2.9 and V4.1, with errors that differ from firmware to firmware.

How the checksum is made has two steps:

1. For each member: a CRC-32 (polynomial `0xF4ACFB13`) over name, type and bounds, where some numbers of types are mapped to others first, such as that of Bool, 40, to 1. Without that, 105 of the 123 below agree. The numbers for the types 200 and 201 (OPC UA, 4 members) are in no source: they follow from these recordings, and are the only ones that fit. The CPU sends it with the types. **For this record it was computed for all 123 different members in the recorded replies of the CPU 1512C-1 PN that the tests of `plus` hold, and all 123 agree.**
2. For the address: the same CRC over the values of step 1 along the path, with `0x89` between them. **Not recorded.** *node-red* and *OpenPEData* agree, and their test values came out the same here. *monindo* has it for direct members of a data block only. The knowledge goes back to one project, HarpoS7 (MIT).

It sees another name and another type. It does not see the name of the data block, another upper bound, another length of a text, or other contents of a structure.

**What is not known about writes:**

- whether a CPU enforces "not writable from HMI", or lets the client do it. *python* says of these settings that they only inform;
- which access level a write needs;
- whether the browse result marks a data block of a safety program. No such mark was found in any source;
- whether the settings that a CPU reports change when only they were changed in the project and the block was loaded in RUN;
- whether all items of one request are written in the same moment.

### What the two simulators can show

| | s7commplus-python 0.11.0 | monindo server 0.2.2 |
|---|---|---|
| Write, and refusal of an item | yes | yes: refuses each change until a policy allows it |
| A data block with a marker | yes, a value like others | yes |
| Checksum | **ignored** | compared, when it is not 0 |

They find mistakes in this code. They share their sources, so that both agree says nothing about a CPU.

## Decision

### What may be written

1. **One value of a data block, by name, in one request.** Of an elementary type: Bool, the integers, the bit strings, Real, LReal, Time and LTime, the list of ADR 0004. Also one element of an array, or a member of a structure. Not the areas I, Q, M, T and C, no texts, characters, dates, hardware identifiers, whole arrays or structures. What reading decodes is no reason to write it: a table in the code names the evidence of each type. Several values in one request are for later: with one there is nothing to mix up.
2. **Each value is listed by its full name.** No pattern and no "all". A name that cannot be written is an error, and then nothing of the list can be written: somebody asked for it and has to know. This is ADR 0004, points 2 and 3.

### The export decides, and our code reads it

3. **Whether a data block may be written is read from an export of TIA Portal in XML, by the code that does it for ADR 0004** (its points 5 to 7). `ProgrammingLanguage` has to be `DB`. Every other value, none, or a source file, which does not have it, refuses. A restriction on the value or on anything it lies in refuses. Anything that the reader did not understand in the data block or in a type of it refuses: a block with a member of type `IEC_TIMER`, `TON_TIME`, `IEC_COUNTER` or `Variant`, for example, also when the value is another one. So does a data block without a number, and an instance data block, since the reader takes global ones only. The rules are in package `gen` today and move to one place that both use, so they cannot drift apart.
4. **The result is a value that only that code can make.** A new package of the root module, `permit`, takes the files of the export and the list of names, and gives a `*permit.Permit`. It has no exported field and no way to be read from JSON or anything else. Its zero value permits nothing. It does not take a `project.Project`: that is a struct with exported fields, and a program could fill one in. **So there is no string, no flag and no struct with which a program says that a block is no safety block.** What is left is to hand over a false document, and [nothing here prevents that](#where-the-classification-comes-from).
   **The program has to say in its own code which permissions it was made for.** `permit.Read` takes a fingerprint beside the files: a SHA-256 over a line `s7plus-permit/1`, the names of the list, sorted and in the spelling of the export, and, for each data block in it, the two digests of its [marker](#the-marker). Another one, or none, is an error that permits nothing. So whoever replaces the export beside a program by one with other names, types, permissions or another classification of these blocks stops the program, and does not give it other permissions. A changed comment or another block stops nothing. Otherwise somebody has to look, and build it again, as with the generated code of ADR 0004. The command of step 6 shows it, and so does the error of `permit.Read`. There is no exported function for it: a program that computes it at its start and hands it over would be the shortest one to write, and would have no safeguard. The documents say that it, and the list of names, belong in the source and not in a configuration. The library cannot see where they come from, and says that too.
5. **The writer is a package `plus/write` in module `plus`, and it takes a `Permit`.** Package `plus` does not import it, and still has nothing exported that writes. Module `plus` gets one dependency, the root module of this repository. That changes [ADR 0002](0002-s7commplus-profile.md), point 5 ("no other dependency") and the note to slice 6 (neither needs the other), for the module and not for package `plus`. Nothing of a third party comes with it, and `plus` keeps its own versions. [What else was looked at](#where-the-classification-comes-from).

### The marker

6. **A data block with values to write carries a marker of the project, always.** A direct member of it:

   ```text
   BindingMarker : Array[0..4] of DWord;
   ```

   with start values that our code computes and a person enters in TIA Portal:

   | Element | Has |
   |---|---|
   | 0 | `16#53375001`: the letters `S7P`, and the version of the format, 1 |
   | 1 to 4 | The first 128 bits of SHA-256 over `s7plus-marker/1`, a line feed, the digest of the names, a line feed, and the digest of the write policy, both in hexadecimal |

   - **The digest of the names** (`s7plus-names/1`): name and number of the data block, whether its access is optimized, and of every member, in the order of the declaration, the name, the type, the bounds of each dimension and the length of a text. A structure and a user type count by their members, a type of the system by its name, and a type with a name of its own by that name and what it stands for. No offsets, no start values. The marker is a member like the others.
   - **The digest of the write policy** is the one of ADR 0004, point 8, `s7-write-policy/1`, unchanged. It has every restriction and where it is, what was not understood, and **`ProgrammingLanguage`, which is the safety classification**.

   The exact text of the first is fixed in the pull request that has it, and worked out by a second program from its description, as was done for ADR 0004.
7. **The classic marker cannot be used.** It was tried: for a data block with optimized access `gen.Marker` answers "it has no offsets", because the digest in it is one of offsets and a length. `typed.Block.CheckMarker` reads the last 20 bytes, by number and over classic S7comm. And it must not be taken for one: the name, the first element and the text before the hash are all others, so each side says "no marker" to the other's. A data block with standard access can have both. The classic one is the last member; the place of this one does not matter.
8. **`permit` refuses a block whose marker is missing or is not the current one,** with the values to enter. `permit.Marker` gives no values for a block that `permit.Read` would refuse for another reason, such as a safety block: nobody should be led to put a marker into one. So a program never starts with an export whose marker is not its own.
9. **The `Writer` reads the marker from the CPU, by name, before each write.** All five values have to be those of the `Permit`. Missing, another one, one of another version, or not readable: refused, and nothing was sent. Nothing here writes it: `permit` refuses it in the list, and so does the `Writer`. In the project it should have `ExternalWritable` off and stay readable, and no program of the PLC should write it.
10. **What the marker shows, and what not.** It shows that the data block holds, at this moment, the value that somebody entered for this description, with these permissions and this classification. It is made against accidents. It is no signature: everybody can compute it, and whoever can write to the block can write it. It does not identify a controller or a plant. And **a download can keep the old one:** the value in the CPU is an actual value, and entering a new one in the project changes the start value only ([ADR 0004](0004-writes-from-generated-code.md#when-a-download-keeps-the-old-marker) has what Siemens says about RUN, STOP and retentive tags). Then a program that was built before finds its marker, and writes, also a value that the project has restricted since. So [commissioning](0004-writes-from-generated-code.md#commissioning) has the same steps here: stop the older programs, load, compare the marker in the CPU, and only then start. "Build again" is a step here too: the new export, the new fingerprint, and a look at what changed.

### Before every write

11. **One `Writer` does one write after the other,** from step 3 to the end. A value without an outcome is refused before the program is asked, and again when it is this write's turn: two calls for one value cannot both be sent when the first one is lost. `authorize` runs before the turn and without a lock, so it may use the `Writer`. When it panics, the panic goes on to the caller, and nothing was sent.

    **An authorization is for now, and does not wait for ever.** It is void when, since the function was asked, another write of this value was sent or tried, or `Resolve` was called for it, or when the write then waited more than 10 seconds for its turn, as in `typed`. Then the write is `not-sent` with `ErrNotAuthorized` and `ErrAuthorizationExpired`, and the program can ask anew. So an older value cannot overtake a newer one in the queue, and a write that was authorized before a loss is not sent after it.

    A write uses the session that the `Writer` had when `Write` was called, and no other one. `Attach` and `Resolve` during a write change nothing for it: if it ends without an outcome, its value is unresolved.

    In this order. What fails ends it, and nothing was written:

    1. The value is encoded. NaN, infinity, and what is not of the Go type that `Read` gives for the name are refused.
    2. The program authorizes this write, with name, block, place, type and value.
    3. **The CPU describes the data block again:** its name and number, its direct members, and each type on the way to the value. Names, order, types, bounds, lengths and settings have to fit the export. On the way to the value, everything has to be known, accessible and not read only. Of a neighbour that the export cannot describe in the same words, such as a `DTL`, name and place are compared, and the marker has the rest. **The addresses of the marker and of the value come from this description,** and never from an earlier one: an old address can lead to another variable.
    4. The marker is read, last, to keep the time after it short.
    5. One request with one value is sent, with the checksum of the symbol.

    When a session is given to the `Writer`, **it asks the CPU itself** for each data block of the `Permit`, with all its types, and compares the whole. It takes no `plus.Program`: that is a struct with exported fields, and the likely mistake is to hand over the one from before a download.
12. **The checksum is an addition, and no argument rests on it.** Where a CPU compares it, it may close the time between 4 and 5. Whether one does is reported and not recorded, and one simulator ignores it. Each check above is as strict as if it were not there. A name whose checksum is computed as 0, or whose first step does not agree with what the CPU sent, is refused: 0 would switch off what may help.
13. **Only in a session with a checked certificate.** With `InsecureAcceptAnyCertificate` the `Writer` refuses the session. Every answer above, the marker too, is worth as much as the knowledge of who gave it.
14. **There is no option that turns one of these off. What is not known refuses.**

### The outcome

15. Four outcomes, those of `typed`:

    | Outcome | When | Error |
    |---|---|---|
    | `acknowledged` | return value 0, no item listed, the reply complete | none |
    | `refused` | a complete reply that refuses, and that is known to: the return value `0x202C800000E50013`, with item 1 listed and no other, and an error of a table in the code; or a return value of a second table, "refused as a whole". An entry needs a recording, or a report in which the value was read back unchanged; that one implementation does it so is not enough. The first table begins with one error, `0x800989001176FFFE`, and the second one empty | `*plus.RefusedError` with the codes |
    | `unknown` | everything else once the first octet of the request may have left: no reply, `ctx` ended, the session ended, a reply that is cut, contradicts itself, names another item, or has a return value or an error that the tables do not have, 0 as the error of an item included | `write.ErrOutcomeUnknown`, beside what happened. **It never matches `*plus.RefusedError`:** codes that nobody has described are in a type of their own, so that no program takes them for a refusal |
    | `not-sent` | everything before that | see below, and never `ErrOutcomeUnknown` |

    | Not sent, because | Error |
    |---|---|
    | not in the `Permit` | `ErrNotPermitted` |
    | the program said no, or there is no function | `ErrNotAuthorized` |
    | the value does not fit | `ErrValue` |
    | the CPU describes the block otherwise than the export | `ErrDiffers` |
    | the CPU has no marker, or another one | `ErrMarker` |
    | something could not be read or was not understood | `ErrUnverified` |
    | an earlier write of this value has no outcome | `ErrUnresolved` |
    | the authorization is void (point 11) | `ErrNotAuthorized` |
    | no session, or one that has ended | that of the session |
    | `ctx` ended before the first octet, for example while it waited for its turn | that of `ctx` |

    "Unknown" has the meaning of `client.ErrOutcomeUnknown`. It is stricter in one place: the sources do not agree on what a return value without a list means, so one that nobody has described is unknown and not refused. The cases of *lean* call more of them refused; their octets are used as tests, and their verdicts are not. The call inside `plus` has to report whether the first octet may have left: `ctx.Err()` alone is the same before and after. When `ctx` ends, the session goes on, and the late reply is read and dropped: the program has been told "unknown", and may have acted.

    **An acknowledgement does not show** that the value is still there, that the program of the PLC uses it, or what the process does. There is no read-back that calls itself a confirmation.
16. **Nothing is sent again by this library.** Not after a refusal, not after a lost reply, not when a new session is there. `Read` asks one by one when the CPU refuses a whole request; a write never does.
17. **Unresolved writes are known to one `Writer` in one process, and nowhere else.** A session of `plus` does not reconnect, and a lost reply often ends it. So the `Writer` is not tied to a session: a new one is given to it with `Attach`, and what is unresolved stays.

    | | What it does with an unresolved value |
    |---|---|
    | The same `Writer`, same session | refuses it (`ErrUnresolved`) until the program calls `Resolve` for it. Other values can be written |
    | The same `Writer` after a reconnect, with `Attach` | **still refuses it.** `Attach` sends no write |
    | The same `Writer`, given a session with another CPU | refuses it as well. It does not know that it is another one |
    | A second `Writer` in the process, also for the same session | **knows nothing of it, and writes** |
    | Another process, or another client | **knows nothing of it, and writes** |
    | The program after a restart | **knows nothing of it, and writes** |

    What a program has to do itself: make one `Writer` for each CPU and keep it as long as it runs; see to it that no second process writes the same values; store, before each write, that there is one, if it has to know after a restart, because it can end between the write and the reply; and find out what happened before it calls `Resolve`, which checks nothing. Reading the value back helps, and proves nothing: the PLC can have changed it, an equal value can be the old one, and **a write without an outcome can still be on its way,** also after a reconnect, and be carried out after the value was read. ADR 0004 has that gap as well.

    "The same value" goes by one normal form of the name. `Motor.Speed` and `"Motor".Speed`, or `a[1, 2]` and `a[1,2]`, are one value in the list, in `Write` and in `Resolve`. So are `motor.speed` and `Motor.Speed`, as in STEP 7: the normal form has the spelling of the export.
18. A write is logged with its name and outcome and without its value.

### The API

A sketch. Names may change in review.

```go
// Root module, package permit: reads exports, and knows nothing of a connection.

// Permit says which values of a project may be written. Only Read makes one that
// permits anything. The fingerprint is a constant of the program.
type Permit struct{ /* nothing exported */ }

func Read(fingerprint string, names []string, export ...project.Input) (*Permit, error)

// Marker returns the values to enter for BindingMarker.
func Marker(block string, export ...project.Input) ([5]uint32, error)

// Module plus, package write.

type Operation struct {
	Name, Block, Place, Type string // Place: the member after the name of the block
	Value                    any
}

func NewWriter(p *permit.Permit, authorize func(context.Context, Operation) error) (*Writer, error)

// Attach gives the Writer a session. It asks the CPU for the data blocks of the Permit
// and compares them. It writes nothing, and forgets nothing.
func (w *Writer) Attach(ctx context.Context, s *plus.Session) error

func (w *Writer) CheckMarker(ctx context.Context, block string) error // reads only
func (w *Writer) Write(ctx context.Context, name string, value any) (Outcome, error)
func (w *Writer) Unresolved() []string
func (w *Writer) Resolve(name string)
```

`permit` has methods that read what a `Permit` holds, for `plus/write`. Each gives a copy, and none changes it.

An untyped `50` is an `int` in Go, and is refused for a Real: `float32(50)`. The documents say so beside the first example.

`plus/write` is new, and its API can change in a minor version while it is v0. Its document says so, and says in the words of the compatibility matrix what was verified.

| | Classic, generated (`typed`) | Classic (`client`) | `plus/write` |
|---|---|---|---|
| What may be written | `gen.Options.Writable`, by name | any address | the list in the `Permit`, by name |
| Classification and restrictions | from the export, when the code is made | – | from the export, when the program starts |
| Each write is authorized | yes | – | yes |
| Checked at the controller before | length, marker | – | description of the block, marker |
| Outcome | `typed.Outcome` and an error | `client.WriteResult` for each item | `write.Outcome` and an error, same words |
| Lost reply | `client.ErrOutcomeUnknown`, then `ErrUnresolved` | `client.ErrOutcomeUnknown` | `write.ErrOutcomeUnknown`, then `ErrUnresolved` |

**What breaks in `plus` (v0):** nothing that compiles today. `Session` and `Program` get no method that writes, and no exported function of package `plus` takes a value for a CPU: `plus/write` reaches the session through a hook that package `plus` sets in an internal package. **No exported method of `Session` or `Program` gives it out,** and none returns a type of an internal package: a program can call the methods of such a value without importing it (tried), and that would be a write without a `Permit`. What changes is a sentence in the documents: not the module reads only, but package `plus`.

**The test that holds "it only reads"** (`plus/scope_test.go`) keeps its rules for package `plus`: no new exported name, no import of the root module, and no exported function that returns or takes a type of an internal package. Three of its tests need new lines, which the pull request shows one by one: `TestDependencies` (the root module, for `plus/write` only), `TestPlacesThatSend` and `TestRequestsThatCanBeSent`. A second one holds what `plus/write` may send. The simulated CPU of the tests already judges each request of every test. A test has to state the one address that it writes, and how often. Everything else is refused: another address, more than one value, a second time, the marker, SetVariable, other objects, attribute 2167 (the operating state), the clock, and the functions of a download, each with a case.

## Where the classification comes from

| | Nobody can state it in Go | Dependencies | How somebody gets round it by hand |
|---|---|---|---|
| **`plus/write` in module `plus`, with `permit` of the root module** (chosen) | only by writing an export | Module `plus` needs the root module. Package `plus` does not import it. Both keep their versions; a new rule needs a release of the root module and then of `plus` | Edits the export, or writes the XML by hand, in a file or in the program |
| A third module, `plus/write`, that needs both | only by writing an export | `plus` stays as it is. But the third module needs a way into a session that `plus` must not export. Go permits an internal package for that (tried: the rule goes by the path). Then an internal package has to fit across two versions, and a program that updates one of them may not compile. A third line of releases | The same |
| Code made by `gen` that carries the result | **no.** Generated code has to hand the result to an exported function, as a digest or a flag, and everybody can call that | `gen` writes imports of `plus`; neither module needs the other | Changes a line of the generated file, or calls the function |

**None of them stops a person who wants to get round it.** An export is a text file, and nothing in it shows that TIA Portal made it. The library can be changed too. What the chosen way does: it takes a false document and not a word in a program; the same false document has to lead to the marker, which somebody then has to enter in the real data block; and nobody gets there by mistake, by a default or by copying an example.

Its price: **the program needs the export when it runs,** as a file or embedded. It has names and comments of the plant and has to be treated like that. It can be cut down to the files of the listed data blocks and their types; a type that is missing refuses. An issue that only a file left out has is not seen, as with `gen`, which also reads only what it is given.

Generated names, with types that the compiler checks, can come on top later: code that takes a `Permit` and adds none of its own.

## When the marker could go

Not before all of this is there, and then by a decision of its own:

1. **Recorded** from an S7-1200 and an S7-1500 over TLS: a write with a wrong checksum is refused and the value unchanged, for a direct member, a member of a structure and an element of an array. Also after a download in RUN that renamed, retyped and moved members.
2. **Recorded:** what a CPU reports or refuses after a download that changed only who may write, in RUN and in STOP. Without that nothing stands for the write policy.
3. **A mark of the CPU for a data block of a safety program,** recorded from a fail-safe CPU, or the proof that it refuses such a write.
4. The same from more than one firmware of each family, in recordings that this project can replay, and at least one made by this project or by arrangement with it.

The checksum alone can never be enough: it has neither the permissions nor the classification, nor the name of the data block.

## What this cannot prevent

All that [ADR 0004](0004-writes-from-generated-code.md#what-this-cannot-prevent) lists is true here too. In short, and with what is different:

- **A change between the check and the write.** The marker is read in one request, and the value is written in the next.
- **A marker that nobody renewed, and a download that kept the old one** (point 10). The description in point 11 finds another name or type on the way. It does not find a restriction that the CPU does not report.
- **A repeated write** by another `Writer`, another process, or after a restart (point 17).
- **A safety block that the export calls `DB`,** and a standard data block that a safety program uses: the export does not say that.
- **Another meaning under the same name and type,** such as a speed that is now in percent.
- **The wrong controller.** Two machines with one project have one marker. The certificate says which one it is, if each has its own.
- **Other clients, and the program of the PLC,** which can write at any time.
- **A value that fits its type and harms the process.** The function of point 11 and the PLC program are the places for limits.

A write is no safety function and replaces no interlock. That it is eligible does not make it authorized, and that it is authorized does not make it safe.

## Where this is weaker than ADR 0004

| ADR 0004 | Here | Why, and what stands for it |
|---|---|---|
| The length of the data block is compared before each write (15, 16) | It is not | A block with optimized access has no length that means something to a client. The CPU's own description of the block is compared, which says more about the value and its way |
| A change that makes the block longer moves the marker, so old code no longer finds it (12) | The marker is found by name, wherever it is | The names of the direct members are compared before each write, and the whole block when a session is given. **Not seen:** a structure beside the way that gets another member while the session stands, with a marker that nobody renewed. The way to the value itself is compared by name and type all the same |
| The layout is verified with offsets from TIA Portal (4) | There are no offsets to verify | Names and types of the export are compared with the CPU |
| The list, the classification and the marker are compiled into the program (1, 5, 12) | They are read from the export when the program starts | The fingerprint in the code of the program stands for it: another export stops it. A program that takes the fingerprint or the list from a configuration, or computes it at the start, has given that up, and the library cannot see it |
| A neighbour is compared as part of the layout | One that the export cannot describe in the words of the CPU, such as a `DTL`, is compared by name and place | Not known how a CPU describes it. The marker has its type |
| Names and types are checked when the code is made, and the wrong use does not compile (21) | A wrong name or Go type is an error of `Write`, and not of the compiler | There is no generated code yet. Nothing was sent then |
| A client can be restricted to reads, and refuses the write (22) | `Session` has no such switch | It has no write either. A program that does not import `plus/write` cannot write, and a review finds the import |
| The value of a Bool is sent as one bit, and its neighbours are compared after each test (15, Verification) | It is sent as a value of its own. Simulators can show the neighbours, and nothing is recorded of a CPU | No other way is known |

**Stronger:** no exported way to state the classification (`typed.WritableMember` and `typed.Block` are exported, because generated code needs them, so a person can write that code by hand); a checked certificate; the settings that the CPU reports; an unknown return value is not taken for a refusal; the memory for unresolved writes outlives a connection.

## Order of work

**No step before the last has an exported way to write.** Each is a pull request with its tests.

| | Has | Exported | Tests |
|---|---|---|---|
| 1 | Encoder of the request, decoder of the reply, checksum, in `plus/internal/wire` | nothing | The five recorded replies; the 177 cases for write replies in the corpus of *lean* (MIT; made up, and named so); the recorded members; fuzz targets for the reply and the path, with the rule that what is not complete is never `acknowledged` |
| 2 | The rules of ADR 0004 in one place, `permit`, the marker, the fingerprint. Root module, and a release of it, which is the maintainer's word | `permit.Read`, `permit.Marker`: both read files only | Each refusal of ADR 0004, run through both users of the rules; no marker of one kind passes as the other; each change of a name, type, order, restriction or language gives another marker; a second program computes it; by reflection, that a `Permit` has nothing to fill in |
| 3 | The comparison of a `Permit` with what the CPU describes, and reading the marker. Internal | nothing | Recorded replies against the public export of the same block; a download between two requests; a type that grows without end |
| 4 | s7comm-interop: both servers take writes to listed values and have a data block with a marker; rule 7 of its AGENTS.md changes for writes, and not for passwords | – | Its own suites |
| 5 | The `Writer`, internal, with both servers | nothing | Each row of points 11 and 15. Hostile peers: no reply, one cut at each octet, another item, an item twice, two replies, one after `ctx` ended, a session that ends before, during and after the request, another program between check and write. Each looks at what the peer got, and that it got it once. Two calls at once for one value, with the first one lost; `Attach` and `Resolve` during a write; a panic in `authorize`; each way in which an authorization gets void; an unknown outcome that is asked for a refusal. Second writer, new writer and reconnect: each row of point 17. Each type against both servers, with every other value of the data block compared after each write. One wrong checksum: one server refuses, one writes, and a test says so |
| 6 | `plus/write`, a command that shows and compares the marker and the fingerprint, documents, an example. The documents that say otherwise today: ADR 0002 (point 5, and how the checksum is computed), `plus/README.md` ("It only reads", and the checksum under "Not settled"), `LIMITATIONS.md` and the row "Writing values" of `docs/FEATURE-STATUS.md` | the `Writer` | The scope test; `docs-check` |

### What may be said, and when

| Word | When |
|---|---|
| Simulator verified | Both servers took it. Always with the remark that they share their sources |
| Recorded traffic verified | Octets of a CPU are in the tests. For writes: the form of the reply of one CPU, and no more |
| Reported by a user | Somebody wrote a value to a CPU and sent a [report](../../plus/README.md#reports-from-a-controller), with CPU and firmware. It is marked as theirs, and is no verification by this project |
| Hardware verified | This project did it, on a bench, by the [plan](../CONTROLLER-VALIDATION.md), which is proposed and not approved |
| Not yet verified | Everything else |

**Not yet verified until then:** that a CPU takes the request as built here; every type of point 1; that it compares the checksum; every return value other than 0 and 19; what it does with a member that is read only; what a download does to this marker and to the reported settings; and any write on an S7-1200. No document calls writes ready for production before that.

## Alternatives

- **The export without a fingerprint.** Then another file beside the program gives it other permissions at its next start, and nobody has looked at them.
- **No marker: names, a check and the checksum.** Proposed first, and refused by the maintainer (decision 2).
- **The program states the language of the data block.** Proposed first, and refused by the maintainer (decision 3).
- **Compare the CPU with the export, and no marker.** It shows names and types. It does not show who may write, and the CPU does not say what is a safety block.
- **The classic marker with a layout without offsets in it.** One name for two things, and a classic reader could take one for the other.
- **The marker once for each session.** One request less for each write. A download while the session stands would not be seen.
- **The times of the last change and load of the data block** as the binding. *python* and another client read them. No recording shows what a download does to them ([plus/README.md](../../plus/README.md)), and they say nothing about who may write.
- **A `Permit` as a file that a tool makes from the export.** The program would not need the export. But it is a file with a classification in it that a person can type.
- **`Session.Write`, or an option `AllowWrites`.** One switch for everything, and no place for the list, the function and the memory.
- **Only direct members of a data block,** as *monindo*, because the checksum of deeper ones has fewer sources. The checksum is no safeguard here, so it is no reason either.

## Dependency on the root module

**Decided by the maintainer on 2027-01-02: module `plus` may need the root module, for its package `plus/write`.** It changes ADR 0002, point 5. Two implementations of one set of safeguards would be worse than the dependency. Two conditions come with it:

- **One direction only.** The root module never imports `plus`, and nothing in it is there only to serve a detail of S7commPlus.
- **The versions stay independent.** `plus` names a released version of the root module, without a `replace` in the committed `go.mod`. A release of one does not force one of the other.

The other way that keeps the classification out of the hands of a program was a third module, with an internal package between two versions.

## Consequences

- Programs can write process values to an S7-1200 or S7-1500 with optimized data blocks, which classic S7comm cannot reach.
- Nobody can do it without a change of the PLC project: twenty octets in each data block. Nor without an export in XML.
- A write costs five requests or more: three for the description, one for the marker, one for the value, and one for each further type on the way. That is right for set points and commands of people, and wrong for fast control.
- A return value that nobody has described locks a name until the program resolves it. That is a nuisance, and a report of it is evidence.
- Package `gen` and `permit` share their rules. A change of them changes both, and has to be looked at for both.
- The documents of `plus` have to say who decides what may be written, and that it is not this library.
