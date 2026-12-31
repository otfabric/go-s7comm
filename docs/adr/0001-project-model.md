# ADR 0001: A project model that says how it knows where a value lies

- Status: Accepted (maintainer, 2026-12-30)
- Date: 2026-12-30

## Context

A classic S7 client reads bytes at an offset in a data block. Which variable lies there is known to the engineering project, and to whoever copied the offset out of it by hand. go-s7comm and s7commctl take the offset from the caller and know nothing else.

For TwinCAT, go-ads reads one file that the build writes and that has every name, type and offset. Siemens has no such file:

| | TwinCAT `.tmc` | Siemens |
|---|---|---|
| Names and types | yes | yes, in several export formats |
| Offsets | yes | **Only in one export, and only when it is asked for.** The XML that TIA Portal Openness writes has an attribute `Offset` on each member, counted in bits, for a block with standard access, when the export is made with the option `WithReadOnly`. The source files (`.db`, `.udt`), an Openness export without that option, and the exports of the version control interface have none |
| A data block with optimized access | not a thing | has no fixed place for its members at all. The controller arranges them, and classic S7comm cannot address them |
| Does the device say what it runs | a type table that can be compared | no. A classic CPU gives the number and the length of a block, and no names |

So for Siemens the place of a value is one of three things: computed from the declaration by rules, stated by TIA Portal in an export or by somebody who read it off the editor, or not known. A tool that hides which of these it is will one day write to the wrong bytes.

### What Siemens documents

From the TIA Portal Information System V20 (the pages are listed under [Sources](#sources)):

| Subject | What the page says |
|---|---|
| Access | A block with optimized access has "no fixed defined structure", and its members no fixed address. A block with standard access has a fixed address for each, shown in the column "Offset". GET and PUT need the block to have standard access, and the CPU to permit PUT/GET |
| Structure | Starts at an even byte and takes memory up to the next even byte. In it a `Bool` starts at the lowest free bit, a `Byte` or `Char` in the next byte, every other type at an even byte |
| String | Starts at an even byte. `String[n]` has two bytes before its n characters |
| Array | Takes memory up to the next even byte. With several dimensions the first index is the outer one. A new dimension starts at the next byte for bits and single bytes, and at the next even byte for other types |
| Padding | Structured types start at an even address and are padded; an example has three bytes at 0 to 2, an array of seven bytes at 4 to 10, and the next byte at 12 |
| Sizes | For each elementary type. `LWord`, `LInt`, `ULInt`, `LTime`, `LTOD` and `LDT` exist on the S7-1500 only |
| Export | The attributes `Offset` and `PaddedSize` of a member: "DB, FB, FC (Temp). For classic PLCs and for Plus PLCs where the remanence is set to classic" |

Where the documents are thin: the English page on arrays also says that an array "never starts at a word limit", against the page on padding and against every measured offset. `SInt` and `USInt` are not named beside `Byte` and `Char`. Nothing gives the size of a system type. Nothing says whether the `Offset` of a member inside a structure counts from the block or from the structure.

### What was tried

A layout calculator of some 500 lines, not part of this repository, was written after those pages and run over [s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth) at commit `faab0c3` (MIT). That project has TIA Portal source files for 53 data blocks, each kind with standard and with optimized access, and for every value the offset that its author says was read back from S7-300, S7-1200 and S7-1500 controllers.

| | Result |
|---|---|
| Data blocks with standard access | 31 |
| of which every offset, bit, size and the size of the block computed equal to the file | 29, with 624 values |
| of which refused | 2, with 39 values: they hold system types (`HW_IO`, `DB_ANY`, `OB_ANY`, `EVENT_ANY`, `CONN_R_ID` and two OPC UA types) whose size the calculator was not given |
| Values that were computed differently from the file | 0 |
| Data blocks with optimized access | 18 in the source files that were read, 389 values: names, types and start values, and no offset computed |

The rules that were enough for that are the documented ones, with what the documents leave out filled in as follows:

1. `SInt` and `USInt` are placed like `Byte`.
2. A user-defined type is placed like a structure.
3. The data block itself is as long as its last member, and is not padded once more: 7 of the 29 blocks have an odd length.
4. `WString[n]` is 2n + 4 bytes and starts at an even byte.

What that file cannot decide, because it has no case of it: an array of several dimensions whose rows are an odd number of single bytes. The page says that the next row starts at the next byte.

Two real exports from Openness with `WithReadOnly`, of TIA Portal V15 and V21, were looked at as well. They have no licence, so they are not in this repository. In both, the offsets are in bits and fit the rules: a `Real` at 0, a `Bool` at 32, a `Real` at 48, a `Bool` at 80; and in the other 91 members, with a `Byte` behind a row of bits at 136.

This evidence is in [testdata/project](../../testdata/project/README.md): all source files, and the expected values and offsets.

## Decision

### The model

1. **A package `project`, offline.** It reads files and nothing else: no network, no controller, no Siemens software, no code of a PLC program run. No package that talks to a controller is imported by it.
2. **It keeps what the source says, and where it said it:** the file with its SHA-256 and format, the name of each block, type and member as written, the declared type with array bounds and string lengths, comments, start values, the retain setting, whether the block has standard or optimized access, and attributes of a member that limit access. For each of these the model can say which line it came from.
3. **A number of a data block is not guessed.** A source file of TIA Portal has the name of a block and not its number. The number comes from a format that has it, or from the manifest of point 7. Without a number a block can be inspected and not addressed.
4. **Every layout has one of four states, and the state is part of every answer.**

   | State | Means | What may be built on it |
   |---|---|---|
   | `declared` | Names and types. No offsets | Inspection, comparison of projects. Over S7commPlus: access by name ([ADR 0002](0002-s7commplus-profile.md)) |
   | `computed` | Offsets by the rules of this module, from a declaration with standard access in which every type has a known size | Inspection, reading, simulation |
   | `given` | Offsets that the source states: an Openness export with `Offset` attributes, or a manifest | The same |
   | `verified` | `computed` and `given`, and they are equal for every member | Also writing |

   A simulator of this project can serve a `computed` layout exactly. That makes the layout true for the simulator, and says nothing about a CPU.
5. **A data block with optimized access is `declared`, always.** No rule computes its offsets, no manifest may give them, and the classic client refuses it by name: with an error that says that the block has optimized access, and what would be needed (standard access and PUT/GET in the project, or S7commPlus). The same holds for a block in which one member has a type of unknown size: the block is `declared`, and the member is named.
6. **What is not understood is listed, and never becomes zero.** A start value in a form that is not known, a type without a known size, an attribute that is not known: each gets an entry with the block, the member, the text of the file and a reason. The list is part of the model and of every output that is made from it.
7. **A manifest states what the files do not.** A small file that the user writes, in JSON: for a block its number, the CPU family, and, if wanted, offsets of members as TIA Portal shows them. It names where its numbers come from, in words. The model knows which types a family has, and reports one that the family lacks.
8. **Given offsets are compared with computed ones, member by member,** whether they come from an export or from a manifest. All equal: `verified`. One difference: the block is an error with both numbers, and has neither state. Offsets of an export are in bits and those of the editor in bytes and bits; the model keeps bits.
9. **One canonical form.** The model can be written as JSON with sorted keys and without dates or paths of the machine, so that the same sources give the same bytes, and a change of the project is a diff that can be read.
10. **Limits on everything that a file can make large:** its size, the number of blocks, members and array elements, the depth of nesting (32), the length of a name and of a start value. A file over a limit is refused with the limit named. The reader has a fuzz target.

### Formats, in this order

11. **First: the source files of TIA Portal** (`.db`, `.udt`), which "Generate source from blocks" and "Copy as text" write and which the ground truth above uses. They are text, they have the access kind as an attribute, start values, and both forms of a block: with `VAR` and with `STRUCT`. They have no offsets and no block number, so they give `computed` at best. The measured evidence above is for this format.
12. **Second: the XML that TIA Portal Openness exports** (`SW.Blocks.GlobalDB`, `SW.Types.PlcStruct`, `SW.Tags.PlcTagTable`), in the interface versions v2 to v5 that TIA Portal V14 SP1 to V21 write. It has what a source file lacks: the number of a block, the addresses of tags (`%MW10`), the flags for access from outside, and, with `WithReadOnly`, the offsets. **An export with offsets is the best source there is: it gives `verified` without a line written by hand.** The reader for the structure can start from real exports that may be redistributed (a data block with standard access and a tag table of V18 under Apache-2.0, a user-defined type of V16 under MIT; none of them has offsets). The part that reads offsets waits for an export with `WithReadOnly` that may be redistributed, because the two that were found have no licence. *Update, 2026-12-31: what can be in the members of such a file is generated from Siemens' own schemas of V20 (`project/zz_openness.go`). They stay in a private repository; this one has names, normal and permitted values, two patterns and occurrences, and nothing of their documentation. The schema of v5 also takes the recorded exports in v4. Its name for the type of a member is any text, so it gives no list of types, no lengths and no places.*
13. **Tags with an address** (inputs, outputs, markers) are `given` by their source: the address is the declaration. Besides the Openness XML, the tag table editor exports its own XML and `.xlsx`; they follow when somebody needs them.
14. **Not now:** SIMATIC SD (`.s7dcl`, from TIA Portal V20; assessed as milestone M2.6 of the [roadmap](../ROADMAP.md)), symbol tables and STL sources of STEP 7 V5, instance data blocks of function blocks, and reading `.ap*` project files, which is not an export and is never done.

### Generated code and the controller

15. **Code is generated only for what has a place.** A typed name with `Read` for `computed` and `given`; with `Write` as well only for `verified`. A `declared` block gets types and no accessor for the classic client. The compiler then refuses a write that the model cannot stand behind.
16. **The digest of the mapping is in the generated code.** A program can print it, and a snapshot (M4) carries it. It says which model the code was made from. It does not say what the controller runs.
17. **What the controller can contradict is checked, and nothing more is claimed.** Before the first use of a block the generated client may ask for the block's length (`GetBlockInfo`). A length that differs is a refusal. A length that is equal proves nothing, and the documents say "fits" and never "is the same project".
18. **The simulator is the one place where identity is real.** A twin (M3) knows the digest of the model it was started from and can give it to a client that asks, under a contract of this project. That is a feature of the twin, and not of S7comm.

### Notes from the implementation (2026-12-30)

- **What `verified` needs.** "Every member" is taken as: each member, the members of the first element of an array, and, for an array of structures or of several dimensions, the start of its last element. The last one is there because the rows of an array are where the documents are thinnest.
- **Offsets say that the access is standard.** A source for an S7-300 or S7-400 does not state the access. An offset in the manifest does, because TIA Portal shows offsets for standard access only; so does the family.
- **Hardware types have a size after all.** Siemens documents the base type of `HW_IO`, `OB_ANY`, `DB_ANY`, `CONN_R_ID` and their kind, and the measured sizes agree. `EVENT_ANY` rests on `AOM_IDENT`, which is not documented, and stays without a size, like the OPC UA types. *Update, 2026-12-31: s7-ground-truth has the three in data blocks that were read back, with four, four and one bytes. The types have that size now, and all 39 values agree.*
- **No data block is `given`.** With all offsets given and the rules in agreement it is `verified`, and with a difference it is an error. The state is for tags.
- **What Openness XML means where Siemens' pages are silent** was read from exports of ten public projects, V15 to V21 (member format v3 to v5; no real file of v2 was found). The `Path` of a `Subelement` has the indexes of all arrays on the way to the value, the outermost first: a member in `Array[1..10] of Struct` that is `Array[1..100] of Int` has the paths `1,1` to `10,100`. Members under `Sections` in a member of a user-defined type are there for the values that differ from the type; they do not have to be all of them, so they never define a type.
- **Both formats against each other.** One public project has 118 types and 71 data blocks in both, all written by TIA Portal but not at the same time. 115 types and 61 blocks have the same members, types and start values in both readings. In the other 13 the project itself had changed, in the names of members or types, the access, or types that one side lacks. The files have no licence and are not kept.
- **Offsets in real exports, again.** Four exports with `WithReadOnly` (V15 and V21) state 103 offsets of members. All are the computed ones in bits, with the timer `TON_TIME` taken as 16 bytes. None may be redistributed, all are of members that are not in a structure, and another project's test file for V14 SP1 has the numbers in bytes. So the reader keeps the number as an attribute and uses it for nothing (point 12).
- **Constants of a tag table are put in** where an array limit or a string length names one. Real projects do that, and without the value the whole block has no layout.
- **The canonical form has no line numbers.** With them, one line added at the top of a source would change everything below it. The model has them.

### Notes from the generator (2026-12-30)

- **Reads first.** The generator has no writes yet, also for `verified` layouts: point 15 allows them, and they get a review of their own.
- **A digest for each data block** (point 16), not one for the file: a program that uses one block is not touched by a change of another one.
- **The length of a block** (point 17) is compared only when the program asks for it, with `typed.Block.Check`. Information about seven data blocks was recorded, all from S7-300 CPUs. In each the length, the length of the interface and 72 bytes make up the load memory, and the length is even. That a CPU rounds an odd length up would explain it, and no recorded block shows it. So one byte more than an odd length is neither a match nor a mismatch but not verified (`typed.ErrUnverified`), like a CPU that does not tell and a block of 65,536 bytes, which the 16 bits of the answer cannot hold. No recording has this answer of an S7-1200 or S7-1500. What is built on the check, such as writes, has to refuse what is not verified.

## Consequences

- A user with data blocks in standard access gets reads with types from source files alone. Writes come with an Openness export that has offsets, or after copying the offsets once from TIA Portal into a manifest. That step is the price of not guessing.
- A user whose blocks are all optimized gets inspection and comparison, and typed access only when the S7commPlus profile is there and fits the CPU.
- The layout rules are a claim of this module about Siemens controllers. They rest on Siemens' pages, on one public measurement by another project, and on two exports that were read and cannot be kept. The feature matrix says so.
- The system types that the calculator refused need their sizes from a source before blocks with them can be more than `declared`. *Update, 2026-12-31: they have them; see "Open", point 3.*

## Alternatives

- **Compute offsets and call them the layout.** What most libraries with typed access do. Refused: the user cannot see when the computation is the only source.
- **Require a manifest with offsets for everything.** Safe, and nobody would use it: the offsets of a block with 400 members are not copied by hand. `computed` is good enough to read and to simulate.
- **Start with the Openness XML.** It is the richer format. Second only because the measured evidence is for the source files, and because its most valuable part has no fixture yet; see point 12. The two readers fill one model, so the order costs nothing later.
- **Read the offsets from a running controller.** A classic CPU does not give them.

## Open

1. **An Openness export with `WithReadOnly`** of a data block with standard access that has nested structures, arrays and a user-defined type, made by somebody who may give it away, with the version of TIA Portal. It would also answer whether the offset of a nested member counts from the block.
2. A case with an array of several dimensions and rows of an odd number of single bytes.
3. The sizes of the system types. The page "System data types" has the length of 21 of them, 16 bytes for `IEC_TIMER`; the export of V21 that was read agrees for `TON_TIME`. A measured case that can be kept is missing. *Update, 2026-12-31: a block with one of the 21 gets a layout with that length, from an even byte to an even byte as a structure. What is inside is not decoded, because no source says where it lies. [DATA-TYPES.md](../DATA-TYPES.md) lists them.*
4. Whether "Generate source from blocks" writes anything that the generator of the ground truth does not, and the reverse. One real source file under MIT was found (`AIH.db` in pupenasan/PACFramework) and has the `STRUCT` form; more would show it. *Update, 2026-12-30: two more under MIT are in `testdata/project/exports`. They have what the generator does not write: attributes in the declaration of a member (`ExternalWritable`, `S7_SetPoint`), types in a `.db` file, and assignments to members of types that the file does not have.*
5. Whether a paste from the editor of a data block into a spreadsheet has the offset column. Siemens documents the paste and not its columns.

## Sources

Siemens, TIA Portal Information System V20, under `https://docs.tia.siemens.cloud/r/en-us/v20/`. That site answers every address with status 200, so these were read, not link-checked:

| Page | Path |
|---|---|
| Basics of block access | `programming-basics/blocks-in-the-user-program/blocks-with-optimized-access/basics-of-block-access` |
| Structure of a STRUCT tag | `data-types/struct-data-structure-anonymous-structures/structure-of-a-struct-tag` |
| Structure of a STRING tag | `data-types/character-strings/character-strings/structure-of-a-string-tag` |
| Structure of an ARRAY tag | `data-types/array/structure-of-an-array-tag` |
| Padding bytes when using structured data types | `programming-basics/serializing-structures-for-data-exchange/padding-bytes-when-using-structured-data-types` |
| Overview of the valid data types | `data-types/overview-of-the-valid-data-types` |
| GET: read data from a remote CPU | `s7-communication-s7-1200-s7-1500/get-read-data-from-a-remote-cpu-s7-1200-s7-1500` |
| Saving blocks as external source files | `creating-and-managing-blocks/using-external-source-files-for-stl-and-scl/saving-blocks-as-external-source-files` |
| XML structure of the block interface section (Openness) | `tia-portal-openness-api-for-automation-of-engineering-workflows/export/import/importing/exporting-data-of-a-plc-device/blocks/xml-structure-of-the-block-interface-section` |
| Exporting blocks (Openness) | the same directory, `exporting-blocks` |
| Exporting PLC tag tables (Openness) | `.../exporting-data-of-a-plc-device/tag-tables/exporting-plc-tag-tables` |

Also: the Openness system manual of V16 as a PDF (Siemens entry 109773802), which has the same table of member attributes; FAQ entry 67655611, "Difference between standard and optimized block access"; the programming guideline for S7-1200 and S7-1500 (entry 90885040), section 2.6.

Files that were read:

| File | Licence | What |
|---|---|---|
| [gijzelaerr/s7-ground-truth](https://github.com/gijzelaerr/s7-ground-truth) at `faab0c3` | MIT | source files and offsets; they are in `testdata/project` |
| [asier-vega-gutierrez/Smart_Factory](https://github.com/asier-vega-gutierrez/Smart_Factory), `src/ProgramBlocks/I_Q/DB_DI.xml`, `src/PLCTags/DI.xml` | Apache-2.0 | Openness XML of V18: data blocks with standard access without offsets, tag tables, types; 11 files are in `testdata/project` |
| [practicalseries/PS2001-pal-software](https://github.com/practicalseries/PS2001-pal-software), `CON100/` | MIT | Openness XML of V16: user-defined types, a data block, a tag table; 5 files are in `testdata/project` |
| [pupenasan/PACFramework](https://github.com/pupenasan/PACFramework), `platforms/tiaportal/example/AIH.db` | MIT | a source file of a data block |
| factory-x/fx-example, `output/plc_TIA/` (`FIC100_sp.xml`, `LIC001_sp.xml`, `LIC004_sp.xml`); ypf2001/DigitalTwin, `docs/tia_export_DB1.xml` | none | Openness XML of V15 and V21 with offsets. Read, not kept |
| CJMORE66/Garett-GMT-OP010, 66flaR/HCA-Aetzanlage, DeLuAle/FRAMEWORK_PARSER, RemanufacturingLab-StudentTeams/FischerFactory, AlbertjanPieffers/Eklund_Engineering, BjAlvestad/vscode-simatic-scl | none | Openness XML of real projects, the first with source files of the same blocks. Read, not kept |
| [heilingbrunner/vscode-tiaportal-language-support](https://github.com/heilingbrunner/vscode-tiaportal-language-support), `fixtures/tag-table.xml`; [asckye/automation-engineering-workbench](https://github.com/asckye/automation-engineering-workbench), `tests/` | MIT | Test files for Openness XML that those projects made. Read, not kept: they are not exports |

Siemens' own Openness samples (siemens/tia-portal-openness-code-snippets) have a licence that allows their use only for software for Siemens products. They are not copied here.
