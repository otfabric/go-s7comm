# go-s7comm/plus

Sessions with S7-1200 and S7-1500 CPUs over S7commPlus, in Go. A module of its own beside [go-s7comm](../README.md), which speaks classic S7comm:

```sh
go get github.com/otfabric/go-s7comm/plus
```

**What it does today:** it opens a session over TLS, checks the certificate of the CPU, keeps the session and closes it. It does not browse, read or write. Those are the next slices of [ADR 0002](../docs/adr/0002-s7commplus-profile.md).

**It is experimental.** The API and the behaviour may change in any version, and none is released yet.

**It was never tested with a CPU.** Siemens has published no specification of S7commPlus, and no recording of a TLS session of a CPU is public. Read [what this rests on](#what-this-rests-on) before you use it.

## Use

```go
session, err := plus.Dial(ctx, "192.0.2.10", plus.Config{RootCAs: roots})
if err != nil {
	return err
}
defer session.Close()
fmt.Printf("connected to %q\n", session.Info().Device)
```

`roots` is an `x509.CertPool` with the certificate authority of the TIA Portal project. The whole program is `ExampleDial` in [example_test.go](example_test.go).

`ctx` bounds the opening only. The session then lasts until `Close`, or until the connection is lost: `Done` is closed then, and `Err` says why. A `Close` after that does not replace the reason. A session does not reconnect.

### The certificate

Exactly one of these must be set. Without one, `Dial` fails and sends nothing.

| Field of `Config` | Accepts |
|---|---|
| `RootCAs` | A certificate that this authority issued, that is valid now, and that is for `ServerName`, by default the host given to `Dial` |
| `PinnedSHA256` | The certificates with these SHA-256 digests, whatever their names and dates |
| `InsecureAcceptAnyCertificate` | Every certificate. Whoever is between the program and the CPU can then read and change everything |

A `CertificateError` has the certificate that was refused and its digest. Compare the digest with the certificate in the project before you pin it.

### Which CPUs

According to Siemens ([SSB-898115](https://cert-portal.siemens.com/productcert/html/ssb-898115.html)): S7-1500 with firmware V2.9 or later and S7-1200 with V4.5 or later, with a project of TIA Portal V17 or later that has secure PG/PC and HMI communication.

TLS is the only kind of session here. When it cannot be opened, the program gets an error, and nothing else is tried: no other kind of session, no classic S7comm.

| Error | When |
|---|---|
| `ErrTLSNotOffered` | TLS did not start in this attempt: the CPU refused the request for it, or answered the handshake with something that is not TLS. This does not show why, nor what the CPU supports. Firmware, project and settings may all play a part |
| `ErrSessionKey` | The CPU sent a frame of the form that is protected with a session key. This does not show what else it supports |
| `ErrCertificate`, `CertificateError` | The certificate is not accepted |
| `RefusedError` | The CPU refused a request; it has the return value |
| `ErrDisconnected` | The connection ended, and not by `Close`. In `StageTLS`, a CPU that has TLS switched off is one possible reason |
| `ErrProtocol`, `ErrLimit` | The CPU sent something that cannot be read, or that is too large |
| `ErrConfig` | The configuration cannot be used. Nothing was sent |
| `context.Canceled`, `context.DeadlineExceeded` | The context or `Config.OpenTimeout` ended the opening |

Every error of `Dial` and `Open` but `ErrConfig` comes in an `OpenError`, which has the stage.

## What this rests on

Four classes of evidence, from strong to weak: recorded traffic of a CPU, a test with an implementation that was written elsewhere, the source of such an implementation, and own tests. **There is none of the first class for TLS, and no test with a CPU.**

| What | State |
|---|---|
| Implementation and life of a session | tested |
| Interoperability with a simulator | tested |
| Agreement of the decoders | tested with the cases of a related implementation |
| Interoperability with a Siemens CPU over S7commPlus | **not verified** |

The implementations are not independent of each other. s7commplus-python, s7commplus-go and s7commplus-lean come from one maintainer, and s7commplus-python names S7CommPlusDriver and the Wireshark plugin for S7comm-plus as its references. aleph-us/s7commplus is a port of S7CommPlusDriver. That they agree shows that they read one origin in the same way. It does not show what a CPU does. S7CommPlusDriver and s7commplus-lean say that they reached real CPUs over TLS; this project has only their word for it.

| Part | Rests on |
|---|---|
| COTP selectors, order of the messages | Source of S7CommPlusDriver and the Python family, which agree. The test server accepts it |
| Request to start TLS | The same frame in every source. The test server accepts it |
| Refusal to start TLS | One reply, of a CPU 1214C V4.2.2 without TLS, in the fixtures of s7commplus-lean. The tests here use a reply of the same form |
| TLS inside COTP | Source of both lines; the test server. TLS itself is `crypto/tls`, version 1.3 only, with X25519 and P-256: clients report that CPUs reset a connection that offers other groups |
| Creation of the session | What S7CommPlusDriver sends, without a client name and without a role. The test server accepts it, but does not look at what is in it |
| Reply with the session, values, frames, reassembly | 2,286 cases of the corpus of s7commplus-lean ([provenance](internal/wire/testdata/s7commplus-lean/README.md)); the test server |
| Setup of the session, with the device name left empty | Source of the Python family, which says that CPUs refuse the name and that TIA Portal leaves it out as well. S7CommPlusDriver sends it. The test server accepts it |
| Closing the session | **The sources disagree.** See below |
| System events | Source of both lines. S7CommPlusDriver calls its rule for which of them end a session a guess |

### Not settled

- **The request that deletes the session.** S7CommPlusDriver sends the id of the session, a qualifier and a counter; the Python family sends four zero octets. This module sends the first form, since it names what to delete, as both lines do for a subscription. `Close` waits for the reply, within `Config.CloseTimeout`, logs it, and closes the connection whatever it says. If a CPU does not take the request, the session may keep its place in the CPU until the CPU notices that the connection is gone.
- **Keep-alive.** No source has a message with which a client keeps a session alive. This module uses the keep-alive of TCP (`Config.KeepAlive`), and reads the system events that a CPU sends by itself. Whether a CPU ends a session in which nothing is asked for a long time is not known. If it does, there are two ways: a harmless read at an interval, once there are reads, or what a recording shows TIA Portal or a panel to do.
- **Empty COTP data units.** Several S7 clients skip units without data as a keep-alive. go-cotp refuses them, so one would end the session. No recording with one is known.
- **Values that are refused.** Arrays of numbers of variable length and packed structures are not read. If the reply that opens a session has one, `Dial` fails with `ErrProtocol`.

### Reports and recordings from a CPU

A report is welcome, whatever it says: the order number and firmware, the version of TIA Portal, and the error. Leave out addresses, names and serial numbers.

So is a recorded session, as a fixture for the tests, under these conditions:

- **From a laboratory.** A CPU that controls nothing, with a project made for the recording, and nobody's production data in it. Do not record a plant for this.
- **Authorized.** You may record the device, and whoever owns the recording agrees that it is published under a licence that this repository can use.
- **Sanitized.** What is needed are the S7commPlus messages after TLS was removed, not the network traffic. Take out names, addresses, serial numbers and texts of the project, and say what was changed.
- **Without secrets.** Do not send passwords, password hashes, private keys, certificates with their keys, TLS key logs or session keys, and nothing that is used in production, encrypted or not. Do not record a login. Decrypt on your side, and use a certificate and a project that you throw away afterwards.

Open an issue that describes the recording first, without attaching it. If a secret did get out, replace it: deleting the file does not take it back.

## Limits on what a CPU can send

| What | Limit |
|---|---|
| Message, all fragments together | 64 KiB |
| COTP data unit, reassembled | 32 KiB |
| Objects and structures inside each other | 32 |
| Opening | `Config.OpenTimeout`, 10 s by default |
| Closing | `Config.CloseTimeout`, 2 s by default |

Every length is compared with the octets that are there before it is used. Data that arrives in the clear behind the reply that starts TLS ends the opening.

`Info.Device` and the text of a system event come from the CPU as they are. Quote them before you show them.

## Tests

| Command, in the root of the repository | What |
|---|---|
| `make plus` | Linters, vulnerabilities, tests with the race detector, coverage. Part of `make check` |
| `make fuzz` | Every fuzz target of both modules |
| `make plus-interop` | Against the test server of s7commplus-python v0.11.0, in a container that is built from pinned parts. Needs Docker |

Results: [INTEROPERABILITY.md](../INTEROPERABILITY.md#s7commplus-module-plus).

## Licence

MIT, as go-s7comm. Nothing here is copied from sources under GPL or LGPL; they were read for facts. The decoder cases are from s7commplus-lean, under its [MIT licence](internal/wire/testdata/s7commplus-lean/LICENSE).
