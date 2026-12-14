# snap7-interop fixtures (vendored)

Compiled fixtures from [otfabric/snap7-interop](https://github.com/otfabric/snap7-interop) **v0.9.0**. The 15 fixtures of schema 1.0.0 are byte-identical to v0.3.0 to v0.8.0; v0.9.0 adds 7 of schema 1.1.0 (multi-item jobs, word lengths, PDU negotiation, a write filling the PDU, the block list).

| Field | Value |
| --- | --- |
| Source | `fixtures/compiled/*.compiled.json` |
| Tag | `v0.9.0` |
| Schema | `1.0.0` and `1.1.0` |
| Compiler | `0.1.0` |

Server contract for all fixtures: rack **0**, slot **2**, PDU size **480**.

Do not hand-edit these files. Refresh by copying from a pinned snap7-interop checkout:

```sh
cp /path/to/snap7-interop/fixtures/compiled/*.compiled.json interop/testdata/fixtures/
```
