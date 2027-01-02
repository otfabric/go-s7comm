# Release notes of plus

The tags of this module are `plus/vX.Y.Z`. It has its own version, independent of go-s7comm's.

## v0.2.0

**Date:** not released
**Previous release:** v0.1.2

Tags, structures, `DTL` and arrays of any kind are read by name, there is a function for polling, the CPU can send values when they change, and names and types can come from generated code. What compiles with v0.1.2 compiles with this version, but for a `plus.Result{v, err}` without the names of its fields ([below](#what-may-look-different)).

It still only reads. Nothing is hardware verified yet: [Compatibility](README.md#compatibility) has the level of each function.

### Added

- **Tags of the inputs, the outputs and the bit memory:** `program.Variable("bit memory.Alarm")`. They have the same rules as variables of a data block: exact types, an outcome for each, and `ErrStale` by the check after the values. When a data block has the name of an area, the name means the block, and the tags of that area cannot be read. Counters and timers stay `ErrUnsupported`: we found no source that says how their values travel. [The evidence](README.md#tags-of-the-areas): a simulator, and reports of four CPUs.
- **Structures, user-defined types, `DTL`, and arrays of every elementary type and of structures, also with more dimensions.** `Read` asks for their members and elements and puts the values together: a `plus.Structure`, a `time.Time`, a slice, or slices of slices. `Variable.Parts` has the parts, and `Variable.Dimensions` the dimensions. **The parts are not of one moment,** and a variable has 4,096 at most. When one has no value, the variable has none, and the error names it. Tried with simulators, but for `DTL`: no reference server has one. [What to know](README.md#structures-dtl-and-arrays).
- **The elements of an array that the CPU refuses as a whole.** `Read` asks for them once, in the same call, and `Result.Parts` says so. When no value of the call is good, it asks for the access level first, and not for the elements at `AccessNone`.
- **`Session.Poll`:** chosen variables, an interval, and a function that gets each round. One round at a time, no catching up, a time limit for each round, no goroutine, and no reconnecting. The session is open after that limit, unless the CPU did not even take the request: look at `Session.Err`. It takes the place of the example `poll`. A program that copied that one can keep it.
- **`Session.Subscribe`** asks the CPU to look at up to about 40 variables, of data blocks or tags, in every cycle, and to send those that changed. `Subscription.Next` waits for the next `Update`, the first of which has every variable. [How to use it, and what you can rely on](README.md#subscribing).
- **Every value is checked before `Next` gives it,** as `Read` does it: the CPU is asked for the names and types of the variables after the value has come. When one of them differs, the subscription ends with `ErrStale`, and the value is not given.
- **What is missing is told:** `Update.Missed` counts the notifications that the CPU left out, and `Update.Dropped` the older values that a slow program lost. The queue has a limit, and the newest value of each variable stays in it. `LostError` says how many changes, and how many gaps, were not given when the subscription ended. A full queue takes 16 MiB at most.
- **`Subscription.Close`** has the CPU delete the subscription, and returns an error when the CPU did not confirm it. Such a subscription counts for the limit of 16 in a session. When another request holds the session for longer than `Config.CloseTimeout`, the deletion is sent after it. `ErrSubscriptionClosed` is what `Next` returns after it.

- **Generated code for the names of a TIA Portal project.** Package `plus/gen` writes a Go file from an export, with a name and a Go type for each data block, member and tag, and package `plus/typed` binds these to what `Browse` found: `typed.Bind`, then `Bound.Read`, `Bound.Poll` and `Bound.Subscribe`, and `From` for a value with its type. Structures and user-defined types are Go structures. `Bind` compares names, data types, limits, lengths and the number of the data block, and every member of a structure; what differs, and what cannot be compared, is an error with both sides. **That the names fit does not show that the CPU runs the project.** What has no name is listed with the reason. [How to use it, and what is not noticed](README.md#by-the-names-of-a-tia-portal-project). Simulator verified, and no CPU was tried: [the evidence](README.md#evidence-for-generated-code).

### Changed

- **The module needs go-s7comm now,** v0.34.0 or later: `plus/gen` uses its package `project`. Packages `plus` and `plus/typed`, which a program with generated code uses, import nothing of it. The versions stay independent.
- **`Read` needs fewer requests for more than one data block.** It asks for the types of up to 20 blocks together. One variable of each of 20 blocks takes 42 requests and not 61, or 23 and not 42 when they have one type. The check is the same: every answer comes after the values. When the CPU refuses the types together, each is asked for alone, as before.

### What to know before you use a subscription

- **The check takes requests and time:** for the name of each data block in an update, for the types of up to 20 of them together, and for each type, one after the other, and the update comes that many round trips later. With a value that changes in every cycle that is nearly as much as polling. [The numbers](README.md#what-an-update-costs).
- **Structures, `DTL` and the other variables that are read by their parts** give `ErrUnsupported`. Subscribe to `Variable.Parts`, or to some of them: they come one by one, and two that belong together may come in two updates. An array that the CPU refuses as a whole has the refusal; its elements are not asked for.
- **The check has the limits of the one of `Read`,** and after a change with the same names and types it is not known what a CPU sends for a subscription that was there before. [What is still true](README.md#when-the-program-changes-during-a-subscription).
- **No CPU was tried with it.** Two simulators were, which share sources. Recorded are two requests, a deletion and three notifications, by the word of the project that published them, and some of them come from PLCSIM, a simulator of Siemens. Others report subscriptions with CPUs, to a tag of the bit memory too. [Each part with its evidence](README.md#evidence-for-subscriptions).
- **With an S7-1200 it may fail.** No source says which ids its subscriptions have. With one that is not like those recorded, `Subscribe` gives `ErrProtocol` and deletes nothing. [What to know](README.md#subscribing).
- **It creates an object in the CPU,** inside the session, and deletes that one only. The module still writes no value, has no login, and has no subscriptions of alarms.

### What may look different

- **`Program.Variable` gives a variable where it gave `ErrUnsupported`:** for a tag, a structure, a `DTL` and the other arrays. A program that relied on that error to find single values has to look at `Variable.Parts` and `Variable.Array`.
- **A refused array takes more requests.** v0.1.2 gave the refusal. Now `Read` asks for the access level, when nothing else is good, and then for the elements. When these are refused too, the error has both refusals.
- **`Result` has a third field, `Parts`.** `plus.Result{v, err}` without the names of the fields does not compile any more. We know of no program that makes a `Result` in this way; with the names it compiles.
- **The text in the debug log for a notification that nobody asked for** has the id of its subscription.

### Internal

- Internal only: the encoder for a write of one value, the decoder for its reply, and the checksum of a name. Only tests use them, and the module still reads only. A test holds that.

### Tests

- The recorded octets: the request of S7CommPlusDriver but for its credit, the one of TIA Portal but for its kind and mode, the deletion, and the notifications. The 235 notifications of s7commplus-lean.
- On virtual time, against a CPU that the tests imitate: gaps, a number that goes back, a variable that was not asked for, a count that is too large, floods, a slow program, changed programs, tags, variables that have parts, and every way to end. Two fuzz targets.
- `make plus-interop` and `make plus-harness`: first values, changes, errors, a changed program and deletion against s7commplus-python; first values and deletion against the Java server, tags included. Every value is compared with what `Read` gave.

- Generated code: every public export in this repository gives code that compiles, with the names and Go types of package `gen` of go-s7comm; hostile names, limits and a fuzz target. `Bind` against a CPU that the tests imitate, made from the project with one difference each. Both servers with the names of kept code, and the recorded types of one data block against its public source.

## v0.1.2

**Date:** 2027-01-02
**Previous release:** v0.1.1

A CPU that refuses to give a single type is browsed and read now. The API is the same.

S7commPlus is a read-only Go client for modern Siemens PLCs, tested against reference implementations and recorded protocol traffic. We welcome community contributions to extend our hardware and firmware compatibility coverage.

**The label "experimental" is gone.** It said that the module was not tested with a physical CPU, which is still so, and it sounded like an unfinished module. [Compatibility](README.md#compatibility) says it in its place, for each CPU and each function: hardware verified, recorded traffic verified, simulator verified, not yet verified or unsupported. Nothing is hardware verified yet.

**It reads only, in this version.** That is where it began, and no limit of the protocol. Login with your own password and writes of process values are [planned](../docs/ROADMAP.md#m2-s7commplus), each after a decision of its own.

### Fixed

- **`Browse` and `Read` work with a CPU that gives its types only together.** They ask for a type by its id, as before. When the CPU refuses that, they ask for all types in one reply, once in a call, and then by its id for each type that is not in it. The session remembers that the CPU gives them together. The recorded replies of a CPU answer that second request, and none answers the first, so a CPU that refuses the first one is possible; the one that is known to do so is a simulator, the Java server of monindo. `Read` does the same with a data block, whose name it compares. [The README](README.md#one-type-or-all-of-them) has the evidence and the limits.
- **An array of texts that the CPU gives with a length of 2, or 4 for WString, and a size of 0** was shown with the length 0. It has an `Err` now, like every other length with a size of 0. Only the Java server is known to send that.

### What may look different

- **A CPU that answers for single types gets the same requests,** but the types of the data blocks come before those of the areas. Only when it refuses the first type are there two more, whatever the size of the program: for the access level, and for all types. In `Read` a third is possible, for the list of the blocks.
- **No type is lost that v0.1.1 gave.** A CPU that gives some types by their ids and refuses others, of which none is known, gives the same ones and those of the reply for all. That reply may be refused, unreadable or over its limit of 16 MiB: the session goes on.
- **That reply takes its time.** A `ctx` that was just long enough for a CPU that refuses its first type can end in it. Two CPUs took 0.2 and 1.4 s for 25,000 octets, a contributor of s7commplus-python [reports](https://github.com/gijzelaerr/s7commplus-python/issues/330). At those speeds the largest reply that is used, 16 MiB, takes 2 and 15 minutes.
- **A CPU that refuses a single type, and hangs up on the request for all types or does not answer it, gives no `Program` now.** v0.1.1 did not send that request: it gave a `Program` in which the types have errors, and the session went on. None is known that does this.
- **The access level can be asked for earlier:** after the first refused type or block, and not only when nothing else came. After a refusal at `AccessNone` nothing is asked in another way, and the errors are the same.
- **When `ctx` or the session ends during that earlier request, `Browse` gives no `Program`,** and `Read` no results, as when they end at any other request before the last one.
- **A reply with all types may have 16 MiB.** From such a CPU every `Read` takes all types of the program, so poll it with a long interval or not at all. A larger one is read and dropped, and the session does not ask for it again, also when `ctx` ended meanwhile, and also not after the download of a smaller program: open a new session for that. **With more than 64 MiB it ends the session** with `ErrLimit`, whether a call waits for it or not, so that a reply without an end is not read for ever.
- **`Close` does not wait for a reply that is being dropped.** It closes the connection then, without asking the CPU to delete the session.

### Documentation

- The compatibility matrix. The command `plus-report` has the new wording too: it still says that it is not for a controller in production.
- What is known of whole arrays, with the sources: one recorded, others reported, and one server that refuses them. `Read` asks for them as before.
- The Java server of monindo as a second simulator, and what it does not show: it names HarpoS7 and s7commplus-python as sources, and no CPU was tried with it.

### Tests

- **With the two servers of s7comm-interop, over TLS,** by hand on 2027-01-02, with its nine fixtures for S7comm-plus. Both are simulators and share sources, and neither is evidence of what a CPU does.
  - **Java server of monindo** (0.2.2): session, scalars, types by number and the access level pass. Three fixtures do not: a whole array, which the server refuses; arrays of texts, whose lengths it gives in another form than the recorded CPUs; and tags of areas, which this module lists and does not read.
  - **s7commplus-python** (0.11.0): session, recorded structures, other blocks and types by number pass. Two do not: a Char, which this server gives as a Byte, and the fixture for refused access, since this server refuses nothing.
  - [The README](README.md) has each of these. None was worked around for a server.
- 32 bits: the tests run on 386 in every pull request.

---

## v0.1.1

**Date:** 2027-01-01
**Previous release:** v0.1.0

Corrections of the command `plus-report`. The module itself is as in v0.1.0, and is still experimental, not ready for production and never tested with a real CPU.

### If you have a report of v0.1.0, or make one

The output of `plus-report` is meant to be posted in a public issue, and v0.1.0 promised more than it kept. Before you post one, look at this:

- **The line `CPU:`** has the text with which the CPU names itself, as it came. In the public recordings that is an order number and a firmware version, but nothing keeps a CPU from putting a name or a serial number in it. Leave only the order number and the firmware.
- **A message about a wrong option** repeats the option or its value. With a mistake in the call that can be the name or address of your CPU. Do not post it.
- **`context deadline exceeded` or `context canceled`** in a line says that the command was ended early. v0.1.0 could end with 0 all the same. Say in the report that it is not complete.

If you have posted such a text already, edit the issue. That does not remove it from its history.

### Fixed

- `plus-report` prints the order number and the firmware version when the text of the CPU has exactly the known form. Otherwise it says that the text was left out.
- An option that is not known, or a value that it cannot take, gives one fixed sentence that repeats nothing.
- After `-timeout` or Ctrl-C the report says so and the command ends with 1, also when the CPU had given its lists by then.

---

## v0.1.0

**Date:** 2027-01-01

**Experimental, and not ready for production.** The first version of S7commPlus for S7-1200 and S7-1500 CPUs: a session over TLS, browsing in it, reading values by name, and the access level that the CPU advertises. Its API and behaviour may change in any version.

**It was never tested with a real CPU.** It is released so that it can be. Nobody should take it for ready for production before that has been done, and a CPU in production is not the place to try it.

**If you have a CPU that you may use for a test, please report what happened,** whatever it was: [what to run, what to send and what not](https://github.com/otfabric/go-s7comm/blob/plus/v0.1.0/plus/README.md#reports-from-a-controller), and [the form](https://github.com/otfabric/go-s7comm/issues/new?template=plus-controller-report.yml). Only a CPU that is not in production and controls nothing.

```sh
go get github.com/otfabric/go-s7comm/plus@v0.1.0
```

It needs Go 1.26, and nothing of go-s7comm: its version is its own, and the classic client does not change with it.

### What it does not do

- **It writes nothing.** No request that it can send changes the program or a value. To complete a session it sends one request of the kind that can also write, `SetMultiVariables`: once, to the session itself. Tests hold it to that.
- **It does not log in.** There is no field or option for a password. A CPU with the access level "No access" gives `ErrAuthenticationRequired`.
- **It falls back to nothing.** When a CPU does not start TLS, or wants a session key, `Dial` fails with an error that says so. It tries no other kind of session, and no classic S7comm.
- **It accepts no certificate by default.** `Config` needs the certificate authority of the project or a pinned digest. `InsecureAcceptAnyCertificate` switches the check off, with a warning in the log.

### Added

- `Dial` and `Open`: COTP connect, the start of TLS, the handshake, creation and setup of the session.
- `Session`: `Info`, `Done`, `Err` and `Close`.
- `Session.Browse`: the names, types and settings of data blocks and of the tags in the areas, and the names of the other blocks. What the CPU refuses or this module does not understand is in the result, with the reason in `Err`.
- `Program.Variable` and `Session.Read`: values of data blocks by name, several in one call, with a value or an error for each. `Value` gives one as its Go type. The type in the reply has to be that of the variable; nothing is converted. After the values, `Read` compares the names and types with those that `Browse` found, and drops a value whose variable is not the same any more (`ErrStale`): a best-effort consistency check.
- `Session.Access`: the access level that the CPU advertises for the session, as `AccessFull`, `AccessRead`, `AccessHMI`, `AccessNone`, or `AccessUnknown` with the number for any other one, 0 included. `ErrNoAccessLevel` when the CPU does not say. It is apart from `Info`, which is about the connection.
- `ErrAuthenticationRequired`, from `Browse` and `Read`, when the CPU refused, gave no good type or value beside it, and advertises `AccessNone`. It is beside the `RefusedError` of each refused item, takes the place of no other error, and results come with it.
- `Program.ListedBlocks` and `Program.ListedTags`: whether the CPU listed none, a part of what was asked for is refused or not understood, with each part, or all that it listed is there. `ErrEmptyProgram` from `Browse` when it lists no block and shows no tag.
- A command that prints what a report from a controller needs, without names, addresses and values: `go run github.com/otfabric/go-s7comm/plus/cmd/plus-report@v0.1.0`. It needs `-address`, and `-ca` or `-pin`, and only reads.
- An example of polling, `poll` in `example_poll_test.go`: rounds of `Read` at an interval, one at a time, with those that were left out counted. It is code to copy, and no function of the module. The README has what a round costs.
- An example that reads by the names of a TIA Portal project, in `examples/project`: it compares the names, data types, limits and lengths with what `Browse` found, and says so when not enough is known to compare. It is a module of its own that is not released, and code to copy.
- The names of the data types are those that package `project` of go-s7comm uses. The type that STEP 7 also calls Date_And_LTime is `LDT`.
- The certificate of the CPU is checked, with a certificate authority or with pinned digests. `Config.InsecureAcceptAnyCertificate` switches that off, and `Info.CertificateChecked` says so.
- Errors for what was observed when a session could not be opened: `ErrTLSNotOffered`, `ErrSessionKey`, `CertificateError`, `RefusedError` and others, with the stage in `OpenError`.

### Evidence

These are different things, and none stands for another. [All features with their evidence, and what is not supported](https://github.com/otfabric/go-s7comm/blob/plus/v0.1.0/docs/FEATURE-STATUS.md#module-plus-s7commplus):

| Kind | State |
|---|---|
| Real controller | **none** |
| Recorded replies of CPUs | 18 single ones, by the word of the projects that published them; no whole session over TLS |
| Simulator | the test server of s7commplus-python v0.11.0, on linux/amd64 and linux/arm64 |
| Own tests | against a CPU that the tests imitate, with the race detector, and on 32 bits; 14 fuzz targets |

The implementations that this rests on, the simulator among them, go back largely to one origin. That they agree is no independent evidence.

To repeat it: `make plus` (linters, vulnerabilities, tests with the race detector, coverage), `make plus-interop` (Docker; the image is built from a base pinned by digest and packages pinned by hash), and `make fuzz MODULES=plus FUZZTIME=5m`. [TESTING.md](https://github.com/otfabric/go-s7comm/blob/plus/v0.1.0/TESTING.md#module-plus) has the workflows that run them.

### Known limits

- Not validated with a real controller, and there is no recording of a whole TLS session of one to test with.
- Recorded replies of CPUs, by the word of the projects that published them: seven for browsing, of one CPU, TLS not known; nine for reading, of four CPUs, four of them said to be over TLS. The values of most data types are in none of them. For the access level two, of two CPUs, in sessions with a session key.
- Interoperability was tested with a simulator only, the test server of s7commplus-python. [The README](https://github.com/otfabric/go-s7comm/blob/plus/v0.1.0/plus/README.md#what-this-rests-on) says what each part rests on.
- A CPU that lists no block and shows tags gives a `Program` with `ListingEmpty` for the blocks and without an error: it may have none, or hide them.
- There is no login: password authentication is deferred until there is enough evidence ([ACCESS.md](https://github.com/otfabric/go-s7comm/blob/plus/v0.1.0/plus/ACCESS.md)). The access level is what the CPU says and is not verified.
- Tags of the areas are not read, nor structures, `DTL`, texts in arrays, and arrays of more than one dimension or of eight-octet and variable-length elements as a whole; their members and elements are. The values of one `Read` are not of one moment.
- The check for a changed program is no atomic guarantee. When the program is changed after `Browse` and changed back before the CPU has answered the last request of the check on the way to a variable, also while the check is under way, `Read` gives a wrong value with no error. The same holds when a CPU describes another program than the one that it runs.
- What it costs a CPU was never measured. `Browse` sends a request for each data block and each type, and every `Read` asks for the names and types again.
- The API is new, and has no user yet outside the tests and examples of this repository. Expect it to change.
- There is no subscription. Polling is an example to copy, and does not see a value that changes and changes back between two rounds.
- Arrays of function block instances are listed without their dimensions, and the names of user-defined types are not known. Offsets are not in the result: the sources disagree on them.

---
