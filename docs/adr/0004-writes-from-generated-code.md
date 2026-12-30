# ADR 0004: Writes from generated code need a marker in the data block, and somebody who authorizes them

- Status: Proposed. The maintainer approved the direction on 2026-12-30 with the changes that are in here; the review of the pull request accepts or refuses this text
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
   - its data block has a number and a layout that is `verified`;
   - it lies in a data block. Inputs, outputs, markers (`M`), timers and counters are read only;
   - it is one value of an elementary type: Bool, the integers, the bit strings, Real, LReal, Time and LTime. Also one element of an array, or a member of a structure;
   - nothing restricts it, see 5.

   Whole data blocks, structures and arrays are not written: that would put old values over those that the PLC program has changed since. Strings, characters, dates and times of day, and hardware identifiers come later, if at all.
5. **A restriction counts for everything in it.** A value is refused when it, or any structure, array or type that it lies in, or its data block, has one of these: `ExternalWritable`, `ExternalAccessible` or `ExternalVisible` not true; `UserReadOnly`, `HmiReadOnly` or `CodeReadOnly` not false; the block attribute `IsWriteProtectedInAS` or `IsOnlyStoredInLoadMemory`; the keywords `READ_ONLY`, `UNLINKED` or `KNOW_HOW_PROTECT`. A data block whose `ProgrammingLanguage` is not `DB`, such as one of a safety program, is refused as well. A source file (`.db`) does not have that attribute, so for one it cannot be seen. Whether a CPU enforces them for PUT/GET is not known here. It does not matter: the project says that nobody outside should write there.
6. **What the reader did not understand refuses the block.** When `Project.Issues` has anything about the data block or a type in it, none of its values can be written.

### The marker

7. **A data block with writable values carries a marker, always.** It is its last member:

   ```text
   LayoutMarker : Array[0..4] of DWord;
   ```

   with these start values, which `gen.Marker` computes and a person enters in TIA Portal:

   | Element | Has |
   |---|---|
   | 0 | `16#53374D01`: the letters `S7M`, and the version of the format, 1 |
   | 1 to 4 | The first 128 bits of SHA-256 over `s7-marker/1`, a line feed, and the digest of the layout (`project.Layout.Digest`, format `s7-mapping/1`) in hexadecimal |

   The digest covers the name, number and length of the data block, and the name, type and offset of every value, with the marker itself. It leaves start values out, so entering them does not change it.
8. **The generator refuses a block whose marker is missing or is not the current one,** and the error has the values to enter. So the project, the manifest and the code cannot differ when the code is made.
9. **Why 128 bits and not 32.** Among some 77,000 layouts the chance that two have the same 32 bits is one half. With 128 bits it is no longer a thing to plan for. The marker is made against accidents. It is no signature: everybody who can write to the data block can write the marker, and everybody can compute it.
10. **Another format gets another version.** Code that knows version 1 refuses every other one. A change of the digest format is a new version too, because it is in the hash.
11. **Why the last member.** A change that makes the block longer or shorter moves the marker, so old code no longer finds it, even when nobody renewed it. The block also gets an even length by it, and so one that `Block.Check` can compare.
12. **Nothing here writes the marker.** The generator refuses it in the list, the runtime refuses a value that touches it, and there is no function that repairs one. It is put there with the project.
13. **What is compared is the value at run time, not the start value.** The generator sees the start value in the project; the runtime reads what the data block holds now. The two can differ: the block was not loaded, it was loaded and kept its old values, the PLC program or an operator changed it. Every one of these refuses the write, and none is repaired. In the project the marker should have `ExternalWritable` off, and no program should write it.

### Before every write

14. Each write does this, in this order. What fails ends it, and nothing was written:

    1. The value is encoded. NaN, infinity, and what does not fit the type exactly are refused.
    2. The program authorizes it: `typed.NewWriter` takes a function that is called for every write, with name, place, type and value. Without one nothing can be written.
    3. The controller is asked for the length of the data block.
    4. The marker is read.
    5. One request with one value is sent. A Bool is sent as one bit, so its neighbours are not touched. A connection with a PDU so small that the value needs two requests gets none.

15. **What permits a write:**

    | Evidence | Decision |
    |---|---|
    | Another length | Refused (`typed.ErrBlock`) |
    | The controller says that there is no such block, or answers about another one, or the answer is not understood | Refused (`typed.ErrUnverified`) |
    | No marker, another one, or one of another format | Refused (`typed.ErrMarker`) |
    | The marker cannot be read | Refused (`typed.ErrUnverified`) |
    | The right length, and nothing about the marker | Refused |
    | The right marker, and the right length | Eligible |
    | The right marker, and a controller that says that it has no service for the length (error `0x8104`, and no other) | Eligible. That contradicts nothing, and which CPUs have it is known for S7-300 only |

    There is no option that turns one of these off.
16. **For every write, not for a connection.** A connection that was made again, or a project that was loaded in between, is seen by the next write.

### The outcome

17. Every write has one of four outcomes, and an error with all but the first:

    | Outcome | Means |
    |---|---|
    | `acknowledged` | The controller reported success. **It does not say that the value is still there**, that the PLC program uses it, or what the process does |
    | `refused` | The controller rejected the write |
    | `unknown` | The request was sent, and nothing says whether it was carried out |
    | `not-sent` | No write was sent |
18. **Nothing is repeated after `unknown`: not by this library, and not by its callers by mistake.** `client` sends each write once, and `Session` runs an operation once. A `Writer` also remembers the value, and refuses to write it (`typed.ErrUnresolved`) until the program calls `Writer.Resolve` for it. That call is for a program that has found out what happened. It is no check: nothing can tell whether the program did.
19. **There is no read-back that calls itself a confirmation.** A program that wants to see the value reads it, and gets the value of that moment.

### The API

20. `typed.Writable[T]` is a type of its own. `typed.ReadOnly[T]` never gets a write method, so that the wrong use does not compile.
21. A client that is restricted to reads (`client.WithAllowedJobs`) refuses the write before anything is sent.
22. All of it is experimental, like `gen` and `typed`.

## What this cannot prevent

- **A change between the check and the write.** The marker is read in one request and the value is written in another. S7comm has no request that does both, so a download or a program that changes the block in between is not seen. The marker is read last to make that time short. It cannot be made zero.
- **A layout with the old marker in it.** Somebody changes the order of two members of one length, does not renew the marker, and loads the block. New code cannot be made from that project (8). A program that was built before finds its marker and the right length, and writes to the wrong place. Only the people who load the project can prevent it: the marker is renewed with every change of the block, and the check of point 8 belongs in the release of the PLC project.
- **The wrong controller.** Two machines with one project have one marker. It identifies a layout, and neither a controller nor a plant.
- **Intent.** No part of this is authentication. S7comm has none, and whoever reaches the controller can write without this library.
- **A value that fits its type and harms the process.** The project has no limits for values. The function of point 14 and the PLC program are the places for them.

## Commissioning

Before a program writes to a controller, somebody who is responsible for it does this, and does it again after each change of a data block:

1. Enter the marker in TIA Portal, generate the code from an export of that same project, and load it.
2. Check with the generated code that the marker in the controller is the right one (`typed.Block.CheckMarker`), and that known values are where they should be. That reads only.
3. Decide which interlocks in the PLC program limit each value that can be written.

## Verification

- **Simulators only, for now:** our own server, and the servers of Snap7 and python-snap7, on amd64 and arm64. That shows places, bytes and refusals. It does not show what a CPU does.
- Every refusal is tested for sending no Write Var job, counted on the connection.
- After every write all other bits of the data block are compared.
- Two revisions of a project with blocks of one length and another order, with the marker renewed, stale and missing.
- Restrictions at every level: block, structure, type, element, and the use of a type.
- An answer that is lost: `unknown`, one Write Var job, and no other until `Resolve`.

**No claim that this is ready for production is made before it was tried with real controllers under control:** at least an S7-300 or S7-400 and an S7-1200 or S7-1500, on a bench, with an answer to these: does the CPU tell the length, does a download keep or replace the marker, which code refuses a protected block. No such test is planned yet, and nobody does it on a plant that runs.

## Alternatives

- **The length as evidence.** Proposed first, and refused by the maintainer: it shows a size and not a layout.
- **The length as evidence when the marker is missing, with an option.** An option that turns a protection off is on in every example that people copy.
- **A version number that a person counts up.** It is forgotten, and then it is right by its form. A hash that the generator compares is wrong at once.
- **The checksum of the block information.** Nothing public says what it covers, and whether it changes with the values.
- **To check once for each connection.** One request less for each write. A project that is loaded while the connection stands would not be seen.
- **To read the value back and call it confirmed.** The PLC program can have changed it, and an equal value can be the old one.

## Consequences

- Nobody can write with generated code without a change of the PLC project: twenty bytes at the end of the data block. That is the price, and it is meant to be one.
- A write takes three requests. That is right for set points and commands of people, and wrong for fast control, which does not belong on this path.
- A block with optimized access gets no writes, and neither does one with 65,535 bytes or more.
- `project` has to report restrictions that it left out in silence until now: those of a type where it is used, and those of one element of an array.
