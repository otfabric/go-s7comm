# Validation with physical controllers: plan

**Status: proposed, not approved, nothing executed.** No controller was contacted for this document. Nothing in it may be run before the maintainer has answered [the decisions at the end](#what-the-maintainer-has-to-decide), and then only phase by phase.

It is written for an engineer who has a laboratory with Siemens controllers and does not know this repository. It covers two protocols, which are never mixed:

- **Classic S7comm**, which addresses bytes: the root module and the command `s7commctl`.
- **S7commPlus over TLS**, which addresses names: the module [`plus`](../plus/README.md). It is experimental and only reads.

Facts about Siemens products have a link to Siemens. Where we have no such source, it says **to be determined**.

## What is claimed today, without a controller

No test of this project has ever run against a physical PLC. What stands in for it is listed in [FEATURE-STATUS.md](FEATURE-STATUS.md), [LIMITATIONS.md](../LIMITATIONS.md), [INTEROPERABILITY.md](../INTEROPERABILITY.md) and [plus/README.md](../plus/README.md#what-this-rests-on): own tests, simulators, and recorded traffic of others.

This is the order in which a wrong assumption would hurt a user. The first rows are worth the laboratory most.

| # | Assumption | Rests on | If it is wrong | Cases |
|---|---|---|---|---|
| 1 | Members lie where the rules for standard access say, and start values have the bytes that we compute | 663 offsets in 31 data blocks of [s7-ground-truth](../testdata/project/README.md). Its author says that they matched on four kinds of controller; we have not repeated it | A wrong value without an error, or a write to the wrong place | C-05, C-06 |
| 2 | After a download, the layout marker in the CPU is that of the new project. **Siemens describes cases where it is not** | Nothing was tried. [ADR 0004](adr/0004-writes-from-generated-code.md#when-a-download-keeps-the-old-marker) has what Siemens says, and steps against it | A program that was built before still writes, also a value that is restricted now | L-01 to L-03 |
| 3 | `plus` notices that the program was changed (`plus.ErrStale`) | Own tests and a simulator. [No guarantee](../plus/README.md#when-the-program-of-the-cpu-changes) even if it works | A value of another variable, without an error | P-10 |
| 4 | `plus` decodes each data type | Nine recorded replies of four CPUs. Most types are in none of them, among them Bool, Int, DInt, Real, Time and Date | A wrong value, or `plus.ErrValue` for a good one | P-06 to P-08 |
| 5 | A session of `plus` is deleted at the end | Nothing: the sources [disagree on the request](../plus/README.md#not-settled) | Sessions could stay in the CPU, and use up what HMIs and TIA Portal need | P-03 |
| 6 | A write to a data block that is write-protected is refused with `0x03` | One recorded answer, of an S7-1200 V4.2 | A wrong message for the user. If the write is accepted: a change that the project forbids | W-03 |
| 7 | A value that the project restricts (`ExternalWritable` and the like) | Not known whether a CPU enforces it for PUT. Our generator refuses it by itself | Users rely on a setting that does not hold | W-04 |
| 8 | The CPU tells the length of a data block | Seven data blocks of S7-300 CPUs. Nothing of an S7-400, S7-1200 or S7-1500 | No harm, but generated writes are impossible on that CPU: what is not known refuses | C-04 |
| 9 | TLS starts, and the session is opened as `plus` does it | The source of other projects, and a simulator | `plus` does not work at all | P-01, P-02, P-12 |
| 10 | The number of the access level has the meaning that we print | Public implementations. Two recorded replies, neither over TLS | A user takes a CPU for protected or open when it is not | P-04 |
| 11 | Identity, CPU state, protection level, block lists and the diagnostic buffer | Recorded S7-300-class and S7-400 CPUs only | Errors, or texts that do not fit, on S7-1200 and S7-1500 | C-01 to C-03 |
| 12 | What the CPU pays for our requests | Never measured | A longer cycle | C-11, P-13 |

## Equipment

### The least that answers the questions

| Item | What | Why | Facts from Siemens |
|---|---|---|---|
| A | One S7-1500 CPU with firmware V2.9 or later | Both protocols on one device | TLS for PG/PC and HMI communication: TIA Portal V17 or later. An [application example](https://cache.industry.siemens.com/dl/files/583/109798583/att_1087947/v2/SecurityConcept_TIA_V17_en.pdf) lists S7-1500 V2.9 and S7-1200 V4.5 (chapter 7.1), and uses a CPU 1515-2 PN, 6ES7 515-2AM01-0AB0. The bulletin [SSB-898115](https://cert-portal.siemens.com/productcert/html/ssb-898115.html) has V2.9.2 and V4.5.0 as the versions to update to |
| B | One S7-1200 CPU, not of the series G2, with firmware V4.5 or later | The same for the other family. The only recorded classic answer of an S7-1200 is V4.2 | the same two sources |
| C | One S7-300 or S7-400 CPU with an Ethernet interface | ADR 0004 asks for one. **An S7-400 tells more**: for S7-300 we have recordings of a CPU 315-2 PN/DP V3.2.7 | It has no S7commPlus cases here. Whether your version of TIA Portal has your CPU: to be determined in its hardware catalogue |
| – | One PC for TIA Portal, one workstation for our tools, one unmanaged switch | The two roles stay apart, and only the workstation is recorded | – |

The exact models, order numbers and firmware of A, B and C: **to be determined**, by what is at hand. Nothing is to be bought for this plan.

**TIA Portal:** V17 or later for A and B, because of TLS. The author of the test sources says that he imported them with V21, so V21 has the best chance. Our reader of XML exports is made from the schemas of V20.

Useful, and not needed for a first result: a second firmware of A or B, an S7-1200 G2, an S7-400 beside an S7-300, a CPU whose firmware is from before TLS (for P-12).

### Settings that the cases need

- **Classic, A and B:** in the properties of the CPU, *Protection & Security > Connection mechanisms > Permit access with PUT/GET communication from remote partner* ([Siemens, chapter 2.3](https://cache.industry.siemens.com/dl/files/115/82212115/att_1039292/v2/82212115_S7_communication_S7-1500_S7-1200_en.pdf)). The data blocks need standard access. From S7-1500 firmware V3.1 and S7-1200 V4.7 on, Siemens has an [entry of its own](https://support.industry.siemens.com/cs/document/109925755/) on how to activate it. We could not read its text: what it asks for is to be determined.
- **S7commPlus, A and B:** *Only allow secure PG/PC and HMI communication* stays on, as it is by default in V17 (the application example above). The certificate authority of the project is exported without its private key.

### What S7-PLCSIM Advanced can answer

It is a simulator of Siemens that other programs reach over TCP/IP.

| | |
|---|---|
| It has | S7-1500 CPUs with V1.8 to V3.0, and S7 communication with PUT and GET ([manual of V5.0](https://cache.industry.siemens.com/dl/files/110/109813110/att_1119149/v1/s7-plcsim_advanced_function_manual_en-US_en-US.pdf), chapters 3.6 and 6.1.6). V4.0 or later for TLS ([SSB-898115](https://cert-portal.siemens.com/productcert/html/ssb-898115.html)). V9.0 has the S7-1200 G2 ([manual, in Chinese](https://cache.industry.siemens.com/dl/files/691/110008691/att_1383549/v1/s7-plcsim_advanced_function_manual_zh-CHS_zh-CHS.pdf), chapter 4.2) |
| It has not | The S7-1200 before G2 (both manuals); S7-300 and S7-400 (not in its lists) |
| It can answer, as a first look | Names, types, values, layouts, order of messages: C-04 to C-07, L-01 to L-03, P-01 to P-10 for the S7-1500 |
| It cannot | What a physical CPU does: its timing and its cost, its resources for connections, its memory card, an S7-1200 or S7-300. Whether its answers are those of a CPU with the same firmware is not known to us |

So a result with it is a class of its own, **simulator of Siemens**. It never counts as "real controller". It is worth a run before the laboratory when somebody has a licence already, because mistakes are cheap there.

## Isolation and safety

These rules hold for every phase. A case that would break one is not run.

**The network**

1. A network of its own: the CPUs, the PC with TIA Portal, the workstation. No router, no default gateway, no uplink, and no wireless or second network on the two computers while it runs.
2. Only addresses that the person in charge has written down. Nothing is searched for.
3. Our programs are built and copied before the network is closed. `go run …@latest` needs the internet, and cannot be used inside.

**The controller**

4. No device that is in production, or that is a spare for one.
5. No actuator. Outputs are not wired, or the CPU has no output modules. No fail-safe program, no drives, no fieldbus to other devices.
6. A project made for this test, that we may publish. No block, name or value comes from a customer.
7. Loading it is done by a person, with TIA Portal. So is every change of the CPU between STOP and RUN that a download needs.

**What our tools never do**

8. No password is given to them. Nothing tries to get around a protection: where the CPU refuses, the refusal is the result.
9. No change of the state of the CPU, no download, no forcing, no change of its clock.
10. No fuzzing of a device, and no malformed message on purpose.
11. No scan. These are not used: `s7commctl discover`, `probe rackslot`, `scan read-ranges`, `compare read`, and **`profile`**, because it tries racks and slots by itself. Nor are the flags `--auto-rack-slot` and `--brute-rack-slot`. Rack and slot come from the hardware configuration.
12. Writes go only to data blocks that were made for it, [listed below](#the-test-project), and nothing in the PLC program reads them. One write (W-05) goes to a number that **the CPU** does not have, which is checked on the CPU directly before it. `--force` is never used: a person reads the question and types `yes`.

**Persons**

13. One person is in charge, is at the bench all the time, and can reach the switch-off of the power supply. Work on the electrical part is for somebody qualified for it, after the manual of the device.

### How to stop, and how to come back

**Stop at once**, and do not go on that day without having understood it, when:

- the CPU leaves RUN, or its error LED lights up, and nobody has done that;
- the diagnostic buffer, read in TIA Portal, has an entry that nobody expected;
- a value has changed that no step writes;
- a write has no answer: then its outcome is unknown. It is not repeated. Read the block, and write down what is there;
- TIA Portal cannot go online any more.

To stop: Ctrl-C in the tool; then the network cable of the workstation; then the power.

To come back, in this order, and only as far as needed: wait for five minutes and try to go online with TIA Portal; switch the CPU off and on; load the project again with TIA Portal. Save the diagnostic buffer from TIA Portal before the power goes off.

If that does not help, **this plan ends for that CPU**: it stays off, and the person in charge writes down what was seen. **A reset to factory settings is no step of this plan**, because it deletes what is in the device and cannot be taken back. It is decided on its own, and needs all three:

- a backup of everything that the reset deletes, such as the program, the settings and the memory card, which was verified before phase 1: loaded once, and compared;
- a separate approval by the maintainer and by the owner of the device, for that one reset;
- the recovery procedure for exactly that device and firmware, from its manual, written down step by step before phase 1.

## Preparation

### The test project

One project for each CPU, with the same content where the family allows it. It is made on the bench, and does not exist yet.

| Data blocks | From | For |
|---|---|---|
| `Read_only`, `Data_block_2`, `GT_…` | The sources of [s7-ground-truth](../testdata/project/s7-ground-truth/sources) under MIT, unchanged. For an S7-300 those in `s7-300/`. **Without** `70_program_alarm_s7-1500.scl`. Numbers as in `gen/testdata/truth.json`, for the S7-300 `truth300.json` | C, P; `GT_Scratch_Std` (DB91, on an S7-300 DB90) also W |
| `V_Target`, DB200, and `V_Retain`, DB201 | New, standard access, the same members: some of type Real, DInt, Int and Bool, two Real side by side, one member with *Writable from HMI/OPC UA* off (the name of the setting differs between versions), and at the end `LayoutMarker : Array[0..4] of DWord`. DB201 is retentive, DB200 is not | L, W, G |
| `V_Protected`, DB202 | New, standard access, one Int; *Data block write-protected in the device* is set | W-03 |
| `V_Odd`, DB203 | New, standard access, three Bytes | C-04 |
| `V_Load`, DB204 | New, standard access, one Int; *Only store in load memory* is set | C-08, P-05 |
| `V_Names`, DB205 | New, optimized access; names with a space, a point, and letters that are not ASCII | P-08 |
| S7-300 or S7-400 only: three lines in OB1 that set counter C5 and timer T5 | New | C-09 |

The attributes are described by Siemens in [Overview of block properties](https://docs.tia.siemens.cloud/r/en-us/v21.1/creating-and-managing-blocks/specifying-block-properties/overview-of-block-properties).

The manifest `bench.json` (format `s7-manifest/1`, example in `gen/testdata/writes/manifest.json`) has the family, and the numbers and offsets of DB200 to DB204 as TIA Portal shows them. The blocks are exported as XML with TIA Portal Openness too: generated writes need that.

### The programs

On a computer with internet, from a clean clone at the commit that the gate names. For this plan, commands of each kind in phases 1, 3 and 4 were run with s7commctl v0.17.0 against its own simulator on loopback. Of the programs for S7commPlus only the build and the options were tried, and P-02 with the code of `plus-report`, against the CPU of our own tests and against the test server of `plus/interop`. Neither is a CPU of Siemens.

```sh
# s7commctl: the archive of the release, checked with its checksums file
s7commctl version --json

# module plus: the report, and the reader by names
(cd plus && GOWORK=off go build -o ../plus-report ./cmd/plus-report)
(cd plus/examples/project && GOWORK=off go build -o ../../../plus-read .)

# the certificate authority of the project, from the form DER to PEM
openssl x509 -inform der -in ca.der -out authority.pem
```

The traffic is recorded on the workstation with a capture program of your own, such as tcpdump, and with a filter for the address of the workstation, the address of the CPU and port 102. Our tools do not record it.

**A filter does not keep TIA Portal out when it runs on the same computer:** it uses the same two addresses and the same port, and its login would be in the file. So:

- The capture runs for one case: it starts directly before the command of our tool and stops directly after it.
- **It is stopped before TIA Portal goes online, loads or asks for a password,** and starts again only when TIA Portal is offline.
- C-11, P-10 and P-13 need both at the same time. They are captured only when TIA Portal runs on another computer than our tool, and with a CPU that has no password. Otherwise they are run without a capture, and the record says so.
- A file that could have a login in it is deleted, and not cleaned.

In the tables below, `ctl X` stands for:

```sh
s7commctl X --ip 192.0.2.10 --rack 0 --slot 1 --format json --rate-limit-ms 100
```

with the address, rack and slot of your CPU. `192.0.2.10` is an address for documents.

### The reference

A simulator of ours gives the bytes that we expect. It runs on the workstation, and reaches nothing:

```sh
s7commctl serve --project sources --manifest truth.json --zero-unknown --listen 127.0.0.1:11102
```

`sources` is a copy of the top directory of the sources, without its subdirectories (for the S7-300, the directory `s7-300` with `truth300.json`). Then the same `ctl read`, with `--ip 127.0.0.1 --port 11102`, must give the same `raw_hex`. Three values are zero in it, because we do not know their bytes: `StrEscapes`, `CharLatin1` and `StrLatin1`. They are compared by hand with `expected_values.json`.

This simulator has the blocks of s7-ground-truth only. As an S7-1500 it refuses `diagnostic`, `list db`, `blocks` and `block info`; as an S7-300 it answers the lists and the lengths. Areas are there only where the project has tags, so C-09 is refused. All of this is in order.

**Before anything else, all commands of phases 1, 3 and 4 are run once against a simulator**, so that nobody meets a command for the first time at the CPU. Phases 3 and 4 need DB200 to DB202, so for them it is another one, with the blocks of the bench project beside those sources:

```sh
s7commctl serve --project sources --project export --manifest bench.json --zero-unknown --listen 127.0.0.1:11102
```

`export` has the XML of the new blocks, and `bench.json` then also has the numbers of `truth.json`. **As long as the bench project does not exist, this cannot be done, and gate 3 stays closed.** With blocks like those in the table, written by hand as source files, the commands of phases 3 and 4 were tried with s7commctl v0.17.0: the writes are done, DB202 and DB999 are refused with exit code 6, and the two commands for the marker print the same five values. The simulator also accepts W-04, because it does not look at that setting. That says nothing about a CPU.

## Phases and gates

A gate is opened by the person in charge, in writing, with date and name. Nothing opens by itself, and a phase with an open question does not open the next one.

| Phase | Who acts on the CPU | Gate before it |
|---|---|---|
| 0, bench | The person, with TIA Portal | The maintainer has approved this plan, and the decisions below |
| 1, classic reads | Our tools, reading | The rules above are checked one by one. The project is loaded, TIA Portal shows *identical*, the diagnostic buffer is saved, the commands of phase 1 were tried with the simulator. It is written down whether the [backup and the recovery procedure](#how-to-stop-and-how-to-come-back) for a reset are there; without both, no reset is asked for later |
| 2, S7commPlus reads | Our tools, reading | Phase 1 is done on that CPU. The CPU is in RUN, and its diagnostic buffer has nothing new but connections |
| 3, downloads with reads around them | The person loads, our tools read | Phases 1 and 2 are evaluated. The commands of phases 3 and 4 were tried with the simulator of the bench project |
| 4, classic writes | Our tools, to DB200 to DB202 and the scratch block only, and once to a number that the CPU does not have (W-05) | **Opened by the maintainer**, with the results of phases 1 and 3. C-05 passed without one difference that is not explained |
| 5, generated writes | Our tools, to DB200 and DB201 only | **Opened by the maintainer.** C-04 gave the right length on that CPU, and [T3](#what-our-tools-lack) exists |

Each case is run once. When the result is not the expected one, it is run a second time, unless it is a write or a stop. Then both results are kept, and nothing is tried until it works.

`s7commctl` says in words how the CPU refused. The number of the code is in the capture, and `s7commctl pcap-decode --file X.pcap` decodes it. A `read` that is refused still ends with exit code 0, unless it has `--strict-read`; look at `status`.

For each case keep the command, the whole output, the exit code, the time, and the capture. What is kept beyond that is in the case.

## Classic S7comm

### Phase 1: reads

Precondition of all: gate 1. PUT/GET is permitted, except in C-10.

| Case | Steps | Expected, and what it rests on | What something else would mean |
|---|---|---|---|
| **C-01** The CPU can be identified | `ctl identify`; compare with the label and with TIA Portal | Order number and firmware are right. Recorded for S7-300-class and S7-400 CPUs; nothing for A and B | *Refused:* `Identify` is not for that family, and the documents say so. *Wrong text:* a defect in the decoder |
| **C-02** State, protection level, diagnostic buffer | `ctl fingerprint`; `ctl diagnostic` | RUN; the level as set; the entries of the buffer as in TIA Portal. Rests on the same recordings | *Refused:* as C-01. `diagnostic` ends at a refused buffer and then shows no state ([T6](#what-our-tools-lack)). *A level that is not the set one:* the output must not be used to judge protection |
| **C-03** Blocks are listed | `ctl list db`; `ctl blocks` | All data blocks that are loaded. Recorded for S7-300-class CPUs | *Refused, for example `0x8104`:* what our simulator supposes for A and B is right. *Optimized blocks are missing, or are there:* both are unknown today; write down which |
| **C-04** The CPU tells the length of a data block | `ctl block info --type DB --number N` for blocks of known size (1, 11, 51, 91; on an S7-300 1, 10, 50, 90), for 200 and 203; on A and B for 10 (optimized); for 999, which does not exist | S7-300: `MC7Size` is 37 for DB1, and so on. S7-400, A and B: **not known, so nothing is expected** | *The right length:* generated writes can be tried on that family. *`0x8104` or another refusal, and 999 gives the same:* the service is missing, and generated writes stay impossible there. *Another length:* stop phase 5; `typed.Block.Check` would be wrong. *DB203 tells 4 and not 3:* lengths are rounded, which is unknown today |
| **C-05** Layout and start values | `ctl read --db N --offset 0 --size S` for each block with standard access, with the sizes in `expected_values.json`; the same from the reference; compare `raw_hex` | Equal, but for the three values above. Rests on the rules of Siemens, and on the word of the author of the sources | *One member differs:* read it in TIA Portal. If TIA Portal shows the start value, our offset or our encoding is wrong: **the gravest result of this phase**, and gate 4 stays closed. *All of a block differs:* the wrong project, or values that were changed |
| **C-06** A read of more than one PDU | The PDU size is in `ctl fingerprint`. `ctl read --db 21 --offset 0 --size 1168` (S7-300: DB20, 578), then the same bytes in parts of 200 | Equal to C-05. Tested with our own server and those of Snap7 and python-snap7, and never recorded | *The parts are right and the whole is not:* a defect in the splitting. *An error for the whole only:* the CPU has a limit that we do not know |
| **C-07** What cannot be read is refused | One `ctl read` each: DB10 (optimized; not on an S7-300), DB999, and the last two bytes of DB91 with two behind it (`--offset 76 --size 4`; S7-300: DB90, `--offset 44`) | Refused, each with a code. Siemens says that GET cannot access optimized blocks (chapter 5 of the PUT/GET document above). Codes: `0x0A` for a missing block is recorded for an S7-300; `0x05` behind the end rests on Snap7 | *A value:* our statement that optimized blocks cannot be read, or our idea of the end of a block, is wrong. *Another code:* goes into ERRORS.md for that CPU |
| **C-08** A block in load memory only | `ctl read --db 204 --offset 0 --size 2`; `ctl block info --type DB --number 204` | **Not known** | Each answer is new. It is only written down |
| **C-09** Other areas | The person sets MB100 to MB103 in a watch table. `ctl read --area M --offset 100 --size 4`; `--area I --offset 0 --size 1`; `--area Q --offset 0 --size 1`. S7-300 or S7-400: `--area C --offset 5 --size 1`, `--area T --offset 5 --size 1` | The values of TIA Portal; of a running timer, about that. Of timers and counters only number 0 is recorded | *C5 gives the value of another counter:* our address of counters and timers is wrong |
| **C-10** PUT/GET is not permitted (A, B) | The person switches it off and loads. One `ctl read --db 1 --offset 0 --size 2`. The person switches it on and loads | No value. How it is refused is not recorded here | *A value:* stop, and ask the person to check what was loaded. *Nothing else is tried in either case* |
| **C-11** Cost | Before: the shortest, current and longest cycle time as TIA Portal shows them, at least ten times in 30 minutes, with none of our tools connected. During: the same, while `s7commctl record --ip … --rack 0 --slot 1 --db 51 --offset 0 --size 102 --every-ms 1000 --count 1800 --max-failures 1 --output c11.jsonl` runs. After: the same as before | Of the samples: 1,800, none failed, and each with the same bytes, because nothing writes to DB51; no entry in the buffer. Of the cycle time: **nothing is expected.** It varies by itself, so the three series are compared as distributions (smallest, median, largest), and there is no limit to pass. Whoever wants one sets it before the run, from the baseline | *A failed sample:* the time, the error, and the buffer. *Times during the reads outside of the baseline:* all three series go into the documents, and the case is repeated once to see whether it stays |

Batches of several items ([`Client.ReadItems`](../API.md)) have no command, and need [T2](#what-our-tools-lack). Until then the limit of 20 items, and the form of the answers for INT, DINT and CHAR items, which rests on Snap7, stay open.

### Phase 3: what a download does to the marker

Precondition: gate 3. Each step is a download by the person, with *Software (changes only)*. Our tools only read. The person writes down what the dialog of TIA Portal says about reinitialization, and whether the CPU went to STOP.

What Siemens says about it is in a table in [ADR 0004](adr/0004-writes-from-generated-code.md#when-a-download-keeps-the-old-marker). In short, for the same structure: a download in RUN keeps all actual values until the next change from STOP to RUN ([V21](https://docs.tia.siemens.cloud/r/en-us/v21/programming-data-blocks/online-and-diagnostic-functions-for-data-blocks/editing-data-blocks-in-online-mode)), and one in STOP keeps the retentive ones ([V21](https://docs.tia.siemens.cloud/r/en-us/v21/programming-data-blocks/online-and-diagnostic-functions-for-data-blocks/editing-data-blocks-in-online-mode), [V20](https://docs.tia.siemens.cloud/r/en-us/v20/compiling-and-downloading-plc-programs/downloading-blocks-for-s7-1200/1500-s7-1200-s7-1500/introduction-to-downloading-blocks-s7-1200-s7-1500)). Whether a changed restriction counts as a change of the structure is not said there. The V21 page names no family for these rules, and the V20 page is for the S7-1200 and S7-1500.

For each case: `s7commctl generate marker --block V_Target --manifest bench.json export/` gives the marker of the project, and `s7commctl read --ip 192.0.2.10 --rack 0 --slot 1 --db 200 --offset O --size 20 --type dword` the one in the CPU. `O` is the offset of `LayoutMarker`. For DB201 it is `--block V_Retain` and `--db 201`, with the offset of the marker in that block. Both print the five values in hexadecimal. After each case the person sets the blocks back to their start values, and the marker is read once more, so that the next case does not begin with an old one.

| Case | Steps | Expected, and what it rests on | What something else would mean |
|---|---|---|---|
| **L-01** A new marker, the same structure, not retentive (DB200) | Change one restriction in the project. That changes the marker and no offset. Enter the new marker, load; read. Once with STOP, and once in RUN if TIA Portal offers it | STOP: the new marker. RUN: the **old** one, until the next change from STOP to RUN. Both rest on Siemens' text | *The old one after STOP:* the steps in ADR 0004 are not enough for that CPU. *The new one in RUN:* the dialog or the CPU did more than the text says; write down what. The steps stay as they are |
| **L-02** The same, retentive (DB201) | As L-01, with the marker of `V_Retain` and a read of DB201. Then the reset that ADR 0004 names (*Download and reset PLC program*), and read again | The **old** marker stays, in STOP and in RUN; after the reset, the new one. Rests on Siemens' text, if a restriction is no change of the structure | *The new one at once:* write down what the dialog said; it may count as a change of the structure. *The old one also after the reset:* stop. There is then no known way to renew it, and gate 5 stays closed |
| **L-03** Two members change places, new marker | Swap the two Real in DB200 and DB201, enter the new marker, load; read the marker and the two values | DB200: the new marker, because the structure has changed. DB201 in STOP: **not clear**, the two pages do not say the same | *The old marker beside the new layout:* **the worst case for generated writes.** Gate 5 stays closed for that CPU |
| **L-04** Two members change places, and nobody renews the marker | As L-03, with the old marker. Then load the right project again | The old marker: [known, and documented](../LIMITATIONS.md#generated-code) as what the marker cannot see | *Another one:* look for the reason before L-03 is believed |

### Phase 4: writes

Precondition: gate 4. Before the first case and after each one, the whole block is read and compared: only the written bytes may have changed. Each write is one command that a person confirms with `yes`.

| Case | Steps | Expected, and what it rests on | What something else would mean |
|---|---|---|---|
| **W-01** A number | `ctl write --db 91 --offset 2 --type int --value 7 --dangerous` (`Counter`; take the offsets from `expected_values.json`, on an S7-300 for DB90); read; look at it in TIA Portal. Then DInt and Real in DB200 | Exit code 0, and the value in both places. Rests on simulators; byte writes of an S7-300 are recorded | *Another byte has changed:* stop. *Refused:* look at PUT/GET and the access level first |
| **W-02** One bit | `ctl write --db 91 --offset 0 --bit 1 --type bool --value false --dangerous`; read the byte | Bit 1 changes, bit 0 does not. Rests on simulators | *The neighbour changes:* a grave defect of bit writes. Stop |
| **W-03** A write-protected data block | `ctl write --db 202 --offset 0 --type int --value 7 --dangerous`, once; read | Refused, exit code 6. Siemens: PUT to a write-protected block is an [access error](https://docs.tia.siemens.cloud/r/en-us/v20/s7-communication-s7-1200-s7-1500/put-write-data-to-a-remote-cpu-s7-1200-s7-1500). The code `0x03` is recorded for an S7-1200 V4.2 only | *Another code:* ERRORS.md and the twin get it for that family. *Accepted:* stop, load the project again, and document that the attribute does not hold for PUT |
| **W-04** A value that the project restricts | One write to the member of DB200 with *Writable from HMI/OPC UA* off; read | **Not known** | *Accepted:* the setting binds HMIs and not PUT. Then the documents say that our generator is the only thing that looks at it. *Refused:* write down the code |
| **W-05** What is not there | The project can be without DB999 while an old one is still in the CPU. So look **in the CPU**, directly before: `ctl list db`, and the person looks at the blocks of the device online in TIA Portal. **The list can only say that DB999 is there, never that it is not:** whether it has optimized blocks is not known (C-03), and a CPU can refuse it. That DB999 is not there is what TIA Portal shows. Then `ctl read --db 999 --offset 0 --size 2`, which has to be refused. **When DB999 is there, when the read gives a value, or when nobody can tell: stop, no write.** Otherwise `ctl write --db 999 --offset 0 --type int --value 7 --dangerous`, once | Refused, exit code 6; `0x0A` is recorded for an S7-300 | *Another code:* ERRORS.md. *Accepted:* stop. Something was written that nobody knew; find out what, and load the project again |
| **W-06** Back | Write the old values of W-01 and W-02; read; the person compares online and offline in TIA Portal | As before | *Not as before:* load the project again, and find out why |

### Phase 5: generated writes

Precondition: gate 5. They need a small program ([T3](#what-our-tools-lack)) around the code of `s7commctl generate go --writable`. The cases are written down now, so that the program can be made for them.

| Case | Steps | Expected | What something else would mean |
|---|---|---|---|
| **G-01** A write with everything right | Generate from the XML export and the manifest; `Write` of one Real to DB200 | `acknowledged`, three requests in the capture, the value in TIA Portal | *`typed.ErrUnverified`:* the CPU does not tell the length, see C-04. This refusal is right |
| **G-02** The marker is not right | The person loads DB200 with another marker, in STOP. **Read it first, as in phase 3: another one has to be in the CPU.** Then the same program | `not-sent`, and no Write Var job in the capture | *A write in the capture:* the protection does not work. Stop, and treat it as a security defect |
| **G-03** The layout of L-03 | The program from before, against the project after L-03, when the new marker is in the CPU | `not-sent` | *Acknowledged:* as L-03, the worst case |

## S7commPlus over TLS

### Phase 2: reads

Precondition of all: gate 2; CPU A or B; the access level without a password is *full access*, except in P-04. `report` stands for `plus-report -address 192.0.2.10 -ca authority.pem`, and `read` for `plus-read -address 192.0.2.10 -ca authority.pem -source … NAME…`, with all source files of the project. When the certificate does not have the address of the CPU, `-pin` with its SHA-256 takes the place of `-ca`.

Nothing else is tried when a session does not open: no other protocol, and no login.

| Case | Steps | Expected, and what it rests on | What something else would mean |
|---|---|---|---|
| **P-01** A session over TLS opens | `report` | Exit code 0, `TLS 1.3`, `certificate checked: true`, the number of blocks as in the project, `closed, error: none`. Rests on the source of other projects and on a simulator | The output has the kind of error and the stage, and [the table of errors](../plus/README.md#which-cpus) says what each means. `plus.ErrTLSNotOffered`: look at the firmware and the setting. An end in the stage TLS: see in the capture which groups the client offered. *`plus.ErrCertificate`:* address, date or authority |
| **P-02** A wrong certificate is refused | `plus-report -address 192.0.2.10 -pin 1111111111111111111111111111111111111111111111111111111111111111`, after checking that this is not the SHA-256 of the certificate. Not with zeros: those are refused before anything is sent (`invalid configuration`), and the CPU would not take part | Exit code 1, and `no session: stopped in the stage TLS handshake; the certificate of the CPU is not accepted: it is not the pinned one`. In the capture, the connection ends in the handshake, and there is no request after it. Rests on own tests and a simulator | *A session:* a security defect. Stop |
| **P-03** The end of a session | `report`, ten times, ten seconds apart. Before and after: what TIA Portal shows online about connections; whether it can go online | All ten alike, and the same picture before and after. **Nothing supports that the CPU accepts our request to delete** | *It fails after some runs, or TIA Portal shows more connections:* sessions stay. Stop, wait for five minutes, look again, then switch off and on. Whether the CPU refused the request is not in the output ([T5](#what-our-tools-lack)) |
| **P-04** The access level | The person sets each level in turn, with a password that is thrown away afterwards, and loads. `report`, once for each level. From firmware with local users on, how to set it is to be determined | The numbers 1, 2, 3, 4 for full access, read access, HMI access, no access. The meanings rest on public implementations | *Another number, or 0:* [ACCESS.md](../plus/ACCESS.md) gets it, and the meaning is taken back. *At "no access" something is listed:* write down what. *No password is given to our tools, at any level* |
| **P-05** Names and types | `report` for the numbers of blocks; `read` with one name of each block. `V_Load` is in the list with `plus.ErrNoType` | All blocks. Every name fits the project. Seven recorded replies of one CPU | *`errDiffers`:* both sides are in the error. Either the decoder or the comparison is wrong. *A block is missing:* whether the CPU hides blocks is not known |
| **P-06** Values of each data type | `read` for every value of `GT_Elementary_Opt`, `GT_Time_Opt`, `GT_Struct_Opt`, `GT_UdtDb_Opt`, `GT_String_Opt`, `GT_Char_Opt`; on A also `GT_Elementary1500_Opt`, `GT_Time1500_Opt`, `GT_SysTypeArrays_Opt`. Compare with `expected_values.json` and a watch table. Then the same with the blocks `_Std` | The start values. A recorded reply exists for very few types | *A wrong value without an error:* **the gravest result of this plan.** Stop phase 2, and the type is refused until it is understood. *`plus.ErrValue`:* the CPU sends another type than the sources say; Char is a candidate |
| **P-07** Elements of arrays | `read` for elements of `GT_Array_Opt` by number: the first, one in the middle, the last; of arrays with more dimensions, in both orders; of arrays of Bool | The start values. Addresses by number were never recorded | *The value of another element:* the count of elements is wrong, most likely with more dimensions or rows of Bool. As P-06 |
| **P-08** Text that is not ASCII | `read` for `GT_Unicode_Opt` and `V_Names` | Names and texts as in TIA Portal. That names are UTF-8 is the word of one project | *`plus.ErrName`:* compare the name as the CPU sends it |
| **P-09** A quiet session | Needs [T4](#what-our-tools-lack): open, wait for 10, then 60 minutes, read | **Not known** | *It is ended:* after how long, and with which reason in `Session.Err` |
| **P-10** A changed program | Needs T4, and the person, in phase 3: read DB200 in a loop during L-03, then during a change of the type of one member | Each round gives the right value, or `plus.ErrStale`, or an end of the session. Rests on own tests | *A value of the other member without an error:* in the limits that are [documented](../plus/README.md#when-the-program-of-the-cpu-changes), or a defect. The capture decides |
| **P-11** Many values | `read` with 60 names in one call | All of them, in several requests. The limits of 20 variables and 900 octets rest on sources | *A refused request:* the CPU has a lower limit |
| **P-12** A CPU without TLS. Optional | A CPU whose firmware is from before TLS, or a project from before V17; `report` | An error, exit code 1, and in the capture nothing after the refusal. One recorded reply, of an S7-1200 V4.2.2 | *Anything that is tried after it:* a defect against a rule of this project. Stop |
| **P-13** Cost | The cycle times in TIA Portal before, during and after `report` and P-06, as three series like in C-11 | Not known, and no limit to pass | The series go into the documents, with the count of blocks |

## Evidence

### What is recorded

For each CPU, one record in text, and for each case the items of the phase.

| | |
|---|---|
| CPU | Type, order number, firmware, as on the label and in TIA Portal |
| Project | Version of TIA Portal with its update, and the SHA-256 of each exported file |
| Settings | Access level, PUT/GET, secure communication |
| Tools | The commit of this repository; `s7commctl version --json`; the first line of `plus-report`; the SHA-256 of each program; operating system |
| Captures | File, SHA-256, case, start and end |
| Diagnostic buffer | As TIA Portal exports it, before and after each phase |
| Person | Who ran it, who was there, date, and what was different from this plan |

The raw files are private. The SHA-256 is taken before anything is cleaned, so that the clean copy can be traced back to it.

### What is taken out before anything is published

Serial numbers of the CPU, the modules and the memory card, the plant identification, the names of station and project, network and hardware addresses, names of persons and computers, every certificate (the name of its authority is often that of the project), every private key, key log and password. `s7commctl identify` prints a serial number, and its JSON output has the address of the CPU.

- **Classic captures** follow the form in [testdata/captures](../testdata/captures/README.md). A text is replaced by one of the same length.
- **S7commPlus:** the rules are [in the README of plus](../plus/README.md#recordings): messages without TLS, as hexadecimal text, never a key log. A capture of TLS traffic is kept in private, and says only what the handshake shows.
- A recording of P-04 has no login in it, because our tools do none. TIA Portal does log in: **its login is never recorded.** No filter can see to that on one computer, so the capture is [stopped before it](#the-programs).

A second person reads what is to be published, before it is.

### How a result changes the documents

1. A result holds for **the CPU, the firmware and the commit** that it came from. "CPU 1214C, V4.7, commit …" and never "S7-1200".
2. In the matrix of [`plus`](FEATURE-STATUS.md#module-plus-s7commplus), the column *Real controller* has a word only for a case that passed, with a link to the record. A case that was not run, or that gave something else, leaves "no".
3. The [classic matrix](FEATURE-STATUS.md#feature-support) has the same column, with "no" in each row today. "Independent" does not change: it is for simulators and recordings of others.
4. A result with PLCSIM Advanced gets words of its own, and never changes *Real controller*.
5. A difference is published like a success. What was claimed is taken back in the same change, before anybody works on a fix.
6. A recording that may be published becomes a fixture, so that the result stays tested without the laboratory.
7. A [report of a user](../plus/README.md#what-becomes-of-a-report) stays one. It becomes evidence of this kind only when it was made after this plan, with its records.

### Who, and when a second time

The person who ran a case is named in the private record, and in public only if they want to be. A second person repeats, from the records and without help from the first:

- each result that lifts a refusal, such as a length on an S7-1500 that makes generated writes possible;
- every case of P-03, P-06, P-07, L-01 to L-03 and W-03 before anything about production is said;
- each result that contradicts a document of Siemens, a recording or another CPU of the same family.

If possible it is another device. Results with a new firmware are new results, and nothing is carried over.

## What this does not show, however well it goes

- That it works with another CPU, another firmware, another setting, or a fail-safe, redundant or software controller.
- That it is safe to write to a machine. No case has a process behind it, and no case tests interlocks.
- That a program change is always noticed. That is [no guarantee](../plus/README.md#when-the-program-of-the-cpu-changes) by design.
- Behaviour under load, with many clients, over weeks, over bad networks, or in STOP.
- Security of a CPU. The access level is what the CPU says. No login, and no lockout, is tested.
- Conformance. Siemens has published no specification of either protocol, and nobody certifies this.

**Before anybody calls S7commPlus here "ready for production"**, all of this has to be there, and this plan gives the first two at most:

1. P-01 to P-11 passed on at least one S7-1200 and one S7-1500, each with two firmware lines that are in use, and repeated by a second person.
2. An answer to the end of a session and to a quiet session, recorded.
3. A recording of a whole session over TLS as a fixture, or a statement of why there is none.
4. Each data type has a result, or is refused.
5. A time of use in which the session stays open for weeks, on a device that controls nothing.
6. The measured cost to a CPU in the documents.
7. Reports of users on CPUs that we do not have, without an open report of a wrong value.
8. A decision of the maintainer, in an ADR, that says for which CPUs and firmware it holds.

Generated writes have conditions of their own in [ADR 0004](adr/0004-writes-from-generated-code.md#verification).

## What our tools lack

Nothing of this is built. Without T1 to T6 the plan can be started, but the cases named here cannot be run, or need a lot of work by hand.

| | What | For | Without it |
|---|---|---|---|
| T1 | A program that reads all values of `expected_values.json`, over classic S7comm or `plus`, compares them, and writes a record with versions, commit and time | C-05, C-06, P-06, P-07 | By hand, several hundred values, and mistakes |
| T2 | A program that reads batches with `Client.ReadItems`: each item type, 20 items | Batches | They stay unverified |
| T3 | A program around generated code: one write, its outcome, the number of Write Var jobs; also `CheckMarker` and `Check` alone | Phase 5 | No phase 5 |
| T4 | A program that keeps one session of `plus` open, and reads in a loop or after a wait | P-09, P-10 | They stay open |
| T5 | The answer of the CPU to our request to delete the session in `plus-report`. Today it goes only to a debug log that the command does not have | P-03 | Seen only from outside |
| T6 | `s7commctl diagnostic` shows CPU state and protection level also when the buffer is refused; the state without trying racks and slots | C-02 | No state on such a CPU |
| T7 | A way to record messages of `plus` without TLS. `plus.Config` has none, on purpose | Fixtures from phase 2 | No recording of S7commPlus comes out of this plan |
| T8 | The test project itself, with its exports and manifest. Our tests have only files written by hand in the form of an export | All | No plan |
| T9 | A form for the records | Evidence | Each record looks different |

The interoperability suites are **not** to be pointed at a CPU. They can use other addresses (`SNAP_INTEROP_MANAGED=0`), but they write their fixtures to fixed data blocks.

## What the maintainer has to decide

| # | Question | Recommendation |
|---|---|---|
| 1 | Which CPUs, whose, and where | An S7-1500 and an S7-1200 with TLS first, because they answer most. An S7-400 or S7-300 second, on loan. Nothing bought |
| 2 | Who makes the test project, and may it be published with its XML exports | Yes, under MIT, in `testdata/project`. It would also be the export from TIA Portal that the [roadmap](ROADMAP.md#what-the-maintainer-decided) still lacks (3a) |
| 3 | PLCSIM Advanced before the laboratory | Only if somebody has a licence already. A class of its own, *simulator of Siemens*. Whether its licence permits to publish recordings has to be checked first |
| 4 | P-04: access levels that a person sets, while our tool reads the number and does not log in | Yes. It tries to get around nothing. Without it, the printed meaning stays a claim of others |
| 5 | W-03 and W-04: one write each to something that the project forbids, in a block made for it | Yes, one request each. It asks how a refusal looks. If you see this as a protection test, both drop out, and rows 6 and 7 stay open |
| 6 | Which tools first | T8, T1 and T5 before the first session; T4 before phase 3; T3 only if C-04 gives a length. T7 needs a design of its own: not in the public API |
| 7 | How much to approve now | Phases 0 to 3, in which our tools only read; in phase 3 the person loads changed projects. Phase 4 after their results, phase 5 after that, each by your word |
| 8 | Who runs it and who repeats it. Does a run by somebody outside the project count as our validation | Yes, if it follows this plan and we have the records. Otherwise it is a report of a user |
| 9 | Where the raw records are kept, and for how long | In a private place outside this repository. Public are only the cleaned copies and the SHA-256 |
