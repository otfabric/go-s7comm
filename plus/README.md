# go-s7comm/plus

S7commPlus is a read-only Go client for modern Siemens PLCs, tested against reference implementations and recorded protocol traffic. We welcome community contributions to extend our hardware and firmware compatibility coverage.

[Compatibility](#compatibility) says what was verified, and how, for each CPU and each function. No physical CPU has been tested by this project yet.

This module opens sessions with S7-1200 and S7-1500 CPUs over S7commPlus, in Go. It is a module of its own beside [go-s7comm](../README.md), which speaks classic S7comm:

```sh
go get github.com/otfabric/go-s7comm/plus
```

- **It only reads, in this version.** S7commPlus itself can do more: reading came first here. Login with your own password and writes of process values are [planned](../docs/ROADMAP.md#m2-s7commplus), each after a decision of its own. It opens a session over TLS, checks the certificate of the CPU, browses the names, types and settings of data blocks and tags, reads values of data blocks and tags by their names, once or at an interval, has the CPU send them [when they change](#subscribing), and reports the access level that the CPU advertises. No request that it can send writes a value, or starts, stops or loads anything ([how that is held](#what-is-held-by-tests)).
- **It does not** [log in](#access), or fall back to anything else when a session over TLS cannot be opened.
- **What it rests on.** Siemens has published no specification of S7commPlus. We know of no public recording of a whole TLS session of a CPU, and the public implementations go back largely to one origin. [Every feature with its evidence, and what is missing](../docs/FEATURE-STATUS.md#module-plus-s7commplus), has recorded replies, the simulator and real controllers in columns of their own; [What this rests on](#what-this-rests-on) goes through the parts.
- **Do you have a CPU to try it with?** Tell us what happened: [Reports from a controller](#reports-from-a-controller).
- **Versions.** Before v1.0.0, a new minor version may change the API, and its notes say so.

[Compatibility](#compatibility) · [Release notes](RELEASE.md) · [Errors](#which-cpus) · [Access levels and login](ACCESS.md) · [Security](../SECURITY.md#s7commplus-the-connection-and-access-to-the-cpu) · what is next: [ADR 0002](../docs/adr/0002-s7commplus-profile.md)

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

`Session.Info` has the certificate, and `CertificateChecked`, which is false with `InsecureAcceptAnyCertificate`.

### Access

What a CPU allows is another question than who it is. The certificate says nothing about access, and the access level says nothing about the connection:

```go
access, err := session.Access(ctx)
if err != nil {
	return err
}
fmt.Println("certificate checked:", session.Info().CertificateChecked)
fmt.Println("the CPU advertises:", access)
```

| `Access.Level` | Number | What Siemens says of the level with this number, without a password |
|---|---|---|
| `AccessFull` | 1 | No protection |
| `AccessRead` | 2 | The hardware configuration and the blocks can be read |
| `AccessHMI` | 3 | Only HMI access and the reading of diagnostic data |
| `AccessNone` | 4 | Not even HMI access |
| `AccessUnknown` | any other, 0 included | The number is in `Access.Number`. Take it for no permission: what it means is not documented |

When the CPU refuses to say, or answers with something that is no level, there is an error that matches `ErrNoAccessLevel`, and no level. That is not `AccessUnknown`, for which there was an answer. The zero value of `Access` is no level either.

**This module does not log in.** It has no parameter, field or option for a password, and when a CPU wants one it tries nothing else: no session key, no older form of login, no classic S7comm.

`Browse` and `Read` ask for the level when the CPU refused, or showed neither a block nor a tag, and gave nothing good beside it. `ErrAuthenticationRequired` says that it advertises `AccessNone`, and no more. It comes from that level only: no code of a refusal is taken for a missing login, and at any other level, or when the level is not known, the refusal stands alone. It is always added to what the CPU answered and takes the place of nothing, so `errors.Is` and `errors.As` find each of these:

| Situation | In the error of the call | In the `Err` of each variable, block or area | Result |
|---|---|---|---|
| Refused, `AccessNone`, nothing else came | `ErrAuthenticationRequired`, `RefusedError` (the first) | `ErrAuthenticationRequired`, `RefusedError` | yes |
| `Read`: some refused, `AccessNone`; of others a value came and was dropped | none | refused: `ErrAuthenticationRequired`, `RefusedError`; dropped: `ErrStale`, `ErrValue` or `ErrProtocol` | yes |
| `Read`: a value came, then the CPU refused to describe the variable, `AccessNone` | none | `ErrStale`, `ErrAuthenticationRequired`, `RefusedError` | yes |
| `Browse`: some types refused, `AccessNone`; others came and are not understood | none | refused: `ErrAuthenticationRequired`, `RefusedError`; the others: `ErrProtocol` or `ErrLimit` | yes |
| `Browse`: no block and no tag | `ErrEmptyProgram`; with it the first `RefusedError` and the first `ErrProtocol`, if any; `ErrAuthenticationRequired` at `AccessNone` | as above | yes |
| `Browse`: the list of the blocks refused | `RefusedError`; `ErrAuthenticationRequired` at `AccessNone` | | no |
| Refused, and `ctx` ended during the request for the level, or the session during it or before the call returned | that of `ctx` or of the session, and the first `RefusedError` | what was found before it | yes, when that request was the last one, and none without the list of the blocks. None when types or descriptions were still to come: the level is then asked for before [all types are](#one-type-or-all-of-them) |
| Any of these at another level, or at one that is not known | as above, without `ErrAuthenticationRequired` | as above, without it | as above |
| Refused, and something good beside it | none | `RefusedError`, and nothing about the level: `Session.Access` gives it | yes |

"yes" means that the `Program` or the results come, with the error of the call if there is one. When `ctx` or the session ends earlier than in the table, there is no `Program` and there are no results: the values were not checked yet, and a part of a program would look like the whole.

**The level is what the CPU advertises, and no more:**

- It is not verified. A CPU may refuse what its level seems to allow, and allow what it does not (`TestAccessLimitationNotVerified`).
- It is that of one moment and of one session. Nothing tells when it changes (`TestAccessLimitationOfOneMoment`).
- That these numbers are Siemens' numbers is known from other implementations only.

Password authentication is deferred until there is enough evidence for it. It is not supported, and not excluded for good: [ACCESS.md](ACCESS.md) has what is known, and what would reopen it.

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

- **Blocks:** the objects of the program that the CPU lists, with their class, name and number. A data block also has its `Type`, with the members. Other blocks have their name only.
- **Areas:** inputs, outputs, bit memory, counters and timers, with the tags as members.
- **Members:** the name, the number in the type, the data type, the dimensions of an array, the declared length of a text, the type of a structure, and two fields with settings. An array is one member: its elements are not listed.

**Is it complete?** `Program.ListedBlocks` answers for the blocks, and `Program.ListedTags` for the areas:

```go
if listed, missing := program.ListedBlocks(); listed != plus.ListingFull {
	fmt.Println(listed, missing)
}
```

| `Listing` | What it says | What it does not say |
|---|---|---|
| `ListingFull` | All that the CPU listed is there and understood | That the CPU listed everything |
| `ListingPartial` | Not all that was asked for is known: a part was refused or is not understood. The error beside it has each part with its reason | That there is something in that part: `Browse` asks every CPU for the same areas, and one that is refused may have no tags |
| `ListingEmpty` | The CPU gave its list, and nothing is in it | That there is nothing |

What a CPU does not list it does not mention either: whether something is hidden cannot be told from the answer, and nothing here concludes that, nor anything about access. So a CPU that lists no block and shows tags gives a `Program` with `ListingEmpty` for the blocks and no error, at every access level (`TestBrowseLimitationHiddenBlocks`). Only when there is neither a block nor a tag does `Browse` fail, with `ErrEmptyProgram`, and the `Program` comes with the error. The names of code blocks are all that this module asks for, so a missing interface is no missing part.

**Look at `Err`** of blocks, areas and members. It says what the CPU refused, or what this module does not understand. The fields that are filled in are as the CPU sent them. Where this module knows that something is missing, there is an `Err` and not just an empty field.

#### One type, or all of them

There are two ways to ask for a type: by its id, or for the object that has all types of the CPU. `Browse` and `Read` ask for one by its id first. **When the CPU refuses that, they ask for all of them in one reply, once in a call, and then by its id for each one that is not in it.**

- **Only a refusal leads there.** After a reply that cannot be read, a lost connection or the end of `ctx` nothing is asked in another way. Once the CPU gave, or tried to give, one type by its id, a refusal is about the type that was asked for, and it is not done in this session any more.
- **Not after a refusal at `AccessNone`.** The level is asked for between the refusal and the request for all. At that level the refusal is the answer, and stays the error. A session that knows already that the CPU gives the types together begins with that request, without asking for the level: nothing was refused then. When that is refused too, it asks by the ids, and for the level at the end, like a CPU that was never asked for all.
- **The session remembers only that the CPU gives the types together.** The next call then begins with that request. Or it remembers that they are too large for that, and does not ask for them again; it knows this also when `ctx` ended while that reply came, and a call that waits for its turn meanwhile does not ask either. **That session then gets no types together any more, also not after the download of a smaller program.** Open a new session for that. The types themselves are asked for again in every call, so the [check for a changed program](#when-the-program-of-the-cpu-changes) is what it was. When the CPU refuses it later, the first way is tried again.
- **Nothing is lost by it.** A CPU may give some types by their ids and refuse others; none is known that does. What it gives by an id comes in any case, also when there is no reply with all types, or one that cannot be read or is too large. Such a reply does not end the session, unless it has [more than 64 MiB](#limits-on-what-a-cpu-can-send).
- **What comes in neither way has an `Err`** with the refusal and what is wrong with the other reply. A type counts there only when it is directly in that object, and there once. For an area that is not in it, the `Err` says that the CPU lists no type for it, which may be because it has no tags: that is no `ErrProtocol`.
- **At most two requests in a call on top of one for each type:** for the level and for all types. The reply may have 16 MiB, and 524,288 members and names, which is more than any other. It takes its time, so give `ctx` enough for it: in the measurement below 25,000 octets took 0.2 s with one CPU and 1.4 s with the other. At those speeds 16 MiB take 2 and 15 minutes, and 64 MiB, up to which a reply is read and dropped, 8 minutes and an hour. That is a calculation and no measurement.
- **A CPU that does not answer the request for all types, or hangs up on it, gives no `Program`.** The call ends with `ctx` or with `ErrDisconnected`, as at every other request. None is known that does.

The reason for this order: the reply for all types grows with the whole program, and `Read` needs the types in every call. A contributor of s7commplus-python [measured](https://github.com/gijzelaerr/s7commplus-python/issues/330) it over TLS: one type took 162 to 3,173 octets, and all of a small program 25,000. Two CPUs, a 1511-1 PN V2.9 and a 1212C V4.7, were asked for 11 and 26 types by their ids. Each of the 37 came, with the members that it has in the reply for all, which had 21 and 62 types: so nothing is reported of the other 46. Firmware V3.x is named there as not yet known. The other order has the better evidence for the request itself: the [recorded replies](#evidence-for-browsing) answer it, and S7CommPlusDriver and s7commplus-python use it to browse. That is why it is there for a CPU that refuses the first one. No such CPU is known: the Java server of monindo, a simulator, is the one thing that is known to refuse it, and it refuses every single type.

`Read` does the same with a data block, whose name it compares: by its id, and when that is refused, in the list of the blocks that `Browse` uses.

#### How long it takes

A program takes a request for each data block and each type, one after the other. Give `ctx` a deadline that suits the size. When `ctx` ends, `Browse` returns at once and the session goes on; the next call first waits for the reply that is still under way. The exception is a CPU that does not even take the request: if that is still being written 0.1 s after `ctx` ended, the session ends, because nothing can follow a request that may be half written. The error then matches that of `ctx` and `ErrDisconnected`. `Close` during a `Browse` waits for that reply as well, within `Config.CloseTimeout`, but not for one that is being dropped because it is too large. All of this holds for `Read` too. Calls from several goroutines take turns, one request at a time.

### Reading

```go
speed, err := program.Variable("Motor.axis[2].speed")
if err != nil {
	return err
}
name, err := program.Variable(`"Data block.1".name`)
if err != nil {
	return err
}
results, err := session.Read(ctx, speed, name)
if err != nil {
	return err // the session or ctx has ended, a login is needed, or it was too much
}
value, err := plus.Value[float32](results[0]) // each has a value or an error of its own
```

`Program.Variable` finds a variable by its name: the data block, and the members with points between them. A tag of a PLC tag table has the name of its area in place of a data block: `inputs.Start`, `outputs.Lamp`, `bit memory.Alarm`. When a data block has such a name, the name means the data block, and the tags of that area cannot be read: give the block another name. An element of an array has its indices in brackets, with a comma between them, as the program declares them: `Motor.matrix[1,-2]`. A name with a point or an opening bracket in it has to be in quotation marks. Upper and lower case count. A `Variable` does not change, and may be used again.

`Session.Read` reads any number of them and gives a `Result` for each. What the CPU refuses, and what is not understood, has an error there and does not take the others with it. If a request is refused as a whole, or its reply cannot be read, each variable in it is asked for alone. When no value is good and the CPU refused at least one variable, there is one more request, for the [access level](#access).

**The values are not of one moment.** A request has 20 variables at most, and more take several requests. The values of one request need not be of one moment either: a source says that a CPU works on it for more than one cycle.

| Data type | Go type of the value |
|---|---|
| Bool | `bool` |
| Byte, USInt, Char; `OPC_UA_LocalizedTextEncodingMask` | `uint8`. A Char is an octet in the code page of the project |
| Word, UInt; hardware identifiers `HW_…`, `CONN_ANY`, `CONN_PRG`, `CONN_OUC`; `PORT`, `RTM`, `PIP`, `DB_ANY`, `DB_WWW`, `DB_DYN` | `uint16` |
| DWord, UDInt; `AOM_IDENT`, `EVENT_ANY`, `EVENT_ATT`, `EVENT_HWINT`, `CONN_R_ID`, `OPC_UA_ByteStringActualLength` | `uint32` |
| LWord, ULInt | `uint64` |
| SInt; Int and `OB_…`; DInt; LInt | `int8`; `int16`; `int32`; `int64` |
| Real; LReal | `float32`; `float64` |
| String | `string`, with the octets as they are, in the code page of the project |
| WChar; WString | `rune`; `string` in UTF-8. A character above U+D7FF is refused, as Siemens allows none |
| S5Time, Time, LTime, Time_Of_Day, LTime_Of_Day | `time.Duration` |
| Date, Date_And_Time, LDT | `time.Time`, in UTC: the CPU sends no time zone |
| `DTL` | `time.Time`, in UTC. The day of the week is not looked at. [By its parts](#structures-dtl-and-arrays) |
| Structure, user-defined type | `plus.Structure`: the names and values of the members, in the order of the program. [By its parts](#structures-dtl-and-arrays) |
| Array | A slice of the type of its elements, and a slice of slices when it has more dimensions: `[]int16`, `[][]bool`, `[]plus.Structure`. Some with one address, most [by their parts](#structures-dtl-and-arrays) |

These give `ErrUnsupported`:

- **Counters and timers**: the two areas with their tags. S7CommPlusDriver names both as not done yet, and we found no source that says how their values travel.
- **As a whole**: a data block, and an area. Read their members by name.
- **Types**: Pointer, Any, Variant, `Remote`, and parameters such as Timer, Counter or Block_DB. Also a structure with a member of such a type: read its other members by name.
- **A structure with a member whose name has a quotation mark in it**: read its other members by name. Such a name itself cannot be given: that is an `ErrName`.

**No value is converted from another type.** The type of the value in the reply has to be the one that belongs to the data type, an array must have the declared number of elements, a text its declared length, and what is no value of the type, such as a Bool of 2 or a month 13, is an `ErrValue`.

#### Structures, DTL and arrays

```go
axis, err := program.Variable("Motor.axis[2]")
// ...
value, err := plus.Value[plus.Structure](results[0])
if err != nil {
	return err
}
speed, err := plus.Value[float32](value.Member("speed"))
```

One address gives a whole array of one dimension whose elements have a fixed width of up to four octets: Byte, Word, DWord, Int, UInt, SInt, USInt, Real, Char, WChar, Date, S5Time and the types of the system that are like them. [The evidence](#whole-arrays) is for DWord, Real and Int.

**A structure, a `DTL` and every other array are read by their parts.** We have no good evidence of how a CPU sends them as a whole. So `Read` asks for each member and each element with an address of its own, and puts the values together. `Variable.Parts` has the parts.

- **The parts are not of one moment.** A `DTL` that changes while it is read may be a time that never was, and a structure may have old and new values in it. The eight numbers of a `DTL` go in one request when they fit, which makes that less likely and does not exclude it. If the values belong together, let the program of the PLC copy them, with a number that it changes before and after.
- **The cost** is a request for each 20 parts, or more when the addresses are long. A variable has 4,096 parts at most. More is an `ErrLimit`: name an element or a member then.
- **All or nothing.** When one part has no value, the variable has none, and its error has the reason of each missing part. Read the parts themselves, `session.Read(ctx, v.Parts()...)`, to get an outcome for each.
- **The check** is that of every variable, for each part. A structure that has more or fewer members than `Browse` found gives `ErrStale`.

**When the CPU refuses an array as a whole,** `Read` asks for its elements, once, in the same call. `Result.Parts` is then the number of elements, and 0 when the CPU gave the array with one address. For a structure it counts every address, those elements included. The next `Read` asks for the whole again: name the elements to save that request.

The refusal stands, and no element is asked for, in two cases. When no value in the call is good, `Read` asks for the access level first, and stops there at `AccessNone`. When a value is good, the CPU gives something at its level, whatever that is: then the level is not asked for, and the elements are. And when there are too many elements, the error says so.

#### When the program of the CPU changes

A variable is asked for by numbers that `Browse` found. After a download, a number may belong to another member. `Read` makes a **best-effort consistency check** against that:

1. After the values, it asks the CPU again for the name of each data block, then for the ids of their types, and then for each type on the way to a variable. That is one request for each name, one for the ids of up to 20 blocks, and one for each type, in every `Read`. An area has no name and no type that could be another one, so only its type is asked for. A CPU that gives the blocks or the types [only together](#one-type-or-all-of-them) is asked for all of them, in one request each, and by its id for what is missing there.
2. It compares the name of the block and the id of its type; and of each member on the way its name, number, data type, declared length, dimensions, and the id of the type of a structure.
3. A value whose description differs, is refused or missing, or is not understood, is dropped, with `ErrStale`. Then browse again. When `ctx` or the session ends before the check is over, `Read` fails and gives no values.

**It is no atomic guarantee that the program is the same.** Values and descriptions come in requests of their own, and we know of nothing in the protocol that ties them to one moment. In these cases at least, `Read` may give a wrong value with no error:

- **The program is changed after `Browse`, and changed back before the check is over for that variable.** The value is read from the changed program. The window ends only when the CPU has answered the last request of step 1 on the way to that variable, which is for the type that has it as a member. It does not end when step 1 begins: the answers before the last one may be the same for both programs. `TestReadLimitationChangedBackDuringTheComparison` shows it.
- **The CPU describes another program than the one that it runs.** We know of no report of that, and cannot exclude it.

A download that leaves the name, numbers and types of a variable as they are gives no error either: as far as the CPU says, it is the same variable. A change of a setting is not compared. The other way round, a download between the value and the check gives `ErrStale` for a value that was good.

An application that cannot accept this has to see to it by other means that nobody loads the PLC between `Browse` and the end of `Read`.

The protocol has a checksum of the symbol for this, in every address. This module sends 0, with which a CPU compares nothing, say the sources: it is not known well enough how to compute it ([below](#not-settled)).

### Polling

```go
err := session.Poll(ctx, variables, plus.PollConfig{Interval: time.Second}, func(round plus.PollRound) error {
	for i, r := range round.Results {
		fmt.Println(round.Began, variables[i].Name(), r.Value, r.Err)
	}
	return nil // or an error, which ends it
})
```

`Session.Poll` reads the variables at an interval, the first time at once, and calls the function with each round. It is tested on virtual time ([poll_test.go](poll_test.go)).

- **A round is one `Read`,** with its time and an outcome for each variable, whether a value changed or not. There is one round at a time. `Poll` starts no goroutine: the function runs between two rounds.
- **No burst.** When a round and what is done with it take longer than the interval, the rounds that were due meanwhile are left out and counted, up to 2,147,483,647, and not made up for. So a slow application makes the polling slower. Results do not pile up, since nothing is kept but the round that is worked on.
- **It ends** with the context, with the session, or when the function returns an error. When `Read` gives an error and outcomes, the function gets the outcomes first, so that an `ErrStale` in them is not lost. `Poll` does not open a session or browse again. After `ErrStale`, the application decides.
- **A round has a time limit,** `PollConfig.RoundTimeout`, 10 s when it is 0. A CPU that does not answer would hold it for as long as the connection lasts. After the limit the session is still open, and the next request waits for the late reply. The exception is a CPU that does not even take the request: if that is still being written 0.1 s after the limit, the session ends, [as in `Browse`](#how-long-it-takes), and the error matches `ErrDisconnected` too. Look at `Session.Err`.

**It is no [subscription](#subscribing).** A value that changes and changes back between two rounds is not seen (`TestPollLimitationChangeBetweenRounds`). And each round has the [limits of `Read`](#when-the-program-of-the-cpu-changes), the best-effort check included: repeating it makes them no smaller (`TestPollLimitationChangedBackInARound`).

**What a round costs.** The check is most of it: one request for each data block, one for the types of up to 20 of them, and one for each type on the way, in every round, one after the other. `TestReadCost` counts them against the CPU that the tests imitate:

| Variables | Requests for values | Requests of the check | Together |
|---|---|---|---|
| 1 | 1 | 3 | 4 |
| 20 of one block | 1 | 3 | 4 |
| 100 of one block | 5 | 3 | 8 |
| 1, two structures deep | 1 | 5 | 6 |
| 1 `DTL` | 1 | 4 | 5 |
| 1 array of 100 Int, with one address | 1 | 3 | 4 |
| 1 array of 100 Int that the CPU refuses as a whole, and no other | 6, and 1 for the access level | 3 | 10 |
| 1 of each of 20 blocks, all of one type | 1 | 22 | 23 |
| 1 of each of 20 blocks, each with a type of its own | 1 | 41 | 42 |
| 5 of each of these 20 blocks | 5 | 41 | 46 |
| 1 of each of 20 blocks, each with a type of its own, from a CPU that gives [blocks and types only together](#one-type-or-all-of-them) | 1 | 3 | 4 |
| 1 that the CPU refuses, and no other | 1 | 0, and 1 for the access level | 2 |

**From a CPU that gives its types only together, every round takes all types of the program,** whatever is polled: fewer requests, and much longer replies. For such a CPU take a long interval, or do not poll.

The last row, and the one with an array that is refused, are for each round in which no value is good and something is refused: `Read` then asks for the access level again. When several variables are refused as a whole, it also asks for each of them by itself. So stop polling variables that are always refused.

The reply for a type has all its members, also when one of them is polled. In the recorded replies that is 30 to 82 octets for a member, so about 30 to 80 KiB in each round for a block with 1,000 members.

**What was looked at to make a round cheaper.** Up to v0.1.2 the type of each block took a request of its own. Now 20 go in one, as [two CPUs over TLS are reported to answer](https://github.com/gijzelaerr/s7commplus-python/pull/345), and as S7CommPlusDriver asks for them. That takes nothing from the check: the answers still come after the values. These would save more, and are not done:

- *Asking for the types in the request for the values,* or checking in some rounds only. Then a change in between would not be seen.
- *The times of the last change and the last load* of a block in place of its types ([not settled](#not-settled)). Nothing shows that they change when only a user-defined type does, and some blocks are reported to have none.
- *The checksum of the symbol* in the address ([not settled](#not-settled)).
- *The list of all blocks* in place of one request for each name. It grows with the program.
- *Several types in one request.* We know of no such request but the one for all types.

So take variables from few blocks, and small ones where the project can still be changed. **How often a CPU can be asked is not known here:** no source says it, and nothing was measured with a CPU. Begin with one second. Look at how long a round takes, and choose an interval that is much longer. Whoever runs the plant decides whether a CPU in production may be polled at all.

### Subscribing

```go
sub, err := session.Subscribe(ctx, plus.SubscribeConfig{}, speed, name)
if err != nil {
	return err
}
defer sub.Close()
for {
	update, err := sub.Next(ctx)
	if err != nil {
		return err // ctx, the session or the subscription has ended
	}
	if update.Missed > 0 {
		log.Printf("the CPU left out %d notifications", update.Missed)
	}
	for _, c := range update.Changes {
		fmt.Println(c.Variable.Name(), c.Value, c.Err)
	}
}
```

The CPU looks at the values in every `Cycle`, by default one second, and sends those that changed. The first update has every variable. There is no request for a value, so the cost is that of the [check](#what-an-update-costs) alone. **No CPU has been tried with it by this project**: [the evidence](#evidence-for-subscriptions).

What you can rely on:

- **Every value is checked before you get it,** as `Read` does it, [with one limit more](#when-the-program-changes-during-a-subscription).
- **A gap is told.** Every notification has a number. What is missing between two of them is in `Update.Missed`, also when nothing else came. What it had is not known, and a change in it does not come again: read the variables then.
- **A slow program is told what it lost.** `SubscribeConfig.Queue` updates are kept, 16 by default and 3 at least, with those that wait for their check. When there are more, two of the oldest become one: of each variable the newest value stays, and `Update.Dropped` counts the older ones. A slow program never delays the session. A full queue takes 16 MiB at most, so with large values `Queue` has to be smaller, and `Subscribe` says how large it can be (`ErrLimit`): 43 for an array of 16,000 Date, which are 375 KiB in Go. For 40 numbers it can be 1,024.
- **An error of one variable** is in its `Change.Err`, and the others go on.
- **Tags** of the inputs, the outputs and the bit memory come like members of data blocks. [The evidence](#evidence-for-subscriptions) has one report of a CPU, for the bit memory.
- **It ends with a reason, and does not begin again by itself.** With `Close`; with the session, whose error it has; with `ErrStale`; with the error of a check that could not be made, or that took more than a minute; with `ErrProtocol` when something comes that cannot be right, such as a number that goes back or a variable that was not asked for; and with `ErrLimit` when a notification was too large to keep. The session goes on, unless it was the one that ended. Nothing reconnects.
- **`Close` has the CPU delete it,** asks once, and returns an error when the CPU did not say that it did. Then it may still be there until the session ends. When another request of the session is under way for longer than `Config.CloseTimeout`, such as one of a long `Browse`, the deletion is sent after that one: the error says so, and nobody has to call again. When `Subscribe` fails, it deletes what it may have created.
- **Only a subscription is deleted.** An id that no subscription is known to have is not taken from the CPU: `Subscribe` fails with `ErrProtocol`, and nothing is deleted. [Which ids](#evidence-for-subscriptions).
- **What you did not get is told at the end.** When updates were held back for their check at that moment, they are lost, and the error of `Next` is a `LostError` with the number of changes in them, and of the notifications that the CPU had left out before them. Updates that had passed their check are given first, except after `Close`, where they are in that number.

What you cannot:

- **No certainty with an S7-1200.** Nobody has published the id of a subscription there, and its sessions have small ids. This module takes an id from `0x70000000` on only, as in every recording, because it deletes what has that id. With another one `Subscribe` gives `ErrProtocol`, with the id, and the CPU keeps what it made until the session ends. Please [report it](#reports-from-a-controller).
- **No place back without a confirmation.** A subscription whose deletion the CPU did not confirm, or whose id was not taken, counts for the limit of 16 until the session ends. Open a new session then.
- **No variable that is read [by its parts](#structures-dtl-and-arrays)**, such as a structure, a `DTL` or an array of texts: the error is `ErrUnsupported`. Its members change one by one, and a structure made of some new and some old ones would look like a whole one. Subscribe to its parts, `variable.Parts()...`, or to some of them. Each is a variable of its own then, and an update has those that changed. **Two parts that belong together may come in two updates.** If that matters, read the variable, and let the program of the PLC copy it with a number before and after.
- **No elements in place of an array that the CPU refuses as a whole.** `Read` asks for them; here the array has the refusal. Subscribe to the elements by name.
- **Not every change.** A value that changes and changes back between two looks of the CPU is not seen. The values of one update need not be of one moment.
- **Silence says nothing.** A CPU that no longer sends does not say so. CPUs are said to send an empty notification in every cycle, so a program that has seen its CPU do that can watch `LastReceived`. Both simulators send nothing without a change.
- **The cycle that the CPU keeps** is not reported. The least is 100 ms here, since projects report that CPUs refuse less.
- **An error may be the last that is heard of a variable.** A project reports that a CPU sends it once after a download. Whether the value comes back by itself otherwise is not known.

#### When the program changes during a subscription

A variable is a number for the CPU, as in `Read`, and after a download that number may belong to another member. So **an update is held back until a check is over that began after it had come**, and only then does `Next` give it. The check is that of [`Read`](#when-the-program-of-the-cpu-changes): it asks the CPU for the names and types of the variables in the update, and compares them with what `Browse` found. That goes for the first values too.

When a variable is another one, is not there or is not understood, the subscription ends with `ErrStale`. What was held back is not given, neither then nor later. In the interoperability test two members get each other's number and their values come under the wrong names: none of them comes out of `Next`. `TestSubscriptionStale` loads a program at each moment around a value: before it, between it and its check, during the check, and after it.

All variables are checked every `CheckInterval` too, by default 10 s and at least 1 s, whether something came or not. So a changed program ends the subscription also when no value changes.

What is still true:

- **The check is the best effort of `Read`,** with [its limits](#when-the-program-of-the-cpu-changes): a program that is changed and changed back before the check is over is not noticed, nor one in which the names and types are the same.
- **After such a change it is not known what the CPU sends** for a subscription that was there before. `Read` names the variable in every request. A subscription names it once, and whether a CPU then looks at the new place, or at what is in the old one, no source says. When you know that a program was loaded, close the subscription and make another one.
- **Time passes after the check.** The program can be changed between the check and the moment in which you use the value. `Update.Received` says when it came.
- **No CPU was tried,** and what one does with a running subscription during a download is not known. One project reports an error for a variable after it, [in the table](#evidence-for-subscriptions).

The checksum of the symbol would have the CPU itself refuse a variable, but [it is not known well enough](#not-settled), and nothing recorded shows that it is compared again while a subscription runs.

#### What an update costs

A check takes one request for the name of each data block, one for the ids of the types of up to 20 of them, and one for each type on the way to a variable, one after the other. It is for the variables of the updates that wait, so blocks in which nothing changed cost nothing until `CheckInterval`. `TestSubscriptionCheckRequests` counts them:

| Variables of | a value in one block changes | values in all blocks change, and every `CheckInterval` |
|---|---|---|
| 1 data block | 3 requests | 3 |
| 20 data blocks of one type | 3 | 22 |
| 20 data blocks, each with its own type | 3 | 41 |
| 20 data blocks, from a CPU that gives [blocks and types only together](#one-type-or-all-of-them) | 3 | 3 |

Tags need the type of their area only, which is one request for each area. Types inside a type are one more each. **From a CPU that gives its types only together, every check takes all types of the program,** also for one value: for such a CPU take a long `Cycle`.

- **The delay** is as many round trips as requests. There is one check at a time, and what comes while it runs waits for the next one, which is then for all of it. So an update waits for the rest of one check and for a whole one: with one block up to 6 round trips, and 3 when nothing else was there.
- **The load** is never more than one request at a time. With a cycle of 100 ms and a value of one block that changes in each, that is 30 requests in a second, or fewer when a round trip takes more than 33 ms: then the check of one update covers the next ones. [Polling](#polling) at that pace takes 40. With 20 blocks of one type that all change in each cycle, one request follows the other without a pause from 4.5 ms for a round trip on: at 5 ms that is 200 in a second, and an update comes 0.1 to 0.2 s after it was received. Other calls in the same session take turns with them.
- **There is no least time between two checks.** A CPU sends at most once in a cycle, so there are no more checks for values than cycles, and a least time would do no more than a longer `Cycle` does: ask the CPU for less, and make the updates later. So choose the `Cycle` for that, or take variables from fewer blocks.
- **When nothing changes** there is only the check every `CheckInterval`.

These are counts, and calculated with a round trip that we assumed; no CPU was measured.

### By the names of a TIA Portal project

Package [gen](gen) writes Go code from an export of TIA Portal (`.db`, `.udt`, `.xml`), and package [typed](typed) uses it with a session. Every data block, member and tag has a name with its Go type, so the compiler finds a wrong one. It only reads.

```go
p, err := project.Read(inputs...) // package project of go-s7comm
// ...
code, err := gen.Generate(p, gen.Options{Package: "plc"}) // code.Source is one Go file
```

```go
program, err := session.Browse(ctx)
// ...
bound, err := typed.Bind(program, plc.MotorSpeed, plc.MotorAxis) // compares the project with the CPU
if err != nil {
	return err // every name that does not fit, with both sides
}
values, err := bound.Read(ctx, session)
// ...
speed, err := plc.MotorSpeed.From(values) // a float32
axis, err := plc.MotorAxis.From(values)   // a [2]plc.UTAxis
```

**That the names fit does not show that the CPU runs the project.** `Bind` compares what you ask for, once, with what `Browse` found:

| The project and the CPU | `Bind` |
|---|---|
| The CPU does not list the name, or with other capitals | `plus.ErrName` |
| Another data type, other limits of an array, another length of a text, another number of the data block when the export has one; in a structure or a user-defined type, any member more or less, or one that differs, at any depth | `typed.ErrDiffers`, with both sides |
| It is not known how a CPU describes it: a hardware type such as `HW_PWM` that comes as its base `UInt`; another length of the texts in an array of more than one dimension; other limits in one of more than three. Or the CPU sent no number of the data block | `typed.ErrNotCompared` |
| Another user-defined type with the same members, another order of members, start values, comments, the address of a tag, and everything that was not asked for | No error: it is not noticed |

- **Values** have the Go types [above](#reading), but structures and user-defined types are Go structures, and arrays are Go arrays. An array with more than 524,288 values in it, with those of the structures and arrays that are its elements, is a slice. A value is complete or there is an error, and no value in it is zero because it was missing.
- **`Bound.Read`, `Bound.Poll` and `Bound.Subscribe`** call the methods of `Session` with these names, and all that is written about those holds: exact types, a check of the names after the values, `ErrStale`. Browse and bind again then. What has parts, such as a structure, cannot be subscribed to.
- **A part** has a name of its own: `typed.Part(plc.MotorAxis, func(a *[2]plc.UTAxis) *float32 { return &a[1].Speed })` is `Motor.Axis[2].Speed`. An index counts from 0 in Go.
- **What cannot be read or compared is left out with the reason,** in `Code.Omitted` and in a comment at the end of the file: data blocks with know-how protection, of a function block, of a type of the system or of an array; members of a type of the system such as `IEC_TIMER`; named value types; what the export does not have; timers, counters, and tags that are structures, arrays or past the process image.
- **What is too large to read as a whole, or has a member that is left out,** is a `typed.Group`: `Part` names what is in it. The elements of an array that is a slice have no typed name, and a function for `Part` that takes one panics: `plus.Program.Variable` reads them by their names.
- **The names** are those that package [gen](../gen) of go-s7comm writes for classic S7comm, and a test compares the two. `Options.Rename` changes one when two would be the same.

[examples/project](examples/project/README.md) has a program with generated code, the command that writes it, and the comparison at run time without generated code. [The evidence](#evidence-for-generated-code).

### Which CPUs

According to Siemens ([SSB-898115](https://cert-portal.siemens.com/productcert/html/ssb-898115.html)): S7-1500 with firmware V2.9 or later and S7-1200 with V4.5 or later, with a project of TIA Portal V17 or later that has secure PG/PC and HMI communication.

TLS is the only kind of session here. When it cannot be opened, the program gets an error, and nothing else is tried: no other kind of session, no classic S7comm.

| Error | When |
|---|---|
| `ErrTLSNotOffered` | TLS did not start in this attempt: the CPU refused the request for it, or answered the handshake with something that is not TLS. This does not show why, nor what the CPU supports. Firmware, project and settings may all play a part |
| `ErrSessionKey` | The CPU sent a frame of the form that is protected with a session key. This does not show what else it supports |
| `ErrCertificate`, `CertificateError` | The certificate is not accepted |
| `RefusedError` | The CPU refused a request; it has the return value |
| `ErrAuthenticationRequired` | From `Browse` and `Read`, and in an `Err` of their results: the CPU refused, gave no good type or value beside it, and advertises `AccessNone`. It may have listed its blocks. This module does not log in. [What is beside it](#access) |
| `ErrNoAccessLevel` | From `Session.Access`: the CPU did not say which level it has |
| `ErrEmptyProgram` | From `Browse`: the CPU listed no block and showed no tag. What it refused is in the error. The `Program` comes with it |
| `ErrNoType` | In `Err` of a data block: the CPU names no type for it |
| `ErrName`, `ErrUnsupported` | From `Program.Variable`: there is no such variable, or this module does not read it |
| `ErrStale`, `ErrValue` | In a `Result`: the CPU does not describe the variable as it did for `Browse`; or what came is no value of its type. `ErrStale` ends a [subscription](#subscribing) |
| `ErrSubscriptionClosed` | From `Next` of a subscription that `Close` ended |
| `LostError` | From `Next` when the [subscription](#subscribing) has ended, around the reason: changes had come, and were not given. It has their number, and that of the notifications that the CPU had left out |
| `ErrDisconnected` | The connection ended, and not by `Close`. In `StageTLS`, a CPU that has TLS switched off is one possible reason |
| `ErrProtocol`, `ErrLimit` | The CPU sent something that cannot be read, or that is too large, or too much was asked for. In a field `Err`, it concerns that item only |
| `ErrConfig` | The configuration cannot be used. Nothing was sent |
| `context.Canceled`, `context.DeadlineExceeded` | The context or `Config.OpenTimeout` ended the opening |

Every error of `Dial` and `Open` but `ErrConfig` comes in an `OpenError`, which has the stage.

## Compatibility

Each entry has the strongest evidence that there is for it:

| Level | What it means here |
|---|---|
| **Hardware verified** | This project ran it against a physical CPU |
| **Recorded traffic verified** | This module reads replies that others recorded from such a CPU and published |
| **Simulator verified** | It works with a reference implementation that acts as a CPU |
| **Not yet verified** | It is implemented, with tests of its own only |
| **Unsupported** | The module does not do it, and gives an error |

No entry is hardware verified yet. **If you have a CPU to try it with, [your report](#reports-from-a-controller) is the most useful contribution there is**; what users report is [listed](#what-becomes-of-a-report) with the CPU and its firmware.

### CPUs and firmware

| CPU | Firmware | Level | What the evidence is |
|---|---|---|---|
| CPU 1512C-1 PN | V2.9 | Recorded traffic verified: browsing | Seven replies. Session over TLS: not yet verified |
| CPU 1512SP-1 PN or 1512C-1 PN ([which one is not clear](#evidence-for-reading)) | V2.9 | Recorded traffic verified: several items in one reply, good and refused | Four replies, said to be over TLS |
| CPU 1511-1 PN | V2.9.9 | Recorded traffic verified: items that are refused | Two replies |
| CPU 1211C | V4.5.2 | Recorded traffic verified: access level | One reply, from a session with a session key. Session over TLS: not yet verified |
| Other S7-1500 from V2.9, other S7-1200 from V4.5 | | Not yet verified | These can have sessions over TLS, [according to Siemens](#which-cpus) |
| S7-1500 before V2.9, S7-1200 before V4.5 | | Unsupported | They have no session over TLS. Single replies of a CPU 1214C V4.2 and a CPU 1512SP F-1 PN V1.8.4 are used as evidence for the form of values and of the access level |
| S7-300, S7-400 | | Unsupported | [go-s7comm](../README.md) speaks classic S7comm with them |

| Reference implementation as the server | Version | Level |
|---|---|---|
| Test server of s7commplus-python | 0.11.0 | Simulator verified: session, browsing, reads by name. It gives a Char in another type, and refuses nothing |
| [s7comm-java-server](#the-java-server) of monindo | 0.2.2 | Simulator verified: session, browsing, reads by name, access level. It refuses whole arrays, and gives their elements. It has the lengths of arrays of texts in another form |

The two share sources. That both agree with this module is interoperability, and no independent proof of the protocol: [What this rests on](#what-this-rests-on).

### Functions

| Function | Level |
|---|---|
| Session over TLS 1.3, check of the certificate | Simulator verified |
| Browsing data blocks, scalars, texts, arrays, structures, user-defined types | Recorded traffic verified |
| Browsing tags of areas | Simulator verified |
| Browsing instances of function blocks | Not yet verified |
| Asking for all types together, when the CPU refuses a single one | Recorded traffic verified: the replies. That a CPU refuses a single one: simulator verified |
| Reading Bool, whole numbers, bit strings, Real, LReal; elements of arrays and members of structures | Simulator verified |
| Reading String, WString, and a whole array of DWord | Recorded traffic verified |
| Reading Char | Simulator verified, with one of the two |
| Reading whole arrays of other small elements with one address | Not yet verified |
| Reading structures, arrays of structures and arrays of any other kind, by their parts | [Simulator verified](#structures-and-arrays-by-their-parts) |
| Reading `DTL`, by its eight members | Not yet verified: no reference server has one |
| Reading the elements of an array that the CPU refuses as a whole | Simulator verified |
| Reading tags of the inputs, the outputs and the bit memory | Simulator verified, [with one of the two](#tags-of-the-areas) |
| Reading counters and timers | Unsupported |
| Generated code for the names of a project: comparison with the CPU, reads, subscriptions | [Simulator verified](#evidence-for-generated-code): scalars, arrays, structures and tags. The comparison of twelve arrays of one data block: recorded traffic verified |
| Polling | Simulator verified, by hand |
| Reading dates, times and the types of the system | Not yet verified: the values are, [the way they travel is not](#evidence-for-reading) |
| Items that the CPU refuses, beside good ones | Recorded traffic verified |
| The access level that the CPU advertises | Recorded traffic verified, in sessions with a session key |
| The error when the CPU refuses at the level "no access" | Simulator verified |
| Login with a password | Unsupported in this version, and [planned](../docs/ROADMAP.md#m2-s7commplus). [What is known](ACCESS.md) |
| Writing process values | Unsupported in this version, and [planned](../docs/ROADMAP.md#m2-s7commplus) |
| Subscriptions of values: the first ones, changes, deletion | Simulator verified. The form of a notification: recorded traffic verified, of a PLC that is [not named](#evidence-for-subscriptions) and of a simulator of Siemens |
| Subscriptions of alarms | Unsupported |
| Download and upload of programs, firmware, forcing, protection settings, start and stop | Unsupported, and not planned |
| Sessions without TLS or with a session key | Unsupported |

[Every feature with its API, tests and gaps](../docs/FEATURE-STATUS.md#module-plus-s7commplus) has more detail, as have the tables of the evidence for [browsing](#evidence-for-browsing) and [reading](#evidence-for-reading).

## What this rests on

These are different things, and none stands for another:

| Evidence | State |
|---|---|
| Validation with a real controller | **none**, over TLS or otherwise |
| Recording of a whole session over TLS | **none** that we know of |
| Recorded single replies of CPUs, by the word of the projects that published them | seven for browsing, of one CPU, cut, TLS not known ([provenance](internal/wire/testdata/s7commplus-python/README.md)); nine for reading, of four CPUs, four of them said to be over TLS ([provenance](internal/wire/testdata/s7commplus-lean/README.md#recorded-replies-to-reads)); two with an access level, of two CPUs, both in sessions with a session key ([provenance](ACCESS.md#the-access-level)). They end with four zero octets; that a level without them is accepted too rests on the simulator alone |
| Recorded parts of subscriptions | two requests, one deletion and three notifications, [not all from a CPU](#evidence-for-subscriptions) |
| Interoperability with a simulator: the test server of s7commplus-python | tested; no independent evidence, because of the common origin |
| Interoperability with a second simulator: [s7comm-java-server](https://github.com/monindo/s7comm-java-server) of monindo, v0.2.2 | `make plus-harness`, in every pull request; [what came of it](#the-java-server). It shares sources with the first one, and its own documents say that no CPU was tried with it. So it shows nothing about a CPU |
| What other projects say that they saw on CPUs, without the traffic | used, and named as such |
| Source code of other implementations, and made-up cases of s7commplus-lean | used, and named as such |
| Own tests, against a CPU that the tests imitate | tested |

The implementations are not independent of each other. s7commplus-python, s7commplus-go and s7commplus-lean come from one maintainer, and s7commplus-python names S7CommPlusDriver and the Wireshark plugin for S7comm-plus as its references. aleph-us/s7commplus is a port of S7CommPlusDriver. The Java server and client of monindo (s7comm-java, AGPL-3.0) are code of their own, but name HarpoS7 and s7commplus-python as sources of "some understanding of the S7comm-plus protocol, and some data". s7commplus-python has parts of the same HarpoS7. That they agree shows that they read one origin in the same way. It does not show what a CPU does. S7CommPlusDriver and s7commplus-lean say that they reached real CPUs over TLS; this project has only their word for it.

| Part | Rests on |
|---|---|
| COTP selectors, order of the messages | Source of S7CommPlusDriver and the Python family, which agree. The test server accepts it |
| Request to start TLS | The same frame in every source. The test server accepts it |
| Refusal to start TLS | One reply, of a CPU 1214C V4.2.2 without TLS, in the fixtures of s7commplus-lean. The tests here use a reply of the same form |
| TLS inside COTP | Source of both lines; the test server. TLS itself is `crypto/tls`, version 1.3 only, with X25519 and P-256: clients report that CPUs reset a connection that offers other groups |
| Creation of the session | What S7CommPlusDriver sends, without a client name and without a role. The test server accepts it, but does not look at what is in it |
| Reply with the session, values, frames, reassembly | 2,286 of the 3,530 cases used here of the corpus of s7commplus-lean ([provenance](internal/wire/testdata/s7commplus-lean/README.md)); the test server |
| Setup of the session, with the device name left empty | Source of the Python family, which says that CPUs refuse the name and that TIA Portal leaves it out as well. S7CommPlusDriver sends it. The test server accepts it |
| Subscriptions | [A table of their own](#evidence-for-subscriptions) |
| Access level | One recorded request and two recorded replies, of sessions with a session key. That a session over TLS has the same: source of both lines. The test server accepts the request. [All of it](ACCESS.md) |
| Closing the session | **The sources disagree.** See below |
| System events | Source of both lines. S7CommPlusDriver calls its rule for which of them end a session a guess |

### Evidence for browsing

No row was validated with a real controller. *Recorded*: in the replies of a CPU 1512C-1 PN with firmware V2.9 that s7commplus-python published. It is one CPU and one firmware, and whether the session was over TLS is not said. The test server is a simulator. *Declared*: it makes the reply from a declaration of its own. *Replayed*: it sends back the recorded types. That tests the requests and the way of asking, and adds nothing about the types. *Cases*: 859 made-up cases of s7commplus-lean for lists of members, lists of names and replies with a type. They compare numbers, types, flags, names and the types of structures, but not dimensions or the lengths of texts.

| Element | Recorded | Simulator | Else |
|---|---|---|---|
| List of the blocks: name and number of a data block | yes, two blocks | declared | |
| Function blocks, functions | no | declared | sources |
| Organization blocks for the program cycle and for cyclic interrupts, data types, technology objects | no | no | sources, own tests |
| Blocks of another class, such as other organization blocks | no | one made-up class | listed by name, with `Err`: the class is not known |
| An area without tags | no | no | S7CommPlusDriver says that its type has no lists then. This is the one place where missing lists are not an `Err` |
| Type of a data block | no | declared, replayed | sources |
| Request for one type by its id | no reply to it | yes; the Java server refuses it | reported: 37 of the 83 types of two CPUs over TLS, [as in the reply for all](#one-type-or-all-of-them); none of them refused, the others not asked for. S7CommPlusDriver has it (`GetTypeInformation`) |
| Request for all types | **yes**: the six recorded replies with types answer it | with replayed types; the Java server answers nothing else | both lines of sources |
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

The bounds, types and lengths in the recordings were compared with the TIA Portal sources of the same blocks, as far as those are public. The recordings are the best evidence here, but of replies only: each request rests on the sources and on what the test server accepts. They answer the request for all types, which this module sends only when a CPU [refuses the one for a single type](#one-type-or-all-of-them). `TestTogetherRecordings` gives them as the reply to that, and `TestTogetherLosesNothing` has CPUs of every mixture.

### Evidence for reading

No row was validated with a real controller. The columns are different kinds of evidence:

- *Recorded*: a reply of a CPU has it, by the word of the project that published the reply.
- *Simulator*: a known value was read by name from the test server of s7commplus-python.
- *Reported*: another project says that it saw this, and has no traffic of it. *PLCSIM*: s7commplus-python has the value as octets from PLCSIM Advanced, a simulator of Siemens, as a CPU 1511 with V2.9. *Ground truth*: 216 values of [s7-ground-truth](testdata/s7-ground-truth/README.md) with their octets, which its author says were read by name from S7-1200 and S7-1500 CPUs with s7commplus-python. For these two, the tests here put the octets into a value of the type that the sources name, so they check how a value is read, and not how it travels.
- *Sources*: source code of other implementations, or cases that were made up.

| Element | Recorded | Simulator | Reported | Sources |
|---|---|---|---|---|
| Request with addresses by number | no | yes | no | they agree |
| Reply with several items, good and refused | four replies of one CPU with V2.9 (a), said to be over TLS. They answer addresses by offset, not by name | yes | no | 196 cases of s7commplus-lean |
| Refusal of a single item | the same, and a CPU 1511-1 PN V2.9.9 | yes | no | yes |
| Bool, Byte, Word, DWord, Int, DInt, Real, LReal, USInt, UInt, UDInt, SInt, ULInt, LInt, LWord | no | yes | PLCSIM; ground truth | the type of the value |
| Char | no | **another type**, a Byte, which gives an `ErrValue` | PLCSIM; ground truth; written as a USInt (b) | S7CommPlusDriver has a USInt |
| String | `String[20]` of a CPU 1512SP F-1 PN V1.8.4, which has no TLS | `[254]` | PLCSIM; ground truth; written as an array of USInt (b) | the same form |
| WString | `WString[10]` of the same CPU | `[254]` | PLCSIM; ground truth; written as an array of UInt (b) | the same form |
| Date_And_Time | no | no | PLCSIM; ground truth; written as an array of eight USInt (b) | the same form |
| S5Time, Time, LTime, Date, Time_Of_Day, LTime_Of_Day, LDT, WChar | no | no | PLCSIM; ground truth | the type of the value |
| The 39 types of the system, `AOM_IDENT` to `DB_DYN` | no | no | the type of the value, for each of them (c); ground truth for seven | the type of the value |
| [Whole array](#whole-arrays), elements of 1, 2 and 4 octets | `Array[0..99] of DWord` of a CPU 1214C V4.2; 1 and 2 octets only as String and WString, which travel in this form | no: this server does not answer it, and the Java server refuses it | Real and Int, of two CPUs over TLS | yes |
| Element of an array of one dimension | no | yes | the numbers in TIA Portal, for a CPU 1512C-1 PN V2.9 | yes |
| Element of an array of more dimensions | no | two dimensions | the numbers in TIA Portal, for one array of Bool with standard access on that CPU | 278 made-up positions of s7commplus-lean |
| Rows of Bool in it are filled up to eight | the number of an element: no. The room that a matrix takes fits it (d) | one element; the number is from this suite | the same numbers in TIA Portal; elements read and written, for standard access only | yes |
| Member of a structure and of an element | no | one level | no | 64 made-up addresses of s7commplus-lean |
| Structure, `DTL`, array of more dimensions, by their parts: [the evidence](#structures-and-arrays-by-their-parts) | no | the Java server declares them, and this one replays one structure; more of its recorded types by hand; no `DTL` | PLCSIM: each of them, by its leaves; ground truth: three values of `DTL` by its members | yes |
| Tags of the inputs, the outputs and the bit memory: [the evidence](#tags-of-the-areas) | no | the server has none. Java server: yes | four CPUs, two of them over TLS | they agree |
| Tags of counters and timers: **left out** | no | neither server has one | no | no: S7CommPlusDriver has it as not done |
| The types of several data blocks in one request | no | both servers, by hand | two CPUs over TLS | yes |

- (a) The file names a CPU 1512SP-1 PN and gives the order number 6ES7 512-1CK01-0AB0, which s7commplus-python has as a CPU 1512C-1 PN. So the name or the number is wrong there, and it may be the CPU of the recordings for browsing.
- (b) `s7commplus/catalog.py` of s7commplus-python v0.11.0, above `_WRITE_FORMS`: a CPU 1512SP-1 PN V2.9 over TLS, and PLCSIM Advanced V8 as a CPU 1511 with V2.9 over TLS and with V2.8 without, accept these forms **when they are written**, and refuse the forms that this project sent before. That is the word of that project. How these CPUs send the values it does not say there.
- (c) `tests/test_s7_values.py` of s7commplus-python v0.11.0, `test_system_types_read_on_an_s7_1500`: the type of the value and the octets that an S7-1500 (6ES7 512-1CK01, V2.9) gave for a member of each type. `s7commplus/values.py` calls it a CPU 1512C-1 PN. The types agree with those here, all 39. It is a table that this project made, not a recorded reply.
- (d) In the recording `types_scalars_and_arrays`, with standard access, `Array[0..2, 0..4] of Bool` begins at 970 and the next member at 974: three octets, one for each row, and one to the next word; 15 bits without a gap would end at 972. In `types_structures`, with optimized access, `Array[0..1, 0..2] of Bool` begins at 210 and the next member at 226: 16 octets, as two rows of eight. An array that is filled up to 16 as a whole would fit this second one too: `Array[0..9] of Bool` before it also takes 16. Both show the room in the memory, not the number in an address. `TestRecordedMatrixOfBool` compares them.

### Evidence for subscriptions

No row was validated with a real controller by this project. *Recorded* is by the word of the project that published the octets; [which ones, and from where](internal/wire/testdata/s7commplus-python/README.md#parts-of-subscriptions). PLCSIM is a simulator of Siemens, and no CPU. *Reported* is what another project says that it saw, without traffic. *Simulators* are the servers of s7commplus-python v0.11.0 and of monindo v0.2.2, each tried with this module.

| Element | Recorded | Reported | Simulators | Here |
|---|---|---|---|---|
| The object that has the subscriptions: the second id in the reply that opens the session | a CPU 1215C V4.2, without TLS. The request of TIA Portal to PLCSIM is for such an object | no | both | that one, and no other |
| Request | of TIA Portal to PLCSIM as an S7-1500 V2.9, for its diagnosis, without variables; of S7CommPlusDriver, with one variable, to a PLC that is not named | s7commplus-python: a CPU 1214C and a CPU 1215C, both V4.2 and without TLS; node-red-contrib-s7-plus: S7-1200 V4.7, S7-1500 V2.9 and V4.1; s7commplus-rs v0.3.0: a CPU 1516-3 PN/DP V2.9.4, and not whether over TLS | both take it | the same octets, but for the ids, the cycle and the credit |
| Tags of the areas in it, with 3736 in place of 2550 | **no** | of the bit memory: s7commplus-rs names the CPU 1516-3 PN/DP above in its changelog, and the [test that it has for that](https://github.com/huishuo-infotech/s7commplus-rs/blob/1b9ebe3fd452b9eeb3e84041a31d9ef2fdd47646/tests/live_subscription.rs) subscribes to a clock of the bit memory. Of inputs and outputs nobody reports it | the Java server, all three areas; the other one has no tags | the same form as S7CommPlusDriver, OpenPEData, s7commplus-python, s7commplus-go and s7commplus-rs |
| Reply to it | **no** | node-red-contrib-s7-plus: the ids, and no object | the ids | only the return value and the first id are used |
| The id | `0x70400025`, TIA Portal, PLC not named; `0x7000103F` and `0x70001040`, PLCSIM | node-red-contrib-s7-plus has `0x70000C8A` in a test for a fault with an S7-1500 V4.1 | from `0x70000001` on, and from `0x70000380` to `0x7FFFBFFF` | `0x70000000` to `0x7FFFBFFF`. Another one is `ErrProtocol`, and is never deleted: data blocks, types, areas and the objects of a CPU have such ids. No source has the id of a subscription in an S7-1200, whose sessions have small ones |
| An object beside a refusal | **no** | S7CommPlusDriver: "the object is still created and should be deleted. At least deleting it, gives no error"; s7commplus-rs deletes it too | no id | deleted when the refusal has exactly one id, in the range above |
| A notification before the reply | no | no | no, both send it after that | kept until the id is known |
| Notification: number, counter, values | of TIA Portal, a watch table, PLC not named; two of PLCSIM | as for the request | both | `TestDecodeNotificationRecordings` |
| The time in it | two of PLCSIM | no | neither sends one | `Update.CPUTime`. Of which moment it is, no source says |
| First notification with every variable | no | S7CommPlusDriver, in a table of its tests | both | `Subscribe` waits for all of them, also in several notifications |
| Later ones with what changed, and nothing else | no | the same | both | |
| An empty notification in every cycle | no | S7CommPlusDriver, in a table of its tests; OpenPEData has the same; s7commplus-rs calls this mode a periodic heartbeat | **neither** | not needed, and no error when it stays away |
| The number: one more each time | numbers, in no two that follow each other | in another mode, says node-red-contrib-s7-plus, it also counts cycles without a notification | one more for each that is sent | a gap is `Missed`. This mode is not that other one |
| A number that begins again after the largest | no | no | no | taken for no gap |
| The counter of changes: which request it was | 1 and 2 | no | the one that was sent | another one is ignored: a late notification of a subscription that had the same id |
| Credit: after how many notifications the CPU stops | none, from TIA Portal; 10, from S7CommPlusDriver, which then asks for more | S7CommPlusDriver: both ways | both | none, so nothing has to be renewed, and the setting of an attribute is not needed |
| An error of a single variable: one octet | **no** | S7CommPlusDriver and node-red-contrib-s7-plus, the second after a download to an S7-1200 V4.7 and S7-1500 V2.9 and V4.1, once | both, the octet 0x13 | `RefusedError`, with that octet |
| Deletion by its id | the request, of S7CommPlusDriver | node-red-contrib-s7-plus: without the qualifier the CPU refused it, and went on sending | both | and never the object that has them: s7commplus-python reports for an S7-1200 V4.7 and S7-1500 V2.9 and V4.1 that nothing could be created after that |
| The least cycle | 900 ms and 100 ms | 100 ms: S7CommPlusDriver "seems"; s7commplus-go: CPUs refused 20 ms; node-red-contrib-s7-plus: a CPU refuses less; s7commplus-rs: 100 ms with the CPU 1516-3 PN/DP | 10 ms and 50 ms | 100 ms to one hour |
| How many variables | 1 | s7commplus-python keeps requests at 900 octets, since a CPU hung up after longer ones; s7commplus-rs: 500 with the CPU 1516-3 PN/DP | 1,000 in the Java server | 900 octets, which is about 40 variables |
| How many subscriptions | no | 250, in a note of node-red-contrib-s7-plus. CPUs have limits that can be read; this module does not read them | 8 in the Java server | 16 in a session. A CPU may refuse earlier |

What the simulators share with the other projects is said [above](#what-this-rests-on). So what both do is no proof, and where one of them differs from a CPU, no test here would notice.

### Evidence for generated code

| Part | Recorded | Simulators | Own tests |
|---|---|---|---|
| Comparison of a project with the types that a CPU sends | twelve arrays of `GT_Array_Opt`, of one CPU 1512C-1 PN, against the public source of that data block, by the word of the project that published both. Three others are not in the recording, or without their type, and `Bind` refuses them | both servers, against files that we wrote | a CPU that the tests imitate, made from the project with one difference each |
| Values of scalars and texts | as in [reading](#evidence-for-reading) | both servers; Char with one of the two | every type with a value |
| Values of structures, arrays of them, and two dimensions | none | the Java server; recorded types with values of our own, with s7commplus-python | yes |
| Values of user-defined types | none | none: no server declares one. `FlagWordArr` of the example is one in our own file only, and which type it has in the recording is not known | yes |
| Tags | none | the Java server: four | yes |
| `DTL`, dates, times, types of the system | none | no server declares them in these tests | yes |
| Subscriptions | as [above](#evidence-for-subscriptions) | the first values, both servers | yes |
| Code for public exports: it compiles, and has the names of the other generator | | | nine sets of files, 848 names with a value or a group |

The two servers [share sources](#what-this-rests-on). Neither declares a user-defined type; one of them replays one from a recording, for browsing. No value of one was read with generated code. What a CPU sends for a tag with a user-defined type, a data block that is an array, or a member of a type of the system is not known, so there is no name for these. **No CPU was tried.**

#### Whole arrays

`Read` asks for a whole array with the address of the member, without a number of an element. What is known of that:

- **Recorded.** The reply with `Array[0..99] of DWord` answers this very form: the [issue that it was posted in](https://github.com/gijzelaerr/s7commplus-python/issues/160) has the code that asked for it, `_build_symbolic_read_payload(0x8A0E0003, [0xA], …)`. A CPU 1214C V4.2, without TLS. `tests/test_s7_codec.py`, `TestCapturedDwordArray`, of s7commplus-python v0.11.0 has the octets.
- **Reported.** ["A whole 1-dim array read by its own LID returns all its elements in one item (REAL, INT and optimized Bool checked)"](https://github.com/gijzelaerr/s7commplus-python/issues/330): a CPU 1511-1 PN V2.9 and a CPU 1212C V4.7 over TLS. The same text says that the largest array that one read gives is not known. An array of Bool is not read here as a whole.
- **Not in the clients.** S7CommPlusDriver, s7commplus-python and the Java client ask for each element in their functions for names: the catalog of s7commplus-python "has no tag for a whole array" (`s7commplus/catalog.py`).
- **Refused by the Java server,** with 0x8020AB001992FF01. It is no CPU, and does not say why.

So the form stays, and for the other types with one, two or four octets it is concluded from these. After a refusal `Read` asks for the elements, and `Result.Parts` says that it did. The Java server gives them, and this is how its arrays are read here.

#### Structures and arrays by their parts

- **Each part** is a variable with an address of its own, as in the rows above. That an address of this form is right for a member or an element is their evidence, and nothing new is asked of the CPU.
- **That it is done this way** rests on other implementations. s7commplus-python [reads a structure, a user-defined type, a `DTL` and an array by all its leaves](https://github.com/gijzelaerr/s7commplus-python/pull/102), and says that this was tried with PLCSIM Advanced V8, which is a simulator of Siemens. s7-ground-truth says that "a DTL is read through its eight members".
- **The simulators.** The Java server declares an `Array[1..2, 0..1] of DInt`, an `Array[0..9] of Bool`, a structure in a structure, and an `Array[1..2] of Struct`. The server of s7commplus-python replays recorded types, and has the values of one structure. `make plus-harness` reads each of these as a whole, and compares it with its single values. By hand, on 2027-01-02, an `Array[1..2, 1..3] of DInt` and an `Array[0..2] of Struct` of the recorded types were read too, with a fixture that was extended by a value for each element. All had the values of the fixtures. Neither has a `DTL`.
- **A packed structure** is a form in which the sources read a whole structure at once. It is not used. No recording that we have shows one, and where its members are would have to be computed.

#### Tags of the areas

An address of a tag has the number of the area in place of that of a data block, and 3736 in place of 2550 for the part that has the values.

- **Sources.** S7CommPlusDriver, s7commplus-python, s7commplus-go and s7commplus-lean have the same numbers. s7commplus-python had 2551 before, and [changed it](https://github.com/gijzelaerr/python-snap7/pull/750) because CPUs refused that.
- **Reported, over TLS.** A software controller CPU 1507S F with firmware V2: Bool, Byte, Word and Int of all three areas ([python-snap7 #750](https://github.com/gijzelaerr/python-snap7/pull/750)). An S7-1200 with V4.1: Byte, Word and DWord of the bit memory ([#768](https://github.com/gijzelaerr/python-snap7/pull/768)).
- **Reported, without TLS.** A CPU 1512C-1 PN with V2.5: a Bool of the bit memory and a 32-bit value of the inputs, by name ([s7commplus-python #185](https://github.com/gijzelaerr/s7commplus-python/issues/185)). A CPU 1214C with V4.5, [with oddities](https://github.com/gijzelaerr/python-snap7/issues/735): it reset the connection after the first answer with tags, and not after one for a data block, refused an output octet that was 0, and gave an old value for an output that was forced.
- **The Java server** gives tags of these three areas. A Bool and an Int of the bit memory, a Bool of the inputs and a Byte of the outputs are read, with the values of its fixture. `make plus-harness` repeats it.
- **No recording** of a CPU has a tag.

If a CPU closes the connection after a request, `Read` returns `ErrDisconnected` and gives no values, also not the ones that came: the check is missing then. It does not connect again. That was reported of two S7-1200: of the CPU 1214C with V4.5 above for tags, and of the S7-1200 with V4.1 [after the first read of any symbol](https://github.com/gijzelaerr/python-snap7/pull/801), over TLS, the id of the type of a data block included. `Browse` reads these ids too, and would end with `ErrDisconnected` there as well. Neither was tried with this module.

#### Arrays of texts

An array of String or WString gives two numbers for each text. In the recordings these are the declared length and the octets that an element takes: 8 and 10 for `String[8]`, 4 and 12 for `WString[4]`. The Java server sends 10 and 0 for `String[10]`. This module follows the recordings: the member has an `Err` that says so, and its elements are not read. `TestBrowseTextArrays` holds that.

#### The Java server

With v0.2.2 of it, over TLS. `make plus-harness` repeats this, and [its table](interop/harness/known_test.go) has exactly what comes for the arrays of texts:

| What | Result |
|---|---|
| Session, the certificate pinned | pass |
| Access at the two levels that it has: 0, which is none of the numbers in [the table](#access) and for that server full access, and 4. At level 4 it refuses the list of the blocks | `AccessUnknown` and `AccessNone`; at level 4 `ErrAuthenticationRequired`, and nothing else is asked for |
| One type or one data block by its id | refused, 0x8020AB001992FFF4; all types, and the list of the blocks, answered |
| Scalars, elements of arrays of one and two dimensions, members of structures | pass |
| A whole array with one address | refused; read by its elements since v0.2.0 |
| Structures, arrays of structures and of two dimensions, as a whole | pass |
| Arrays of texts | refused with an `Err`: [the lengths](#arrays-of-texts) |
| Tags of the inputs, the outputs and the bit memory | pass |
| [Subscriptions](#subscribing): the first values, also of tags, and the deletion | pass; of a whole array with one address: refused, as above |
| Subscriptions: values that change; a program with another type, or without a member, loaded meanwhile; the ninth subscription | tried by hand with the same sources of the server, on 2027-01-02, and in no suite: the fixtures have no change. Every change or the last of several in a cycle came; `ErrStale` after the load, and no value of the other program; the ninth refused, and the session went on. The same for tags of the three areas that change, and after a load with another type or another place of one |

It differs from the server of s7commplus-python in more than that: it has Char as a USInt, and the other one as a Byte; S7CommPlusDriver has a USInt. Where the two differ, neither says what a CPU does.

The test server of s7commplus-python does not count the elements of an array: this suite tells it the numbers, and it answers for no others. So for elements and members it shows that addresses of this form are taken, and not that the numbers are those of a CPU.

**Limits of a request.** s7commplus-python says that a CPU 1215C V4.2 refuses more than 50 variables, and keeps requests at 900 octets. S7CommPlusDriver takes 20 until the CPU has told its limit. This module takes 20 and 900.

**Other implementations that were looked at** on 2026-12-31, for evidence of another origin. None was found:

- s7commplus for Go, C, Rust, Java, .NET and Node.js: from the maintainer of s7commplus-python.
- huishuo-infotech/s7commplus-rs and s7commplus-java: name s7commplus-rust as a source of their browsing, and have the same recording.
- DataLogXE/node-red-contrib-s7-plus, Tomoash/s7plus-open, giceratops/s7-commplus-ts: say that they are derived from S7CommPlusDriver.
- factorybyte64/OpenPEData: takes files from S7CommPlusDriver, and does not say where its knowledge of types is from. Its tests have no recorded S7commPlus traffic that we found.

None of those is evidence of its own for reading either.

### Not settled

- **Offsets and bit positions** of members are not in the result. The sources disagree on which octets have them for which firmware, and on the distance between the elements of an array of structures. Nothing here needs them.
- **The settings of a member.** `Flags` and `BitFlags` are what the CPU sent. The names of the four bits come from the sources; the recordings show them in their default state in data blocks, and changed in four members of an IEC timer, in a way that fits what these members are. No recording shows a setting that somebody changed in a project, nor a retentive member.
- **The number of the first request that reads.** S7CommPlusDriver begins at 1 and the Python family at 0, and both say that CPUs answer. This module begins at 1. It does not check the number in a reply.
- **The number after 65535.** Each request has a number of 16 bits. After the last one this module sends 0, as the Python family does; S7CommPlusDriver goes on with 1.
- **A block without a type.** The sources say that the CPU gives 0 for a block that is only in the load memory, and leave such a block out. Here it is in the list, with `ErrNoType`.
- **What fits a type.** A member is refused, with `Err`, when it has a layout that members of its type are not known to have: a number with the fields of a structure, or a structure without the id of a type. Members that share a name or a number have an `Err` as well: they cannot be told apart.
- **The checksum of a symbol.** An address has one, and with 0 the CPU compares none, say the sources. The checksum that comes with a member is not the one: s7commplus-python reports that PLCSIM Advanced V8 refused it. OpenPEData and node-red-contrib-s7-plus have a formula for the right one, and say that a CPU refuses the item when it does not fit; the second one says that it was checked with S7-1200 V4.7 and S7-1500 V2.9 and V4.1. We cannot test that: the server computes none, and no recording has one. So it is not used, and `Read` asks for the types again instead. In the formula of node-red-contrib-s7-plus are the names, the types and the lower bound of an array, and not the upper bound, the length of a text or the name of the data block. So it would not replace all of the comparison.
- **When a program was changed.** A type has the time of its change, in a recorded attribute. aleph-us/s7commplus reads two times of the data block, of the change of its interface (attribute 2543) and of the last load (8067), as items of the request for the values, and drops the values when one of them is another one. That would save the requests of the check. It would also see a block that was changed and loaded back, if a load always sets the second time. s7commplus-python says that S7-1500 CPUs with V2.9 and V3.0 have both, and asks for them in another way. No recording that we have shows what a download does to them, nor a change of a type that the block uses, so nothing here rests on them.
- **What a CPU does during a download.** No source says it. Values and types come in requests of their own.
- **Subscriptions.** No recording shows the whole reply to the request, an error of a single variable, a credit that runs out, or what a CPU does with a running subscription during a download. Nor does one tell whether a CPU ends a subscription by itself, and how. [What is known of each part](#evidence-for-subscriptions).
- **Names that are not ASCII.** A CPU sends UTF-8, according to s7commplus-python. Its test server sends UTF-16. This module takes a name with a zero octet for UTF-16. That fits every name of a CPU, but not a name of the test server without one letter below U+0100.
- **The request that deletes the session.** S7CommPlusDriver sends the id of the session, a qualifier and a counter; the Python family sends four zero octets. This module sends the first form, since it names what to delete, as both lines do for a subscription. `Close` waits for the reply, within `Config.CloseTimeout`, logs it, and closes the connection whatever it says. If a CPU does not take the request, the session may keep its place in the CPU until the CPU notices that the connection is gone.
- **Keep-alive.** No source has a message with which a client keeps a session alive. This module uses the keep-alive of TCP (`Config.KeepAlive`), and reads the system events that a CPU sends by itself. Whether a CPU ends a session in which nothing is asked for a long time is not known. If it does, there are two ways: a harmless read at an interval, which a program can do with `Read`, or what a recording shows TIA Portal or a panel to do.
- **Empty COTP data units.** Several S7 clients skip units without data as a keep-alive. go-cotp refuses them, so one would end the session. No recording with one is known.
- **Values that are refused.** Arrays of numbers of variable length, arrays of eight octets for each element, and packed structures are not read when they come as one value: such an array is asked for by its elements. If the reply that opens a session has one, `Dial` fails with `ErrProtocol`.

## What is held by tests

Tests hold these properties. They compare the exported names with their signatures, and the places that build and send requests, with lists: a change there fails until somebody changes the list. The CPU that the tests imitate looks at every request that it reads, in every test.

| Property | Test |
|---|---|
| Seven functions of the protocol can be sent. Three read. The other four start TLS, create the session, complete it and delete it. Two of these also create a subscription of values in the session, and delete one that the CPU gave it; no other object, and no subscription of alarms. The one that could write a value, SetMultiVariables, is sent once in a session, with the session itself and its attribute 306 as the address | `TestRequestsThatCanBeSent`, `TestFunctionInRequests`, `TestSetupSessionAddress` and `TestSubscriptionRequests` for the encoders; `TestPlacesThatSend` for where they are used, and that nothing changes a request; `scope` in [scope_test.go](scope_test.go) for what arrives |
| Nothing exported writes a value or takes a password: no function, method, parameter, field or variable | `TestExportedAPI`, with all of it in [api.txt](testdata/api.txt); `TestNoPasswordAndNoWrite` for the names |
| The certificate is checked unless `InsecureAcceptAnyCertificate` is set. A `Config` that says nothing about it is refused before anything is sent | `TestCertificateCheckIsTheDefault`, `TestCertificateRefused`; `TestWarningWithoutCheck` for the warning in the log |
| When a session cannot be opened, nothing more is sent and no second connection is made | `TestNothingElseIsTried`, `TestNothingElseIsTriedWithoutAccess`. After a TCP connect that was refused nobody is there to see a second one, so for that it is only `TestPlacesThatSend`: one place connects, in no loop |
| Package `plus` does not import classic S7comm, nor a package other than `net` and `crypto/tls` that connects by itself. Package `typed` adds no package of go-s7comm to that, and package `gen` imports `project` only and reaches no network | `TestDependencies` here and in `typed`, `TestOffline` in `gen` |
| Package `typed` asks a CPU with `Session.Read`, `Session.Poll` and `Session.Subscribe` only. Generated code has names and types, and nothing that writes | `TestPlacesThatTalk` in `typed`, `TestReadOnly` in `gen` |

They find changes of these kinds, and are no proof that no other way exists. They show what this module does, and nothing about what a CPU does with it.

## Reports from a controller

**We ask for them.** They are how this module gets to know more CPUs and firmware versions. If you have a CPU that you may use for it, please say what happened, whatever it was. "The session does not open" is worth as much as "it works", and a wrong value without an error is worth the most.

**Which CPU.** Only one that you are allowed to test, that is not in production and controls nothing: on a desk or in a laboratory, best with a project made for this. The module writes no value and does not start, stop or load anything. But it does create a session in the CPU and delete it, and it asks as fast as the CPU answers. What that does to a CPU under load is not known.

**What to do**

1. Run the command `plus-report`. It needs Go 1.26 or later, and nothing of this repository:

   ```sh
   go run github.com/otfabric/go-s7comm/plus/cmd/plus-report@latest -address 192.0.2.10 -ca authority.pem
   ```

   `-ca` is a file with the certificate authority of the TIA Portal project, in the form PEM. In its place, `-pin` takes the SHA-256 of the certificate of the CPU, 64 hexadecimal digits, for example when the certificate does not have the address that you use. One of the two is needed: [the certificate](#the-certificate) is always checked. `-timeout` is 5 minutes.

   It opens one session, asks for the access level and for the names and types, and closes it. It reads no value, and has no option for a password. It prints the versions, the order number and the firmware that the CPU gives, its access level, how many blocks and tags it listed, and each reason why something is missing or why there is no session.

   **With v0.1.0, read the output before you post it.** The line `CPU:` has the text with which the CPU names itself as it came: leave only the order number and the firmware in it. What the command writes about a wrong option repeats that option, which can be the name of a host: do not post that. And v0.1.0 can end with 0 after `-timeout` or Ctrl-C: when a line has `context deadline exceeded` or `context canceled`, say that the report is not complete. Later versions do these three things themselves.

   It prints no names and no values of the project, and of an error only what kind it is and at which stage. **The errors of this module and of Go say more:** they can have the name of a certificate authority, names and addresses that are in a certificate, the name of a host, and addresses of the network. So take these four out when you send an error of your own program.
2. Read some variables by name, as in `ExampleSession_Read`, and compare them with a watch table in TIA Portal. Tags, whole structures and arrays, and dates and times are the least tested.
3. Fill in [the form](https://github.com/otfabric/go-s7comm/issues/new?template=plus-controller-report.yml).

**What to send:** the CPU with its order number, the firmware, the version of TIA Portal, the access level that is set in the project, the version of this module, what worked, and what failed, with the output of the command. An error of another program only without the names and addresses in it.

**What not to send:** passwords, or a recording of a login; certificates with their keys, TLS key logs; contents or names of a project, which the name of its certificate authority can be; names of hosts, addresses, serial numbers; names of people, companies or plants. The issues are public. If a secret did get out, replace it: deleting the text does not take it back.

How this project would test with controllers itself is in a [plan](../docs/CONTROLLER-VALIDATION.md), which is proposed and not approved. Its rules for a laboratory are good ones for a report too.

### What becomes of a report

It gets a line here, with a link to the issue, marked **reported by a user, not checked by us**. It does not change the column "Real controller" in the [matrix](../docs/FEATURE-STATUS.md#module-plus-s7commplus), nor any other statement here about what works. Only what this project has checked itself does, and then it says how that was done.

| CPU and firmware | TIA Portal | Version | Access level | What was reported | State |
|---|---|---|---|---|---|
| none yet | | | | | |

### Recordings

A recorded session would be the first public one over TLS that we know of, and could be a fixture for the tests. **Do not attach one to an issue.** Say in the form that you could make one, and wait for the answer. The conditions are:

- **From a laboratory.** A CPU that controls nothing, with a project made for the recording, and nobody's production data in it. Do not record a plant for this.
- **Authorized.** You may record the device, and whoever owns the recording agrees that it is published under a licence that this repository can use.
- **Without secrets.** No passwords, password hashes, private keys, certificates with their keys, TLS key logs or session keys, and nothing that is used in production, encrypted or not. Decrypt on your side, and use a certificate and a project that you throw away afterwards.
- **Without a login.** Such a recording holds what is needed to guess the password. It needs an arrangement of its own with the maintainer first ([what it could be for](ACCESS.md#what-would-reopen-the-login)).
- **Clean.** What is needed are the S7commPlus messages after TLS was removed, as hexadecimal text, and not the network traffic: a capture file also has addresses of the network and the hardware, times, and other traffic.

To clean it:

1. Best have nothing to clean: names such as `Block1` and `Value1` in the project, no comments, and a device name that says nothing.
2. Replace a text by another one with as many octets. The messages have lengths in them, and would not be readable otherwise. This holds for names, comments, values of texts, and serial numbers.
3. Unpack the parts that are compressed, or leave them out. According to the public sources, a CPU compresses the contents of program blocks with zlib, and with dictionaries that are not in the message; other parts may be compressed too. The search of the next step finds nothing in them, whatever they say. A message with a part that you cannot unpack has to go as a whole.
4. Then look for the old texts in the result, as UTF-8 and as UTF-16, and for the addresses as text and as octets. Finding nothing is no proof: read what is left.
5. Write down what was changed, and that the rest is as it was recorded.

This module has no function that records. We can say in the issue what fits your case.

## Limits on what a CPU can send

| What | Limit |
|---|---|
| Message, all fragments together | 64 KiB; 4 MiB for a reply to `Browse` or `Read`; 16 MiB for the one with [all types](#one-type-or-all-of-them). More ends the session, but for a reply with all types or blocks that is asked for after a refusal: that is passed over, without keeping it, up to 64 MiB, and ends the session when it has more |
| COTP data unit, reassembled | 32 KiB |
| Objects and structures inside each other | 32 |
| Objects, members and names in one reply | 65,536 of each; 524,288 members and names in the one with all types |
| Name of an object | 1,024 octets; of a member 255, by its layout |
| All replies to one `Browse` | 64 MiB, and the one with all types |
| Types in one `Browse` | 16,384 |
| Members in one `Browse`, of all types together | 524,288, which take up to 80 MiB, and their names more |
| Types inside each other | 32. A type that has itself as a member is over it |
| Variables in one `Read` | 16,384. Each part of a variable counts as one, and so does each element of an array that the CPU refused as a whole |
| Parts of one variable | 4,096, with 4 MiB for their names |
| One value | 1 MiB in a reply. That is also what is asked for with one request |
| All values of one `Read` | 16 MiB in the results. A date takes 24 octets there on a machine of 64 bits, and 20 on one of 32 |
| One request of `Read` | 20 variables or parts, 900 octets |
| Requests for values that one `Read` sends | 24,577. When a request is refused as a whole, or its reply cannot be read, each variable in it is asked for alone. So a CPU that refuses 16,384 variables causes 17,204 requests: 820 with 20 variables, and one for each. 24,577 is with addresses so long that only two fit into a request, when elements are asked for after a refusal. One more request, for the access level, follows when no value came |
| Requests of the check in one `Read` | one for each block, one for the types of each 20 blocks, and one for each type on the way to a variable that gave a value. When the CPU refuses the types of several blocks together, one more for each of them |
| Requests for all types or all blocks | one of each in a call, and one for the access level before the first of them |
| Replies, types and members in one `Read` | as for one `Browse` |
| One subscription | the variables that fit in a request of 900 octets, about 40; values of 32 KiB together; a queue of 3 to 1,024 updates, 16 by default, each with a variable once, and of 16 MiB in memory: each variable is counted with 256 octets and its largest value in Go |
| Subscriptions of one session | 16. One that was closed counts until the CPU has said that it deleted it, and so does one that the CPU gave an unusable id. In memory that is 256 MiB at most, when all queues are full of large values |
| Notifications before the reply to the creation | 4 are kept, of 64 KiB each at most; the numbers of the others are told as `Missed` |
| Checks of a subscription | one at a time, with one request at a time, whatever the CPU sends; none when nothing came, apart from the one every `CheckInterval`; each may take one minute |
| Opening | `Config.OpenTimeout`, 10 s by default |
| Closing | `Config.CloseTimeout`, 2 s by default |

Every length is compared with the octets that are there before it is used. Data that arrives in the clear behind the reply that starts TLS ends the opening.

What happens above a limit of `Browse`:

- **The session ends** when a message is over 4 MiB. A reply with all types that is over 16 MiB does not end it: the rest of it is read and dropped, and the types are asked for by their ids. That waits for the end of the reply, or of `ctx`. After the end of `ctx` the rest is still read, because the next reply comes behind it, and the next call waits for that.
- **The session ends too** when such a reply has more than 64 MiB, whether a call still waits for it or not, and `Err` says so. Otherwise a reply that never ends would be read for as long as it comes. 64 MiB is also the limit for all replies to one `Browse`: types that take more would be too much for it in any way. `Close` does not wait for the end of such a reply, also when nothing more of it comes: it closes the connection, without asking the CPU to delete the session.
- **`Browse` fails** with `ErrLimit`, gives no part of the program, and the session goes on: the limits for one `Browse`, types inside each other, and every limit in the list of the blocks but the length of a name.
- **One item has an `Err`**: a type whose reply has too many members, names or objects, or too many levels in it, and a block with a name that is too long. When that is the reply with all types, each type has it that the CPU also refuses by its id.

`Browse` does not expand arrays or shared types, so the result grows with the replies and not with what is declared. A program that walks it and expands them should have a limit of its own.

What is asked for is known before a request is sent: `Read` fails with `ErrLimit` and sends nothing when there are too many variables, or when their values could be too much. A single array that is too large, and a variable with too many parts, are refused by `Program.Variable`. A CPU that sends more than was asked for gets no memory for it beyond the message.

`Info.Device`, all names from `Browse` and the text of a system event come from the CPU as they are. Quote them before you show them.

## Tests

| Command, in the root of the repository | What |
|---|---|
| `make plus` | Linters, vulnerabilities, tests with the race detector, coverage. Part of `make check` |
| `make fuzz` | Every fuzz target of both modules |
| `make plus-example` | The same for the example with a project. Part of `make plus` |
| `make plus-interop` | Against the test server of s7commplus-python v0.11.0, in a container that is built from pinned parts. Needs Docker |
| `make plus-harness` | Against the two servers of s7comm-interop v0.12.0, the Java server and s7commplus-python, with the fixtures of that repository. It builds both images. Needs Docker. [What it compares](../TESTING.md#the-two-servers-of-s7comm-interop) |

Results: [INTEROPERABILITY.md](../INTEROPERABILITY.md#s7commplus-module-plus).

## Licence

MIT, as go-s7comm. Nothing here is copied from sources under GPL or LGPL; they were read for facts. One test compares six checksums, with the names they belong to, with those that node-red-contrib-s7-plus (LGPL) and OpenPEData (MPL) published: numbers, and no code. The decoder cases and the recorded replies to reads are from s7commplus-lean, under its [MIT licence](internal/wire/testdata/s7commplus-lean/LICENSE), the other recorded replies from s7commplus-python, under its [MIT licence](internal/wire/testdata/s7commplus-python/LICENSE), and the values from s7-ground-truth, under its [MIT licence](testdata/s7-ground-truth/LICENSE).
