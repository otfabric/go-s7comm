# Engineering sources for the project model

Files that [ADR 0001](../../docs/adr/0001-project-model.md) names as its evidence, and measured values. `values.tsv` is read by the tests of `model/codec`. No code reads the others yet: the reader comes with milestone M2 of the [roadmap](../../docs/ROADMAP.md).

## Source and terms

| Directory | Source | Revision | Terms |
|---|---|---|---|
| `s7-ground-truth/` | [gijzelaerr/s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth) by Gijs Molenaar | commit `faab0c3919df4ec4e2a8803b3adb759e1661d604`, copied 2026-12-30 | MIT: [LICENSE](s7-ground-truth/LICENSE), copied with the files |

## Files

| File | From | What it holds |
|---|---|---|
| `00_udts.udt` | `sources/00_udts.udt`, byte for byte | Two user-defined types as TIA Portal external source: `GT_UDT_Point`, `GT_UDT_Sample` |
| `50_structs.db` | `sources/50_structs.db`, byte for byte | Two data blocks with the same members: `GT_Struct_Opt` with optimized access and `GT_Struct_Std` with standard access. Nested structures, both types above, an array, a string, a DTL, ten bits |
| `expected_values.subset.json` | `expected_values.json`, **cut down**: its `format_version`, `generated_by` and `udts`, and of its 53 blocks the two of `50_structs.db`, unchanged | For each value of both blocks: path, type, start value and its bytes. For the block with standard access also the byte offset, the bit and the size, and the size of the block (102). The block with optimized access has no offsets, because it has none |
| `values.tsv` | `expected_values.json`, **derived**: of each value in its 53 blocks the type, the start value and the bytes, each combination once, 186 in all | Left out: the types that a program cannot declare freely (hardware identifiers, OPC UA types and the like), and `StrEscapes`, the string on which the PLCs and the project's file disagree |

The two source files keep their CRLF line ends (`.gitattributes`). `shasum -a 256 -c SHA256SUMS` in this directory checks all five.

## What the offsets are worth

The sources were written by that project's generator, and not exported from TIA Portal. Its README says that they were imported into TIA Portal V21 and read from an S7-1500 on 2026-12-03, and from S7-1200, S7-1500 V1.8 and S7-300 controllers on 2026-12-05, and that every value and offset matched but one string value that is not in these two blocks. That is a report of another project about its own measurement. This project has not repeated it and has no controller.
