# Decoder cases of s7commplus-lean

`decode.json` has 3,530 of the 15,515 cases in `conformance/v1/decode.json` of [gijzelaerr/s7commplus-lean](https://github.com/gijzelaerr/s7commplus-lean) at commit `485d7893d6fe818599efc6b926399b55f189fec3`. Licence: MIT, in [LICENSE](LICENSE).

| | |
|---|---|
| SHA-256 of the original | `fb6a2d752cd5796fc12e27e7514ef62f1f9dfe64e22f0149bbdbbb45cedf20eb` |
| SHA-256 of this file | `ca165c04e457739d30cb54209e04124f55272d2d3745b448481299b085ddc9eb` |
| Kinds kept | `u32`, `u64`, `i32`, `i64`, `pvalue`, `createobj`, `reassemble`, `incoming`: what a session needs. `vartypes`, `varnames`, `typeobject`: what browsing needs. `readreply`: what reading needs. `writereply`: for the decoder that nothing uses yet. `tags`: only the 12 programs that the others of that kind were made from |
| Changed | Nothing in a case. The other kinds are left out, and each case is on a line of its own |

What the cases are: inputs with the answer that the decoder of that project gives, most of them made from a few seeds by cutting, extending and changing them. They show that two decoders agree. The seeds of `createobj` name a CPU 1214C with firmware V4.2; the project has recordings of such a CPU without TLS. None of these cases is from a session over TLS.

The kinds for browsing are made in the same way, with names and ids that no CPU has sent. What they give beyond the fields of this module, the time of a change, is not compared. `programobjects` is left out: its replies have no end, and give names in forms that no recording has.

`tags` are small made-up programs, with the address that the project gives for each value in them. `TestVariableAddressesInCorpus` in module `plus` compares the addresses. `readreply` has replies to reads, without what follows the two lists in them.

`writereply` has replies to writes, all made up, and also without what follows the list. `TestWriteRepliesInCorpus` uses their octets and not their verdicts. The corpus takes 44 of them for a refusal of the whole request and 34 for a refusal of one value, with return values and errors that no CPU is known to send. Here none of them is a refusal: nothing shows that the value was not written.

`TestCorpus` compares the remaining kinds, and lists where this module is stricter on purpose.

## Notifications of subscriptions

`notification.json` has the 235 cases of the kind `notification` of the same file, in the same form. SHA-256: `5805bd5d93e4db0df973933165825364a916c0aed39911a74fd29a86c3c73c92`. They are made up like the others, 71 with values, errors and numbers, and 164 that are refused. `TestCorpusNotifications` compares them all. This module refuses 23 that the project accepts: one has a variable twice, and 22 have arrays of octet strings or sparse arrays, which no variable here is.

## Recorded replies to reads

`multiread-partial-failure.json` is `fixtures/s7-1500-v2.9-multiread-partial-failure.json` of the same project and commit, unchanged. SHA-256: `75dff23bc0415fd416aa3e827738b28076ba1980dc0e92de34d9ee57b10a4500`. It has four replies of a CPU 1512SP-1 PN (6ES7 512-1CK01-0AB0) with firmware V2.9, in which some items are refused. The name and the order number do not go together: s7commplus-python has 6ES7 512-1CK01-0AB0 as a CPU 1512C-1 PN. So it may be the same type of CPU, or the same CPU, as in the [recorded replies for browsing](../s7commplus-python/README.md). The file says that they are from a session over TLS with a password, and names an issue of s7commplus-python as its source. The addresses in the requests were offsets, not names.

Five more are in `TestDecodeValuesRecordings` itself, with the place where each was published: s7commplus-lean, `Tests.lean`, and s7commplus-python, `tests/test_s7_codec.py`. They are of a CPU 1511-1 PN V2.9.9 (two), a CPU 1512SP F-1 PN V1.8.4 (a String and a WString by name) and a CPU 1214C V4.2 (an array of DWord). s7commplus-lean lists the first four with its sessions with a key; a comment in s7commplus-python says that a reply of the CPU 1511-1 PN with the same end was over TLS. For the array nothing is said.

## Recorded replies with an access level

Two, and one request, are in `TestAccessLevelRecordings`: frames 8 and 9 of `fixtures/s7-1200-v4.2-sessionkey-session.json` (CPU 1214C DC/DC/DC, 6ES7 214-1AG40-0XB0, V4.2.2) and a reply of a CPU 1211C V4.5.2 in `Tests.lean`, both at commit `68dacdb`. They are from sessions with a session key, which this module does not open. None is over TLS.

As for all of these, where they come from is known by the word of that project only.
