# API Reference: otfabric/go-s7comm

This document describes the public API exposed by the module and gives practical behavior notes.
The releases are in [RELEASE.md](RELEASE.md).

Error and result semantics (when to use `errors.As` / `ReadResult.Status`, CLI exit-code contract, wire sentinels) live in **[ERRORS.md](ERRORS.md)**.

## Table of contents

- [Packages](#packages)
- [client](#client)
  - [Construction and lifecycle](#construction-and-lifecycle)
  - [Read result model](#read-result-model)
  - [Read/write API](#readwrite-api)
  - [Range scan API](#range-scan-api)
  - [Compare read API](#compare-read-api)
  - [Discovery API](#discovery-api)
  - [Rack/Slot Probe API](#rackslot-probe-api)
  - [Identification, diagnostics, and blocks](#identification-diagnostics-and-blocks)
  - [Client options](#client-options)
- [model](#model)
  - [Addressing and enums](#addressing-and-enums)
  - [Blocks and device metadata](#blocks-and-device-metadata)
  - [Value encoders/decoders](#value-encodersdecoders)
- [wire](#wire)
  - [Transport stack (go-cotp)](#transport-stack-go-cotp)
  - [TSAP helpers](#tsap-helpers)
  - [S7 headers](#s7-headers)
  - [PDUs](#pdus)
  - [Inspection and errors](#inspection-and-errors)
  - [Diagnostic helpers](#diagnostic-helpers)
- [server](#server)
- [project](#project)
- [gen and typed](#gen-and-typed)
- [permit](#permit)
- [twin](#twin)
- [Related docs](#related-docs)

## Packages

- **client** — High-level PLC operations (connect, read/write, range scan, compare read, discovery, rack/slot probe, SZL, blocks). Uses [go-cotp](https://github.com/otfabric/go-cotp) TP0 service (`Connect` / `ReadTSDU` / `WriteTSDU`); TPKT is owned by go-cotp via go-tpkt.
- **model** — Domain data types, areas, value encoders/decoders, device and fingerprint structures
- **model/codec** — Encode/decode helpers (also re-exported from `model`)
- **wire** — S7 PDU encoding/parsing and S7 TSAP helpers (does not own TPKT or COTP framing)
- **server** — In-memory S7 server for tests: Setup Communication, Read Var, Write Var
- **project** — Offline reader for data blocks, user-defined types and tag tables from TIA Portal exports
- **gen** — Offline generator of Go types and typed names from a project
- **typed** — What generated code uses: `ReadOnly[T]` to read a value, `Writable[T]` to write one that was listed
- **permit** — Offline: which values of data blocks a program may write by name, from an export
- **twin** — A simulated controller made from a project, for tests
- **interop** — Not a library API. Build-tagged test package (`go test -tags=interop ./interop/...`) for s7comm-interop dual-server black-box tests

There is no `transport` package. Live I/O uses go-cotp; go-tpkt is only a transitive dependency of go-cotp.

## client

```go
import "github.com/otfabric/go-s7comm/client"
```

### Construction and lifecycle

```go
func New(host string, opts ...Option) *Client
func (c *Client) Connect(ctx context.Context) error
func (c *Client) Close() error
func (c *Client) AbandonedCloses() int // Closes of a Dialer's connection past the bound of WithTimeout, not yet returned: 0 or 1
func (c *Client) AbandonedConns() int  // connections of a Dialer abandoned with a method still running (since v0.26.0)
func (c *Client) ConnectionInfo() model.ConnectionInfo
func (c *Client) PDUSize() int
```

Behavior notes:

- Connect performs TCP dial, go-cotp TP0 handshake (`cotp.Connect` with two-byte big-endian TSAP selectors), and S7 setup communication. S7 PDUs are exchanged as complete TSDUs (`WriteTSDU` / `ReadTSDU`). Default COTP `MaxTPDULength` offer is 1024. The client accepts TSDUs of at most 65535 bytes, the largest S7 PDU.
- The negotiated PDU size is at most the proposed one (`WithMaxPDU`, default 480): negotiation can only lower the proposal, so a larger size in the setup answer counts as the proposal. An answer longer than the negotiated size (the proposed size when the setup answer grants 0) is refused with an error that matches `ErrProtocolFailure`. All limits on what a peer can send are in [SECURITY.md](SECURITY.md#limits-on-what-a-peer-can-send).
- An answer must be of a message type that answers the request: an acknowledgement (Ack-Data, or Ack) for a job, user data for a user data request. Anything else with the request's PDU reference is refused (`ErrProtocolFailure`).
- A second Connect() on an already-connected client only replaces the session after the new handshake succeeds; a failed reconnect leaves the existing session intact.
- Connect dials, completes the COTP handshake and runs S7 setup (for every candidate of auto rack/slot) without the client's call turn. Operations issued meanwhile run at once on the previously established session and reach the peer of the old connection; with no session in place they return `ErrNotConnected` at once. Connect takes the turn only to install the new session, after the operation in flight has ended, so the old connection is never closed under an operation; that wait is bounded by `WithTimeout`. The new connection need not reach the same device as the old one (DNS, a `Dialer`, auto rack/slot); `ConnectionInfo()` describes the session in place.
- Connects of one client run one at a time. A Connect that waits for another returns `ErrConnectInProgress` after the bound of `WithTimeout` (5 s when it is 0), or earlier its context's error or `ErrClosed`. With a custom `Dialer`, a Connect also waits for the `Close` of an earlier connection that has not returned (`AbandonedCloses`) at most that bound, and then returns `ErrCloseInProgress`; no session is installed while such a `Close` runs, and the `Close` of a connection a Connect replaced waits for it too, so the client runs at most one (since v0.26.0; v0.25.0 ran the replaced connection's `Close` apart). While two connections of the `Dialer` are abandoned with a method still running (`AbandonedConns`), Connect returns an error that matches `ErrCloseInProgress` at once and dials nothing.
- The methods of a connection a custom `Dialer` returned (`Read`, `Write`, deadlines, addresses, and the methods of the errors they return) run on goroutines of the client, never on the goroutine of an operation, which holds the turn. An operation waits for `Read` or `Write` until the deadline set on the connection, or without one the bound of `WithTimeout`, plus 100 ms; then it returns an error that matches `os.ErrDeadlineExceeded`, the session ends and the connection is counted by `AbandonedConns` until its methods return. The connection's errors match through `errors.Is` what they matched before during the call and reach the connection's own error once the call returned. An operation called with no session in place returns `ErrNotConnected` without waiting for the turn. Since v0.26.0. Connect returns when its context ends or Close is called, also while a `Dialer` has not returned; that attempt then installs nothing, closes the connection it opened and keeps the client's connect slot until its `Dialer` returns, so the client never runs two Dialers at once.
- **Context:** cancel (with or without deadline) is honored on dial (Connect returns; a custom `Dialer` stops only if it honors `ctx`), TSDU I/O via go-cotp, and while a call waits for its turn behind another call on the client (it then returns the context's error and sends nothing). A call whose context ends after its request was sent, or whose transport fails, ends the session: the connection is closed, `ConnectionInfo()` reports zero values and later calls return `ErrNotConnected` until `Connect` succeeds again. A context that has already ended sends nothing and leaves the session as it is. `WithTimeout` bounds Connect, not later PDUs; `WithRequestTimeout` bounds each request after Connect. See [ERRORS.md](ERRORS.md#context-reconnect-and-concurrency).
- On setup failure of a new dial, that connection is closed; a prior healthy session is left intact until a successful swap.
- Close maps a successful local go-cotp close (`cotp.ErrClosed`) to a nil error. It is safe to call more than once and from multiple goroutines, and returns nil on a client that is not connected. It ends the call in flight on the client and does not wait for it: every call in flight when Close is called (a read, a write, an upload, `Connect`, also one waiting for its turn) returns an error that matches `ErrClosed` (reads: status `transport-error`). A call waiting for the peer returns at once and also matches `cotp.ErrClosed`; one in a pause of `WithRateLimit` returns at once too, and sends nothing more; so does one waiting for its turn, and a `Connect`, also while its `Dialer` does not return. A `Connect` that Close ended leaves no session. With a custom `Dialer`, Close waits at most the bound of `WithTimeout` (5 s when it is 0) for the connection's `Close`, and then returns an error that matches `context.DeadlineExceeded`. Calls made after Close return `ErrNotConnected` until `Connect` succeeds again.
- Invalid caller input (port, timeout, request timeout, max PDU, rack/slot) returns `*ValidationError`.
- Request methods are serialized internally for protocol safety.

### Read result model

Byte read operations return a structured result so callers can distinguish success, short-read, empty-read, and rejection. Full semantics, status meanings, and CLI exit-code guidance: **[ERRORS.md](ERRORS.md)**. The library does not define JSON or other serialization; that is left to CLI/API layers.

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
    ReadStatusInconclusive ReadStatus = "inconclusive"
)

type ReadResult struct {
    Status          ReadStatus
    RequestedLength int
    ReturnedLength  int
    Data            []byte
    Warnings        []string
    Message         string // human-readable; descriptive, not stable API
    Cause           error  // optional; for errors.Is/Unwrap; Status is more stable than Cause
    ItemStatus      string
    ReturnCode      byte
}

func (r *ReadResult) OK() bool      // true if Status == ReadStatusSuccess
func (r *ReadResult) Success() bool // same as OK(); prefer res.Err() for flow
func (r *ReadResult) Err() error    // non-nil when Status is not success; returns ErrNilReadResult when r is nil

func ClassifyReadOutcome(requested, returned int) ReadStatus

type ReadOutcomeError struct {
    Result *ReadResult
    // implements error; Unwrap() exposes Cause when set
}

var ErrNilReadResult     = errors.New("read result is nil")
var ErrNotConnected      = errors.New("not connected")
var ErrClosed            = errors.New("client closed") // the call was in flight when Close was called
var ErrRequestExceedsPDU = errors.New("request exceeds negotiated PDU size")
var ErrProtocolFailure   = errors.New("protocol failure") // advanced/diagnostic; handshake and request path wrap it
var ErrOutcomeUnknown    = errors.New("outcome unknown: the write request was sent, and no answer says what became of it") // matched, besides the error that says what happened, by every error of a write after it was sent that is no refusal by the PLC (ERRORS.md)

type ValidationError struct{ Message string }                         // use errors.As(err, &ValidationError{})
type PDURefMismatchError struct{ Expected, Got uint16 }               // use errors.As(err, &PDURefMismatchError{})
```

### Read/write API

```go
func (c *Client) ReadArea(ctx context.Context, addr model.Address) (*ReadResult, error)
func (c *Client) WriteArea(ctx context.Context, addr model.Address, data []byte) error

func (c *Client) ReadBit(ctx context.Context, addr model.BitAddress) (bool, error)
func (c *Client) WriteBit(ctx context.Context, addr model.BitAddress, value bool) error
func (c *Client) ReadDBBit(ctx context.Context, dbNumber, byteOffset, bitOffset int) (bool, error)
func (c *Client) WriteDBBit(ctx context.Context, dbNumber, byteOffset, bitOffset int, value bool) error

func (c *Client) ReadDB(ctx context.Context, dbNum, offset, size int) (*ReadResult, error)
func (c *Client) WriteDB(ctx context.Context, dbNum, offset int, data []byte) error
func (c *Client) ReadInputs(ctx context.Context, offset, size int) (*ReadResult, error)
func (c *Client) ReadOutputs(ctx context.Context, offset, size int) (*ReadResult, error)
func (c *Client) ReadMerkers(ctx context.Context, offset, size int) (*ReadResult, error)

func (c *Client) ReadMulti(ctx context.Context, addrs []model.Address) ([]*ReadResult, error)
func (c *Client) WriteMulti(ctx context.Context, items []WriteItem) ([]error, error)

type WriteItem struct {
    Addr model.Address
    Data []byte
}

func (c *Client) ReadItems(ctx context.Context, items []model.Item) ([]*ReadResult, error)
func (c *Client) WriteItems(ctx context.Context, items []ItemWrite) ([]WriteResult, error)

type ItemWrite struct {
    Item model.Item
    Data []byte // Item.Size() bytes, big-endian; a bit is one byte, 0 or 1
}

type WriteResult struct {
    Status     WriteStatus // written, refused, unknown or not-sent
    Confirmed  int         // bytes from the start of the item that the PLC confirmed
    ReturnCode byte
    Err        error       // nil only when written
}

// package model
type Item struct {
    Area     Area
    DBNumber int
    Start    int      // byte offset; element number for timers and counters
    Bit      int      // for TypeBit
    Type     ItemType // TypeBit, TypeByte, TypeChar, TypeWord, TypeInt, TypeDWord, TypeDInt, TypeReal, TypeCounter, TypeTimer
    Count    int      // elements
}
func (it Item) Size() int
```

Behavior notes:

- Byte read methods return `*ReadResult` and a validation `error`. Use `result.OK()` for success; `result.Err()` for a non-success read outcome; `result.Data` for the payload. Empty or short reads are never reported as success. See [ERRORS.md](ERRORS.md).
- ReadArea chunks requests based on negotiated PDU size. A chunk answered with fewer bytes than asked ends the read, so `Data` always holds the bytes of `Start`, `Start+1`, ... up to the first gap. Status is derived from requested vs returned length (success, short-read, empty-read) or from S7 item return codes (rejected). Non-success Read Var items with transport size `0x00` (common for Snap7 address faults) are surfaced as rejected with `ReturnCode` set, not as a protocol parse failure.
- WriteArea writes `len(data)` bytes; `addr.Size` is ignored. Large payloads are chunked, an even number of bytes per chunk, so that every chunk fits an even and an odd negotiated PDU size. Uses WriteVar with optional rate limiting. The first chunk that fails ends the call: those before it were written, those after it are not sent, and whether it was written itself is not known when the error matches `ErrOutcomeUnknown`. Invalid address returns `*ValidationError`.
- On the timer and counter areas (`model.AreaTimer`, `model.AreaCounter`) `Start` is the first element's number and `Size` the number of elements; each element is two bytes of `Data`. The request uses transport size TIMER (`0x1D`) or COUNTER (`0x1C`), as a CPU requires (it refuses BYTE there). `WriteArea` there takes two bytes per element; an odd length returns `*ValidationError`. CPUs refuse timer and counter writes with an item return code.
- `ReadMulti` packs as many addresses as fit the negotiated PDU, at most 20, into one Read Var request (12 bytes per item in the request; 4 bytes and the data, padded to even, per item in the answer). An address whose answer does not fit one PDU is read alone, chunked as `ReadArea` reads it; one of size zero is not sent. It returns one `*ReadResult` per address, in order, never nil, with `ReadArea`'s statuses. An invalid address returns `*ValidationError` and sends nothing; a transport failure or the end of `ctx` fails every result not read yet.
- `WriteMulti` writes the items in their order and packs as many as fit the negotiated PDU, at most 20, into one Write Var request; an item too large for one is written alone, chunked as `WriteArea` writes it; one with no data is not sent. It returns one error per item, in order: nil when written, the item return code (`*wire.S7Error`) when the PLC refused it. A non-nil second result is a failure of the call (transport, context, closed client, an answer that cannot be used: `ErrProtocolFailure`), which every item without an outcome of its own carries too, one that was not sent or has no data included, so that nil then means written; when it matches `ErrOutcomeUnknown`, the items of the request in flight that carry it may have been written ([ERRORS.md](ERRORS.md#outcome-models)). The order does not make the call atomic: the PLC may carry out a part of it only, and its program may run between two requests, or between two parts of a large item. Nothing here promises more for the items of one request.
- `ReadItems` and `WriteItems` take typed items: the request names the type, and one call takes bits next to every other type. `Count` makes an item an array. A structure whose layout is known is one `TypeByte` item over its bytes, whose members are decoded at their offsets with `model/codec`; so are LREAL, DTL, strings and every other type without a transport size of its own.
- Both pack items into as few requests as fit the negotiated PDU, at most 20 items each. `ReadItems` fills the room left in an earlier request, so items are not read in their order; `WriteItems` writes strictly in order. An item too large for one request is cut between elements: no REAL is torn, but the item is not read or written at one moment. `WriteItems` is no more atomic than `WriteMulti`.
- `WriteItems` says for each item whether it was written, refused, not sent, or whether that is unknown, and never repeats a write ([ERRORS.md](ERRORS.md#outcome-models)).
- `ReadBit` / `WriteBit` use native S7 BIT transport (not byte read-modify-write) and return a **strict** `error` (not `ReadResult`). `BitOffset` must be `0..7` (no wrap); invalid addresses return `*ValidationError`. `ReadDBBit` / `WriteDBBit` are DB helpers (`DB1.DBX10.3` → db=1, byte=10, bit=3).

### Session and polling

Since v0.28.0. A `Client` never connects by itself. A `Session` connects it when there is something to do.

```go
func NewSession(c *Client, r Reconnect) (*Session, error)
func (s *Session) Do(ctx context.Context, op func(*Client) error) error
func (s *Session) Poll(ctx context.Context, items []model.Item, interval time.Duration, report func(PollReport)) error
func (s *Session) Stats() SessionStats // Connections, FailedAttempts
func (s *Session) Close() error        // closes the client's connection too

type Reconnect struct {
    MinWait time.Duration // 1 s when 0
    MaxWait time.Duration // 30 s when 0
}
type PollReport struct {
    Time    time.Time
    Results []*ReadResult // one per item, as of ReadItems
    Changed []int         // indexes of the items that changed; every item in the first report
}
```

```go
s, err := client.NewSession(client.New("192.0.2.10", client.WithRackSlot(0, 2)), client.Reconnect{})
if err != nil {
    return err
}
defer s.Close()
err = s.Do(ctx, func(c *client.Client) error {
    _, err := c.WriteItems(ctx, items)
    return err
})
switch {
case errors.Is(err, client.ErrNotSent): // nothing was written
case errors.Is(err, client.ErrOutcomeUnknown): // read the values back
}
```

- `Do` runs `op` once and repeats nothing. Without a connection it connects first, and goes on trying until `ctx` ends; then `op` did not run and the error matches `ErrNotSent`.
- The waits double from `MinWait` to `MaxWait`, each shortened by a random part of at most half. They start again at `MinWait` after an operation that left its connection in place. An attempt that `ctx` cut off counts, so calls with short deadlines do not try more often.
- Operations run one at a time, and no connection is replaced while one runs. `op` must not call `Do`.
- A session has no goroutine. A connection that breaks between two calls is noticed by the next request, which then fails.
- The new connection need not reach the same PLC. Where that matters, compare `Identify` when `Stats().Connections` has changed.
- `Poll` runs on the goroutine of its caller and calls `report` only when an item changed: its data, or whether and how it could be read. While there is no connection every item is reported once as `transport-error`, and again when it can be read. It is polling, not a subscription: a value that changes and changes back between two polls is not seen.

### Profile

Since v0.28.0.

```go
func (c *Client) ReadProfile(ctx context.Context) (*Profile, error)

type Profile struct {
    Connection  model.ConnectionInfo
    Identity    *model.DeviceInfo
    State       *model.CPUState
    Protection  *model.ProtectionLevel
    BlockCounts map[model.BlockType]int
    Blocks      []model.BlockInfo // type, number, language and flags
    Diagnostics *model.DiagBuffer
    Errors      map[ProfilePart]error // nil when every part was read
}
```

One read-only call for what a controller tells about itself, over one connection: other calls of the client wait until it is read. A part that the PLC refuses is in `Errors`, and the others are read. A lost connection or the end of `ctx` is returned as the error, with what was read before.

### Range scan API

Scan an area to discover readable byte ranges. The client must be connected for non-empty ranges.

```go
type RangeProbeRequest struct {
    Area        model.Area
    DBNumber    int
    Start       int
    End         int
    Step        int // if 0, use ProbeSize
    ProbeSize   int
    Retries     int
    RetryDelay  time.Duration
    Repeat      int
    Interval    time.Duration
    Parallelism int
    Timeout     time.Duration // bounds each probe read; 0 = 5s; a probe that times out ends the session
}

type ReadProbeObservation struct {
    Offset  int
    Request model.Address
    Result  ReadResult
    Stable  *bool
    AllZero *bool
}

type ReadableSpan struct {
    Start   int
    End     int
    Status  ReadStatus
    Stable  *bool
    AllZero *bool
    Notes   []string
}

type RangeProbeSummary struct {
    ReadableSpans     []ReadableSpan
    EmptySpans        []ReadableSpan
    FailedSpans       []ReadableSpan
    InconclusiveSpans []ReadableSpan
}

type RangeProbeResult struct {
    Area     model.Area
    DBNumber int
    Spans    []ReadableSpan
    Probes   []ReadProbeObservation
    Summary  RangeProbeSummary
}

func (c *Client) ProbeReadableRanges(ctx context.Context, req RangeProbeRequest) (*RangeProbeResult, error)
```

Behavior: For each offset in [Start, End) by Step, performs a read of ProbeSize bytes (one probe per offset). Adjacent probes with the same status are merged into spans. Summary aggregates spans by readable/empty/failed/inconclusive. Optional Repeat and Interval set Stable/AllZero; Retries with mixed outcomes yield Inconclusive. Read-only.

The range must lie in the S7 byte address space: `0 <= Start <= End <= 2097152`. A range outside it returns `*ValidationError` before anything is sent. A probe that times out ends the session (see Construction and lifecycle); the remaining offsets are then reported as `transport-error` with `ErrNotConnected` and are not sent.

### Compare read API

Perform the same read across multiple rack/slot candidates; detect if the endpoint responds identically (rack/slot-insensitive).

```go
type RackSlot struct {
    Rack int
    Slot int
}

type CompareReadRequest struct {
    Address     string
    Port        int
    Candidates  []RackSlot
    Area        model.Area
    DBNumber    int
    Offset      int
    Size        int
    Timeout     time.Duration
    Parallelism int // concurrent connections; 0 or negative = 1 (sequential); results in candidate order
    Dialer      Dialer `json:"-"` // opens each candidate's TCP connection; nil = net.Dialer
}

type CompareReadCandidate struct {
    Rack   int
    Slot   int
    Result ReadResult
}

type CompareReadResult struct {
    Request             CompareReadRequest
    ByCandidate         []CompareReadCandidate
    RackSlotInsensitive bool
}

func CompareRead(ctx context.Context, req CompareReadRequest) (*CompareReadResult, error)
```

Behavior: For each candidate, creates a client, connects with that rack/slot (through `Dialer` when set), performs one read, closes. RackSlotInsensitive is true only when every candidate succeeded and all returned identical data. `Timeout` (default 5s) bounds each candidate's connect and, separately, its read, so a peer that goes silent after setup cannot block the call; `ctx` can bound it further.

### Discovery API

```go
type DiscoverResult struct {
    IP              string
    Port            int
    IsS7            bool
    Rack            int
    Slot            int
    PDUSize         int
    TSAP            string
    Error           string
    AbandonedReason string // e.g. "max_attempts", "context_canceled" when host was not found
}

func Discover(ctx context.Context, cidr string, opts ...DiscoverOption) ([]DiscoverResult, error)
func WithDiscoverTimeout(ms int) DiscoverOption
func WithDiscoverParallel(n int) DiscoverOption
func WithDiscoverRackSlotRange(rackMin, rackMax, slotMin, slotMax int) DiscoverOption
func WithDiscoverRateLimit(ms int) DiscoverOption
func WithDiscoverSafetyMode(mode SafetyMode) DiscoverOption
func WithDiscoverJitter(ms int) DiscoverOption
func WithDiscoverMaxAttemptsPerHost(n int) DiscoverOption
func WithDiscoverDialer(d Dialer) DiscoverOption // opens each probe's TCP connection; nil = net.Dialer
```

Default discovery settings:

- timeout: 2000 ms
- parallel workers: 10
- rack range: 0..3
- slot range: 0..5

CIDR expansion is capped (host-bit limit); oversized ranges return `*ValidationError`.

### Rack/Slot Probe API

A host-oriented probe that determines which rack/slot combinations are valid for a specific target IP. Intended for pre-connection topology discovery and troubleshooting.

**Strict mode** (`Strict: true`): only candidates that complete both S7 setup and a benign follow-up query are considered valid (`valid-query`). This avoids false positives from permissive gateways or simulators that accept setup but do not map to a real CPU. Without strict mode, any candidate that reaches setup success (`setup-only`, `valid-connect`, or `valid-query`) is valid.

```go
type SafetyMode string

const (
    SafetyConservative SafetyMode = "conservative"
    SafetyNormal       SafetyMode = "normal"
    SafetyAggressive   SafetyMode = "aggressive"
)

type ProbeStage string

const (
    ProbeStageTCP   ProbeStage = "tcp"
    ProbeStageCOTP  ProbeStage = "cotp"
    ProbeStageSetup ProbeStage = "setup"
    ProbeStageQuery ProbeStage = "query"
)

type ProbeStatus string

const (
    StatusUnreachable  ProbeStatus = "unreachable"
    StatusTCPOnly      ProbeStatus = "tcp-only"
    StatusCOTPOnly     ProbeStatus = "cotp-only"
    StatusSetupOnly    ProbeStatus = "setup-only"
    StatusValidConnect ProbeStatus = "valid-connect"
    StatusValidQuery   ProbeStatus = "valid-query"
    StatusRejected     ProbeStatus = "rejected"
    StatusTimeout      ProbeStatus = "timeout"
    StatusFlaky        ProbeStatus = "flaky"
)

type ConfirmationKind string

const (
    ConfirmNone     ConfirmationKind = "none"
    ConfirmSZL      ConfirmationKind = "szl"
    ConfirmCPUState ConfirmationKind = "cpu-state"
    ConfirmAny      ConfirmationKind = "any"
)

type Confidence string

const (
    ConfidenceNone Confidence = "none"
    ConfidenceLow  Confidence = "low"
    ConfidenceHigh Confidence = "high"
)

type RackSlotProbeRequest struct {
    Address     string
    Port        int           // default 102
    RackMin     int           // default 0
    RackMax     int           // default 7
    SlotMin     int           // default 0
    SlotMax     int           // default 31
    Timeout     time.Duration // per-attempt timeout; default from SafetyMode
    Parallelism int           // concurrent probes; default from SafetyMode
    DelayMS     int           // delay between attempts in ms; default 0
    StopOnFirst bool          // stop after first valid candidate

    LocalTSAP  *uint16
    RemoteTSAP *uint16

    SafetyMode         SafetyMode
    JitterMS           int
    MaxAttemptsPerHost int

    Strict               bool
    Confirm              ConfirmationKind // when Strict: szl | cpu-state | any (default when Strict: any)
    Retries              int              // reserved
    RetryDelay           time.Duration
    StopOnFirstConfirmed bool
    Dialer               Dialer `json:"-"` // opens each attempt's TCP connection, context bounded by Timeout; nil = net.Dialer
}

type RackSlotCandidate struct {
    Rack        int
    Slot        int
    LocalTSAP   uint16
    RemoteTSAP  uint16
    Stage       ProbeStage
    Status      ProbeStatus
    PDUSize     int
    ConfirmedBy ConfirmationKind
    Confidence  Confidence
    Error       string
}

type RackSlotProbeResult struct {
    Address          string
    Candidates       []RackSlotCandidate
    Valid            []RackSlotCandidate
    SetupAccepted    int
    ConfirmedByQuery int
    Flaky            int
    TCPOnly          int
    StoppedEarly     bool
    StoppedReason    string
}

func ProbeRackSlots(ctx context.Context, req RackSlotProbeRequest) (*RackSlotProbeResult, error)
func DefaultRackSlotProbeRequest(address string) RackSlotProbeRequest
```

Status values:

| Status | Meaning |
| --- | --- |
| `valid-query` | S7 setup and follow-up query both succeeded |
| `valid-connect` | S7 setup succeeded; follow-up failed or not attempted |
| `setup-only` | S7 setup succeeded; no follow-up (non-strict only) |
| `cotp-only` | COTP ok, S7 setup failed |
| `tcp-only` | TCP ok, COTP failed |
| `unreachable` | TCP connect failed |
| `rejected` | Target rejected (S7 error) |
| `timeout` | Any stage timed out |
| `flaky` | Retries produced mixed results |

Confirmation strategies (when `Strict` is true):

- `ConfirmSZL`: one SZL read (module ID).
- `ConfirmCPUState`: SZL CPU state.
- `ConfirmAny`: try SZL module ID, then CPU state, then protection; first success sets `ConfirmedBy`.

Behavior notes:

- **Valid list**: without `Strict`, `Valid` contains candidates with status `setup-only`, `valid-connect`, or `valid-query`. With `Strict`, `Valid` contains only `valid-query`.
- When `Strict` is true and `Confirm` is zero, `Confirm` is set to `ConfirmAny`.
- Remote TSAP is derived from rack/slot (PG / S7Basic convention via `wire.BuildTSAP`) unless `RemoteTSAP` is set.
- Probe is non-destructive: only connection, setup, and read-only follow-up traffic.

### Identification, diagnostics, and blocks

```go
func (c *Client) Identify(ctx context.Context) (*model.DeviceInfo, error)
func (c *Client) GetCPUState(ctx context.Context) (model.CPUState, error)
func (c *Client) GetProtectionLevel(ctx context.Context) (model.ProtectionLevel, error)
func (c *Client) ReadDiagBuffer(ctx context.Context) (*model.DiagBuffer, error) // 20-byte records of SZL 0x00A0
func (c *Client) ReadDiagBufferRaw(ctx context.Context) ([]byte, error)        // SZL 0x00A0 list data: record length, count, records

func (c *Client) BlockCounts(ctx context.Context) (map[model.BlockType]int, error)
func (c *Client) ListBlocks(ctx context.Context, bt model.BlockType) ([]model.BlockInfo, error)
func (c *Client) ListAllBlocks(ctx context.Context) ([]model.BlockInfo, error)
func (c *Client) GetBlockInfo(ctx context.Context, bt model.BlockType, num int) (*model.BlockInfo, error)
func (c *Client) UploadBlock(ctx context.Context, bt model.BlockType, num int) (*model.BlockData, error)
```

These are the requests Snap7, STEP 7 5.5, TIA Portal V13 and WinCC Advanced send, byte for byte, and each decodes the answers of a real CPU 315-2 PN/DP and IM151-8 PN/DP CPU recorded in [testdata/captures](testdata/captures/README.md) (`client/capture_test.go`).

- **SZL reads** (`Identify`, `GetCPUState`, `GetProtectionLevel`, `ReadDiagBuffer*`): user data, CPU functions, read SZL. An answer the CPU sends in several packets ("more data follows") is collected with follow-up requests, up to 256 packets. Each packet must be a user data response of the function group and subfunction that were asked for, and the answer must be the SZL list that was asked for (its ID; the index is not compared, because a recorded CPU answers a request for index 4 with index 0); otherwise the call returns an error that matches `ErrProtocolFailure`. A refusal is a `*wire.S7Error` ([ERRORS.md](ERRORS.md#s7error)). Records are read by their index or position in the SZL list, not by searching the text.
- **Identify**: SZL 0x0011 index 1 (order number) and index 7 (firmware, `Vx.y.z`); SZL 0x001C indexes 1 (`SystemName`), 2 (`ModuleName`), 3 (`PlantID`), 4 (`Copyright`), 5 (`SerialNumber`), 7 (`ModuleType`, and `CPUType` when it names a CPU) and 8 (`MemoryCardSerial`). `(info, err)` when one of the two lists fails, `(nil, err)` when both do.
- **GetCPUState**: SZL 0x0424, the mode in the low nibble of the first record's `bzu-id` byte: 1–4 STOP, 5–7 STARTUP, 8–9 RUN, 10 HOLD, other UNKNOWN.
- **GetProtectionLevel**: SZL 0x0232 index 4, `sch_rel`: Siemens level 1 → `ProtectionNone`, 2 → `ProtectionRead` (write protected), 3 → `ProtectionReadWrite`; another value is an error.
- **ReadDiagBuffer**: per 20-byte record the event ID, its class (high nibble), the priority class, info 1 and 2, and the BCD time stamp as hex text.
- **BlockCounts, ListBlocks, GetBlockInfo**: user data, block functions (count, list of one type, block info). `ListBlocks` collects every packet of a long list; a list of more than 65,536 entries, the number of 16-bit block numbers, is refused (`ErrProtocolFailure`). `GetBlockInfo` refuses a header whose load memory length or security field is above 2,147,483,647, so both hold the wire value on 32-bit platforms too.
- **GetBlockInfo**: on transport/protocol failure returns `(nil, err)`; on parse failure after transport success returns partial `BlockInfo` (Type, Number) plus `err`. A block number outside 0..99999 or an unknown block type returns `*ValidationError`.
- **UploadBlock**: start upload with the file name `_0<type><5 digits>A`, upload by the 4-byte upload ID the CPU assigns, end upload. The result is the whole block as the CPU sends it (header, body, footer). Each segment is requested once; an upload of more than 4,096 segments or 8 MiB is refused. Performs a best-effort end-upload cleanup before returning (500ms timeout); cleanup errors are not returned, and nothing is sent when the upload ended the session. Invalid block number returns `*ValidationError`.

### Client options

```go
type Option func(*options)

type Logger interface {
    Debug(msg string, args ...interface{})
    Info(msg string, args ...interface{})
    Error(msg string, args ...interface{})
}

type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

func WithPort(port int) Option
func WithRackSlot(rack, slot int) Option
func WithTSAP(local, remote uint16) Option
func WithAutoRackSlot(brute bool) Option
func WithTimeout(t time.Duration) Option
func WithRequestTimeout(d time.Duration) Option
func WithRateLimit(d time.Duration) Option
func WithLogger(l Logger) Option
func WithDialer(d Dialer) Option
func WithMaxPDU(size int) Option
func WithAllowedJobs(codes ...byte) Option       // job function codes this client may send after Setup; none listed = none
func WithAllowedUserdata(groups ...byte) Option  // user data function groups this client may send; none listed = none
func NewSlogLogger(h slog.Handler) Logger

var ErrNotAllowed error              // matched by a request the tables refuse; nothing sent, session unchanged
type NotAllowedError struct {        // the refused request
    Userdata bool
    Function byte                    // job function code
    Group    byte                    // user data function group
}
```

Defaults:

- port: 102
- rack/slot: 0/1
- timeout: 5s (bounds Connect: dial, COTP handshake, S7 setup)
- request timeout: 0 (none). `WithRequestTimeout(d)` bounds each request after Connect, sending one request PDU and waiting for its answer, each request of a call of several (chunks, follow-up packets, upload segments) separately; the earlier of `d` and the call's context deadline wins. A request that runs out of time returns `context.DeadlineExceeded` (reads: status `timeout`) and, once sent, ends the session. Connect refuses a negative `d` with `*ValidationError`
- max PDU request: 480
- max AMQ calling/called: 1
- logger: nil (silent)
- allowed jobs and user data: no restriction. `WithAllowedJobs(wire.FuncReadVar)` makes a client that cannot write; `WithAllowedUserdata(wire.UserdataGroupCPU)` allows SZL reads only. The tables are checked at the one point every request of a connected client passes, before anything is sent; `UploadBlock` needs all three upload codes. Setup Communication of `Connect` and the scan helpers (`Discover`, `ProbeRackSlots`, `CompareRead`) are outside them
- dialer: nil (`net.Dialer` with the timeout); a custom `Dialer` gets network `"tcp"`, `host:port` and a context carrying the timeout, and returns a non-nil connection exactly when the error is nil. The scan helpers have their own dialer: `WithDiscoverDialer`, `RackSlotProbeRequest.Dialer` and `CompareReadRequest.Dialer` (nil = `net.Dialer`)

`Logger` is printf-style and optional; its methods run synchronously on the goroutine
of the call that logs (`Connect`, the cleanup of `UploadBlock`), after that call has
given the client's turn back: they may call any method of the client. A `Logger` that
does not return normally is not recovered by the client: the unwinding reaches the
caller. A `Dialer` runs on a goroutine of the client, without the turn: it may call any
method of its client. An operation runs on the session in place (or returns
`ErrNotConnected` when there is none), `Close` ends the `Connect` that runs it (which
returns `ErrClosed`), and `Connect` returns `ErrInDialer` with the Dialer's context or
`ErrConnectInProgress` after the bound of `WithTimeout`. A `Dialer`, or its connection
during the setup, that panics or calls `runtime.Goexit` fails its `Connect` with an
error; the session in place is kept. `NewSlogLogger` adapts `log/slog` without changing the interface.
`NewSlogLogger(nil)` is a no-op. See [OBSERVABILITY.md](OBSERVABILITY.md).

`WithTSAP` selects explicit local/remote TSAPs (skips rack/slot packing). `WithAutoRackSlot` tries common rack/slot pairs (or a brute range when `brute` is true); when every pair fails, the error wraps the last attempt's error.

## model

```go
import "github.com/otfabric/go-s7comm/model"
```

### Addressing and enums

```go
type Area uint8

const (
    AreaInputs  Area = 0x81
    AreaOutputs Area = 0x82
    AreaMerkers Area = 0x83
    AreaDB      Area = 0x84
    AreaCounter Area = 0x1C
    AreaTimer   Area = 0x1D
)

func (a Area) String() string

type Address struct {
    Area     Area
    DBNumber int // only for DB
    Start    int // byte offset
    Size     int // byte count
}

// BitAddress identifies a single bit (e.g. DB1.DBX10.3 → DBNumber=1, ByteOffset=10, BitOffset=3).
type BitAddress struct {
    Area       Area
    DBNumber   int
    ByteOffset int
    BitOffset  int // 0..7; client rejects out-of-range (no wrap)
}
```

Additional classic area codes used by the wire layer (`wire.AreaDI`, `wire.AreaPeripheral`, S7-200 IEC areas, etc.) are validated via `wire.ValidateArea`; the high-level `model.Area` set above is what client helpers typically use.

### Blocks and device metadata

```go
type BlockType uint8
func (b BlockType) String() string

type BlockLang uint8
func (l BlockLang) String() string

type BlockInfo struct { ... }
type BlockData struct { ... }

type DeviceInfo struct {
    OrderNumber, SerialNumber, ModuleName, PlantID, Copyright string
    ModuleType, FWVersion, HWVersion, CPUType, CPUFamily      string
    SystemName, MemoryCardSerial                              string
}

type ConnectionInfo struct {
    Host          string
    Port          int
    LocalTSAP     uint16
    RemoteTSAP    uint16
    Rack          int
    Slot          int
    PDUSize       int // negotiated max S7 PDU payload (bytes), excluding TPKT/COTP
    MaxAmqCalling int
    MaxAmqCalled  int
}

type CPUState uint8
func (s CPUState) String() string // RUN, STOP, STARTUP, HOLD, UNKNOWN

type ProtectionLevel uint8
func (p ProtectionLevel) String() string

type DiagEntry struct { ... }
type DiagBuffer struct { ... }

type Fingerprint struct { ... }
type TSAPProfile struct { ... }
```

### Value encoders/decoders

```go
func DecodeBool(data []byte, bit int) bool
func DecodeByte(data []byte) byte
func DecodeWord(data []byte) uint16
func DecodeInt(data []byte) int16
func DecodeDWord(data []byte) uint32
func DecodeDInt(data []byte) int32
func DecodeReal(data []byte) float32
func DecodeString(data []byte) string

func EncodeBool(val bool) []byte
func EncodeByte(val byte) []byte
func EncodeWord(val uint16) []byte
func EncodeInt(val int16) []byte
func EncodeDWord(val uint32) []byte
func EncodeDInt(val int32) []byte
func EncodeReal(val float32) []byte
func EncodeString(val string, maxLen int) []byte
```

Notes:

- Implemented via `model/codec` and re-exported from `model`.
- Numeric values are big-endian.
- DecodeBool returns false for invalid/negative indexes.
- EncodeString uses S7 string layout and clamps total length to [2, 256].
- These functions return no error: data that is too short decodes to the zero value, and a string that is too long is cut. New code should use the functions of `model/codec` below.

#### All data types, with errors (`model/codec`)

Each `Parse` function takes exactly the bytes of one value. Any other number of bytes gives an error that matches `codec.ErrLength`; bytes that are no value of the type give one that matches `codec.ErrOutOfRange`. An `Encode` function that returns an error refuses with `codec.ErrOutOfRange` what the type cannot hold exactly: it does not round or cut.

| S7 type | Bytes | Go type | Functions | Range |
|---|---|---|---|---|
| BOOL | 1 bit | `bool` | `ParseBool(data, bit)`, `EncodeBool` | bit 0 to 7 of one byte |
| BYTE, WORD, DWORD, LWORD | 1, 2, 4, 8 | `uint8` to `uint64` | `ParseByte`, `ParseWord`, `ParseDWord`, `ParseLWord`; `Encode…` | all |
| USINT, UINT, UDINT, ULINT | 1, 2, 4, 8 | `uint8` to `uint64` | `ParseUSInt`, `ParseUInt`, `ParseUDInt`, `ParseULInt`; `Encode…` | all |
| SINT, INT, DINT, LINT | 1, 2, 4, 8 | `int8` to `int64` | `ParseSInt`, `ParseInt`, `ParseDInt`, `ParseLInt`; `Encode…` | all |
| REAL, LREAL | 4, 8 | `float32`, `float64` | `ParseReal`, `ParseLReal`; `Encode…` | all, with NaN and infinities |
| CHAR | 1 | `byte` | `ParseChar`, `EncodeChar` | one byte in the project's code page |
| WCHAR | 2 | `rune` | `ParseWChar`, `EncodeWChar` | U+0000 to U+D7FF |
| STRING[n] | n+2 | `string` | `ParseString(data, n)`, `EncodeStringN(val, n)` | n up to 254; the bytes as they are, in the project's code page |
| WSTRING[n] | 2n+4 | `string` (UTF-8) | `ParseWString(data, n)`, `EncodeWString(val, n)` | n up to 16382; characters as WCHAR |
| S5TIME | 2 | `time.Duration` | `ParseS5Time`, `EncodeS5Time` | 0 to 2h46m30s; steps of 10 ms up to 9.99 s, 100 ms up to 99.9 s, 1 s up to 999 s, then 10 s |
| TIME | 4 | `time.Duration` | `ParseTime`, `EncodeTime` | signed milliseconds |
| LTIME | 8 | `time.Duration` | `ParseLTime`, `EncodeLTime` | signed nanoseconds |
| DATE | 2 | `time.Time` | `ParseDate`, `EncodeDate` | 1990-01-01 to 2169-06-06 |
| TIME_OF_DAY | 4 | `time.Duration` | `ParseTimeOfDay`, `EncodeTimeOfDay` | milliseconds since midnight, less than 24 h |
| LTIME_OF_DAY | 8 | `time.Duration` | `ParseLTimeOfDay`, `EncodeLTimeOfDay` | nanoseconds since midnight, less than 24 h |
| DATE_AND_TIME | 8 | `time.Time` | `ParseDateAndTime`, `EncodeDateAndTime` | 1990 to 2089, milliseconds |
| DTL | 12 | `time.Time` | `ParseDTL`, `EncodeDTL` | 1970-01-01 to 2262-04-11-23:47:16.854775807 |
| DATE_AND_LTIME (LDT) | 8 | `time.Time` | `ParseLDT`, `EncodeLDT` | as DTL |

- **Strings**: n is the length the PLC program declares. A `Parse` function refuses a string whose first length is not n, so a wrong offset or declaration does not pass as text.
- **Dates**: a PLC stores a wall clock without a time zone. `Parse` returns it in UTC; `Encode` writes the date and clock that the `time.Time` shows in its own location. Use `t.In(loc)` before, and `time.Date` with the fields after, for a PLC on local time.
- **Weekday**: `Encode` writes the weekday of DATE_AND_TIME and DTL. `Parse` does not check it: it follows from the date, and a program may leave it unset.

```go
v, err := codec.ParseReal(db[4:8])             // errors.Is(err, codec.ErrLength) unless 4 bytes
name, err := codec.ParseString(db[8:20], 10)   // STRING[10]
raw, err := codec.EncodeTime(1500 * time.Millisecond)
```

## wire

```go
import "github.com/otfabric/go-s7comm/wire"
```

### Transport stack (go-cotp)

Live connections use **github.com/otfabric/go-cotp** TP0 service (go.mod requires `v1.4.1`). The client dials TCP, calls `cotp.Connect` with opaque TSAP selectors, then exchanges complete S7 PDUs as TSDUs. TPKT framing and COTP CR/CC/DT segmentation are owned by go-cotp (which depends on go-tpkt). This module does not expose a local transport package and does not import go-tpkt in production or test code.

### TSAP helpers

```go
func EncodeRackSlotTSAP(rack, slot byte) byte
func ValidateRackSlot(rack, slot int) error
func BuildTSAP(connType, rack, slot int) (uint16, error)
```

- `BuildTSAP`: S7 TSAP from connection type (1=PG, 2=OP, 3=S7Basic; 0..255), rack (0..7), slot (0..31). Returns `error` when one is out of range.
- Selectors passed to go-cotp are the two-byte big-endian encoding of these TSAP values.

### S7 headers

```go
func EncodeS7Header(rosctr ROSCTR, pduRef uint16, paramLen, dataLen int) ([]byte, error) // lengths 0..65535
func ParseS7Header(data []byte) (*S7Header, []byte, error)
```

`ROSCTR` is a wire package type (e.g. `ROSCTRJob`, `ROSCTRAckData`).

### PDUs

```go
func EncodeSetupCommRequest(pduRef uint16, maxAmqCalling, maxAmqCalled, pduSize int) ([]byte, error)
func ParseSetupCommResponse(data []byte) (*SetupCommResponse, error)

const (
    MaxS7AnyDBNumber   = 65535
    MaxS7AnyByteOffset = 0x1FFFFF // the start address is a 24-bit bit offset
    MaxS7AnyCount      = 65535
    MaxReadVarItems    = 255
    MaxWriteVarBytes   = 8191     // the data length is 16-bit, in bits
)
func ValidateS7AnyAddress(addr S7AnyAddress) error
func ValidateS7AnyBitAddress(addr S7AnyBitAddress) error

func EncodeS7Any(addr S7AnyAddress) ([]byte, error)
func EncodeReadVarRequest(pduRef uint16, addrs []S7AnyAddress) ([]byte, error)
func ParseReadVarResponse(param, data []byte) ([]ReadVarItem, error)
func EncodeWriteVarRequest(pduRef uint16, addr S7AnyAddress, value []byte) ([]byte, error)
func EncodeWriteVarItemsRequest(pduRef uint16, items []WriteVarItem) ([]byte, error)
func EncodeS7AnyItem(it S7AnyItem) ([]byte, error)
func EncodeReadVarTypedRequest(pduRef uint16, items []S7AnyItem) ([]byte, error)
func EncodeWriteVarTypedRequest(pduRef uint16, items []WriteVarTypedItem) ([]byte, error)
func TransportElementSize(transportSize byte) int                // data bytes of one element, 0 when unknown
func WriteVarItemSize(valueLen int) int                          // at most what one item adds to a Write Var request
func IsElementArea(area byte) bool                               // timers and counters: addressed by element
const ElementAreaBytes = 2
func ParseWriteVarResponse(param, data []byte) error             // nil only when every item succeeded
func ParseWriteVarResponseCodes(param, data []byte) ([]byte, error) // one return code per item

type S7AnyBitAddress struct {
    Area       byte
    DBNumber   int
    ByteOffset int
    BitOffset  int // 0..7
}
func EncodeS7AnyBit(addr S7AnyBitAddress) ([]byte, error)
func EncodeReadVarBitRequest(pduRef uint16, addr S7AnyBitAddress) ([]byte, error)
func EncodeWriteVarBitRequest(pduRef uint16, addr S7AnyBitAddress, value bool) ([]byte, error)
func DecodeAsBit(item ReadVarItem) (bool, error)

func NormalizeResponseDataLength(transportSize ResponseTransportSize, rawLength uint16) (int, error) // bits for 0x04/0x05, bytes for 0x06/0x07/0x09, BIT 0x03 one byte; others refused

// User data: request parameter 00 01 12 04 11 <type|group> <subfunction> 00;
// answers and follow-ups 00 01 12 08 12 ... (see UserdataParam).
func EncodeUserdataRequest(pduRef uint16, group, subfunc byte, data []byte) ([]byte, error)
func EncodeUserdataFollowUp(pduRef uint16, group, subfunc, seq byte) []byte
func ParseUserdataParam(param []byte) (*UserdataParam, error) // Group, Subfunction, Sequence, More, ErrorCode
func ParseUserdataData(data []byte) ([]byte, error)          // payload after return code, transport size, length

func EncodeSZLRequest(pduRef, szlID, szlIndex uint16) []byte
func ParseSZLResponse(data []byte) (*SZLResponse, error) // first packet; append follow-up payloads to Data

func EncodeBlockCountRequest(pduRef uint16) []byte
func ParseBlockCountResponse(payload []byte) ([]BlockCount, error)
func EncodeBlockListRequest(pduRef uint16, blockType byte) []byte
func ParseBlockListResponse(payload []byte) ([]BlockListEntry, error) // number, flags, language per entry
func EncodeBlockInfoRequest(pduRef uint16, blockType byte, blockNum int) ([]byte, error)
func ParseBlockInfoResponse(payload []byte) (BlockInfoData, error)
func EncodeStartUploadRequest(pduRef uint16, blockType byte, blockNum int) ([]byte, error) // file name _0<type><5 digits>A
func ParseStartUploadResponse(param []byte) (StartUpload, error)                      // UploadID, Length
const MaxUploadBlockNumber = 99999 // five-digit block address
func EncodeUploadRequest(pduRef uint16, uploadID uint32) []byte
func EncodeEndUploadRequest(pduRef uint16, uploadID uint32) []byte
func ParseUploadResponse(param, data []byte) (*UploadChunk, error) // status 0x01: more data; length in bytes
```

`EncodeS7Any` / byte read-write helpers use byte transport size and byte offsets (start address = `Start*8` bits), except on the timer and counter areas: there the transport size is TIMER or COUNTER, `Start` the element number (not multiplied) and `Size` the element count, and a Write Var item's data is an OCTET STRING (`0x09`, length in bytes). `EncodeWriteVarItemsRequest` (`WriteVarItem{Addr, Value}`) encodes several items in one request, every value but the last padded to even. `S7AnyItem` names its transport size and its count of elements; `EncodeWriteVarTypedRequest` sends the data of BIT as BIT (`0x03`), of BYTE, WORD and DWORD as `0x04` and of INT and DINT as INTEGER (`0x05`), both with the length in bits, of REAL as REAL (`0x07`) and of CHAR, TIMER and COUNTER as OCTET STRING (`0x09`), both with the length in bytes. Bit helpers (`EncodeS7AnyBit`, `EncodeReadVarBitRequest`, `EncodeWriteVarBitRequest`, `DecodeAsBit`) use request S7ANY transport `TransportSizeBit` (`0x01`) with start = `ByteOffset*8+BitOffset` (not multiplied again). Read/Write Var data sections use `DataTransportSizeBit` (`0x03`). Only `SyntaxIDS7Any` is supported for encoding (`ValidateRequestSyntax`).

Request encoders return `ErrOutOfRange` for a value that does not fit its wire field (a DB number above 65535, a start past `MaxS7AnyByteOffset`, more than 255 items, a write over 8191 bytes, a length above 65535) instead of truncating it to another address.

### Inspection and errors

```go
type FrameSummary struct {
    TPDULength  int
    COTPType    byte
    ROSCTR      byte
    Function    byte
    ParamLength int
    DataLength  int
    ErrorClass  byte
    ErrorCode   byte
}

func InspectTPDU(tpdu []byte) (*FrameSummary, error)

type S7Error struct {
    Class   byte
    Code    byte
    Message string
}

type UnsupportedSyntaxError struct{ RawSyntaxID byte }

func NewS7Error(class, code byte) *S7Error
func NewS7ErrorWithParam(class, code byte, param []byte) *S7Error
func ReturnCodeError(code byte) error
func ParamErrorFromParam(param []byte) (code uint16, ok bool)
func ParamErrorCodeString(code uint16) string

var (
    ErrShortS7Header        error // data too short for S7 header
    ErrInvalidS7ProtocolID  error
    ErrShortS7AckHeader     error
    ErrS7PayloadLength      error
    ErrTruncatedItemHeader  error
    ErrTruncatedItemPayload error
    ErrUnknownBlockType     error // EncodeStartUploadRequest: unknown block type
    ErrOutOfRange           error // request encoders: value does not fit its wire field
)
```

`InspectTPDU` decodes a COTP TPDU payload (no TPKT header) and, when the TPDU carries DT user data starting with an S7 header, fills S7 summary fields. For full TPKT captures, peel the TPKT header with go-tpkt first.

When and how these surface through the client: **[ERRORS.md](ERRORS.md)**. COTP codec/service errors come from go-cotp.

### Diagnostic helpers

```go
func FunctionCodeString(code byte) string
func AreaString(area byte) string
func SyntaxIDString(syntax byte) string
func ErrClassString(class byte) string
func ItemReturnCodeString(code byte) string
func HeaderErrorString(class, code byte) string
func SZLIDString(id uint16) string
func ValidateArea(area byte) error
func ValidateRequestSyntax(syntax byte) error // → UnsupportedSyntaxError when not S7ANY
func (r ResponseTransportSize) String() string
```

## server

In-memory S7 server for tests. One goroutine per connection; one lock over all areas, so each job reads or changes memory as one step.

```go
func New(cfg Config) (*Server, error)
func (s *Server) RegisterDB(number int, data []byte, opts AreaOptions) error  // 1..65535; copies data
func (s *Server) RegisterArea(area Area, data []byte, opts AreaOptions) error // AreaInputs, AreaOutputs, AreaMerkers, AreaTimers, AreaCounters
func (s *Server) Read(area Area, db, start, size int) ([]byte, error)         // host side, a copy
func (s *Server) Write(area Area, db, start int, data []byte) error           // host side; ReadOnly does not apply
func (s *Server) WriteSpans(spans ...Span) error                              // host side, as Write: all spans are checked, then all written, as one step; nothing on an error (since v0.31.0)
func (s *Server) Replace(c Content) error                                     // other areas and blocks in place of all, at one moment, also while it serves; nothing on an error (since v0.31.0, as the next three)
func (s *Server) Disconnect()                                                 // ends every connection; nothing that one asked for is applied after it returned; new ones are served
func (s *Server) SetReachable(ok bool)                                        // false: Disconnect, and each new connection is closed at once, before COTP; the listeners go on
func (s *Server) SetFaults(decide func(FaultRequest) Fault)                   // asked about each request before it is served, no lock held; nil = none
func (s *Server) SetIdentity(info model.DeviceInfo) error                     // SZL 0x0011 and 0x001C from the fields Identify reads (since v0.28.0, as the next three)
func (s *Server) SetCPUState(state model.CPUState, at time.Time) error        // SZL 0x0424; the server goes on serving
func (s *Server) SetSZL(id, index uint16, l SZLList) error                    // any system status list, e.g. the diagnostic buffer 0x00A0
func (s *Server) SetBlocks(blocks []Block) error                              // block counts, lists and info; replaces all
func (s *Server) Serve(ctx context.Context, ln net.Listener) error            // ErrServerClosed after Close, ctx.Err() when ctx ends
func (s *Server) HandshakeRefusals() uint64                                   // connections closed on accept at the bound of the handshakes, since New
func (s *Server) AcceptPauses() uint64                                        // times Serve stopped accepting with the queue of refusals full (since v0.26.0)
func (s *Server) ObservationsAfterClose() uint64                              // facts, events and Logger records not delivered because Close had returned (since v0.26.0)
func (s *Server) ListenAndServe(ctx context.Context, address string) error
func (s *Server) Close() error                                                // closes listeners and connections concurrently, waits at most CloseTimeout until no connection goroutine runs library code and those Closes returned; abandons those in application code; safe from callbacks and multiple goroutines
func (s *Server) AbandonedCallbacks() int                                    // after Close: goroutines still in application code (hooks, observers, Logger, the error Admit returned, the refusals' reporters), Closes not returned, goroutines reading a connection whose Close has not returned
func (s *Server) DroppedLogRecords() uint64                                  // lines about listeners the Logger did not get (queue of 16 full, or Close first), since New

type Config struct {
    MaxPDUSize       int           // 240..4096, default 480: the largest PDU Setup Communication grants
    MaxConnections   int           // default 32 admitted clients; one more is refused after Admit (COTP reason 1); connections in their handshake: as many (at least 4), MaxHandshakesPerSource per source (IPv4 address or IPv6 /64), more closed on accept
    MaxHandshakesPerSource int     // connections in their handshake per source, lingering ones included; 0 = an eighth of the places, at least 1 (4 by default); above the places = the places
    HandshakeTimeout time.Duration // COTP connect, Admit included, default 5s; at the deadline the connection is closed and its place given back, even while Admit runs
    IdleTimeout      time.Duration // close a connection with no request, or that takes no answer, for this long; 0 = none
    CloseTimeout     time.Duration // bound of Close, default 5s: listeners and connections closed concurrently; what still runs then is counted in AbandonedCallbacks
    Logger           *slog.Logger  // nil = silent; the line about a listener by the server's reporter goroutine (queue of 16, then dropped and counted: DroppedLogRecords)
    Admit            func(ctx context.Context, p Peer) error                   // nil = any TSAP; asked once per connection after the COTP CR, before the CC; non-nil refuses with a COTP DR (reason 3 for ErrAddressUnknown, else 0); ctx: HandshakeTimeout, ended by Close; panic or allow after ctx = refused, no DR
    CheckRead        func(it Item) byte                                        // nil = none; asked per read item / DBREAD range on a registered area, no lock held; may call Read/Write/Close; the allowed items' bytes are read after all are asked, as one step; not RetCodeSuccess = that code instead of the data; panic or allow after Close = 0x01
    CheckReadContext func(ctx context.Context, it Item) byte                  // CheckRead with a context that Close ends; set one of the two
    OnWrite          func(ctx context.Context, it Item, data []byte) byte     // nil = none; asked per write item the server would apply, no lock held; RetCodeSuccess applies data (which it may change), another code is the item's answer; ctx ends at Close; may call Read/Write/Close (Close does not wait for it); panic or allow after ctx = 0x01, nothing applied
    OnConnection     func(ConnectionEvent)                                     // nil = none; refused, opened, closed with the reason; synchronous, recovered
    OnRequest        func(RequestEvent)                                        // nil = none; per PDU refused or negotiated and per item refused or decided; synchronous, recovered
}
type Span struct { // for WriteSpans
    Area  Area
    DB    int    // AreaDB only
    Start int
    Data  []byte
    Mask  []byte // the bits of Data that are written, as long as Data; nil = all
}
type Content struct { // for Replace
    Areas      []AreaData // all of them: an area that is not here is gone
    Blocks     []Block    // as for SetBlocks; nil = the block functions are not served
    Disconnect bool       // end every connection at the same moment
}
type AreaData struct {
    Area    Area
    DB      int    // AreaDB only
    Data    []byte // copied
    Keep    []byte // the bits that keep the value that they have now, as long as Data; nil = none
    Options AreaOptions
}
type Fault struct {
    Kind  FaultKind     // FaultRefuse, FaultDelay, FaultSilence, FaultLoseAnswer, FaultDisconnect, FaultCutAnswer; 0 = none
    Code  byte          // of FaultRefuse: the item return code
    Items []int         // the items that FaultRefuse refuses; none = all
    Delay time.Duration // of FaultDelay; later requests of the connection wait too
}
type FaultRequest struct {
    Conn      uint64
    Client    net.Addr
    Seq       uint64      // PDUs received on the connection, from 1
    Operation Operation   // OperationRead, OperationWrite, OperationOther
    Items     []FaultItem // of a Read Var or Write Var job: Index and Item
    State     *any        // room for the function to remember something about the connection
}
type Peer struct {
    Conn                    uint64   // 1, 2, … per Server; 0 for a connection refused at the limit
    Remote                  net.Addr // network address, not authenticated
    CallingTSAP, CalledTSAP []byte   // as the client claims them (copies)
    ConnectionType          int      // first octet of a two-octet called TSAP (1 PG, 2 OP, 3 S7 basic), else -1
    Rack, Slot              int      // second octet of a two-octet called TSAP, else -1
}
type ConnectionEvent struct {
    State ConnState // ConnRefused, ConnOpened, ConnClosed
    Peer  Peer
    Err   error     // ErrConnectionLimit, ErrNotAdmitted, ErrDecisionFailed, ErrMalformedPDU, ErrCallbackExited, ErrServerClosed, or the transport's
    Count int       // 1; for connections closed on accept at the bound of the handshakes, those since the previous such event
}
type RequestEvent struct {
    Outcome                    Outcome  // OutcomeSetup, OutcomeNotServed, OutcomeMalformed, OutcomeTooLarge, OutcomeItemRefused, OutcomeItemAllowed, OutcomeItemDenied, OutcomeItemFailed, OutcomeItemLate, OutcomeNoData, OutcomeItemFault
    Conn                       uint64   // Peer.Conn
    Remote                     net.Addr
    Seq                        uint64   // PDUs received on the connection, from 1
    PDURef                     uint16   // the client's reference
    Userdata                   bool
    Function, Group, Subfunction byte
    Index                      int      // item index, -1 for a PDU outcome
    Item                       Item
    Code                       byte     // item return code
    PDUSize                    int      // OutcomeSetup
}
type Item struct {
    Client net.Addr // the connection's remote address: not authenticated
    Conn   uint64   // Peer.Conn
    Seq    uint64   // RequestEvent.Seq of the job
    Area   Area
    DB     int      // AreaDB only
    Start  int      // first byte; 2n for timer or counter element n
    Size   int      // bytes addressed (1 for a bit item)
    Bit    int      // 0..7 for a bit item, -1 otherwise
}
type AreaOptions struct{ ReadOnly bool }
type SZLList struct {
    ID, Index  uint16 // as the answer names them
    RecordSize int
    Records    []byte // at most 65,535 bytes
    Count      int    // only for a list of its header alone (0x0Fxx)
}
type Block struct {
    Type   byte   // wire.BlockType*
    Number int
    Info   []byte // wire.EncodeBlockInfoRecord, or 78 bytes a CPU answered
}
type Area byte // AreaInputs, AreaOutputs, AreaMerkers, AreaDB, AreaTimers, AreaCounters (2 bytes per element; element n at byte 2n)
// Constants: MinPDUSize, MaxPDUSize, DefaultPDUSize, DefaultMaxConns, DefaultHandshake, DefaultCloseTimeout, MaxAreaSize
// Errors: ErrServerClosed, ErrUnknownArea, ErrAreaExists, ErrOutOfRange; facts and Admit: ErrAddressUnknown, ErrNotAdmitted, ErrConnectionLimit, ErrMalformedPDU, ErrCallbackExited, ErrDecisionFailed, ErrDisconnected (see ERRORS.md)
```

Protocol behaviour follows the codes Siemens defines, as Wireshark's s7comm dissector (`packet-s7comm.c`) lists them, and not the quirks of one implementation. For every Setup Communication, Read Var and Write Var job recorded from real S7-300, S7-400 and S7-1200 CPUs in [testdata/captures](testdata/captures/README.md) it gives the CPU's answer byte for byte (`server/capture_test.go`):

| Request | Answer |
|---|---|
| Setup Communication | PDU size = the smaller of the request and `MaxPDUSize`; AmQ calling and called = the smaller of the request and 2, at least 1, as the recorded CPUs grant (WinCC asking 1/3 gets 1/2). Jobs are answered in the order they arrive |
| Read Var | One result per item. Data transport sizes: BIT `0x03` (length 1 bit), BYTE/WORD/DWORD `0x04` (bits), INTEGER `0x05` (bits) for INT and DINT (for DINT as Snap7's server, no recorded CPU: [INTEROPERABILITY.md](INTEROPERABILITY.md#the-form-of-a-read-answer)), REAL `0x07` (bytes), OCTET STRING `0x09` for CHAR, TIMER and COUNTER (bytes). An answer that would exceed the negotiated PDU: header error `0x8500` ("wrong frames"), no items |
| Timers, counters | S7ANY with transport size TIMER `0x1D` on area T or COUNTER `0x1C` on area C, addressed by element number, 2 bytes per element. A write is refused with `0x03`, as a recorded CPU 315-2 PN/DP refuses it; the host-side `Write` sets them |
| DBREAD items (syntax `0xB0`, S7-400) | Read only. One OCTET STRING item holding, per range, `0xFF` and the bytes read, without padding, as a recorded S7-400 answers WinCC. A range of a DB not held refuses the whole item with `0x0A`, past the end or of no bytes with `0x05` (the recordings hold no refused range). In a Write Var job: `0x05` |
| Write Var | One return code per item. The job is one step: when `Close` or `Disconnect` comes meanwhile, all items that can be written are applied, or none. With `OnWrite` set, each item that passes the checks above is offered to it in order and applied only when it answers `0xFF` before `Close`; a panic or an allow after `Close` is answered `0x01` and nothing is applied |
| Item return codes | `0x0A` object does not exist (area or DB not held); `0x05` invalid address (item neither S7ANY nor DBREAD, zero count, more than one bit, a byte item not starting on a byte, a span past the end, a TIMER or COUNTER transport size outside its area or another transport size on timers or counters); `0x06` data type not supported (transport size not taken, e.g. DATE_AND_TIME); `0x07` data type inconsistent (write data length unequal to the addressed size); `0x03` accessing the object not allowed (write to a read-only area, a timer or a counter; Siemens 03H "Object access is not allowed", [ERRORS.md](ERRORS.md#refused-access-item-codes-and-header-errors)). Snap7-based servers send `0x0A` here instead |
| Other jobs (block transfer, PLC control, …), a PDU that is not a job, a malformed job | Ack-Data with header error `0x8104` ("service not implemented on the module or a frame error"), the function code as parameter |
| SZL read (after `SetSZL`, `SetIdentity` or `SetCPUState`); block count, list and info (after `SetBlocks`) | The values the application gave, in packets that the client asks for one by one: at PDU 240, 214 bytes of an SZL and 208 of a block list, as recorded. A list not held: parameter error `0xD402`; info of a block not held: `0xD209`, both as recorded; a block type with no blocks: `0xD20E`, as Snap7's server answers (not recorded). A connection can have four answers of several packets begun; a fifth gives up the oldest |
| Other user data (clock, messages, cyclic data, …), and the services above without values | User data response, same function group, subfunction and sequence number, parameter error `0x8104`, return code `0x0A` |
| PDU whose header cannot be read (protocol ID, lengths) | Connection closed |

**Another content while it serves.** `Replace` is one moment: a request has the old content or the new, with all its items. A Read Var job that has begun is answered with the old one. An item of a Write Var job that waited for `OnWrite` meanwhile is refused with `0x01`, because what it was allowed for is gone. A client hears nothing of it. `SetSZL` lists stay.

**Faults** are for tests of clients. The function of `SetFaults` runs on the goroutine of the connection and with no lock held, before the hooks of `Config`, and those are not asked about an item that it refuses. One that takes long holds back its own connection only; one that panics ends it; `Close` does not wait for it. An application that wants faults with names, times and an end uses package [twin](#twin).

Any rack, slot and TSAP is accepted unless `Admit` refuses the connection; a COTP class other than 0 is refused with disconnect reason 130 before `Admit` is asked. The decision points, their goroutines, contexts and grants, and the facts are in [SECURITY.md](SECURITY.md#decision-points-and-facts) and [OBSERVABILITY.md](OBSERVABILITY.md#security-relevant-facts).

Server-side codec in `wire`: `ParseSetupCommRequest`, `EncodeSetupCommResponse`, `ParseReadVarRequest`, `ParseReadVarDBRead` (`DBReadArea`), `ParseWriteVarRequest` (`VarSpec`, `WriteVarData`), `EncodeReadVarResponse` (`ReadVarResult`, `ReadVarResultSize`), `EncodeWriteVarResponse`, `EncodeAckData`, `ParseUserdataRequest`, `ParseSZLRequest`, `ParseBlockListRequest`, `ParseBlockInfoRequest`, `EncodeUserdataResponse`, `EncodeBlockInfoRecord`, `ErrMalformedRequest`, `AckDataHeaderSize` and the data transport sizes `DataTransportSizeByte`, `DataTransportSizeInt`, `DataTransportSizeDInt`, `DataTransportSizeReal`, `DataTransportSizeOctet`.

## project

**Experimental:** names and types of this package may change in a minor release.

`project` reads what TIA Portal exports, in source files and in XML, which can be mixed in one call. It opens no file and no connection: the caller gives the bytes.

| Format | Made with | Has |
|---|---|---|
| Source files: `.db`, `.udt`, and the data blocks and types in an `.scl` | "Generate source from blocks" | Names, types, start values, comments, attributes |
| Named value types: `.nvt` | the text document of a software unit | Names, the type of the values, the values, the default |
| XML: `SW.Blocks.GlobalDB`, `SW.Types.PlcStruct`, `SW.Tags.PlcTagTable` | TIA Portal Openness, V14 SP1 to V21 | The same, the block numbers, the PLC tags with their addresses, and the user constants |

```go
func Read(inputs ...Input) (*Project, error) // Input{Name, Data}
func (p *Project) Block(name string) *DataBlock
func (p *Project) Type(name string) *UserType
func (p *Project) NamedType(name string) *NamedType // of an S7-1500
func (t Type) Base() string // the type of the values: UInt for HW_IO
func (t Type) Size() int    // in bytes; 0 when not known, and for a structure
func (p *Project) Tag(name string) *Tag           // from any of p.Tables
func (p *Project) Constant(name string) *Constant // from any of p.Tables
func (p *Project) Variables(b *DataBlock) iter.Seq[Variable]
func (p *Project) Canonical() ([]byte, error) // JSON for comparing

func ReadManifest(in Input) (*Manifest, error)
func (p *Project) Layout(block string, m *Manifest) (*Layout, error)
func (p *Project) Layouts(m *Manifest, blocks ...string) iter.Seq2[*Layout, error] // of all blocks, or of those
func (l *Layout) Variables() iter.Seq[Placed]          // with offset and size
func (l *Layout) Values() iter.Seq2[Placed, func() string] // the same, and the path only when you ask for it
func (l *Layout) Required() iter.Seq2[string, Offset]  // what a manifest must give

func NamesOf(layouts ...*Layout) *Names // values by their full names
func (n *Names) Find(name string) (*Layout, Placed, error) // "Data block".Axis[2].Speed; errors.Is(err, ErrName)
```

```go
p, err := project.Read(
	project.Input{Name: "types.udt", Data: types},
	project.Input{Name: "motor.db", Data: block},
)
if err != nil { // errors.Is(err, project.ErrSyntax), ErrLimit or ErrConflict; *project.Error has the line
	return err
}
for v := range p.Variables(p.Block("Motor")) {
	fmt.Println(v.Path, v.Type.Name, v.Start, v.From) // Axis[2].Speed Real 1.5 type
}
for _, i := range p.Issues {
	fmt.Println(i) // motor.db:12: missing-type: "Motor" Drive typeDrive
}
```

- **All sources of one controller at once.** A block can use a type of another source, in any order. A definition that two sources have with the same text is there once; with another text, and so also in two formats, it is an `ErrConflict`. So are two tags or two constants of one name.
- **Kept as written:** names, declared types with array limits and string lengths, start values, comments, attributes, and the source and line of each. Names are compared without regard to upper and lower case.
- **Access.** `DataBlock.Access` is `standard`, `optimized`, or `unspecified` when the source has no `S7_Optimized_Access`.
- **`DataBlock.Number`** is that of an XML file, and 0 for a source file. Two blocks with one number are among the issues.
- **Attributes.** An XML file made with the setting `WithDefaults` has every attribute, and another one only those that differ. Values that are the default (`ExternalAccessible`, `ExternalVisible`, `ExternalWritable`, `UserVisible` and `UserDeletable` true, `SetPoint` and `UserReadOnly` false) are left out of the model, so that both give the same one. Names and values are those of the file: a source has `S7_SetPoint := 'True'` where an XML file has `SetPoint`, `true`.
- **Types.** [docs/DATA-TYPES.md](docs/DATA-TYPES.md) has every type of STEP 7 V20: its length, the CPUs that have it, and what is done with it here. A type of the controller such as `IEC_TIMER` is one value of its documented length (`KindSystem`), and stays among the issues, because what is inside is not known.
- **Constants.** A user constant of a tag table, or a named value (`nvtColor#RED`), with a whole number for its value is put in where an array limit or a string length names it.
- **`Variables`** takes arrays, structures and types apart, one value at a time, with its start value as text and where that comes from: the block, the declaration, the type, or nowhere. A start value for a whole array or structure is not taken apart: `StartFromUnclear`.
- **`Issues`** has what the model does not explain: types that no source defines, types of the controller, constants as limits or lengths whose value is not there, unknown attributes and elements, restrictions that the model has no place for, start values without a variable, a constant as a start value whose value is not there, tags without a usable address, and the functions, function blocks, instance data blocks and organisation blocks that were left out. When one of those has the name or the number of a data block that was read, or a type that was left out has the name of another one, that is an issue of the data block or type too. So is a use of a type that lists other members than the type has (`ReasonOtherType`): one of the two files is older. Look at it before you rely on a project.
- **`Canonical`** gives the same bytes for the same sources in any order, with sorted keys and without line numbers, so that a change of a project is a diff that can be read.
- **What it cannot say.** Start values are text and not decoded. See [LIMITATIONS.md](LIMITATIONS.md#project-files).
- **Limits:** `MaxBytes`, `MaxParts`, `MaxDepth`, `MaxElements`, `MaxName`, `MaxText`, `MaxBlockBytes` ([SECURITY.md](SECURITY.md#project-files)).

### PLC tags

A tag has its place in the project itself. Its `State` is `given` when the address was understood and fits the type; another one is `declared`, and among the issues.

```go
g := p.Tag("Tank_Level")
if g != nil && g.State == project.StateGiven {
	fmt.Println(g.Address, g.At.Area, g.At.Offset, g.Type.Name) // %MW10 M 10.0 Int
}
```

`At` has the area (`I`, `Q`, `M`, `T`, `C`), the offset from its start or the number of the timer or counter, and `Peripheral` for an address with `:P`.

### Where a value lies

Neither format gives an offset that is used ([LIMITATIONS.md](LIMITATIONS.md#project-files)). `Layout` computes them for a data block with standard access, and always says how the result is known:

| `Layout.State` | Means |
|---|---|
| `declared` | Names and types only. `Notes` has every reason: optimized access, access not stated, a type without a known size, a constant as a limit, a type that the CPU family lacks, know-how protection, more than 64 KiB |
| `computed` | The offsets follow from the declaration by the rules that Siemens documents. Nothing has confirmed them |
| `verified` | A manifest gives every offset that `Required` names, as TIA Portal shows them, and all are the computed ones |

```go
m, err := project.ReadManifest(project.Input{Name: "plant.json", Data: data})
l, err := p.Layout("Motor", m) // m can be nil
for v := range l.Variables() {
	fmt.Println(v.Offset, v.Size, v.Path, v.Type.Name) // 4.0 4 Axis[1].Speed Real
}
```

For more than one data block use `Layouts`. Each call of `Layout` checks the whole manifest and places the types of the block again; `Layouts` does both once. `Values` does not write the path of each value, which takes most of the time when structures with long names are in each other.

A data block with know-how protection has no layout. The attribute counts with every value but `false`: also with `1`, `0`, a text that is no truth value, or nothing.

A manifest is a file that a person writes. It says what the sources do not, and its block numbers have to be those of the sources that have them:

```json
{
  "format": "s7-manifest/1",
  "source": "offset column of the block editor, TIA Portal V18",
  "family": "S7-1500",
  "blocks": {
    "Motor": {"number": 12, "size": 22, "offsets": {"Speed": "0.0", "Axis": "4.0"}}
  }
}
```

- `format`, `source` and `family` (`S7-300`, `S7-400`, `S7-1200`, `S7-1500`) are needed; in a block everything can be left out. Offsets count from the start of the block. A key that is not known, a key that is there twice, and a block or member that the project does not have are an `ErrManifest`.
- **One difference refuses the block.** When an offset or the size in the manifest is not the computed one, or a number is not that of the source, `Layout` returns an `ErrConflict` with both values and no layout.
- **A block that does not state its access** (sources for an S7-300 or S7-400) gets a layout when the manifest names one of those families, or gives an offset: TIA Portal shows offsets for standard access only.
- **`Digest`** stands for the mapping: name, number and size of the block, and name, type and offset of every value. Comments, start values and the state do not change it. It does not say what a controller runs.

## gen and typed

**Experimental:** the API of both packages, and the code that `gen` writes, may change in a minor release.

`gen` writes one Go file from a `project.Project`. `typed` is what that file uses to read, and to write the values that you list. `gen` works offline and imports no code that reaches a controller.

```go
func Generate(p *project.Project, m *project.Manifest, o Options) (*Code, error)
// Options{Package, Names, Rename, Writable, Size}; Code{Source, Values, Omitted}
func Marker(p *project.Project, m *project.Manifest, block string) ([5]uint32, error)

func (r typed.ReadOnly[T]) Read(ctx context.Context, c *client.Client) (T, error)
func (r typed.ReadOnly[T]) Name() string
func (r typed.ReadOnly[T]) Block() typed.Block // Name, Number, Size, Layout, Digest
func (b typed.Block) Check(ctx context.Context, c *client.Client) error
```

From a data block `Motor` with the number 12 comes this:

```go
// Motor is Motor, DB12 with 53 bytes. Its offsets are verified:
// those that the manifest gives are the computed ones.
var Motor = typed.Whole[MotorDB](typed.Block{
	Name: "Motor", Number: 12, Size: 53, Layout: "verified",
	Digest: "bb337525069a1a44fbf3744afb876188c36b963b0489dedfb270d3b8ccf99917",
})

// The members of Motor.
var (
	MotorSpeed    = typed.Member[float32](Motor, "Speed")
	MotorSpeedSet = typed.Member[float32](Motor, "Speed, set")
	MotorAxis     = typed.Member[[2]UTAxis](Motor, "Axis")
)

// UTAxis is the PLC data type UT_Axis.
type UTAxis struct {
	Ready     bool    `s7:"0.0" s7type:"Bool" s7name:"Ready"`
	Position  float32 `s7:"2.0" s7type:"Real" s7name:"Position"`
	LastError int16   `s7:"6.0" s7type:"Int" s7name:"Last error"`
}
```

What gets a name that can be read:

| In the project | `Layout.State` | In the code |
|---|---|---|
| Data block with standard access and a number | `computed`, `verified` | Its type, the whole block, and each of its members |
| The same without a number, or with one that several blocks have | `computed`, `verified` | Its type. A manifest can give the number |
| Data block with optimized access, know-how protection, or a type or limit that is not known | `declared` | Its type without offsets, as far as its members are known |
| PLC tag of an elementary type, a timer or a counter | `given` | The tag |
| PLC tag without a usable address, past the process image (`:P`), or of a structure | | nothing |

- **Nothing is left out in silence.** `Code.Omitted` and a comment at the end of the file name everything that cannot be read, with the reason.
- **Read only, unless you list a value.** `typed.ReadOnly` has no method that writes. What can be written, and what that takes, is under [Writes from generated code](#writes-from-generated-code).
- **Offsets are those of `Project.Layout`.** The generator has no rules of its own: it takes places and steps of arrays from the layout and compares every value with it. An offset in the manifest that is not the computed one is a `project.ErrConflict`, and there is no code.
- **Where it comes from.** The head of the file has the name and SHA-256 of each source and the words of the manifest. Each data block has the digest of its mapping and how its offsets are known. The tags have the names and types that the PLC has.
- **The same sources and options give the same bytes**, in whatever order the sources were read. There is no date in the code, and no path but the names that were given to `project.Read`. A new export of XML has the time of the export in it, and so another SHA-256.
- **Names.** `UT_Axis` becomes `UTAxis`, `bOn` becomes `BOn`: only what Go needs is changed. The type of a data block has `DB` behind its name. Two that become the same are a `gen.ErrName` with both; `Options.Rename` gives one of them another name.
- **Arrays** begin at 0 in Go. `s7type` has the limits of the PLC, and the names in errors use them.
- **Go types** are those of the [value table](#value-encodersdecoders); a counter is a `uint16`. STRING and CHAR are bytes in the code page of the project.
- **`Read`** of a value larger than one answer takes several requests, so its bytes are not all of one moment. Bytes that are no value of their type, such as a DATE_AND_TIME that was never set, give a `typed.ValueErrors` with the name of each; every other value is there.
- **`Block.Check`** asks the controller for the length of the data block. Nothing calls it by itself. It has three answers, and only the first is no error:

  | The controller | Result |
  |---|---|
  | tells the length that the project has | `nil`. It does not prove that it is the same block |
  | tells another one | `typed.ErrBlock` |
  | does not tell, or tells what can mean both | `typed.ErrUnverified` |

  Two answers can mean both. The length has 16 bits, so a block of 65,536 bytes is never verified. And one byte more than an odd length may be that length rounded up: every recorded length is even. The recordings are seven data blocks of S7-300 CPUs; none shows what an S7-1200 or S7-1500 tells, or that it tells anything.
- **`typed.Member`** takes a data block, and not a member of one: a member of a member is a `typed.ErrMapping`. Read the structure that has it.
- **Attributes for access from outside** (`ExternalAccessible`, `ExternalWritable`) do not change what has a name to read with: a read is by address, and the controller decides whether it answers. For a value to write they count.

### Writes from generated code

**Experimental, and tested with simulators only.** No controller has taken part, so nothing here is ready for production. [ADR 0004](docs/adr/0004-writes-from-generated-code.md) has the reasons for each rule and what they cannot prevent.

**This is no safety function.** The library checks that the layout fits. Your program decides whether a write may be made. Whether it is safe is for the PLC program and its interlocks.

```go
code, err := gen.Generate(p, manifest, gen.Options{
	Package:  "plc",
	Writable: []string{"Drive.Setpoint", "Drive.Axis[2].Target"},
})
```

```go
w := typed.NewWriter(c, func(ctx context.Context, op typed.Operation) error {
	return allowed(op) // your rules, for op.Name and op.Value; nil permits this one write
})
outcome, err := plc.DriveSetpointWritable.Write(ctx, w, 25.5)
```

```go
func NewWriter(c *client.Client, authorize func(context.Context, Operation) error) *Writer
// Operation{Name, Block, At, Type, Value}
func (w typed.Writable[T]) Write(ctx context.Context, wr *Writer, v T) (Outcome, error)
func (w typed.Writable[T]) ReadOnly() ReadOnly[T]
func (w *Writer) Unresolved() []string
func (w *Writer) Resolve(name string)
func (b typed.Block) CheckMarker(ctx context.Context, c *client.Client) error // reads only
```

**What can be listed:** one value of type Bool, an integer, a bit string, Real, LReal, Time or LTime, in a data block with a number and a `verified` layout. An element of an array and a member of a structure count too. There is no pattern. A value that cannot be written is a `gen.ErrNotWritable` with the reason, and there is no code. Reasons are, among others:

- a restriction on the value, or on anything it lies in: a structure, an array, a type, the data block. `ExternalWritable := 'False'` on a structure holds for every value in it;
- no word that the data block is no part of a safety program. An export in XML has it (`ProgrammingLanguage`, which has to be `DB`). **A source file (`.db`) does not, so its data blocks can be read and not written;**
- something in the data block, or in a type in it, that `project` did not understand (`Project.Issues`). That is also another object with the same name or number that `project` left out, such as an instance data block, and a use of a type that lists other members than the type has;
- a whole data block, a structure, an array, a string, a date, a PLC tag;
- one of the two markers, a direct member `LayoutMarker` or `BindingMarker` (see [permit](#permit)).

**The marker.** A data block with values to write ends with this member, always:

```text
LayoutMarker : Array[0..4] of DWord;
```

`gen.Marker` returns its five start values, and `gen.ErrNotWritable` has them when those in the project are not right. A person enters them in TIA Portal, and again after each change of the data block or of who may write to it. They stand for the layout and for the restrictions of the project on writes to it: a value that nobody may write any more changes the marker as a value in another place does, and stops the programs that were built before, **once it is in the controller**. Take them from the export in XML that the code is made from. Nothing in this module writes them.

**A download can leave the old marker in the controller**, as Siemens describes it: in RUN when the structure is the same, and for retentive tags in STOP. Then a program from before still writes, also a value that the project has restricted since. Stop those programs before the download, and look at the marker in the controller afterwards, with `CheckMarker` of the new code, or with `s7commctl generate marker` and `s7commctl read`: [Commissioning](docs/adr/0004-writes-from-generated-code.md#commissioning) has the steps and the commands.

**Each write** does this, in this order, and stops with `not-sent` at the first thing that fails:

| Step | Fails with |
|---|---|
| Encode the value: no NaN, no infinity, nothing that does not fit exactly | `typed.ErrValue` |
| Ask the function of the `Writer`; without one nothing can be written | `typed.ErrNotAuthorized` |
| The answer is still good just before the write is sent: no other write of the value was sent or tried and no `Resolve` was called for it since the function was asked, and the write waited 10 seconds at most for its turn | `typed.ErrNotAuthorized` with `typed.ErrAuthorizationExpired` |
| Ask the controller for the length of the data block. Another length refuses, and so does a controller that does not tell it, for whatever reason. The right one permits nothing | `typed.ErrBlock`, `typed.ErrUnverified` |
| Read the marker and compare it | `typed.ErrMarker`, `typed.ErrUnverified` |
| Send one request with this value alone; a Bool as one bit | |

| `Outcome` | Means |
|---|---|
| `acknowledged` | The controller reported success; the error is nil. It does not say that the value is still there, that the PLC program uses it, or that the process is in a safe state |
| `refused` | The controller rejected it |
| `unknown` | It was sent, and nothing says whether it was carried out: no answer came, or one that cannot be used. The error matches `client.ErrOutcomeUnknown` |
| `not-sent` | No write was sent |

- **Do not send a write again after `unknown`** before you have found out what happened. This library does not. Read the value back (`ReadOnly().Read`), and look at what the PLC reports. That is the value now: it does not prove that the write was carried out, or that it was not. Then call `Resolve` with its name: until then the `Writer` that sent it refuses the value with `typed.ErrUnresolved`, and sends nothing.
- **Only that `Writer` remembers.** Another one, also a new one for the same client, writes the value; so do a program that was started again and the functions of `client`. Make one `Writer` for each controller and keep it. If your program must remember across a restart, store before each write that there is one.
- **Between the last check and the write there is time.** S7comm has no request that does both. A project that is loaded in that moment is not seen.
- **A marker that nobody renewed is not seen either**, when the length stays the same, also after a change that only forbids writes: see [LIMITATIONS.md](LIMITATIONS.md#generated-code).

## permit

```go
import "github.com/otfabric/go-s7comm/permit"
```

`permit` decides from an export of TIA Portal in XML which values of data blocks a program may write by name ([ADR 0006](docs/adr/0006-s7commplus-writes.md)). It reads files, and has no connection and no way to write. What it gives is for a package that writes by name, which has to compare it with the controller before each write. There is no such package yet.

```go
p, err := permit.Read(fingerprint, []string{"Mixer.Speed", "Mixer.Valve[1].Open"}, files...)
```

| Function | What it does |
|---|---|
| `Read(fingerprint, names, export...)` | Gives a `Permit`, or an error and nothing. One name that cannot be written refuses the whole list, and the error has every reason |
| `Marker(block, export...)` | The five start values for the member `BindingMarker` of a data block. None for a data block that `Read` refuses for another reason |
| `MarkerName` | `BindingMarker` |
| `(*Permit).Find(name)` | The value with a full name. Upper and lower case, quotation marks and blanks in an index make no difference |
| `(*Permit).Values()`, `.Blocks()` | The values, and the data blocks that have them, sorted by name |
| `Value` | `Name`, `Block`, `Place`, `Type`, and `Way`: the members and indexes that lead to it |
| `Block` | `Name`, `Number`, `Optimized`, `Marker`, and `Members` |
| `Member` | `Name`, `Kind`, `Type`, `Length`, `Dimensions`, and `Members` of a structure. `ExternalAccessible`, `ExternalVisible` and `ExternalWritable` are what the export says of the member itself, true when it says nothing; what a structure or a type around it says is not worked in. A type is there once: compare each `Member` once, because types can use each other more often than anybody can count |

A `Permit` has no exported field, and nothing fills one in but `Read`. Its zero value and nil permit nothing. Its methods do not change it, and several goroutines can use it. A package that keeps one that its caller has too has to keep a copy (`own := *p`): Go lets the caller put another `Permit` over it (`*p = *q`).

**What can be listed** is what package `gen` can write, by [the same rules](#writes-from-generated-code) from the same code: one value of type Bool, an integer, a bit string, Real, LReal, Time or LTime, that nothing restricts, in a data block whose `ProgrammingLanguage` is `DB` and of which everything was understood, and which no other file contradicts. No argument states any of this. Different from `gen`:

- data blocks with optimized access too, because nothing here needs an offset;
- **every file has to be an export in XML,** also those with the types. A source file (`.db`, `.udt`) is refused;
- no data block with a `Namespace`, or with a type that has one: what its names are in the controller is not known;
- another marker, in another member.

Neither `BindingMarker` nor `LayoutMarker` can be listed, here and in `gen`, when it is a direct member of the data block. A member of a structure with such a name is no marker, and a value like others.

**The marker.** A data block with values to write has this direct member, anywhere in it:

```text
BindingMarker : Array[0..4] of DWord;
```

`Marker` returns its start values, and the error of `Read` has them when those in the export are not right. Add the member first, with `ExternalWritable` off, and export the data block again: the values depend on where the member is. They stand for the names, types, order, limits and lengths of the data block, for its number and access, and for the restrictions and the classification. Start values and comments change nothing. The marker is made against accidents and is no signature. A new one in the project stops no older program before it is in the controller, and a download can keep the old one: [Commissioning](docs/adr/0004-writes-from-generated-code.md#commissioning) has the steps.

**The fingerprint** stands for the list and for the markers of its data blocks. Read without one, or with another one, gives `ErrFingerprint` with the right one, when nothing else is wrong. Somebody looks at the list and the export, and then writes it into the source of the program. So another export beside the program stops it, and does not give it other permissions. **The fingerprint and the names belong in the source, and not in a configuration.** A program that reads them from a file, or takes the fingerprint from the error, has no safeguard any more, and `Read` cannot see that.

The [documentation of the package](docs/api/permit.md) has the exact text of each digest. What all of this cannot show is in [LIMITATIONS.md](LIMITATIONS.md#permissions-to-write-by-name).

## twin

**Experimental:** the API may change in a minor release.

```go
import "github.com/otfabric/go-s7comm/twin"
```

Package `twin` makes a simulated controller from a project, for tests of a program that talks to one. It is a simulator and no PLC runtime: it runs no PLC program, has no timing of a CPU, and does not do what PLCSIM does. The decisions are in [ADR 0005](docs/adr/0005-digital-twin.md); its four steps are there but for the image. The command is `s7commctl serve`, in [s7commctl](https://github.com/otfabric/s7commctl) since v0.17.0. The guide is [Test without a PLC](docs/guides/test-without-a-plc.md).

```go
p, err := project.Read(project.Input{Name: "pump.db", Data: source})
t, err := twin.New(p, manifest, twin.Options{}) // the manifest has the numbers and the CPU family
if err != nil {
	log.Fatal(err)
}
defer t.Close(ctx)
for _, o := range t.Report().Omitted {
	log.Printf("not there: %s: %s", o.Name, o.Why)
}
for _, l := range t.Report().Limited {
	log.Printf("not all of it: %s: %s", l.Name, l.Why)
}
err = t.Server().ListenAndServe(ctx, "127.0.0.1:1102")
```

`Example`, `Example_withoutAPLC`, `Example_stepBetweenTwoRequests` and `ExampleParseScenario` in the package are programs that run.

| Function | What it does |
|---|---|
| `New(p, m, options)` | Makes the controller. Nothing listens yet. `m` can be nil |
| `(*Twin).Server()` | The [`server.Server`](#server): serve clients with it, and read and set bytes |
| `(*Twin).Report()` | What of the project is not there (`Omitted`), what is there with less than the project says (`Limited`), which start values were not understood (`Unused`), of which data blocks the export does not say what is retentive (`Assumed`), and which names another project does not have (`Missing`), each with the reason |
| `(*Twin).Every(name, period, fn)` | Adds a task: `fn` runs now and then once in each period. The name is for events and errors |
| `(*Twin).Do(ctx, fn)` | Runs `fn` once, as a step now, and returns its error: to look at values, or to set some together, without a task |
| `Get[T](step, name)`, `Set[T](step, name, value)` | Read and set a value by its name, in a step |
| `(*Step).Context()`, `.Time()`, `.Count()` | The end of the step, when it was due, and how many steps the task had before |
| `(*Task).Start()`, `.Stop()`, `.Stats()` | Start a task again, stop it, and what it did |
| `ParseScenario(json, limits)` | Reads a scenario for `Options.Scenario`: values over time without Go code |
| `(*Twin).Advance(ctx, d)` | Moves the clock, with `Options.Simulated` |
| `(*Twin).Start()` | Lets the clock run, with `Options.WaitForStart`: [A start of its own](#a-start-of-its-own) |
| `(*Twin).Now()` | The time since `New`, or since `Start` with `Options.WaitForStart`, or since the last simulated restart |
| `(*Twin).SetFault(fault)`, `.EndFault(name)`, `.FaultCount(name)` | Something goes wrong, by name: [Faults](#faults) |
| `(*Twin).SimulateRestart()` | A restart, as this package has it: [Restart](#a-simulated-restart) |
| `(*Twin).ChangeProject(p, m)` | Another project while clients are connected: [Another project](#another-project) |
| `(*Twin).SetCPUState(state)` | The CPU state that a client gets, STOP or RUN, and nothing else: [Stop and Run](#stop-and-run) |
| `(*Twin).Flush(ctx)`, `.EventsDropped()` | Waits until `Options.Events` returned from every event there was; how many it did not get |
| `(*Twin).AbandonedCallbacks()` | How many functions of your program still run whose result changes nothing any more |
| `(*Twin).Close(ctx)` | Ends the contexts of the steps, then the server, and then waits for the functions of your program that the twin called. `ErrStillRunning` with their names when `ctx` ends before they return; call it again to wait longer. A step may call it. `ctx` does not bound the first part: when a listener or connection hangs in its own `Close`, that takes `server.Config.CloseTimeout`, so `Close` can return later than `ctx` ends by at most that |

**What it has:**

- **Data blocks** with a number and a layout, `computed` or `verified`, with their start values as bytes. A member without a start value has the default of its type: see below. The write marker is a start value like the others, so writes of generated code find it.
- **Write protection.** A data block that is `READ_ONLY`, or `IsWriteProtectedInAS` in XML, refuses writes of clients with `0x03`. The attribute protects with every value but `false`. `Server().Write` still changes it.
- **The areas I, Q, M, T and C** up to the end of the last PLC tag in each, with zeros. `Options.Areas` gives another size. Without a tag and without a size the controller does not have the area.
- **An identity** that says "Simulated PLC", unless `Options.Identity` has another.

**Strict by default.** A start value that is not understood, or a type whose inside is not documented, such as `IEC_TIMER`, makes no twin: the error is an `IncompleteError` with all of them. `Options.ZeroUnknown` takes zeros instead, and `Report().Unused` has the list. A character outside ASCII needs `Options.CodePage`, because no export names the code page.

**The default of a type** is put together from two pages of the TIA Portal Information System V20; no page has it as one statement:

- [Properties of the tags in data blocks](https://docs.tia.siemens.cloud/r/en-us/v20/programming-data-blocks/editing-the-properties-of-tags-in-data-blocks/properties-of-the-tags-in-data-blocks) says that a tag gets the default value of its data type when nothing else is defined. Its only example is `FALSE` for `Bool`.
- [Parameter assignment to functions](https://docs.tia.siemens.cloud/r/en-us/v20/programming-basics/block-calls/parameter-transfer-at-block-call/parameter-assignment-to-functions) has a table with examples of pre-defined values. It stands there with what a function did not write: `FALSE`, 0 and 0.0 for `Bool`, `Int` and `Real`, a space for `Char` and `WChar`, 1990-01-01 for `Date` and `Date_And_Time`, 1970-01-01 for `DTL`. A string is empty.

The twin takes zero for the types that the table does not name, such as `Word` or `Time`. The only members of s7-ground-truth without a start value are six `Int` and two `DTL`, and they agree.

**There with less.** `Report().Limited` has:

- a data block of 65,536 bytes, when the twin tells lengths: no client can learn its length, and it is not in the list of the data blocks nor in their number. It can be read and written;
- a tag that starts in its area and ends after it;
- a tag that starts in its area and whose type has a length that is not known here, such as an array or a user type: nothing says whether all of it is there.

`Options.Areas` can give such a tag its place. The reason says so when the option does not give the size of the area already.

**CPU families.** The family is that of the manifest. The twin does what is recorded of that family, and nothing by likeness with another one:

| Family | Tells the length of a data block, lists them and counts them | Refuses a write to a protected data block with `0x03` | Tells its CPU state |
|---|---|---|---|
| S7-300 | yes: recorded for seven data blocks | not known for a data block; recorded for a timer and a counter | yes: recorded |
| S7-400 | not known, so no | not known | yes: recorded |
| S7-1200 | not known, so no | recorded for one data block | not known, so no |
| S7-1500 | not known, so no: there is no recording | not known: there is no recording | not known, so no: there is no recording |

**Not known is not a refusal.** No recording has a CPU that refuses one of these questions. The twin refuses, because that is what a program has to be ready for.

`0x03` is the only recorded code, so every twin gives it. Writes of [generated code](#writes-from-generated-code) need the length. They work with a twin of an S7-300, and are refused by default with the others. `Options.BlockLengths` turns the length on, with the list and the number of the data blocks, and an event of the kind `BehaviourAssumed` goes to `Options.Events`. `Options.CPUState` does the same for the CPU state. **A write that works with a twin is no evidence that a real controller accepts it.**

### Steps

```go
task, err := t.Every("pump", 100*time.Millisecond, func(s *twin.Step) error {
	if twin.Get[bool](s, "Pump.Run") {
		twin.Set(s, "Pump.Speed", twin.Get[float32](s, "Pump.Speed")+0.5)
	}
	return nil
})
```

- **All or nothing.** What a step sets is applied when its function returns nil, all of it at one moment. An error, a panic, `runtime.Goexit` or a step over its time applies nothing. The task stops, with an event of the kind `TaskFailed`, until the program calls `Start`. A step that hangs is gone on without, and its task cannot start again before the function has returned: `Start` returns `ErrStillRunning`.
- **Your errors stay yours.** The error of the function is in the event, in `TaskStats.Err` and in the error of `Advance` as it is. The twin calls none of its methods, and none of a value that the function panics with: such a method can take its time, or call the twin.
- **Clients can write while a step runs.** What the step sets goes over that. What it does not set stays as the client wrote it, down to the single `Bool`.
- **Steps run one after another**, all of one twin, in both kinds of time. So one step sees what the one before it left, and one that takes long makes the others late. `Advance`, `Do` and `Flush` return `ErrBusy` in a step, since they would wait for it.
- **`Do` is one step without a task.** All of this holds for it too. Its error goes to the caller, and there is no event. In simulated time it runs at the time where the clock stands, before what is due at that time and has not run yet, and returns `ErrBusy` while `Advance` or another `Do` runs. In real time it waits for its turn. When `ctx` ends first, nothing of it is applied and the error matches `ErrBudget`; with `Close` it is `ErrClosed`.
- **Names** are those of the project, as `project.Names` finds them: `Motor.Axis[2].Speed`, `"Data block 1"."My value"`, or the name of a PLC tag, in the areas I, Q, M, T and C as well. A tag whose name has a point is written in quotation marks. Upper and lower case are the same.
- **`T` is the Go type of the [table in codec](#modelcodec).** A `Timer` is a `time.Duration` and a `Counter` a `uint16` of 0 to 999. A type with a name, such as `HW_IO`, is the number that it is made of. A named value type takes every value of its base type, as [Siemens says](https://docs.tia.siemens.cloud/r/en-us/v20/data-types/named-value-data-types-s7-1500/basics-of-named-value-data-types-s7-1500). Structures and whole arrays are not values.
- **Nothing is cut off or wrapped.** What does not fit exactly is an `ErrValue` and fails the step, also when the function does not look: another Go type, NaN and infinity, a text that is too long or has a character that `Options.CodePage` does not have, a time between two steps of the type, a `Date` with a clock.
- **The zone of a `time.Time` is the one thing that is left out.** A controller has no zones. `Set` takes the date and the clock that the value shows, so 08:00 in Paris and 08:00 UTC are the same. `Get` returns UTC. Use `t.UTC()` or `t.In(zone)` before `Set` to say which clock you mean.
- **Tags can overlap,** as `%MB0` and `%M0.1`, and both can be set. The later one goes over the earlier: in a step the order of the calls of `Set` counts. In a scenario it is the order of the file, for `values` and for `signals`; `New` refuses only two signals, or two values, for exactly the same place.
- **`Get` returns what the controller has now**, and not what this step has set. Two values can be from two moments when a client writes between them.
- **A step may set a data block with write protection, and a client may not.** Here the simulator does what a real program cannot. Siemens says of the property "Data block write-protected in the device" that the data block is read-only in the target system, and that nothing overwrites it while the program runs ([Overview of block properties](https://docs.tia.siemens.cloud/r/en-us/v20/creating-and-managing-blocks/specifying-block-properties/overview-of-block-properties)). The step is for a test that needs another value there. That a step can set it says nothing about your PLC program.
- **The layout marker** of a data block is set by nobody but the project ([ADR 0004](docs/adr/0004-writes-from-generated-code.md)). A step or a scenario that tries is refused.

**What is from one moment, and what is not** (ADR 0005, point 7):

| | |
|---|---|
| One step | Applied as a whole. No request sees a part of it |
| One Read Var request | All its items are from one moment. `server` does that; nothing says that a CPU does |
| Two requests | Nothing. A step can come between them. A value that is longer than one PDU, and a structure that generated code reads in several requests, can have a part from before a step and a part from after it |
| A read, and a write that depends on it | Nothing |

`Example_stepBetweenTwoRequests` puts a step between two requests of one read, so that a program can be tested for that case.

### Time

**In simulated time** (`Options.Simulated`) the clock moves in `Advance` only, and what is due until then runs before it returns. The same scenario and tasks give the same values and the same events with the same numbers, on every machine, however slow. Requests of clients have no place in that time: a run is the same every time when the test waits for its answers before it moves the clock.

What is due at the same moment happens in this order, each with what the one before it left:

1. another project, then a simulated restart, then STOP or RUN;
2. faults that end, then faults that begin;
3. the signals of the scenario, in the order of the file;
4. the tasks, in the order in which they were added.

Faults of one kind of these are in the order in which they were set, with those of the scenario first. A restart ends the moment: the clock is at zero, and what was due after it in the old time does not come. `Advance` goes on with the rest of its time from there.

`Do` runs when it is called. The first moment is zero, and the first `Advance` runs it. `Advance(ctx, 0)` runs what is due now.

`Advance` returns the errors of the steps that failed, the first 20 as they are, and goes on after them. A second call at the same time, or one from a step, returns `ErrBusy`. `ctx` bounds the time of a step: nothing else does here.

**In real time** the clock is that since `New` (or [`Start`](#a-start-of-its-own)), or since the last simulated restart, and `Options.Budget` (10 s) bounds a step. **A step that comes late is not made up for.** When one period or more passed, the task has one step, with the time of the last period that passed; `TaskStats.Missed` counts the others, and the first time there is an event `StepsMissed`. The signals of a scenario are the task `scenario` there. No run in real time is the same as another.

### A start of its own

In real time the time zero is `New`. What a scenario does before the first client is connected is lost to that client. With `Options.WaitForStart` the clock stands at zero until `Start`:

```go
t, err := twin.New(p, m, twin.Options{Scenario: s, WaitForStart: true})
// serve, and wait until the clients are connected
err = t.Start() // the clock began at 0s in this call, and runs
```

| | Before `Start` | When `Start` returns nil | After it |
|---|---|---|---|
| Clock, `Now` | stands at zero | runs, since a moment inside `Start` | runs |
| Clients | connect, read and write; they get the start values, with `values` of the scenario | no value changes, and no connection ends, but by a fault from `0s` | as in every twin |
| Signals, steps of `Every` | none | the first is due. `Start` does not wait for it; a call of `Do` after `Start` runs after it | in their cycle |
| `Do` | runs, and its time is zero | can be running: the first steps wait for it | as in every twin |
| Faults at a time | none, also none from `0s` or without `From` | those from `0s` are there, for each request that comes after `Start` returned | `From` and `Until` count from `Start` |
| Faults at the nth request | requests do not count | the count begins, also on a connection of before | as in every twin |
| `SetFault`, `EndFault`, `Every`, `Task.Stop` | a fault or a task is added or taken away, and nothing of it happens; an error comes at once | | as in every twin |
| `SetCPUState`, `ChangeProject` | at once, with the event | stay as they are | as in every twin |
| `SimulateRestart` | at once: retentive values that a client wrote stay, and the others have their start values. The clock stands after it too | | the clock begins again at once, without another `Start` |
| Events, `Flush` | events have the time zero | `ClockStarted`, before every other event of the running clock. It and the faults that begin at `0s` have the time zero | as in every twin |
| `Start` | | | `ErrStarted`, and nothing changes |
| `Close` | no step has run, and nothing is left | | as in every twin |

- **It starts once.** Of several calls, also at the same time, one returns nil and the others `ErrStarted`. A program that gets nil knows that the time zero was in this call.
- **The time zero is inside `Start`:** the moment at which the clock begins to run, when all is in place, and not exactly the one at which `Start` returns. The scheduler of Go can delay the return, and also the first signals and steps, which run on another goroutine. The faults from `0s` begin while it stands, the CPU state first and then in the order of the file, so what that takes is no time of the scenario. `New` and a simulated restart do the same. Whether a fault happens to a request is decided when the request arrives: one that arrived before `Start` has no fault, and can still get values of after it. A machine that stalls just before `Start` returns, or after it, takes that time from the scenario: nothing in this package can prevent it. So a fault that a test needs should wait for a request (`times`, and no `until`), and not be there for a short time only.
- `Start` returns `ErrOptions` without the option, since that clock has run since `New`. After `Close`, also while `Close` still waits, it returns `ErrClosed` in every twin. It waits for nothing, so it has no context.
- The function of `Do`, `Options.Events` and a hook of `Options.Server` may call it. When the function of `Do` does, what it sets is applied when it returns, and then the first steps come. The clock runs also when that function fails.
- `New` returns `ErrOptions` for `WaitForStart` with `Simulated`: there the clock stands until the first `Advance`. A fault from `0s` is there from `New` on then, and counts requests.

### Scenarios

```json
{
  "version": 1,
  "cycle": "100ms",
  "values": {"Press.Name": "Press 1", "Press.Limits.High": 80},
  "signals": [
    {"symbol": "Press.Temperature", "form": "sine", "min": 20, "max": 60, "period": "30s"},
    {"symbol": "Press.State", "form": "steps", "points": [{"at": "0s", "value": 1}, {"at": "5s", "value": 3}], "repeat": "60s"}
  ]
}
```

`values` are start values that go over those of the project, also after a simulated restart and with another project. Each signal is set in every cycle, over what a client wrote; the usual cycle is 100 ms and the shortest 1 ms. Its value depends on the time alone.

| Form | Fields | Value |
|---|---|---|
| `constant` | `value` | That |
| `steps` | `points` with `at` and `value`; `repeat`, a time, can be left out | That of the last point. The first is at `0s` |
| `ramp` | `from`, `to`, `over`; `repeat`, true or false, can be left out | In a line, then `to`, or from the start again |
| `sine` | `min`, `max`, `period` | From the middle upwards |
| `toggle` | `every` | `FALSE` and `TRUE` in turn; for a `Bool` |
| `counter` | `from`, `to`, `step`, `every` | `step` more or less each time, as far as `to`, then `from` again. See below |
| `noise` | `min`, `max`, `every`, `seed` | Another one each time, SplitMix64 |

- **Values:** true or false, a number, a text; `"1.5s"` for a time or a time of day; `"2026-01-31T08:00:00Z"` for a date, where Z is the clock of the controller, which has no zone.
- **A number for a `Real` or an `LReal`** without a point and an exponent has to be exact: 16777217 is refused for a `Real`, and 9007199254740993 for an `LReal`, because the types do not have them. With a point or an exponent, as in `0.1` or `1.6777217e7`, the nearest value is taken.
- **Mistakes are found before anything runs.** `ParseScenario` refuses a field that it does not know, one that is there twice, one that is missing, and numbers that do not fit each other. `New` refuses a name that the project does not have, a second signal for one place, and a value that the type does not have: `ErrScenario` with the line, or with the number of the signal.
- **The numbers of a ramp, a sine, a counter and noise** are rounded for a type with whole ones, a half away from zero. Both ends are compared with the range of the type at the start, and no value is ever beyond them, so nothing overflows later. Whole numbers of 2^53 and more are refused in these forms, because a `float64` does not have them all. For a `Real` or an `LReal` these numbers are the nearest value. A constant and a point have to fit as the entry before says.
- **A counter reaches `to`** when the decimal numbers of the file lead there: from 0 to 0.3 by 0.1 ends at 0.3, though 0.3 / 0.1 is less than 3 as `float64`. A `step` that does not divide the way stops before `to`. The values between are `from` + n * `step` as `float64`. A number of a counter has at most 1000 digits.
- **Each number is the same on every processor** that was compared: arm64, amd64 and 386. [TESTING.md](TESTING.md#simulated-controller) says what the tests notice.
- The format is that of go-ads where the thing is the same. `methods` of that format is refused, because S7comm has none. `persistent` is refused too: which values are retentive is in the project. Two results can differ from go-ads: the last bit of an `LReal` in a `sine`, and a `counter` with a fraction in its `step`, which go-ads counts with `float64`, so that it can end one step before `to` there.

### Faults

```go
err := t.SetFault(twin.Fault{Name: "lost", Kind: twin.FaultLoseAnswer,
	Symbols: []string{"Pump.Speed"}, Operations: []server.Operation{server.OperationWrite}, After: 2, Times: 1})
```

The third write of `Pump.Speed` on each connection is done, and its answer never comes. In a scenario:

```json
"faults": [
  {"name": "lost", "kind": "lose answer", "symbols": ["Pump.Speed"], "operations": ["write"], "after": 2, "times": 1},
  {"name": "not now", "kind": "refuse", "code": "0x03", "areas": ["DB"], "from": "20s", "until": "30s"},
  {"name": "power", "kind": "restart", "from": "5m"}
]
```

| Kind | In a scenario | What happens |
|---|---|---|
| `FaultRefuse` | `refuse`, with `code` | The items get this return code and nothing is done with them. The other items of the request are served |
| `FaultDelay` | `delay`, with `delay` | The request is served at once, and the answer comes later, in real time also with a simulated clock. The next requests of the connection wait |
| `FaultSilence` | `silence` | Nothing is done, and no answer comes. The connection stays |
| `FaultLoseAnswer` | `lose answer` | The request is served, and no answer comes. The connection stays |
| `FaultDisconnect` | `disconnect` | Nothing is done, and the connection ends |
| `FaultCutAnswer` | `cut answer` | The request is served, and the connection ends in the middle of the answer |
| `FaultUnreachable` | `unreachable` | Every connection ends, and each new one at once, until the fault ends. The listener goes on, so a client gets a TCP connection that is closed, and not one that is refused |
| `FaultRestart` | `restart` | [A simulated restart](#a-simulated-restart) |
| `FaultStopState` | `stop` | The CPU state shown is STOP until the fault ends, and [nothing else](#stop-and-run) |
| `FaultProject` | | [Another project](#another-project), once |

- **Which requests:** `Symbols` are names of values and of data blocks, `Areas` whole areas, `Operations` read, write and other. An area that the twin does not have is one too: a client that asks for it gets the fault in place of `0x0A`. A request fits when an item has a bit of one of them. Without all of them it is every request.
- **When:** from `From` until `Until`, on the clock of the twin; zero is from now on, and without an end. `After` requests that fit go by first, and then it happens to `Times` of them. Both are counted for each connection, so that one client changes nothing for another. A client that connects again begins at zero.
- **A time in the past,** with `SetFault`: a fault whose `From` is over begins now. When `Until` is over too, or when it is a restart or another project that no request brings, it does not come before the clock is at `From` again, after a simulated restart. There is no event for that, and `FaultCount` stays 0. In real time the clock goes on while your program calls: set a short fault in a scenario or before [`Start`](#a-start-of-its-own), and it is never in the past. When the machine stalls it comes late, with both events, and can be over before a client sends a request.
- **The first six happen to requests,** and the others to the controller, at the time `From`. With `Symbols`, `Areas`, `Operations`, `After` or `Times` a request brings those instead, once. A restart and `unreachable` end the connection of that request without doing what it asked for.
- **Of several faults for one request** the one that was set first happens, and the others do not count that request.
- **A test can check that it came:** `FaultCount` and `EndFault` return how often, and the events are `FaultBegan`, `FaultHappened` and `FaultEnded`.
- **A mistake is an `ErrFault`:** a name that the project does not have, a code for something that is not refused, an end before the beginning. In a scenario it is an `ErrScenario`, and comes before anything runs.
- The twin uses `Server().SetFaults` and `Server().SetReachable` for this. Do not call them.

### A simulated restart

`SimulateRestart` is a model of this package and was not compared with a CPU. All of this is one moment:

- every connection ends;
- values that the project declares as retentive stay, bit by bit. All others have their start values again, with those of the scenario. `RETAIN` and `NON_RETAIN` of a data block or a `VAR` section say it in a source file, and `Remanence` in XML. Where the export does not say it, the value is not retentive, and `Report().Assumed` has the data block;
- markers, timers and counters are zero, but for those that `Options.Retentive` names. That is in the hardware configuration, which is not in the exports;
- the clock is at zero. Signals, tasks and the times of faults begin again;
- the CPU state is RUN, a step that runs is ended and applies nothing, and tasks that failed run again, but none that `Task.Stop` stopped. This is a choice of the package.

Not modelled: the kinds of restart that the families have, a memory reset, a download, the size of the retentive memory, and what a loss of power does to a write that is under way.

### Another project

`ChangeProject` replaces the project at one moment, while clients are connected. The connections stay, and nothing tells a client. So it is a test for the comparison of lengths and layout markers in [generated code](#writes-from-generated-code).

- **No value is carried over, also no retentive one.** Every value is a start value of the other project, with those of the scenario. What a real controller keeps in a download is not in an export.
- **Whole or nothing.** A project that `New` would refuse is refused with the same error, and the old one stays. The manifest has to be for the same family.
- **A request has the old project or the new one,** with all its items.
- **Names that the other project does not have,** or with a type that does not fit, do nothing: those of signals, values and faults. `Report().Missing` has them, and there is an event `NamesMissing`. A later project can have them again.
- The clock, the tasks and the faults go on. A step that runs applies nothing, and is no failure; a function of `Do` gets `ErrReplaced`. A task that uses a name that is gone fails at its next step.

Between the comparison and the write of generated code there is a moment, and a project that changes in it gets the write. ADR 0004 says so, and `TestGeneratedWritesWithFaults` shows it.

### Stop and Run

`SetCPUState` changes the answer to a client that asks for the CPU state, and nothing else. What a CPU in STOP does with a read or a write is not recorded here. **The tasks and the signals go on, and so does the clock**; in go-ads they stop. To stop a task, use `Task.Stop`. For a family that is not recorded telling its state the error is `ErrOptions`, unless `Options.CPUState` is set.

### Events

`Options.Events` gets what happens in the twin, one event at a time, in order, on a goroutine of its own.

- **Nothing waits for it**, not `Advance` and no step. When it is slow, `Limits.Events` events wait; more are dropped. **The last `TaskFailed` of each task is never dropped:** it waits over the limit, and when an earlier one of that task waits too, it takes the place of the last of those, which counts as dropped. So no more than `Limits.Events` and one for each task wait. The number of an event counts all of them, so a gap shows what was dropped, and `EventsDropped` how many.
- It may call every method of the twin. `Flush` returns `ErrBusy` there, since it would wait for itself, and in a step, because this function can wait for the step in `Advance` or `Do`. `Close` does not wait for the function that calls it.
- A panic or `runtime.Goexit` in it ends that call only; the next event comes.
- A test that compares events calls `Flush` after `Advance`.
- A later version can have more kinds of events. Pass over one that you do not know.
- `ClockStarted` is [`Start`](#a-start-of-its-own). Events with a lower number were before it.
- After `Close` nothing happens any more. Events that waited are still delivered.

### Limits

`Options.Limits`; more is an `ErrLimit`:

| Limit | Default |
|---|---|
| `Blocks`: data blocks of the project | 10,000 |
| `BlockBytes`: all data blocks together, checked before there is memory for one | 16 MiB |
| `AreaBytes`: I, Q, M, T and C together | 1 MiB |
| `Unused`: start values that are not understood | 100,000 |
| `ReportBytes`: the names, paths and texts of the report or of an `IncompleteError` | 64 MiB |
| `Tasks`: with one for the signals of a scenario. As many functions of `Do` that have not returned are permitted apart from them | 1000 |
| `Values`: that one step sets; also the signals of a scenario | 100,000 |
| `Bytes`: of the values that one step sets | 16 MiB |
| `ScenarioBytes`: the values of a scenario as the controller has them, with every point | 16 MiB |
| `Steps`: due in one call of `Advance`; each signal counts as one in each cycle | 10,000,000 |
| `Events`: that wait for `Options.Events` | 1024 |
| `Faults`: that are set, whether they are there now or not | 1000 |
| `FaultNames`: symbols, areas and operations of all faults together. Each request can be compared with all of them | 1000 |
| `Projects`: of faults that bring another project and have not come | 10 |

`ParseScenario` has its own `ScenarioLimits`: `Size` 1 MiB, `Values` 10,000, `Signals` 10,000, `Points` 50,000, `Faults` 1000, `Names` 1000. How deep a file can be is not a number to set: the format has four levels, and a fifth is an error where it begins.

A call of `Advance` with more steps than `Limits.Steps` is refused before the clock moves. Faults count too: one that begins or ends as one step, and a simulated restart or another project as one for each KiB of its values, each task and each fault. When it is these that are too many, the call ends at the time where it is. A million steps took about one second on a notebook with one task, and four with 1000 tasks. `ctx` ends a call earlier.

What it cannot do, and what is not known: [LIMITATIONS.md](LIMITATIONS.md#simulated-controller).

## Related docs

- [ERRORS.md](ERRORS.md) — error and result semantics
- [RELEASE.md](RELEASE.md) — changelog
- [README.md](README.md) — overview and quickstart
