# ADR 0005: A simulated controller from a Siemens project

- Status: Accepted (maintainer, 2026-12-31), with six refinements: what is known of each CPU family (5), start values that are not understood (3), the end of a twin (15 and 16), order in simulated time (8), restart (12), and what is atomic (7)
- Date: 2026-12-31

## Context

Whoever writes a program for a PLC often has none: it is in a plant, or does not exist yet, and a CI job never has one. The export of the project is there. Package `project` reads it, package `gen` makes Go code from it, and package `server` answers the requests of any S7 client. Nothing puts them together: a program has to register each data block with bytes that it made itself, nothing changes unless a client writes, and nothing goes wrong that was not programmed.

go-ads has this for TwinCAT ([its ADR 0021](https://github.com/otfabric/go-ads/blob/main/docs/adr/0021-digital-twins-and-generated-code.md)), and users of both should find the same thing. What is different here:

| | ADS | Classic S7comm |
|---|---|---|
| A client asks for | a name, and the type table says what it is | an area, a number and a byte |
| What the project has to give | every symbol | the number and the layout of each data block; without them it is not in the simulated controller |
| Restart, handles, subscriptions | are part of the protocol | do not exist |

## Decision

### From a project

1. **A new package `twin`, on the public API of `server`.** `twin.New(p, m, options)` takes a project and an optional manifest and gives a server that a program can go on with. The core gets no dependency.
2. **It has what has a place:** each data block with a layout (`computed` or `verified`) and a number, and the areas I, Q, M, T and C as far as the tags of the project reach, or as large as an option says. A request for any other block gets the answer for an object that is not there. **What was left out is listed with the reason** (`Twin.Omitted`), as in generated code: optimized access, no number, a type without a length.
3. **Start values as bytes.** The text of a start value is decoded by the forms that Siemens documents for its type, and compared with the 1,055 values of s7-ground-truth. 1,050 agree; five have `$$` before a hex digit, where S7-1200 and S7-1500 controllers of its author read something else than Siemens documents, and are refused. The code page of a `STRING` is a setting that no export names: characters outside ASCII are refused unless an option gives it. What is not understood is listed with its reason: a form that is not known, a text whose code page is not given, a type of the controller such as `IEC_TIMER`, whose inside is not documented.

   **Such a value stops it.** `twin.New` returns `ErrIncomplete` with the whole list and no twin. A program that wants to go on says so with `Options.ZeroUnknown`: then the bytes are zero, and `Twin.Unused` has the list. `s7commctl serve` has the same default, and `--zero-unknown` for the other, so a CI job sees that the export or this module has changed. A member for which the export gives no start value is not one of these: it has the documented default of its type.
4. **It does not say which project a controller runs.** A program that works with the simulated controller has shown that it fits this export, and nothing about the plant.
5. **Writes by clients are answered as `server` does,** and the restrictions of the project stay with the writer of generated code (ADR 0004). A data block that is `READ_ONLY` in the project refuses them with 0x03, as an S7-1200 was recorded doing. A write marker (ADR 0004) is in the block when the project has its start values, so generated writes can be tested from end to end.

   **A family does what is recorded of it, and nothing by likeness.** Where families differ, the behaviour is in a table in the code, and each entry names its evidence. An entry without evidence is "not known", and then the simulated controller does what refuses more. An option can turn it on, for a test that needs it, and an event says that it is on.

   | | S7-300 | S7-400 | S7-1200, S7-1500 |
   |---|---|---|---|
   | Tells the length of a data block, which ADR 0004 (point 16) needs for a write | yes: seven data blocks recorded | not known: off | not known: off |
   | Refuses a write to a `READ_ONLY` data block with 0x03 | recorded for a timer and a counter, not for a data block: the same code | not known: the same code | recorded for an S7-1200; not known for an S7-1500: the same code |

   *Clarified 2027-01-01:* the second row is an exception to "nothing by likeness", and not an example of it. `0x03` for a write to a `READ_ONLY` **data block** is recorded for one S7-1200 (V4.2) only. Each simulated controller gives it, because it has to refuse the write with some code, and no other one is recorded. For the S7-300, the S7-400 and the S7-1500 it is an assumption: that the write is refused there, and with which code, is not known ([LIMITATIONS.md](../../LIMITATIONS.md)). What the simulated controller does stays as it is.

   Clarified 2026-12-31 while building 3.3: the table has a third row, for (13).

   | | S7-300 | S7-400 | S7-1200, S7-1500 |
   |---|---|---|---|
   | Answers a client that asks for its CPU state (SZL 0x0424) | yes: recorded | yes: recorded | not known: off |

   So generated writes work with a simulated S7-300, and with the others only when a test asks for it. A write that works with the simulated controller is no evidence that a real one accepts it.

### Behaviour

6. **Behaviour is Go code, called in a cycle.** `Every(period, func(*twin.Step) error)` reads and sets values by the names of the project. What a step sets is applied at its end, all of it or nothing (7). `server` gets one new function for that: it checks several spans and then writes them all under its lock. A step that returns an error, panics or ends its goroutine applies nothing and stops its task until the program starts it again. A client can write while a step runs: what the step sets goes over it, and what it does not set stays.
7. **What is atomic is the state of the simulation, and not what a client puts together.**

   | | |
   |---|---|
   | One step | Applied as a whole. No request sees a part of it |
   | One Read Var request | All its items are from one moment. `server` does that; nothing says that a CPU does |
   | Two requests | **Nothing.** A step can come between them. A value that is longer than one PDU, and a structure that generated code reads in several requests, can have a part from before a step and a part from after it |
   | A read, and a write that depends on it | Nothing. S7comm has no way to say "only if it still is" |

   A program that needs more has to ask the PLC program for it, with a counter or a handshake in the data block. The guide says so, and an example has a step between two requests of one read, so that the case can be tested.
8. **Simple behaviour needs no Go.** A scenario in JSON gives values a form over time: constant, steps, ramp, sine, toggle, counter, and noise with a seed. The format is that of go-ads where the thing is the same.
9. **Two kinds of time.** In simulated time a test moves the clock, and the same scenario gives the same values and events in every run. In real time it does not, and no document says so.

   What is due at the same moment happens in this order, one after another, each with what the one before it left:

   1. what happens to the controller: another project, then a restart, then Stop or Run;
   2. faults that end, then faults that begin;
   3. the signals of the scenario;
   4. the tasks.

   Within each, the order is that of the scenario file, and then that in which the program added them. An event has the time and a number that counts up, so two events of one moment have an order too. A restart ends the moment: the clock is at zero, and what was due after it in the old time does not come.

   Clarified 2027-01-01, on the direction of the maintainer: real time can have a start of its own. Until now its time zero was `twin.New`, so a scenario lost what came before the first client was connected. The maintainer supports "an explicit scenario lifecycle with an optional paused initialization and a `Start` method", on four conditions: existing applications remain backward-compatible; scenario time begins when `Start` succeeds; initialization, cancellation and repeated starts have defined behaviour; deterministic lifecycle tests accompany the change.
   - `Options.WaitForStart` makes a twin whose clock stands at zero until `Twin.Start`. Without the option nothing changes.
   - **Before `Start` nothing comes that depends on the time:** no step of a task, no signal and no fault, also none "from 0s". Requests before it do not count for "the nth request". What a call does at once it does at once: reads and writes of clients, `Do`, another project, a restart, the CPU state.
   - **A `Start` that succeeds sets the time zero:** the moment inside it at which the clock begins to run, after the faults "from 0s" are in place, and not exactly the one at which it returns. An event tells of it. From there on the twin is the one that it would be from `New` on without the option. Values that were written before stay.
   - **It starts once.** A second `Start` is an error and moves nothing: nil would say that this call set the time zero. So is one without the option. After `Close` it is the error of a closed twin. `Start` waits for nothing, so there is nothing to cancel but the twin itself, with `Close`, which is the same as in (15) for a twin that never started.
   - A restart (12) before `Start` leaves the clock standing. After it the time begins at zero at once, as before.
   - Not together with simulated time: there the clock stands until the test moves it.

   **Requests of clients have no place in simulated time.** They come when they come. A run is the same every time when the test waits for its answers before it moves the clock, and not otherwise. "The nth request" is counted for each connection, so that one client does not change what happens to another.

### Faults

10. By name, for a data block, a value, an area or the whole controller, and each one something that S7comm can do:

   | Fault | What the client sees |
   |---|---|
   | Refused | An item return code of choice |
   | Late, or silent | An answer after a time, or never |
   | **Done, and the answer lost** | A write that took effect, with an unknown outcome |
   | Connection lost | It ends, at once or in the middle of an answer |
   | Not reachable for a time | Connections are refused, and later served again |
   | Restart | Every connection ends. What stays is in (12) |
   | Another project | Other data blocks, lengths or markers at one moment: what ADR 0004 has to refuse. `server` cannot take away or resize a data block today; it learns to do that |

    Clarified 2026-12-31 while building 3.3, for "Not reachable": the TCP connection of a client is accepted and closed at once, without an answer. It is not refused: the listener goes on. So a client sees a connection that ends, and not one that it does not get.

    Clarified 2026-12-31 while building 3.3, for another project:
    - No value is carried over, also no retentive one. Every value is a start value of the other project. What a CPU keeps in a download is not in an export, and (12) does not model a download.
    - It is whole or nothing: a project that `twin.New` would refuse leaves the old one there, with the same error. No request has a part of both. The marker (ADR 0004) is that of the other project.
    - It is for the same CPU family. The connections stay, and nothing tells a client.
    - A name of the scenario or of a fault that the other project does not have, or not with a type that fits, does nothing from then on. The report has it, and an event says so.
11. A fault begins by a call, at a time, or at the nth request that it fits, and an event tells of each, so that a test can check that it really came.
12. **A restart is a model of this package.** Values that the project declares as retentive stay, and all others get their start values again. That is what the words mean in the project, and it is not a statement about a CPU: nothing here was compared with one. Not modelled, and listed so in the guide: the kinds of restart that the families have, memory reset, a download, the size of the retentive memory, and what a loss of power does to a write that is under way.
    - Where an export does not say whether a value is retentive, it is not, and the report says that this was assumed.
    - Which bytes of M, T and C are retentive is in the hardware configuration, which is not in these exports. An option names them; without it, none are.
    - The events and names say "simulated restart".
    - Clarified 2026-12-31 while building 3.3: after it the CPU state is RUN. A task that failed runs again, and one that the program stopped does not. A step that was under way applies nothing. This is a choice of this package, and no statement about a CPU.
13. **CPU states.** Stop and Run change the SZL answers that `server` has. What a stopped CPU does with Read Var and Write Var is not recorded here, so nothing else changes.

### Command and image

14. `s7commctl serve --project ... --manifest ... --scenario ...`, and `--check` for whoever has to wait until it is ready, as in adsctl. On loopback unless told otherwise. Who may connect is named by address, or `--insecure-allow-any-client` is given: classic S7comm has no authentication, and an address is a claim.
    An image `ghcr.io/otfabric/s7commctl` for linux/amd64 and linux/arm64: the binary of the release, no root, no shell, a read-only file system, a tag that is never moved. It is a product for users, apart from the image for the harness. Publishing it is a decision of its own.

### The end, and limits

15. **`Close(ctx)` ends what this package can end, and says what it could not.** Go has no way to stop a function that does not return, and no document promises one.
    - It takes no new step, ends the context of each step that runs, and closes the listeners and connections through `server`, whose `Close` has a bound of its own. A step has to watch `Step.Context()`: that is the contract of a task.
    - From that moment on nothing that a step sets is applied, whether it returns or not. Values, faults and events do not change any more.
    - It waits until `ctx` ends. When all steps returned, no goroutine, timer or connection of the twin is left, and it returns nil. Otherwise it returns `ErrStillRunning` with the names of the tasks. Their goroutines stay until their functions return, and a count tells how many there are, as `Server.AbandonedCallbacks` does today.
    - It can be called again, to wait longer. A step that calls it does not wait for itself.
16. **A step over its budget is given up in the same way:** its context ends, nothing of it is applied, and its task stops with an event. The task cannot be started again before the function has returned, so a hanging one never runs twice.
17. Every input has a limit with a default, an error of its own, and a test at it and one over it: the bytes of all data blocks, the size of a scenario, its signals and faults, tasks, the values that one step sets, waiting events.

## Not in it

- **It is a simulator made from a project, and no PLC runtime.** It executes no PLC program and has no physics, no timing of a CPU and no claim to be one: the identity says that it is simulated, and the first paragraph of the guide says what it is not. It does not try to do what PLCSIM does.
- Data blocks with optimized access. Classic S7comm does not reach them.
- S7commPlus. It can use the same store when its workstream has a server side.
- Passwords and protection levels. `server` has none, and a simulated one could be taken for the real thing.
- Malformed frames. They are for the fuzz tests of this repository.

## Tests

- The bytes of s7-ground-truth from a project alone, read by the clients of Snap7 and python-snap7 and by generated code.
- Generated writes from end to end, with every bit of the data block compared, and each refusal of ADR 0004 brought about by a fault.
- No request sees a part of a step; a step that fails at any point changes nothing. A step between two requests of one long read is seen, as (7) says.
- A scenario in simulated time gives the same events in each of 100 runs, with every kind of event due at one moment, and on a quarter of a processor too.
- Each start value that is not understood stops `New`, and with `ZeroUnknown` is in the list.
- Each entry of the table of families, with the recording that it names, and "not known" for the others.
- `Close` with steps that end with their context, that end late, and that never do: nothing of them is applied, and the error names them. No goroutine is left once they return.
- A restart, with values that are retentive, that are not, and for which the export does not say.
- Each fault with our client: a write with an unknown outcome is never sent again. What independent clients do is recorded.

## Steps

| # | Pull request |
|---|---|
| 3.1 | `twin` with data blocks, tags and start values, strict by default, the table of families, `Close` |
| 3.2 | Steps, scenarios, simulated time and its order; the new function of `server` |
| 3.3 | Faults, restart, another project, and a guide "Test without a PLC" |
| 3.4 | `s7commctl serve`, then the image |

3.1 to 3.3 can be one release, and it goes before 3.4.

## Alternatives

- **Options for `server`.** It answers requests and stays small when it knows nothing of projects, time and scenarios.
- **The simulator of Siemens (PLCSIM Advanced).** It runs the real program and is the better test for one. It needs a licence and Windows, and cannot lose an answer when a test asks for it.
- **One package for ADS and S7comm.** The two share a scenario format and little else: names against addresses, and other faults. Sharing code would tie two release trains together.
