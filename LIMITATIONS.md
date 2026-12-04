# Limitations

What go-s7comm does not do, or does only partly. API behaviour is in [API.md](API.md) and [ERRORS.md](ERRORS.md).

## Scope not implemented

- **Classic S7comm only**, with no TLS and no password handling ([SECURITY.md](SECURITY.md)).
- **The server is for tests**: package `server` answers only Setup Communication, Read Var and Write Var on DBs, inputs, outputs, markers, timers and counters, and DBREAD items (read only). It has no PLC program (timers and counters do not run), SZL, blocks, clock, access protection or password; those requests get error `0x8104` (service not implemented). A host that serves other data takes part through `Config.CheckRead` (refuse a read item with a code) and `Config.OnWrite` (accept or refuse a client's write item before it is applied), and decides connections with `Config.Admit`. The hooks run on the connection's goroutine; a hook that panics refuses (an item: `0x01`; a connection: closed), and a hook that stops the server calls `go Close()`, since `Close` waits for it.
- **DBREAD with a refused range**: the recordings hold only successful ranges, so how a CPU marks one refused range is not known; the server refuses the whole item.
- **Timer and counter addresses**: the client sends and the server reads the S7ANY address of a timer or counter as its element number. The recordings address only T0 and C0, which cannot tell a number from another reading; Snap7's server uses another mapping (`Start >> 1`).
- **Block download and PLC start/stop**: `wire` names these function codes, but `client` has no operation for them. Blocks can be listed, inspected and uploaded.
- **`Discover`** is IPv4 only and rejects ranges larger than `/12`.

## Decision points: what has none

The decision points are in [SECURITY.md](SECURITY.md#decision-points-and-facts). These classes of operation have none, and why:

- **Server: Setup Communication.** It grants the smaller of the client's request and `MaxPDUSize`, and of the request and 2 parallel jobs: a bound the configuration sets, with nothing to refuse beyond it. It is reported (`OutcomeSetup`). A client may send jobs before Setup and may send Setup again; the server answers both, as the PDU size then in force allows.
- **Server: every other job and all user data** (PLC control and stop, download, upload, delete block, SZL, block list and info, clock, password and protection level, cyclic data, messages): the server carries none of them out and answers each with `0x8104`, whoever asks. No hook is asked; `OutcomeNotServed` reports them. S7comm-plus is not implemented.
- **Server: the host-side `Read` and `Write`** are the application's own calls, not a peer's.
- **Server: identity.** S7 communication has no authentication the server could verify: the remote address and the TSAPs are all it knows, and the TSAPs are what the client claims. There is no password protection level, so nothing is compared.
- **Server: a write job with `OnWrite` set is not one step.** Each item is asked and applied in order; a later refused item does not undo an earlier one.
- **Client: what a PLC sends.** The client executes nothing a PLC starts; it accepts answers to its own requests only, each checked against its request (reference, type, length, PDU size; [SECURITY.md](SECURITY.md#limits-on-what-a-peer-can-send)).
- **Client: the scan helpers** (`Discover`, `ProbeRackSlots`, `CompareRead`) take no `WithAllowedJobs` table. They send Setup Communication, SZL reads and (`CompareRead`) Read Var; restrict their destinations with their dialers.
- **Lower layer.** go-cotp's selector policy (`LocalSelector`) and its `OnConnect` decision are not offered as such: `Config.Admit` takes their place, on the decoded TSAPs. The class check of go-cotp's default policy is kept before `Admit`.

## Behaviour to plan for

- `WithTimeout` bounds `Connect`, not later reads and writes. `WithRequestTimeout` (default 0: none) bounds each request after `Connect`; without it, a context deadline or cancel, open-session I/O to a peer that stops answering without closing the connection blocks until the transport fails or `Close` ends the call.
- A call whose context ends after its request was sent, and a transport failure during a call, end the session: the client closes the connection, and later calls return `ErrNotConnected` until `Connect` succeeds again ([ERRORS.md](ERRORS.md#context-reconnect-and-concurrency)). There is no automatic reconnect.
- `Close` ends the call in flight on the client, and a call waiting for its turn, with `ErrClosed`; it does not wait for them. A call in a pause of `WithRateLimit` returns at once too, and sends nothing more.
- A `Logger` or `Dialer` may call `ConnectionInfo`, `PDUSize` and `Close` of the client it is set on, and must not call an operation or `Connect` of it: it runs while the client's turn is held by the call that invokes it, so such a call waits for that call and returns only when its own context ends.
- `ReadMulti` and `WriteMulti` put at most 20 items in one request, the limit of Snap7's multi-variable calls, even when the negotiated PDU has room for more. No recording or interop run of this module shows how many items a CPU takes in one job.
- Protocol operations are serialised per client; `RangeProbeRequest.Parallelism` gives no wire-level concurrency.
- The server counts the connections in their handshake per source: an IPv4 address, or an IPv6 /64 (link-local clients of one link share fe80::/64). One source has at most `MaxHandshakesPerSource` of the places, by default an eighth of them (at least 1): with the default 32 places, 4, so it takes 8 distinct sources (8 IPv4 addresses or 8 /64s) to fill the places, for one `HandshakeTimeout` at a time, renewed by reconnecting. Raising `MaxHandshakesPerSource` lowers that number. A client that opens more connections at once than its share (a test harness on loopback, many clients behind one NAT address or one /64) sees the extra ones closed on accept; it retries or sets `MaxHandshakesPerSource`. Bind the server to loopback or an isolated network as [SECURITY.md](SECURITY.md) says. An `Admit` that does not return holds its connection's place for at most `HandshakeTimeout`; its goroutine lingers until `Admit` returns, keeps its source's share, and `Close` still waits for it.

## Verification

- Independently verified against: the native Snap7 and pure-Python servers of [snap7-interop](https://github.com/otfabric/snap7-interop) v0.6.1, pinned by digest in the Makefile. See [README.md](README.md#interop-tests).
- The server's codes are the Siemens ones (STEP 7 V20, *Use of FETCH/WRITE*, and Wireshark's s7comm dissector); they are compared with recorded answers of real CPUs ([testdata/captures](testdata/captures/README.md)): byte for byte the same for every recorded Setup Communication, Read Var and Write Var job: 26 setups, 3,411 reads (DBs, inputs, outputs, markers, timers, counters and the S7-400's DBREAD items) and 2,081 writes, including the refused timer and counter writes. Besides this module's client, one other client runs against it: snap7-interop's own probe (which does not use go-s7comm), in that harness's Own stack workflow, every canonical fixture next to both reference servers. One step differs on purpose: the server answers a write to a read-only area with `0x03` (object access is not allowed, which the probe reports as `write-protected`), where the `read-only-reject` fixture expects the `0x0A` that both Snap7-based references send. snap7-interop classifies it as an intentional difference (`tests/known-differences.tsv`, [COMPATIBILITY.md](https://github.com/otfabric/snap7-interop/blob/main/docs/COMPATIBILITY.md#write-to-a-read-only-area-0x03-and-0x0a)). A recorded CPU 315-2 PN/DP refuses writes to existing timers and counters with `0x03` and answers `0x0A` for a DB that does not exist; no capture holds a write to a write-protected DB ([snap7-interop#19](https://github.com/otfabric/snap7-interop/issues/19)), and the server keeps `0x03`. No third-party S7 client (Snap7, python-snap7, a Siemens HMI) has been run against it.
- The client's SZL, block and upload requests are byte for byte those of Snap7 and TIA Portal V13, and it decodes the recorded answers of a CPU 315-2 PN/DP and an IM151-8 PN/DP CPU ([INTEROPERABILITY.md](INTEROPERABILITY.md#recorded-traffic-of-real-cpus)). Only the requests and CPUs in the captures are covered.
- Not verified: this repository holds no test against a live PLC. Behaviour on other CPUs, firmware or configurations may differ.
- Certification: none.
