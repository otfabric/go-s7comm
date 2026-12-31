# Observability: otfabric/go-s7comm

Logging for the S7 client. There is **no** metrics callback surface today;
absence is intentional unless a concrete consumer needs one.

## Logging (silent by default)

`WithLogger` is optional. When unset (nil), the client does not log.

```go
type Logger interface {
    Debug(msg string, args ...interface{})
    Info(msg string, args ...interface{})
    Error(msg string, args ...interface{})
}
```

- **Style** — printf-style: `msg` is a format string; `args` are for `fmt.Sprintf`
  (e.g. `Error("Connect failed: %v", err)`).
- **Cost** — callbacks run **synchronously** on the goroutine of the call
  that logs (a failed Connect, the upload cleanup), after that call has given
  the client's turn back, and before it returns. Keep implementations
  non-blocking: a blocking one delays that call, not the other calls of the
  client. A callback may call any method of the client, `Close` and its
  operations included. A callback that does not return normally is not
  recovered by the client: the unwinding reaches the caller of the call.
- **Adapter** — `client.NewSlogLogger(handler)` wraps any `slog.Handler`.
  `NewSlogLogger(nil)` is a no-op logger.

```go
logger := client.NewSlogLogger(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
    Level: slog.LevelDebug,
}))
c := client.New("10.0.0.1", client.WithLogger(logger))
```

See [API.md](API.md) (Client options) for `WithLogger` / `NewSlogLogger`.

## Server logging

`server.Config.Logger` takes a `*slog.Logger`; nil discards everything. Attributes are low-cardinality (`remote`, `conn`, `pduRef`, `function`); memory contents are never logged.

| Level | Event |
|---|---|
| Info | listening (written by the server's reporter goroutine; at most 16 wait for the `Logger`; past that, at `Close`, and once a `Logger` ended that goroutine, a line is dropped and counted by `Server.DroppedLogRecords`); connection open; connection closed (with the reason) |
| Warn | connection refused at a bound of `MaxConnections` (closed on accept at the bound of the connections in their handshake: one line, with `count`, for those closed since the previous line, written off the accept loop; or refused after `Admit` with every admitted place taken); connection dropped on a PDU whose header cannot be read; connection closed because a callback ended its goroutine |
| Error | a hook (`CheckRead`, `OnWrite`) panicked and the item was refused; an observer (`OnConnection`, `OnRequest`) panicked. The `panic` attribute renders the panic value without calling its methods: a string, a bool, a number, or an error of the Go runtime, `errors.New` or `fmt.Errorf` as its text; any other value as its type (`panic value of type *app.Fault`) |
| Debug | failed or refused COTP handshake; setup communication (requested and granted PDU); job or user data not implemented (answered `0x8104`); malformed job |

## Security-relevant facts

Package `server` reports facts as typed values to two optional callbacks of `Config`. Unset, nothing is reported and the request path allocates nothing more (`TestUnsetRequestPathAllocations` pins a Read Var job at 6 allocations and a Write Var job at 4, as at v0.18.0, with go1.27.4; one more for the read under the race detector).

| Callback | Fact | Key | Stage |
|---|---|---|---|
| `OnConnection(ConnectionEvent)` | `ConnRefused`: at the limit (`ErrConnectionLimit`), by `Admit` (`ErrNotAdmitted`), a failed decision (`ErrDecisionFailed`), a failed COTP handshake (its error), a callback that ended the goroutine (`ErrCallbackExited`) | `Peer.Conn` (0 when closed on accept), `Peer.Remote`, the TSAPs when read; `Count`: 1, or for connections closed on accept at the bound of the handshakes the number closed since the previous such event (`Peer` of the last one) | the refusal decided; the disconnect request, when one is due, handed to the transport |
| | `ConnOpened` | `Peer.Conn` | the connection confirm written |
| | `ConnClosed`, with the reason (`ErrServerClosed`, `ErrDisconnected`, `ErrMalformedPDU`, `ErrCallbackExited`, the transport's error) | `Peer.Conn` | the connection is being closed |
| `OnRequest(RequestEvent)` | `OutcomeSetup` (granted `PDUSize`), `OutcomeNotServed` (`0x8104`, with the function code or user data group and subfunction), `OutcomeMalformed` (`0x8104`), `OutcomeTooLarge` (`0x8500`), `OutcomeNoData` (a system status list or block the server does not hold: `0xD402`, `0xD209`, `0xD20E`) | `Conn`, `Seq` (PDUs received on the connection, from 1), `PDURef` (the client's, may repeat) | the answer decided |
| | `OutcomeItemRefused` (the server's own check, with `Code`), `OutcomeItemAllowed`, `OutcomeItemDenied` (the hook's `Code`), `OutcomeItemFailed` (the hook panicked: `0x01`), `OutcomeItemLate` (an allow after `Close`, or not asked after it: `0x01`; reported only while that `Close` has not returned; the same when the application ended the connection meanwhile), `OutcomeItemFault` (the function of `SetFaults` refused it, with `Code`) | `Conn`, `Seq`, `Index` (the item's position); `Item.Conn` and `Item.Seq` are the same, so a hook's own record joins its fact | the item decided; an allowed write is applied right after, a read copied into the answer |

No fact says that an answer reached the client or that a device acted: the server reports the stages it decides. A Read Var or Write Var item with no hook set and no refusal is served without a fact.

- **Delivery.** Synchronously, on the connection's goroutine, with no lock held (the callback may call the server's `Read` and `Write`). The callback must return at once: the connection waits for it. Connections closed on accept at the bound of the handshakes are the exception: `Serve` counts each (`Server.HandshakeRefusals`) and runs no application code for it; one goroutine of the server reports those counted since its previous report as one event with `Count`, and another writes their Warn line the same way. While either is in the application's code (`OnConnection`, the `Logger`), refusals go on being counted and are reported together once it returns, so no refusal is lost from the count and the accept loop never waits for the application. `Close` stops both goroutines (it does not wait for one while it is in application code); refusals after their last report are counted, not reported. The library owns no other queue; an application that forwards facts elsewhere owns its queue and its drop count.
- **Security-event capacity (OBS-R03).** The library owns three delivery mechanisms off a connection's goroutine, and none of them lets ordinary observations take what the facts need:
  - the facts of connections closed on accept at the bound of the handshakes, on a goroutine of their own that runs only `OnConnection` (and, if it panics, the `Logger`'s Error line about the panic). It keeps a counter and a one-slot wake-up, not a queue: memory and goroutines stay constant under a flood of refusals, and the facts are coalesced (`Count`), never dropped. A refusal is reported, or `Close` came first, and every refusal is counted by `Server.HandshakeRefusals` without a consumer. Since v0.27.0, a `Logger` that blocks no longer holds these facts back, because the Warn line has a goroutine of its own;
  - the Warn line of those refusals, on its own goroutine;
  - the Info line about a listener, on a third goroutine, behind a queue of 16 whose drops are counted apart (`Server.DroppedLogRecords`).
  
  Every other fact goes to the callback synchronously, on the goroutine of the connection it is about, so no queue is shared between connections. No protocol-mandated audit or event applies: S7comm defines none. `TestARefusalReporterHeldLeavesTheOtherReporting` holds each consumer in turn while 51 refusals arrive.
- **Nothing after `Close`.** Once a call of `Close` has returned, `OnRequest`, `OnConnection` and the application's `Logger` are not called, with no exception. A connection goroutine that `Close` abandoned in application code may still decide items when that code returns: it refuses them on the wire (`0x01`) and applies nothing, but their facts, and its connection's end, are not reported; each is counted by `Server.ObservationsAfterClose`. Since v0.26.0.
- **It cannot change an outcome.** A panic in a callback is recovered and logged at Error, with the panic value rendered without calling its methods; the server goes on as if it had returned. Its argument is a copy (the TSAP slices too).
- **Configured means active.** The callbacks are fields of `Config`, found by no type assertion: set is in use.
- **Identifiers.** `Peer.Conn` counts the connections of one `Server` from 1 and lives as long as the connection; `Seq` counts its PDUs. Neither is a metric label: they have as many values as connections and PDUs.

The client reports no facts: it decides nothing a PLC starts, and a request its tables refuse is the call's own error (`ErrNotAllowed`).

## Context and cancellation

Cancel and deadline behaviour (a call given up after its request was sent
ends the session), the request timeout (`WithRequestTimeout`) and `Close`
ending the call in flight are documented in
[ERRORS.md](ERRORS.md#context-reconnect-and-concurrency) and the README.
`Session` logs nothing itself: each failed attempt to connect is a failed
`Connect` in the client's log, and `Session.Stats` counts connections and failed
attempts. The client logs nothing when a session ends this way, when a request runs out of
time or when `Close` ends an operation: the call's own error says so. A
`Connect` that fails is logged at Error as before, also one that `Close`
ended (its error matches `ErrClosed`).
