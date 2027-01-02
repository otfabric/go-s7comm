# go-s7comm Releases

## v0.35.0

**Date:** not released
**Previous release:** v0.34.0

A new package, `permit`, decides from an export of TIA Portal which values a program may write by name. It reads files and writes nothing. `gen` refuses writes that it let through when the files of an export contradict each other, and `typed.Writer` remembers an unknown outcome in one more case. Look at the list under Fixed when you generate writes.

### Added

- **Package `permit`** ([ADR 0006](docs/adr/0006-s7commplus-writes.md), step 2). It is for writes by name, which data blocks with optimized access need. No package writes with it yet.
  - `permit.Read` takes a fingerprint, the list of values and the files of an export, and gives a `Permit`, or every reason why not. What may be listed follows the rules for generated writes ([ADR 0004](docs/adr/0004-writes-from-generated-code.md)), from the same code. Everything is read from the export: a program cannot state that a data block is no safety block.
  - `permit.Marker` gives the start values for the member `BindingMarker` that such a data block needs. It is not the `LayoutMarker` of generated writes, and a data block can have both.
  - **Every file has to be an export in XML,** also those with the types. Source files are refused.
  - The fingerprint and the list of names belong in the source of the program: see [API.md](API.md#permit).
  - `permit.Member` has `ExternalAccessible`, `ExternalVisible` and `ExternalWritable`, as the export says them of the member itself.
- `project.ReasonOtherType`, for an issue: the use of a type lists other members than the type has.

Everything here is offline. Nothing in this release was validated with a physical Siemens controller. The marker is made against accidents, and is no signature. [LIMITATIONS.md](LIMITATIONS.md#permissions-to-write-by-name) has what the package cannot see.

### Fixed

- **`gen` made writes for a data block that another file of the export contradicts.** Package `project` leaves out what is no global data block. So an instance data block, an array data block or another object with the same name or number was ignored, also when it was one of a safety program (`F_DB`). The same for a type that was left out and has the name of one in the data block. Such a data block is refused for writes now, with the reason. Affected: v0.29.0 to v0.34.0, `gen.Generate` with `Options.Writable`.
  - Who notices: a program that gives `project.Read` files of two controllers, or old files beside new ones. One export of one controller has no such thing, unless two software units have a block with the same name. Watch tables, force tables and screens do not count. Functions, function blocks and organisation blocks have numbers of their own, so only their names count.
  - Migration: read the files of one controller, exported at one moment. Reading, and code that only reads, works as before, with the issue in the list.
- **`typed.Writer` forgot a write when code of the program panicked within it,** after the request had left. Such code is a context of the program's own, in a client with `WithRequestTimeout(0)`. A program that recovered from the panic could then write the value again without `Resolve`. The value is blocked until `Resolve` now, as after every other unknown outcome. `runtime.Goexit` in that place is the same. Affected: v0.29.0 to v0.34.0.
- **The 10 seconds that an authorization holds stood still while the computer slept,** and ended when the write got its turn. They go on now, by the clock on the wall too, until the write is sent. Affected: v0.34.0.
  - Who notices: a program whose controller takes long to answer the two questions before each write, for its length and its marker. Their time counts now. And one whose clock is set forward just then. The write is not sent, the error matches `ErrAuthorizationExpired`, and `Write` can be called again.
- **`gen`: a source file with a name that begins with `+build` left the generated code out of a build,** without an error from `Generate`. Go took the line with the name for a build constraint. A name that begins with `+` is in quotation marks now; the code for every other name is the same as before. Affected: v0.29.0 to v0.34.0, `Generate` and the manifest in it.
- `gen.Generate` with a long `Options.Writable` took a time that grew with the list times the members of the data block. 2,000 values of 32,000 members took 2.3 seconds on one machine, and take 0.3 seconds now.

### Changed

- **`project` compares the members that a use of a type lists in an XML export with the type.** When the names, types, dimensions, order or number of them differ, one of the two files is older, and a restriction can be missing. That is an issue now (`ReasonOtherType`), in `Project.Issues`. So are members listed for what is no PLC data type. Reading goes on; `gen` refuses to write to such a data block. All 24 lists in the exports of real projects in this repository agree with their types.
  - Affected: v0.29.0 to v0.34.0, `gen.Generate` with `Options.Writable`, which made writes from such files.
  - Who notices: a program that takes an empty `Project.Issues` as a condition, and one that generates writes from files that do not belong together.
- **A restriction in an XML export that is neither true nor false is an issue,** wherever it stands, such as `ExternalWritable="maybe"`. Before it was one only as a `BooleanAttribute`. The value itself was refused for writes, and now the whole data block is, because one that nobody understands can mean more.
- **`gen` refuses `BindingMarker` as a value to write,** in any spelling, as it refuses `LayoutMarker`. This is a direct member of the data block with that name, which is the marker for writes by name from now on.
- The rules of `gen` for values to write moved to an internal package, which `permit` uses as well. But for that name and what is above, the code that `gen` writes, its errors and its markers are the same: kept code, tests and some 117,000 answers from before and after were compared, for files that agree with each other.

---

## v0.34.0

**Date:** 2027-01-02
**Previous release:** v0.33.0

An authorization of a generated write is for now, and does not wait for ever. Programs that write one value from several goroutines, or that have many writes waiting, can notice.

### Added

- `typed.ErrAuthorizationExpired` tells an authorization that got old from a refusal by your function. Both match `ErrNotAuthorized`.

### Fixed

- **`typed.Writer` sent a write with an authorization from before.** It makes one write after the other, and asks your function before a write waits for its turn. While it waited, another write of the same value could be sent, and the older value then replaced the newer one. Or that other write had no outcome, the program called `Resolve`, and the waiting write was sent although nobody had been asked since. Such a write is not sent now: the outcome is `OutcomeNotSent`, and the error matches `ErrNotAuthorized` and `ErrAuthorizationExpired`. The same when it waited more than 10 seconds for its turn. Affected: v0.29.0 to v0.33.0.
  - Who notices:
    - A program that starts two writes of the same value at once. One is sent and the other one is not, where both were sent before, in any order.
    - A program in which something else writes the value all the time with the same `Writer` while a person is asked. The person's write is then never sent, however often it is tried. Stop the other one first.
    - A program with so many writes waiting, of any values, that one waits more than 10 seconds.
  - Migration: on `ErrAuthorizationExpired` call `Write` again, which asks your function again.

### Tests

- The references are those of s7comm-interop v0.12.0. Both peers pass all fixtures as before.

---

## v0.33.0

**Date:** 2027-01-01
**Previous release:** v0.32.0

Minor release: a write whose answer cannot be used now says that its outcome is unknown, in every call that writes. Before, only `WriteItems` said so.

> **Affected versions: v0.18.0 to v0.32.0.** In these, `WriteMulti` could report an item as written that it never sent, and `ReadMulti` could return a nil result without an error. If you use either, update, and read the first two points under Fixed.

**Do not repeat a write automatically after an unknown outcome.** Reading the value back shows what it is now, not whether the write was carried out: the program in the PLC or another client may have changed it since, and it may have had that value before. What to do next is a decision of the application or of a person.

The exported API is the same, so gorelease would allow a patch. It is a minor release because errors match more than before and have another text, and because an answer that was taken for a success is now an error. No option restores the previous behaviour. Nothing in this release was validated with a physical Siemens controller.

### Breaking

- **A write whose answer cannot be used matches `ErrOutcomeUnknown`**, besides what it matched before. The PLC may have written all the same. This is for `WriteArea`, `WriteDB`, `WriteBit`, `WriteDBBit` and `WriteMulti`, and for an answer that has another PDU reference or message type, is cut or longer than the PDU, does not parse, or has another number of item return codes than the request has items. The error's text then ends with that of `ErrOutcomeUnknown`. A refusal by the PLC does not match it, in the header of the answer or with an item return code. The session stays open, and nothing is sent again: both as before.
  - Who notices: a program that branches on `ErrOutcomeUnknown`: it reaches that branch in more cases, and was wrong in them before if it took the others for writes that did not happen. And a program that compares the full text of such an error.
  - Migration: on `ErrOutcomeUnknown`, do not send the write again automatically. Read the value back to see what it is now, which does not prove what became of the write, and decide from there. Match with `errors.Is`.
- **The text of `ErrOutcomeUnknown` is another one.** It was `outcome unknown: the write request was sent, its answer was not read`, which is not true when an answer came. It is `outcome unknown: the write request was sent, and no answer says what became of it`. The part up to "was sent" is the same.
  - Who notices: log processing or tests that match the full text.
  - Migration: match with `errors.Is`.
- **`WriteArea`, `WriteDB`, `WriteBit` and `WriteDBBit` check the number of item return codes.** They send one item. An answer with more codes, all of them success, was a successful write; it is an error now, as in `WriteMulti` and `WriteItems`. An answer that does not parse matches `ErrProtocolFailure` here too.
  - Who notices: nobody is known to. No recorded CPU and no server in the tests of this repository answers so.
- **The item return code `0x00` in the answer to a write is an unknown outcome** in every call that writes, `WriteItems` included. It is neither the code for success nor one of the error codes that this library knows. Before, it was an error that said nothing about the outcome, and for `WriteItems` the status `refused`. It is about that item only: the others of the same request are written or refused, as their codes say. The call ends there and sends nothing more. Other codes without a name are refusals, as before.
  - Who notices: nobody is known to, for the same reason.
- **Generated writes (`typed`): after an answer with the code `0x00` the value is blocked until `Resolve`.** `Writable.Write` returned `OutcomeRefused`, and the next write of that value was sent. Now it returns `OutcomeUnknown`, and the same `Writer` sends no write of that value any more: each one is `OutcomeNotSent` with `typed.ErrUnresolved`. Every other answer that cannot be used did this before, as did a write without an answer.
  - Who notices: a program that writes with generated code to a controller that answers so, of which none is known.
  - Migration: handle `OutcomeUnknown` if you do not yet. Read the value back, decide what to do with what you find, and call `Writer.Resolve` with the name of the value. Do not call it without looking, and not from a loop that writes again.

### Fixed

- **`WriteMulti` gave nil, which means written, to items that it had not sent**, v0.18.0 to v0.32.0.
  - When: an item is too large for one request (more than 452 octets at a PDU size of 480, more than 212 at 240), smaller ones come before it in the call, and the call fails. The large item was written first, ahead of the smaller ones that were collected until then. When it failed, only the items from its place on were marked. Those before it, which were not sent yet, kept nil.
  - What a program saw: the call returned an error, but that of these items was nil. There was no wrong nil when the call returned no error.
  - In the same order the opposite could come too: a large item that was written got the error of a smaller one that failed after it.
  - **With an older version, take no nil of `WriteMulti` for written when the call returned an error.** Read the values back to see what they are now. To avoid it, put the large items first in the call, or write each of them with a call of its own. From v0.28.0 on you can also use `WriteItems`.
  - Not affected: `WriteItems`, writes from generated code (`typed`), `WriteArea`, `WriteDB`, `WriteBit` and `WriteDBBit`.
  - Now every item that has no outcome of its own has the error of the call, one with no data included. The items are also written in their order, so a large one goes after the smaller ones before it. A program that counted on the large one going first has to put it first. The order is that of the requests and of the items in them. It does not make the call atomic: the PLC may carry out a part of it only, and its program may run in between.
- **`ReadMulti` could return a nil result with a nil error**, v0.18.0 to v0.32.0, in the same order and for the same reason: an address too large for one answer (more than 462 octets at a PDU size of 480, more than 222 at 240) behind smaller ones, and a transport failure or the end of `ctx` while it was read. A program that used the result without looking stopped with a nil pointer. No result is nil now, and the addresses are read in their order. `ReadItems` is not affected.
- **The comment of `Twin.Start` said that the time zero is the moment at which it returns.** It is the moment inside `Start` at which the clock begins to run, after the faults from `0s` are in place, as [API.md](API.md#a-start-of-its-own) and [ADR 0005](docs/adr/0005-digital-twin.md) say. What `Start` does is the same.
- [ADR 0002](docs/adr/0002-s7commplus-profile.md) called the S7commPlus code of monindo's Java server and client their own work. It names HarpoS7 and s7commplus-python as sources, so it is a second simulator and no independent evidence.

### Documentation

- [Commissioning](docs/adr/0004-writes-from-generated-code.md#commissioning) in ADR 0004 names `s7commctl compare marker`, new in s7commctl v0.18.0, as the check after a download. It reads only, and does not replace the check before each write.
- [ADR 0002](docs/adr/0002-s7commplus-profile.md) records the maintainer's answer to question 5: the harness may run monindo's S7commPlus server, AGPL-3.0, as a container that is not linked and is built where the tests run.

### Tests

- `WriteMulti`, `WriteItems`, `ReadMulti` and `ReadItems` with small and large items in up to 26 orders, and each kind of failure at each request: what they say of each item is compared with what the other end received and confirmed, and the order of the requests with that of the items, which `ReadItems` does not promise.
- Generated writes against the server of this repository, with 14 answers that cannot be used and 3 refusals in place of its own: the outcome, that nothing more is sent for that value before `Resolve`, and that other values are written.
- Answers to a write that are damaged at random: what each call says of each item is compared with what the format says.
- Each call that writes, with 16 answers that cannot be used and 5 refusals, and the same for the second part of a write in several requests: what the error matches, its text, that one request is sent, and that the next write on the session works. The same answers to a read never match `ErrOutcomeUnknown`.
- The tests run on a 32-bit architecture in every pull request, and `make check` typechecks them for it. Before, only the nightly run did.

### Dependants

- s7commctl v0.18.0: its tests were run with this version. `write` keeps its exit codes. After an answer that cannot be used it now shows the library's text and "read the value back", instead of a sentence of its own. One of its tests, `TestUnusableWriteAnswer`, compares that sentence and has to change with the update.

Module `plus` has [notes of its own](plus/RELEASE.md).

---

## v0.32.0

**Date:** 2027-01-01
**Previous release:** v0.31.0

Minor release: a simulated controller in real time can wait for its start. The API has additions only, and a twin that does not use them behaves as in v0.31.0 but for the fixes below. The client, `server`, `project`, `gen` and `typed` are the same code.

The simulated controller and generated writes stay experimental. Nothing in this release was validated with a physical Siemens controller: the evidence is from tests of this repository, other implementations and public recordings.

### For users of generated writes, v0.29.0 and later

**A new marker in the project stops an older program only when it is in the controller.** A download can keep the old one, as Siemens describes it. Then a program that was built before still writes, also a value that the project has restricted since. So stop the older programs first, load the project, and compare the marker in the controller with the one of the project before anything writes again: [Commissioning](https://github.com/otfabric/go-s7comm/blob/v0.32.0/docs/adr/0004-writes-from-generated-code.md#commissioning) in ADR 0004 has the steps.

The library behaves as before. The documents of v0.29.0 to v0.31.0 promised more than that. No controller took part in this.

### Added

- **A start of its own for a scenario in real time** (`twin.Options.WaitForStart`, `Twin.Start`). Without the option the time zero is `New`, as before, and what happens until the first client is connected is lost to it. With it clients connect, read and write while the clock stands at zero, and no signal, step or fault comes, also no fault from `0s`. The time zero is the moment inside `Start` at which the clock begins to run, after the faults from `0s` are in place. It is not exactly the moment at which `Start` returns: the scheduler of Go or the machine can delay the return, and that is time of the scenario. The signals and the tasks that are due at zero run on another goroutine, so they can be late too, and `Start` does not wait for them; a `Do` after `Start` does. It starts once: another call is `twin.ErrStarted`, and on a closed twin it is `twin.ErrClosed`. The event `twin.ClockStarted` tells of it, with the time zero. [API.md](API.md#a-start-of-its-own) has a table of what each call does before and after.

### Fixed

- **A fault with a short time after zero could be lost in real time**, v0.31.0. When the machine stalled for longer than that while `twin.New` or a simulated restart placed the faults, a fault `restart` or `another project` whose `From` had passed did not come, and one whose `Until` had passed had no event. Others that were late began in the order in which they were set, and not in that of their times. All of them come late now, in the order of their times and with their events. What `SetFault` does with a time in the past is as before, and is documented now.
- **What begins at the time zero took time of the scenario in real time**, v0.31.0. `twin.New` and a simulated restart took the time zero first, and then put the faults from `0s` in place. When that was slow, for example because `unreachable` ends connections, the events had a time above zero, and signals and short faults had lost that time. Now the clock stands until all of it is in place.
- **Faults from `0s` began in the order of the file, and the CPU state not first**, v0.31.0, also in simulated time. ADR 0005 says what comes first within one moment: Stop or Run, and then other faults. At every other time it was so already, and now also in `twin.New` and after a simulated restart. A test that compares the events of time zero can see another order.
- **The event `TaskFailed` could be dropped** when `Limits.Events` others waited, v0.31.0. A program that ends on it would have gone on with values that stand still. This is a gap in what the package promises, and nobody is known to have met it. The last `TaskFailed` of each task is kept now, over the limit. An earlier one of the same task that still waits then goes, and counts in `EventsDropped`.
- **`Twin.Flush` could wait for an event that came after it**, v0.31.0, when the last one that it waits for was dropped. When `Options.Events` waited for the caller of `Flush`, that had no end. Now an event that was dropped counts as over when those before it are.

### Changed

- The documentation says that a later version can have more kinds of events.
- `twin.New` in real time has its time zero when the scenario is in place, which is at the end of `New` and not in the middle.

### Tests

- A machine that stands still for an hour at each look at the clock, in `New`, `Start` and a restart: every fault comes.
- A clock that moves with each look, and a fault that takes an hour to begin: what begins at zero has the time zero, and the clock is at zero after it. Failures of tasks with an observer that is blocked, and `Flush` with one that waits for its caller.
- From `Start` on, 700 moments and all events are those of a twin without the option, however long it waited.
- `Start` from several goroutines, from `Do`, a step and `Options.Events`, and beside `Close`; a twin that is closed and never started.

---

## v0.31.0

**Date:** 2027-01-01
**Previous release:** v0.30.0

Minor release: a simulated controller made from a Siemens project, for tests of programs that talk to one. It has the first three of four steps of [ADR 0005](docs/adr/0005-digital-twin.md). The API has additions only. The client and `typed` are the same code as in v0.30.0, and a server that uses none of the new functions answers as before. Package `project` has a fix for platforms with 32 bits, takes more for protected, and `gen` is faster: see Fixed and Changed.

**It is a simulator and no PLC runtime:** it runs no PLC program and does not do what PLCSIM does. A write that works with it is no evidence that a real controller accepts it. The guide is [Test without a PLC](docs/guides/test-without-a-plc.md).

### Added

- **Package `twin`, experimental.** `twin.New` takes a `project.Project` and its manifest, and gives a server with:
  - each data block that has a number and a layout, with the start values of the project;
  - the areas I, Q, M, T and C as far as the PLC tags reach, or as large as an option says;
  - write protection as the project declares it: a client gets `0x03`;
  - an identity that says "Simulated PLC", unless the program sets another.
- **Strict by default.** A start value that is not understood makes no twin, and `ErrIncomplete` has all of them. `Options.ZeroUnknown` takes zeros and lists them. `Twin.Report` also has every data block and tag that was left out (`Omitted`), or that is there with less than the project says (`Limited`), with the reason.
- **Only recorded behaviour of a CPU family.** A twin of an S7-300 tells the length of its data blocks, lists them and counts them, so writes of generated code work with it. S7-400, S7-1200 and S7-1500 are not recorded doing that, so a twin of those does not, and generated code refuses to write. `Options.BlockLengths` turns it on, with an event.
- **Behaviour in steps.** `Twin.Every` runs a Go function in a cycle. It reads and sets values by the names of the project (`twin.Get`, `twin.Set`), and what it sets is applied as a whole or not at all. An error, a panic or a step over its time stops the task, with an event. A value that does not fit exactly fails the step.
- `Twin.Do` runs one function as a step now, without a task, and returns its error.
- **Scenarios in JSON** (`twin.ParseScenario`): constant, steps, ramp, sine, toggle, counter and noise with a seed, in the format of go-ads. A mistake in the file, or a value that its type does not have, is found before anything runs.
- **Simulated time** (`Options.Simulated`, `Twin.Advance`): a test moves the clock, and the same scenario gives the same values and events each time, on every processor. In real time a step that is late is not made up for, and is counted.
- **Faults by name** (`Twin.SetFault`, or `"faults"` in a scenario), for a data block, a value, an area or the whole controller, at a time or at the nth request: refused with a code, late, silent, done and the answer lost, disconnected, cut in the middle of the answer, not reachable for a time, a restart, another project. An event tells of each, so a test can check that it came.
- **A simulated restart** (`Twin.SimulateRestart`). Values that the project declares as retentive stay, all others have their start values again, and every connection ends. It is a model of this package and was not compared with a CPU. What the export does not say is in `Report().Assumed`; `Options.Retentive` names markers, timers and counters.
- **Another project while clients are connected** (`Twin.ChangeProject`), at one moment, whole or not at all. No value is carried over. With it the refusals of ADR 0004 that a controller can bring about are tested from end to end.
- **The CPU state** (`Twin.SetCPUState`), for the families that are recorded telling it, S7-300 and S7-400, or with `Options.CPUState`. It changes the answer and nothing else: tasks, signals, reads and writes go on.
- **Events** (`Options.Events`) for steps that failed or were missed, faults, restarts and another project, with a number each. The twin never waits for that function.
- `Twin.Close(ctx)` ends the contexts of the steps and the server, and waits for the functions of the program that the twin called, and says which did not return.
- **`server.Server.WriteSpans`** writes several spans of memory from the host side, bits with a mask, as one step: all are checked before one byte is written, and no request sees a part.
- **`server.Server.Replace`** gives the server other areas and blocks at one moment, also while it serves, and with bits that keep their value. **`Disconnect`** and **`SetReachable`** end connections, and **`SetFaults`** sets a function that is asked what goes wrong with each request. New with them: `ErrDisconnected` and `OutcomeItemFault`. A server that uses none of these behaves as before.
- **`project.Variable.Retain`** says whether a value is declared as retentive.
- **`project.NamesOf`** finds values by their full names, such as `Motor.Axis[2].Speed`.
- **`project.Project.Layouts`** gives the layouts of all data blocks, or of those that are named. It checks the manifest once.
- **`project.Layout.Values`** gives the values of a layout without writing the path of each.

### Fixed

All of these are in package `project` or `gen`. Each was run against the published versions that are named.

- **Offsets of large arrays in a program of 32 bits** (386, arm), v0.28.0 to v0.30.0. The size of an array of more than one dimension could wrap: `Array[0..8191,0..16383] of DWord` got a layout with a size that is far too small, where the answer is that a data block has no more than 65,536 bytes. Code that `gen` wrote in such a program (v0.29.0 and v0.30.0) had those offsets: generate it again. For `Array[0..8191,0..255] of String[254]` it had a data block of 4 bytes. In a program of 64 bits the answer was right.
- **Know-how protection counts with every value but `false`**, v0.28.0 to v0.30.0. Before, an attribute `IsKnowHowProtected` with `1`, with `0` or with spaces around `true` was taken for none, and of two such attributes only the first one was read. A data block that has one has no offsets now, as others with know-how protection.
- **`project.Read`: a start value in XML with the name of a constant and no value** was taken for no start value, v0.28.0 to v0.30.0. It is in `Project.Issues` now, with the reason `start`.
- **`project.Read`** took one level more than `MaxDepth` of structures and types in a data block that is an array of a structure, v0.28.0 to v0.30.0. That is `ErrLimit` now.
- **`gen.Generate` took time and memory that did not fit the size of the project**, v0.29.0 and v0.30.0. Measured on one machine, v0.30.0 and now: a source of 29 KB with 29 structures in each other, long names and 64 KB of `Bool`, 1.9 s and 16 GB allocated, now 0.13 s and 34 MB. 4,000 small data blocks, 4.8 s and 4.1 GB, now 0.16 s and 91 MB: the time grew with the square of their number.

### Changed

What a program can notice that only takes this version. The API has additions only, and a check of the API does not show these.

- **Package `project` (experimental):** an empty `IsKnowHowProtected`, `IsWriteProtectedInAS` or `IsOnlyStoredInLoadMemory` in an XML export is kept as an attribute without a value, beside the issue that it had before (none in v0.28.0), and counts as protection. With an empty `IsKnowHowProtected` a data block has no offsets now. `gen` writes no value of a data block with any of the three, as before.
- **The reason why a data block has no offsets** names the type that the member is in, where it named the data block before: `Layout.Notes` has it in `In`, and `gen` writes it in a comment. So generated code can differ in such a comment.
- **Errors.** `project.Project.Layout` returns `project.ErrLimit` when the reasons why a data block has no layout have more than 64 MiB of paths. New are `project.ErrName`, `server.ErrDisconnected` and those of `twin`. No error was renamed or removed, and none that was there matches another one now.
- **`server`: a Write Var job that is under way when the server is closed** is applied as a whole or not at all: not when `Close` came before its first item. v0.30.0 applied it in both cases. Its client gets no answer, and cannot know the outcome, as before. With `Config.OnWrite` each item is a step of its own, as before, and none is applied after `Close`. `Disconnect` is the same for the connections that it ends.
- **`server`: new values** of an exported type can reach a program that uses the new functions: the outcome `OutcomeItemFault`, and `ErrDisconnected` as the reason of a closed or refused connection. Without them there are none.
- **`server`: the time of an answer** is the same within what can be measured: 40,000 reads, 20,000 reads of 18 items, 40,000 writes and 300 connections over the loopback interface, three times with each version.
- The digests of data blocks and the markers of generated code are the same as with v0.30.0.

### Not in this release

Module [plus](plus/README.md) (S7commPlus) has versions and notes of its own ([plus/RELEASE.md](plus/RELEASE.md)), and was not released. What it can do is no part of this version.

### Tests

- The bytes of 25 data blocks of s7-ground-truth from the sources alone, read by generated code and by the clients of Snap7 and python-snap7. No controller took part.
- Generated writes from end to end, with every bit of the data block compared; a second project with values to write, for the S7-300.
- The table of CPU families is compared with all recordings of the repository.
- A scenario has the same digest of all values and events in 100 runs, on arm64, amd64 and 386, and on a quarter of a processor.
- Everything that can happen at one moment in simulated time, in 100 runs with one digest. The tests of `twin` run in CI on arm64 too.
- Eight faults that come with a write, with the clients of Snap7 and python-snap7 ([INTEROPERABILITY.md](INTEROPERABILITY.md#a-simulated-controller)). For the two that end the connection without a part of an answer, Snap7's client reports a timeout or a reset, by a race in that client; the test accepts both there and nowhere else.
- What is allocated for projects that are small as text and large as data has a bound in tests.
- The end of a connection at every place in a Write Var job of 20 items: memory has all of it or nothing.

---

## v0.30.0

**Date:** 2026-12-31
**Previous release:** v0.29.0

Minor release: every data type of STEP 7 V20 has a place in the project model, or a reason why it has none ([docs/DATA-TYPES.md](docs/DATA-TYPES.md)), and what an XML export can say comes from Siemens' own schemas. The API has additions only. What changes is package `project`, which is experimental: see Changed before you generate code again. The client, the server and `typed` behave as before.

**Writes from generated code stay experimental: they were tried with simulators and with no controller, and they are not for production.** What is new here is read, and is not written by generated code.

### Added

- **System data types have their documented length.** A data block with an `IEC_TIMER`, an `IEC_COUNTER` or one of 19 others now gets a layout, and the members around it can be read. What is inside such a type is not documented and is not decoded: `Project.Issues` names it, and generated code lists it as left out. No measured data block with standard access has such a type; a manifest with the offsets that TIA Portal shows confirms the places. No value of a data block with one is written by generated code.
- **`EVENT_ANY`, `EVENT_ATT`, `EVENT_HWINT`, `C_ALARM_S`, `C_ALARM_SD`** and two OPC UA types are read as the number that they are. The lengths of `EVENT_ANY` and the OPC UA types are measured (s7-ground-truth), the others follow from Siemens' pages.
- **Named value types** of the S7-1500 (`.nvt`): `Project.NamedTypes`, `Project.NamedType`, `Type.Of`. A member of one is read as the type that it is made of, and is not written by generated code. A named value can be the limit of an array. Read after the documented syntax; types in a `NAMESPACE` are left out as before.
- `Type.Size`: how many bytes one value of a type takes.

### Changed

- **Package `project` (experimental): a data block with one of these types goes from `declared` to `computed`.** Code that is generated again has its members. The digests of all other data blocks are the same.
- **A type of the project with the name of one of the controller,** such as a user type `HW_IO` or `NREF`, that a source uses without quotation marks, is no longer taken for one of the two. It is among the issues, and the data block gets no offsets. TIA Portal writes the quotation marks.
- **An array limit that is a number is that number,** also when a constant has it for a name. Before, `Array[0..N]` took the value of a constant with the name `0`, and the places after it were wrong.
- A tag of a timer or counter has the type `Timer` or `Counter`, however the source writes it. Generated code left one out that was written `TIMER`.
- **A manifest with a family** now refuses system types that the family does not have, for example `IEC_LTIMER` on an S7-1200.
- **What an XML export can say about its members comes from Siemens' own schemas** (TIA Portal V20, interface format v5), as generated tables in place of lists kept by hand. An issue is new for: a value that the schema does not permit, a second start value of one member, an element of an array whose path is missing or has a second part (that ended the reading before), an attribute that has to be there and is not, and attributes for a whole section. No longer an issue: the numbers of comments (`UId`), and how a comment is written. `0` and `1` are read as `false` and `true`.

### Tests

- 533 values of 25 data blocks of s7-ground-truth, read with generated code from Snap7's server, python-snap7's and our own: `EVENT_ANY` and the two OPC UA types are new among them. No controller took part.
- The start values of that set as bytes: 1,050 agree, and five are refused, all of them `StrEscapes`, the one value that differed on the controllers of its author. The decoder is internal and waits for the simulated controller ([ADR 0005](docs/adr/0005-digital-twin.md)), which is not in this release.
- A document for everything that the generated grammar of XML exports permits: the reader uses it, reports it or refuses it. `xmllint` says the same of each with Siemens' schemas, in eight profiles. The recorded exports of real projects are read as before.

---

## v0.29.0

**Date:** 2026-12-31
**Previous release:** v0.28.0

Minor release: Go code from a Siemens project, to read with and, for single values, to write with (milestones M2.5a and M2.5b of [docs/ROADMAP.md](docs/ROADMAP.md)). Every function of v0.28.0 behaves as before, with two exceptions: package `project` reports more, under Changed, and `Serve` of the test server recovers a panic of its listener's `Close`, under Fixed.

**Writes from generated code are experimental. They were tried with simulators and with no controller, and they are not for production.** They are no safety function and replace no interlock.

### Added

- **Package `gen`** (experimental) writes Go code from a `project.Project`, offline: a structure for each data block and PLC data type, and a typed name for each data block with a layout and a number, each of its members, and each PLC tag with an address. The same sources give the same code. It keeps the names and types of the PLC, the SHA-256 of each source, the digest of each mapping and how the offsets are known.
- **What cannot be read is listed with the reason,** in `Code.Omitted` and at the end of the file: data blocks with optimized access or know-how protection, types and limits that are not known, blocks without a number, tags without a usable address.
- **Package `typed`** (experimental) is what generated code reads with. `ReadOnly.Read` returns a Go type; bytes that are no value of their type are errors with their names, beside all other values. `Block.Check` compares the length of a data block with that of the project, and tells a match, a mismatch (`ErrBlock`) and what is not known (`ErrUnverified`) apart.
- **Writes from generated code** (experimental, tried with simulators only, not for production). `gen.Options.Writable` lists single values by name; nothing can be written by itself, and a value that the project restricts, at whatever level, is an error (`gen.ErrNotWritable`). The data block has to end with a marker of its layout and of the restrictions that the project has for writes to it, whose values `gen.Marker` computes and a person enters in TIA Portal. `typed.Writable.Write` asks a function of the program for permission, compares the length and that marker before each write, sends one request, and returns one of four outcomes. What is not known refuses: a controller that does not tell the length, and a data block from a source file (`.db`), which does not say whether it is part of a safety program; an export in XML does. After an unknown outcome that `Writer` refuses the value until `Writer.Resolve`; another one does not know of it. `typed.Block.CheckMarker` only reads. The rules, and what they cannot prevent, are in [ADR 0004](docs/adr/0004-writes-from-generated-code.md).

### Changed

- **Package `project`: an XML export drops nothing of a data block or type without a word.** What the reader does not know is now in `Project.Issues`: elements, attributes, attributes without a value or there twice, and restrictions in a place that the model does not have, such as those of one array element or of one use of a type. So an export can have more issues than before; the rest of the model is the same. A comment of a block or member with loose text between its elements is now an error. Of 919 public exports one has a new issue.

### Fixed

- **`server`: a panic in the `Close` of an application's listener could reach the caller of `Serve`.** `Server.Close` recovers it since v0.25.0, but `Serve` closes the listener too, and when it came first the panic was not recovered. Now it is in both places. Only a program that gives `Serve` a listener of its own whose `Close` panics can notice.

### Tests

- 511 values of 24 data blocks of s7-ground-truth, read with generated code from Snap7's server, python-snap7's and our own, equal to the values of that set. No controller took part.
- Writes with generated code to the same three servers, with every bit of the data block compared after each. No refused write sends a Write Var job. Two revisions of a project with data blocks of one length.
- Revisions of a project that change a restriction and no offset: a program from before is refused.
- Kept code of four projects; code of five exports of real projects compiles; `FuzzGenerate`, `FuzzWritable`.

---

## v0.28.0

**Date:** 2026-12-30
**Previous release:** v0.27.0

Minor release: values of 28 S7 data types, with errors, typed items in batches, a session that reconnects, polling, a controller profile, engineering services in the test server, and a reader for TIA Portal exports (milestones M1.1 to M1.5 and M2.1 to M2.3 of [docs/ROADMAP.md](docs/ROADMAP.md)). Every function of v0.27.0 behaves as before and sends what it sent, with one exception in the test server, under Fixed.

### Added

- **`Client.ReadItems` and `Client.WriteItems`** read and write typed items (`model.Item`: BIT, BYTE, CHAR, WORD, INT, DWORD, DINT, REAL, TIMER, COUNTER, and arrays of them) in as few requests as fit the PDU. A large item is cut between elements only.
- **An outcome for each write.** `WriteResult` says written, refused, unknown or not-sent, with the bytes that the PLC confirmed. After an unknown outcome nothing more is sent, and nothing is written twice. New sentinel: `ErrNotSent`.
- **`Session`** connects a client again when there is something to do, with waits that grow. `Do` runs an operation once and never repeats it; an operation that did not run matches `ErrNotSent`, a write that may have been applied `ErrOutcomeUnknown`.
- **`Session.Poll`** reads typed items at an interval and reports only what changed, a lost and a returned connection included.
- **`Client.ReadProfile`** reads identity, state, protection level, blocks and diagnostic buffer in one read-only call, with an error for each part that the PLC refuses.
- **Package `project`** (experimental: its API may change in a minor release) reads data blocks and user-defined types from TIA Portal source files (`.db`, `.udt`) and from the XML of TIA Portal Openness, offline: names, types, start values, comments and attributes with their lines, and a list of what was not understood. `Project.Layout` computes the offsets of a block with standard access and says how they are known: `declared`, `computed`, or `verified` against a manifest that gives them as TIA Portal shows them. The XML also has the numbers of the blocks, the PLC tags with their addresses (`Project.Tag`, state `given`) and the user constants, which are put in as array limits and string lengths. `Project.Canonical` writes a project for comparing.
- **Package `server`: read-only engineering services.** `SetIdentity`, `SetCPUState`, `SetSZL` and `SetBlocks` give the server values, and it then answers SZL reads and block counts, lists and info. Without a call it answers `0x8104` as before. A list or block it does not hold is refused as recorded CPUs refuse it, and reported as `OutcomeNoData`.
- **Package `wire`:** `ParseUserdataRequest`, `ParseSZLRequest`, `ParseBlockListRequest`, `ParseBlockInfoRequest`, `EncodeUserdataResponse` and `EncodeBlockInfoRecord`; `BlockInfoData` has the times of the last change of code and interface, and `UserdataParam` the data unit reference.
- **Package `wire`:** `S7AnyItem`, `EncodeS7AnyItem`, `EncodeReadVarTypedRequest`, `EncodeWriteVarTypedRequest`, `TransportElementSize`.
- **Package `model/codec`: 20 data types more.** SINT, USINT, UINT, UDINT, LINT, ULINT, LWORD, LREAL, CHAR, WCHAR, WSTRING, S5TIME, TIME, LTIME, DATE, TIME_OF_DAY, LTIME_OF_DAY, DATE_AND_TIME, DTL and DATE_AND_LTIME, each with a `Parse` and an `Encode` function. The table is in [API.md](API.md#value-encodersdecoders).
- **`Parse` functions for the eight old types too.** They take exactly the bytes of one value and return an error that matches `codec.ErrLength` or `codec.ErrOutOfRange`, where the `Decode` functions return the zero value or cut a string.
- **`EncodeStringN`** writes a STRING with its declared length and refuses a text that is too long, where `EncodeString` cuts it.

### Fixed

- **Package `server`: a DINT read by Snap7's client.** The answer had data transport size `0x06` with its length in bytes, as Wireshark reads it. Snap7's client takes that length for bits, so it got no data, reported success and left zeros. The answer now has `0x05` with the length in bits, as Snap7's own server sends it, and every client tested reads it. This rests on the reference, not on a Siemens CPU: no recording has a DINT item, so what a CPU sends is not known. The answers to all other types are unchanged.

### Tests

- Package `server` with clients that are not ours: Snap7's and python-snap7's own, from the interop harness, run all 22 fixtures and read identity, CPU state, protection, block counts, lists and info and SZL lists of several packets, compared with the values given to the server.
- The form of a read answer for every data type, read by Snap7's rule and by Wireshark's (`TestReadAnswerForms`).
- The interop harness is s7comm-interop v0.10.0, formerly snap7-interop: official Snap7 1.4.3 and python-snap7 3.9.0, both unmodified, on linux/amd64 and linux/arm64 in CI.
- The interop suite also runs against python-snap7's own handlers (`python-stock`), next to the harness's adapter, which aligns its answers with Snap7.
- The session and polling on virtual time, with a network that breaks: a write is applied once, attempts keep to the waits, and nothing runs twice. The profile with the connection breaking at each of its requests, and from recordings of a CPU 315-2 PN/DP.
- Package `project`: every variable of 50 data blocks of s7-ground-truth, 19 exports of real projects; the 624 offsets of 29 blocks that the author of that set read from controllers; `FuzzRead`, `FuzzLayout`.
- Every recorded SZL and block answer (530), given by the server byte for byte from the same values. `FuzzEngineering`, `FuzzParseUserdataRequest`.
- Every S7ANY Read Var and Write Var job in the recordings, built again byte for byte from its decoded fields. The plans of 400 random batches at six PDU sizes. `FuzzEncodeTypedItem`.
- The interop suite sends the word lengths and the bits of the fixtures as typed items, and `TestSnapInteropTypedItems` adds DINT writes, a REAL array over two requests and random items. Two defects of Snap7's server that this found are in [INTEROPERABILITY.md](INTEROPERABILITY.md#differences-that-the-fixtures-normalise).
- 186 values of 28 types from [s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth), in both directions. Its author reports that S7-300, S7-1200 and S7-1500 controllers returned them; this project has not repeated that. 16 values in fixtures that the interop harness compiled. Every S5TIME bit pattern. `FuzzParse` over all types.

### Documentation

- [docs/ROADMAP.md](docs/ROADMAP.md), [docs/GAP-ANALYSIS.md](docs/GAP-ANALYSIS.md) and ADRs 0001 to 0003. FEATURE-STATUS.md names the current versions.

---

## v0.27.0

**Date:** 2026-12-14
**Previous release:** v0.26.1

Minor release for otfabric/engineering policy 1.11 (review rule OBS-R03, security-event capacity). No exported identifier is added, removed or changed, and what goes on the wire is unchanged.

### Breaking

- **Package `server`: refusals at the bound of the handshakes are reported by two goroutines.** One goroutine of the server reported the connections closed on accept at the bound of the handshakes. It wrote the `Logger`'s Warn line and then called `OnConnection`. A `Logger` that blocked therefore held back every later `ConnRefused` fact: they were still counted by `HandshakeRefusals`, but never reported. Now the facts and the lines each have their own goroutine, and each coalesces what was counted while it was in the application's code. A `Logger` that blocks no longer holds back `OnConnection`, and an `OnConnection` that blocks no longer holds back the lines.
  - What an application sees: the Warn line and the event of the same refusals may now arrive in either order, and their `count` and `Count` may group refusals differently. Both still add up to `HandshakeRefusals`.
  - `AbandonedCallbacks` counts each of the two goroutines while it is in the application's code after `Close`, so it can be one higher than before.
  - Migration: nothing to change, unless an application paired each Warn line with an event, or relied on the Warn line coming first. Such an application should pair them by count instead, or use the event alone.

### Policy

- Policy pin 1.11 (`.otfabric/policy.yaml`, AGENTS.md, the `policy-version` of docs.yml v1.11.2). The static rules pass at 1.11.
- OBS-R03, a review rule: the server's three delivery mechanisms off a connection's goroutine are the refusal facts, the refusal lines and the lines about listeners. Each runs on its own goroutine. OBSERVABILITY.md, "Security-event capacity", says what each carries, how it is bounded and how its losses are counted. Every other fact is delivered synchronously on its own connection's goroutine. The client reports no facts. Policy 1.10 (API-R01, behaviour changes of a v1 minor release) does not apply to a v0 module.

### Tests

- `TestARefusalReporterHeldLeavesTheOtherReporting` (`server/refusals_test.go`, synctest). With the `Logger` held on the refusal line, 51 refusals reach `OnConnection` in 51 events, and the reverse. Once released, the held consumer gets them all in one report, and `Close` ends both goroutines. The test fails with a single reporter. `TestCloseDoesNotWaitForARefusalLineHeldInTheLogger`: the lines' reporter held in the `Logger` after `Close` is counted by `AbandonedCallbacks` until it returns. `reporterEnded` checks both goroutines.

### Documentation

- OBSERVABILITY.md (Delivery, Security-event capacity), ARCHITECTURE.md (the callback table), API.md, TESTING.md (row L12). The comments of `Config.OnConnection` and `AbandonedCallbacks` (docs/api regenerated).

---

## v0.26.1

**Date:** 2026-12-05
**Previous release:** v0.26.0

Patch release. go-cotp v1.4.4. No exported identifier is added, removed or changed, and what goes on the wire is unchanged.

### Dependencies

- `go-cotp` v1.4.2 → v1.4.4 (go-cotp RELEASE.md, v1.4.3 and v1.4.4). `go-tpkt` stays at v1.2.2.
  - v1.4.4: a failed `Connect` or `Accept` closes the stream before it clears the handshake's deadline, so a `Close` that flushes to the peer and honours deadlines returns by that deadline, or at once after a cancellation.
    - The server hands `cotp.Accept` the connection inside its handshake context, which `HandshakeTimeout` bounds and `Close` ends. Since v0.26.0 the server's own watch already closed such a connection at that deadline, after setting a past deadline on it. Now go-cotp's `Close` is bounded by the same deadline, so the bound and the counts are unchanged.
    - The client's `Connect` uses a TCP connection, whose `Close` does not wait for the peer, or a custom `Dialer`'s connection, whose `Close` the client bounds itself.
    - This module therefore has no test of its own for the change; go-cotp's `TestHandshake_FailedHandshakeClosesUnderItsDeadline` covers it.
  - v1.4.3: `Accept` does not apply an `OnConnect` decision returned after its context ended, and a stream method that panics leaves no lock or reference held. The server's `Admit` runs inside `OnConnect`. The server already refuses what `Admit` returns after the handshake's deadline or `Close` (`TestAdmitAllowingAfterCloseRefuses`, `TestAHandshakeCompletedAfterItsDeadlineIsDiscarded`), and that does not change.

---

## v0.26.0

**Date:** 2026-12-05
**Previous release:** v0.25.0

Minor release. What the application's transport does no longer holds the client's turn or the server's accept loop.

Package `client`:
- the methods of a connection a custom `Dialer` returned run on goroutines of the client, within a bound the client owns, never on the goroutine of a call that holds the turn;
- the `Close` of the connection a `Connect` replaced is bounded, counted and run one at a time like every other `Close` of a `Dialer`'s connection;
- a write given up after its request was sent matches the new `ErrOutcomeUnknown`.

Package `server`:
- the places of the connections in their handshake, and the closing of refused connections, have bounds the server owns, whatever the application's connection does in `RemoteAddr` or `Close`;
- `Close` called from the `Close` of a listener or connection waits for that `Close` too, at most `CloseTimeout`, and returns with it counted; once `Close` has returned, nothing is reported (`OnRequest`, `OnConnection`, the `Logger`); what is not delivered is counted (`ObservationsAfterClose`).

One error and three methods are added to the exported API (gorelease: compatible). Behaviour changes are listed under "Breaking"; no option restores the previous behaviour.

### Breaking

- **The `Read` and `Write` of a connection a custom `Dialer` returned are bounded by the client.** Before, go-cotp called them, and the methods of the errors they returned, on the goroutine of the call, which held the client's turn: a `Read` that ignored its deadline and `Close`, or an error whose methods blocked, held every later call, also after `Close`.
  - Now each method of the connection runs on a goroutine of the connection's own. A call waits for `Read` or `Write` until the deadline set on the connection (go-cotp sets it from the call's context and `WithRequestTimeout`), or, when none is set, the bound of `WithTimeout` (5 s when it is 0), plus 100 ms. Then it returns an error that matches `os.ErrDeadlineExceeded`, the session ends, and the connection is counted by `AbandonedConns` until its methods return. While two connections are counted, `Connect` returns an error that matches `ErrCloseInProgress` at once and dials nothing.
  - Who notices: an application with a custom `Dialer` that runs a call with neither a deadline on its context nor `WithRequestTimeout` (for example a long upload): such a call now ends after the bound of `WithTimeout` plus 100 ms instead of waiting without bound.
  - Migration: set `WithRequestTimeout`, or a deadline on the call's context, longer than the longest call; or raise `WithTimeout`. Without a custom `Dialer` nothing changes.
- **The errors of a connection a custom `Dialer` returned are classified by the client.** The call's error keeps its text and matches, through `errors.Is`, the sentinels it matched (`io.EOF`, `io.ErrUnexpectedEOF`, `io.ErrClosedPipe`, `net.ErrClosed`, `os.ErrDeadlineExceeded`, `context.Canceled`, `context.DeadlineExceeded`, and `ETIMEDOUT`, `ECONNRESET`, `ECONNABORTED`, `EPIPE`), and its `Timeout` and `Temporary` as a `net.Error`. Once the call has returned, `errors.Is` and `errors.As` also reach the connection's own error, one wrapper further down.
  - Who notices: an application that matches an error of its transport other than those sentinels while the call still runs (from its own connection's methods), or that unwraps the error by a fixed depth.
  - Migration: use `errors.Is` or `errors.As` on the error the call returned.
- **The `Close` of the connection a `Connect` replaced waits for, and is counted like, every other `Close` of a `Dialer`'s connection.** Before, it ran on the attempt's goroutine, neither bounded nor counted, and beside another such `Close`. Now it runs one at a time with the others, is waited for at most the bound of `WithTimeout`, is counted by `AbandonedCloses`, and keeps the client from installing a new session until it returns.
  - Who notices: an application whose `Dialer`'s connections have a `Close` that blocks and that replaces live sessions with `Connect`: a later `Connect` may return `ErrCloseInProgress`.
  - Migration: retry `Connect` on `ErrCloseInProgress`.
- **A write given up after its request was sent matches `ErrOutcomeUnknown`**, besides the context or transport error that ended it, and its text ends with `: outcome unknown: the write request was sent, its answer was not read`. This applies to `WriteArea`, `WriteDB`, `WriteDBBit`, `WriteBit`, `WriteMulti` (each item of the request in flight) and the other calls that send Write Var.
  - Who notices: log processing or tests that match the full text of such an error.
  - Migration: match with `errors.Is`.
- **`server`: at the bound of the refused connections being closed, `Serve` refuses at once.** Since v0.24.1, while the places for handshakes and as many refused connections being closed were all taken, `Serve` waited for one of them. Now it accepts the next connection and queues it; it is closed once a refusal being closed has returned, or by `Close`, and counted then (`HandshakeRefusals`, `ConnRefused`). At most as many are queued as there are places; with the queue full, `Serve` stops calling `Accept` until a refusal being closed has returned, and counts each such pause (`AcceptPauses`): new connections wait in the listener's backlog.
  - Who notices: a test that reads `HandshakeRefusals` right after a refusal while the `Close` of refused connections is held.
  - Migration: wait for the count.
- **`server`: a connection past its source's share is closed among the refusals being closed.** Before, each was closed at once on a goroutine of its own. Now it keeps its place until one of the refusals being closed (as many as there are places) has returned, at most until its handshake deadline, and is counted and reported as before.
  - Who notices: a host that opens many more connections from one source than its share while the `Close` of refused connections blocks.
- **`server`: before it closes a refused or expired connection, the server sets a deadline in the past on it.** A `Close` that flushes to the peer and honours deadlines (a `crypto/tls` connection) then returns at once instead of waiting for the peer to read.
  - Who notices: a host whose connection must deliver a final record (a TLS close_notify) to a peer the server refused or whose handshake expired.
- **`server`: a connection at its handshake deadline gives its place back at most one `HandshakeTimeout` later.** Before, while as many goroutines lingered as there are places (an `Admit` past its deadline that had not returned), a further connection at its deadline kept its place until its goroutine returned. Now it gives the place back one `HandshakeTimeout` later, and its goroutine lingers too, keeping its source's share.
  - Who notices: a host whose `Admit` ignores its context: more of its goroutines may linger.
  - Migration: return from `Admit` when its context ends.

- **`server`: once `Close` has returned, nothing is reported.** `OnRequest`, `OnConnection` and the application's `Logger` are not called after a call of `Close` has returned; what they would have been told is counted by `ObservationsAfterClose`. Before, a connection goroutine that `Close` had abandoned in application code (a `CheckRead` or `OnWrite` that had not returned, or the `Close` of its connection) could still report its items (`OutcomeItemLate`, `OutcomeItemDenied`, `OutcomeItemRefused`), its end, and log, after `Close` returned. What reaches the client is unchanged: such items are refused (`0x01`) and nothing is applied.
  - Who notices: a host that expects an `OutcomeItemLate` fact, or a closed event, for a call `Close` abandoned.
  - Migration: read `ObservationsAfterClose` for what was not reported, and `AbandonedCallbacks` for what was still running at `Close`.

### Added

- `client.ErrOutcomeUnknown`: matched by the error of a write given up after its request was sent; the PLC may have applied it.
- `server.Server.ObservationsAfterClose`: the `OnRequest` facts, `OnConnection` events and `Logger` records not delivered because `Close` had returned.
- `server.Server.AcceptPauses`: the times `Serve` stopped accepting because the queue of refused connections was full.
- `client.Client.AbandonedConns`: the connections a `Dialer` returned that the client abandoned while one of their methods was still running.

### Changed

- `client`: an operation called while no session is in place returns `ErrNotConnected` without waiting for the client's turn.
- `server`: the `Logger`'s lines about listeners queued after a `Logger` ended the goroutine that writes them (`runtime.Goexit`) are dropped and counted by `DroppedLogRecords`.

### Fixed

- `client`: a method of a `Dialer`'s connection, or of an error it returned, that blocked held the client's turn: every later call, also after `Close`, waited for it, and `Connect` did not install a new session.
- `client`: the `Close` of the connection a `Connect` replaced was not bounded or counted, and could run beside another `Close` of a `Dialer`'s connection.
- `client`: the value of a panic in a `Dialer`, or in a method of its connection, was formatted with `fmt`, which runs its `String` or `Error` method; one that blocked held `Connect`. It is now rendered without calling its methods.
- `server`: a connection whose handshake expired while its `RemoteAddr` had not returned still counted as waiting for its address, and `Serve` waited for it: the next connection got no answer.
- `server`: connections refused at their source's share were each closed on a goroutine of their own, beyond the bound on the refused connections being closed.
- `server`: connections whose handshake failed, and refused connections, whose `Close` waited for the peer kept their place or their slot among the refusals being closed, and `Serve` waited for them: the next connection got no answer.
- `server`: a line about a listener queued after a `Logger` ended the goroutine that writes them was neither written nor counted.
- `server`: `Close` called from the `Close` of a connection at its handshake deadline returned at the bound, but the connection's goroutine then reported its end and logged after `Close` had returned.

### Correction to v0.24.1

v0.24.1 was released as a patch, but its "Changed" section held behaviour changes: the share of a source taken once the address is read, `Serve` waiting while the places and the refused connections being closed were taken, the bound of `HandshakeTimeout` on the reading of the address, and the goroutines `AbandonedCallbacks` counts. They belonged under "Breaking" in a minor release. This release replaces the waiting of `Serve` with an immediate refusal (see "Breaking").

### Correction to v0.25.0

The notes and doc comments of v0.25.0 said that `AbandonedCloses` is 0 or 1 and that the client never runs two `Close` calls of a `Dialer`'s connections at once. That did not hold in v0.25.0: the `Close` of the connection a `Connect` replaced ran apart, neither bounded nor counted. It holds from v0.26.0.

### Documentation

- API.md, ARCHITECTURE.md (the connection a `Dialer` returned, the accept loop, refused and expired connections, `Close` from a transport's `Close`), ERRORS.md (`ErrOutcomeUnknown`, `ErrCloseInProgress`, `AbandonedConns`, the errors of a `Dialer`'s connection), LIMITATIONS.md, OBSERVABILITY.md; the comments of `Dialer`, `Connect`, `AbandonedCloses`, `ErrCloseInProgress`, `Config.MaxConnections`, `Config.HandshakeTimeout` and `Config.Logger` (docs/api regenerated).
- TESTING.md: rows C1, C4, C5, C6, C10, L6, and a row for the `Close` of a replaced session.

### Tests

Each fails on v0.25.0 unless marked as a guard (it passes on both and checks that nothing is given back, counted or matched twice).
- `server/accept_bounds_test.go` (synctest): `TestAnExpiredConnectionLeavesTheNextOneAnswered`, `TestRefusalsAtTheShareAreClosedWithinTheBudget`, `TestHandshakesThatFailLeaveTheNextConnectionAnswered`.
- `server/accept_budget_test.go` (synctest): `TestAFloodWhoseCloseBlocksIsHeldWithinTheBound` (ten times the places from one source, each connection's `Close` ignoring deadlines and blocking: the server holds at most three times the places, `AcceptPauses` counts the pause, and everything is closed once the `Close` calls return), `TestAnOverdueHandshakeGivesBackItsPlace`, `TestRefusalsAtTheShareWhoseCloseIgnoresDeadlines` (the peer reads, the deadline, `Close`); guards: `TestAHandshakeThatReturnsBeforeItIsOverdue`, `TestAFailingCloseOfARefusalAtTheShare`.
- `server/accept_transport_test.go`: `TestServeRefusesAtOnceWhileRefusalsAreClosed` and `TestCloseClosesTheQueuedRefusals` replace `TestServeWaitsForAPlaceOrARefusal` and `TestCloseWhileServeWaitsForAPlace`.
- `server/security_test.go`, `server/security_internal_test.go`: `TestCheckReadAllowingAfterCloseIsRefused`, `TestOnWriteAllowingAfterCloseIsNotApplied` and `TestHooksAreNotAskedAfterClose` now check that no fact arrives after `Close` and that `ObservationsAfterClose` counts them.
- `server/close_reentry_test.go` (synctest): `TestC4CloseFromATransportCloseIsBoundedAndCounted` (from the listener's `Close`, and from a connection's `Close` at `Close` and at its deadline: within `CloseTimeout`, the self-call counted, nothing reported after `Close`; the deadline case fails on v0.25.0, the other two are guards).
- `server/close_bounds_test.go`: `TestC10ALoggerThatEndsTheNotices` also checks the line dropped after the goroutine ended.
- `client/dialer_conn_bounds_test.go` (synctest): `TestC1DialerConnectionMethodsDoNotHoldTheTurn` (a held `Read`, held error methods), `TestC11ReplacedConnectionCloseIsCounted`.
- `client/dialer_conn_test.go` (synctest): `TestC6AbandonedConnectionsAreCountedAndBounded`, `TestC10APanicValueOfTheDialerIsNotFormatted`; guard: `TestC1TheConnectionsErrorReachesTheCaller`; for the new code: `TestTransportErrorClassification`, `TestC1TheConnectionsOtherMethodsAreBounded`, `TestAnAbandonedCloseThatAlreadyReturnedIsNotCounted`.
- `client/outcome_unknown_test.go` (synctest): `TestAWriteGivenUpAfterItWasSentHasAnUnknownOutcome` (`WriteDB`, `WriteArea`, `WriteDBBit`, `WriteMulti`; timeout, peer left, not sent, answered); guard: `TestAReadGivenUpDoesNotHaveAnUnknownOutcome`.
- `client/request_timeout_test.go`: `TestRequestTimeoutAndTheCallsDeadline` "default, no deadline" now expects the call to end after the bound of `WithTimeout` plus 100 ms with a custom `Dialer`.

### Consumers

Every otfabric module that requires go-s7comm (go.mod files of the organisation), both on v0.25.0:
- s7commctl v0.13.4: uses the client only. It sets a `Dialer` only with `--source-addr` or `--proxy` (`internal/app/netdial`: TCP, optionally through SOCKS5), whose connections honour deadlines, and passes `--timeout` (5 s by default) as `WithRequestTimeout` unless `--request-timeout` is given. With `--request-timeout 0` and a `Dialer`, a request now ends after `--timeout` plus 100 ms. Its exit codes are classified with `errors.Is` and `errors.As` after the call returned (`cmd/s7commctl/exit.go`) and do not change; a write given up after it was sent keeps its exit code, and its message gains the `ErrOutcomeUnknown` text. No code change required; it moves to v0.26.0 in its own change.
- snap7-interop v0.7.3, `own/go-s7comm`: runs the server with `Serve` on a TCP listener, with no `Admit` and no `Config.Logger`; refused and expired TCP connections close at once. No code change needed when it moves.

---

## v0.25.0

**Date:** 2026-12-05
**Previous release:** v0.24.1

Minor release. What `Close` waits for is bounded and counted.

Package `server`:
- `Close` closes the listeners and connections concurrently and waits at most `Config.CloseTimeout` (5 s by default);
- a panic value of application code is rendered without calling its methods, and the error `Admit` returns is inspected as application code;
- the `Logger`'s line about a listener is written by a goroutine of the server, through a bounded queue that counts what it drops.

Package `client`:
- the `Close` of a connection the `Dialer` returned that outlasts the bound of `WithTimeout` is counted, and no new session is installed until it returns.

One field, one constant, two methods and one error are added to the exported API (gorelease: compatible). Behaviour changes are listed under "Breaking".

### Breaking

- **`Server.Close` is bounded by `Config.CloseTimeout` (default 5 s).** Before, `Close` closed the listeners and connections one after another and waited, without a bound, for each `Close` and for every connection goroutine to leave library code.
  - Now it closes them concurrently, each on a goroutine of its own, and returns once they have returned and no connection goroutine runs library code, or when `CloseTimeout` has passed. A `Close` that has not returned by then, and a connection goroutine still reading a connection whose `Close` has not returned, keep running and are counted by `AbandonedCallbacks`.
  - The connection goroutine's own `Close` of its connection runs as application code: `Close` does not wait for it, and counts it.
  - Who notices: a host that supplies its own listener or connections (`Serve`) whose `Close` can take long, for example `crypto/tls`, whose `Close` sends close_notify and can take up to 5 s when the peer does not read; and a host that relied on `Close` returning only once every such `Close` had returned.
  - Migration: poll `AbandonedCallbacks` until it is 0 when you must know that no code of the server runs any more, or raise `CloseTimeout`.
- **The `Logger`'s line "s7 server listening" is written by a goroutine of the server.** Before, `Serve` wrote it on its own goroutine before the first `Accept`. Now it may follow the lines of the first connections. At most 16 such lines wait for the `Logger`; past that, and at `Close`, a line is dropped and counted (`DroppedLogRecords`).
  - Who notices: a test or a supervisor that reads that line as the signal that the server accepts.
  - Migration: wait for `Serve` or `ListenAndServe` to be running (for example, dial the address) instead of the log line.
- **A panic value of an application type is rendered by its type.** The Error line of a hook or observer that panicked (`panic` attribute) and the error of a refusal after `Admit` panicked (`ErrDecisionFailed`) now name a value of an application type as `panic value of type T`. A string, a bool, a number, or an error of the Go runtime, `errors.New` or `fmt.Errorf` is still rendered as its text. Before, the value was formatted with `fmt`, which runs its `String`, `Error` or `Format` method.
  - Who notices: log processing that matches the text of an application's panic values.
  - Migration: panic with a string, or with an `errors.New` or `fmt.Errorf` error, to keep the text.
- **With a custom `Dialer`, `Connect` returns `ErrCloseInProgress` while the `Close` of an earlier connection has not returned.** `Close`, and the end of a session after a failed call, wait at most the bound of `WithTimeout` for that `Close`, as before. Now such a `Close` that has not returned is counted (`AbandonedCloses`) and keeps the client from installing a new session: `Connect` waits for it at most the bound of `WithTimeout`, or until its context ends or `Close` is called, and then returns `ErrCloseInProgress`. Before, each such `Close` left a goroutine that nothing counted, and repeated `Close` and `Connect` cycles accumulated them.
  - Who notices: an application whose `Dialer` returns connections whose `Close` can block beyond the bound of `WithTimeout`.
  - Migration: retry `Connect` on `ErrCloseInProgress`; read `AbandonedCloses` for the count.

### Added

- `server.Config.CloseTimeout` and `server.DefaultCloseTimeout`: the bound of `Close`.
- `server.Server.DroppedLogRecords`: the lines about listeners the `Logger` did not get.
- `client.Client.AbandonedCloses`: the `Close` calls of a `Dialer`'s connection that the client stopped waiting for and that have not returned (0 or 1; see "Correction to v0.25.0" under v0.26.0).
- `client.ErrCloseInProgress`: `Connect` gave up waiting for such a `Close`, or found it running when it would install its session; nothing was installed.

### Fixed

- `server`: `Close` waited without bound when the value of a panic in `Admit`, a hook or an observer had a `String` or `Error` method that blocked, or when the error `Admit` returned had an `Is` or `Unwrap` method that blocked. Those methods ran on the connection goroutine while it counted as running library code. The panic value is now rendered without calling its methods, and the error is inspected while the goroutine counts as running application code.
- `server`: one listener or connection whose `Close` blocked held `Close`, and the `Close` of every other listener and connection, without bound.
- `server`: a `Logger` whose handler blocked on the line about a listener delayed every client of that listener.
- `client`: the `Close` of a `Dialer`'s connection that outlasted the bound of `WithTimeout` left a goroutine that nothing counted or bounded.

### Documentation

- ARCHITECTURE.md: the rows of `Admit`, the line about a listener, the application's listener and connections, and the `Dialer`'s connection in "Application code"; the goroutines of a `Client` and a `Server`.
- API.md, ERRORS.md (`ErrCloseInProgress`, `ErrDecisionFailed`), LIMITATIONS.md, OBSERVABILITY.md (the listening line, the rendering of panic values), SECURITY.md (the request in flight at `Close`); the comments of `Server.Close`, `AbandonedCallbacks`, `Config.Logger`, `Client.Close` and `Dialer` (docs/api regenerated).
- TESTING.md: rows C1, C5, C6, C10 and C11.

### Tests

Each fails on v0.24.1.
- `server/close_bounds_test.go` (synctest):
  - C10, C11: `TestC11CloseDoesNotWaitForABlockingPanicValue`. `Admit`, `OnConnection`, `OnRequest`, `CheckRead`, `CheckReadContext` and `OnWrite` each panic with a value whose methods block. None of its methods is called, and `Close` returns at once.
  - C1, C11: `TestC11CloseDoesNotWaitForABlockingAdmitError`. The `Is` method of the error `Admit` returned is held. Another client is served, `Close` returns at once, and `AbandonedCallbacks` is 1 until it returns.
  - C1, C11: `TestC1ABlockedListeningLineLeavesClientsServed`. With the line about the listener held in the `Logger`, a client is accepted and served.
  - C10: `TestC10ALoggerThatEndsTheNotices`, `TestAListenerCloseThatPanics`.
  - C11: `TestC11CloseDoesNotWaitForAHeldTransportClose`. With every connection's `Close` held, `Close` returns after exactly `CloseTimeout`, and only goroutines inside the application's transport are left, each counted.
- `client/close_count_test.go` (synctest), C6: `TestC6RepeatedCloseTimeoutsDoNotAccumulate`, `TestAReplacementIsNotInstalledWhileACloseRuns`. Close and Connect cycles with held connection `Close` calls leave one such goroutine, not one per cycle.
- New, for the new API: `TestC5ListeningLinesAreBoundedAndCounted`, `TestNoticesStopBetweenLines`, `TestCloseTimeoutIsExact`, `TestNegativeCloseTimeout`, `TestAConnectWaitsForACloseInProgress`; `internal/panicval`: `TestString`.
- `TestAHeldListenerCloseHoldsOnlyClose` now also checks that `Close` returns after `CloseTimeout` while the listener's `Close` is held, and counts it.

### Consumers

Every otfabric module that requires go-s7comm (go.mod files of the organisation):
- s7commctl (v0.24.0): uses the client with its own `Dialer` (`netdial`: TCP, optionally through SOCKS5), whose connections close promptly; it does not use the server. No code change; it moves to v0.25.0 in its own change.
- snap7-interop `own/go-s7comm` (v0.19.0): runs the server with `ListenAndServe`, no `Logger` and no application listener; `Close` closes TCP connections, which return promptly. No code change needed when it moves.

---

## v0.24.1

**Date:** 2026-12-05
**Previous release:** v0.24.0

Patch release: `Serve` calls no method of a connection its listener accepted. No exported identifier is added, removed or changed (gorelease against v0.24.0: compatible).

### Fixed

- **A connection whose address the listener reads from the peer holds only itself.** `Serve` called the accepted connection's `RemoteAddr` before it accepted the next connection, and its `Close` when it refused the connection at the bound of the handshakes. A listener may read the address from the peer in `RemoteAddr` (a PROXY-protocol header), and a connection may flush to the peer on `Close`: a client that sent or read nothing then held `Serve`, and no other client was accepted until that call returned. Now the connection's goroutine reads its address, within `HandshakeTimeout`, and a refused connection is closed on a goroutine of its own.
- **A `RemoteAddr` or `Close` of a connection that panics or calls `runtime.Goexit` ends only that connection, and `Serve` goes on accepting.** A `RemoteAddr` (or the `String` of its address) that panics refuses the connection (`ConnRefused`, an error naming the address) and one that calls `runtime.Goexit` refuses it with `ErrCallbackExited`. A `Close` that panics or calls `runtime.Goexit` is contained wherever the server calls it on its own goroutines: the connection's goroutine (also when go-cotp closes the connection), the handshake deadline, and the goroutine that closes a refused connection, whose refusal is still counted. Before, a panic in either ended the process, and a `runtime.Goexit` at the bound of the handshakes ended `Serve`'s goroutine.

### Changed

- **The share of a source is taken once the connection's address is read.** A connection past the share of its source (`MaxHandshakesPerSource`) is closed by its own goroutine after it read its address, and counted and reported as before (`ErrConnectionLimit`, `HandshakeRefusals`). A connection past the bound of all handshakes is still refused without reading its address; its refusal is counted once its `Close` returned.
- **At most as many refused connections are closed at once as there are places for handshakes.** While those and the places are all taken, or a place is held by a connection whose address has not been read yet (it may be past its source's share), `Serve` waits until one is given back or the address read, or `Close`, instead of refusing; the places are given back, and the addresses read, within the handshake deadline.
- **`HandshakeTimeout` bounds the reading of the address.** At the deadline a connection whose `RemoteAddr` has not returned is closed and its place given back.
- `AbandonedCallbacks` also counts the goroutines that close a refused connection, while that `Close` runs.

Who notices: a host whose listener's `RemoteAddr` or `Close` blocks, which now holds only that connection; a test that reads `HandshakeRefusals` at once after a refusal at the bound of all handshakes waits for that connection's `Close`. s7commctl does not use package `server`; the go-s7comm adapter of snap7-interop uses `ListenAndServe` (TCP connections).

### Documentation

- The comments of `Config.MaxConnections`, `Config.HandshakeTimeout` and `AbandonedCallbacks` (docs/api regenerated); ARCHITECTURE.md (the accept loop and the connections' methods).

### Tests

- `server/accept_transport_test.go` (`testing/synctest`, in-memory connections), each failing on v0.24.0:
  - C1: `TestAConnectionWaitingForItsAddressHoldsOnlyItself`: a listener whose `RemoteAddr` reads a header from a peer that sends nothing; another client is served at once, and the silent one is closed at the handshake deadline. `TestConnectionsWaitingForTheirAddressDoNotAddUp`: behind six such clients, a client is served at once (v0.24.0: after 60 s).
  - C1, C11: `TestARefusedConnectionIsClosedApart`: a refused connection whose `Close` blocks on its peer; a client is served once the places are free, `AbandonedCallbacks` counts that `Close` after `Close` and the refusal is counted once it returned.
  - C5: `TestServeWaitsForAPlaceOrARefusal`, `TestCloseWhileServeWaitsForAPlace`.
  - C10: `TestAFailingRemoteAddr`, `TestAFailingCloseOfARefusedConnection`, `TestAFailingCloseOfAConnection` (panic and `runtime.Goexit` each): the connection ends and is reported or counted, and the next client is served. The `runtime.Goexit` case of `TestAFailingCloseOfAConnection` passes on v0.24.0.

---

## v0.24.0

**Date:** 2026-12-04
**Previous release:** v0.23.0

Minor release. Package `client`: `Connect` dials, completes the COTP handshake and runs S7 Setup Communication without holding the client's call turn. It takes the turn only to install the new session. While a `Connect` runs, operations go on over the previously established session.

Two errors are added to the exported API (gorelease: compatible). Behaviour changes are listed under "Breaking". This release does not claim policy 1.8 compliance; the pin stays at 1.7 until the adoption change.

Findings of the review (`audit/reviews/policy-1.8/go-s7comm.md` in otfabric/engineering):

- **Closed:** S7-4 (c). The call turn was held across the dial, the handshake and the setup of `Connect`, including the application's `Dialer`.
- **Mitigated:** none.
- **Open:** an admitted connection still keeps its place for as long as it is open when `IdleTimeout` is off (its default).

### Breaking

- **A call issued while a `Connect` replaces a working session runs on the previously established session.** Before, such a call waited for the `Connect` to finish and then ran on the new session.
  - Now it runs at once on the old session and reaches the peer of the old connection. `Connect` installs the new session once the operation in flight has ended, and closes the old connection after that.
  - The new connection need not reach the same device as the old one: the host may resolve to another address, a `Dialer` may route it another way, and auto rack/slot may find another rack and slot. `ConnectionInfo` describes the session in place.
  - Who notices: an application that calls `Connect` to replace a live session from one goroutine while other goroutines issue calls, and expects those calls to reach the new connection.
  - Migration: issue the calls that must reach the new connection after `Connect` returns. To switch devices, use a new client, or `Close` the old one first.
- **An operation called while no session is in place returns `ErrNotConnected` at once,** also during a first `Connect`. Before, it waited for the `Connect` in progress.
  - Who notices: an application that starts `Connect` on one goroutine and calls operations on others without waiting for it.
  - Migration: wait for `Connect` to return, or retry on `ErrNotConnected`.
- **The `Dialer` runs on a goroutine of the client, not on the goroutine that called `Connect`.**
  - A `Dialer`, or the connection it returned during the setup, that panics or calls `runtime.Goexit` now fails `Connect` with an error (`application code panicked: …`, `application code ended its goroutine …`). Before, the panic unwound the caller of `Connect`. The session in place is kept.
  - `Connect` returns when its context ends or `Close` is called, also while the `Dialer` has not returned. Before, it returned only once the `Dialer` did. The abandoned attempt installs nothing, closes the connection it gets, and keeps the client's connect slot until its `Dialer` returns. The client never runs two Dialers at once.
  - Who notices: a `Dialer` that relies on running on the caller's goroutine (goroutine-local state, `runtime.LockOSThread`), and code that recovers a panic of its `Dialer` around `Connect`.
  - Migration: keep such state in the closure, and check the error of `Connect` instead of recovering.
- **Connects of one client run one at a time with a bound.** A `Connect` that waits for another now returns `ErrConnectInProgress` after the bound of `WithTimeout` (5 s when it is 0), unless its context ends or `Close` is called first. Before, it waited until its context ended.
  - Who notices: applications that call `Connect` concurrently on one client.
  - Migration: retry on `ErrConnectInProgress`, or serialise the calls of `Connect`.
- **With a custom `Dialer`, `Close` waits at most the bound of `WithTimeout` for the connection's `Close`.** It then returns an error that matches `context.DeadlineExceeded`, and that `Close` goes on on a goroutine of its own. The end of a session after a failed call waits the same.
  - Who notices: a connection whose `Close` blocks, for example a TLS close_notify to a peer that does not read.

### Added

- `client.ErrConnectInProgress`: `Connect` waited for another `Connect` of the client for the bound of `WithTimeout` and gave up. Nothing was dialled, and the session in place is unchanged.
- `client.ErrInDialer`: `Connect` was called from the `Dialer` of the client's own `Connect` in progress, with the Dialer's context or one derived from it. This is best-effort: with another context such a call returns `ErrConnectInProgress` after the bound, never later.

### Fixed

- `client`: a replacing `Connect` no longer stalls the operations of the client. Before, `Connect` held the call turn for its whole dial, COTP handshake and S7 setup, for every candidate of auto rack/slot, including the application's `Dialer`. A slow endpoint of the new connection (the configured PLC, or a proxy a `Dialer` talks to) delayed every operation on the working session. So did a `Dialer` that was slow or ignored its context.
  - With the defaults, the delay lasted up to `WithTimeout` per step and candidate.
  - With `WithTimeout(0)` or a `Dialer` that ignores its context, each operation waited until its own context ended or `Close` was called.

  Now all of that, auto rack/slot included, runs outside the turn. The turn is taken only to install the session, and that wait is bounded by `WithTimeout`.
- `client`: a `Connect` called from the client's own `Dialer` no longer waits until its context ends. It returns `ErrInDialer` at once, or `ErrConnectInProgress` after the bound.
- `client`: the old connection is closed only after the operation in flight has ended, never under it. When that operation does not end within `WithTimeout`, `Connect` fails and the session in place is kept.
- `client`: `Discover` reports a host whose `Dialer` panics or ends its goroutine as not S7, like any failed rack/slot attempt. `Connect` returns that failure as its error, so the scan worker no longer recovers it.

### Documentation

- `client` package documentation, `Connect`, `Dialer`, `WithDialer`: the execution of the `Dialer`, the session used during a reconnect, the bounds and the errors.
- ARCHITECTURE.md: the connect slot, the install and the order of the locks. The rows of the `Dialer`, its connection and the scan helpers in "Application code"; the goroutines a `Client` starts.
- API.md, ERRORS.md (the new sentinels and outcomes), LIMITATIONS.md, README.md, SECURITY.md (`WithTimeout`), docs/FEATURE-STATUS.md (Reconnect).
- TESTING.md: rows L3, L9, L11 and C1 to C3, C5 to C7, C10, C11 of the client.

### Tests

- `client/connect_turn_test.go` (`testing/synctest` under a real-time watchdog, a gated `Dialer` that ignores its context, a pipe peer per dial):
  - C1: `TestC1OperationsUseTheSessionInPlaceDuringAConnect` (held `Dialer`, held setup answer) and `TestAReplacementWaitsForTheOperationInFlight`;
  - C2, C3: `TestC2ConnectFromItsOwnDialer`;
  - C5: `TestC5AnOccupiedConnectSlotRefusesWithinTheBudget`;
  - C6: `TestC6RepeatedTimeoutsDoNotAccumulateDialers`;
  - C7: `TestC7ALateDialerInstallsNothing`;
  - C10: `TestC10ADialerThatFailsFreesTheSlot`, `TestC10AConnectionCloseThatFails`;
  - C11: `TestC11CloseLeavesOnlyTheHeldApplicationCode`. The goroutines of the bubble are checked against a baseline: after `Close`, only the goroutine inside the application code is left.
- `client/connect_internal_test.go`: the decisions that only a race reaches (an attempt after `Close`, a `Connect` that returns just after the install, a stale install).
- Each test was checked by hand against a mutant of the change; each mutant makes it fail:
  - the turn held across the dial;
  - no connect slot;
  - the slot released when `Connect` returns;
  - no revalidation at the install;
  - the install without the turn;
  - `Close` waiting for the connection's `Close`;
  - no `ErrInDialer` marker;
  - an unbounded wait for the slot;
  - no recovery of the `Dialer`.
- `TestCloseEndsACallWaitingBehindADialer` is replaced by the tests above: calls no longer wait behind a `Dialer`. `TestCallbackUnwindingReachesTheCaller` (Dialer), `TestConnectClosesAConnectionThatPanicsInSetup` and `TestDiscoverContainsAFailingDialer` assert the error that `Connect` now returns.

---

## v0.23.0

**Date:** 2026-12-04
**Previous release:** v0.22.0

Minor release. Package `server`:
- `Close` no longer waits for application code;
- it counts the goroutines it leaves in application code (`AbandonedCallbacks`);
- `CheckRead` gets a context (`CheckReadContext`);
- callbacks get a copy of the remote address;
- a failing `Logger` handler is contained.

Package `client`:
- the scan helpers contain failing application code per candidate;
- the client closes the `Dialer`'s connection outside its lock.

One method and one field are added to the exported API (gorelease: compatible). The `Close` guarantee changes, under "Breaking". This release does not claim policy 1.8 compliance; the pin stays at 1.7.

Findings of the review (`audit/reviews/policy-1.8/go-s7comm.md` in otfabric/engineering):

- **Closed:**
  - S7-2: `Server.Close` waited for every connection goroutine, including one running application code, and a callback that called `Close` waited for itself.
  - The context for `CheckRead`.
  - S7-6: the client and the server closed the application's connections and listeners while holding their lock.
  - S7-7: a panic in application code run by `Discover`, `ProbeRackSlots` or `CompareRead` ended the program.
  - S7-8: the callbacks of a connection shared its remote address.
  - S7-9: callback contracts and TESTING.md rows C1 to C12.
- **Mitigated:** none.
- **Open:**
  - S7-4 (c).
  - An admitted connection still keeps its place for as long as it is open when `IdleTimeout` is off (its default).

### Breaking

- **`Server.Close` does not wait for application code.** Before, `Close` waited for every connection goroutine. That included one inside `Admit`, a hook (`CheckRead`, `OnWrite`), an observer (`OnRequest`, `OnConnection`) or the `Logger`'s handler. So a callback that ignored its context held `Close` without bound, and a callback that called `Close` never returned.

  Now `Close`:
  - ends the hook context;
  - closes the listeners and connections;
  - waits only until no connection goroutine runs library code (library code does not block once its connection is closed).

  What may still run after `Close` returns: only goroutines inside application code. These are connection goroutines in `Admit`, a hook, an observer or the `Logger`'s handler, and the goroutine that reports refused connections while it is in the `Logger` or `OnConnection`. Each one ends soon after that code returns.

  What is applied after `Close`: nothing those goroutines decide. An allow after `Close` refuses (a connection is not opened, an item is not read or applied), and no further callback is asked.

  How to detect them: `Server.AbandonedCallbacks` returns their number once `Close` has been called. It reaches 0 when all have ended. A test, or a host that must know when no code of the server runs any more, polls it after `Close`.

  A callback may now call `Close` directly; `go Close()` is no longer needed. A host that relied on `Close` returning only after every callback had returned (for example to free state its callbacks use) polls `AbandonedCallbacks` until it is 0.

### Added

- `server.Server.AbandonedCallbacks`: once `Close` has been called, the goroutines still in application code that `Close` did not wait for.
- `server.Config.CheckReadContext`: `CheckRead` with a context that `Close` ends. Set one of the two; `New` refuses both together.

### Fixed

- `server`: application code is contained.
  - A `Logger` whose handler panics no longer ends the program. The record is dropped and the connection is served.
  - A handler that ends its goroutine (`runtime.Goexit`) ends that connection only, which is released and reported.
- `server`: callbacks get a server-owned copy of the remote address:
  - `Peer.Remote`;
  - `Item.Client`;
  - `RequestEvent.Remote`;
  - the refusal reporter's `Peer`.

  A callback that changes the copy no longer changes the address other callbacks of the connection see. The fields are documented as read-only.
- `server`: `Close` closes the application's listeners and connections after releasing the server's lock. A listener whose `Close` blocks no longer blocks `AbandonedCallbacks`, `Write` or another `Close`.
- `client`: `Close`, and the end of a session after a failed call, close the `Dialer`'s connection after releasing the client's lock. A connection whose `Close` blocks no longer blocks these: `ConnectionInfo`, `PDUSize`, an operation waiting for its turn, or a second `Close`.
- `client`: `Connect` closes the `Dialer`'s connection when setup fails because that connection panicked or ended its goroutine. Before, the connection was left open.
- `client`: in `Discover`, `ProbeRackSlots` and `CompareRead`, a `Dialer`, or a method of the connection it returned, that panics or ends its goroutine fails only its candidate:
  - `Discover`: not S7, with the error;
  - `ProbeRackSlots`: the stage reached, with the error;
  - `CompareRead`: an error for that candidate.

  The scan goes on with the others. Before, a panic ended the program. After `runtime.Goexit`, `Discover` returned empty results for every host and `ProbeRackSlots` an empty candidate.

### Documentation

- ARCHITECTURE.md: new section "Application code" with the execution model of each callback: goroutine, locks held, what it may call, context, capacity, and what `Close` waits for and abandons. It also states that no abandoned execution crosses a restart.
- TESTING.md: the C1 to C12 table for `client` and `server`, with n/a reasons.
- API.md, SECURITY.md ("The request in flight at `Close`", the `CheckRead` row) and LIMITATIONS.md.
- The comments of `Server.Close`, `AbandonedCallbacks`, `CheckRead`, `CheckReadContext`, `OnWrite`, `Admit`, `OnConnection`, `Peer.Remote`, `Item.Client` and the scan helpers' `Dialer` options (docs/api regenerated).

### Tests

Each test below fails on the code before this release, by mutant or on v0.21.0's sources, as noted.

- `server/callbacks_close_test.go` (`testing/synctest`, every connection callback):
  - C1, C11: `TestCloseAbandonsHeldApplicationCode`. Each of `Admit`, `OnConnection`, the `Logger`, `OnRequest`, `CheckRead`, `CheckReadContext` and `OnWrite` is held. Another client is admitted and answered, `Close` returns, `AbandonedCallbacks` is 1 and then 0 once released, nothing is applied, and no goroutine is left. With `Close` waiting for every connection goroutine, all seven fail ("Close waits for X, which is held").
  - C4: `TestCloseFromApplicationCode`. Each callback calls `Close`, directly and from a goroutine it waits for, and `Close` returns nil. Under the same mutant it does not return.
  - C10: `TestAFailingLoggerOnAConnection` and `TestAppHandlerContainsPanics`. Without the handler wrapper, the panic ends the test binary.
  - `TestCheckReadAndCheckReadContextTogether`.
- `TestCloseWaitsForAHookThatIgnoresItsContext` is replaced by `TestCloseDoesNotWaitForAHookThatIgnoresItsContext`.
- `TestCheckReadAllowingAfterCloseIsRefused` now waits for `AbandonedCallbacks` to reach 0 before it reads the outcome.
- `TestCloseEndsTheRefusalReporter` checks `AbandonedCallbacks`: 1 while the reporter is held after `Close`, 0 once it returns.
- `server/addr_test.go`: `TestCallbacksGetACopyOfTheRemoteAddress` and `TestCloneAddr`. Passing the connection's own address fails ("OnConnection got the connection's own address").
- C1: `server/close_unlocked_test.go`: `TestAHeldListenerCloseHoldsOnlyClose`. It fails when the listeners are closed under the lock.
- C1: `client/conn_close_test.go`: `TestAHeldConnectionCloseHoldsOnlyClose` and `TestAHeldConnectionCloseAfterACancelledCall`. They fail when the connection is closed under the lock: `ConnectionInfo`, `PDUSize`, an operation and a second `Close` are blocked.
- C10: `client/scan_contain_test.go`. On v0.21.0's client sources, each panic case ends the test binary, the Goexit cases return empty results, and `Connect` leaves the connection open.
  - `TestDiscoverContainsAFailingDialer`.
  - `TestProbeRackSlotsContainsFailingApplicationCode`: each stage, panic and Goexit.
  - `TestCompareReadContainsAFailingDialer`.
  - `TestConnectClosesAConnectionThatPanicsInSetup`.

---

## v0.22.0

**Date:** 2026-12-04
**Previous release:** v0.21.0

Minor release: package `server` reports the connections it closes on accept at the bound of the connections in their handshake off the accept loop, and counts every one. One method and one field added to the exported API (gorelease against v0.21.0: compatible); how such refusals are reported changes, under "Breaking". This release does not claim policy 1.8 compliance; the pin stays at 1.7.

Closes GHSA-c46f-c6pq-fv55.

Findings of the review (`audit/reviews/policy-1.8/go-s7comm.md` in otfabric/engineering):

- **Closed:** S7-3: `Serve` ran the `Logger` and `OnConnection` for each connection it closed on accept, on its own goroutine, and accepted no connection until they returned.
- **Mitigated:** none.
- **Open:** S7-2, S7-4 (c), S7-6, S7-7, S7-8, S7-9, a context for `CheckRead`; an admitted connection still keeps its place for as long as it is open when `IdleTimeout` is off (its default).

### Breaking

- **Connections closed on accept at the bound of the handshakes are reported off the accept loop, together.** `Serve` counts each such connection and runs no application code for it. One goroutine of the server, started at the first such refusal, reports those counted since its previous report as one `ConnectionEvent` (`ConnRefused`, `ErrConnectionLimit`, `Peer.Conn` 0, the `Peer` of the last one) whose new field `Count` holds their number, and one Warn line, `s7 connections refused: handshake limit reached`, with `count`. While that goroutine is in the `Logger` or `OnConnection`, refusals go on being counted and are reported together once it returns. Before, `Serve` reported each refusal on its own goroutine, one event and one Warn line `s7 connection refused: handshake limit reached` each, and accepted no connection until both returned. `Close` stops the reporter; it does not wait for it while it is in application code, and refusals counted after its last report are not reported (`HandshakeRefusals` still counts them). A report that ends its goroutine (`runtime.Goexit`) ends the reporter: refusals are still counted and no longer reported.

Who notices: a host that counts the `ConnRefused` events of connections closed on accept, or the Warn lines, one per connection: it adds `Count`, or reads `HandshakeRefusals`. Every other `ConnectionEvent` has `Count` 1. s7commctl does not use package `server`; the go-s7comm adapter of snap7-interop sets no `OnConnection`.

### Added

- `server.Server.HandshakeRefusals`: the connections `Serve` has closed on accept at the bound of the handshakes since `New`, every one.
- `server.ConnectionEvent.Count`: the connections an event reports: 1, or, for connections closed on accept at the bound of the handshakes, those closed since the previous such event.

### Documentation

- The comments of `Config.OnConnection`, `ConnectionEvent.Count` and `HandshakeRefusals` (docs/api regenerated); API.md, ARCHITECTURE.md (the reporter goroutine), ERRORS.md (`ErrConnectionLimit`), OBSERVABILITY.md (the Warn line, the `OnConnection` row, delivery); TESTING.md row L12.

### Tests

- `server/refusals_test.go` (`testing/synctest`, in-memory connections with given remote addresses):
  - C1, C8: `TestABlockedRefusalReportLeavesAcceptRunning`: with a `Logger` held on the Warn line of a refusal, or an `OnConnection` held on the refusal, 20 more connections past the bound are closed on accept and a client from another address is admitted and answered. Fails on v0.21.0 (both cases: 0 of 20 connections accepted, and the other client not admitted).
  - `TestRefusalsAreCountedExactly`: 38 refusals while the first report is held: `HandshakeRefusals` is 38, and once released the reports add up to 38 in two reports; one more is reported on its own.
  - C11: `TestCloseEndsTheRefusalReporter`: an idle reporter has ended when `Close` returns; one held in `OnConnection` is not waited for, ends once released and reports nothing more, and the refusals are still counted.
  - C10: `TestAFailingRefusalReport`: a report that panics is recovered and the next is delivered; one that ends its goroutine ends the reporter, refusals are still counted and another client is served.
- The admission tests add up `Count`.

---

## v0.21.0

**Date:** 2026-12-04
**Previous release:** v0.20.0

Minor release: package `server` gives one source an eighth of the places for connections in their handshake by default (new `Config.MaxHandshakesPerSource`), counts IPv6 clients by their /64, and holds a connection's place for at most `HandshakeTimeout`, while `Admit` runs too. One field added to the exported API (gorelease against v0.20.0: compatible); three behaviours change, under "Breaking". This release does not claim policy 1.8 compliance; the pin stays at 1.7.

Findings of the review (`audit/reviews/policy-1.8/go-s7comm.md` in otfabric/engineering):

- **Closed:** S7-10 (GHSA-cm4v-7qhh-fghh), completed by this release: it takes 8 distinct sources to fill the places for connections in their handshake, an IPv6 host is one source, and an `Admit` that does not return holds a place for at most `HandshakeTimeout`.
- **Mitigated:** none.
- **Open:** as after v0.20.0: S7-4 (c), a context for `CheckRead`, S7-2 (`Close` still waits for a connection whose hook does not return, an `Admit` included), S7-3, S7-6, S7-7, S7-8, S7-9; an admitted connection still keeps its place for as long as it is open when `IdleTimeout` is off (its default).

### Breaking

- **One source has an eighth of the places for connections in their handshake.** v0.20.0 gave one source half of them, so two sources filled them. `Config.MaxHandshakesPerSource` now sets the share; zero, the default, is an eighth of the places and at least 1: 4 of the 32 places with the default `MaxConnections`, so it takes 8 distinct sources to fill them. A connection past the share is closed on accept and reported with `ErrConnectionLimit`, as before. Set `MaxHandshakesPerSource` for a client that opens more connections at once, for example a test harness that connects 8 clients from loopback at once (`MaxHandshakesPerSource: 8`); there is no option for half of the places other than setting it to that number.
- **IPv6 clients share the share of their /64.** v0.20.0 counted each IPv6 address as a source of its own, so one host, which can take any address of its /64, could hold every place. Now an IPv6 address counts under its /64 (RFC 4291 section 2.5.1: interface identifiers are 64 bits long), an IPv4 address (IPv4-mapped IPv6 included) on its own. Link-local clients of one link share fe80::/64.
- **A connection holds its place for at most `HandshakeTimeout`, `Admit` included.** At the deadline the server closes a connection still in its handshake and gives its place back, even while `Admit` still runs on it; v0.20.0 kept the place until `Admit` returned. What `Admit` returns then refuses, as before (`ErrDecisionFailed`), and is reported when it returns. The goroutine lingers until `Admit` returns and keeps its source's share. As many goroutines may linger as there are places for connections in their handshake: while all linger, a further connection at its deadline keeps its place until its goroutine returns, so goroutines stay bounded. `Close` still waits for every connection goroutine, a lingering one included.

Who notices: a host or test whose clients connect more than 4 at a time from one address or one IPv6 /64 (`TestConcurrentClientsAndReconnect` now sets `MaxHandshakesPerSource: 8`); a host whose `Admit` takes longer than `HandshakeTimeout` (5 s by default): it raises `HandshakeTimeout` or returns sooner. s7commctl does not use package `server`; the go-s7comm adapter of snap7-interop listens on 0.0.0.0 (IPv4), sets no `Admit` and is driven by one client at a time per fixture.

### Added

- `server.Config.MaxHandshakesPerSource`: the connections in their handshake one source may have at once, lingering ones included. Zero is an eighth of the places, at least 1; a value above the places is the places; a negative value fails `New`.

### Documentation

- The comments of `Config.MaxConnections`, `Config.MaxHandshakesPerSource`, `Config.HandshakeTimeout`, `Config.Admit` and `ErrConnectionLimit` (docs/api regenerated); API.md, ARCHITECTURE.md, ERRORS.md, SECURITY.md, LIMITATIONS.md (what a source is, and that it takes 8 sources to fill the places); TESTING.md row L12.

### Tests

- `server/admission_prefix_test.go` (`testing/synctest`, in-memory connections with given remote addresses; time is the bubble's clock), each failing on v0.20.0:
  - C5: `TestOneSourceTakesAtMostItsShare`: of 32 connections from one address that send nothing, 4 are in their handshake and 28 are closed on accept (also fails at the first revision of this branch, which kept half).
  - C5: `TestEightSourcesFillThePlaces`: 8 sources that each try 5 connections hold 4 each and fill the 32 places together; a ninth source is refused while they hold them (fails at the first revision of this branch too).
  - C5: `TestHandshakePlacesPerIPv6Prefix`: 5 addresses of one /64 that send nothing take its 4 places, the next is closed on accept, and a client from another /64 is admitted.
  - C5, C11: `TestABlockedAdmitGivesBackItsPlaceAtTheDeadline`: with every place held by an `Admit` that ignores its context, `HandshakeTimeout` closes the connections and frees the places, a client is admitted meanwhile, and the four late allows are reported as refused.
  - C5: `TestLingeringIsBoundedAndKeepsTheSourceShare`: a lingering connection keeps its /64's share; with as many lingering as places, a connection at its deadline keeps its place until `Admit` returns, and a new connection is closed on accept.
  - C11: `TestAHandshakeCompletedAfterItsDeadlineIsDiscarded`: a connection confirm written after the deadline is discarded and reported as refused with the deadline.
- `TestMaxHandshakesPerSource`: the default, the minimum of 1, a set share, one above the places, a negative one. `TestHandshakePlacesPerAddress` now expects 4 places for one address. `TestSourceOf`: IPv4-mapped, global and link-local IPv6 addresses, with and without a zone.

---

## v0.20.0

**Date:** 2026-12-04
**Previous release:** v0.19.0

Minor release for otfabric/engineering policy 1.8 (CONC-R01, CONC-R02), priority P0 items of the go-s7comm review. v0.19.1 was prepared but never tagged; its changes ship in this release. No change to the exported API (gorelease against v0.19.0: compatible); the behaviour of the connection limit changes, under "Breaking". The release restores the documented contract that `Close` ends every call waiting for its turn with `ErrClosed`, takes the client's `Logger` out of the call turn, runs no application code of the server while it holds its memory lock, and counts the server's connections in their COTP handshake apart from the admitted ones. `Config.CheckRead` keeps its documented contract and loses a restriction; `Config.OnRequest` stays synchronous on the connection's goroutine. This release does not claim policy 1.8 compliance; the pin stays at 1.7.

Findings of the review (`audit/reviews/policy-1.8/go-s7comm.md` in otfabric/engineering):

- **Closed:** S7-4 (a), the `Logger` of the `UploadBlock` cleanup ran while the call held the client's turn; S7-4 (b), `Close` did not end a call waiting for its turn behind a `Dialer` or a `Logger`; S7-1 (GHSA-c3pm-gfjv-r3hx; its lock fix), `CheckRead` and `OnRequest` ran under the server's memory lock; S7-5, a panic of a hook or an observer was logged under that lock; S7-10 (GHSA-cm4v-7qhh-fghh), a connection in its COTP handshake held one of `MaxConnections` before `Admit` allowed it.
- **Mitigated:** none.
- **Open:** S7-4 (c) (a `Dialer` still runs while its `Connect` holds the turn; `Close` now ends the calls waiting behind it, but not the `Dialer`), a context for `CheckRead` (an exported change: a minor release, with S7-2), S7-2 (`Close` still waits for a connection whose hook does not return), S7-3, S7-6, S7-7, S7-8, S7-9; an admitted connection still keeps its place for as long as it is open when `IdleTimeout` is off (its default).

### Breaking

- **`MaxConnections` counts admitted clients.** A connection takes one of them once `Admit` (when set) allowed it, before the connection confirm. A connection allowed when all are taken is refused with a COTP disconnect request, reason 1 (congestion at TSAP), and reported as `ConnRefused` with `ErrConnectionLimit`, its connection number and TSAPs, on the connection's goroutine; `Admit` is asked about it first. Before, it was closed on accept, before COTP, and `Admit` was not asked.
- **Connections in their handshake are bounded apart:** as many as `MaxConnections` at once (at least 4), half of them at most from one IP address. A connection past either bound is closed on accept and reported as before (`ErrConnectionLimit`, connection number 0, on the goroutine of `Serve`). `HandshakeTimeout` bounds how long one stays there. At most `MaxConnections` plus this bound of connections are served at once (64 by default).

Who notices: a host that counts on `Admit` not being asked at the limit, or on the limit refusing before COTP. s7commctl does not use package `server`; the go-s7comm adapter of snap7-interop sets no `Admit` and opens fewer connections than the bounds.

### Fixed

- **`Close` ends a call waiting for its turn at once**, also when the call in flight does not return: a `Dialer` that ignores its context, or a `Logger` that blocks. The waiting call returns an error that matches `ErrClosed` (reads: status `transport-error`) and sends nothing, as the comment of `Close` says. Before, it waited until the call in flight returned, or its own context ended. A call made after `Close` returns `ErrNotConnected`, as before.
- **The `Logger` runs after the call has given the client's turn back.** The outcome of `UploadBlock`'s end-upload cleanup is logged after the turn is released, as the failure of `Connect` already was. A `Logger` that blocks delays only the call that logs; other calls of the client go on.

### Changed

- A `Logger` may call any method of its client, its operations and `Connect` included; before, such a call waited for the call that logged. A `Dialer` keeps its contract: it must not call an operation or `Connect` of its client, and such a call now also ends when `Close` is called.
- **`server.Config.CheckRead` runs with no lock held** and may call `Read` and `Write` of the server. A Read Var job resolves its items under the memory read lock, asks `CheckRead` without it, and reads the bytes of the allowed items under the read lock again, as one step: the answer holds what memory holds once every item was asked. Before, `CheckRead` ran under the read lock and must not call `Read`, `Write` or `Close`.
- **`server.Config.OnRequest` runs with no lock held** and may call `Read` and `Write` of the server. The facts of a Write Var job without `OnWrite` are reported once the job is applied, in the same order; before, they were reported under the write lock, between the items. A panic of a hook or an observer is logged with no lock held.

### Documentation

- The comments of `Close`, `Logger`, `Dialer` and the package, of `server.Config.CheckRead`, `server.Config.OnRequest` and the server's memory (docs/api regenerated); API.md, ERRORS.md, OBSERVABILITY.md, ARCHITECTURE.md, SECURITY.md; TESTING.md rows L3, L9 and L11 name the new tests.
- For the connection limit: the comments of `Config.MaxConnections`, `Config.HandshakeTimeout`, `Config.Admit`, `Config.OnConnection` and `ErrConnectionLimit` (docs/api regenerated); API.md, ARCHITECTURE.md, ERRORS.md, OBSERVABILITY.md, SECURITY.md; TESTING.md row L12.

### Tests

- `client/turn_callbacks_test.go` (`testing/synctest`, gated callbacks, no sleeps; the bubble requires every goroutine to have returned when a test ends): `TestCloseEndsACallWaitingBehindADialer` (C1, C11: behind a held `Dialer` that ignores its context, every kind of call and a second `Connect` return `ErrClosed` when `Close` is called, with nothing sent, and `Close` does not wait for the `Dialer`); `TestABlockedLoggerDoesNotHoldTheTurn` (C1: another call is answered and `Close` returns while the `Logger` is held); `TestALoggerMayCallAnOperationOfItsClient` (C2); `TestACallAfterCloseIsNotEndedByIt`; `TestUploadCleanupLogsItsOutcome` (the cleanup logs a sent and a failed end-upload after the turn).
- `server/hooks_unlocked_test.go`: `TestCheckReadMayCallReadAndWrite` and `TestOnRequestMayCallReadAndWrite` (C3, C8: each fact of a read and a write job, a DBREAD item and a job too large; a write's fact sees the job applied); `TestABlockedCheckReadHoldsOnlyItsJob` and `TestABlockedOnRequestHoldsNoLock` (C1, C8: while one is held on a gate, the lock is free, the host reads and writes, another connection is answered); `TestFailingCallbacksLeaveNoLockHeld` (C10: panic and `runtime.Goexit`, the panic logged with no lock held). `TestUnsetRequestPathAllocations` (C12) unchanged: a Read Var job allocates 6 times and a Write Var job 4 with nothing set (go1.27.4; one more for the read under the race detector); the items of a read job are planned in a stack array of 20.
- `server/admission_test.go` (`testing/synctest`, in-memory connections with given remote addresses, no sleeps; time is the bubble's clock): `TestHandshakePlacesPerAddress` (C5: 40 connections from one address that send nothing take 16 handshake places, the rest are closed on accept, and a client from another address is admitted, `Admit` asked about it only); `TestASessionIsTakenOnlyOnceAdmitted` (C5: connections that send nothing take no admitted place; past `MaxConnections` an allowed client gets reason 1 after `Admit`, with its peer in the fact; the place is free again once the admitted client leaves); `TestHandshakesAtTheirBoundLeaveSessionsServed` (C5: handshakes from many addresses at their bound are closed on accept while an admitted client is answered; `HandshakeTimeout` frees their places); `TestCloseReleasesHandshakesAndSessions` (C11: `Close` with handshakes, an `Admit` waiting for its context and an admitted client returns at once, and every place, session and goroutine is released); `TestSourceOf`, `TestAConnectionAcceptedAfterCloseIsNotServed`. The first three fail on v0.19.0.
- `TestFactsOfARealExchange`: the limit fact now names the connection and its TSAPs.

---

## v0.19.0

**Date:** 2026-11-30
**Previous release:** v0.18.0

Minor release for otfabric/engineering policy 1.7 (review rules SEC-R02, application-defined enforcement, and OBS-R02, security-relevant facts). The server gets an admission decision and typed facts, and its read and write hooks refuse when they fail; the client gets tables of what it may send. Additions only to the exported API (gorelease against v0.18.0: compatible). Three behaviours of the hooks change, under "Breaking". A server and a client without the new fields and options answer and send as before.

### Added

- **`server.Config.Admit`** and **`server.Peer`**: a decision per connection after the COTP connection request was read, before the connection confirm, on the peer's connection number, remote address, calling and called TSAPs, connection type, rack and slot. Nil admits; an error refuses with a COTP disconnect request, reason 3 (address unknown) for an error matching **`server.ErrAddressUnknown`** and 0 otherwise. Its context is bounded by `HandshakeTimeout` and ended by `Close`; a decision that panics, or admits after its context ended, refuses and the connection is closed without a disconnect request. The class 0 check of go-cotp's default policy runs before it. Nothing in `Peer` is authenticated: the TSAPs are what the client claims.
- **`server.Config.OnConnection`** (**`ConnectionEvent`**, **`ConnState`**: refused, opened, closed with the reason) and **`server.Config.OnRequest`** (**`RequestEvent`**, **`Outcome`**: Setup Communication granted, a job or user data not served `0x8104`, malformed `0x8104`, too large `0x8500`, an item the server refused, an item a hook allowed, denied, failed or decided after `Close`). Typed facts keyed by the connection number and the PDU's sequence number on it, each naming the stage it reports (decided; none says that an answer reached the client). Synchronous on the connection's goroutine; a panic in them is recovered and logged, and their argument is a copy.
- **`server.Item.Conn`** and **`server.Item.Seq`**, so a hook's own record joins its fact.
- Reasons of a connection fact: **`server.ErrNotAdmitted`**, **`ErrDecisionFailed`**, **`ErrConnectionLimit`**, **`ErrMalformedPDU`**, **`ErrCallbackExited`**.
- **`client.WithAllowedJobs`** and **`client.WithAllowedUserdata`**: tables of the job function codes and user data function groups a connected client may send, checked at the one point every request passes, before anything is sent. A request outside them returns a **`*client.NotAllowedError`**, which matches **`client.ErrNotAllowed`**; the session is unchanged. `WithAllowedJobs(wire.FuncReadVar)` is a client that cannot write. `UploadBlock` needs all three upload codes.

### Breaking

- **A `CheckRead` or `OnWrite` that panics refuses the item** with `0x01` (hardware fault), logged at Error, and the connection goes on; before, a panic ended the program, as the doc comment said. A write is not applied.
- **An allow after `Close` refuses.** An `OnWrite` that returns `0xFF` after its context ended, and a `CheckRead` that allows once `Close` has begun, refuse the item with `0x01`: nothing is applied or read. Before, such a write was applied after `Close`. After `Close`, neither hook is asked.
- **A hook that ends its goroutine** (`runtime.Goexit`) closes its connection, which is released and reported (`ErrCallbackExited`). This was so before, and is now documented and tested.

Who notices: a host whose hook panics on purpose to stop the program, or that allows writes after `Close`. s7commctl does not use package `server`; the go-s7comm adapter of snap7-interop sets no hook. Neither is affected.

### Fixed

- A write that `OnWrite` allowed after `Close` had ended its context was applied to memory.

### Documentation

- SECURITY.md: the decision points (goroutine and what it holds, context, input, wire refusal, failure, grant), the identity the server has (network address and claimed TSAPs, no password protection level), the request in flight at `Close`, the client tables, audit before execution. OBSERVABILITY.md: the facts, keys, stages and delivery, and the new log lines. LIMITATIONS.md: the classes of operation without a decision point (Setup Communication, every job and user data the server does not serve, S7comm-plus, the scan helpers, what a PLC sends to the client) and the lower layer's selector policy. ERRORS.md: the reasons of a connection fact and `ErrNotAllowed`. API.md, ARCHITECTURE.md, TESTING.md, docs/FEATURE-STATUS.md, docs/api (regenerated), the package and `Config` doc comments.
- Policy pin 1.7 (`.otfabric/policy.yaml`, the `policy-version` of docs.yml v1.7.0, AGENTS.md).

### Tests

- `server/security_internal_test.go`: `TestRefuseAllSweep` refuses every decision and sends all 256 job function codes, every message type other than job and user data, all user data function groups and subfunctions (16 × 256), a read and a write of each of the six areas and a DBREAD item: memory is unchanged, the hooks are asked by Read Var and Write Var only, every other request gets its documented answer. `Admit` refusing every kind of called TSAP, the class check before it, a panic and an allow after the context ended. Hooks not asked after `Close`; a hook that ends its goroutine holding no lock; facts of malformed, too-large and refused requests and of refused writes with and without `OnWrite`; `peerOf`; the `String` methods. `TestUnsetRequestPathAllocations`: a Read Var job allocates 6 times and a Write Var job 4 with nothing set, as at v0.18.0 (go1.27.4; one more for the read under the race detector).
- `server/security_test.go`, through this module's client on loopback: `Admit` sees the peer and refuses with either disconnect reason; an `Admit` that panics, ends its goroutine or admits after its handshake timeout refuses and frees the connection's place (`MaxConnections` 1); an `Admit` that admits after `Close` opens nothing; `CheckRead` and `OnWrite` that panic refuse with `0x01` and the connection goes on; that end their goroutine release the connection with nothing applied; an `OnWrite` allow after `Close` is not applied and the next item is not asked; a `CheckRead` allow after `Close` is refused; the facts of a real exchange with their keys (setup, allowed, denied, refused, not served, the limit, opened and closed); observers that panic or change their argument change nothing.
- `client/allowed_test.go`: every operation of a client whose tables allow nothing returns `ErrNotAllowed` and the server receives nothing after Setup Communication; listed requests pass, the session stays open. `client/allowed_internal_test.go`: the table on requests too short to name their function.
- `e2e/security_test.go`: an application's policy over loopback through the real COTP and TPKT stack: admission by rack and slot, a read refused by DB, a write refused by area, four concurrent clients, a read-only client, every decision keyed to an opened connection.

---

## v0.18.0

**Date:** 2026-11-19
**Previous release:** v0.17.1

Minor release. Two client operations, one client type, four `wire` identifiers, two `server.Config` fields and one `server` type are added; no exported identifier is removed or changed. One behaviour changes, under "Breaking". A server without the new fields answers as before.

### Added

- **`Client.ReadMulti`** reads several areas, packing as many as fit the negotiated PDU, at most 20, into one Read Var request; an area too large for one answer is read alone, chunked as `ReadArea` reads it. One `*ReadResult` per address, never nil. Contributed by @MatthewReed303 ([#41](https://github.com/otfabric/go-s7comm/pull/41)).
- **`Client.WriteMulti`** and **`WriteItem`** write several areas, packing as many as fit the PDU, at most 20, into one Write Var request. One error per item: nil, or the item's return code; an answer that does not match its request wraps `ErrProtocolFailure`. Contributed by @MatthewReed303 ([#41](https://github.com/otfabric/go-s7comm/pull/41)).
- `wire.EncodeWriteVarItemsRequest` (`wire.WriteVarItem`), `wire.WriteVarItemSize`, `wire.IsElementArea` and `wire.ElementAreaBytes`.
- **`server.Config.CheckRead`**: asked for each read item, and each range of a DBREAD item, that addresses a registered area within its bounds; a code other than `0xFF` is answered instead of the data. A host serving values it does not hold as good (a source that is down) refuses the item with the code it chooses. Contributed by @MatthewReed303 ([#42](https://github.com/otfabric/go-s7comm/pull/42)).
- **`server.Config.OnWrite`**: asked for each write item the server would apply, with no lock held and a context that `Close` ends; `0xFF` applies the item's data, which the hook may change first (the value its source took), any other code is the item's answer and the area is unchanged. A host forwards a client's write to its own source this way. It may call the server's `Read` and `Write`; a hook that stops the server calls `go Close()`, since `Close` waits for it. The hooks are not recovered: a panic ends the program. Contributed by @MatthewReed303 ([#42](https://github.com/otfabric/go-s7comm/pull/42)).
- **`server.Item`**: the item as the hooks see it: the client's address, area, DB number, first byte, size and bit.

### Breaking

- **Timers and counters are addressed by element.** On `model.AreaTimer` and `model.AreaCounter`, `ReadArea` and `WriteArea` send transport size TIMER (`0x1D`) or COUNTER (`0x1C`) with `Start` as the first element's number and `Size` as the element count (two bytes each); a Write Var item there carries an OCTET STRING. Before, they sent BYTE with a byte offset, which CPUs refuse on these areas (the recorded WinCC and Snap7 traffic, and package `server`, use TIMER and COUNTER). Who notices: a caller that read timers or counters by byte offset; such reads were refused by CPUs. Contributed by @MatthewReed303 ([#41](https://github.com/otfabric/go-s7comm/pull/41)).

### Documentation

- API.md (read/write notes, `wire` listing, `server` config and Write Var row), ERRORS.md (outcome model of `ReadMulti` and `WriteMulti`), ARCHITECTURE.md (locking with `OnWrite`), LIMITATIONS.md (20 items per request, the hooks' contract), TESTING.md (row L3; server rows L9 to L11; e2e, unit and server tiers), docs/FEATURE-STATUS.md (v0.18.x, timer and counter areas, multi-item and hook rows). The doc comments of `server.Config.CheckRead`, `server.Config.OnWrite` and `Server.Close` state what a hook may call and how it stops the server.

### Tests

- `client/multi_test.go` against package `server`: timers and counters by element (read, refused write, odd length), `ReadMulti` (areas mixed, refused items, an area larger than the PDU, sixty items over three requests, ended context, closed client, rate limit), `WriteMulti` (packing, refused items, an item larger than the PDU, ended context, closed client).
- `client/multi_answers_test.go`: at most 20 items per request (45 items go as 20, 20 and 5), answers that do not match their request (another item count, an item longer or shorter than asked, an answer that does not parse), a job refused in the answer's header, a transport failure in a group and in a chunked area, no nil result for an address of size zero.
- `ReadMulti` and `WriteMulti` join the lifecycle tests of `client/session_test.go` and `client/request_timeout_test.go`: `Close` ends them in flight and in a pause of `WithRateLimit`, a context that ends in the pause or while they wait for their turn, the request timeout.
- `client/multi_gaps_test.go`: a deadline in the pause between two requests of `ReadMulti` and `WriteMulti`, a context that ends between two chunks of a write, `WriteArea` with an ended context, a pause that would start after `Close`, a transport timeout classified as status timeout, and encoder refusals that send nothing. `client/multi.go` and `client/readwrite.go` are covered in full.
- `e2e/multi_test.go`: write then read back with `WriteMulti` and `ReadMulti`; 300 multi-item calls with every answer corrupted. The simulated PLC of `e2e/` answers jobs of several items.
- `wire/multi_test.go`: S7ANY items of timers and counters, `EncodeWriteVarItemsRequest` decoded by `ParseWriteVarRequest`, its limits.
- `server/hooks_test.go` with this module's client: an accepted and a refused byte write, a bit write, a hook changing the data it accepts, items the server refuses never offered, a multi-item job offered in order with one item refused, `Close` ending a hook's context, refused read items in single and multi-item reads; `server/hooks_internal_test.go`: DBREAD ranges asked one by one, one refused range refusing the item.
- `server/hooks_lifecycle_test.go`: `OnWrite` calling `Read` and `Write` (L9), a hook that stops the server with `go Close()` (L10), a hook that ignores its context holding `Close` (L11), four clients sending multi-item jobs while the host reads and writes, with both hooks set (`-race`). `TestChaosRealCPUJobsWithHooks`: the 20,000 mutated jobs with both hooks refusing every third item.

---

## v0.17.1

**Date:** 2026-11-16
**Previous release:** v0.17.0

Patch release. No API change; one behaviour of `Close` changes, under "Changed".

### Changed

- **`Close` ends a pause of `WithRateLimit` at once.** A read or a write of several chunks that is in the pause between two chunks when `Close` is called now returns an error that matches `ErrClosed` at once (reads: `ReadResult` with status `transport-error`) and sends no further chunk. Before, it returned the same error only when the pause was over, at most the configured delay later, also without sending. A call whose context ends during the pause returns that context's error, as before. Who notices: code that measures how long such a call takes after `Close`.

### Documentation

- The comment of `Client.Close`, API.md, ERRORS.md, LIMITATIONS.md and ARCHITECTURE.md no longer list the pause as an exception; TESTING.md row L3 names the new tests.

### Tests

- `client/session_test.go` (`testing/synctest`): `TestCloseEndsAPauseOfTheRateLimit` (a read and a write paused for an hour between two chunks return `ErrClosed` when `Close` is called, with no time passed, and the peer receives one request), `TestAPauseOfTheRateLimitEndsWithItsContext` (a deadline during the pause ends the call after exactly that long with `context.DeadlineExceeded`, and the session stays open).

---

## v0.17.0

**Date:** 2026-11-16
**Previous release:** v0.16.5

Minor release. One option and one sentinel are added; no exported identifier is removed or changed. Three behaviours change: each is listed under "Breaking" with who notices it and what keeps the old outcome. The defaults are unchanged: without `WithRequestTimeout` a request is bounded by its context alone, as before.

### Breaking

- **`Close` ends the call in flight.** `Close` closes the connection at once and does not wait for the call in flight on the client: a read, a write, an upload or a user data request returns an error that matches the new `ErrClosed` (reads: status `transport-error`), and one that was waiting for the peer also matches `cotp.ErrClosed`. A call in a pause of `WithRateLimit` returns when the pause is over. A call waiting for its turn behind the call in flight returns `ErrClosed` too, without sending anything. Before, `Close` waited until the call in flight had ended by its context or by the peer, and that call returned its own result. This is the Close contract of the otfabric engineering lifecycle standard (rows L3 and L4). Who notices: a program that calls `Close` while another goroutine has a call in flight on the same client; that call now fails at once instead of completing. To keep the old outcome, end or await the call first (cancel its context, or wait for it to return), then call `Close`.
- **`Close` ends a `Connect` in flight.** It cancels the dial, the COTP handshake or the S7 setup in progress; `Connect` returns an error that matches `ErrClosed`, closes the connection it opened and leaves no session, also when it was to replace one (which `Close` ends too). Before, `Close` waited for `Connect`, `Connect` returned nil and `Close` then ended the new session, so the client ended disconnected in both cases; only the result of `Connect` and the time `Close` takes differ (row L5). Who notices: code that checks the error of a `Connect` that runs concurrently with `Close`. To keep the old outcome, call `Close` after `Connect` has returned.
- **A call that waits for its turn ends with its context.** The calls of one client run one at a time. A call whose context ends while it waits for its turn now returns that context's error at once (reads: `ReadResult` with status `timeout` for a deadline, `transport-error` for a cancel), sends nothing and leaves the session as it is. Before, it waited until the call in flight had ended and then returned the same error, or, for a read of zero bytes, success. Who notices: code that measures how long such a call takes; the error matches the same context error as before. To keep the old wait, pass a context without a deadline and without cancel.

### Added

- `client.WithRequestTimeout(d)`: bounds each request after `Connect`, sending one request PDU and waiting for its answer. A call of several requests (a read or a write larger than the PDU, an SZL list or block list of several packets, an upload) applies it to each request; the call's context still bounds the whole call, and the earlier deadline wins. A request that runs out of time returns an error that matches `context.DeadlineExceeded` (reads: status `timeout`) and, once the request was sent, ends the session as a context deadline does, so a peer that stops answering without closing the connection no longer holds a call without a deadline for ever. The pauses of `WithRateLimit`, the wait for the client's turn and `Connect` (which `WithTimeout` bounds) are not bounded by it. Default 0: no bound. `Connect` refuses a negative value with `*ValidationError`.
- `client.ErrClosed`: the error of a call that was in flight when `Close` was called. A call made after `Close` returns `ErrNotConnected`, as before.

### Changed

- A `Logger` or a `Dialer` may call `Close` of its client: `Close` returns, and ends the call that runs the callback (a `Connect` ended from its `Dialer` returns `ErrClosed`). Before, such a `Close` did not return. An operation or `Connect` called from a callback still waits for the call that runs it, and now returns when its own context ends.

### Documentation

- The comments of `Client.Close`, `Connect`, `Logger`, `Dialer` and `WithTimeout` (it bounds `Connect`, not the requests after it), and the package doc ("Concurrency", "Time bounds"), state the Close contract, the callback contract (what a `Logger` or `Dialer` may call, and that one that does not return normally is not recovered by the client) and the time bounds.
- ERRORS.md, API.md, ARCHITECTURE.md, LIMITATIONS.md, README.md, SECURITY.md and OBSERVABILITY.md say the same; TESTING.md rows L3, L4, L5, L9 and L10 name the tests; docs/FEATURE-STATUS.md is at v0.17.0.

### Tests

- `client/session_test.go`: `TestCloseEndsTheCallInFlight` (L3; read, write, bit read, user data, upload), `TestCloseEndsAWriteInFlight` (L4), `TestCloseEndsAConnectInFlight` (L5, first `Connect` and a replacing one), `TestCloseEndsACallWaitingForItsTurn`, `TestCallWaitingForItsTurnEndsWithItsContext` (every operation and `Connect`), `TestCallbacksMayCloseTheClient` (L10), `TestCallbackUnwindingReachesTheCaller`. They replace `TestCloseWaitsForTheCallInFlight` and `TestCloseDuringConnectWaitsAndDisconnects`, which pinned the old behaviour.
- `client/request_timeout_test.go` (`testing/synctest`, in-memory pipes): each kind of request ends after exactly the request timeout, the earlier of it and the call's deadline wins, without it a call is still in flight after an hour, the bound is per request and not per call, it does not bound `Connect`, and `Connect` refuses a negative value and takes 0 up to the largest duration.

---

## v0.16.5

**Date:** 2026-11-16
**Previous release:** v0.16.4

No library code changes.

### Changed

- Built on go-cotp v1.4.2 (was v1.4.1) and go-tpkt v1.2.2 (was v1.2.1) (go-cotp RELEASE.md, v1.4.2; go-tpkt RELEASE.md, v1.2.2). With them fewer allocations per COTP data segment and TPKT packet (a segment of at most 8192 octets and a packet of at most 8196 octets reuse the buffer of the previous one, and a TSDU of one segment is returned without a copy); nothing changes on the wire or in the API.
- CI: the documentation check runs docsync v0.4.0 (was v0.3.x).

---

## v0.16.4

**Date:** 2026-11-15
**Previous release:** v0.16.3

No API change. Several behaviours change; each is listed under "Changed".

### Changed

- The negotiated PDU size is at most the proposed one (`WithMaxPDU`, default 480): negotiation can only lower the proposal, so a larger size in the setup answer counts as the proposal. `ProbeRackSlots`, which proposes 480, reports no larger size.
- An answer is at most as long as the negotiated PDU size (the proposed size when the setup answer grants 0). A longer one is refused with an error that matches `ErrProtocolFailure`, and a strict rack/slot probe does not take it as a confirmation. The recorded CPUs fill the negotiated size exactly and never exceed it.
- `ListBlocks` refuses a list of more than 65,536 entries, the number of 16-bit block numbers. `BlockCounts` sizes its map for at most 256 block types. `UploadBlock` collects at most 8 MiB, next to its limit of 4,096 segments. SECURITY.md lists every limit with the test that asserts it.
- A call whose context ends after its request was sent, or whose transport fails, ends the session: the client closes the connection and clears the session, and later calls return `ErrNotConnected` until `Connect` succeeds again. The call itself returns the same error as before. This is what ERRORS.md, API.md, LIMITATIONS.md and README.md described; the session used to stay in place. `ConnectionInfo()` and `PDUSize()` report zero values afterwards. A context that has already ended when a call starts sends nothing and leaves the session open, and so does an answer that arrives and is refused.
- `ProbeReadableRanges`: after a probe that timed out, the remaining offsets are reported as `transport-error` (`ErrNotConnected`) without being sent, as the comment of `RangeProbeRequest.Timeout` says.
- `ProbeReadableRanges` returns `*ValidationError` for a range outside the S7 byte address space (`0 <= Start <= End <= 2097152`), before anything is sent. Such a range used to return one failed probe per offset.
- `UploadBlock` asks for each segment once. A failed request for a segment was repeated up to three times; the CPU answers each request with the next segment, so the upload now ends at the first failure, with the error `upload chunk N: …`.
- An answer must be of a message type that answers the request: Ack-Data or Ack for a job, Setup Communication included, and user data (or an acknowledgement that refuses it) for a user data request. A user data answer must be a response of the function group and subfunction that were asked for, and an SZL answer must carry the SZL ID that was asked for; its index is not compared, because a recorded CPU answers a request for index 4 with index 0. Anything else is refused with an error that matches `ErrProtocolFailure`.
- The error code in the parameter section of a user data answer is read. A refusal keeps its item return code in `S7Error.Code`, and its message now names the parameter error too, for example `object not available (parameter error 0xD209: one of the given blocks not found on module)`. An error code on an answer whose data section reports no refusal is returned as an `S7Error` with `Class` its high byte and `Code` its low byte.
- `wire.ParseBlockInfoResponse`, and with it `GetBlockInfo`, refuses a block header whose load memory length or security field is above 2,147,483,647, so both fields hold the wire value on 32-bit platforms too.
- `WriteArea` cuts a long write into chunks of an even number of bytes, so that a full chunk also fits an odd negotiated PDU size.
- `wire`: the slices the decoders return (`ReadVarItem.Data`, the codes of `ParseWriteVarResponseCodes`, the payload of `ParseUserdataData`, `SZLResponse.Data`, `UploadChunk.Data`, `WriteVarData.Data`, what follows the header in `ParseS7Header`) have no capacity beyond their length: an append to one allocates. They are still borrowed from the input, which their comments now say.
- Package `server`: `Close` also waits for a connection that `Serve` has accepted and whose goroutine has not started yet.

### Documentation

- SECURITY.md: "Limits on what a peer can send", one table of limits, where each is enforced and its test.
- ERRORS.md, API.md, LIMITATIONS.md, README.md, ARCHITECTURE.md and OBSERVABILITY.md say when a session ends, that `Close` waits for the operation in flight and does not interrupt it, and what a `Logger` and a `Dialer` may call. The comments of `Client.Close`, `Server.Close`, `Logger` and `Dialer` say the same.
- TESTING.md: the lifecycle contract matrix (L1 to L16) for `client.Client` and `server.Server`, the 32-bit and benchmark tiers, what the fuzz targets assert, and `SNAP_INTEROP_REQUIRE_DOCKER`.
- API.md names go-cotp v1.4.1; docs/FEATURE-STATUS.md is at v0.16.4.

### Tests

- `client`: `answer_limits_test.go` (each limit at and past its boundary, with allocation budgets), `session_test.go` (the lifecycle rows, replacing two tests that slept), `answer_checks_test.go`, `ownership_test.go`, range bounds in `rangescan_test.go`; fuzz targets `FuzzSZLRecords` and `FuzzUserdataAnswers`.
- `server`: `lifecycle_test.go` (`testing/synctest` over in-memory connections), `TestWriteLargerThanThePDUAtEvenAndOddSizes`, `TestMemoryIsNotSharedWithTheCaller`.
- `wire`: `TestParseBlockInfo32BitFields`, `ownership_test.go`; eight fuzz targets assert what an accepted input means and take seeds from the recorded traffic; the benchmarks decode recorded answers and report allocations.
- `client`: the benchmarks of `Discover`, `ProbeRackSlots` and `CompareRead` run against an in-process peer through the dialer options (`BenchmarkE2E…`).
- The interop suite fails without Docker when `SNAP_INTEROP_REQUIRE_DOCKER=1`, which `make interop` and the Interop workflow set.
- Workflows: `extended.yml` runs `GOARCH=386 go test -count=1 ./...` and every benchmark once (`make bench-smoke`) nightly.

---

## v0.16.3

**Date:** 2026-11-14
**Previous release:** v0.16.2

No API change.

### Changed

- Built on go-cotp v1.4.1 (was v1.4.0) and go-tpkt v1.2.1 (was v1.2.0). go-tpkt v1.2.1 refuses a write count from the underlying writer that is negative or larger than what was asked; go-cotp v1.4.1 reads each TPDU of an open connection up to the negotiated TPDU size (go-cotp and go-tpkt RELEASE.md).

---

## v0.16.2

**Date:** 2026-11-14
**Previous release:** v0.16.1

No API change.

### Changed

- Built on go-cotp v1.4.0 (was v1.3.0) and go-tpkt v1.2.0 (was v1.1.0). go-cotp v1.3.1 holds a TSDU being reassembled in one buffer bounded by `MaxTSDULength`; v1.4.0 refuses a DC, ER, AK, EA or RJ with octets after its header and encoder values that do not fit their field (go-cotp RELEASE.md, v1.3.1 and v1.4.0). `InspectTPDU` therefore reports an error for a captured DC, ER, AK, EA or RJ with octets after its header (go-cotp `ErrLengthMismatch`), where it decoded the header before.

---

## v0.16.1

**Date:** 2026-11-14
**Previous release:** v0.16.0

No API change and no change in behaviour.

### Changed

- The client splits an answer into its parameter and data sections with `int` arithmetic. The two lengths are 16 bits each; added as 16-bit numbers they wrap at 65536. Since v0.16.0 the client accepts transport messages of at most 65535 bytes, which keeps an answer below that; the split no longer depends on it.

### Testing

- `client` `TestSplitS7Payload`: the section lengths at their boundaries, with sums of 65535, 65536, 65537 and twice 65535.

---

## v0.16.0

**Date:** 2026-11-14
**Previous release:** v0.15.2

### Added

- `RangeProbeRequest.Timeout` bounds each probe read of `ProbeReadableRanges` (0 = 5 s), as SECURITY.md describes for the scan helpers. Before, a probe waited as long as the caller's context.

### Changed

- `ReadArea` ends a chunked read at the first chunk answered with fewer bytes than asked. The status stays `short-read`; `Data` now holds the bytes from `Start` up to that point and no later chunks are requested.
- The client accepts transport messages (TSDUs) of at most 65535 bytes, the largest S7 PDU; the go-cotp default was 4 MiB.
- Package `server`: `IdleTimeout` also bounds writing an answer, so a client that sends requests but does not read the answers is disconnected and frees its connection slot.
- Setup Communication answers are decoded from the declared parameter section only.
- `internal/capture` rejects record lengths that do not fit an `int` on 32-bit platforms.

### Tests

- `client`: `TestReadAreaStopsAfterShortChunk`, `TestProbeReadableRangesTimeoutBoundsProbe`, `TestConnectRefusesOversizedMessage`; `TestWithRateLimit` answers every chunk in full.
- `server`: `TestIdleTimeoutCoversUnreadAnswers`.

### Documentation

- SECURITY.md, API.md, ERRORS.md and docs/api describe the probe timeout, the `IdleTimeout` write bound, the TSDU limit and the short-read data; API.md names go-cotp v1.3.0.

---

## v0.15.2

**Date:** 2026-11-14
**Previous release:** v0.15.1

No API change.

### Changed

- Built on go-cotp v1.3.0 (was v1.2.0). A client no longer fails the handshake when the responding transport selector of the CC differs from the called one (X.224 §13.3.4); the negotiated value is kept as before.
- CI: otfabric/engineering policy 1.6 and the shared workflows v3.8.0. Releases now run the API compatibility gate before tagging.

---

## v0.15.1

**Date:** 2026-11-11
**Previous release:** v0.15.0

### Summary

Recorded evidence for the code a real CPU sends for a write to a write-protected DB: a CPU 1214C DC/DC/DC (S7-1200, firmware V4.2) answers item code `0x03` (object access is not allowed), the code package `server` already sends for a read-only DB, and not the `0x0A` of Snap7-based servers. No code change.

### Tests

- `testdata/captures/python-snap7/python-snap7_s7-1200_write-protected-db.pcapng`, from [python-snap7#976](https://github.com/gijzelaerr/python-snap7/issues/976#issuecomment-6800464989) (byte-identical, in SHA256SUMS): setup and one Write Var of DB1.DBB0 to a write-protected DB with PUT/GET enabled.
- `wire` `TestCapturesWriteProtectedDBIsAccessDenied`: the request is DB1.DBB0 = 00, the answer has no header error and item code `0x03`, and `ParseWriteVarResponse` returns an `S7Error` with code `0x03`.
- `server` `TestCaptureReplayMatchesRealCPUs` registers a DB whose write the CPU refused with `0x03` as read-only and gets the S7-1200's answer byte for byte (27 setups, 3,411 reads, 2,082 writes); with the DB writable it fails.
- `internal/capture` and `wire` counts: 26 captures, 14,397 PDUs, equal to Wireshark 4.6.9.

### Documentation

- ERRORS.md (*Refused access*), INTEROPERABILITY.md, docs/FEATURE-STATUS.md, TESTING.md, testdata/captures/README.md and the `AreaOptions.ReadOnly` comment cite the S7-1200 capture; the gap "no capture holds a write to a write-protected DB" is closed for the S7-1200.

---

## v0.15.0

**Date:** 2026-11-09
**Previous release:** v0.14.0

### Summary

`CompareRead` no longer hangs on a peer that goes silent after setup: its `Timeout` now bounds each candidate's read as well as its connect. Also chaos coverage for the scan helpers' dialer added in v0.14.0, more unit tests for it, and documentation catch-up.

### Breaking changes

- `client`: `CompareRead` now times out a candidate whose read takes longer than `CompareReadRequest.Timeout` (default 5s). Before, a slow peer that answered within the caller's `ctx` deadline but after `Timeout` succeeded; it now reports `ReadStatusTimeout`. Raise `Timeout` for such peers.

### Fixed

- `client`: `CompareRead` bounds each candidate's read by `CompareReadRequest.Timeout` (default 5s), as it already did its connect. Before, the read ran on the caller's `ctx` alone, so a peer that accepted setup and then went silent blocked a caller without a deadline indefinitely. A read that runs out of time now reports `ReadStatusTimeout`, wrapping `context.DeadlineExceeded`.

### Tests

- `e2e/scan_dialer_chaos_test.go`: `Discover`, `ProbeRackSlots` (strict) and `CompareRead` through a dialer that redirects an unroutable address to the simulated PLC and gives every connection of a call one seeded transport fault (one-byte reads, a cut after n incoming or outgoing bytes, a flipped byte, a silent peer), 60 calls each, `CompareRead` with no deadline on `ctx`. Each returns within its timeouts, a fragmenting transport finds, confirms and reads, no probe candidate is classed at the TCP stage, a successful read returns the PLC's memory unless a byte was flipped, and every other fault makes some call fail.
- `client/compare_test.go`: `CompareRead` against a peer that accepts setup and never answers the read returns read timeouts within `Timeout` (it hung before the fix).
- `client/scan_dialer_test.go`: a probe dialer returning no connection, or a connection with an error (closed); parent-context cancel during a `Discover` and a `CompareRead` dial.

### Documentation

- README.md, ARCHITECTURE.md, TESTING.md and the package doc describe the scan helpers' dialers.
- API.md, the `CompareRead` doc comment and the `CompareReadRequest.Timeout` field comment: `Timeout` bounds each candidate's connect and its read.
- docs/FEATURE-STATUS.md: status v0.15.0, version rows for v0.13.x, v0.14.x and v0.15.x.

---

## v0.14.0

**Date:** 2026-11-09
**Previous release:** v0.13.0

### Summary

The scan helpers take a `client.Dialer` too, so an allowlist or proxy covers every connection the library opens, not only `Connect`. The defaults are unchanged.

### Added

- `client`: `WithDiscoverDialer` for `Discover`, and a `Dialer` field on `RackSlotProbeRequest` (`ProbeRackSlots`) and `CompareReadRequest` (`CompareRead`). Each attempt's dial goes through it with network `"tcp"`, `host:port` and a context bounded by the helper's timeout; it is called concurrently when the helper runs in parallel. A nil dialer uses `net.Dialer` as before. A dial error is wrapped as `TCP connect: …`: in `RackSlotCandidate.Error` (stage `tcp`, status `unreachable`, or `timeout` on a deadline) and in `ReadResult.Cause` for `CompareRead`; `Discover` counts it as a failed rack/slot attempt. The new fields are tagged `json:"-"`, so results that echo the request still marshal.

### Breaking changes

- `client`: `RackSlotProbeRequest` is no longer comparable with `==`, because it now holds a func field. Code that compares two requests with `==`, or uses one as a map key, no longer compiles; compare the fields it needs instead. `CompareReadRequest` already held a slice and was not comparable before.

### Tests

- `client/scan_dialer_test.go`: for `Discover`, `ProbeRackSlots` and `CompareRead`, a dialer that redirects to a fake server (the requested `host:port`, a deadline on its context, success through it); a failing dialer (call count per attempt, wrapped error, probe status); a probe timeout through the dialer; a nil discover dialer; JSON marshalling of requests holding a dialer. goleak stays green.

### Documentation

- SECURITY.md "Restricting Destinations", API.md, LIMITATIONS.md, docs/FEATURE-STATUS.md and the `WithDialer` doc comment: the scan helpers no longer dial around the dialer.

### Interoperability

No wire change: the interop matrix runs unchanged with the default dialer.

---

## v0.13.0

**Date:** 2026-11-09
**Previous release:** v0.12.0

### Summary

`client.WithDialer` lets the caller supply the function that opens the TCP connection of `Connect`: an address allowlist that checks the resolved IP right before connecting (no DNS-rebinding gap), a SOCKS or HTTP proxy, or an in-memory transport in tests. The default is unchanged. Contributed by @umpfel ([#27](https://github.com/otfabric/go-s7comm/pull/27)).

### Added

- `client`: `WithDialer` and the `Dialer` type, `func(ctx, network, addr string) (net.Conn, error)`. The dialer gets network `"tcp"`, `host:port` and a context carrying the `WithTimeout` deadline; its error comes back wrapped as `TCP connect: …`, so `errors.Is` / `errors.As` reach it. A dialer returning no connection and no error fails `Connect`; a connection returned together with an error is closed. `Discover`, `ProbeRackSlots` and `CompareRead` keep dialing directly ([LIMITATIONS.md](LIMITATIONS.md#scope-not-implemented)).

### Changed

- `client`: with `WithAutoRackSlot`, the error returned when every rack/slot pair fails now wraps the last attempt's error (`auto rack/slot connect failed …: <cause>`). The message keeps its prefix; code matching the whole string must allow the suffix.

### Tests

- `client/dialer_test.go`: the dialer's network, address and deadline; wrapped errors; no connection; connection with an error closed; `WithAutoRackSlot` (5 common and 24 brute attempts, and success on the first pair); `WithTSAP`; parent-context cancel; timeout expiry; nil dialer.
- `e2e/dialer_chaos_test.go`: through `WithDialer`, 120 seeded reconnects each get one transport fault in the TCP, COTP and S7 setup exchange (one-byte reads, a cut after n incoming or outgoing bytes, a flipped byte, a silent peer). Each returns within its timeout, a fragmenting transport connects, and a failed reconnect leaves the established session working.

### Documentation

- SECURITY.md: enforce allowlists in the dialer; scans and probes do not use it. LIMITATIONS.md, README.md, API.md, ARCHITECTURE.md, ERRORS.md, TESTING.md and docs/FEATURE-STATUS.md describe the dialer.

### Interoperability

No wire change: the interop matrix runs unchanged with the default dialer.

---

## v0.12.0

**Date:** 2026-11-07
**Previous release:** v0.11.0

### Summary

Package `server` now answers every Setup Communication, Read Var and Write Var job recorded from real S7-300 and S7-400 CPUs ([testdata/captures](testdata/captures/README.md)) byte for byte as the CPU did: 26 setups, 3,411 reads and 2,081 writes. The three differences v0.11.0 pinned are gone: parallel jobs, timers and counters, and the S7-400's DBREAD items.

### Added

- `server`: `AreaTimers` and `AreaCounters`, two bytes per element (element n at byte 2n for the host-side `Read` and `Write`). Clients read them with transport size TIMER `0x1D` / COUNTER `0x1C`, addressed by element number, as OCTET STRING; their writes are refused with `0x03`, as a recorded CPU 315-2 PN/DP refuses them. A TIMER or COUNTER transport size outside its area, or another transport size on timers or counters, gets `0x05`, as Snap7's server checks it.
- `server`: DBREAD items (syntax `0xB0`), which WinCC sends to S7-400 CPUs: read only, one OCTET STRING item holding per range `0xFF` and the bytes, without padding, as the recorded S7-400 answers. A range of a DB not held refuses the whole item with `0x0A`, past the end or of no bytes with `0x05`; the recordings hold no refused range, so that case is this library's choice. In a Write Var job a DBREAD item gets `0x05`.
- `wire`: `ParseReadVarDBRead` and `DBReadArea`; `ParseReadVarRequest` now refuses a malformed DBREAD item (`ErrMalformedRequest`).

### Changed

- `server`: Setup Communication grants up to two parallel jobs (AmQ calling and called), as the recorded CPUs do (WinCC asking 1/3 gets 1/2, an S7-400 asked 2/2 grants 2/2), instead of one. Jobs are still answered in the order they arrive.
- `server`: a TIMER or COUNTER transport size on a DB, inputs, outputs or markers now gets `0x05` instead of `0x06`.

### Tests

- `server/capture_test.go` requires every recorded answer byte for byte. New: DBREAD and timer/counter unit tests, a loopback test with two pipelined jobs over TCP and COTP, a seeded chaos test (20,000 mutated real-client jobs), DBREAD and timer seeds for `FuzzHandle`.
- `wire`: WinCC's 84 DBREAD requests to the S7-400 parse, and every answer holds per range the return code and the requested bytes; frames 74, 1209 and 24 (one, two and three ranges) are byte-exact fixtures and seeds of `FuzzParseReadVarDBRead`.

### Interoperability

DBREAD and timers/counters have no interop peer: neither Snap7 nor python-snap7 implements DBREAD, and snap7-interop's fixtures have no timer or counter areas; Snap7's server maps timer addresses differently (`Start >> 1`) and accepts the writes a real CPU refuses. The recorded traffic is their evidence.

---

## v0.11.0

**Date:** 2026-11-07
**Previous release:** v0.10.2

### Summary

go-s7comm is now tested against 25 recorded captures of real S7-300 and S7-400 CPUs (14,393 S7 PDUs; [testdata/captures](testdata/captures/README.md)). They showed that the client's user data, block and upload requests did not match the protocol real clients and CPUs use, so `Identify`, `GetCPUState`, `GetProtectionLevel`, `ReadDiagBuffer`, `ListBlocks`, `GetBlockInfo` and `UploadBlock` could not work against a real CPU. All are fixed: the requests are now byte for byte those of Snap7 and TIA Portal V13, and the client decodes the recorded answers of a CPU 315-2 PN/DP and an IM151-8 PN/DP CPU to the values Snap7 logged and Wireshark decodes. The server answers every recorded Setup Communication, Read Var and Write Var job byte for byte as the CPUs did, apart from three pinned differences.

### Fixed

- SZL reads (`Identify`, `GetCPUState`, `GetProtectionLevel`, `ReadDiagBuffer*`, and the rack/slot probe's follow-up): the user data parameter lacked the method byte (`00 01 12 04 44 01 00 00` instead of `00 01 12 04 11 44 01 00`), so a CPU read it as a request of another function group. An answer in several packets ("more data follows") is now collected with follow-up requests.
- `Identify` read fixed offsets that ignored the SZL list header; it now reads SZL 0x0011 and 0x001C records by index: order number, firmware (`Vx.y.z` from index 7), and the module, system, plant, copyright, serial, module type and memory card texts.
- `GetCPUState` read the wrong byte; it now reads the mode of SZL 0x0424's record (1–4 STOP, 5–7 STARTUP, 8–9 RUN, 10 HOLD).
- `GetProtectionLevel` asked for SZL 0x0232 index 0 and read the wrong byte; it now asks for index 4 and reads `sch_rel` (Siemens level 1 none, 2 write protected, 3 read/write protected).
- `ReadDiagBuffer` stepped through the list header as if it were records; it now reads the 20-byte records (event ID, class, priority, info, time stamp).
- `ListBlocks` asked for SZL 0x0111; it now uses the block functions (list blocks of a type), collecting every packet. Entries are block number, flags and language.
- `GetBlockInfo` asked for SZL 0x0113; it now uses the block functions (block info) and decodes the block header: language, flags, load memory, local data, MC7 and SSB length, author, family, name, version and checksum. Block numbers 0..99999.
- `UploadBlock`: the file name was `_<type><number>A\0` instead of `_0<type><number>A`; the upload ID is the CPU's 4-byte number, not a text; the segment length is in bytes in the first two data bytes.
- `wire.ParseWriteVarResponse` checked only the first item, so an answer refusing a later item (a real CPU's `FF FF FF 03 03`) passed as success. It now fails on the first refused item.
- `wire.ParseSZLResponse` reported a refusal of 4 bytes as "too short" instead of its return code.

### Added

- `Client.BlockCounts`: the number of blocks of each type.
- `model.DeviceInfo.SystemName` and `MemoryCardSerial`.
- `wire`: `EncodeUserdataRequest`, `EncodeUserdataFollowUp`, `ParseUserdataParam` (`UserdataParam`), `ParseUserdataData`, the `UserdataGroup*`, `UserdataBlock*` and `UserdataType*` constants, `EncodeBlockCountRequest`, `ParseBlockCountResponse` (`BlockCount`), `EncodeBlockInfoRequest`, `ParseWriteVarResponseCodes`, `StartUpload`.
- `testdata/captures`: 25 captures from [gymgit/s7-pcaps](https://github.com/gymgit/s7-pcaps) and the Wireshark wiki, with sources, devices, clients and SHA256 checksums; `internal/capture` reads them. Tests: every PDU decodes; encoders equal recorded requests; the client against recorded answers; the server against the recorded CPUs' answers.

### Changed (breaking, `wire`)

- `ParseStartUploadResponse` returns `StartUpload` (upload ID and announced length) instead of a string; `EncodeUploadRequest` and `EncodeEndUploadRequest` take the `uint32` upload ID.
- `ParseBlockListResponse` and `ParseBlockInfoResponse` take the block functions payload (`ParseUserdataData`); `BlockInfoData` has the fields of the block header.
- `EncodeBlockListRequest` encodes the block functions request instead of an SZL read.
- `ReadDiagBufferRaw` returns the SZL list data including its header (record length and count), all packets of it.

### Documentation

- testdata/captures/README.md; TESTING.md, INTEROPERABILITY.md (recorded traffic), LIMITATIONS.md, ERRORS.md (a real CPU's `0x03`), API.md, docs/FEATURE-STATUS.md, ARCHITECTURE.md, README.md.

### Known differences of the server (follow-up)

The server grants one parallel job (AmQ) where the recorded CPUs grant two, holds no timer or counter areas, and refuses the S7-400's DBREAD (syntax `0xB0`) items. `server/capture_test.go` pins them.

---

## v0.10.2

**Date:** 2026-11-07
**Previous release:** v0.10.1

### Changed

- The interop suite pins the native and python reference images of snap7-interop v0.6.1 (container contract 1.1) instead of v0.3.0 (contract 1.0): `ghcr.io/otfabric/snap7-interop-native@sha256:b2ac7b3d…`, `ghcr.io/otfabric/snap7-interop-python@sha256:7b2d7691…`, in the Makefile, `interop/harness.go` and `interop.yml`. The upstream pins are unchanged (Snap7 SCADACS `f6ff903`, python-snap7 3.2.1), and so are the vendored compiled fixtures, which are byte-identical in both versions. Contract 1.1 documents the existing environment, ports and lifecycle and adds the otfabric image; nothing a consumer sets changed.

### Documentation

- INTEROPERABILITY.md, LIMITATIONS.md, README.md, `interop/testdata/README.md` and docs/FEATURE-STATUS.md (version table now lists v0.10.x) name snap7-interop v0.6.1.

No library code change.

---

## v0.10.1

**Date:** 2026-11-06
**Previous release:** v0.10.0

### Documentation

- ERRORS.md, *Refused access*: item codes `0x03`, `0x05` and `0x0A` with the Siemens meanings (STEP 7 V20, *Use of FETCH/WRITE*), next to header-level refusals of the whole job (`0x81/0x04`, `0x85`, and `0x83/0x04` as an S7-300 sends it), and what the client returns for each. Snap7-based servers send `0x0A` for a refused write, so `0x0A` alone does not mean the DB is missing.
- The server's `0x03` for a write to a read-only area is documented as a decision, with the Siemens reference, in README.md, API.md, LIMITATIONS.md, INTEROPERABILITY.md, TESTING.md, docs/FEATURE-STATUS.md and the `server` package doc. snap7-interop v0.6.1 classifies it as an intentional difference. What a physical CPU sends is not verified yet (#18).

No code change.

---

## v0.10.0

**Date:** 2026-11-06
**Previous release:** v0.9.0

### Fixed

- Read Var answers with data transport size DINTEGER (`0x06`), REAL (`0x07`) or OCTET STRING (`0x09`) were decoded with their length in bits, so a 4-byte REAL came back as 1 byte. `wire.NormalizeResponseDataLength` now follows the Siemens units as Wireshark's s7comm dissector reads them: bits for BYTE/WORD/DWORD (`0x04`) and INTEGER (`0x05`), bytes for `0x06`, `0x07` and `0x09`, one byte for BIT (`0x03`). The client's own reads use only BYTE and BIT and are not affected.

### Changed

- `wire.NormalizeResponseDataLength` refuses transport sizes that are not data transport sizes (`0x01`, `0x02`, `0x08`, `0x0A`..`0x0F`, `0x1C`, `0x1D`, 30..32). They were request transport sizes and S7-200 types copied into the response table; an answer carrying one is now a protocol error instead of being read with a guessed length.
- `ResponseTransportSize.String()` gives the data transport size names (`NULL`, `BIT`, `BYTE/WORD/DWORD`, `INTEGER`, `DINTEGER`, `REAL`, `OCTET STRING`); other values print in hex. The `RespTransportSize*` constants are deprecated (values unchanged) in favour of `DataTransportSize*`.

### Added

- Package `server`: an in-memory S7 server for tests. It holds data blocks, inputs, outputs and markers (`RegisterDB`, `RegisterArea`, optionally read-only) and answers Setup Communication, Read Var and Write Var on ISO-on-TCP through go-cotp, with the item return codes, header errors and data transport sizes Siemens defines (as Wireshark's s7comm dissector lists them). `Serve`, `ListenAndServe`, `Close`, host-side `Read` and `Write`, `Config` with PDU size, connection limit, handshake and idle timeouts and an optional `*slog.Logger`. Other jobs and user data get error `0x8104`; an answer past the PDU gets `0x8500`; a PDU whose header cannot be read closes the connection.
- `wire` server-side codec: `ParseSetupCommRequest`, `EncodeSetupCommResponse`, `ParseReadVarRequest`, `ParseWriteVarRequest`, `EncodeReadVarResponse`, `ReadVarResultSize`, `EncodeWriteVarResponse`, `EncodeAckData`, types `VarSpec`, `WriteVarData`, `ReadVarResult`, `ErrMalformedRequest`, `AckDataHeaderSize` and the data transport sizes `DataTransportSizeByte`, `DataTransportSizeInt`, `DataTransportSizeDInt`, `DataTransportSizeReal`, `DataTransportSizeOctet`.
- Tests: the client against the server on loopback, item codes from hand-built PDUs, hostile sockets, goroutine leak checks. New fuzz targets: `FuzzHandle`, `FuzzParseReadVarRequest`, `FuzzParseWriteVarRequest`, `FuzzParseSetupCommRequest`.

---

## v0.9.0

**Date:** 2026-11-03
**Previous release:** v0.8.1

### Breaking changes

- Go 1.26 minimum (was 1.23). CI tests Go 1.26 and 1.27.
- `wire` request encoders return `([]byte, error)`: `EncodeS7Header`, `EncodeS7Any`, `EncodeS7AnyBit`, `EncodeReadVarRequest`, `EncodeReadVarBitRequest`, `EncodeWriteVarRequest`, `EncodeWriteVarBitRequest`, `EncodeSetupCommRequest`. A value that does not fit its wire field returns the new `wire.ErrOutOfRange`; before, it was truncated without notice.
- The client refuses, with `*ValidationError`, addresses it used to truncate: a DB number outside 0..65535 (for every area, not only DB), a start or bit byte offset past 2097151 (`wire.MaxS7AnyByteOffset`, the last byte a 24-bit S7ANY bit address reaches), a read or write that runs past that byte, a max PDU above 65535 and a port above 65535.

### Fixed

- A DB number above 65535 or an offset past the 24-bit S7ANY start address wrapped to a different address, so `WriteDB(65537, …)` wrote DB 1. Both are now refused.
- `ReadArea` and its helpers accepted a Read Var item that carried more bytes than requested. The extra bytes shifted every later chunk to the wrong offset in `Data`. Such an answer is now `protocol-error`.
- `ProbeRackSlots` and `Discover` panicked when `JitterMS` was `math.MaxInt`. Jitter now comes from `crypto/rand` and is capped at one hour.
- `wire.EncodeStartUploadRequest` built a garbage file name for a negative block number or one above 99999. It now returns `ErrOutOfRange`.
- `wire.BuildTSAP` wrapped a connection type above 255. It now returns an error.
- gosec G115 and G404: all 35 findings fixed in code, with no suppressions.

### Added

- `wire.ErrOutOfRange`, `wire.ValidateS7AnyAddress`, `wire.ValidateS7AnyBitAddress` and the limits `MaxS7AnyDBNumber`, `MaxS7AnyByteOffset`, `MaxS7AnyCount`, `MaxReadVarItems`, `MaxWriteVarBytes` and `MaxUploadBlockNumber`.
- Tests: a hostile-PLC chaos test (`e2e/hostile_test.go`) and boundary tests for every encoder. New fuzz targets: `FuzzEncodeS7Any`, `FuzzEncodeWriteVarRequest`, `FuzzParseSetupCommResponse`, `FuzzParseWriteVarResponse`, `FuzzParseStartUploadResponse`, `FuzzParseBlockResponses`, `FuzzSignedRoundTrip` and `FuzzEncodeString`.

### Changed

- Built on go-cotp v1.2.0 and go-tpkt v1.1.0. Code modernised with `go fix`.

---

## v0.8.1

**Date:** 2026-10-31
**Previous release:** v0.8.0

### Fixed

- `ProbeRackSlots` with `Strict` and no `Confirm` never confirmed a slot, so nothing was valid. It now defaults to `ConfirmAny`.
- Built on go-cotp v1.1.1, go-tpkt v1.0.2.

---

## v0.8.0

**Date:** 2026-10-30
**Previous release:** v0.7.5

### Breaking changes

- `wire.EncodeStartUploadRequest` now returns `([]byte, error)`. An unknown block type returns the new `wire.ErrUnknownBlockType` instead of requesting a DB, and `UploadBlock` returns `*ValidationError` for it without sending a request.

### Fixed

- `Identify` panicked on a 20- or 21-byte module ID SZL payload; such a payload is now reported as too short.

- `WithTimeout` and `RackSlotProbeRequest.Timeout` did not bound the S7 setup or the strict probe follow-up, so a peer that accepted COTP and then went silent blocked `Connect`, `Discover` and `ProbeRackSlots` until the caller's context ended. Such a probe now reports `timeout`.
- `UploadBlock` with `BlockSDB` requested the DB of the same number; it now requests the SDB. No independent peer has exercised this.
- The PDU reference counter could yield 0 after wrapping, which disabled response correlation for that request. 0 is now skipped.

### Dependencies

- `go-cotp` v1.0.4 → v1.1.0.

---

## v0.7.5

**Date:** 2026-07-30
**Previous release:** v0.7.4

## Summary

Patch release: bump go-cotp to v1.0.4 (pulls go-tpkt v1.0.1). No S7 protocol
or result-model changes.

## Changes

### Dependencies

- **go-cotp** — `v1.0.3` → **v1.0.4**
- **go-tpkt** (indirect) — `v1.0.0` → **v1.0.1**

### Unchanged

- No API, wire, or behavioural changes. Import path remains `github.com/otfabric/go-s7comm`.

---

## v0.7.4

**Date:** 2026-07-30
**Previous release:** v0.7.3

## Summary

Patch release: document logger and accurate context-cancel behaviour, add a thin
`slog` adapter, bump go-cotp to v1.0.3, root/`model` package docs, and raise
client test coverage. No S7 protocol or result-model changes.

## Changes

### Added

- **`client.NewSlogLogger`** — adapts `slog.Handler` to the existing printf-style `Logger` (`nil` handler → no-op).
- **OBSERVABILITY.md** — silent-by-default logging, sync callback cost, slog adapter; no metrics surface.
- **`doc.go`** (module root, `package s7comm`) — points pkg.go.dev / importers at `client`, `model`, and `wire`.
- **`model/doc.go`** — package overview for areas, addresses, device/connection info, and codec wrappers.

### Changed

- **Context docs** (README, ERRORS.md, API.md) — cancel without deadline is effective on dial/TSDU via go-cotp but typically aborts the session; `WithTimeout` bounds Connect, not later PDUs; document UploadBlock cleanup context.
- **`Logger` / `WithLogger` godoc** — nil default, printf-style args, synchronous request-path cost.
- **Connect logging** — `Error("Connect failed: %v", err)` so the error is formatted correctly.
- **README** — **Project structure** tree (packages + docs); replaces the late bullet-only package list.
- **README badges** — Added pkg.go.dev; normalized Go `1.23%2B` and Codecov link to `codecov.io/gh/...`.

### Dependencies

- **go-cotp** — `v1.0.2` → **v1.0.3** (docs-only upstream release).

### License & open-source hygiene

- **LICENSE** — Added root MIT license (`Copyright (c) 2026 OT Fabric`).
- **SPDX headers** — Added `// SPDX-License-Identifier: MIT` to all first-party `.go` files (build tags preserved on `interop/`).
- **README** — License section pointing at [LICENSE](./LICENSE).

### Build / tooling

- **Makefile** — exports `GOWORK=off`.
- **Tests** — `client` package coverage raised above 85% (ListBlocks/GetBlockInfo, probeS7, autoConnect, SZL edges, PDU-ref mismatch, range-probe mixed results).

### Unchanged

- No change to `ReadResult` / `ReadStatus`, wire codecs, or cancel implementation (docs corrected to match go-cotp behaviour).

---

## v0.7.3

**Date:** 2026-07-20
**Previous release:** v0.7.2

### Summary

- **Docs**: New [ERRORS.md](ERRORS.md) as the canonical guide for outcome models (`ReadResult` / `ReadStatus`), client sentinels (`ErrNotConnected`, `ValidationError`, …), wire `S7Error` / framing errors, detection patterns, and the CLI exit-code contract. [API.md](API.md) refreshed for v0.7.2+ (bit API, `UnsupportedSyntaxError`, wire sentinels) and points to ERRORS.md for semantics. [README.md](README.md) links API / ERRORS / RELEASE and keeps a short error summary.
- **Dependencies**: Upgrade [go-cotp](https://github.com/otfabric/go-cotp) from `v1.0.0-rc.1` to **v1.0.2** (stable). No public API changes in go-s7comm.

### Breaking changes

- None (docs + dependency bump).

---

## v0.7.2

**Date:** 2026-07-18
**Previous release:** v0.7.1

### Summary

- **wire**: Harden Read Var parsing for non-success items that declare a meaningful nonzero transport and payload. Snap7-style rejects with transport size `0x00` remain header-only (rawLength is preserved but not interpreted as payload length), so address-out-of-range replies keep surfacing as item return codes. Rejected items with a nonzero known/unknown transport and nonzero length strictly validate/skip the declared payload so multi-item responses stay aligned.

### Breaking changes

- None. Snap7 out-of-range / transport-`0x00` rejection handling is preserved; only rejected items with a meaningful declared payload become stricter.

---

## v0.7.1

**Date:** 2026-07-17
**Previous release:** v0.7.0

### Summary

- **Native bit API**: Public `model.BitAddress` plus `client.ReadBit` / `WriteBit` / `ReadDBBit` / `WriteDBBit` using S7 BIT transport (not byte read-modify-write). Wire helpers: `S7AnyBitAddress`, `EncodeS7AnyBit`, `EncodeReadVarBitRequest`, `EncodeWriteVarBitRequest`, `DecodeAsBit`. Existing byte `EncodeS7Any` / ReadArea / WriteArea APIs unchanged. Interop `HasBit` steps use the public bit API.

### Breaking changes

- None (additive).

---

## v0.7.0

**Date:** 2026-07-17
**Previous release:** v0.6.3

## Summary

- **go-cotp TP0 service**: Live client paths use [go-cotp](https://github.com/otfabric/go-cotp) `v1.0.0-rc.1` (`cotp.Connect` / `ReadTSDU` / `WriteTSDU`). S7 PDUs are exchanged as complete TSDUs; TPKT framing and COTP CR/CC/DT segmentation are owned by go-cotp.
- **Removed `transport` package**: Deleted the local TCP/TPKT wrapper. The client dials TCP and completes the TP0 handshake via go-cotp directly (dial helpers live in `client`).
- **Dependencies**: Direct module dependency is `github.com/otfabric/go-cotp` only. `github.com/otfabric/go-tpkt` is transitive via go-cotp (no production or test imports of go-tpkt in this module).
- **wire**: Replaced `InspectFrame` with `InspectTPDU` (COTP TPDU payload, no TPKT header). Removed obsolete COTP encode helpers from the wire surface/docs (`EncodeCOTPCR` / `EncodeCOTPDT`); COTP framing is owned by go-cotp. Non-success Read Var items with transport size `0x00` (Snap7 address faults) parse without error so callers see the item return code.
- **Interop**: New `interop/` suite (`//go:build interop`) runs the full [snap7-interop](https://github.com/otfabric/snap7-interop) v0.1.0 canonical fixture matrix (15 fixtures) against both published servers (native Snap7 and pure-Python) on host ports 1102/2102, rack/slot 0/2. Vendored compiled fixtures under `interop/testdata/fixtures/`. `make interop` / CI workflow `.github/workflows/interop.yml` on every push and PR (pinned GHCR image digests).
- **Docs**: README and API.md aligned with the TSDU-based stack, package layout (no `transport`), tables of contents, interop usage, and v0.7.0.

## Breaking changes

- Package `github.com/otfabric/go-s7comm/transport` removed. Use go-cotp directly for custom TP0 sessions; the high-level `client` package already does.
- `wire.InspectFrame` replaced by `wire.InspectTPDU` (input is a COTP TPDU, not a full TPKT frame). `FrameSummary.TPKTLength` renamed to `TPDULength`.

---

## v0.6.3

**Date:** 2026-03-24
**Previous release:** v0.6.2

## Summary

- **Module rename**: Module path changed from `github.com/otfabric/s7comm` to `github.com/otfabric/go-s7comm` to align with the `go-` prefix naming convention used across otfabric Go libraries (e.g. go-tpkt, go-cotp).
- **Minimum Go version**: Raised from 1.22 to **1.23** in `go.mod`.
- **CI workflow**: Replaced single `test.yml` with dedicated `ci.yml` that calls the shared reusable workflow `otfabric/.github/.github/workflows/go-ci.yml@v2`. Test matrix covers Go 1.23–1.26 on ubuntu and Windows; coverage uploads to Codecov.
- **Release workflow**: New `release.yml` calls the shared reusable workflow `otfabric/.github/.github/workflows/go-package-release.yml@v2` with `workflow_dispatch` for manual patch/minor/major bumps.

## Breaking changes

- **Import path**: All consumers must update their imports from `github.com/otfabric/s7comm/...` to `github.com/otfabric/go-s7comm/...`.

---

## v0.6.2

**Date:** 2026-03-13
**Previous release:** v0.6.1

## Summary

- **Parameter-level error codes**: `wire.ParamErrorFromParam` and `wire.ParamErrorCodeString` for 16-bit S7 parameter error codes; `wire.NewS7ErrorWithParam` uses the param section when present so responses report clearer messages (e.g. "block not found", "invalid request length"). Client and handshake use it when header error and param are available.
- **Response transport sizes**: Extended to DATE, TOD, TIME, S5TIME, DT (9–12, 15), COUNTER/TIMER (28, 29), and IEC counter/timer (30, 31), HS counter (32). `NormalizeResponseDataLength` handles all; `ResponseTransportSize` constants and `String()` for diagnostics.
- **Memory areas**: `AreaDataRecord` (0x01), `AreaS7200AO` (0x07), `AreaIECCounter200` (30), `AreaIECTimer200` (31); `ValidateArea` accepts them.
- **Diagnostic string helpers**: `wire.FunctionCodeString(code)` (e.g. "Read Var", "Upload"), `wire.AreaString(area)` (e.g. "I", "DB", "M"), `wire.SyntaxIDString(syntax)` (e.g. "S7ANY", "DBREAD"), `wire.ErrClassString(class)` (e.g. "Access error"); `ResponseTransportSize.String()` for item-level logging.
- **SZL ID catalog**: `wire.SZLIDString(id)` and expanded `szlIDNames` for diagnostics and logging.
- **Param error and SZL maps**: More 16-bit parameter error codes (D003–D00B, D016–D017, D043–D04A, D061–D063, D081–D082, D0A1–D0AE, D0C1–D0C2, D250–D252, D2A1–D2A4, D401–D402, D601–D602) and additional SZL IDs in the name maps.

## Breaking changes

- None.

---
## v0.6.0

**Date:** 2026-03-13
**Previous release:** v0.5.1

## Summary

- **ReadResult API**: Field `Error` renamed to `Message` (human-readable only; not stable API). Added `Success()` (same as `OK()`). Documented `Status` as canonical outcome, `Err()` as convenience adapter, and `Cause` as optional/non-stable.
- **Package docs**: Outcome models (Strict / Structured / Best-effort) and canonical read pattern (`err` then `res.Err()` then `res.Data`). Stable sentinels: `ErrNotConnected`, `ErrRequestExceedsPDU`, `PDURefMismatchError`, `ValidationError`, `ReadStatus`; `ErrProtocolFailure` documented as advanced/diagnostic.
- **Connect reconnect**: Dial and handshake the new connection first; existing session is replaced only after the new handshake succeeds. Failed reconnect no longer drops a healthy session.
- **ValidationError everywhere**: All caller-input validation now returns `*ValidationError`: `Connect` (port, timeout, max PDU, rack/slot), `UploadBlock`, `GetBlockInfo`, `Discover` (rack/slot, jitter, maxAttempts), `streamCIDR`/`expandCIDR` (CIDR validation). Use `errors.As(err, &ValidationError{})` to detect.
- **Handshake protocol errors**: COTP/S7 decode and shape failures in `performCOTPConnect` and `performS7Setup` wrap `ErrProtocolFailure`; setup PDU ref mismatch returns `PDURefMismatchError`.
- **Request validation**: `CompareReadRequest`: timeout ≥ 0, each candidate rack/slot validated; zero candidates allowed. `RackSlotProbeRequest`: non-empty address, port 0..65535, rack 0..7, slot 0..31 (and min ≤ max).
- **GetBlockInfo**: Documented contract: transport/protocol failure → `(nil, err)`; parse failure after transport success → partial `BlockInfo` (Type, Number) plus `err`.
- **Context cancellation**: README and transport docs note that cancellation is strongly effective only when the context has a deadline.
- **Discover**: README recommends conservative CIDR ranges (e.g. `/24` or smaller) in OT environments.
- **UploadBlock**: End-upload cleanup timeout reduced from 2s to 500ms. Documented: best-effort cleanup before return may add a short delay; cleanup errors not returned.
- **WriteArea**: Documented that the number of bytes written is `len(data)`; `addr.Size` is ignored.
- **UploadBlock tests**: Empty payload error, protocol failure on chunk (no retry), cleanup failure does not change result, context deadline returns promptly.
- **Method docs**: Best-effort first sentence for `Identify`, `GetBlockInfo`, `ListAllBlocks`, `ReadDiagBuffer`; use-case sentence for `CompareRead`.

## Breaking changes

- **ReadResult**: Field `Error` renamed to `Message`. Callers that read or set `result.Error` must switch to `result.Message`.

---
## v0.5.1

**Date:** 2026-03-13
**Previous release:** v0.5.0

## Summary

- **Test coverage**: Raised from ~32% to **≥75%** (patch release focused on tests and one small client fix).
- **model**: Added tests for all `Decode*`/`Encode*` (Byte, Int, DInt, Real, Bool, Word, DWord, etc.), short-buffer behaviour, and full `Area`/`BlockType`/`BlockLang` `String()` branches.
- **wire**: New or extended tests for setup (Encode/Parse SetupComm), errors (`S7Error`, `NewS7Error`, `ReturnCodeError`), SZL (Encode/Parse, error paths), block list (EncodeBlockListRequest, ParseBlockListResponse), upload (EncodeStartUploadRequest, EncodeUploadRequest, EncodeEndUploadRequest, ParseStartUploadResponse invalid), read/write (EncodeWriteVarRequest, ParseWriteVarResponse branches), and S7 header (ParseS7Header ack, too short, payload length error).
- **transport**: Tests for Send, SendContext, Close, LocalAddr, RemoteAddr, SetTracer; SendContext/ReceiveContext with cancelled context; real TCP for addr and close.
- **client**: Fake TCP server tests for Connect, ReadDB/ReadInputs/ReadMerkers/WriteDB, Identify, GetCPUState, GetProtectionLevel, ReadDiagBuffer, ProbeReadableRanges (with Repeat), and rate limit. Standalone tests for ReadArea outcomes: empty, rejected, short-read, protocol error, zero items; not-connected and context-cancelled. CompareRead tests (two candidates, same/different data). Probe tests: setup-only (non-strict), strict with SZL, strict with CPU state. Options tests (WithTSAP, WithAutoRackSlot, WithRateLimit, WithLogger, WithMaxPDU). Discover (options, expandCIDR /31). Read/write error-path tests (not connected, context cancelled).
- **Client fix**: `sendReceive` now checks for nil connection and returns `errors.New("not connected")` instead of panicking when the client is not connected.

## Breaking changes

- None.

---
## v0.5.0

**Date:** 2026-03-13
**Previous release:** v0.4.0

## Summary

- **Adopt go-tpkt and go-cotp**: TPKT framing and COTP encode/decode now use the shared libraries [github.com/otfabric/go-tpkt](https://github.com/otfabric/go-tpkt) and [github.com/otfabric/go-cotp](https://github.com/otfabric/go-cotp). Transport layer uses `tpkt.Reader`/`tpkt.Writer`; Send/Receive operate on TPDU payload (e.g. COTP bytes) with TPKT applied internally. Wire package exposes `EncodeCOTPCR` and `EncodeCOTPDT` (using go-cotp); decoding uses `cotp.Decode` from go-cotp. `InspectFrame` uses `tpkt.Parse` and `cotp.Decode`.
- **go-cotp v0.1.2**: Dependency updated to [go-cotp v0.1.2](https://github.com/otfabric/go-cotp/releases/tag/v0.1.2) (detection parity, error semantics, doc fixes).
- **API.md improvements**: Transport invariant documented (Receive returns one complete COTP TPDU; no raw S7). Wire section clarifies that `EncodeCOTPCR`/`EncodeCOTPDT` return COTP payload only and must be sent via transport.Send without double TPKT framing. Added CLI contract note: when exit code is driven by top-level error vs ReadResult.Status, default treatment of short/empty-read as failure, and recommended behavior for `--strict-read` / `--allow-short`.
- **CI and tooling**: Single workflow `test.yml` replaces ci.yml and release.yml. Test job runs on ubuntu and Windows with Go 1.25.x (vet, test, mod verify); coverage job uploads to Codecov and artifacts; lint job runs staticcheck and golangci-lint. Releases are done manually. README badges aligned (Go, License, Go Report Card, CI, Codecov, Release). `.golangci.yml` updated to config version `"2"` for golangci-lint v2 compatibility.

## Breaking changes

- **wire**: Removed `EncodeTPKT`, `ParseTPKT`, `EncodeCOTPData`, `ParseCOTP`, and the old `COTP`/`TPKT` types. Use `wire.EncodeCOTPCR` / `wire.EncodeCOTPDT` (return `([]byte, error)`), and `cotp.Decode` for parsing. Use `tpkt.Encode`/`tpkt.Parse`/`tpkt.Decode` from go-tpkt when building or parsing TPKT frames.
- **transport**: `Send` now expects TPDU payload (e.g. COTP bytes); it writes one TPKT frame. `Receive` returns the TPKT payload only (no longer the full TPKT frame bytes). Callers that previously built full TPKT frames and passed them to `Send` must now pass only the inner payload.

---
## v0.4.0

**Date:** 2026-03-13
**Previous release:** v0.3.1

## Summary

**Phase 1 – Read result model**

- **Rich read result model**: Read operations now return `*ReadResult` instead of `([]byte, error)`. `ReadResult` includes `Status` (success, short-read, empty-read, rejected, timeout, transport-error, protocol-error), `RequestedLength`, `ReturnedLength`, `Data`, `Warnings`, `Error`, and optional protocol detail (`ItemStatus`, `ReturnCode`).
- **Explicit classification**: Empty reads and short reads are never reported as success. Use `result.OK()` for success, `result.Err()` for a failed read outcome, and `result.Data` for the payload.
- **Read API change**: `ReadArea`, `ReadDB`, `ReadInputs`, `ReadOutputs`, and `ReadMerkers` now return `(*ReadResult, error)`. The second return value is reserved for connection/setup failures; read outcome (including rejection or short/empty) is in `result.Status`.
- **Helpers**: `ReadResult.OK()` and `ReadResult.Err()` for simple checks; `ReadOutcomeError` type for error wrapping.

**Phase 2 – Range scan**

- **ProbeReadableRanges**: `(c *Client) ProbeReadableRanges(ctx, req)` scans an area over [Start, End) by Step, one read of ProbeSize bytes per offset. Client must be connected. Returns `RangeProbeResult` with `Spans` (consolidated adjacent same-status ranges), `Probes` (raw per-offset observations), and `Summary` (ReadableSpans, EmptySpans, FailedSpans, InconclusiveSpans).
- **Options**: Retries (mixed outcomes → Inconclusive), Repeat + Interval (Stable, AllZero heuristics), Parallelism. Read-only.

**Phase 3 – Compare read**

- **CompareRead**: Package-level `CompareRead(ctx, req)` runs the same read for each rack/slot in `Candidates` (new connection per candidate). Returns `CompareReadResult` with `ByCandidate` (one `ReadResult` per candidate) and `RackSlotInsensitive` (true when all succeeded with identical data).
- **RackSlot** type for candidate list.

## Breaking changes

- **Read methods**: All read methods now return `(*ReadResult, error)` instead of `([]byte, error)`. Callers must use `result, err := c.ReadDB(...)`; check `err` for connection failure; then check `result.OK()` or `result.Err()` and use `result.Data` for the payload.

---
## v0.3.1

**Date:** 2026-03-13
**Previous release:** v0.2.1

## Summary

- **Strict rack/slot probe mode**: `Strict: true` on `RackSlotProbeRequest` restricts "valid" to candidates that complete both S7 setup and a benign follow-up query (`valid-query`). Without strict, any setup success (`setup-only`, `valid-connect`, or `valid-query`) is valid.
- **Confirmation strategies**: When strict, follow-up is configurable via `Confirm`: `szl` (SZL module ID), `cpu-state` (SZL CPU state), or `any` (try SZL, then CPU state, then protection). Default when `Strict` is true is `ConfirmAny`.
- **New probe types**: `ProbeStage` (tcp, cotp, setup, query), `ProbeStatus` (unreachable, tcp-only, cotp-only, setup-only, valid-connect, valid-query, rejected, timeout, flaky), `ConfirmationKind`, and `Confidence`.
- **Extended `RackSlotCandidate`**: Each candidate now reports `Stage`, `Status`, `ConfirmedBy`, `Confidence`, and explicitly **`S7SetupOK`** (setup succeeded) and **`SZLQueryOK`** (follow-up query succeeded). Redundant legacy fields `ReachableTCP`, `ReachableCOTP`, `Classification` and legacy `Class*` constants were removed; use `Status` and the new fields instead.
- **Result summary**: `RackSlotProbeResult` includes `SetupAccepted`, `ConfirmedByQuery`, `TCPOnly`, and `Flaky`. In strict mode only `valid-query` candidates appear in `Valid`.
- **Breaking**: Code that relied on `Class*` constants or on `ReachableTCP`/`ReachableCOTP`/`Classification` must switch to `Status`, `S7SetupOK`, and `SZLQueryOK`.

---
## v0.2.1

**Date:** 2026-03-13
**Previous release:** v0.2.0

## Summary

- Fix wrong package namespace.
- Fix linting errors.

---

## v0.2.0

**Date:** 2026-03-13
**Previous release:** v0.1.0

## Summary

- Added host-oriented rack/slot probe API (`ProbeRackSlots`) as a first-class public function in the `client` package.
- New types: `RackSlotProbeRequest`, `RackSlotCandidate`, `RackSlotProbeResult` covering the full connection classification model from TCP reachability through S7 setup success.
- Each candidate is classified as `valid-query`, `valid-connect`, `cotp-failed`, `tcp-only`, `unreachable`, or `rejected`, giving operators precise visibility into which protocol stage succeeded or failed.
- Probe supports bounded parallelism, configurable rack/slot ranges, per-attempt delays, stop-on-first mode, and optional manual TSAP override.
- An optional benign SZL query (SZL 0x0011) is attempted on successful candidates to elevate confidence from `valid-connect` to `valid-query`.
- All probe logic is non-destructive: only connection and setup traffic, plus a read-only SZL request where possible.
- Exit semantics and JSON/table output are documented for `s7commctl probe rackslot` CLI consumers.

---

## v0.1.0

**Date:** 2026-03-13
**Previous release:** v0.0.0

## Summary

- Initial public release of the S7 communication library for Go, with a modular package layout: `client`, `model`, `transport`, and `wire`.
- Added end-to-end S7 client flows for connect/setup, memory read/write operations, device discovery, SZL-based identification/diagnostics, and block upload/listing support.
- Included low-level protocol encoding/decoding for TPKT, COTP, S7 headers, and key PDU message families.
- Expanded and hardened tests around protocol parsing and edge cases, including connection lifecycle cleanup, discovery boundary handling, enum/string behavior, and model encoding safety.
- Fixed reliability issues discovered during review:
	- connection references are now cleared after close/failed handshake paths;
	- defensive bounds handling for string encoding;
	- safe negative-index handling in boolean decoding.
- Added contributor tooling and automation:
	- self-documented Makefile targets for test, coverage, lint, vet, and formatting;
	- GitHub Actions CI workflow (test/lint/coverage);
	- manual release workflow with semantic bumping and GitHub Release creation.

## Known limitations

- Integration coverage is currently strongest for protocol/unit tests; broader multi-model PLC interoperability validation remains in progress.
- Public API documentation is still concise and will be expanded with additional practical recipes (error handling, retry/rate-limit tuning, and block/SZL workflows).
- Transport and wire package coverage can be increased further with more fixture-based table tests for malformed and vendor-variant frames.

---
