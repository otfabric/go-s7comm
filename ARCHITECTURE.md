# Architecture

How go-s7comm is structured. Public API: [API.md](API.md). Scope: [LIMITATIONS.md](LIMITATIONS.md).

## Layers

The arrows follow the import graph (`go list -f '{{.Imports}}' ./...`).

```text
             client  (sessions, read/write, SZL, blocks, discover, probe, compare)
             /    \
            v      v
         wire    model  (areas, addresses, device info, enums)
            \        \
             \        v
              \      model/codec  (big-endian value conversion)
               v
             go-cotp  (TP0 TSDUs; also imported directly by client)
               |
               v
             go-tpkt  (TPKT framing; a dependency of go-cotp only)
```

`server` (the in-memory test server) imports `wire` and go-cotp, like `client`, and nothing else of this module.

- **`client`** owns the connection: TCP dial (by the `WithDialer` function when one is set; the scan helpers `Discover`, `ProbeRackSlots` and `CompareRead` take their own: `WithDiscoverDialer`, `RackSlotProbeRequest.Dialer`, `CompareReadRequest.Dialer`), COTP connect through go-cotp, S7 setup communication, and every request/response exchange.
- **`wire`** encodes and parses S7 PDUs and TSAPs. It performs no I/O. It is strict on framing and declared lengths and leaves semantic interpretation to `client` and `model` ([wire/doc.go](wire/doc.go)).
- **`model`** holds transport-agnostic value types. `model/codec` is its only module dependency.
- **`server`** accepts COTP connections through go-cotp and answers jobs with the `wire` server codec from memory it holds. It does not import `client`.
- **`internal/capture`** reads the recorded captures in `testdata/captures` for the tests of `wire`, `client` and `server`; no library package imports it.
- **`interop`** carries the build tag `interop` and is excluded from normal builds. It uses `client`, `model` and `wire` through their public API.

The root package holds documentation only. Applications import the subpackages.

## Concurrency and ownership

A `Client` owns one `*cotp.Conn`. Its options do not change after `New`.

- `reqLock` serialises the calls, operations and `Connect`, so one request/response exchange runs at a time on a client. It is a lock whose wait ends with the caller's context or with `Close`: a call that waits for its turn returns its context's error, or `ErrClosed`, and sends nothing. A `Dialer` is called with it held; a `Logger` is called after the call has given it back. As a result `RangeProbeRequest.Parallelism` gives no wire-level concurrency.
- `mu` guards the session fields (`conn`, rack, slot, TSAPs, PDU size) for readers such as `ConnectionInfo` and `PDUSize`, and the Close state: a count of the calls of `Close`, a channel the next `Close` closes (it wakes the calls waiting for their turn) and the cancel function of the `Connect` or the pause of `WithRateLimit` in flight. A call takes `reqLock` first and `mu` inside it, never the other way round.
- `Close` takes `mu` only, so it never waits for a call, and may be called from a `Logger` or a `Dialer`. It counts itself, cancels the context of a `Connect` or a pause of `WithRateLimit` in flight, and closes the connection, which ends a read or write in flight (go-cotp's `Close` is safe concurrently with them). A call records the count when it starts; one that finds it changed returns `ErrClosed` before it sends, after a failed exchange, and before `Connect` installs its session, so a `Connect` that Close ended leaves no session.
- `WithRequestTimeout` derives a context for each exchange in `sendReceive` from the call's context, so the earlier deadline wins; go-cotp applies it to the read and the write of that exchange.
- A repeated `Connect` replaces the session only after the new handshake succeeds.
- An exchange that is given up after its request was sent (its context ended, or the transport failed) closes the connection and clears the session fields under `mu`. Answers are matched to requests by their order on the connection and checked by PDU reference, so a connection with an answer still to come is not used again.

A `Client` starts no goroutine of its own. Goroutines exist only in the multi-target functions, and each of these waits for its workers before returning:

| Function | Goroutines | Bound |
|---|---|---|
| `Discover` | worker pool over a job channel, one CIDR producer, one closer | `WithDiscoverParallel` |
| `ProbeRackSlots` | one per candidate | semaphore of `Parallelism` |
| `CompareRead` | one per candidate, each with its own `Client` | semaphore of `Parallelism` (default 1) |

Context behaviour, including why cancelling during I/O aborts the session, is in [ERRORS.md](ERRORS.md#context-reconnect-and-concurrency).

A `server.Server` runs one goroutine per accepted connection, plus the caller's `Serve`, plus, from the first connection closed on accept, one goroutine that reports such refusals: `Serve` counts each and wakes it through a one-slot channel, and it reports those counted since its previous report as one `ConnectionEvent` (`Count`) and one Warn line, so the accept loop runs no application code; `Close` stops it and waits for it unless it is in the `Logger` or `OnConnection` (`server/refusals.go`). A connection is counted first among those in their COTP handshake (as many as `MaxConnections`, at least 4, at most `MaxHandshakesPerSource` of them from one source, an IPv4 address or an IPv6 /64, by default an eighth of them and at least 1; past either bound it is closed on accept). It holds that place for at most `HandshakeTimeout`: at the deadline, or at `Close`, a `context.AfterFunc` of the handshake's context closes a connection still in its handshake and gives its place back, even while `Admit` runs; the goroutine lingers until `Admit` returns, keeps its source's share, and what `Admit` returns then refuses. As many goroutines may linger as there are places; while all linger, a connection at its deadline keeps its place until its goroutine returns, and takes one of `MaxConnections` only once `Admit` allowed it, inside go-cotp's `OnConnect`, before the connection confirm; so at most `MaxConnections` plus that bound of goroutines serve connections. One `sync.RWMutex` guards every area: a Read Var job holds it for reading, a Write Var job for writing, so a multi-item job is one step. With `Config.OnWrite` set, a Write Var job resolves each item under the read lock, asks `OnWrite` with no lock held, and applies an accepted item under the write lock before asking about the next: such a job is not one step. A Read Var job resolves its items under the read lock, asks `Config.CheckRead` and reports its facts with no lock held, and copies the bytes of the allowed items under the read lock again, as one step; areas are only added and never change size, so a resolved item stays valid. The facts of a Write Var job without `OnWrite` are reported after the write lock is released. No application code (hooks, observers, the logger on a panic) runs while the lock is held, and none runs while the server's own mutex is held: `Close` collects the listeners and connections under it and closes them, which may be the application's, after releasing it. `Close` ends the context `Admit`, `CheckReadContext` and `OnWrite` run with before it waits. `Config.Admit` runs inside go-cotp's `OnConnect`, on the connection's goroutine, with a context bounded by `HandshakeTimeout` and ended by `Close`. The hooks and the observers (`OnConnection`, `OnRequest`) are called synchronously; a panic in them is recovered at the call, and a `runtime.Goexit` runs the connection goroutine's deferred cleanup, which releases the connection and reports it (`server/security.go`). `Close` closes listeners and connections and waits until no connection goroutine runs library code (`server/accounting.go`). Each connection goroutine is counted live under the lock that registers it, so `Close` also counts one whose goroutine has not started yet, and busy while it runs library code; every call of application code on it (`Admit`, the hooks, the observers, the application's `Logger` through a wrapping `slog.Handler`) takes it out of busy for the call. Once its connection is closed, library code on a connection goroutine does not block, so the wait is bounded. A goroutine still inside application code is abandoned: `AbandonedCallbacks` counts it until it ends, and what that code returns refuses (see SECURITY.md). A closed server does not serve again, so abandoned goroutines are never counted against a new generation.

## Application code

Every place where this module runs code the application supplies, with the contract of otfabric/engineering policy 1.8 (CONC-R01, CONC-R02, requirement 9). No such code runs under a lock of this module, except where the row says so. The tests of each row are in [TESTING.md](TESTING.md#callback-isolation-c1-to-c12).

| Code | Category, execution model and goroutine | Calls overlap | May call | Context and deadline | Capacity exhausted | What `Close` waits for, what it abandons |
|---|---|---|---|---|---|---|
| client `Dialer` (`WithDialer`) | transport extension; synchronous, on the goroutine that called `Connect`, while that `Connect` holds the client's call turn | no: one `Connect` at a time per client | `ConnectionInfo`, `PDUSize`, `Close`; an operation or `Connect` of its own client waits for its turn until its context ends or `Close` | `Connect`'s, bounded by `WithTimeout` | n/a: the caller's own call | `Close` does not wait: it cancels the context and ends every call waiting for the turn; the `Dialer` runs on the caller's goroutine, so nothing is left behind |
| the connection the `Dialer` returned (`Read`, `Write`, `Close`, deadlines) | transport extension; through go-cotp, on the goroutine of the call that uses the session; its `Close` with no lock of the client held | no: calls are serialised by the turn | none of its client | the call's, and `WithRequestTimeout` | n/a | `Close` closes it; a blocked `Read` or `Write` ends then, as `net.Conn` promises |
| client `Logger` (`WithLogger`) | observational; synchronous, on the caller's goroutine, after the call gave its turn back | yes, across calls | any method of its client | none | n/a | `Close` does not wait for it |
| scan-helper dialers (`WithDiscoverDialer`, `RackSlotProbeRequest.Dialer`, `CompareReadRequest.Dialer`) and their connections | transport extension; on the helper's worker goroutines, at most its parallelism at once | yes, up to that parallelism | anything; the clients they serve are the helper's own | the attempt's timeout | a worker held by a dialer that ignores its context holds the helper's call, which returns once every worker returned | n/a: the helper returns only after its workers. A panic or `runtime.Goexit` fails that candidate only (`client/scan_contain.go`) |
| server `Admit` | authorization; synchronous, on the connection's goroutine, inside go-cotp's `OnConnect`; holds a place among the connections in their handshake | yes, across connections | `Read`, `Write`, `Close` | `HandshakeTimeout`, ended by `Close` | at most the places for handshakes run it at once; beyond them connections are closed on accept; at its deadline the place is given back and the goroutine lingers (bounded as `Config.HandshakeTimeout` says) | not waited for: abandoned, counted by `AbandonedCallbacks`; an allow after its context ended refuses |
| server `CheckRead`, `CheckReadContext` | authorization; synchronous, on the connection's goroutine, no lock held | yes, across connections; one at a time per connection | `Read`, `Write`, `Close` | `CheckReadContext`: ended by `Close`; the client waits for the job's answer | one per admitted connection: `MaxConnections` bounds them; past it a client is refused (COTP reason 1) | not waited for: abandoned and counted; an allow after `Close` refuses, and no further item is asked |
| server `OnWrite` | authorization and data provider; synchronous, on the connection's goroutine, no lock held | as `CheckRead` | `Read`, `Write`, `Close` | ended by `Close` | as `CheckRead` | as `CheckRead`; nothing is applied after `Close` |
| server `OnRequest`, `OnConnection` (a connection's facts) | observational; synchronous, on the connection's goroutine, no lock held; recovered | as `CheckRead` | `Read`, `Write`, `Close` | none; must return at once | as `CheckRead` | not waited for: abandoned and counted; its return changes nothing |
| server `OnConnection` and `Logger` for connections closed on accept | observational; one reporter goroutine of the server, fed through a one-slot channel and counters, never the accept loop | no: one reporter | `Read`, `Write`, `Close` | none | refusals are counted (`HandshakeRefusals`) and reported together once the reporter returns | not waited for while in application code: counted by `AbandonedCallbacks`; nothing is reported after `Close` |
| server `Logger` (`Config.Logger`) on a connection | observational; synchronous, on the connection's goroutine, through a handler that accounts it and recovers a panic (the record is dropped) | yes, across connections | any method of the server | the record's | as `CheckRead` | not waited for: abandoned and counted |
| the server's listener and connections, when the application supplies them (`Serve`) | transport extension; `Accept` on the goroutine of `Serve`, `Read` and `Write` on the connection's, `Close` from `Close` or the connection's goroutine with no lock held | per connection | none of the server | `IdleTimeout`, `HandshakeTimeout` | as `CheckRead` | `Close` closes them; a blocked `Read` or `Write` ends then, as `net.Conn` promises |

Abandoned execution across restarts: none. A client reconnects with `Connect` on the caller's goroutine and keeps no executor or budget; a closed `Server` does not serve again, so `AbandonedCallbacks` can only fall after `Close`.

## Platform backends

There are none: the module is pure Go with no build-constrained I/O code. Sockets come from the standard library through go-cotp.
