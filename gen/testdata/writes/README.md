# A drive with values to write

Written by hand for the tests of package `gen`, in the forms that TIA Portal exports. TIA Portal did not make these files, and they describe no real plant.

| Name | Has |
|---|---|
| `Drive` | An export in XML, because only that says that a block is no part of a safety program. Standard access and a verified layout: `manifest.json` gives the offsets, worked out by hand from the rules in [ADR 0001](../../../docs/adr/0001-project-model.md). It ends with the `LayoutMarker` of [ADR 0004](../../../docs/adr/0004-writes-from-generated-code.md). `Setpoint` and `Ramp` have one type, so that they can change places without a change of the length. `Status` is restricted as a whole |
| `UT_Joint` | A type with one restricted member, and a type in it |

After a change of the data block the tests say which values the marker needs. Enter them in `Drive.xml`, and in `internal/gentest/writes.go`.
