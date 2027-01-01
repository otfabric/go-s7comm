# Test without a PLC

Package [twin](../../API.md#twin) makes a simulated controller from an export of your TIA Portal project. It has the data blocks, start values and tags of the project, its values change as you say, and things go wrong when you want them to. Any S7 client can connect to it.

**It is a simulator that a project drives, and no PLC.** It runs no PLC program and no PLC firmware. Nothing in it happens because your program for the PLC says so, and it does not do what PLCSIM does. When your test passes, your program fits this export and survives the faults that you chose. That is no evidence that it works with a real controller, or with your machine. [What it does not show](#what-it-does-not-show) has the whole list; read it before you rely on a test.

The package is experimental: its API may change in a minor release.

## What you need

- Go 1.26 or later.
- An export of the project: a `.db` source file, or the XML of TIA Portal Openness. A data block needs standard access. One with optimized access is not there, because classic S7comm does not reach it.
- The numbers of the data blocks and the CPU family. A source file has neither, so a manifest gives them.

The names, comments and start values of an export can say much about a machine. Look at who can read a repository or a CI log before you put it there.

The example here is a tank, in a file `Tank.db`:

<!-- twin/example_guide_test.go -->
```
DATA_BLOCK "Tank"
{ S7_Optimized_Access := 'FALSE' }
VAR
  Level : Real := 20.0;
END_VAR
VAR RETAIN
  Batches : Int := 0;
END_VAR
END_DATA_BLOCK
```

## For a client in any language

What the values do is in a second file, `scenario.json`. Here the level rises from 20 to 80 in a minute, and begins again:

<!-- twin/example_guide_test.go -->
```json
{
  "version": 1,
  "signals": [
    {"symbol": "Tank.Level", "form": "ramp", "from": 20, "to": 80, "over": "60s", "repeat": true}
  ]
}
```

This Go program is the simulated controller, on port 1102 of your own machine:

<!-- twin/example_guide_test.go -->
```go
	m := &project.Manifest{Family: project.FamilyS71500, Blocks: []project.ManifestBlock{{Name: "Tank", Number: 1}}}
	plc, err := twin.New(p, m, twin.Options{Scenario: s, Events: func(e twin.Event) { log.Print(e) }})
	if err != nil {
		log.Fatal(err)
	}
	for _, o := range plc.Report().Omitted {
		log.Printf("not there: %s: %s", o.Name, o.Why)
	}
	log.Fatal(plc.Server().ListenAndServe(context.Background(), "127.0.0.1:1102"))
```

[example_guide_test.go](../../twin/example_guide_test.go) has all of it, with the lines that read the two files: put what is in `Example_forAnyClient` into the `main` of a module of your own, with the imports that it uses, and `go get github.com/otfabric/go-s7comm`. Start it where the two files are. Without Go, the command [`s7commctl serve`](https://github.com/otfabric/s7commctl/blob/main/docs/commands.md#s7commctl-serve) does this with the same two files and a manifest, since s7commctl v0.17.0.

A client in Python, with [python-snap7](https://github.com/gijzelaerr/python-snap7):

```python
import snap7

plc = snap7.client.Client()
plc.connect("127.0.0.1", 0, 1, 1102)
print(snap7.util.get_real(plc.db_read(1, 0, 4), 0))
batches = bytearray(2)
snap7.util.set_int(batches, 0, 7)
plc.db_write(1, 4, batches)
print(snap7.util.get_int(plc.db_read(1, 4, 2), 0))
plc.disconnect()
```

It prints the level at that moment, between 20 and 80, and 7. Run it again after some seconds and the level is another one.

**Every client that reaches the port reads and writes everything.** Classic S7comm has no login. Keep it on `127.0.0.1`, or in a network of its own.

## Say what the values do

A signal in `scenario.json` is a value over time, as that of `Tank.Level` above. Without `"repeat": true` a ramp stays at its last value.

The forms are `constant`, `steps`, `ramp`, `sine`, `toggle`, `counter` and `noise`. Noise is the same in every run: it depends on its `seed`. A signal is set again every 100 ms, over what a client wrote. All other values keep what a client writes.

A name or a value that does not fit the project is an error before anything runs. [API.md](../../API.md#scenarios) has every field. Where one value depends on another, use a function in Go: `Twin.Every` calls it in a cycle.

## Let something go wrong

In the scenario, at a time that you know. This is the whole file, in place of the one above:

<!-- twin/example_guide_test.go -->
```json
{
  "version": 1,
  "signals": [
    {"symbol": "Tank.Level", "form": "ramp", "from": 20, "to": 80, "over": "60s", "repeat": true}
  ],
  "faults": [
    {"name": "not now", "kind": "refuse", "code": "0x03", "symbols": ["Tank.Batches"], "operations": ["write"], "from": "20s", "until": "30s"},
    {"name": "slow", "kind": "delay", "delay": "2s", "operations": ["read"], "from": "40s", "until": "50s"},
    {"name": "power", "kind": "restart", "from": "5m"}
  ]
}
```

The times count from `twin.New`, which is the start of the program above; [Start the scenario when your client is there](#start-the-scenario-when-your-client-is-there) has another way. With this file the Python client above has its write refused from 20 to 30 seconds, and waits 2 seconds for each read from 40 to 50 seconds. After a restart the time begins at zero, so that one comes every five minutes, and the other two again after it.

In a test in Go, now. The next write is done, and its answer never comes:

<!-- twin/example_guide_test.go -->
```go
	if err := plc.SetFault(twin.Fault{Name: "lost", Kind: twin.FaultLoseAnswer, Operations: []server.Operation{server.OperationWrite}, Times: 1}); err != nil {
		log.Fatal(err)
	}
```

| In a scenario | In Go | What the client sees | Did a write take effect? |
|---|---|---|---|
| `refuse` | `FaultRefuse` | The item return code that you choose | no |
| `delay` | `FaultDelay` | The answer, after a time | yes, at once |
| `silence` | `FaultSilence` | No answer | no |
| `lose answer` | `FaultLoseAnswer` | No answer | **yes** |
| `disconnect` | `FaultDisconnect` | The connection ends | no |
| `cut answer` | `FaultCutAnswer` | The connection ends in the middle of the answer | **yes** |
| `unreachable` | `FaultUnreachable` | Every connection ends, and each new one too, until the fault ends | no |
| `restart` | `FaultRestart` | Every connection ends; see below | no, when it came with that write |
| `stop` | `FaultStopState` | The CPU state is STOP; see below | yes |
| | `FaultProject` | Nothing: the data blocks are other ones; see below | yes, in the other project |

A program cannot tell `silence` from `lose answer`. So a write without an answer has an unknown outcome, and to send it again can do the thing twice. Test both.

`EndFault`, `FaultCount` and `Options.Events` say whether a fault really came. Check that in your test: a fault that never fits a request makes every test pass.

## In a test, with its own clock

With `Options.Simulated` the clock stands until the test moves it. Thirty seconds pass in a few milliseconds, with the same values and events in every run:

<!-- twin/example_guide_test.go -->
```go
	if err := plc.Advance(ctx, 30*time.Second); err != nil {
		log.Fatal(err)
	}
```

Requests of clients have no place in that time. A run is the same each time only when the test waits for its answers before it moves the clock. The delay of a late answer passes in real time, because your program has a real clock.

`Example_withoutAPLC` in the same file is a whole test: a lost answer, and a restart after it.

## Start the scenario when your client is there

On the clock of the wall the scenario begins with `twin.New`. A client that needs ten seconds to connect never sees what happens in the first ten. With `WaitForStart` the clock stands at zero until you call `Start`:

```go
	plc, err := twin.New(p, m, twin.Options{Scenario: s, WaitForStart: true})
	if err != nil {
		log.Fatal(err)
	}
	go func() { _ = plc.Server().Serve(ctx, ln) }()
	if err := c.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	if err := plc.Start(); err != nil { // now is 0s of the scenario
		log.Fatal(err)
	}
```

Before `Start` clients read and write, and get the start values. No signal, no step of a task and no fault comes, also none `"from": "0s"`, and no request counts for `"after"`. `Start` changes no value. It returns an error when the clock runs already, so a test cannot take a later moment for zero. The program is `ExampleTwin_Start` in [example_start_test.go](../../twin/example_start_test.go), and [API.md](../../API.md#a-start-of-its-own) says what each call does before and after.

A test that can move the clock itself does not need this: with `Simulated` no signal and no step of a task comes before the first `Advance`. Faults are another matter. One without `"from"`, or from `"0s"`, is there as soon as `twin.New` returns, and counts the requests of a client that only connects and reads. With `unreachable` the client cannot even connect. Give such a fault a time above zero, or set it with `SetFault` when the client is there.

## A simulated restart

`Twin.SimulateRestart`, or the fault `restart`. All connections end. Values that the project declares as retentive stay, and all others have their start values again: `Tank.Batches` stays, and `Tank.Level` is 20. The clock is at zero, and signals, tasks and faults begin again.

**This is a model of the package, and was not compared with a CPU.** It has:

- what the words of the project say, for each value: `RETAIN` and `NON_RETAIN`, or `Remanence` in XML. Where the export does not say it, the value is not retentive, and `Report().Assumed` names the data block;
- no retentive markers, timers and counters, unless `Options.Retentive` names them. They are in the hardware configuration, which is not in these exports;
- the CPU state RUN afterwards. Tasks that failed run again, and those that your test stopped do not. That is a choice of this package.

It does not have the kinds of restart that the CPU families have, a memory reset, a download, the size of the retentive memory, or what a loss of power does to a write that is under way.

## Another project

`Twin.ChangeProject`, or the fault `FaultProject`, is what a client sees when somebody loads another version of the program: other offsets, lengths or data blocks from one moment to the next, on the connection that it has. A client that looks at nothing goes on, and writes to the wrong place without an error. [Generated code](../../API.md#writes-from-generated-code) compares the length and the layout marker of the data block before a write, and this is how to test that it does. One window stays: S7comm has no request that compares and writes, so when the project changes between the last check and the write, the write is done in the other project ([ADR 0004](../adr/0004-writes-from-generated-code.md#what-this-cannot-prevent)).

**No value is carried over, also no retentive one.** Every value is a start value of the other project. What a real controller keeps in a download depends on things that are not in an export.

The change is whole or not at all: a project that `twin.New` refuses leaves the old one there. No request has a part of both. Names of the scenario and of faults that the other project does not have do nothing, and `Report().Missing` lists them.

## Stop and Run

`Twin.SetCPUState`, or the fault `stop`, changes the answer to a client that asks for the CPU state, **and nothing else**. What a stopped CPU does with a read or a write is not recorded in this repository, so it does what it did before. **The signals of the scenario and the tasks go on.** In [go-ads](https://github.com/otfabric/go-ads/blob/main/docs/guides/test-without-a-plc.md) they stop. To hold a value here, stop its task with `Task.Stop`.

Only S7-300 and S7-400 CPUs are recorded answering that question. For another family the twin refuses it, unless `Options.CPUState` turns it on.

## Two requests are two moments

What a step or the signals of a scenario set is there as a whole, and so is one request with all its items. Two requests are two moments: a value that is longer than one PDU, or a structure that is read in several requests, can have a part from before a step and a part from after it. A program that needs more has to ask the PLC program for it, with a counter or a handshake in the data block. `Example_stepBetweenTwoRequests` in [example_step_test.go](../../twin/example_step_test.go) puts a step there, so that you can test it.

## What it does not show

- **What your PLC program does.** It does not run. No value follows from another one unless your scenario or your Go code says so.
- **What a real controller answers.** The simulator does what is recorded of the CPU family, and refuses more where nothing is. Most of what a CPU does is not recorded here. [API.md](../../API.md#twin) has the table of families.
- **That a write is allowed.** A write that works here is no evidence that a real controller accepts it, or that it is safe. Writes of generated code are not for production.
- **Which project a controller runs.** The export is one file, and the controller can have another version.
- **Timing.** Neither its cycle nor its answers take as long as those of a CPU.
- **Protection.** It has no password and no protection levels. Write protection of a data block is part of the simulation and keeps nobody out.
- **S7commPlus** and data blocks with optimized access.

To test the PLC program itself, use a real controller on a bench or the simulator of Siemens. Before the first write to a real controller, follow [Commissioning](../adr/0004-writes-from-generated-code.md#commissioning) in ADR 0004.
