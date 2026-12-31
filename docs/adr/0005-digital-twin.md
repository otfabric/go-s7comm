# ADR 0005: A simulated controller from a Siemens project

- Status: Proposed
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
3. **Start values as bytes.** The text of a start value is decoded by the forms that Siemens documents for its type, and compared with the 1,055 values of s7-ground-truth. 1,050 agree; five have `$$` before a hex digit, where S7-1200 and S7-1500 controllers of its author read something else than Siemens documents, and are refused. The code page of a `STRING` is a setting that no export names: characters outside ASCII are refused unless an option gives it. What is not understood is listed (`Twin.Unused`) with its reason, and its bytes are zero. There is no zero in silence. A type of the controller such as `IEC_TIMER` is there with its length, all zero, and listed.
4. **It does not say which project a controller runs.** A program that works with the simulated controller has shown that it fits this export, and nothing about the plant.
5. **Writes by clients are answered as `server` does,** and the restrictions of the project stay with the writer of generated code (ADR 0004). A data block that is `READ_ONLY` in the project refuses them with 0x03, as recorded CPUs do for a write that is not allowed. A write marker (ADR 0004) is in the block when the project has its start values, so generated writes can be tested from end to end. ADR 0004 (point 16) refuses a write when a controller does not tell the length of the data block, and only S7-300 controllers are recorded to tell it. So the simulated controller tells it for the families S7-300 and S7-400 and not for the others unless an option says so. A write that works with it is no evidence that a real controller accepts one.

### Behaviour

6. **Behaviour is Go code, called in a cycle.** `Every(period, func(*twin.Step) error)` reads and sets values by the names of the project. What a step sets is applied at its end, all of it or nothing, and one Read Var item never sees a part of it. `server` gets one new function for that: it checks several spans and then writes them all under its lock. A step that returns an error, panics or ends its goroutine applies nothing and stops its task until the program starts it again. A client can write while a step runs: what the step sets goes over it, and what it does not set stays.
7. **Simple behaviour needs no Go.** A scenario in JSON gives values a form over time: constant, steps, ramp, sine, toggle, counter, and noise with a seed. The format is that of go-ads where the thing is the same.
8. **Two kinds of time.** In simulated time a test moves the clock, and the same scenario gives the same values and events in every run. In real time it does not, and no document says so.

### Faults

9. By name, for a data block, a value, an area or the whole controller, and each one something that S7comm can do:

   | Fault | What the client sees |
   |---|---|
   | Refused | An item return code of choice |
   | Late, or silent | An answer after a time, or never |
   | **Done, and the answer lost** | A write that took effect, with an unknown outcome |
   | Connection lost | It ends, at once or in the middle of an answer |
   | Not reachable for a time | Connections are refused, and later served again |
   | Restart | Every connection ends. Retentive values stay, the others have their start values |
   | Another project | Other data blocks, lengths or markers at one moment: what ADR 0004 has to refuse |

10. A fault begins by a call, at a time, or at the nth request that it fits, and an event tells of each, so that a test can check that it really came.
11. **CPU states.** Stop and Run change the SZL answers that `server` has. What a stopped CPU does with Read Var and Write Var is not recorded here, so nothing else changes.

### Command and image

12. `s7commctl serve --project ... --manifest ... --scenario ... --check`, on loopback unless told otherwise. Who may connect is named by address, or `--insecure-allow-any-client` is given: classic S7comm has no authentication, and an address is a claim.
13. An image `ghcr.io/otfabric/s7commctl` for linux/amd64 and linux/arm64: the binary of the release, no root, no shell, a read-only file system, a tag that is never moved. It is a product for users, apart from the image for the harness. Publishing it is a decision of its own.

### Limits

14. Every input has a limit with a default, an error of its own, and a test at it and one over it: the bytes of all data blocks, the size of a scenario, its signals and faults, tasks, the values that one step sets, waiting events. A twin has a `Close` that waits for its tasks and leaves nothing behind.

## Not in it

- Execution of PLC programs, physics, the timing of a CPU, or a claim to be one: the identity says that it is simulated.
- Data blocks with optimized access. Classic S7comm does not reach them.
- S7commPlus. It can use the same store when its workstream has a server side.
- Passwords and protection levels. `server` has none, and a simulated one could be taken for the real thing.
- Malformed frames. They are for the fuzz tests of this repository.

## Tests

- The bytes of s7-ground-truth from a project alone, read by the clients of Snap7 and python-snap7 and by generated code.
- Generated writes from end to end, with every bit of the data block compared, and each refusal of ADR 0004 brought about by a fault.
- No reader sees a part of a step; a step that fails at any point changes nothing.
- A scenario in simulated time gives the same events in each of 100 runs.
- Each fault with our client: a write with an unknown outcome is never sent again. What independent clients do is recorded.

## Steps

| # | Pull request |
|---|---|
| 3.1 | `twin` with data blocks, tags and start values |
| 3.2 | Steps, scenarios, simulated time; the new function of `server` |
| 3.3 | Faults, and a guide "Test without a PLC" |
| 3.4 | `s7commctl serve`, then the image |

3.1 to 3.3 can be one release, and it goes before 3.4.

## Alternatives

- **Options for `server`.** It answers requests and stays small when it knows nothing of projects, time and scenarios.
- **The simulator of Siemens (PLCSIM Advanced).** It runs the real program and is the better test for one. It needs a licence and Windows, and cannot lose an answer when a test asks for it.
- **One package for ADS and S7comm.** The two share a scenario format and little else: names against addresses, and other faults. Sharing code would tie two release trains together.
