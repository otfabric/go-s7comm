# Errors and result semantics: otfabric/go-s7comm

This document is the canonical guide to how go-s7comm reports failures.
For method signatures and type layouts, see [API.md](API.md).

The releases are in [RELEASE.md](RELEASE.md).

## Table of contents

- [Quick reference](#quick-reference)
- [Outcome models](#outcome-models)
- [Structured reads (`ReadResult`)](#structured-reads-readresult)
- [Client sentinels and typed errors](#client-sentinels-and-typed-errors)
- [Wire errors](#wire-errors)
- [Server errors](#server-errors)
- [S7commPlus (module `plus`)](#s7commplus-module-plus)
- [Detection patterns](#detection-patterns)
- [CLI contract](#cli-contract)
- [Context, reconnect, and concurrency](#context-reconnect-and-concurrency)

## Quick reference

| Situation | How it is reported |
|-----------|--------------------|
| Invalid caller input (address, options, CIDR, block number, range of a scan, …) | Top-level `error`: `*client.ValidationError` |
| Byte read remote outcome (success / short / empty / rejected / timeout / …) | `(*ReadResult, nil)` — inspect `Status` / `result.Err()` |
| Bit read/write, byte write, Connect, Upload, GetCPUState, … | Strict top-level `error` |
| Best-effort ops (Identify, GetBlockInfo, ListAllBlocks, ReadDiagBuffer) | May return `(value, error)` both non-nil (partial result) |
| Not connected | `client.ErrNotConnected` (on reads: usually inside `ReadResult.Cause`) |
| Request larger than negotiated PDU | `client.ErrRequestExceedsPDU` |
| Malformed protocol framing | Often wraps `client.ErrProtocolFailure` |
| An answer longer than the negotiated PDU size, of a message type that does not answer the request, of another user data function, or of another SZL list | Wraps `client.ErrProtocolFailure`; the session stays open |
| A call given up after its request was sent (context ended, request timeout, transport failed) | The context or transport error; the session ends and later calls return `client.ErrNotConnected`. For a write (`WriteArea`, `WriteDB`, `WriteMulti` and the other calls that send Write Var) it also matches `client.ErrOutcomeUnknown`: the PLC may have applied it |
| An answer to a write (`WriteArea`, `WriteDB`, `WriteMulti` and the other calls that send Write Var) that cannot be used: another PDU reference or message type, cut, too long, does not parse, another number of item return codes, or the code `0x00` for an item | Wraps `client.ErrProtocolFailure` and also matches `client.ErrOutcomeUnknown`: the PLC may have applied the write. With the code `0x00` this is about that item only. The session stays open |
| A `Read` or `Write` of a connection a custom `Dialer` returned that does not return within the deadline set on it (without one, the bound of `WithTimeout`) plus 100 ms | An error that matches `os.ErrDeadlineExceeded`; the session ends and the connection is counted by `AbandonedConns` until its methods return |
| A call in flight when `Close` is called (also one waiting for its turn, and `Connect`) | Wraps `client.ErrClosed` (on reads: `ReadStatusTransportErr`); later calls return `client.ErrNotConnected` |
| A call whose context ends while it waits for its turn behind another call | The context error (on reads: `ReadStatusTimeout` for a deadline); nothing is sent and the session stays open |
| An operation called while no session is in place, also during a first `Connect` | `client.ErrNotConnected` at once; it does not wait for the `Connect` |
| A `Connect` that waits for another `Connect` of the client beyond the bound of `WithTimeout` | `client.ErrConnectInProgress`; the session in place is unchanged |
| A `Connect` while the `Close` of an earlier connection the `Dialer` returned has not returned, beyond the bound of `WithTimeout` | `client.ErrCloseInProgress`; nothing is installed |
| A `Connect` while two connections the `Dialer` returned are abandoned with a method still running (`AbandonedConns`) | An error that matches `client.ErrCloseInProgress`, at once; nothing is dialled |
| PLC header / item reject | `*wire.S7Error` (on reads: `ReadStatusRejected` + `ReturnCode`) |

Prefer:

```go
res, err := c.ReadDB(ctx, 1, 0, 16)
if err != nil {
    return err // validation / rare setup
}
if err := res.Err(); err != nil {
    return err // remote / transport / protocol outcome
}
// use res.Data
```

## Outcome models

Three patterns appear across the public API:

1. **Strict** — `Connect`, `Close`, `WriteArea` / `WriteDB`, `ReadBit` / `WriteBit`, `UploadBlock`, `GetCPUState`, `GetProtectionLevel`, …  
   Failure is a non-nil `error`. There is no `ReadResult`.

2. **Structured reads** — `ReadArea`, `ReadDB`, `ReadInputs`, `ReadOutputs`, `ReadMerkers`  
   - Top-level `error`: caller/input validation only (`*ValidationError`).  
   - Remote outcomes (including not-connected, timeout, rejection, short/empty): `(*ReadResult, nil)` with `Status` / `Cause` / `Message`.

3. **Best-effort** — `Identify`, `GetBlockInfo`, `ListAllBlocks`, `ReadDiagBuffer`  
   May return a partial value together with a non-nil `error`. Use both.

4. **Several items** — `ReadMulti`, `WriteMulti`, `ReadItems`, `WriteItems`  
   - `ReadMulti` returns one `*ReadResult` per address, in order, never nil, each with the statuses of a structured read; its top-level `error` is input validation only (`*ValidationError`, nothing sent). A transport failure or the end of `ctx` fails every result that is not complete by then: those of the request in flight, and those that were not asked for. The requests have the order of the addresses, and the results before keep their data.
   - `WriteMulti` returns one `error` per item, in order, and an `error` for the call. Per item: nil when written, the item return code as `*wire.S7Error` when the PLC refused it. A non-nil call error (transport, `ctx`, `ErrClosed`, `ErrNotConnected`, an answer that wraps `ErrProtocolFailure`, a job refused in the answer's header as `*wire.S7Error` with its class) is also the error of every item without an outcome of its own: those of the request in flight, those that were not sent, and those with no data. Then nil says that the PLC confirmed the whole item. The items are written in their order. Before v0.33.0 an item that was not sent could have nil beside a call error, and a result of `ReadMulti` could be nil: see [RELEASE.md](RELEASE.md#v0330). When it matches `ErrOutcomeUnknown`, the items of the request in flight that carry it may have been written. An item for which that answer has a clear code keeps it: nil or the refusal. An invalid item returns `*ValidationError` as the call error and a nil slice, and nothing is sent.
   - `ReadItems` returns one `*ReadResult` per item like `ReadMulti`. A request that the PLC refuses as a whole, or answers in a way that does not match, fails the items in it, and the other requests are still sent. An item read in several requests succeeds when all of them do; otherwise it carries the first failure and no data.
   - `WriteItems` returns one `WriteResult` per item. `written`: the PLC confirmed every byte. `refused`: it refused the item (`ReturnCode`) or its request; the other items are still written. `unknown`: the request was sent, and no answer came (transport failure, end of `ctx`) or one that cannot be used; `Err` matches `ErrOutcomeUnknown`. An answer with the code `0x00` for some items makes these `unknown`, and the others are `written` or `refused`, as their codes say. `not-sent`: the call ended before; `Err` matches `ErrNotSent` and never `ErrOutcomeUnknown`. After an unknown outcome nothing more is sent, and the call error is that failure. `Confirmed` above 0 on an item that is not written means that it is partly written.
   - An answer that does not match its request (another item count, an item longer than asked, an answer that does not parse) wraps `ErrProtocolFailure`, for a write also `ErrOutcomeUnknown`, and the session stays open. A job refused in the answer's header is a refusal, not a protocol failure.

Connectionless helpers (`Discover`, `ProbeRackSlots`, `CompareRead`) create their own sessions and return their own result types; failures are mostly top-level `error` or per-candidate statuses (see [API.md](API.md)).

## Structured reads (`ReadResult`)

```go
type ReadStatus string

const (
    ReadStatusSuccess      ReadStatus = "success"
    ReadStatusShortRead    ReadStatus = "short-read"
    ReadStatusEmptyRead    ReadStatus = "empty-read"
    ReadStatusRejected     ReadStatus = "rejected"
    ReadStatusTimeout      ReadStatus = "timeout"
    ReadStatusTransportErr ReadStatus = "transport-error"
    ReadStatusProtocolErr  ReadStatus = "protocol-error"
    ReadStatusInconclusive ReadStatus = "inconclusive" // range-probe mixed results
)

type ReadResult struct {
    Status          ReadStatus
    RequestedLength int
    ReturnedLength  int
    Data            []byte
    Warnings        []string
    Message         string // human-readable; not a stable API string
    Cause           error  // optional; for errors.Is via ReadOutcomeError.Unwrap
    ItemStatus      string
    ReturnCode      byte   // S7 item return code when Status == rejected
}

func (r *ReadResult) OK() bool
func (r *ReadResult) Success() bool // same as OK()
func (r *ReadResult) Err() error    // nil | ErrNilReadResult | *ReadOutcomeError
```

| Status | Meaning |
|--------|---------|
| `success` | Returned length equals requested |
| `short-read` | `0 < returned < requested`; `Data` holds the bytes from `Start` up to the first short chunk |
| `empty-read` | Requested > 0 but returned 0 |
| `rejected` | Target returned an S7 item/header error (`ReturnCode` set when item-level) |
| `timeout` | Context or network timeout |
| `transport-error` | Connection or send/receive failure (includes not connected) |
| `protocol-error` | COTP/S7 parse, PDU size, or framing error; also a Read Var item with more bytes than requested |
| `inconclusive` | Mixed results across retries/repeats (range probe) |

**Stability:** Treat `Status` (and `ReturnCode` when rejected) as the machine-readable contract. `Message` is descriptive only. `Cause` is optional and may be joined; use `errors.Is` / `errors.As`, not exact join shape.

**Snap7 out-of-range:** Non-success Read Var items with transport size `0x00` parse as rejected items (not protocol-failure). Typical item code is address fault (`0x05`).

**Bit vs byte reads:** `ReadBit` / `WriteBit` do **not** return `ReadResult`. They return a strict `error` (`*ValidationError`, `ErrNotConnected`, `*wire.S7Error`, or wrapped `ErrProtocolFailure`).

## Client sentinels and typed errors

| Symbol | Kind | Notes |
|--------|------|--------|
| `ErrNotConnected` | sentinel | No active session: before `Connect`, after `Close`, and after a call that ended the session (see [Context, reconnect, and concurrency](#context-reconnect-and-concurrency)) |
| `ErrClosed` | sentinel | The call was in flight when `Close` was called (running, waiting for its turn, or `Connect`); a call made after `Close` returns `ErrNotConnected` instead. A call that was waiting for the peer also matches go-cotp's `cotp.ErrClosed` |
| `ErrConnectInProgress` | sentinel | `Connect` waited for another `Connect` of the client (possibly one whose `Dialer` has not returned) for the bound of `WithTimeout` (5 s when 0) and gave up; nothing was dialled and the session in place is unchanged |
| `ErrCloseInProgress` | sentinel | `Connect` waited for the `Close` of an earlier connection the `Dialer` returned (`AbandonedCloses`) for the bound of `WithTimeout` (5 s when 0) and gave up, or found it running when it would install its session; nothing was installed. Since v0.25.0. Since v0.26.0 also returned, at once and without dialling, while two connections the `Dialer` returned are abandoned with a method still running (`AbandonedConns`) |
| `ErrOutcomeUnknown` | sentinel | Matched, besides the error that says what happened, by every error of a write after its request was sent, unless the PLC clearly refused it: no answer was read (context, timeout, transport), or one came that cannot be used (`ErrProtocolFailure`). An answer that has the item return code `0x00` for one item, and as many codes as items, cannot be used for that item only. The PLC may have applied the write, or not, and the client sends nothing again. Do not do so automatically either: reading the value back shows what it is now, not whether this write was carried out. A refusal (an error in the answer's header, or an item return code) does not match it, and neither does a write that was not sent. For a write in several requests it is about the one in flight: those before it were written. `WriteMulti` gives the error to the items after that request too, which were not sent; `WriteItems` tells them apart. Since v0.26.0; before v0.33.0 an answer that could not be used matched it in `WriteItems` only |
| `ErrNotSent` | sentinel | The item of `WriteItems` was not sent, because the call ended before its request. Also: the operation of a `Session.Do` did not run, because no connection could be made; the error then matches the context's error and that of the last attempt too |
| `ErrInDialer` | sentinel | `Connect` was called from the `Dialer` of the client's `Connect` in progress, with the Dialer's context; best-effort (with another context: `ErrConnectInProgress`) |
| `ErrRequestExceedsPDU` | sentinel | Request size > negotiated PDU |
| `ErrProtocolFailure` | sentinel | Advanced/diagnostic; often wrapped on handshake/`sendReceive`/bit decode failures |
| `ErrNilReadResult` | sentinel | `(*ReadResult)(nil).Err()` |
| `ErrNotAllowed` | sentinel | The request is outside the client's own tables (`WithAllowedJobs`, `WithAllowedUserdata`). Nothing was sent; the session is unchanged. `ReadArea`, `ReadMulti` and `ProbeReadableRanges` return it as their error, with no result |
| `NotAllowedError` | typed | The refused request: `Function` (a job) or `Group` (user data, `Userdata` true); matches `ErrNotAllowed` |
| `ValidationError` | typed | Invalid caller input; `errors.As` |
| `PDURefMismatchError` | typed | Response PDU ref ≠ expected; setup may return bare; request path often `errors.Join(ErrProtocolFailure, …)` |
| `ReadOutcomeError` | typed | From `ReadResult.Err()`; `Unwrap()` → `Cause` |

Stable and documented for application code: `ErrNotConnected`, `ErrClosed`, `ErrRequestExceedsPDU`, `ErrNotAllowed`, `NotAllowedError`, `PDURefMismatchError`, `ValidationError`, and `ReadStatus` values. Prefer classifying reads by `Status` over matching every wrapped cause.

## Wire errors

Useful when inspecting PLC responses or building custom PDUs. The high-level client already maps most of these into `ReadResult` statuses or wrapped errors.

### `S7Error`

```go
type S7Error struct {
    Class   byte
    Code    byte
    Message string
}
```

- Header errors: `Class` / `Code` from the S7 ack header (`NewS7Error`, `NewS7ErrorWithParam`).
- Item rejects: often `Code` = item return code via `ReturnCodeError` (e.g. address fault `0x05`).
- Some parse failures use Message-only `S7Error` (no Class/Code).
- User data refusals (SZL reads, block functions): `Code` is the item return code of the data section, as for a read (`0x0A` when the list or block does not exist). When the parameter section carries an error code as well, the message names it: a recorded CPU 315-2 PN/DP refuses an SZL list with `0xD402` and a block with `0xD209`, each with return code `0x0A`, and `GetBlockInfo` for that block returns `Code` `0x0A` with the message `object not available (parameter error 0xD209: one of the given blocks not found on module)`. An error code on an answer whose data section does not report a refusal is returned with `Class` its high byte and `Code` its low byte, and the data is not used.

Helpers: `HeaderErrorString`, `ItemReturnCodeString`, `ErrClassString`, `ParamErrorFromParam`, `ParamErrorCodeString`.

### Refused access: item codes and header errors

A PLC can refuse access in two different places. Keep them apart in error handling; one does not imply the other.

| Where | Codes | What it means | In this library |
|---|---|---|---|
| Item return code of one Read Var or Write Var item | `0x03` | Object access is not allowed, e.g. a write to a write-protected DB | `S7Error` with `Class` 0, `Code` `0x03` ("access denied"); reads: `ReadStatusRejected`, `ReturnCode` `0x03` |
| | `0x05` | Invalid address (syntax ID, range, type, bit number) | `Code` `0x05` |
| | `0x0A` | The object does not exist, or the range limit was exceeded | `Code` `0x0A` |
| Header error class and code of the whole job | `0x81/0x04`, `0x85/xx` | The job is refused, e.g. PUT/GET access is disabled on an S7-1200/1500 | `S7Error` with `Class` and `Code` |
| | `0x83/0x04` | The same refusal in the form an S7-300 sends ([Apache PLC4X, 2026-08-16](https://www.mail-archive.com/commits@plc4x.apache.org/msg24099.html)); `HeaderErrorString` gives the generic Siemens text for this code ("no further parallel upload possible") | `S7Error` `Class` `0x83`, `Code` `0x04` |

The item codes are the Siemens ones: STEP 7 V20, [Use of FETCH/WRITE (S7-300, S7-400)](https://docs.tia.siemens.cloud/r/en-us/v20/editing-devices-and-networks/configure-networks/communication-via-connections/connection-types-s7-300-s7-400-s7-1500/fetch/write-mode-s7-300-s7-400/use-of-fetch/write-s7-300-s7-400), diagnostic-buffer codes 03H "Object access is not allowed", 05H "Invalid address", 0AH "The object does not exist, or the range limit was exceeded"; Wireshark's s7comm dissector and the PLC4X S7 model name them the same way. Snap7-based servers send `0x0A` for every refused write, including a write to a read-only area, because Snap7 has no code for refused access ([s7comm-interop COMPATIBILITY.md](https://github.com/otfabric/s7comm-interop/blob/main/docs/COMPATIBILITY.md#write-to-a-read-only-area-0x03-and-0x0a)); a client must therefore not read `0x0A` as "the DB does not exist" without more context.

Recorded evidence ([testdata/captures](testdata/captures/README.md)): a CPU 315-2 PN/DP (firmware V3.2.7) answers one Write Var of M, I, Q, a timer and a counter with `FF FF FF 03 03`, refusing the writes to the existing timer and counter as object access not allowed, while it reads all five; it answers a read of a DB that does not exist with `0x0A`. `ParseWriteVarResponse` reports the first refused item of such an answer; package `server` refuses writes to its timers and counters the same way. A CPU 1214C DC/DC/DC (S7-1200, firmware V4.2) with DB 1 write-protected and PUT/GET enabled answers a python-snap7 write to DB1.DBB0 with item code `0x03` and no header error ([python-snap7#976](https://github.com/gijzelaerr/python-snap7/issues/976#issuecomment-6800464989); `wire` `TestCapturesWriteProtectedDBIsAccessDenied`): the code package `server` sends for a read-only DB, and not the `0x0A` of Snap7-based servers ([s7comm-interop#19](https://github.com/otfabric/s7comm-interop/issues/19)). No capture holds an S7-300, S7-400 or S7-1500 answering this case.

### Other wire types and sentinels

| Symbol | Notes |
|--------|--------|
| `UnsupportedSyntaxError` | From `ValidateRequestSyntax` when syntax ≠ S7ANY |
| `ErrShortS7Header` | Framing |
| `ErrInvalidS7ProtocolID` | Framing |
| `ErrShortS7AckHeader` | Framing |
| `ErrS7PayloadLength` | Framing |
| `ErrTruncatedItemHeader` | Read Var item parse |
| `ErrTruncatedItemPayload` | Read Var item parse |
| `ErrInvalidParamLength` | Reserved: exported, but no function in this module returns it today |
| `ErrInvalidDataLength` | Reserved: exported, but no function in this module returns it today |
| `ErrUnknownBlockType` | `EncodeStartUploadRequest` input |
| `ErrMalformedRequest` | Server-side decoders (`ParseSetupCommRequest`, `ParseReadVarRequest`, `ParseReadVarDBRead`, `ParseWriteVarRequest`): a job's parameter or data section does not match its declared layout |
| `ErrOutOfRange` | Request encoder input that does not fit its wire field (`EncodeS7Header`, `EncodeS7Any`, `EncodeS7AnyBit`, Read/Write Var and Setup Communication encoders, `EncodeStartUploadRequest` block number). The client checks the same limits first and returns `*ValidationError` |

COTP/TPKT transport errors come from [go-cotp](https://github.com/otfabric/go-cotp) / [go-tpkt](https://github.com/otfabric/go-tpkt), not this module.

### Value errors (`model/codec`)

| Sentinel | Meaning |
|---|---|
| `codec.ErrLength` | The data has not exactly the number of bytes of the type. Nothing was decoded |
| `codec.ErrOutOfRange` | The bytes are no value of the type (month 13, a string longer than declared), or the value to encode does not fit exactly |

The older `Decode` functions return no error ([API.md](API.md#value-encodersdecoders)).

### Project errors (`project`)

`project.Read`, `ReadManifest`, `Project.Layout` and `Project.Layouts` return a `*project.Error` with the file and the line, and no result with it. `Layout` with the name of a block that is not in the project returns a plain error.

| Sentinel | Meaning |
|---|---|
| `project.ErrSyntax` | The text is not what TIA Portal writes, is not UTF-8, or has a type that contains itself; an XML file has a version of the member format that is not known, a document type, or a member that shares the place of another one |
| `project.ErrLimit` | A source is larger than the package takes ([SECURITY.md](SECURITY.md#project-files)), or the reasons why a data block has no layout have more than `MaxBytes` of paths |
| `project.ErrConflict` | Two sources have one name, or define one block, type, tag table, tag or constant differently; or a manifest gives an offset or a size that is not the computed one, or another block number than the source |
| `project.ErrManifest` | A manifest is not well formed, or names a block or member that the project does not have |
| `project.ErrName` | `Names.Find`: no value has that name. A data block, a structure and an array are more than one value |

What is well formed and not understood is no error. It is in `Project.Issues`, and what keeps a block from having offsets is in `Layout.Notes`.

### Generated code (`gen`, `typed`)

`gen.Generate` returns no code with an error. It also returns the errors of `Project.Layout`.

| Sentinel | Meaning |
|---|---|
| `gen.ErrName` | A name cannot be one of Go, two things get the same one, or an option names something that the project does not have |
| `gen.ErrLimit` | The code is larger than `gen.Options.Size` |
| `gen.ErrNotWritable` | A value in `gen.Options.Writable` cannot be written, or a data block does not end with the marker of its layout. The text has the reason for each |
| `typed.ErrMapping` | The generated type was changed and does not describe the value, a member of a member was asked for, there can be no data block with that number or size, or the value is not one that can be written. Nothing was written |
| `typed.ErrValue` | Some bytes are no value of their type. The error is a `typed.ValueErrors` with a `typed.ValueError` for each, which has its name, and it matches the error of `model/codec`; the result has every other value. From `Write`: the value is NaN or infinity, or does not fit its type exactly; nothing was sent |
| `typed.ErrBlock` | `Block.Check` and `Write`: the controller tells another length for the data block than the project has |
| `typed.ErrUnverified` | `Block.Check`, `Block.CheckMarker` and `Write`: not known. The controller did not tell (the error also matches that of the client), or its answer can mean both: see [API.md](API.md#gen-and-typed). Not a match, and not a mismatch |
| `typed.ErrMarker` | `Block.CheckMarker` and `Write`: the data block of the controller has no layout marker, that of another layout, that of the same layout with other restrictions, or one of another version |
| `typed.ErrNotAuthorized` | `Write`: the function of the `Writer` refused it (its error matches too), or there is none, or its answer got old (next row). Nothing was sent |
| `typed.ErrAuthorizationExpired` | `Write`, beside `ErrNotAuthorized`: the function permitted the write, and before it was sent another write of the value was sent or tried, `Resolve` was called for it, or the write waited more than 10 seconds for its turn. No refusal by the function: call `Write` again, which asks it again. Nothing was sent |
| `typed.ErrUnresolved` | `Write`: an earlier write of this value with this `Writer` had an unknown outcome, or did not return because code of the program panicked within it, and nobody called `Writer.Resolve`. Another `Writer` does not know of it |

`typed.Writable.Write` returns an `Outcome` with every error: `refused`, `unknown` or `not-sent`. Only `unknown` matches `client.ErrOutcomeUnknown`. After it, do not write again before you know what happened. The table is in [API.md](API.md#writes-from-generated-code).

An error of the client comes out of `typed.ReadOnly.Read` wrapped, with the name of the value before it.

### Permissions to write by name (`permit`)

`permit.Read` returns no `Permit` with an error, and `permit.Marker` no values. The text has every reason. Files that are no export give an error of package `project`, wrapped.

| Sentinel | Meaning |
|---|---|
| `permit.ErrNotWritable` | A value of the list cannot be written, the list is empty, a file is no export in XML, or a data block has no marker or a stale one. The text has the start values to enter when only they are wrong |
| `permit.ErrFingerprint` | `Read`: nothing else is wrong, and the program has no fingerprint or another one. The text has the right one. It is for a person who looks at what changed, and not for the program |

The two never come together.

### Simulated controller (`twin`)

`twin.New` returns no twin with an error. It also returns the errors of `Project.Layout`, for a manifest that does not fit the project, and those of `server`.

`Twin.Advance` joins the errors of the steps that failed, each with the name of its task and its time. The same errors are in `TaskStats.Err` and in the events of the kind `TaskFailed`. `Twin.Do` returns that of its function as it is. What your function returns is not turned into text by the twin: that happens when you ask an error for it.

| Sentinel | Meaning |
|---|---|
| `twin.ErrIncomplete` | Start values are not understood, and `Options.ZeroUnknown` is not set. The error is a `*twin.IncompleteError` with all of them; its text has the first 20 |
| `twin.ErrLimit` | The project, a scenario, a step or a move of the clock needs more than its limits permit; the text names the limit. `New` stops there: there is no list of what was too much. `Advance` with too many steps does not move the clock |
| `twin.ErrOptions` | There is no project, a size or the budget is negative, the other project of `ChangeProject` is for another CPU family, `SetCPUState` when the twin does not tell its state, or `Options.Server` or `Options.Identity` is not valid. Also `Advance` without `Options.Simulated`, or with a time below zero; `Start` without `Options.WaitForStart` (`ErrClosed` when the twin is closed), and `New` with both |
| `twin.ErrStarted` | `Start`: an earlier call started the clock. The time zero is that of the earlier one, and nothing changed |
| `twin.ErrStillRunning` | `Close`: the context ended before every function of the program returned, or the `Close` of a listener or connection. The text says which, and the error of the context matches too. It can come later than the context ends, by at most `server.Config.CloseTimeout`. `Task.Start`: the function of the task has not returned from a step that was given up |
| `twin.ErrClosed` | The twin is closed: `Start`, `Every`, `Task.Start`, `SetFault`, `SimulateRestart`, `ChangeProject`, `SetCPUState`, and `Advance` and `Do`, also when `Close` came while they ran |
| `twin.ErrFault` | `SetFault`: a fault that cannot be, or a name that the project does not have. `ErrOptions` matches too when it needs a CPU state that the twin does not tell, and the errors of `New` match for the project of a fault |
| `twin.ErrReplaced` | `Do`: a simulated restart, or another project, came while the function ran. Nothing of it was applied. For a step of a task this is no failure and no error |
| `twin.ErrScenario` | A scenario is not well formed (`ParseScenario`, with the line) or does not fit the project (`New`, with the name or the number of the signal) |
| `twin.ErrTask` | `Every`: no name, a name that another task has, no function, or a period that is not possible. `Do`: no function |
| `twin.ErrValue` | A step, or a scenario, uses a name that the twin does not have, or a value that does not fit it. The step fails, whatever its function returns. For a name in a data block `project.ErrName` matches too |
| `twin.ErrPanic` | The function of a step panicked, or ended its goroutine. The text has what it panicked with |
| `twin.ErrBudget` | A step took longer than `Options.Budget`, or than the context of `Advance` or `Do`, whose error matches too. Also `Do` when its context ended before the step began |
| `twin.ErrBusy` | `Advance`, and `Do` in simulated time, while another call of one of them runs; `Advance`, `Do` and `Flush` from a step; `Flush` from `Options.Events`. None of them waits |

## Server errors

Package `server` (the in-memory test server) returns plain errors that wrap these sentinels; match them with `errors.Is`.

| Sentinel | Returned by | Meaning |
|----------|-------------|---------|
| `server.ErrServerClosed` | `Serve`, `ListenAndServe` | The server was closed with `Close` (`ctx.Err()` is returned instead when `ctx` ends) |
| `server.ErrUnknownArea` | `RegisterArea`, `RegisterDB`, `Replace`, `Read`, `Write` | The area or DB number is not registered, or not one the server holds; `RegisterArea(AreaDB, …)` also returns it (use `RegisterDB`) |
| `server.ErrAreaExists` | `RegisterArea`, `RegisterDB`, `Replace` | The area or DB number is already registered, or twice in one content |
| `server.ErrOutOfRange` | `RegisterArea`, `RegisterDB`, `Replace`, `Read`, `Write` | The area size is not in 1..`MaxAreaSize`, or the span is not inside the area |

The reasons of a `ConnectionEvent` (`Config.OnConnection`), and the error `Config.Admit` returns to choose its refusal:

| Sentinel | Where | Meaning |
|----------|-------|---------|
| `server.ErrAddressUnknown` | returned (or wrapped) by `Admit` | Refuse with COTP disconnect reason 3 (address unknown) instead of 0 (not specified) |
| `server.ErrNotAdmitted` | `ConnRefused` | `Admit` refused; joined to the error it returned |
| `server.ErrDecisionFailed` | `ConnRefused` | `Admit` (or a method of the error it returned) panicked, or `Admit` admitted after its context ended (handshake timeout, `Close`); closed without a disconnect request. The panic value is rendered without calling its methods: a value of an application type as `panic value of type T` |
| `server.ErrConnectionLimit` | `ConnRefused` | closed on accept, before COTP, when the connections in their handshake are at their bound (in all, or from its source: an IPv4 address or an IPv6 /64, lingering connections included), reported off the accept loop, those since the previous report together (`ConnectionEvent.Count`), and counted by `Server.HandshakeRefusals`; or refused with COTP disconnect reason 1 (congestion at TSAP) after `Admit` allowed it, when `MaxConnections` admitted clients were being served |
| `server.ErrMalformedPDU` | `ConnClosed` | A PDU whose S7 header cannot be read |
| `server.ErrCallbackExited` | `ConnRefused`, `ConnClosed` | A callback ended the connection's goroutine (`runtime.Goexit`); the connection was released |
| `server.ErrServerClosed` | `ConnClosed` | `Close` ended the connection |
| `server.ErrDisconnected` | `ConnClosed`, `ConnRefused` | The application ended the connection: `Disconnect`, `Replace`, `SetReachable` or a fault; or the server is not reachable |

Any other reason is the error of the transport or of the COTP handshake (an ended `IdleTimeout` matches `context.DeadlineExceeded`). An item a hook refuses carries the hook's code; a hook that panics, or that allows after `Close`, is answered `0x01` (hardware fault) and nothing is applied.

## S7commPlus (module `plus`)

Module [plus](plus/README.md) has its own version and its own errors. None of them matches one of this module, also where the names are the same. [plus/README.md](plus/README.md#which-cpus) says what each means and what comes beside it:

`plus.ErrConfig`, `plus.ErrTLSNotOffered`, `plus.ErrSessionKey`, `plus.ErrCertificate`, `plus.ErrProtocol`, `plus.ErrLimit`, `plus.ErrNoType`, `plus.ErrName`, `plus.ErrUnsupported`, `plus.ErrAuthenticationRequired`, `plus.ErrNoAccessLevel`, `plus.ErrEmptyProgram`, `plus.ErrStale`, `plus.ErrValue`, `plus.ErrDisconnected`, `plus.ErrClosed`, `plus.ErrSubscriptionClosed`.

## Detection patterns

```go
import (
    "errors"

    "github.com/otfabric/go-s7comm/client"
    "github.com/otfabric/go-s7comm/wire"
)

// Validation
var ve *client.ValidationError
if errors.As(err, &ve) { /* bad input */ }

// Not connected (strict APIs or ReadResult.Cause)
if errors.Is(err, client.ErrNotConnected) { /* … */ }

// Ended by Close while in flight
if errors.Is(err, client.ErrClosed) { /* … */ }

// PDU size
if errors.Is(err, client.ErrRequestExceedsPDU) { /* … */ }

// PDU reference mismatch
var pref *client.PDURefMismatchError
if errors.As(err, &pref) { /* … */ }

// PLC / item reject
var s7err *wire.S7Error
if errors.As(err, &s7err) { /* s7err.Code, s7err.Class */ }

// Structured read
if res, err := c.ReadArea(ctx, addr); err != nil {
    // validation
} else if err := res.Err(); err != nil {
    switch res.Status {
    case client.ReadStatusRejected:
        // res.ReturnCode
    case client.ReadStatusTimeout:
        // …
    }
}
```

## CLI contract

For CLIs (e.g. s7commctl) that must map library outcomes to exit codes:

- **Top-level `error`**: connection/setup/validation failure → non-zero exit; do not treat as success.
- **`ReadResult.Status`**: if `err == nil` but `!result.OK()`, treat as failure unless the CLI explicitly allows it (e.g. `--allow-short`).
- **Default**: only `success` is success; `short-read`, `empty-read`, `rejected`, and other non-success statuses fail.
- **`--strict-read`** (if implemented): fail when status ≠ `success` or `ReturnedLength != RequestedLength`.
- **`--allow-short`** (if implemented): may treat short/empty as success for exploration while still printing the real status.

## Context, reconnect, and concurrency

- **Cancel without deadline** ends a `Connect` in its dial (a custom `Dialer`
  stops only if it honors `ctx`; one that does not runs on, and keeps the
  client's connect slot until it returns) and go-cotp `WriteTSDU` /
  `ReadTSDU` (go-cotp arms a watcher that forces a past deadline on `ctx.Done`).
- **A call that is given up after its request was sent ends the session.** When
  the context of a call ends (cancel or deadline) once the request has been
  sent, or the transport fails during the exchange, the client closes the
  connection and clears the session. The call returns its context or transport
  error; `ConnectionInfo()` and `PDUSize()` then report zero values; every
  later call returns `ErrNotConnected` (reads: status `transport-error`) and
  sends nothing, until `Connect` succeeds again. The reason is the protocol:
  answers come back in order on the one connection, so the answer to the
  request that was given up would be the first thing the next call reads.
  go-cotp itself keeps a connection open when a context ends a read before
  any octet arrived, which is why the client ends the session.
- A context that has already ended when a call starts sends nothing and leaves
  the session as it is. An answer that arrives and is refused (another PDU
  reference, a message type that does not answer the request, a length above
  the negotiated PDU size, content that does not decode) also leaves it open:
  the stream is still aligned, and the next call is answered.
- Prefer `context.WithTimeout` / `WithDeadline` for wall-clock bounds on an
  operation. Client option `WithTimeout` applies to **Connect**/dial (and is
  wrapped into the COTP and S7 setup contexts); it does **not** bound later
  calls. `WithRequestTimeout(d)` (default 0: none) bounds each request after
  Connect: sending one request PDU and waiting for its answer, each request
  of a call of several (chunks, follow-up packets, upload segments)
  separately. The earlier of it and the call's context deadline wins. A
  request that runs out of time returns `context.DeadlineExceeded` (reads:
  status `timeout`) and, once the request was sent, ends the session like a
  context deadline. It does not bound the pauses of `WithRateLimit`, the
  wait for the client's turn, or Connect.
- A call waits for its turn while another call on the same client is in
  flight. When its context ends while it waits, it returns that context's
  error, sends nothing and leaves the session as it is.
- A `Dialer` error is returned wrapped as `TCP connect: …`, so `errors.Is` /
  `errors.As` reach it. With `WithAutoRackSlot`, the final
  `auto rack/slot connect failed …` error wraps the last attempt's error.
  The scan helpers report it per attempt: `CompareRead` in
  `ReadResult.Cause`, `ProbeRackSlots` as the text of
  `RackSlotCandidate.Error` (stage `tcp`); `Discover` counts it as a failed
  rack/slot attempt.
- Without cancel, a deadline **or** a request timeout, open-session TSDU I/O can block
  indefinitely, until the transport fails or `Close` ends the call.
- Rate-limit waits, multi-chunk loops, discover/probe between jobs, and
  auto rack/slot attempts honor `ctx.Err()` / `ctx.Done()`.
- `UploadBlock` end-upload cleanup uses `context.WithTimeout(context.Background(), 500ms)`
  and ignores the caller context (best-effort; cleanup errors are logged only).
  When the upload ended the session, the cleanup sends nothing.
- `UploadBlock` asks for each segment once. A failure on a segment ends the
  upload; the request is not repeated, because the CPU answers each request
  with the next segment.
- A second `Connect()` replaces the session only after the new handshake succeeds;
  a failed reconnect does not drop a healthy session. Its dial, handshake and
  setup (every candidate of auto rack/slot) do not hold the client's turn:
  operations issued meanwhile run on the previously established session, or
  return `ErrNotConnected` at once when there is none. `Connect` takes the
  turn only to install the new session, once the operation in flight has
  ended; when that operation does not end within `WithTimeout`, `Connect`
  fails and the session in place is kept. The new connection need not reach
  the same device as the old one.
- `Connect`s of one client run one at a time. One that waits for another
  returns its context's error, `ErrClosed`, or `ErrConnectInProgress` after
  the bound of `WithTimeout` (5 s when it is 0), whichever comes first.
- The client does not auto-reconnect; after `Close`, a call that ended the
  session or a transport failure, call `Connect` again, or use a `Session`
  ([API.md](API.md#session-and-polling)). `Session.Do` connects when there is no
  connection, runs its operation once and never repeats it. Its error is that of
  the operation, or matches `ErrNotSent` when the operation did not run.
- Concurrent use is safe, but protocol ops are serialized per client (`reqLock`);
  long ops (e.g. `UploadBlock`) block other requests on that client, which wait
  for their turn until their context ends.
- `Close` is safe to call more than once and from multiple goroutines. It
  ends the call in flight and does not wait for it: it closes the connection,
  so a call waiting for the peer returns at once, and it ends a `Connect` in
  flight (its dial, handshake or setup). Every call in flight when `Close` is
  called, also one waiting for its turn, returns an error that matches
  `ErrClosed` (reads: status `transport-error`); one that was waiting for the
  peer also matches `cotp.ErrClosed`. A call in a pause of `WithRateLimit`
  returns at once too, and sends nothing more. A `Connect` that `Close`
  ended leaves no session, also when it was to replace one. Calls made after
  `Close` return `ErrNotConnected` until `Connect` succeeds again.
- A `Dialer` runs on a goroutine of the client, without the client's turn.
  It may call any method of its client. An operation runs on the session in
  place, or returns `ErrNotConnected` at once when there is none. `Close`
  ends the `Connect` that runs the `Dialer` (`ErrClosed`). `Connect` returns
  `ErrInDialer` at once when called with the Dialer's context, or one derived
  from it; with another context the call is not recognised and returns
  `ErrConnectInProgress` after the bound of `WithTimeout`.
- A `Dialer`, or the connection it returned during the setup, that panics or
  calls `runtime.Goexit` fails its `Connect` with an error (`application
  code panicked: …`, `application code ended its goroutine …`); the session
  in place is kept and the next `Connect` dials again.
- With a custom `Dialer`, `Close` and the end of a session wait at most the
  bound of `WithTimeout` for the connection's `Close`; `Close` then returns
  an error that matches `context.DeadlineExceeded`. That `Close` is counted
  by `AbandonedCloses` until it returns; meanwhile `Connect` waits for it at
  most the bound of `WithTimeout` and returns `ErrCloseInProgress`, and no
  session is installed, so such `Close` calls do not accumulate. The `Close`
  of a connection a `Connect` replaced is one of them (since v0.26.0).
- The other methods of a connection a custom `Dialer` returned (`Read`,
  `Write`, deadlines, addresses, and the methods of the errors they return)
  run on goroutines of the client, not on the goroutine of the call, which
  holds the client's turn. A `Read` or `Write` that has not returned within
  the deadline set on the connection (without one, the bound of
  `WithTimeout`) plus 100 ms ends the call with an error that matches
  `os.ErrDeadlineExceeded` and ends the session; the connection is counted
  by `AbandonedConns` until its methods return, and while two are, `Connect`
  returns an error that matches `ErrCloseInProgress` at once. During the
  call, an error of the connection matches through `errors.Is` the
  sentinels it matched (`io.EOF`, `net.ErrClosed`,
  `os.ErrDeadlineExceeded`, the `syscall` errors of a reset or a timeout);
  once the call has returned, `errors.Is` and `errors.As` also reach the
  connection's own error. A method that panics or calls `runtime.Goexit`
  fails the call with an error. Since v0.26.0.
- A `Logger` runs on the goroutine of the call that logs, after that call
  has given the client's turn back: it may call any method of the client.
  A `Logger` that does not return normally is not recovered by the client:
  the unwinding reaches the caller of the call, which gives the client's
  turn back; the session in place is kept.
