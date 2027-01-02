# Recorded replies of a CPU

`recordings.json` has seven replies of a CPU 1512C-1 PN (6ES7 512-1CK01-0AB0) with firmware V2.9, as payloads in hexadecimal: from the return value to the four zero octets at the end. They come from the tests of [gijzelaerr/s7commplus-python](https://github.com/gijzelaerr/s7commplus-python) at commit `f5431f5d08f5a238440b96339bb808d82dfb2129`. Licence: MIT, in [LICENSE](LICENSE).

| Name here | There | What |
|---|---|---|
| `program` | `tests/test_s7_unit.py`, `_REAL_PROGRAM_TREE` | The list of the blocks, cut to two data blocks |
| `types_scalars_and_arrays` | `tests/fixtures/s7_1500_db_alltypes_std.py`, `EXPLORE_TYPE_INFO` | The type of a block with standard access |
| `types_structures` | `tests/test_typeinfo.py`, `TestCapturedStructArrays` | The types of two optimized blocks, with arrays, structures and a user-defined type |
| `types_system` | the same, `TestCapturedSystemTypes` | Two blocks with types of the system |
| `types_iec_timer` | the same, `TestCapturedTopLevelBools` | An IEC timer |
| `types_structure_of_bool` | the same, `TestCapturedStructBools` | A structure |
| `types_standard_block` | the same, `TestCapturedStandardBools` | A block with standard access |

SHA-256 of `recordings.json`: `baae6ef4d3f6fafff020a482889aee6024d617fc7064a8cafbf7e3218f16b7f7`. Nothing was changed but the form: one line for each, without spaces.

## Replies to writes

`write-replies.json` has six replies to writes, with the number of values in the request. They are of the same CPU, project and commit, from `tests/test_s7_unit.py`, which says that the sessions were over TLS. SHA-256: `31afabcf8751299cf851c6a82899c9897e48b7c225cc8b4d34acdf0c3e588dc9`. The form is changed, and nothing else.

| Name here | There |
|---|---|
| `good, good` to `bad, bad` | `CAPTURED_BATCHES`, whole |
| `one value, refused` | `PARTIAL_ERROR_REPLY`, without the integrity id and the end |

A bad value was a UInt for a Word or a USInt for a Byte. That project says that it read the members back: each good value was written, and no bad one. There is no whole reply to a request with one value, no request, and no reply that refuses a request as a whole.

## What they show, and what not

- **That project made and published them.** Where they come from is known by its word only.
- **They are cut.** The replies with types answer a request for all types of the CPU, some 500, and that project kept the ones named here. It says that the octets around them are unchanged. Module `plus` asks for one type by its id first, and there is no recorded reply to that request. It asks for all types when the CPU refuses that ([why](../../../../README.md#one-type-or-all-of-them)).
- **They are payloads.** Frames, headers and requests are not there, and the files do not say whether the session was over TLS.
- **They are checked against another source.** The blocks are declared in TIA Portal sources of [gijzelaerr/s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth) (commit `faab0c3919df4ec4e2a8803b3adb759e1661d604`), from the same maintainer. `IntArr` to `BoolMatrix` of `types_structures` and the arrays of `types_system` have the names, types, bounds and lengths that are declared there. `FlagArr`, `FlagWordArr`, `FlagMatrix` and `Strided` are not in those sources: the comments of the test describe them.
