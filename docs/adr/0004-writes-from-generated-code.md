# ADR 0004: Writes from generated code need a marker in the data block, and somebody who authorizes them

- Status: Accepted (maintainer, 2026-12-31), after three reviews. They approved the direction on 2026-12-30 and decided on 2026-12-31 that every doubt refuses the write (points 6 and 16), and that no document promises more than the library does (point 19). Their review of the merged code on the same day asked for the write policy in the marker (points 8 and 9) and for a reader that drops no restriction (point 7), and a second one for every container of an export and for types told apart by identity (points 6 and 7)
- Date: 2026-12-30

## Context

[ADR 0001](0001-project-model.md) permits a write method for a `verified` layout (point 15). Verified means that the computed offsets are those that TIA Portal shows. It says that the project was understood. It says nothing about the controller.

A classic controller does not say which project it runs, and it does not know what a client means by a byte. A write to the wrong place succeeds. So the question is what has to be shown before a write is sent, and what remains that nothing can show.

What a controller can be asked:

| Question | What the answer is worth |
|---|---|
| How long is the data block? | Another length shows another block. **The same length shows nothing**: two versions of a project can have blocks of one length with another order in them. Recorded for S7-300 CPUs only |
| What is in the bytes at this place? | What the program or somebody else put there |
| Is there an identity of the project? | Classic S7comm has none |

So the project has to carry its own evidence, in bytes that can be read.

## Decision

### Three separate things

1. **Eligible, authorized and safe are three things, and this library decides the first only.**

   | | Says | Who decides |
   |---|---|---|
   | Eligible | The value has a known place, the project does not restrict it, and the data block carries the marker of this layout | Generator and runtime |
   | Authorized | This write, with this value, may be made now | The program that uses the library, for each write |
   | Safe | The process can take it | The PLC program, its interlocks, and the people who run the plant |

   A write that is eligible is not authorized by that, and one that is authorized is not safe by that. Generated code is no safety function and replaces no interlock. The documents and the comment in the generated file say so.

### Which values

2. **Nothing by default.** `gen.Options.Writable` lists each value by its full name, such as `Motor.Limits.High`. There is no pattern and no "all".
3. **A value in the list that cannot be written is an error, and there is no code.** It is not left out: somebody asked for it and has to know.
4. Only a value that has all of these:
   - its data block has a number and a layout that is `verified`, and the project says that it is no part of a safety program, see 6;
   - it lies in a data block. Inputs, outputs, markers (`M`), timers and counters are read only;
   - it is one value of an elementary type: Bool, the integers, the bit strings, Real, LReal, Time and LTime. Also one element of an array, or a member of a structure;
   - nothing restricts it, see 5.

   Whole data blocks, structures and arrays are not written: that would put old values over those that the PLC program has changed since. Strings, characters, dates and times of day, and hardware identifiers come later, if at all.
5. **A restriction counts for everything in it.** A value is refused when it, or any structure, array or type that it lies in, or its data block, has one of these: `ExternalWritable`, `ExternalAccessible` or `ExternalVisible` not true; `UserReadOnly`, `HmiReadOnly` or `CodeReadOnly` not false; the block attribute `IsWriteProtectedInAS` or `IsOnlyStoredInLoadMemory`; the keywords `READ_ONLY`, `UNLINKED` or `KNOW_HOW_PROTECT`. Whether a CPU enforces them for PUT/GET is not known here. It does not matter: the project says that nobody outside should write there.
6. **A data block has to say that it is no part of a safety program. What says nothing is refused.** The library must not write to one. An export in XML has the attribute `ProgrammingLanguage`; for blocks of a safety program its value begins with `F_`, and [Siemens](https://docs.tia.siemens.cloud/r/en-us/v20/tia-portal-openness-api-for-automation-of-engineering-workflows/export/import/importing/exporting-data-of-a-plc-device/blocks/exporting-failsafe-blocks) describes that a block without the prefix is imported as a standard one. A public export of TIA Portal V19 has `F_DB`. Only the value `DB` is accepted, and every other one is refused, known or not. **A source file (`.db`) does not have the attribute, so no data block from a source file can be written.** It can be read. There is no option to state it by hand.
7. **What the reader did not understand refuses the block.** When `Project.Issues` has anything about the data block or a type in it, none of its values can be written. For that the reader of XML exports drops nothing of a data block or a type without a word. It knows each container of the format, from the element of the block down to the text of a comment, with its elements and its XML attributes. What it does not know is an issue of that block or type; so is an attribute without a value, one that is there twice, and a restriction in a place that the model does not have. What it does not know of a file itself (`Document`, `Engineering`) counts for **every data block of the project, also for those from its other files**: nothing says what it is about. Among 919 public exports one has such an issue.

   **Every type in the data block counts, however deep.** A data block and a type can have the same name, so the search tells types apart by what they are and not by their names. An issue has a name only: when a data block and a type share it, it counts for both.

   Not covered: objects of the file that are neither a data block nor a type, such as a function block, are left out as a whole and listed as left out. That does not refuse a data block.

### The marker

8. **A data block with writable values carries a marker, always.** It is its last member:

   ```text
   LayoutMarker : Array[0..4] of DWord;
   ```

   with these start values, which `gen.Marker` computes and a person enters in TIA Portal:

   | Element | Has |
   |---|---|
   | 0 | `16#53374D02`: the letters `S7M`, and the version of the format, 2 |
   | 1 to 4 | The first 128 bits of SHA-256 over `s7-marker/2`, a line feed, the digest of the layout (`project.Layout.Digest`, format `s7-mapping/1`), a line feed, and the digest of the write policy (format `s7-write-policy/1`), both in hexadecimal |

   **The policy is what the project says about who may write to the data block.** A project can forbid writes to a value and leave every offset as it was. Without the policy in the marker a program from before would find its marker and write. So every restriction of points 5 to 7 is in it, with the member, structure, array, type or data block that has it; the language of the block; and what the reader did not understand. One restriction that comes, goes or moves stops every program that was built before, also for the values that nobody restricted. A default that is written out, a comment, and the name of a type change nothing.

   *Clarified 2027-01-01:* it stops them when the new marker is **in the controller**, and not when it is in the project. A download can keep the old one: see [When a download keeps the old marker](#when-a-download-keeps-the-old-marker).

   The digest of the policy is SHA-256 over this text, in hexadecimal. Strings are quoted as Go's `%q` does, names and values of restrictions are in lower case, and each line ends with a line feed:

   - `s7-write-policy/1`;
   - the restrictions of the data block itself, sorted: `name "value"`, or a keyword alone;
   - for each issue in it: `issue "member" "reason" "text"`;
   - `ProgrammingLanguage "value"`, when it is there;
   - for each member with a restriction on it or in it, in the order of the declaration: `member "name" "its restrictions" inner`. `inner` is the SHA-256 of the same text for its type or its structure (restrictions, issues, members), and empty when that has none.

   The digest of the layout covers the name, number and length of the data block, and the name, type and offset of every value, with the marker itself. It leaves start values out, so entering them does not change it.
9. **The generator refuses a block whose marker is missing or is not the current one,** and the error has the values to enter. So the project, the manifest and the code cannot differ when the code is made.
10. **Why 128 bits and not 32.** Among some 77,000 layouts the chance that two have the same 32 bits is one half. With 128 bits it is no longer a thing to plan for. The marker is made against accidents. It is no signature: everybody who can write to the data block can write the marker, and everybody can compute it.
11. **Another format gets another version.** Code that knows a version refuses every other one. A change of a digest format is a new version too, because it is in the hash. Version 1 had the layout only. It was in no release, and its markers are refused.
12. **Why the last member.** A change that makes the block longer or shorter moves the marker, so old code no longer finds it, even when nobody renewed it. The block also gets an even length by it, and so one that `Block.Check` can compare.
13. **Nothing here writes the marker.** The generator refuses it in the list, the runtime refuses a value that touches it, and there is no function that repairs one. It is put there with the project.
14. **What is compared is the value at run time, not the start value.** The generator sees the start value in the project; the runtime reads what the data block holds now. The two can differ: the block was not loaded, it was loaded and kept its old values, the PLC program or an operator changed it. Every one of these refuses the write, and none is repaired. *Clarified 2027-01-01:* this is about code made from the project as it is now. Code from before finds the marker that it was made with when the block kept its old values, and writes: [below](#when-a-download-keeps-the-old-marker). In the project the marker should have `ExternalWritable` off, and no program should write it.

### Before every write

15. Each write does this, in this order. What fails ends it, and nothing was written:

    1. The value is encoded. NaN, infinity, and what does not fit the type exactly are refused.
    2. The program authorizes it: `typed.NewWriter` takes a function that is called for every write, with name, place, type and value. Without one nothing can be written. *Added 2027-01-02:* an authorization is for now. It is void, and the write is not sent, when another write of the value was sent or tried since the function was called, when `Resolve` was called for the value since then, or when the write then waited more than 10 seconds for its turn. (From v0.35.0 on, when more than 10 seconds have passed from the answer until the write is sent, with the checks of the data block in them, also when the computer slept in between.) It counts from the call and not from the answer, because the function decides on what was true when it was asked. `ErrAuthorizationExpired` tells this from a refusal.
    3. The controller is asked for the length of the data block.
    4. The marker is read.
    5. One request with one value is sent. A Bool is sent as one bit, so its neighbours are not touched. A connection with a PDU so small that the value needs two requests gets none.

16. **What permits a write:**

    | Evidence | Decision |
    |---|---|
    | The right marker, and the right length | Eligible, and subject to authorization |
    | The right marker, and the controller does not tell the length, for whatever reason. That includes "service not implemented" (error `0x8104`) | Refused (`typed.ErrUnverified`) |
    | Another length | Refused (`typed.ErrBlock`) |
    | The controller says that there is no such block, or answers about another one, or the answer is not understood | Refused (`typed.ErrUnverified`) |
    | No marker, a stale one (of another layout, or of other restrictions), or one of another format | Refused (`typed.ErrMarker`) |
    | The marker cannot be read | Refused (`typed.ErrUnverified`) |

    There is no option that turns one of these off. **What is not known refuses.** No recording of a real controller shows that `0x8104` means only that the service is missing, so it is no evidence for anything. Only S7-300 CPUs are recorded telling the length. A CPU of another family that does not tell it cannot be written to with this. That can be looked at again when there is reliable evidence for that family.
17. **For every write, not for a connection.** A connection that was made again, or a project that was loaded in between, is seen by the next write.

### The outcome

18. Every write has one of four outcomes, and an error with all but the first:

    | Outcome | Means |
    |---|---|
    | `acknowledged` | The controller reported success. **It does not say that the value is still there**, that the PLC program uses it, or what the process does |
    | `refused` | The controller rejected the write |
    | `unknown` | The request was sent, and nothing says whether it was carried out |
    | `not-sent` | No write was sent |
19. **This library sends nothing again after `unknown`. A program must not either, and the library can prevent that only in part.** What it does, and where that ends:

    | | Does |
    |---|---|
    | `client`, `Session` | Send each write once, and run an operation once |
    | The `Writer` that sent the write | Remembers the value and refuses to write it (`typed.ErrUnresolved`), until the program calls `Writer.Resolve` for it |
    | Another `Writer`, a new one or one that was there, also for the same client | **Knows nothing of it, and writes** |
    | The program after a restart | **Knows nothing of it, and writes** |
    | `client.WriteItems` and the other functions of `client` | Do not ask a `Writer` |

    So a new `Writer` goes around the restriction. That is a property of it and not a way to use: a program makes one `Writer` for each controller and keeps it as long as it runs. One that must remember for longer has to store by itself, before each write, that there is one, because it can also end between the write and the answer. A memory for the whole process was not chosen: it would have to know that two clients reach one controller, and it would still end with the process, so it would only look like a guarantee.

    `Resolve` is for a program that has found out what happened. It checks nothing.
20. **There is no read-back that calls itself a confirmation.** A program that wants to see the value reads it, and gets the value of that moment.

### The API

21. `typed.Writable[T]` is a type of its own. `typed.ReadOnly[T]` never gets a write method, so that the wrong use does not compile.
22. A client that is restricted to reads (`client.WithAllowedJobs`) refuses the write before anything is sent.
23. All of it is experimental, like `gen` and `typed`.

## What this cannot prevent

- **A change between the check and the write.** The marker is read in one request and the value is written in another. S7comm has no request that does both, so a download or a program that changes the block in between is not seen. The marker is read last to make that time short. It cannot be made zero.
- **A change with the old marker in it.** Somebody changes the order of two members of one length, or forbids writes to a value, does not renew the marker, and loads the block. New code cannot be made from that project (9). A program that was built before finds its marker and the right length, and writes: to the wrong place, or to the value that is now forbidden. Only the people who load the project can prevent it: the marker is renewed with every change of the block, and the check of point 9 belongs in the release of the PLC project.
- **A download that keeps the old marker** (clarified 2027-01-01). The marker was renewed in the project, and the controller still has the old one: [below](#when-a-download-keeps-the-old-marker).
- **A repeated write after an unknown outcome** by a new `Writer`, after a restart, or past the `Writer` (19).
- **A safety block that the export calls `DB`.** Point 6 rests on what Siemens documents, and on one public export that has `F_DB`.
- **A decision that is not in the project.** The marker has what the project says. It does not have `gen.Options.Writable`: a program that was built with a longer list still writes what was in it. Whether a block can be reached with OPC UA or the web server (`DBAccessibleFromOPCUA`, `DBAccessibleFromWebserver`) is not taken for a restriction.
- **The wrong controller.** Two machines with one project have one marker. It identifies a layout, and neither a controller nor a plant.
- **Intent.** No part of this is authentication. S7comm has none, and whoever reaches the controller can write without this library.
- **A value that fits its type and harms the process.** The project has no limits for values. The function of point 15 and the PLC program are the places for them.

### When a download keeps the old marker

*Clarification of 2027-01-01 to points 8 and 14. No decision changes with it, and neither does what the library permits or refuses.*

The marker is a start value in the project and an actual value in the controller. Entering a new one changes start values only. Siemens describes what a download does then:

| Download | Siemens says |
|---|---|
| In RUN, the structure of the block is the same | The actual values of all tags stay. A changed start value acts from the next change from STOP to RUN ([Editing data blocks in online mode](https://docs.tia.siemens.cloud/r/en-us/v21/programming-data-blocks/online-and-diagnostic-functions-for-data-blocks/editing-data-blocks-in-online-mode), V21) |
| In STOP | Tags that are not retentive get the new start values with the next start. Retentive ones keep their actual values (the same page). For the S7-1200 and S7-1500, another page says that they keep them only when *Software (changes only)* was loaded and the structure is the same; on the S7-1500 also after a change within the memory reserve ([Introduction to downloading blocks](https://docs.tia.siemens.cloud/r/en-us/v20/compiling-and-downloading-plc-programs/downloading-blocks-for-s7-1200/1500-s7-1200-s7-1500/introduction-to-downloading-blocks-s7-1200-s7-1500), V20) |
| In RUN, the structure is another one | All tags get their start values, except when a memory reserve of the block takes the change (the first page) |

Neither page says whether a changed restriction counts as a change of the structure. If it does not, **the old marker staying in the controller is what these pages describe for a download in RUN, also in a block that is not retentive, and for a retentive block in STOP as well.** None of this was tried with a CPU here.

Then code from the new project is refused, which is right. **But a program that was built before finds its marker and the right length, and writes, also the value that the project has restricted since.** `TestWriteLimitationControllerKeptItsMarker` shows it against our own server. It shows the same when two members of one type have changed places, which would be a write to the wrong value. Whether a controller can be in that state is not known: the first page says that all tags get their start values when the structure changes in RUN, and for STOP the two pages do not say the same about retentive tags.

What to do is in [Commissioning](#commissioning), points 1, 3 and 4.

## Commissioning

Before a program writes to a controller, somebody who is responsible for it does this, and does it again after each change of a data block or of who may write to it:

1. Stop every program that was built from the project before and can write. *(Added 2027-01-01.)*
2. Enter the marker in TIA Portal, generate the code from an XML export of that same project, and load the project.
3. Check that the marker **in the controller** is the one of the new project: with `s7commctl compare marker` (below), or with the new code (`typed.Block.CheckMarker`). Check also that known values are where they should be. That reads only.
4. When it is the old one, the download kept the actual values. *(Added 2027-01-01.)* See to it that the data block gets its start values, and do point 3 again. For tags that are not retentive, the next change from STOP to RUN does that, says Siemens; for retentive ones it describes a rebuild of all blocks and *Download and reset PLC program*, **which sets all tags to their start values, and on an S7-1200 or S7-1500 puts the CPU into STOP**. Somebody who knows the process decides when and how.
5. Start programs that can write only after point 3 has succeeded. One that was built before is refused from then on, and has to be built again.
6. Decide which interlocks in the PLC program limit each value that can be written.

With [s7commctl](https://github.com/otfabric/s7commctl) v0.18.0 or later and nothing but the export, for a data block `Drive`; give `--block` for each data block that programs write:

```sh
s7commctl compare marker ./export --manifest plant.json --ip 192.0.2.10 --rack 0 --slot 1 --block Drive
```

It reads the marker and the length of the data block, compares them with those of the project, and writes nothing. Point 3 has succeeded only when it ends with exit code 0. `mismatch` is another marker or length. `insufficient evidence` says that something could not be read or was not told, for example by a controller that does not tell the length; generated code refuses to write there as well. The result is about the moment of the read: after each later download, run it again. **It does not replace the check that generated code makes before each write**, and it does not show that the older programs are stopped. It was tried with simulated controllers only. *(Added 2027-01-01.)*

To look at the marker by hand, also with an older s7commctl, when `Drive` is DB20 with 102 bytes:

```sh
# the marker of the project
s7commctl generate marker ./export --manifest plant.json --block Drive

# the marker in the controller: the last 20 bytes, so the offset is the length less 20
s7commctl read --ip 192.0.2.10 --rack 0 --slot 1 --db 20 --offset 82 --size 20 --type dword
```

All five values have to be equal. The second command prints them in hexadecimal too, in brackets. This too is about the moment of the read.

## Verification

- **Simulators only, for now:** our own server, and the servers of Snap7 and python-snap7, on amd64 and arm64. That shows places, bytes and refusals. It does not show what a CPU does.
- Every refusal is tested for sending no Write Var job, counted on the connection.
- After every write all other bits of the data block are compared.
- Two revisions of a project with blocks of one length and another order, with the marker renewed, stale and missing.
- Restrictions at every level: block, structure, type, element, and the use of a type.
- Some 65 places of an XML export where a restriction can be, every container among them: each gives an attribute or an issue of the right data block or type, or an error.
- Something that is not understood in a type of a type, in a structure and in an array, with a data block that has the name of the outer type.
- Some 20 revisions of a project that change a restriction and no offset: each has another marker, and there is no code before it is renewed. A program from before is refused by a server with the new marker. *Added 2027-01-01:* one that still has the old marker takes its write (`TestWriteLimitationControllerKeptItsMarker`): a limit, and no protection.
- The digest of the policy, and the marker, were worked out by another program from the description in point 8.
- A controller that does not tell the length, with the right marker: refused.
- A data block that is a safety block, one of another language, and one that says nothing, also as a source file: refused.
- An answer that is lost: `unknown`, one Write Var job, and no other from that `Writer` until `Resolve`. Another `Writer` writes: a test shows it, so that a change of it does not go unseen.

**No claim that this is ready for production is made before it was tried with real controllers under control:** at least an S7-300 or S7-400 and an S7-1200 or S7-1500, on a bench, with an answer to these: does the CPU tell the length, does a download keep or replace the marker, which code refuses a protected block. No such test has been executed, and nobody does it on a plant that runs. *Update, 2027-01-01: a [plan](../CONTROLLER-VALIDATION.md) for it is proposed, and not approved.*

## Alternatives

- **The length as evidence.** Proposed first, and refused by the maintainer: it shows a size and not a layout.
- **The length as evidence when the marker is missing, with an option.** An option that turns a protection off is on in every example that people copy.
- **To let the marker decide when the controller has no service for the length.** It was built first, and refused by the maintainer: nothing recorded says what that answer means on a real controller.
- **To let a person state in the manifest that a block is no safety block.** It would open source files for writes. An export in XML has the answer from TIA Portal itself.
- **A version number that a person counts up.** It is forgotten, and then it is right by its form. A hash that the generator compares is wrong at once.
- **The checksum of the block information.** Nothing public says what it covers, and whether it changes with the values.
- **To check once for each connection.** One request less for each write. A project that is loaded while the connection stands would not be seen.
- **To read the value back and call it confirmed.** The PLC program can have changed it, and an equal value can be the old one.

## Consequences

- Nobody can write with generated code without a change of the PLC project: twenty bytes at the end of the data block. That is the price, and it is meant to be one.
- A write takes three requests. That is right for set points and commands of people, and wrong for fast control, which does not belong on this path.
- Writes need an export in XML with TIA Portal Openness. Source files are enough for reads only.
- A controller that does not tell the length of a data block gets no writes. Whether an S7-1200 or S7-1500 tells it is not known.
- A block with optimized access gets no writes, and neither does one with 65,535 bytes or more.
- `project` has to report restrictions that it left out in silence until now: those of a type where it is used, and those of one element of an array.
