# otfabric/go-s7comm - Siemens S7 Protocol Library for Go

[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat&logo=go)](https://go.dev/)
[![Go Reference](https://pkg.go.dev/badge/github.com/otfabric/go-s7comm.svg)](https://pkg.go.dev/github.com/otfabric/go-s7comm)
[![License](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![CI](https://github.com/otfabric/go-s7comm/actions/workflows/ci.yml/badge.svg)](https://github.com/otfabric/go-s7comm/actions/workflows/ci.yml)
[![Codecov](https://codecov.io/gh/otfabric/go-s7comm/graph/badge.svg)](https://codecov.io/gh/otfabric/go-s7comm)
[![Release](https://img.shields.io/github/v/release/otfabric/go-s7comm?label=release)](https://github.com/otfabric/go-s7comm/releases)

A pure Go implementation of the Siemens S7 communication protocol. It builds on [go-cotp](https://github.com/otfabric/go-cotp) for the TP0 transport service (complete TSDUs). TPKT framing is owned by go-cotp via [go-tpkt](https://github.com/otfabric/go-tpkt) and is not a direct dependency of this module.

New to S7comm? Start with [PROTOCOL.md](PROTOCOL.md).

The library provides:

- S7 client connection setup (TCP + go-cotp TP0 + S7 setup communication)
- Read/write operations for DB, inputs, outputs, and markers (rich `ReadResult` with explicit status), plus native single-bit `ReadBit`/`WriteBit` (BIT transport, not byte RMW)
- Readable range scan and compare-read across rack/slot candidates
- Device discovery over CIDR ranges with rack/slot probing
- SZL-based identification and diagnostics helpers
- Block listing, block metadata retrieval, and block upload
- Low-level wire parsing/encoding packages for protocol internals
- S7commPlus over TLS for S7-1200 and S7-1500, in a [module of its own](#s7commplus): read only, with a [compatibility matrix](plus/README.md#compatibility)
- An in-memory S7 server for tests (`server`): Setup Communication, Read Var and Write Var on DBs, inputs, outputs and markers, Read Var of timers and counters (writes refused with `0x03`) and of the S7-400's DBREAD items, with the codes Siemens defines for them

**Docs:** [API.md](API.md) (public API) · [ERRORS.md](ERRORS.md) (error and result semantics) · [OBSERVABILITY.md](OBSERVABILITY.md) (logging) · [ARCHITECTURE.md](ARCHITECTURE.md) (layers, concurrency) · [TESTING.md](TESTING.md) (test tiers) · [INTEROPERABILITY.md](INTEROPERABILITY.md) (peers, results) · [Feature status](docs/FEATURE-STATUS.md) · [Data types](docs/DATA-TYPES.md) · [Test without a PLC](docs/guides/test-without-a-plc.md) · [LIMITATIONS.md](LIMITATIONS.md) · [Plan for tests with controllers](docs/CONTROLLER-VALIDATION.md) (proposed) · [Roadmap](docs/ROADMAP.md) · [RELEASE.md](RELEASE.md) (changelog)

## Table of contents

- [Error and result semantics](#error-and-result-semantics)
- [Install](#install)
- [Project structure](#project-structure)
- [Quickstart](#quickstart)
- [Discovery](#discovery)
- [Rack/Slot Probe](#rackslot-probe)
- [Readable range scan](#readable-range-scan)
- [Compare read](#compare-read)
- [Go code from a project](#go-code-from-a-project)
- [Test server](#test-server)
- [S7commPlus](#s7commplus)
- [Development](#development)
- [Interop tests](#interop-tests)
- [License](#license)

## Error and result semantics

| Situation | How it is reported |
|-----------|--------------------|
| Validation failure (bad input) | `*ValidationError`; use `errors.As(err, &ValidationError{})` to detect |
| Byte read outcome (success / short / empty / rejected / timeout) | `ReadResult.Status` and `result.Err()` |
| Bit R/W, writes, Connect, Upload, GetCPUState, … | Strict `error` return |
| Metadata (Identify, GetBlockInfo, ListAllBlocks, ReadDiagBuffer) | May return partial `(value, error)`, both non-nil |

Full guide (statuses, sentinels, wire `S7Error`, CLI exit-code contract): **[ERRORS.md](ERRORS.md)**. API signatures: **[API.md](API.md)**.

**Context:** cancel without a deadline **is** effective on TCP dial (`Connect`
returns; a custom `WithDialer` stops only if it honours the context) and go-cotp
TSDU I/O (via go-cotp’s deadline watcher), and while a call waits for its turn
behind another call on the client. A call whose context ends after its
request was sent **ends the session**: later calls return `ErrNotConnected`
until `Connect` is called again. Prefer `context.WithTimeout` /
`WithDeadline` for wall-clock bounds. Client `WithTimeout` bounds **Connect**
(and dial), not ongoing PDU reads/writes; `WithRequestTimeout` (default 0: none)
bounds each request after Connect. Without cancel, a deadline or a request
timeout, open-session I/O can block until the transport fails or `Close` ends
the call: `Close` ends the call in flight with `ErrClosed`. `UploadBlock` cleanup uses a separate
500ms background context. Details: [ERRORS.md](ERRORS.md#context-reconnect-and-concurrency).

A second `Connect()` on an already-connected client only replaces the session
after the new handshake succeeds, so a failed reconnect does not drop a healthy
session. The dial, the handshake and the setup run without the client's turn:
operations issued meanwhile use the previously established session. Logging is silent by default; see [OBSERVABILITY.md](OBSERVABILITY.md).

A `client.Session` connects a client again when it is asked to do something, never
repeats an operation, and can poll chosen items and report only what changed:
[API.md](API.md#session-and-polling). `ReadProfile` reads what a controller tells
about itself in one call.

## Install

```sh
go get github.com/otfabric/go-s7comm
```

Requires Go 1.26 or later.

## Project structure

```
go-s7comm/
├── doc.go             Module-root package docs (import client/model/wire)
├── client/            High-level S7 API (Connect, R/W, discover, probe, SZL, blocks)
├── model/             Areas, addresses, device info, codecs
│   └── codec/         Typed encode/decode helpers
├── wire/              S7 PDU encode/decode and TSAP helpers (no TPKT/COTP)
├── server/            In-memory S7 server for tests (setup, Read Var, Write Var)
├── project/           Offline reader for TIA Portal exports (data blocks, types, tags)
├── gen/               Offline generator: Go types and typed names from a project
├── typed/             What generated code reads and writes values with
├── permit/            Offline: which values a program may write by name, from an export
├── twin/              Experimental: a simulated controller made from a project, for tests
├── plus/              Module of its own: S7commPlus sessions over TLS, browsing, reads by name, generated code, access level
│   └── examples/      project: read by the names of a TIA Portal project (a module that is not released)
├── interop/           Build-tagged (`-tags=interop`) Snap7 black-box tests
├── internal/capture/  Reader for the recorded captures (tests only)
├── internal/gentest/  Kept generated code and its comparison with s7-ground-truth (tests only)
├── internal/plctype/  The Go type for each Siemens type
├── testdata/          Frame fixtures; captures/ recorded traffic of real CPUs; project/ engineering sources
├── API.md             Public API reference
├── ERRORS.md          Error / ReadResult semantics
├── OBSERVABILITY.md   Logging (silent by default)
└── RELEASE.md         Release history
```

Transport stack: **client** → [go-cotp](https://github.com/otfabric/go-cotp) (`Connect` / `ReadTSDU` / `WriteTSDU`) → go-tpkt (owned by go-cotp). This module does not import go-tpkt directly.

## Quickstart

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/otfabric/go-s7comm/client"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c := client.New("192.168.0.10", client.WithRackSlot(0, 1))
	if err := c.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	result, err := c.ReadDB(ctx, 1, 0, 16)
	if err != nil {
		log.Fatal(err)
	}
	if err := result.Err(); err != nil {
		log.Fatal(err)
	}

	fmt.Printf("DB1.DBB0..15 = % X\n", result.Data)

	// Native BIT transport (not byte read-modify-write): DB1.DBX10.3
	if err := c.WriteDBBit(ctx, 1, 10, 3, true); err != nil {
		log.Fatal(err)
	}
	bit, err := c.ReadDBBit(ctx, 1, 10, 3)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("DB1.DBX10.3 = %v\n", bit)
}
```

## Discovery

Use conservative CIDR ranges in OT environments (e.g. `/24` or smaller); the library allows up to `/12` but large scans create many connections and load.

```go
results, err := client.Discover(ctx, "192.168.0.0/24",
	client.WithDiscoverParallel(20),
	client.WithDiscoverRackSlotRange(0, 3, 0, 5),
)
```

Each result reports IP/port reachability, detected rack/slot, negotiated PDU size, and TSAP.

The scan helpers dial with `net.Dialer` unless given a `client.Dialer`: `WithDiscoverDialer` for `Discover`, and the `Dialer` field of `RackSlotProbeRequest` and `CompareReadRequest`. Use it, as `WithDialer` for `Connect`, for an address allowlist, a bound source address or a proxy (SECURITY.md).

## Rack/Slot Probe

Probe a target for accepted rack/slot combinations:

```go
result, err := client.ProbeRackSlots(ctx, client.RackSlotProbeRequest{
	Address:     "192.168.0.10",
	Port:        102,
	RackMin:     0,
	RackMax:     7,
	SlotMin:     0,
	SlotMax:     31,
	Timeout:     2 * time.Second,
	Parallelism: 4,
})
```

Each candidate has a `Status` and `Stage`. Without `Strict`, "valid" means setup was accepted (`setup-only`, `valid-connect`, or `valid-query`). With **strict mode** (`Strict: true`), "valid" means only **valid-query**: setup succeeded and a benign follow-up S7 query (e.g. SZL or CPU state) also succeeded. This avoids false positives from permissive gateways or simulators that accept setup but do not map to a real CPU.

Strict mode with default confirmation (try SZL, then CPU state, then protection):

```go
result, err := client.ProbeRackSlots(ctx, client.RackSlotProbeRequest{
	Address: "192.168.0.10",
	Port:    102,
	Strict:  true,  // equivalent to Confirm: client.ConfirmAny
})
```

Use a specific confirmation strategy:

```go
result, err := client.ProbeRackSlots(ctx, client.RackSlotProbeRequest{
	Address:  "192.168.0.10",
	Strict:   true,
	Confirm:  client.ConfirmSZL,  // or ConfirmCPUState, ConfirmAny
})
```

The result exposes summary counts: **SetupAccepted**, **ConfirmedByQuery**, and **TCPOnly**. In strict mode only candidates with `valid-query` are included in `result.Valid`.

| Status           | Meaning                                                         |
|------------------|------------------------------------------------------------------|
| `valid-query`    | Setup ok and follow-up query succeeded (strongest)               |
| `valid-connect`  | Setup ok; follow-up failed or not attempted                     |
| `setup-only`     | Setup ok; no follow-up (non-strict only)                         |
| `cotp-only`      | COTP ok, S7 setup failed                                         |
| `tcp-only`       | TCP ok, COTP failed                                             |
| `unreachable`    | TCP connect failed                                              |
| `rejected`       | Target rejected (S7 error)                                      |

Use `StopOnFirst: true` to stop after the first valid combination; in strict mode that means the first `valid-query`.

## Readable range scan

Scan an area to discover which byte ranges are readable (client must be connected):

```go
import (
	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
)

result, err := c.ProbeReadableRanges(ctx, client.RangeProbeRequest{
	Area:      model.AreaInputs,
	Start:     0,
	End:       256,
	Step:      8,
	ProbeSize: 8,
	Repeat:    1,
	Retries:   0,
})
// result.Spans = consolidated [Start, End) ranges per status
// result.Summary.ReadableSpans, .EmptySpans, .FailedSpans, .InconclusiveSpans
// result.Probes = raw per-offset observations
```

## Compare read

Run the same read across multiple rack/slot candidates to detect whether the endpoint responds identically (rack/slot-insensitive):

```go
import (
	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/model"
)

result, err := client.CompareRead(ctx, client.CompareReadRequest{
	Address:    "192.168.0.10",
	Port:       102,
	Candidates: []client.RackSlot{{0, 1}, {0, 2}},
	Area:       model.AreaDB,
	DBNumber:   1,
	Offset:     0,
	Size:       32,
})
// result.ByCandidate = one ReadResult per candidate
// result.RackSlotInsensitive = true if all succeeded with identical data
```

For CLI usage see [s7commctl probe rackslot](https://github.com/otfabric/s7commctl):

```sh
s7commctl probe rackslot --ip 192.168.0.10
s7commctl probe rackslot --ip 192.168.0.10 --strict
s7commctl probe rackslot --ip 192.168.0.10 --confirm szl
s7commctl probe rackslot --ip 192.168.0.10 --strict --first-confirmed
```

## Go code from a project

`gen` writes a Go file from an export of the engineering project: a structure for each data block and type, and a name for each value that has a known place. It needs no controller and no Siemens software.

```go
p, err := project.Read(project.Input{Name: "motor.db", Data: source}) // exports of TIA Portal
code, err := gen.Generate(p, manifest, gen.Options{Package: "plc"})   // the manifest gives the block numbers
err = os.WriteFile("plc/plc.go", code.Source, 0o644)
```

```go
speed, err := plc.MotorSpeed.Read(ctx, c) // float32
motor, err := plc.Motor.Read(ctx, c)      // plc.MotorDB, the whole data block
```

Generated code reads. It also writes the values that you list one by one, when the project is an export in XML, the data block carries a marker of its layout, the controller tells the length that fits, and your program permits each write. That is experimental and was tried with simulators only; it is no safety function. See [Writes from generated code](API.md#writes-from-generated-code).

A data block with optimized access has no offsets, so it gets a type and no name to read it with; the file lists what was left out and why. The code says what the project declares, and cannot say what the controller runs. See [API.md](API.md#gen-and-typed).

## Test server

Package `server` holds data blocks, inputs, outputs, markers, timers and counters in memory and answers S7 clients on ISO-on-TCP. It is for tests and test benches, not a PLC: no program, timers and counters do not run, no access protection, no TLS. For every Setup Communication, Read Var and Write Var job recorded from real S7-300, S7-400 and S7-1200 CPUs ([testdata/captures](testdata/captures/README.md)), including the S7-400's DBREAD items, it gives the CPU's answer byte for byte.

```go
srv, err := server.New(server.Config{}) // PDU up to 480, 32 connections
if err != nil {
	log.Fatal(err)
}
_ = srv.RegisterDB(1, make([]byte, 64), server.AreaOptions{})
_ = srv.RegisterDB(2, []byte{0xAA}, server.AreaOptions{ReadOnly: true})
_ = srv.RegisterArea(server.AreaMerkers, make([]byte, 32), server.AreaOptions{})
go func() { _ = srv.ListenAndServe(ctx, "127.0.0.1:1102") }()
defer srv.Close()
```

It answers Setup Communication, Read Var and Write Var (S7ANY items) with the item return codes and header errors Siemens defines (as Wireshark's s7comm dissector lists them): object does not exist `0x0A`, invalid address `0x05`, data type not supported `0x06`, data type inconsistent `0x07`, a write to a read-only area: accessing the object not allowed `0x03` (Siemens 03H "Object access is not allowed"; Snap7-based servers send `0x0A` here, see [ERRORS.md](ERRORS.md#refused-access-item-codes-and-header-errors)). An answer larger than the PDU is refused with header error `0x8500`; other jobs and user data get `0x8104` (service not implemented), except SZL reads and block counts, lists and info once `SetIdentity`, `SetCPUState`, `SetSZL` or `SetBlocks` gave the values; a PDU whose header cannot be read closes the connection. Details: [API.md](API.md#server), limits: [LIMITATIONS.md](LIMITATIONS.md).

## Simulated controller from a project

Package `twin` fills that server from an export of the engineering project: the data blocks with their start values, and the areas that the PLC tags use. A program can be tested with it before there is a PLC. Values change in steps, which are Go functions, or by a scenario in JSON, in real time or on a clock that the test moves. Answers get lost, connections end and the controller restarts when the test wants it.

```go
t, err := twin.New(p, manifest, twin.Options{}) // refuses a start value that it does not understand
defer t.Close(ctx)
err = t.Server().ListenAndServe(ctx, "127.0.0.1:1102")
```

It is experimental, and a simulator and no PLC runtime: it runs no PLC program and does not do what PLCSIM does. A test that passes with it is no evidence about a real controller. The guide is [Test without a PLC](docs/guides/test-without-a-plc.md), and [API.md](API.md#twin) has all of it.

## S7commPlus

S7commPlus is a read-only Go client for modern Siemens PLCs, tested against reference implementations and recorded protocol traffic. We welcome community contributions to extend our hardware and firmware compatibility coverage.

[Module plus](plus/README.md) opens sessions with S7-1200 and S7-1500 CPUs over S7commPlus with TLS. It browses data blocks and tags, and reads their values by name:

```sh
go get github.com/otfabric/go-s7comm/plus
```

**[Compatibility](plus/README.md#compatibility)** has what was verified, and how, for each CPU and function. No physical CPU has been tested by this project yet. The module has a version of its own ([notes](plus/RELEASE.md)), and nothing of the classic packages uses it. It writes nothing, does not log in, and falls back to nothing. [Every feature with its evidence](docs/FEATURE-STATUS.md#module-plus-s7commplus). If you have a CPU to test it with, [please report what happened](plus/README.md#reports-from-a-controller).

## Development

```sh
make check
```

Useful targets:

- `make test`
- `make test-race` — tests with race detector
- `make coverage`
- `make coverage-check` — fail below the CI minimum
- `make fuzz` — run every fuzz target (`FUZZTIME`, default 10s)
- `make cross` — cross-compile without cgo
- `make bench` — run benchmarks (discovery, probe, compare, wire parsers)
- `make bench-smoke` — run every benchmark once, as the nightly workflow does
- `make lint` — staticcheck
- `make lint-ci` — golangci-lint
- `make vuln` — govulncheck
- `make interop` — SNAP7 interop suite (requires Docker; see below)

## Interop tests

Black-box tests against both [s7comm-interop](https://github.com/otfabric/s7comm-interop) v0.12.0 servers (native Snap7 and pure-Python), using the full canonical fixture matrix. Servers listen on host ports **1102** (native), **2102** (python) and **2103** (python-snap7's own handlers); rack/slot is **0/2**.

```sh
make interop
```

This pulls pinned GHCR image digests, starts both containers per fixture, and runs `go test -tags=interop ./interop/...`. `make check` typechecks the interop package (`-tags=interop` vet/lint + compile) but does not start Docker or run the matrix.

| Variable | Purpose |
| --- | --- |
| `SNAP_INTEROP_NATIVE_IMAGE` / `SNAP_INTEROP_PYTHON_IMAGE` | Override pinned image refs |
| `SNAP_INTEROP_MANAGED=0` | Use already-running servers (`SNAP_INTEROP_NATIVE_ADDR` / `SNAP_INTEROP_PYTHON_ADDR`) |
| `SNAP_INTEROP_FIXTURE=<id>` | Run a single fixture (e.g. `basic-db`) |
| `SNAP_INTEROP_OTFABRIC_IMAGE` / `SNAP_INTEROP_SERVERS` | Add go-s7comm's own published server (`otfabric`, not a reference) / run only the named servers; see [TESTING.md](TESTING.md#interoperability-suite) |

```sh
# Against the latest published go-s7comm server (the Self-interop workflow, run by hand)
SNAP_INTEROP_SERVERS=otfabric SNAP_INTEROP_OTFABRIC_IMAGE=ghcr.io/otfabric/s7comm-interop-otfabric:latest make interop
```

## License

This project is licensed under the MIT License. See [LICENSE](./LICENSE).
