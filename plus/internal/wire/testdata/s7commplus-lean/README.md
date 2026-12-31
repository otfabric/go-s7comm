# Decoder cases of s7commplus-lean

`decode.json` has 3,145 of the 15,515 cases in `conformance/v1/decode.json` of [gijzelaerr/s7commplus-lean](https://github.com/gijzelaerr/s7commplus-lean) at commit `485d7893d6fe818599efc6b926399b55f189fec3`. Licence: MIT, in [LICENSE](LICENSE).

| | |
|---|---|
| SHA-256 of the original | `fb6a2d752cd5796fc12e27e7514ef62f1f9dfe64e22f0149bbdbbb45cedf20eb` |
| SHA-256 of this file | `6444a2ac66f63eccb51d50282b9b1c5bba7857ec0959189ed35f9ff669d6567a` |
| Kinds kept | `u32`, `u64`, `i32`, `i64`, `pvalue`, `createobj`, `reassemble`, `incoming`: what a session needs. `vartypes`, `varnames`, `typeobject`: what browsing needs |
| Changed | Nothing in a case. The other kinds are left out, and each case is on a line of its own |

What the cases are: inputs with the answer that the decoder of that project gives, most of them made from a few seeds by cutting, extending and changing them. They show that two decoders agree. The seeds of `createobj` name a CPU 1214C with firmware V4.2; the project has recordings of such a CPU without TLS. Nothing here is from a session over TLS.

The kinds for browsing are made in the same way, with names and ids that no CPU has sent. What they give beyond the fields of this module, the checksum of a member and the time of a change, is not compared. `programobjects` is left out: its replies have no end, and give names in forms that no recording has.

`TestCorpus` compares all of them, and lists where this module is stricter on purpose.
