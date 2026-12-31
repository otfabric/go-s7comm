# S7comm protocol introduction

For readers who do not know S7comm yet. It explains the words and the shape
of the protocol that the other documents of `go-s7comm` assume.

## What it is

S7comm is the protocol with which engineering tools, operator panels and
other programs talk to Siemens SIMATIC S7 controllers (PLCs). It reads and
writes the memory of the PLC, reports its identity and lists its program
blocks.

It is **proprietary**. Siemens has not published a specification; what is
known comes from observing traffic, from Wireshark's dissector and from open
libraries such as Snap7.

| Controller | S7comm |
|---|---|
| S7-300, S7-400 | the native protocol |
| S7-1200, S7-1500 | only for basic reading and writing, after "PUT/GET" access is allowed in the project |

The newer controllers use a different protocol for everything else, S7comm-plus,
which this library does not speak. The separate module [plus](plus/README.md)
opens sessions of it over TLS and reads in them, and does not write.

`go-s7comm` is a client, with a small server for tests;
[LIMITATIONS.md](LIMITATIONS.md) lists what it does not do.

## Roles and data model

The **client** is the panel, the program or the gateway. The **server** is
the PLC. The client asks, the PLC answers.

A PLC keeps its data in **memory areas**. An address names the area, the
size and the place, counted in octets:

| Area | Example | Meaning |
|---|---|---|
| Data block | `DB10.DBW4` | the 16-bit word at octet 4 of data block 10 |
| Data block | `DB10.DBX4.3` | bit 3 of octet 4 |
| Inputs | `I0.0`, in German `E0.0` | the image of the physical inputs |
| Outputs | `Q0.0`, in German `A0.0` | the image of the outputs |
| Markers | `M10.0`, `MD20` | internal memory |

`B`, `W` and `D` stand for 8, 16 and 32 bits. The PLC sends octets without a
type: whether `DB10.DBD8` is a floating-point number or an integer is known
only to the PLC's program.

## On the wire

```text
TCP port 102
  └─ TPKT          packet boundaries
       └─ COTP          connection; the TSAP holds rack and slot
            └─ S7comm        header (32 ...), parameters, data
```

| Layer | Role | Package |
|---|---|---|
| TPKT, COTP | framing and connection | [go-cotp](https://github.com/otfabric/go-cotp), [go-tpkt](https://github.com/otfabric/go-tpkt) |
| S7comm | encoding of the messages | `wire` |
| Use | client, test server | `client`, `server` |
| Values | areas, addresses, number formats | `model`, `model/codec` |

A PLC is a rack with modules, so the client says which **rack** and **slot**
the CPU is in: commonly slot 2 for an S7-300 and slot 1 for an S7-1200 or
S7-1500. Numbers are sent with the most significant octet first.

## A typical exchange

```mermaid
sequenceDiagram
    participant C as Client
    participant P as PLC
    C->>P: TCP connect to port 102
    C->>P: COTP connection request (rack 0, slot 1)
    P-->>C: COTP connection confirm
    C->>P: Setup Communication: PDU size 480
    P-->>C: PDU size 240
    C->>P: Read Var: DB10, from octet 4, 8 octets
    P-->>C: data, or an error for this item
    C->>P: Write Var: DB10.DBW4
    P-->>C: done
```

- The **PDU size** agreed at the start limits every message. Longer reads are
  split into several requests.
- A PLC that refuses says so for each item: for example that the address does
  not exist, or that access is not allowed.
- On an S7-1200 or S7-1500 only data blocks without **optimised access** can
  be read this way.

## Terms

| Term | Meaning |
|---|---|
| CPU | the controller module of the PLC |
| Rack, slot | the place of the CPU |
| TSAP | the address in the COTP connection that carries rack and slot |
| DB | data block: a numbered area of memory defined by the program |
| PDU size | the largest message, agreed at the start |
| Job, Ack-Data, Userdata | the message types: request, answer, and extended functions |
| SZL, SSL | system status list: identity and diagnosis of the CPU |
| OB, FC, FB | organisation block, function, function block: parts of the program |
| PUT/GET | Siemens' name for reading and writing from outside |
| TIA Portal, STEP 7 | the engineering software |

## Security

S7comm has none worth the name: nothing is encrypted, and whoever reaches port
102 of an open controller can read and write its memory. A protection level
with a password can limit access, but it travels almost in the clear. The
S7-1500, and the S7-1200 since firmware 4, refuse to read or write data this
way until PUT/GET is allowed; allow it only when you need it, and keep port
102 inside a protected network. [SECURITY.md](SECURITY.md) describes what this
library checks.

## What to read next

- [README.md](README.md): install and quick start
- [LIMITATIONS.md](LIMITATIONS.md): what is not implemented
- [go-cotp's introduction](https://github.com/otfabric/go-cotp/blob/main/PROTOCOL.md): the layer below
- [Wireshark's page on S7comm](https://wiki.wireshark.org/S7comm), since there
  is no public specification
