# Decoder cases of s7commplus-lean

`decode.json` has 2,286 of the 15,515 cases in `conformance/v1/decode.json` of [gijzelaerr/s7commplus-lean](https://github.com/gijzelaerr/s7commplus-lean) at commit `485d7893d6fe818599efc6b926399b55f189fec3`. Licence: MIT, in [LICENSE](LICENSE).

| | |
|---|---|
| SHA-256 of the original | `fb6a2d752cd5796fc12e27e7514ef62f1f9dfe64e22f0149bbdbbb45cedf20eb` |
| SHA-256 of this file | `862001890b467c047935c5a03cb6a97da8e3c51e994b700101c8d32a675dc5cf` |
| Kinds kept | `u32`, `u64`, `i32`, `i64`, `pvalue`, `createobj`, `reassemble`, `incoming`: what a session needs |
| Changed | Nothing in a case. The other kinds are left out, and each case is on a line of its own |

What the cases are: inputs with the answer that the decoder of that project gives, most of them made from a few seeds by cutting, extending and changing them. They show that two decoders agree. The seeds of `createobj` name a CPU 1214C with firmware V4.2; the project has recordings of such a CPU without TLS. Nothing here is from a session over TLS.

`TestCorpus` compares all of them, and lists where this module is stricter on purpose.
