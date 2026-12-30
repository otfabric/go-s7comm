# Engineering sources for the project model

Files that [ADR 0001](../../docs/adr/0001-project-model.md) names as its evidence, exports of real projects, and measured values. The tests of `project` read all of them but `values.tsv`, which the tests of `model/codec` read.

## Source and terms

| Directory | Source | Revision | Terms |
|---|---|---|---|
| `s7-ground-truth/` | [gijzelaerr/s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth) by Gijs Molenaar | commit `faab0c3919df4ec4e2a8803b3adb759e1661d604`, copied 2026-12-30 | MIT: [LICENSE](s7-ground-truth/LICENSE), copied with the files |
| `exports/siemens-open-library-wincc-oa/` | [dmc-inc/siemens-open-library-wincc-oa](https://github.com/dmc-inc/siemens-open-library-wincc-oa), `samples/WaterTreatment/dplist/Open Lib DB Files/dbAirSystem.db` | commit `a45e78617cc644fea9957b4680c8f478a9af4bdc`, copied 2026-12-30 | MIT: [LICENSE](exports/siemens-open-library-wincc-oa/LICENSE) |
| `exports/s7-knx/` | [A3KSA/s7-knx](https://github.com/A3KSA/s7-knx), `resources/KNX.db` | commit `a501f349b415da2eb93d7a8ba0c2cbcb4b008388`, copied 2026-12-30 | MIT: [LICENSE.txt](exports/s7-knx/LICENSE.txt) |
| `exports/PACFramework/` | [pupenasan/PACFramework](https://github.com/pupenasan/PACFramework), `platforms/tiaportal/example/AIH.db` | commit `5ff28393539bfc1152248f696a8f7972aabacdaf`, copied 2026-12-30 | MIT: [LICENSE.txt](exports/PACFramework/LICENSE.txt) |
| `exports/Smart_Factory/` | [asier-vega-gutierrez/Smart_Factory](https://github.com/asier-vega-gutierrez/Smart_Factory), `src/` | commit `a2fdad2cd4643facb8d175d04ff896fc42c29ad7`, copied 2026-12-30 | Apache-2.0: [LICENSE](exports/Smart_Factory/LICENSE) |
| `exports/PS2001-pal-software/` | [practicalseries/PS2001-pal-software](https://github.com/practicalseries/PS2001-pal-software) by Michael Gledhill, `CON100/` | commit `e46b222ed9fb736456ccda40c4aa33af6c143b32`, copied 2026-12-30 | MIT: [LICENCE.md](exports/PS2001-pal-software/LICENCE.md) |

## Files

| File | From | What it holds |
|---|---|---|
| `s7-ground-truth/sources/` | `sources/`, all files byte for byte | TIA Portal external sources: two user-defined types, data blocks of each kind of value with standard and with optimized access, a function block, an alarm block. `s7-300/`, `s7-1200-v4.0/` and `s7-1500-v1.8/` have the variants for those controllers |
| `s7-ground-truth/expected_values.json` | the file of that name, byte for byte | For each value of 53 blocks: path, type, start value, where that comes from, and its bytes. For a block with standard access also the byte offset, the bit and the size, and the size of the block |
| `s7-ground-truth/values.tsv` | `expected_values.json`, **derived**: of each value in its 53 blocks the type, the start value and the bytes, each combination once, 186 in all | Left out: the types that a program cannot declare freely (hardware identifiers, OPC UA types and the like), and `StrEscapes`, the string on which the PLCs and the project's file disagree |
| `exports/siemens-open-library-wincc-oa/dbAirSystem.db` | byte for byte | A block with optimized access and the two types that it uses, with attributes on their members |
| `exports/s7-knx/KNX.db` | byte for byte | A block with arrays of types that the file does not have, and start values for their members |
| `exports/PACFramework/AIH.db` | byte for byte | A block in the `STRUCT` form, with members of a type that the file does not have |
| `exports/Smart_Factory/*.xml` | byte for byte; `PLCTags/DI.xml` is `tags_DI.xml` here, and so on | Openness XML of TIA Portal V18: three tag tables, three user-defined types, four data blocks with standard access, and an instance data block, which the reader leaves out |
| `exports/PS2001-pal-software/*.xml` | byte for byte | Openness XML of TIA Portal V16: a tag table of markers, three user-defined types, one with values for the members of a type in it, and a data block with optimized access |

The files keep their line ends (`.gitattributes`). `shasum -a 256 -c SHA256SUMS` in this directory checks them.

## What the offsets are worth

The sources were written by that project's generator, and not exported from TIA Portal. Its README says that they were imported into TIA Portal V21 and read from an S7-1500 on 2026-12-03, and from S7-1200, S7-1500 V1.8 and S7-300 controllers on 2026-12-05, and that every value and offset matched but one string value (`StrEscapes`). That is a report of another project about its own measurement. This project has not repeated it and has no controller.
