# ADR 0006: Login and writes by name in module plus

- Status: Proposed
- Date: 2027-01-02

## Context

Module `plus` opens a session over TLS, browses, and reads values of data blocks by name. [ADR 0002](0002-s7commplus-profile.md) put writes after all of that, "with an ADR of their own", and deferred the login until there is enough evidence. On 2027-01-02 the maintainer asked for both: login with credentials that the user supplies, and authorized writes of process values by name, with a clear outcome for each value and the safeguards of the classic client. Program downloads, firmware, protection settings, forcing, start and stop stay outside. So do sessions with a session key.

This record has the design and the evidence. No code of it exists.

**Recommendation in short: writes first. The login waits.** Replies to writes over TLS are recorded from a CPU, and a write needs no login where the CPU gives access without one. No login over TLS is recorded, nothing certain is known about which form a CPU takes, and a wrong attempt may lock somebody out.

### Kinds of evidence

*Recorded*: octets of a CPU that were published, by the word of the project that did so. *Reported*: a project says that it saw this on a CPU, without the octets. *Sources*: what implementations do. Nearly all of them go back to one origin ([ADR 0002](0002-s7commplus-profile.md#there-is-no-specification)), so their agreement shows little about a CPU. Siemens documents neither request. **Nobody in this project has tried a write or a login on a CPU.**

| Short name | Source, as read for this |
|---|---|
| *python* | [s7commplus-python](https://github.com/gijzelaerr/s7commplus-python) `f5431f5`; `#` is an issue or pull request there |
| *lean* | [s7commplus-lean](https://github.com/gijzelaerr/s7commplus-lean) `68dacdb` |
| *driver* | [S7CommPlusDriver](https://github.com/thomas-v2/S7CommPlusDriver) `dbd61e4`, LGPL |
| *node-red* | [node-red-contrib-s7-plus](https://github.com/DataLogXE/node-red-contrib-s7-plus) `0d231f9`, LGPL |
| *OpenPEData* | [OpenPEData](https://github.com/factorybyte64/OpenPEData) `81d958b` |
| *monindo* | [s7comm-java-server](https://github.com/monindo/s7comm-java-server) and [-client](https://github.com/monindo/s7comm-java-client) v0.2.2, AGPL |

They were read for facts. Nothing is copied from them, except data under MIT with its licence, as in the tests of `plus` today.

### What is known about a login

[plus/ACCESS.md](../../plus/ACCESS.md) has the table of 2026-12-31. Both forms answer a challenge of 20 octets (attribute 303), and differ in the answer:

| | Older form | Newer form |
|---|---|---|
| The answer | SHA-1 of the password, XOR the challenge, to attribute 304. No user name | A structure, encrypted with AES-256-CBC, to attribute 1846. The key is made from a secret that both ends of this TLS session can export (label `EXPERIMENTAL_OMS`). Inside is the SHA-1 of the password, or, with a user name, the password itself |
| Needs key material of Siemens | no | no |
| Who sees the exchange inside TLS | can guess the password offline. Can also answer any later challenge with the SHA-1, without guessing | cannot read the answer without the secret of the session |
| Who was accepted as the CPU | has the same | can decrypt the answer, and has the SHA-1 or the password |

All of this is from *python*, *driver* and *monindo*, one origin; the last two rows follow from the forms. So **being bound to the session protects nobody who accepted the wrong certificate.** The login of sessions with a session key does need key material of Siemens. It is out, and stays out.

| Fact | Recorded | Reported |
|---|---|---|
| A login over TLS that succeeds | **no** | *lean* (`docs/COMPLETENESS.md`, H2): the older form on a CPU 1512SP F-1 PN V4.1.6 configured as V3.0 (level 3 to 0); the newer one with a user name on a CPU 1211C V4.7 (4 to 1) and a CPU 1512SP F-1 PN V4.1 (4 to 0). *python* #105: a CPU 1512SP-1 PN V2.9 |
| A wrong password | **no** | Older form: `0x2605990007CD0016` (*lean*). Newer form: `0x80008318FFFFFF9C`, on a CPU 1211C V4.7 and a CPU 1512SP F-1 PN V4.1 (*python*, `_handshake.py`) |
| Which form a CPU takes | **no** | The sources choose by order number and firmware in the text that names the device. They disagree on the software controller. *lean*: a CPU with V4.1.6, configured as V3.0, says V3.0 in its text and took the older form |
| What repeated failures lead to | **no** | Siemens documents a lockout for local user accounts, in which the right password is refused too, with no sign of the lockout. Nothing was found for the passwords of access levels |

Of the four conditions in [ACCESS.md](../../plus/ACCESS.md#what-would-reopen-the-login), the first three are not met. The fourth, "a server that enforces the levels, or one of another origin", is met by its letter only: the server of *monindo* refuses names and values until the password has come, but it knows one level, and shares its sources. **So slice 7 cannot begin by the conditions that were set.**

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

1. For each member: a CRC-32 (polynomial `0xF4ACFB13`) over name, type and bounds. The CPU sends it with the types. **For this record it was computed for all 123 different members in the recorded replies of the CPU 1512C-1 PN that the tests of `plus` hold, and all 123 agree.**
2. For the address: the same CRC over the values of step 1 along the path, with `0x89` between them. **Not recorded.** *node-red* and *OpenPEData* agree, and their test values came out the same here. *monindo* has it for direct members of a data block only. The knowledge goes back to one project, HarpoS7 (MIT).

It sees another name and another type. It does not see the name of the data block, another upper bound, another length of a text, or other contents of a structure.

**What is not known about writes:** whether a CPU enforces "not writable from HMI", or lets the client do it (*python* says of these settings that they only inform); which access level a write needs; whether the browse result marks a data block of a safety program (no such mark was found in any source); whether all items of one request are written in the same moment.

### What the two simulators can show

| | s7commplus-python 0.11.0 | monindo server 0.2.2 |
|---|---|---|
| Write, refusal of one item | yes | yes: refuses each change until a policy allows it |
| Checksum | ignored | compared, when it is not 0 |
| Login | both forms, each challenge once. **Refuses nothing at any level** | both forms, and refuses everything else before. The newer one needs Java 25, and the image of the harness has Java 21 |
| Lockout | no | ends the connection after three wrong passwords, and a new one may try again |

They can find mistakes in this code. They cannot show that a CPU agrees. In s7comm-interop no adapter offers a password, and the `plus` clients only read (its AGENTS.md, rule 7): each slice needs a change there.

## Decision

### Writes (slice 8, first)

1. **One value of a data block, by name, in one request.** Of an elementary type: Bool, the integers, the bit strings, Real, LReal, Time and LTime, the list of ADR 0004. Also one element of an array, or a member of a structure. Not the areas I, Q, M, T and C, no texts, dates, hardware identifiers, whole arrays or structures. What reading decodes is no reason to write it: a table of its own in the code names the evidence of each type. NaN and infinity are refused, as in `typed`.

   Several values in one request are for later. The replies above allow an outcome for each, but one request with one value has nothing to mix up, and a program that writes several stops where it wants to.
2. **Writing is not in `Session`.** It needs a `Writer`, and a `Writer` needs two things: **the list of the names that may be written, one by one** (no pattern, no "all"), and a function of the program that is asked for each write. Without either, nothing can be written. A program that only reads cannot write by mistake: it would not compile.
3. **Before each write the description is asked for again:** the name and type of the data block, each type on the way, and the settings. This is the check that `Read` makes after the values, plus the settings, which `Read` does not compare. Anything else than what was browsed is `ErrStale`, and nothing is sent.
4. **The write carries the checksum of the symbol.** The check in 3 takes at least three requests, and a download can come between it and the write. With the checksum the CPU compares in the same request. That is believed and not recorded, so 3 stays. A checksum that is computed as 0 would switch the comparison off: such a name is refused. If step 2 of the rule is wrong, a CPU that compares refuses the write, and nothing is lost but the write. The checksum that the CPU sent for each member has to agree with step 1, or the name is refused.
5. **Four outcomes, those of `typed`:**

   | Outcome | When | Error |
   |---|---|---|
   | acknowledged | return value 0, no item listed, the reply complete | none |
   | refused | a complete reply that refuses: a return value whose last 16 bits are 19, with item 1 listed and no other, or a return value of a table in the code that names its evidence for "refused as a whole" | `*RefusedError` with the codes |
   | unknown | everything else after the first octet of the request may have left: no reply, `ctx` ended, the session ended, a reply that is cut, contradicts itself, names another item, or has a return value that the table does not have | `ErrOutcomeUnknown`, beside what happened |
   | not sent | everything before that: not listed, not authorized, stale, not understood, a session that had ended | its own error, and never `ErrOutcomeUnknown` |

   This is the rule of `client.ErrOutcomeUnknown`. `plus` does not import the classic packages, so it has a value of its own with the same name and meaning. It is stricter in one place: the sources do not agree on what a return value without a list means, so one that nobody has described is unknown and not refused.

   When `ctx` ends, the session goes on today, and the late reply is read and dropped. The outcome stays unknown: a program has been told so and may have acted.
6. **Nothing is sent again.** Not after a refusal, not after a stale address, not after a lost reply, not on a new session. `Read` asks one by one when the CPU refuses a whole request; a write never does.
7. **After an unknown outcome the `Writer` sends nothing more for that name** until the program calls `Resolve`. Only this `Writer` knows it: another one, or the program after a restart, does not.
8. **What is not understood is refused.** The member, or anything on the way to it, that is not accessible, is read only, has a layout or a type that is not known, or could not be browsed. Whether a CPU would refuse a member that is read only is not known, so the `Writer` does not leave it to the CPU.
9. **A data block has to be no part of a safety program, and the CPU does not say.** ADR 0004 (point 6) asks the export of the project for it: `ProgrammingLanguage` is `DB`. So each entry of the list carries that language, and only `DB` is accepted. An empty one refuses. `plus` cannot check where the program got it. Package `gen` and s7commctl can fill it in from the export, and the documents say that this is the way. Whoever types it in has made the statement themselves.
10. **A write is logged** with its name and outcome, not with its value, on the logger of the configuration.

#### Does this replace the marker of ADR 0004?

In part. The marker is there because a classic address is a number of octets that says nothing about what lies there.

| The marker of ADR 0004 | Here |
|---|---|
| The layout is the one that the code was made for | names and types are asked for before the write, and the checksum goes with it |
| The project allows this write (the marker covers the write policy) | the settings of the CPU, before each write. What only the export has, such as know-how protection, is not seen |
| The data block is no safety block | the statement in point 9 |
| A human put it there for this purpose | the list of names, in the program and not in the CPU |

What neither protects from:

- **The wrong controller.** Two CPUs with the same program look the same. The certificate says which one it is, if it was checked.
- **Another meaning under the same name and type,** such as a speed that is now in percent.
- **A data block that was deleted and made again** between the check and the write with the same member: the checksum does not have the name of the block.
- **The program of the PLC.** It can overwrite the value in the next cycle. An acknowledgement does not show that the value was kept, or that the process did anything. Reading back is no proof either, and is never called a confirmation.
- **Other clients,** which can write in between.

A write is no safety function and replaces no interlock.

### Login (slice 7, when its evidence is there)

11. **Slice 7 does not start before the conditions 1 to 3 of ACCESS.md are met,** or the maintainer says that reported evidence is enough. What a start without them would mean: code that is believed to be right, tested against two simulators that share its sources, and a mistake that can lock a user account of a plant. The points below are the design for then.
12. **The program names the form, and nothing chooses or changes it.** The form that is bound to the session is the default. The older one has to be asked for by a name that says what it is. If the text of the device does not fit the named form, or cannot be read, the login is refused and nothing is sent. **There is never a step from the newer form to the older one,** not after a refusal and not as a hint in an error that a program could act on.
13. **Never without a certificate that was checked.** With `InsecureAcceptAnyCertificate`, `Login` returns `ErrConfig` before anything is sent, for both forms, since whoever is at the other end gets the password or what is as good. There is no option to allow it. `RootCAs` and `PinnedSHA256` are both enough.
14. **The password comes from a function that is called once,** after everything that can be checked before has been. It returns octets that the module may overwrite, and does after the answer is built. The password is in no configuration, no field of the session, and not kept for a later login. This is best effort: Go may have copied memory, and the hash and the buffers of TLS are out of reach.
15. **It is nowhere else.** In no log, error, `String`, report, example, recording or argument of a command. The same holds for its hash, the challenge, the answer and the exported secret. A test logs in with a marked password and looks for it, in several encodings, in all that comes out.
16. **One call is one challenge and one answer.** No retry, no second form, no list. After a login that failed or has no outcome, the session refuses another `Login`: a further attempt needs a new session, which is a decision of the program. That does not count attempts over several sessions, and the documents say what a lockout is.
17. **What success is.** The CPU did not refuse, and the access level was read again. `Login` returns that level. It is what the CPU advertises, and no proof of a right. A level that did not change is returned as it is, with an error that says so. A refusal is not called "wrong password", because a lockout looks the same. No reply: `ErrOutcomeUnknown`, and the session is closed, since nobody knows what rights it has.
18. **No guessing, no recovery, no storing, no way around.** No password from a project file, and none of the key material that other implementations carry.

### API, beside the classic one

A sketch. Names may change in review.

```go
// Writable is one value that may be written.
type Writable struct {
	Name     string // as for Program.Variable, such as "Tank.Setpoint"
	Language string // of its data block, from the export of the project; only "DB" is accepted
}

type Operation struct {
	Name  string
	Block string
	Type  DataType
	Value any
}

func NewWriter(s *Session, p *Program, list []Writable,
	authorize func(context.Context, Operation) error) (*Writer, error)

func (w *Writer) Write(ctx context.Context, name string, value any) (Outcome, error)
func (w *Writer) Unresolved() []string
func (w *Writer) Resolve(name string)

// Later, with slice 7.
type Credentials struct {
	Form     LoginForm                // LoginSessionBound is the zero value; LoginLegacyHash has to be named
	User     string                   // empty for the password of an access level
	Password func() ([]byte, error)   // called once; the result is overwritten
}

func (s *Session) Login(ctx context.Context, c Credentials) (Access, error)
```

| | Classic, generated (`typed`) | Classic (`client`) | `plus` |
|---|---|---|---|
| Writing exists | in `typed.Writer` | in every client, unless `WithAllowedJobs` forbids it | in `plus.Writer` |
| What may be written | `gen.Options.Writable`, by name | any address | the list, by name |
| Asked for each write | `authorize` | – | `authorize` |
| Checked before | length and marker of the block | – | names, types, settings; the checksum goes with the write |
| Outcome | `Outcome` and an error | `WriteResult` for each item | `Outcome` and an error |
| Lost reply | `client.ErrOutcomeUnknown`, then `ErrUnresolved` | `client.ErrOutcomeUnknown` | `plus.ErrOutcomeUnknown`, then `plus.ErrUnresolved` |

`value` has the Go type that `Read` gives for the name. Another one is `ErrValue`, and nothing is converted.

**What breaks in `plus` (v0):** nothing that compiles today. Only names are added. What changes is a promise: "this module only reads" becomes "a `Session` only reads", in every document that has it.

**The test that holds "it only reads"** (`plus/scope_test.go`) becomes one that holds what may be sent, and gets stricter and not wider:

- The simulated CPU of the tests already judges each request of every test. A test has to state that it writes, which addresses, and how often. Everything else stays refused: SetMultiVariables to another object than the one stated, with more than one value, or twice.
- SetVariable stays refused until slice 7, and then only for the attributes 304 and 1846 of the own session, once. Creating and deleting other objects, attribute 2167 (the operating state), the clock and the functions of a download stay refused for good, each with a case.
- The search for words in the exported names (`passw`, `write` and so on) becomes a list of the names that may have them, and the list of places that send gets one place for each slice.
- A test of types: no method of `Session` and `Program` writes.

## Order of work

| PR | Has | Tests |
|---|---|---|
| 1 | Encoder of the request, decoder of the reply, in `internal/wire` | The five recorded replies; the 177 cases for write replies in the corpus of *lean* (MIT; made up, and named so); fuzz target `FuzzDecodeWriteReply`, with the rule that what is not complete is never "acknowledged" |
| 2 | The checksum | The recorded members, in `plus/internal/wire/testdata`; published values for step 2, marked as not recorded; fuzz target for the path |
| 3 | `Writer`, outcomes, the new scope test | A table with each row of point 5. Hostile peers: no reply, a reply cut at each octet, another item, an item twice, two replies, a reply after `ctx` ended, a session that ends before, during and after the request, a program that changes between check and write, a type that grows without end. Each looks at what the peer got, and that it got it once |
| 4 | s7comm-interop: both adapters allow writes to listed values, by the maintainer's word; then the interop tests here | Written and read back with each type; a refusal from each server; a wrong checksum and a changed program with the server of *monindo*. The other server ignores the checksum, and a test says so |
| 5 | Documents, the compatibility matrix, an example, a page for commissioning | `docs-check` |
| later | Login: a recording by arrangement, then the harness with passwords and Java 25, then code | The simulators in both forms, right and wrong; the search for the password in point 15 |

**"Not yet verified" until somebody has tried a CPU:** that a CPU takes the request as built here; every type of point 1; the checksum of step 2, and that the CPU compares it; the return values other than 0 and 19; a write on an S7-1200; what happens to a member that is read only; and later all of the login. "Simulator verified" says that two servers of one origin agree with this code. The proposed plan in [CONTROLLER-VALIDATION.md](../CONTROLLER-VALIDATION.md) gets these as steps, on a CPU that controls nothing.

## Alternatives

- **Login first, or both together.** A login widens what writes can reach. But it has the weaker evidence and the worse mistake, and writes do not wait for it. On a CPU that takes a write only after a login, writes stay impossible until slice 7.
- **Only the newer form.** Then CPUs with older firmware have no login. They are the ones for which the older form was reported. It is question 4.
- **Choose the form by the text of the device,** as all sources do. It is convenient, and one false text from the other end would choose the weaker form.
- **Password in `Config`, and the login as a part of `Dial`.** It would be kept as long as the configuration, be printed with it, and be sent again at each new connection: that is how accounts are locked.
- **Accept a login without a checked certificate with a second option.** A program that has the certificate can pin it. One that does not would give its password to whoever answers.
- **No checksum, as today.** Then only the check before the write stands between a download and a write to another variable. Reading has the same gap, and looks again afterwards. A write cannot be taken back.
- **The checksum and no check before.** One request instead of four or more. But step 2 is not recorded, and it does not see the settings or the name of the data block.
- **The times of the last change and load of the data block,** asked for in the request of the values, as one reader does. A write has no place for a question in the same request, and no recording shows what a download does to these times ([plus/README.md](../../plus/README.md)).
- **Only direct members of a data block,** as *monindo*. The rule for deeper ones has two sources, and is refused and not wrong if a CPU sees it otherwise.
- **The marker of ADR 0004 here too.** It would need a member that a human puts in each data block, for what the CPU can now tell by name.
- **An option `AllowWrites` in `Config`.** One switch for everything. A list says what.
- **`Session.Write(ctx, map[string]any)`.** Short, and with no place for the list, the function and the memory of point 7.
- **Ask one by one after a refused request,** as `Read`. A request that was refused as a whole may not have been.

## Questions for the maintainer

1. **Writes first, and the login waits for conditions 1 to 3 of ACCESS.md?** Proposal: yes. I would ask for a recorded login by arrangement now, since it takes longest.
2. **Names, a check before each write and the checksum, in place of the marker that ADR 0004 makes mandatory for classic writes?** The second step of the checksum is not recorded. Proposal: yes, for members of structures and elements too. ADR 0004 stays as it is for classic writes. [What the marker does that this does not](#does-this-replace-the-marker-of-adr-0004).
3. **Is it enough that the program states the language of each data block, with the export as the documented source,** or must the library read the export itself as ADR 0004 does? Proposal: enough. The library cannot see where the word comes from, and says so.
4. **The older form of the login at all?** Proposal: yes, later, and only when it is asked for by name, with a checked certificate.
5. **May the adapters in s7comm-interop write to listed values now,** and have a test password and Java 25 when slice 7 starts? Proposal: yes to both.

## Consequences

- Programs can write process values to an S7-1200 or S7-1500 with optimized data blocks, which classic S7comm cannot reach.
- A write costs at least four requests: three to check, one to write. A program that writes often will notice. That is accepted for the first version.
- A CPU that compares the checksum otherwise than believed refuses every write. Then a report from a user is what corrects it.
- A return value that nobody has described locks a name until the program resolves it. That is a nuisance, and the report of it is evidence.
- `plus` stops being a module that cannot change anything in a plant, and its documents have to say who decides what it may write.
- The password of a CPU never passes through this module before slice 7.
