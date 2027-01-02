# A line with a mixer and a tank

Written by hand for the tests of package `permit`, in the forms that TIA Portal exports. TIA Portal did not make these files, and they describe no real plant.

| Name | Has |
|---|---|
| `line/Mixer.xml` | A data block with optimized access. Its `BindingMarker` is in the middle. Names with other characters, an array of types with arrays in them, types whose values are not written, and a restricted structure |
| `line/Tank.xml` | A data block with standard access and both markers, so that the same change can be given to packages `gen` and `permit`. `line/manifest.json` has its offsets, worked out by hand |
| `line/UT_Valve.xml`, `line/UT_Limits.xml` | A type, and a type in it with one restricted member |
| `reference.py` | A second program for the digests, the markers and the fingerprint. It was written from the description in the [documentation of the package](../doc.go) and in [ADR 0004](../../docs/adr/0004-writes-from-generated-code.md), and shares no code with the Go one |
| `reference.json` | What it wrote, with the SHA-256 of the files that it read |

After a change of the files: `python3 -I permit/testdata/reference.py --enter` enters the new values for `BindingMarker` and writes `reference.json`. A test says which values `LayoutMarker` needs.
